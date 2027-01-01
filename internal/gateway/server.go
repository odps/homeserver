package gateway

import (
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"html/template"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"homeserver/platform/httpx"
	"homeserver/platform/identidad"
	"homeserver/platform/servicios"
	"homeserver/platform/ui"
)

const cookieName = "__Host-hs_session"

// Rutas propias de la pasarela; ninguna app puede llamarse así.
var reserved = map[string]bool{"static": true, "login": true, "logout": true, "panel": true, "healthz": true, "_hs": true, "administracion": true, "api": true, "avisos": true, "hub": true, "_app": true, "descargas": true}

//go:embed web
var webFS embed.FS

var templates = sync.OnceValue(func() *template.Template {
	return template.Must(template.New("").Funcs(template.FuncMap{
		"since":  func(t time.Time) string { return humanDuration(time.Since(t)) },
		"date":   func(t time.Time) string { return t.Local().Format("02/01 15:04") },
		"day":    func(t time.Time) string { return t.In(madrid).Format("02/01/2006") },
		"short":  func(s string) string { return truncate(s, 60) },
		"join":   strings.Join,
		"miles":  miles,
		"static": urlEstatico,
		"inc":    func(n int) int { return n + 1 },
	}).ParseFS(webFS, "web/*.html"))
})

// miles escribe un número con puntos: 1.234.567.
func miles(n int64) string {
	s := strconv.FormatInt(n, 10)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "." + s[i:]
	}
	return s
}

type appSpec struct {
	Name string `json:"name"`
	Port int    `json:"port"`
	// MaxUploadMB es lo que admite la app en una subida. Si pasa de 32, tiene
	// además plazos largos, para subir y descargar ficheros grandes con datos
	// móviles. Las rutas que suben ficheros están en uploads (limiteCuerpo).
	MaxUploadMB int    `json:"max_upload_mb"`
	Title       string `json:"title"`
	// Site: la app se sirve entera en su propio puerto (site.go).
	Site *siteSpec `json:"site,omitempty"`
	// Kind "node": una app de otro repositorio (Dossier), con su propia
	// comprobación de salud en /api/health.
	Kind string `json:"kind,omitempty"`
	// Hidden: no se ofrece (ni tarjeta en el panel ni casilla al crear una
	// cuenta), pero se sigue vigilando y quien la tenga puede abrirla.
	Hidden bool `json:"hidden,omitempty"`
	// Inside: la app se ve dentro de otra («habitos», en «agenda»). Quien tiene las dos no ve su
	// tarjeta. En todo lo demás es una app más: su puerto, sus datos, su permiso y sus avisos.
	Inside string `json:"inside,omitempty"`
}

// healthPath es dónde responde la app si está bien.
func (a appSpec) healthPath() string {
	if a.Kind == "node" {
		return "/api/health"
	}
	return "/health"
}

const (
	largeUploadMB = 32 // más que esto: plazos largos
	bodyMargin    = 6  // MB para lo que acompaña al fichero (portada de 5 MB, datos)
	formLimit     = 1 << 20
)

// uploadRoute es una ruta que admite más que un formulario.
type uploadRoute struct {
	method, path string // path, como en path.Match; con «/» al final, por prefijo
	mb           int    // 0: max_upload_mb de la app
}

// uploads son las rutas de cada app que reciben más de 1 MB: al resto no le
// hace falta y así nadie puede hacer que una app lea 40 MB. Los topes van un
// poco por encima de los de la app, para que el error lo dé ella con su página.
var uploads = map[string][]uploadRoute{
	"libros": {
		{"POST", "/api/books", 0},
		{"PUT", "/api/books/*/cover", 6}, // imágenes de 5 MB
	},
	"entreno": {
		{"POST", "/importar", 6}, // un fichero de 5 MB
		{"POST", "/fotos", 20},   // fotos de 15 MB
	},
	"papeles": { // ficheros de 15 MB: varios desde la web, y de uno en uno desde el móvil
		{"POST", "/doc/*/archivo", 0},
		{"POST", "/api/v1/file.add", 17},
	},
	"agenda": {{"PUT", "/dav/", 4}}, // un contacto con foto, hasta 2 MB
	"asistente": { // un audio de 15 MB; el plazo largo es también para transcribirlo
		{"POST", "/chat/adjuntos", 17},
		{"POST", "/adjuntos", 17},
		{"POST", "/api/v1/chat.attach", 17},
	},
}

// limiteCuerpo es lo máximo que admite una app en una ruta (sin el prefijo de la
// app), en bytes. De una app con max_upload_mb y sin rutas en uploads (Dossier,
// de otro repositorio) no se sabe cuáles suben ficheros: vale para todas.
func limiteCuerpo(a appSpec, method, p string) int64 {
	own := int64(a.MaxUploadMB+bodyMargin) << 20
	routes, listed := uploads[a.Name]
	if !listed && a.MaxUploadMB > 0 {
		return own
	}
	if p == "/mcp" {
		return 4 << 20
	}
	i := rutaDeSubida(routes, method, p)
	if i < 0 {
		return formLimit
	}
	if routes[i].mb == 0 {
		return own
	}
	return int64(routes[i].mb) << 20
}

// rutaDeSubida es la posición en routes de la que corresponde; -1, ninguna.
func rutaDeSubida(routes []uploadRoute, method, p string) int {
	return slices.IndexFunc(routes, func(u uploadRoute) bool {
		ok, _ := path.Match(u.path, p)
		return u.method == method && (ok || strings.HasSuffix(u.path, "/") && strings.HasPrefix(p, u.path))
	})
}

// limitarCuerpo pone el límite. Si el cliente ya dice que se pasa, contesta 413
// sin molestar a la app; si no lo dice, se corta al pasarse (appNoResponde).
func (g *gateway) limitarCuerpo(w http.ResponseWriter, r *http.Request, limit int64) bool {
	if r.ContentLength > limit {
		g.demasiadoGrande(w, r, limit)
		return false
	}
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	return true
}

// catalogo es lo que dice apps.json.
type catalogo struct {
	apps      map[string]appSpec // sin las retiradas
	retiradas []string
	unidades  []servicios.Unit // sus apps, también sin las retiradas
}

func loadApps(path string) (catalogo, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return catalogo{}, err
	}
	var m struct {
		Apps []struct {
			appSpec
			// Retired: no corre ni se ofrece, pero sus datos siguen ahí. Para la
			// pasarela es como si no existiera; solo recuerda su nombre.
			Retired bool `json:"retired"`
		} `json:"apps"`
		Units []servicios.Unit `json:"units"`
	}
	if err := json.Unmarshal(b, &m); err != nil {
		return catalogo{}, fmt.Errorf("%s: %w", path, err)
	}
	c := catalogo{apps: map[string]appSpec{}, unidades: m.Units}
	for _, a := range m.Apps {
		switch {
		case reserved[a.Name]:
		case a.Retired:
			c.retiradas = append(c.retiradas, a.Name)
		default:
			c.apps[a.Name] = a.appSpec
		}
	}
	for i := range c.unidades {
		u := &c.unidades[i]
		u.Apps = slices.DeleteFunc(u.Apps, func(name string) bool { _, ok := c.apps[name]; return !ok })
	}
	return c, nil
}

type gateway struct {
	passwordHash string
	recovery     *recoveryStore // los códigos de recuperación de Administración
	sessions     *sessionStore  // las de /login, que solo abren Administración
	appSessions  *sessionStore  // las de las cuentas
	users        *userStore
	panelLogins  *loginLimits
	appLogins    *loginLimits
	passChanges  *backoff // contraseña actual al cambiarla, por sesión
	masCodigos   *limiter // códigos de recuperación nuevos, por sesión
	apiLimite    *limiter // peticiones a la API, por token o por cuenta (api.go)
	cuentas      *cuentaStore
	pasos        *pasos              // entradas a medio hacer (entrar.go)
	codigos      *limiteCodigos      // códigos de verificación, por cuenta (factor.go)
	confirma     *backoff            // y, al confirmar, por sesión
	firma        *identidad.Firmante // la identidad para las apps; nil en los tests: no se firma
	tokens       *tokenStore
	apps         map[string]appSpec
	retiradas    []string         // las que apps.json da por retiradas: aquí no existen
	unidades     []servicios.Unit // qué apps comparten proceso (unidades.go)
	audit        *auditLog
	log          *slog.Logger
	srvDir       string
	svDir        string
	slowPhone    cached[phoneStatus]
	exportando   sync.Mutex                                       // una descarga de «Exportar mis datos» a la vez (exportar.go)
	aperturas    *aperturas                                       // cuántas veces se abre cada app (aperturas.go); nil: no se cuentan
	proc         string                                           // en los tests, en vez de /proc (memoria.go)
	estados      estadosApps                                      // salud de las apps (system.go)
	hoy          hoyGuardado                                      // la franja «Hoy» del inicio (hoy.go)
	alerts       *alerter                                         // los avisos, su bandeja y el push; nil en los tests que no los usan
	assistantMu  sync.Mutex                                       // cambios de claves.env y del token del asistente
	appKey       *appKey                                          // clave para las apps (proxykey.go); nil: no se manda
	parada       context.Context                                  // se cierra al parar (servir.go); nil en los tests que no paran
	plazos       *plazos                                          // sustituibles en los tests; nil: plazosNormales
	now          func() time.Time                                 // sustituible en los tests
	sv           func(context.Context, ...string) ([]byte, error) // la orden sv de runit, en los tests
}

func (g *gateway) clock() time.Time {
	if g.now != nil {
		return g.now()
	}
	return time.Now()
}

func (g *gateway) handler() http.Handler {
	// Si una plantilla o un fichero están mal, que no arranque.
	templates()
	estaticos()
	kitHub()
	kitPanel()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("ok\n")) })
	mux.Handle("GET /static/", servirEstaticos("/static/"))
	mux.HandleFunc("GET /login", g.loginPage)
	mux.HandleFunc("POST /login", g.login)
	mux.HandleFunc("POST /logout", g.sale)
	for _, p := range []string{"_login", "_codigo", "_confirmar", "_logout", "_reto", "_cuenta", "_cuenta/"} {
		mux.HandleFunc("/"+p, func(w http.ResponseWriter, r *http.Request) {
			if !g.rutasCuenta(w, r, strings.TrimPrefix(r.URL.Path, "/")) {
				g.noEncontrado(w, r)
			}
		})
	}
	g.rutasInicio(mux)
	g.rutasAvisos(mux)
	g.rutasApp(mux)
	mux.HandleFunc(rutaAPI, g.api)
	mux.Handle("/{app}", g.appAuth(http.HandlerFunc(g.addSlash)))
	mux.HandleFunc("/{app}/", g.appRoutes)
	normal := g.limitInflight(128, g.sameOrigin(mux))
	return g.conPlazos(func(p plazos) (time.Duration, time.Duration) { return p.cuerpo, p.respuesta },
		securityHeaders(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// Las apps preguntan por la clave también con la pasarela llena: no gasta un hueco.
			if r.URL.Path == identidad.Ruta {
				g.clavePublica(w, r)
				return
			}
			if strings.HasPrefix(r.URL.Path, rutaAPI) {
				r = comoAPI(r)
			}
			normal.ServeHTTP(w, r)
		})))
}

// gatewayCSP es estricta: la pasarela no carga nada de fuera ni scripts en línea.
const gatewayCSP = "default-src 'self'; img-src 'self' data:; style-src 'self'; script-src 'self'; " +
	"connect-src 'self'; manifest-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'"

// Lo que una página puede pedir al navegador. Todas las apps comparten origen, así que lo que
// se le permite al asistente en el navegador vale para todas: por eso las demás páginas siguen
// sin poder ni pedirlo.
const (
	sinPermisos  = "camera=(), microphone=(), geolocation=(), payment=(), usb=()"
	permisosChat = "camera=(), microphone=(self), geolocation=(self), payment=(), usb=()"
)

// securityHeaders se aplica a todo. Las apps pueden poner su propia CSP; si no
// la ponen, reciben una básica que impide incrustarlas y robar formularios.
func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Strict-Transport-Security", "max-age=31536000")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "same-origin")
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		h.Set("Permissions-Policy", sinPermisos)
		next.ServeHTTP(w, r)
	})
}

// limitInflight rechaza con 503 lo que pase de n peticiones simultáneas, para
// que una avalancha no tumbe el móvil.
func (g *gateway) limitInflight(n int, next http.Handler) http.Handler {
	slots := make(chan struct{}, n)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
			next.ServeHTTP(w, r)
		default:
			g.falla(w, r, http.StatusServiceUnavailable, "ocupado", fallo{
				What: "El servidor está ocupado", Text: "Tiene demasiadas peticiones a la vez. Espera un momento y prueba otra vez."})
		}
	})
}

// sameOrigin rechaza peticiones que cambian cosas (no GET/HEAD) cuando vienen
// de otra web con la cookie del navegador. Los clientes con token Bearer no
// envían cookies y quedan fuera de esta comprobación.
func (g *gateway) sameOrigin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		safe := r.Method == http.MethodGet || r.Method == http.MethodHead || r.Method == http.MethodOptions
		if !safe && !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") && !sameSite(r) {
			g.falla(w, r, http.StatusForbidden, "origen no permitido", fallo{
				What: "No se ha aceptado el envío",
				Text: "El navegador dice que venía de otra web, o no dice de dónde venía. Por seguridad no se ha hecho nada: ábrelo desde aquí y repítelo."})
			return
		}
		next.ServeHTTP(w, r)
	})
}

// sameSite usa Sec-Fetch-Site y Origin, que los navegadores ponen en todo POST.
// Un cliente sin ninguna de las dos (curl) no es un navegador engañado y pasa;
// sin cookie válida no podrá hacer nada.
func sameSite(r *http.Request) bool {
	if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" && site != "none" {
		return false
	}
	if origin := r.Header.Get("Origin"); origin != "" {
		u, err := url.Parse(origin)
		return err == nil && u.Host == r.Host
	}
	return true
}

type ctxKey int

const sessionKey ctxKey = 0

// sessionFrom es la sesión con la que se hace la petición.
func sessionFrom(r *http.Request) *session {
	s, _ := r.Context().Value(sessionKey).(*session)
	return s
}

func (g *gateway) render(w http.ResponseWriter, r *http.Request, name string, data any) {
	g.renderStatus(w, r, http.StatusOK, name, data)
}

// renderStatus pinta las páginas de Administración, con la carcasa común, y las que aún
// tienen la suya (los trozos del panel).
func (g *gateway) renderStatus(w http.ResponseWriter, r *http.Request, status int, name string, data any) {
	if d, ok := data.(ui.Data); ok {
		g.pinta(w, r, status, kitPanel(), name, d)
		return
	}
	g.manda(w, r, status, name, func(b *bytes.Buffer) error { return templates().ExecuteTemplate(b, name, data) })
}

// pinta es para las páginas con la carcasa común: las del inicio y las de Administración.
func (g *gateway) pinta(w http.ResponseWriter, r *http.Request, status int, k *ui.Kit, plantilla string, d ui.Data) {
	v, _ := g.visitaDe(r)
	k.Prepare(d, baseDe(r), v.Name)
	g.manda(w, r, status, plantilla, func(b *bytes.Buffer) error { return k.Execute(b, plantilla, d) })
}

// manda es para todas las páginas de la pasarela. Ninguna se guarda: enseñan sesiones,
// direcciones y claves recién creadas. Quien necesite otra CSP la pone antes.
func (g *gateway) manda(w http.ResponseWriter, r *http.Request, status int, name string, pinta func(*bytes.Buffer) error) {
	if w.Header().Get("Content-Security-Policy") == "" {
		w.Header().Set("Content-Security-Policy", gatewayCSP)
	}
	w.Header().Set("Cache-Control", "no-store")
	var page bytes.Buffer
	if err := pinta(&page); err != nil {
		g.log.Error("plantilla", "nombre", name, "err", err)
		http.Error(w, "no se ha podido preparar la página", http.StatusInternalServerError)
		return
	}
	comprimir(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Length", strconv.Itoa(page.Len()))
		w.WriteHeader(status)
		w.Write(page.Bytes())
	})).ServeHTTP(w, r)
}

// safeNext solo admite rutas locales, para no redirigir a otro dominio. Los
// navegadores quitan los tabuladores y saltos de línea de una dirección y leen
// «\» como «/»: «/<tab>/sitio» acabaría siendo «//sitio», otro dominio.
func safeNext(next string) string {
	if !strings.HasPrefix(next, "/") || strings.HasPrefix(next, "//") ||
		strings.Contains(next, `\`) || strings.ContainsFunc(next, unicode.IsControl) {
		return "/"
	}
	u, err := url.Parse(next)
	if err != nil || u.Scheme != "" || u.Host != "" || u.User != nil {
		return "/"
	}
	// Un «..» (también escrito %2e%2e) saldría de la app que comprueba nextDe. Un navegador nunca manda uno: los resuelve antes.
	for seg := range strings.SplitSeq(u.Path, "/") {
		if seg == "." || seg == ".." {
			return "/"
		}
	}
	return next
}

// rutaDe es la ruta de un next ya validado, sin %xx ni la consulta.
func rutaDe(next string) string {
	u, err := url.Parse(next)
	if err != nil {
		return "/"
	}
	return u.Path
}

func (g *gateway) addSlash(w http.ResponseWriter, r *http.Request) {
	if _, ok := g.apps[r.PathValue("app")]; !ok {
		g.noEncontrado(w, r)
		return
	}
	http.Redirect(w, r, r.URL.Path+"/", http.StatusMovedPermanently)
}

// proxy reenvía /<app>/resto a 127.0.0.1:<puerto>/resto.
func (g *gateway) proxy(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("app")
	a, ok := g.apps[name]
	if !ok {
		g.noEncontrado(w, r)
		return
	}
	prefix := "/" + name
	ruta := strings.TrimPrefix(r.URL.Path, prefix)
	if !g.limitarCuerpo(w, r, limiteCuerpo(a, r.Method, ruta)) {
		return
	}
	if a.MaxUploadMB > largeUploadMB {
		plazoDe(r).ampliar(g.limites().grande)
	} else if rutaDeSubida(uploads[name], r.Method, ruta) >= 0 {
		plazoDe(r).ampliar(g.limites().subida)
	}
	g.apuntaApertura(r, name)
	target := &url.URL{Scheme: "http", Host: fmt.Sprintf("127.0.0.1:%d", a.Port)}
	rp := &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(target)
			pr.Out.URL.Path = strings.TrimPrefix(r.URL.Path, prefix)
			pr.Out.URL.RawPath = ""
			pr.SetXForwarded()
			pr.Out.Header.Set("X-Forwarded-Prefix", prefix)
			g.sinCredenciales(pr.Out, name, r)
		},
		ModifyResponse: func(resp *http.Response) error {
			if esAPI(r) {
				err := respuestaAPI(resp, r)
				if err == nil && g.noGuardar(name, r) {
					resp.Header.Set("Cache-Control", "private, no-store")
				}
				return err
			}
			if esFlujo(resp) {
				plazoDe(r).abrirFlujo()
			}
			if !strings.HasPrefix(ruta, "/static/") && g.noGuardar(name, r) {
				resp.Header.Set("Cache-Control", "private, no-store")
			}
			// Las redirecciones absolutas de la app («/x») se corrigen al prefijo.
			if loc := resp.Header.Get("Location"); strings.HasPrefix(loc, "/") && !strings.HasPrefix(loc, "//") {
				resp.Header.Set("Location", g.vuelve(resp, name, r)+loc)
			}
			resp.Header.Del(httpx.VuelveHeader)
			if resp.Header.Get("Content-Security-Policy") == "" {
				resp.Header.Set("Content-Security-Policy", "frame-ancestors 'none'; base-uri 'self'; form-action 'self'")
			}
			if mt, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type")); name == "asistente" && mt == "text/html" {
				w.Header().Set("Permissions-Policy", permisosChat)
			}
			return nil
		},
		ErrorHandler: g.appNoResponde(name, r),
		BufferPool:   trozosProxy,
	}
	comprimir(rp).ServeHTTP(&escritor{w, plazoDe(r)}, r)
	if q, _ := quienDe(r); !soloLee(r) {
		g.hoy.olvida(q.User, name)
	}
}

// clientIP usa X-Forwarded-For cuando la petición llega de un proxy local
// (Tailscale Funnel); si no, la dirección de la conexión.
func clientIP(r *http.Request) string {
	host, _, _ := net.SplitHostPort(r.RemoteAddr)
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
			parts := strings.Split(xff, ",")
			return strings.TrimSpace(parts[len(parts)-1])
		}
	}
	return host
}
