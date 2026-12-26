package gateway

import (
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"html/template"
	"log/slog"
	"math"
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

	"homeserver/platform/servicios"
)

const cookieName = "__Host-hs_session"

// Rutas propias de la pasarela; ninguna app puede llamarse así.
var reserved = map[string]bool{"static": true, "login": true, "logout": true, "panel": true, "healthz": true, "_hs": true}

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
	"papeles": {{"POST", "/doc/*/archivo", 0}}, // ficheros de 15 MB
	"agenda":  {{"PUT", "/dav/", 4}},           // un contacto con foto, hasta 2 MB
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
	totp         *totpVerifier // nil: TOTP sin configurar, no se puede entrar
	recovery     *recoveryStore
	sessions     *sessionStore // panel (administrador)
	appSessions  *sessionStore // cuentas de las apps
	users        *userStore
	panelLogins  *loginLimits
	appLogins    *loginLimits
	passChanges  *backoff // contraseña actual al cambiarla, por sesión
	tokens       *tokenStore
	apps         map[string]appSpec
	retiradas    []string         // las que apps.json da por retiradas: aquí no existen
	unidades     []servicios.Unit // qué apps comparten proceso (unidades.go)
	audit        *auditLog
	log          *slog.Logger
	srvDir       string
	svDir        string
	slowPhone    cached[phoneStatus]
	estados      estadosApps                                      // salud de las apps (system.go)
	alerts       *alerter                                         // avisos por Telegram; nil en los tests que no los usan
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
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("ok\n")) })
	mux.Handle("GET /static/", servirEstaticos("/static/"))
	mux.HandleFunc("GET /login", g.loginPage)
	mux.HandleFunc("POST /login", g.login)
	mux.Handle("POST /logout", g.session(http.HandlerFunc(g.logout)))
	mux.Handle("GET /{$}", g.session(http.HandlerFunc(g.dashboard)))
	mux.Handle("GET /panel/frag/{section}", g.session(http.HandlerFunc(g.fragment)))
	mux.Handle("POST /panel/restart", g.session(g.csrf(http.HandlerFunc(g.restart))))
	mux.Handle("POST /panel/sessions/revoke", g.session(g.csrf(http.HandlerFunc(g.revokeSession))))
	mux.Handle("POST /panel/tokens", g.session(g.csrf(http.HandlerFunc(g.createToken))))
	mux.Handle("POST /panel/tokens/revoke", g.session(g.csrf(http.HandlerFunc(g.revokeToken))))
	mux.Handle("POST /panel/users", g.session(g.csrf(http.HandlerFunc(g.userAction))))
	mux.Handle("POST /panel/asistente", g.session(g.csrf(http.HandlerFunc(g.assistantAction))))
	mux.Handle("POST /panel/avisos", g.session(g.csrf(http.HandlerFunc(g.alertsAction))))
	mux.Handle("POST /panel/copias", g.session(g.csrf(http.HandlerFunc(g.backupAction))))
	mux.Handle("GET "+rutaPaginaFlujo, g.session(http.HandlerFunc(g.paginaFlujo)))
	mux.Handle("/{app}", g.appAuth(http.HandlerFunc(g.addSlash)))
	mux.HandleFunc("/{app}/", g.appRoutes)
	normal := g.limitInflight(128, g.sameOrigin(mux))
	flujo := g.sameOrigin(g.session(g.flujoPrueba()))
	return g.conPlazos(func(p plazos) (time.Duration, time.Duration) { return p.cuerpo, p.respuesta },
		securityHeaders(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// El flujo de prueba dura media hora: no gasta uno de los 128 huecos.
			if r.Method == http.MethodGet && r.URL.Path == rutaFlujo {
				flujo.ServeHTTP(w, r)
				return
			}
			normal.ServeHTTP(w, r)
		})))
}

// gatewayCSP es estricta: la pasarela no carga nada de fuera ni scripts en línea.
const gatewayCSP = "default-src 'self'; img-src 'self' data:; style-src 'self'; script-src 'self'; " +
	"connect-src 'self'; manifest-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'"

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
		h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=(), payment=(), usb=()")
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

// session exige una sesión web válida (el panel no acepta tokens).
func (g *gateway) session(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if sess, ok := g.currentSession(r); ok {
			next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), sessionKey, sess)))
			return
		}
		g.denied(w, r)
	})
}

func (g *gateway) currentSession(r *http.Request) (*session, bool) {
	c, err := r.Cookie(cookieName)
	if err != nil {
		return nil, false
	}
	return g.sessions.get(c.Value, clientIP(r), g.clock())
}

func sessionFrom(r *http.Request) *session {
	s, _ := r.Context().Value(sessionKey).(*session)
	return s
}

func (g *gateway) denied(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet && strings.Contains(r.Header.Get("Accept"), "text/html") {
		http.Redirect(w, r, "/login?next="+url.QueryEscape(r.URL.RequestURI()), http.StatusSeeOther)
		return
	}
	w.Header().Set("WWW-Authenticate", `Bearer realm="homeserver"`)
	http.Error(w, "no autorizado", http.StatusUnauthorized)
}

// csrf exige el token de la sesión en los formularios del panel.
func (g *gateway) csrf(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
		if !sessionFrom(r).csrfOK(r.FormValue("csrf")) {
			g.formularioCaducado(w, r, fallo{Panel: true})
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (g *gateway) render(w http.ResponseWriter, r *http.Request, name string, data any) {
	g.renderStatus(w, r, http.StatusOK, name, data)
}

// renderStatus es para todas las páginas de la pasarela. Ninguna se guarda: el
// panel y la cuenta enseñan sesiones, direcciones y claves recién creadas.
func (g *gateway) renderStatus(w http.ResponseWriter, r *http.Request, status int, name string, data any) {
	w.Header().Set("Content-Security-Policy", gatewayCSP)
	w.Header().Set("Cache-Control", "no-store")
	var page bytes.Buffer
	if err := templates().ExecuteTemplate(&page, name, data); err != nil {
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

func (g *gateway) loginPage(w http.ResponseWriter, r *http.Request) {
	if _, ok := g.currentSession(r); ok {
		http.Redirect(w, r, safeNext(r.URL.Query().Get("next")), http.StatusSeeOther)
		return
	}
	g.render(w, r, "login.html", map[string]any{"Next": safeNext(r.URL.Query().Get("next")), "NoTOTP": g.totp == nil})
}

func (g *gateway) login(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 4<<10)
	ip, now := clientIP(r), g.clock()
	next := safeNext(r.FormValue("next"))
	fail := func(status int, msg string) {
		g.renderStatus(w, r, status, "login.html", map[string]any{"Next": next, "Error": msg, "NoTOTP": g.totp == nil})
	}
	if g.totp == nil {
		fail(http.StatusServiceUnavailable, "Falta configurar el segundo factor (gateway totp).")
		return
	}
	try, wait, tell := g.panelLogins.reserve("", ip, g.sessions.knownIP("", ip, now), now)
	if try == nil {
		if tell {
			g.audit.add("login_bloqueado", ip, nil)
		}
		fail(http.StatusTooManyRequests, tooMany(w, wait))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	okPass, err := checkPassword(ctx, g.passwordHash, r.FormValue("password"))
	if err != nil {
		try.undo()
		fail(http.StatusServiceUnavailable, "Servidor ocupado, inténtalo de nuevo.")
		return
	}
	code := strings.TrimSpace(r.FormValue("code"))
	how := "totp"
	okCode := okPass && g.totp.verify(code, now)
	if okPass && !okCode && strings.Contains(code, "-") && g.recovery.use(code) {
		okCode, how = true, "recuperación"
	}
	if !okPass || !okCode {
		reason := "contraseña"
		if okPass {
			reason = "código"
		}
		g.audit.add("login_fallido", ip, map[string]string{"motivo": reason})
		fail(http.StatusUnauthorized, "Contraseña o código incorrectos.")
		return
	}
	try.good()
	cookie, _, err := g.sessions.create("", ip, r.UserAgent(), now)
	if err != nil {
		fail(http.StatusInternalServerError, "No se pudo crear la sesión.")
		return
	}
	detail := map[string]string{"factor": how}
	if how == "recuperación" {
		detail["quedan"] = fmt.Sprint(g.recovery.remaining())
	}
	g.audit.add("login", ip, detail)
	http.SetCookie(w, &http.Cookie{
		Name: cookieName, Value: cookie, Path: "/",
		MaxAge: int(sessionTTL.Seconds()), HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode,
	})
	http.Redirect(w, r, next, http.StatusSeeOther)
}

// tooMany es el mensaje para quien tiene que esperar antes de probar otra vez.
func tooMany(w http.ResponseWriter, wait time.Duration) string {
	min := int(math.Ceil(wait.Minutes()))
	w.Header().Set("Retry-After", strconv.Itoa(min*60))
	return fmt.Sprintf("Demasiados intentos. Prueba dentro de %d %s.", min, plural(min, "minuto", "minutos"))
}

func (g *gateway) logout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(cookieName); err == nil {
		g.sessions.revokeCookie(c.Value, g.clock())
	}
	g.audit.add("logout", clientIP(r), nil)
	http.SetCookie(w, &http.Cookie{Name: cookieName, Path: "/", MaxAge: -1, HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode})
	http.Redirect(w, r, "/login", http.StatusSeeOther)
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
	// Un «..» (también escrito %2e%2e) saldría de la app que comprueban appNext
	// y nextFor. Un navegador nunca manda uno: los resuelve antes.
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
	target := &url.URL{Scheme: "http", Host: fmt.Sprintf("127.0.0.1:%d", a.Port)}
	rp := &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(target)
			pr.Out.URL.Path = strings.TrimPrefix(r.URL.Path, prefix)
			pr.Out.URL.RawPath = ""
			pr.SetXForwarded()
			pr.Out.Header.Set("X-Forwarded-Prefix", prefix)
			for _, h := range authHeaders {
				pr.Out.Header.Set(h, r.Header.Get(h))
			}
			g.signApp(pr.Out.Header)
			// Las credenciales de la pasarela no llegan a las apps.
			pr.Out.Header.Del("Authorization")
			removeCookie(pr.Out, cookieName)
			removeCookie(pr.Out, appCookie)
		},
		ModifyResponse: func(resp *http.Response) error {
			if esFlujo(resp) {
				plazoDe(r).abrirFlujo()
			}
			// Las redirecciones absolutas de la app («/x») se corrigen al prefijo.
			if loc := resp.Header.Get("Location"); strings.HasPrefix(loc, "/") && !strings.HasPrefix(loc, "//") {
				resp.Header.Set("Location", prefix+loc)
			}
			if resp.Header.Get("Content-Security-Policy") == "" {
				resp.Header.Set("Content-Security-Policy", "frame-ancestors 'none'; base-uri 'self'; form-action 'self'")
			}
			return nil
		},
		ErrorHandler: g.appNoResponde(name, r),
		BufferPool:   trozosProxy,
	}
	comprimir(rp).ServeHTTP(&escritor{w, plazoDe(r)}, r)
}

func removeCookie(r *http.Request, name string) {
	cookies := r.Cookies()
	r.Header.Del("Cookie")
	for _, c := range cookies {
		if c.Name != name {
			r.AddCookie(c)
		}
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
