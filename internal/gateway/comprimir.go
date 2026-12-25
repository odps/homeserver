package gateway

import (
	"compress/gzip"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Compresión de lo que sale por la pasarela: las apps no comprimen y el móvil
// sube por la línea de casa. Solo texto, al vuelo y con la memoria acotada.
//
// BREACH: comprimir juntos un secreto y algo que elige el atacante deja
// adivinar el secreto por el tamaño, si el atacante puede hacer que el navegador
// de la víctima pida la página muchas veces. Por eso no se comprime lo que se
// pide desde otra web (tampoco desde otro puerto de esta: Sec-Fetch-Site dice
// same-site), y el token CSRF de los formularios, el único secreto que se repite
// en las páginas, va tapado con una máscara distinta en cada una (taparCSRF).

const (
	// nivelGzip: en los ficheros de las apps, el 5 deja un 12 % menos que el 3 por
	// un 40 % más de CPU; del 6 en adelante cuesta mucho y no se gana casi nada.
	nivelGzip  = 5
	minimoGzip = 1 << 10 // por debajo no compensa: cabe en un paquete igual
	// maxGzip son las respuestas que se comprimen a la vez: cada una ocupa 1,1 MB
	// hasta que el cliente acaba de recibirla. Las demás salen sin comprimir.
	maxGzip = 12
	// juntarGzip es lo que se espera a que llegue más antes de mandar lo que hay:
	// vaciar el compresor con cada trocito de la app lo haría rendir menos.
	juntarGzip = 25 * time.Millisecond
	// marcaGzip distingue el ETag de la versión comprimida.
	marcaGzip = "-gz"
)

var (
	compresores = sync.Pool{New: func() any { z, _ := gzip.NewWriterLevel(nil, nivelGzip); return z }}
	huecosGzip  = make(chan struct{}, maxGzip)
	reEtagGzip  = regexp.MustCompile(`W/"([^"]*)` + marcaGzip + `"`)
)

// tiposTexto son los que se comprimen, además de los +json y +xml. Los eventos
// (text/event-stream) no están: tienen que salir en el momento.
var tiposTexto = map[string]bool{
	"text/html": true, "text/css": true, "text/javascript": true, "text/xml": true,
	"application/javascript": true, "application/json": true, "application/xml": true,
}

func esTexto(contentType string) bool {
	mt, _, _ := strings.Cut(contentType, ";")
	mt = strings.ToLower(strings.TrimSpace(mt))
	return tiposTexto[mt] || strings.HasSuffix(mt, "+json") || strings.HasSuffix(mt, "+xml")
}

// aceptaGzip lee Accept-Encoding; «gzip;q=0» es que no.
func aceptaGzip(h http.Header) bool {
	acepta := false
	for v := range strings.SplitSeq(strings.Join(h.Values("Accept-Encoding"), ","), ",") {
		name, params, _ := strings.Cut(v, ";")
		name = strings.ToLower(strings.TrimSpace(name))
		if name != "gzip" && name != "*" {
			continue
		}
		q := 1.0
		if s, ok := strings.CutPrefix(strings.ReplaceAll(strings.ToLower(params), " ", ""), "q="); ok {
			q, _ = strconv.ParseFloat(s, 64)
		}
		if name == "gzip" {
			return q > 0 // lo que diga de gzip manda sobre «*»
		}
		acepta = q > 0
	}
	return acepta
}

// comprimible dice si se puede comprimir la respuesta a esta petición. Los
// métodos de CalDAV y CardDAV (PROPFIND, REPORT…) quedan fuera: hay clientes que
// lo piden y luego no lo entienden.
func comprimible(r *http.Request) bool {
	if r.Method != http.MethodGet && r.Method != http.MethodPost || r.Header.Get("Range") != "" || !aceptaGzip(r.Header) {
		return false
	}
	if site := r.Header.Get("Sec-Fetch-Site"); site == "cross-site" || site == "same-site" {
		return false // BREACH
	}
	// Quien llega sin pasar por Tailscale está en el propio móvil (el asistente):
	// sería comprimir para descomprimir al lado.
	ip := net.ParseIP(clientIP(r))
	return ip == nil || !ip.IsLoopback()
}

// comprimir comprime la respuesta de next si el cliente y el contenido se
// prestan. El ETag de lo comprimido es W/"…-gz": a next se le pregunta siempre
// por el suyo, así que sigue contestando 304.
func comprimir(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c := &compresor{ResponseWriter: w, puede: comprimible(r)}
		if v := strings.Join(r.Header.Values("If-None-Match"), ", "); strings.Contains(v, marcaGzip+`"`) {
			c.preguntado = v
			r.Header.Set("If-None-Match", reEtagGzip.ReplaceAllString(v, `"$1"`))
		}
		entera := false
		defer func() { c.terminar(entera) }()
		next.ServeHTTP(c, r)
		entera = true
	})
}

// compresor decide al llegar las cabeceras. ReverseProxy lo vacía desde otra
// goroutine: de ahí mu.
type compresor struct {
	http.ResponseWriter
	puede      bool
	preguntado string // If-None-Match del cliente, si llevaba un ETag nuestro
	decidido   bool

	mu        sync.Mutex
	gz        *gzip.Writer // nil: sale tal cual
	pendiente *time.Timer  // vaciado a la espera de juntar más
	cerrado   bool
}

func (c *compresor) Unwrap() http.ResponseWriter { return c.ResponseWriter }

func (c *compresor) WriteHeader(status int) {
	if !c.decidido && status >= 200 {
		c.decidido = true
		c.cabeceras(status)
	}
	c.ResponseWriter.WriteHeader(status)
}

func (c *compresor) cabeceras(status int) {
	h := c.Header()
	etag := h.Get("ETag")
	fuerte := strings.HasPrefix(etag, `"`) && len(etag) > 1
	debil := ""
	if fuerte {
		debil = `W/` + strings.TrimSuffix(etag, `"`) + marcaGzip + `"`
	}
	if status == http.StatusNotModified {
		variaPorCodificacion(h)
		// Se confirma la versión que tiene el cliente, no la otra.
		if fuerte && strings.Contains(c.preguntado, debil) {
			h.Set("ETag", debil)
		}
		return
	}
	if !esTexto(h.Get("Content-Type")) || h.Get("Content-Encoding") != "" || h.Get("Content-Range") != "" ||
		strings.Contains(h.Get("Cache-Control"), "no-transform") {
		return
	}
	variaPorCodificacion(h)
	if !c.puede || status == http.StatusNoContent || status == http.StatusPartialContent {
		return
	}
	if n, err := strconv.ParseInt(h.Get("Content-Length"), 10, 64); err == nil && n < minimoGzip {
		return
	}
	select {
	case huecosGzip <- struct{}{}:
	default:
		return
	}
	c.gz = compresores.Get().(*gzip.Writer)
	c.gz.Reset(c.ResponseWriter)
	h.Set("Content-Encoding", "gzip")
	h.Del("Content-Length")
	h.Del("Accept-Ranges") // los rangos son de la versión sin comprimir
	if fuerte {
		h.Set("ETag", debil)
	}
}

// variaPorCodificacion dice a las cachés que hay una versión comprimida y otra no.
func variaPorCodificacion(h http.Header) {
	for v := range strings.SplitSeq(strings.Join(h.Values("Vary"), ","), ",") {
		if v = strings.TrimSpace(v); v == "*" || strings.EqualFold(v, "Accept-Encoding") {
			return
		}
	}
	h.Add("Vary", "Accept-Encoding")
}

func (c *compresor) Write(b []byte) (int, error) {
	if !c.decidido {
		c.WriteHeader(http.StatusOK)
	}
	if c.gz == nil {
		return c.ResponseWriter.Write(b)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.gz.Write(b)
}

// FlushError la usa http.ResponseController. Comprimiendo, espera un poco por si
// llega más: ReverseProxy vacía tras cada trozo cuando no sabe el tamaño.
func (c *compresor) FlushError() error {
	if !c.decidido {
		c.WriteHeader(http.StatusOK)
	}
	if c.gz == nil {
		return http.NewResponseController(c.ResponseWriter).Flush()
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.pendiente == nil && !c.cerrado {
		c.pendiente = time.AfterFunc(juntarGzip, c.vaciar)
	}
	return nil
}

func (c *compresor) vaciar() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cerrado {
		return
	}
	c.pendiente = nil
	if c.gz.Flush() == nil {
		http.NewResponseController(c.ResponseWriter).Flush()
	}
}

// terminar cierra la compresión. Si la respuesta se cortó a medias (un pánico:
// ReverseProxy los usa cuando la app falla en mitad del cuerpo) no se pone el
// final, para que no parezca completa.
func (c *compresor) terminar(entera bool) {
	if c.gz == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.cerrado = true
	if c.pendiente != nil {
		c.pendiente.Stop()
	}
	if entera {
		c.gz.Close()
	}
	c.gz.Reset(nil) // que lo guardado no retenga la petición
	compresores.Put(c.gz)
	<-huecosGzip
}

// Los trozos con los que ReverseProxy copia las respuestas se reutilizan.
type trozos struct{ p sync.Pool }

var trozosProxy = &trozos{sync.Pool{New: func() any { return new([32 << 10]byte) }}}

func (t *trozos) Get() []byte  { return t.p.Get().(*[32 << 10]byte)[:] }
func (t *trozos) Put(b []byte) { t.p.Put((*[32 << 10]byte)(b)) }
