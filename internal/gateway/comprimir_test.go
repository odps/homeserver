package gateway

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"
)

var textoLargo = strings.Repeat("<p>Una página de una app, con párrafos parecidos entre sí.</p>\n", 200)

// appConTodo responde con el tipo que se le pide en ?t= y lo demás según la ruta.
func appConTodo(t *testing.T) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		if ct := r.URL.Query().Get("t"); ct != "" {
			h.Set("Content-Type", ct)
		}
		switch r.URL.Path {
		case "/trozos": // sin Content-Length
			for i := 0; i < len(textoLargo); i += 1000 {
				io.WriteString(w, textoLargo[i:min(i+1000, len(textoLargo))])
			}
		case "/corta":
			io.WriteString(w, "corta")
		case "/estatico": // con rangos
			h.Set("ETag", `"abc"`)
			http.ServeContent(w, r, "", time.Time{}, strings.NewReader(textoLargo))
		case "/exacto": // compara el ETag tal cual, sin W/ ni listas
			h.Set("ETag", `"def"`)
			if r.Header.Get("If-None-Match") == `"def"` {
				w.WriteHeader(http.StatusNotModified)
				return
			}
			io.WriteString(w, textoLargo)
		case "/debil":
			h.Set("ETag", `W/"x"`)
			io.WriteString(w, textoLargo)
		case "/ya":
			h.Set("Content-Encoding", "gzip")
			z := gzip.NewWriter(w)
			io.WriteString(z, textoLargo)
			z.Close()
		case "/sin-tocar":
			h.Set("Cache-Control", "no-transform")
			io.WriteString(w, textoLargo)
		case "/varia":
			h.Set("Vary", "Cookie, accept-encoding")
			io.WriteString(w, textoLargo)
		case "/rota":
			io.WriteString(w, textoLargo)
			w.(http.Flusher).Flush()
			time.Sleep(3 * juntarGzip) // que llegue al cliente lo primero
			panic(http.ErrAbortHandler)
		case "/partes": // una página que sale por partes
			io.WriteString(w, "primero")
			w.(http.Flusher).Flush()
			select {
			case <-r.Context().Done():
			case <-time.After(5 * time.Second):
			}
		default:
			t.Errorf("ruta %q", r.URL.Path)
		}
	}
}

// conDosPuertos pone app en el puerto normal y en el propio de una app.
func conDosPuertos(t *testing.T, app http.HandlerFunc) (bases map[string]string, tok string) {
	t.Helper()
	h := newHarness(t)
	port := portOf(t, atiende(t, app))
	h.g.apps["hola"] = appSpec{Name: "hola", Port: port}
	h.g.apps["dossier"] = appSpec{Name: "dossier", Port: port, Site: &siteSpec{Listen: "127.0.0.1:0", PublicPort: 8443}}
	site := httptest.NewServer(h.g.siteHandler("dossier"))
	t.Cleanup(site.Close)
	tok, err := h.g.tokens.create("agente", "", []string{"hola", "dossier"}, 0)
	if err != nil {
		t.Fatal(err)
	}
	return map[string]string{"puerto normal": h.gw.URL + "/hola", "puerto propio": site.URL}, tok
}

// pideGzip pide como un navegador que llega por Tailscale; cab cambia o quita
// (vacías) cabeceras. No descomprime.
func pideGzip(t *testing.T, method, url string, cab map[string]string) *http.Response {
	t.Helper()
	req, _ := http.NewRequest(method, url, nil)
	req.Header.Set("Accept-Encoding", "gzip, deflate, br, zstd")
	req.Header.Set("X-Forwarded-For", "203.0.113.7")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	for k, v := range cab {
		req.Header.Set(k, v)
		if v == "" {
			req.Header.Del(k)
		}
	}
	resp, err := http.DefaultTransport.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	return resp
}

func descomprime(t *testing.T, r io.Reader) string {
	t.Helper()
	z, err := gzip.NewReader(r)
	if err != nil {
		t.Fatal(err)
	}
	b, err := io.ReadAll(z)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestQueSeComprime(t *testing.T) {
	bases, tok := conDosPuertos(t, appConTodo(t))
	sin := func(k, v string) map[string]string { return map[string]string{k: v} }
	for _, c := range []struct {
		ruta, tipo, method string
		cab                map[string]string
		gzip, vary         bool
	}{
		{"/trozos", "text/html; charset=utf-8", "GET", nil, true, true},
		{"/estatico", "text/css", "GET", nil, true, true},
		{"/estatico", "text/javascript; charset=utf-8", "GET", nil, true, true},
		{"/estatico", "image/svg+xml", "GET", nil, true, true},
		{"/estatico", "application/manifest+json", "GET", nil, true, true},
		{"/trozos", "application/json", "POST", nil, true, true},
		{"/varia", "text/html", "GET", nil, true, true},

		{"/trozos", "text/event-stream", "GET", nil, false, false},
		{"/estatico", "image/png", "GET", nil, false, false},
		{"/estatico", "application/epub+zip", "GET", nil, false, false},
		{"/estatico", "text/calendar", "GET", nil, false, false},
		{"/ya", "text/html", "GET", nil, true, false}, // el gzip es el de la app
		{"/sin-tocar", "text/html", "GET", nil, false, false},
		{"/corta", "text/html", "GET", nil, false, true},
		{"/estatico", "text/css", "HEAD", nil, false, true},
		{"/estatico", "text/css", "GET", sin("Range", "bytes=0-99"), false, false},
		{"/trozos", "text/html", "GET", sin("Accept-Encoding", "gzip;q=0, *"), false, true},
		{"/trozos", "text/html", "GET", sin("Accept-Encoding", "br"), false, true},
		// CardDAV y CalDAV.
		{"/trozos", "application/xml; charset=utf-8", "PROPFIND", nil, false, true},
		{"/trozos", "text/xml", "REPORT", nil, false, true},
		// BREACH: lo que se pide desde otra web o desde el otro puerto.
		{"/trozos", "text/html", "GET", sin("Sec-Fetch-Site", "cross-site"), false, true},
		{"/trozos", "text/html", "GET", sin("Sec-Fetch-Site", "same-site"), false, true},
		// El asistente, desde el propio móvil.
		{"/trozos", "application/json", "GET", sin("X-Forwarded-For", ""), false, true},
	} {
		for puerto, base := range bases {
			nombre := fmt.Sprintf("%s: %s %s %s %v", puerto, c.method, c.ruta, c.tipo, c.cab)
			cab := map[string]string{"Authorization": "Bearer " + tok}
			for k, v := range c.cab {
				cab[k] = v
			}
			resp := pideGzip(t, c.method, base+c.ruta+"?t="+url.QueryEscape(c.tipo), cab)
			b, err := io.ReadAll(resp.Body)
			if err != nil {
				t.Fatalf("%s: %v", nombre, err)
			}
			if got := resp.Header.Get("Content-Encoding") == "gzip"; got != c.gzip {
				t.Errorf("%s: comprimida=%v", nombre, got)
				continue
			}
			varia := strings.ToLower(strings.Join(resp.Header.Values("Vary"), ","))
			if strings.Count(varia, "accept-encoding") != map[bool]int{true: 1}[c.vary] {
				t.Errorf("%s: Vary %q", nombre, varia)
			}
			if c.gzip {
				if got := descomprime(t, bytes.NewReader(b)); got != textoLargo {
					t.Errorf("%s: llegan %d bytes de %d", nombre, len(got), len(textoLargo))
				}
				if len(b)*4 > len(textoLargo) {
					t.Errorf("%s: %d bytes de %d", nombre, len(b), len(textoLargo))
				}
				if n := resp.ContentLength; n >= 0 && n != int64(len(b)) {
					t.Errorf("%s: Content-Length %d para %d bytes", nombre, n, len(b))
				}
			} else if c.ruta == "/estatico" && c.method == "GET" && c.cab == nil && resp.ContentLength != int64(len(textoLargo)) {
				t.Errorf("%s: Content-Length %d", nombre, resp.ContentLength)
			}
		}
	}
}

// Quien tiene la versión comprimida recibe su 304, compare la app como compare,
// y sus rangos no se mezclan con los de la otra.
func TestETagComprimido(t *testing.T) {
	bases, tok := conDosPuertos(t, appConTodo(t))
	base := bases["puerto normal"]
	auth := "Bearer " + tok
	for ruta, quiero := range map[string]string{"/estatico": `W/"abc-gz"`, "/exacto": `W/"def-gz"`} {
		resp := pideGzip(t, "GET", base+ruta+"?t=text/css", map[string]string{"Authorization": auth})
		if got := resp.Header.Get("ETag"); got != quiero || resp.Header.Get("Accept-Ranges") != "" {
			t.Fatalf("%s: ETag %q, Accept-Ranges %q", ruta, got, resp.Header.Get("Accept-Ranges"))
		}
		resp = pideGzip(t, "GET", base+ruta+"?t=text/css", map[string]string{"Authorization": auth, "If-None-Match": quiero})
		b, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != http.StatusNotModified || resp.Header.Get("ETag") != quiero || len(b) != 0 || resp.Header.Get("Vary") != "Accept-Encoding" {
			t.Fatalf("%s con su ETag: %d %v", ruta, resp.StatusCode, resp.Header)
		}
	}
	// El de siempre sigue valiendo, y vuelve sin marcar.
	resp := pideGzip(t, "GET", base+"/estatico?t=text/css", map[string]string{"Authorization": auth, "If-None-Match": `"abc"`})
	if resp.StatusCode != http.StatusNotModified || resp.Header.Get("ETag") != `"abc"` {
		t.Fatalf("ETag sin comprimir: %d %q", resp.StatusCode, resp.Header.Get("ETag"))
	}
	// Uno débil de la app se queda como está.
	resp = pideGzip(t, "GET", base+"/debil?t=text/css", map[string]string{"Authorization": auth})
	if resp.Header.Get("Content-Encoding") != "gzip" || resp.Header.Get("ETag") != `W/"x"` {
		t.Fatalf("ETag débil: %v", resp.Header)
	}
	// Seguir una descarga a medias de la comprimida: entera y sin comprimir.
	resp = pideGzip(t, "GET", base+"/estatico?t=text/css", map[string]string{"Authorization": auth, "Range": "bytes=100-", "If-Range": `W/"abc-gz"`})
	if b, _ := io.ReadAll(resp.Body); resp.StatusCode != http.StatusOK || string(b) != textoLargo {
		t.Fatalf("If-Range: %d, %d bytes", resp.StatusCode, len(b))
	}
}

// Lo que la app manda por partes llega por partes.
func TestComprimidaPorPartes(t *testing.T) {
	bases, tok := conDosPuertos(t, appConTodo(t))
	for puerto, base := range bases {
		desde := time.Now()
		resp := pideGzip(t, "GET", base+"/partes?t=text/html", map[string]string{"Authorization": "Bearer " + tok})
		if resp.Header.Get("Content-Encoding") != "gzip" {
			t.Fatalf("%s: sin comprimir", puerto)
		}
		llega := make(chan string, 1)
		go func() {
			z, err := gzip.NewReader(bufio.NewReader(resp.Body))
			if err != nil {
				llega <- err.Error()
				return
			}
			b := make([]byte, 100)
			n, _ := z.Read(b)
			llega <- string(b[:n])
		}()
		select {
		case got := <-llega:
			if d := time.Since(desde); got != "primero" || d > 3*time.Second {
				t.Fatalf("%s: %q en %v", puerto, got, d)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("%s: la primera parte no llega hasta el final", puerto)
		}
		resp.Body.Close()
	}
}

// Una respuesta que la app corta a medias no puede parecer completa, y el hueco
// se devuelve.
func TestComprimidaCortada(t *testing.T) {
	bases, tok := conDosPuertos(t, appConTodo(t))
	for range maxGzip + 2 {
		resp := pideGzip(t, "GET", bases["puerto normal"]+"/rota?t=text/html", map[string]string{"Authorization": "Bearer " + tok})
		if resp.Header.Get("Content-Encoding") != "gzip" {
			t.Fatal("no se comprime: no quedan huecos")
		}
		if z, err := gzip.NewReader(resp.Body); err == nil {
			if _, err := io.ReadAll(z); err == nil {
				t.Fatal("la respuesta cortada parece entera")
			}
		}
	}
}

// Ni aunque el cliente no vea que se ha cortado la conexión.
func TestComprimidaCortadaSinFinal(t *testing.T) {
	r := httptest.NewRequest("GET", "/", nil)
	r.Header.Set("Accept-Encoding", "gzip")
	r.RemoteAddr = "203.0.113.7:1234"
	w := httptest.NewRecorder()
	func() {
		defer func() { recover() }()
		comprimir(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/html")
			io.WriteString(w, textoLargo)
			panic(http.ErrAbortHandler)
		})).ServeHTTP(w, r)
	}()
	if w.Header().Get("Content-Encoding") != "gzip" {
		t.Fatal("sin comprimir")
	}
	if z, err := gzip.NewReader(w.Body); err == nil {
		if _, err := io.ReadAll(z); err == nil {
			t.Fatal("la respuesta cortada parece entera")
		}
	}
}

// Con todos los huecos ocupados se responde sin comprimir, no se espera.
func TestHuecosDeCompresion(t *testing.T) {
	bases, tok := conDosPuertos(t, appConTodo(t))
	for range maxGzip {
		huecosGzip <- struct{}{}
	}
	defer func() {
		for range maxGzip {
			<-huecosGzip
		}
	}()
	resp := pideGzip(t, "GET", bases["puerto normal"]+"/trozos?t=text/html", map[string]string{"Authorization": "Bearer " + tok})
	if b, _ := io.ReadAll(resp.Body); resp.Header.Get("Content-Encoding") != "" || string(b) != textoLargo {
		t.Fatalf("sin huecos: %q, %d bytes", resp.Header.Get("Content-Encoding"), len(b))
	}
}

// Las páginas de la pasarela van comprimidas y cada una lleva el token CSRF
// tapado de otra forma; el formulario lo acepta.
func TestCSRFTapado(t *testing.T) {
	h := newHarness(t)
	c := h.client()
	h.login(t, c)
	h.appLogin(t, c, "ana", []string{"hola"}, "usuario")
	u, _ := url.Parse(h.gw.URL)
	var cookies []string
	for _, ck := range c.Jar.Cookies(u) {
		cookies = append(cookies, ck.Name+"="+ck.Value)
	}
	reCSRF := regexp.MustCompile(`name="csrf" value="([^"]+)"`)
	for ruta, s := range map[string]session{rutaAdministracion: h.g.sessions.list(time.Now())[0], "/hola/_cuenta": h.g.appSessions.list(time.Now())[0]} {
		vistos := map[string]bool{}
		for range 3 {
			resp := pideGzip(t, "GET", h.gw.URL+ruta, map[string]string{"Cookie": strings.Join(cookies, "; ")})
			if resp.StatusCode != 200 || resp.Header.Get("Content-Encoding") != "gzip" {
				t.Fatalf("%s: %d %q", ruta, resp.StatusCode, resp.Header.Get("Content-Encoding"))
			}
			page := descomprime(t, resp.Body)
			if strings.Contains(page, s.CSRF) {
				t.Fatalf("%s: el token CSRF va sin tapar en una página comprimida", ruta)
			}
			m := reCSRF.FindStringSubmatch(page)
			if m == nil || vistos[m[1]] {
				t.Fatalf("%s: token repetido o ausente: %v", ruta, m)
			}
			vistos[m[1]] = true
			if !s.csrfOK(m[1]) {
				t.Fatalf("%s: no acepta su propio token", ruta)
			}
		}
	}
	s := h.g.sessions.list(time.Now())[0]
	for _, malo := range []string{"", "x", taparCSRF("otro"), taparCSRF(randomToken(24)), s.CSRF + "A"} {
		if s.csrfOK(malo) {
			t.Errorf("acepta %q", malo)
		}
	}
	if !s.csrfOK(s.CSRF) {
		t.Error("no acepta el de una página abierta antes de actualizar")
	}
	if vacia := (&session{}); vacia.csrfOK("") || (*session)(nil).csrfOK("") {
		t.Error("una sesión sin token acepta un formulario sin él")
	}
}

// Los ficheros propios: guardados para siempre con su hash, y con ETag.
func TestEstaticos(t *testing.T) {
	h := newHarness(t)
	get := func(ruta string, cab map[string]string) *http.Response {
		return pideGzip(t, "GET", h.gw.URL+ruta, cab)
	}
	for nombre, e := range estaticos() {
		if e.tipo == "" {
			t.Errorf("%s: sin tipo", nombre)
		}
	}
	page, _ := io.ReadAll(get("/login", map[string]string{"Accept-Encoding": ""}).Body)
	inicio := regexp.MustCompile(`/static/[0-9a-f]{12}/app\.css`).FindString(string(page))
	if inicio == "" {
		t.Fatalf("la página no enlaza los estilos con su hash: %s", page)
	}
	panel := urlEstatico("/static", "app.css")
	if panel == inicio {
		t.Fatal("Administración y el inicio tienen la misma hoja")
	}
	// Tres sitios de donde salen, y a cada dirección, la suya.
	for css, dice := range map[string]string{inicio: ".puerta", panel: ".sec-head", urlEstatico("/static", "fallo.css"): ".fallo-sola"} {
		resp := get(css, nil)
		if got := descomprime(t, resp.Body); resp.Header.Get("Cache-Control") != "public, max-age=31536000, immutable" || !strings.Contains(got, dice) {
			t.Fatalf("%s: %v", css, resp.Header)
		}
		if r := get(css, map[string]string{"If-None-Match": resp.Header.Get("ETag")}); r.StatusCode != http.StatusNotModified {
			t.Fatalf("%s con su ETag: %d", css, r.StatusCode)
		}
	}
	// Las páginas que se quedaron abiertas con otra versión siguen teniendo hoja.
	for _, ruta := range []string{"/static/fallo.css?v=de-otra-version", "/static/0123456789ab/app.css", "/static/app.css?v=de-otra-version"} {
		if r := get(ruta, nil); r.StatusCode != 200 || r.Header.Get("Cache-Control") != "no-cache" {
			t.Fatalf("%s: %d %q", ruta, r.StatusCode, r.Header.Get("Cache-Control"))
		}
	}
	if r := get("/static/icon-192.png", nil); r.Header.Get("Content-Type") != "image/png" || r.Header.Get("ETag") == "" || r.Header.Get("Content-Encoding") != "" {
		t.Fatalf("icono: %v", r.Header)
	}
	for _, ruta := range []string{"/static/", "/static/no-existe", "/static/../login.html"} {
		if r := get(ruta, nil); r.StatusCode == 200 {
			t.Errorf("%s: %d", ruta, r.StatusCode)
		}
	}
}
