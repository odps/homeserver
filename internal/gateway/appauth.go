package gateway

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"homeserver/platform/proxykey"
)

// Acceso a las apps con cuentas propias (sin 2FA) y sesiones largas. Es un
// ámbito aparte del panel: otra cookie y otro almacén de sesiones, así que
// una sesión de app nunca abre el panel, y la del panel no abre las apps.

const appCookie = "__Host-hs_app"

// salidaCookie dice a Libros que en este navegador se ha pulsado «Salir» (appLogout).
const salidaCookie = "hs_salida"

// Cabeceras que la pasarela fija para las apps. Las que mande el cliente se
// borran siempre: las apps solo escuchan en 127.0.0.1 y confían en ellas si
// llevan la clave de la pasarela (proxykey.go), que se pone al reenviar.
var authHeaders = []string{"X-Auth-User", "X-Auth-Name", "X-Auth-Role"}

func setAuthHeaders(r *http.Request, user, name, role string) {
	r.Header.Set("X-Auth-User", user)
	r.Header.Set("X-Auth-Name", url.QueryEscape(name)) // puede llevar tildes
	r.Header.Set("X-Auth-Role", role)
}

// appAuth deja pasar a una app con una sesión de app de una cuenta que la
// tenga permitida, o con un token válido para ella.
func (g *gateway) appAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		app := r.PathValue("app")
		if _, ok := g.apps[app]; !ok {
			http.NotFound(w, r)
			return
		}
		for _, h := range authHeaders {
			r.Header.Del(h)
		}
		r.Header.Del(proxykey.Header)
		// El manifiesto y los iconos son públicos: el navegador los pide sin
		// cookies al instalar la app, el login enseña el icono, y no revelan nada.
		// En el puerto propio de una app (Dossier), nada: allí el login usa los de
		// /_hs/ y las rutas son las de la app, que no cuenta con peticiones sin
		// usuario.
		if r.Method == http.MethodGet && !isSite(r) && publicAsset(strings.TrimPrefix(r.URL.Path, "/"+app+"/")) {
			next.ServeHTTP(w, r)
			return
		}
		now := g.clock()
		if tok, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); ok {
			name, entry, valid := g.tokens.check(tok, app, now)
			if valid && entry.User != "" {
				// Token de un usuario: el agente actúa en su nombre.
				if u, ok := g.users.get(entry.User); ok && u.allows(app) {
					setAuthHeaders(r, entry.User, u.Name, u.Role)
					next.ServeHTTP(w, r)
					return
				}
				valid = false
			}
			if valid {
				setAuthHeaders(r, "token:"+name, name, "servicio")
				next.ServeHTTP(w, r)
				return
			}
			g.audit.add("token_rechazado", clientIP(r), map[string]string{"app": app, "token": name})
			g.appDenied(w, r, app)
			return
		}
		if user, tok, ok := r.BasicAuth(); ok {
			// Clientes CalDAV/CardDAV (el calendario del móvil), que solo
			// saben de usuario y contraseña: el usuario y un token de la app
			// creado en su nombre.
			name, entry, valid := g.tokens.check(tok, app, now)
			if u, okUser := g.users.get(entry.User); valid && entry.User != "" && strings.EqualFold(user, entry.User) && okUser && u.allows(app) {
				setAuthHeaders(r, entry.User, u.Name, u.Role)
				next.ServeHTTP(w, r)
				return
			}
			g.audit.add("token_rechazado", clientIP(r), map[string]string{"app": app, "token": name, "usuario": user})
			g.appDenied(w, r, app)
			return
		}
		if c, err := r.Cookie(appCookie); err == nil {
			if sess, ok := g.appSessions.get(c.Value, clientIP(r), now); ok {
				if u, ok := g.users.get(sess.User); ok && u.allows(app) {
					setAuthHeaders(r, sess.User, u.Name, u.Role)
					// Renueva la cookie al navegar: la sesión dura mientras se use.
					if r.Method == http.MethodGet && strings.Contains(r.Header.Get("Accept"), "text/html") {
						setAppCookie(w, c.Value)
					}
					next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), sessionKey, sess)))
					return
				}
			}
		}
		g.appDenied(w, r, app)
	})
}

// appRoutes atiende /<app>/…: el login, la salida y la cuenta van dentro de
// la ruta de cada app (para que una app instalada no salga de su ventana) y
// nunca llegan a la app; el resto pasa por appAuth al proxy.
func (g *gateway) appRoutes(w http.ResponseWriter, r *http.Request) {
	if a, ok := g.apps[r.PathValue("app")]; ok && (g.siteMCP(w, r, a) || g.toSite(w, r, a)) {
		return
	}
	rest := strings.TrimPrefix(r.URL.Path, "/"+r.PathValue("app")+"/")
	switch {
	case rest == "_login" && r.Method == http.MethodGet:
		g.appLoginPage(w, r)
	case rest == "_login" && r.Method == http.MethodPost:
		g.appLogin(w, r)
	case rest == "_logout" && r.Method == http.MethodPost:
		g.appLogout(w, r)
	case rest == "_cuenta" && r.Method == http.MethodGet:
		g.appAuth(http.HandlerFunc(g.accountPage)).ServeHTTP(w, r)
	case rest == "_cuenta" && r.Method == http.MethodPost:
		g.appAuth(http.HandlerFunc(g.accountPost)).ServeHTTP(w, r)
	case rest == "_cuenta/nombre" && r.Method == http.MethodPost:
		g.appAuth(http.HandlerFunc(g.accountName)).ServeHTTP(w, r)
	case strings.HasPrefix(rest, "_"):
		http.NotFound(w, r)
	default:
		g.appAuth(http.HandlerFunc(g.proxy)).ServeHTTP(w, r)
	}
}

func publicAsset(p string) bool {
	name, icon := strings.CutPrefix(p, "assets/icon-")
	return p == "manifest.webmanifest" || p == "assets/icon.svg" || p == "static/icon.svg" ||
		icon && strings.HasSuffix(name, ".png") && !strings.Contains(name, "/")
}

// Lo que tiene cada app para su página de entrada y su cuenta. Casi todas
// sirven su icono en static/icon.svg y no tienen manifiesto; aquí, las demás.
// Vacío: el icono de la pasarela.
const iconoNormal = "static/icon.svg"

var iconos = map[string]string{"libros": "assets/icon.svg", "asistente": "", "hola": ""}

var conManifiesto = map[string]bool{"libros": true}

// appIcon es la dirección pública del icono de la app.
func appIcon(app string) string {
	p, ok := iconos[app]
	if !ok {
		p = iconoNormal
	}
	if p == "" {
		return "/static/icon.svg"
	}
	return "/" + app + "/" + p
}

func setAppCookie(w http.ResponseWriter, value string) {
	http.SetCookie(w, &http.Cookie{
		Name: appCookie, Value: value, Path: "/", MaxAge: int(appSessionIdle.Seconds()),
		HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode,
	})
}

// appDenied manda al login de la app (dentro de su ámbito, para que una app
// instalada no salga de su ventana) o responde 401 a las peticiones de API.
func (g *gateway) appDenied(w http.ResponseWriter, r *http.Request, app string) {
	if r.Method == http.MethodGet && strings.Contains(r.Header.Get("Accept"), "text/html") {
		http.Redirect(w, r, appBase(r, app)+"/_login?next="+url.QueryEscape(r.URL.RequestURI()), http.StatusSeeOther)
		return
	}
	w.Header().Set("WWW-Authenticate", `Bearer realm="homeserver"`)
	if strings.HasPrefix(r.URL.Path, "/"+app+"/dav/") || r.URL.Path == "/"+app+"/dav" {
		// CalDAV/CardDAV: el cliente pide usuario y contraseña (el token).
		w.Header().Add("WWW-Authenticate", `Basic realm="homeserver `+app+`", charset="UTF-8"`)
	}
	http.Error(w, "no autorizado", http.StatusUnauthorized)
}

// appBase es dónde están el login y la salida de la app: /<app>, o /_hs en
// una app servida en su propio puerto (site.go).
func appBase(r *http.Request, app string) string {
	if isSite(r) {
		return siteBase
	}
	return "/" + app
}

// loginData son los datos de la página de login de la app.
func (g *gateway) loginData(r *http.Request, app, next string) map[string]any {
	d := map[string]any{"App": app, "Title": g.appTitle(app), "Next": next, "Base": appBase(r, app),
		"Icon": appIcon(app), "Manifest": "", "Static": "/static", "Days": int(appSessionTTL.Hours() / 24)}
	if conManifiesto[app] {
		d["Manifest"] = "/" + app + "/manifest.webmanifest"
	}
	if isSite(r) {
		d["Icon"], d["Manifest"], d["Static"] = siteBase+"/static/icon.svg", "", siteBase+"/static"
	}
	return d
}

// nextFor es appNext, o en una app con su propio puerto cualquier ruta local
// que no sea de la pasarela.
func nextFor(r *http.Request, app, next string) string {
	if isSite(r) {
		next = safeNext(next)
		if p := rutaDe(next); p == siteBase || strings.HasPrefix(p, siteBase+"/") {
			return "/"
		}
		return next
	}
	return appNext(app, next)
}

// appNext solo admite rutas dentro de la misma app.
func appNext(app, next string) string {
	next = safeNext(next)
	p := rutaDe(next)
	if p != "/"+app && !strings.HasPrefix(p, "/"+app+"/") || strings.HasPrefix(p, "/"+app+"/_") {
		return "/" + app + "/"
	}
	return next
}

func (g *gateway) appTitle(app string) string {
	if t := g.apps[app].Title; t != "" {
		return t
	}
	return strings.ToUpper(app[:1]) + app[1:]
}

func (g *gateway) appLoginPage(w http.ResponseWriter, r *http.Request) {
	app := r.PathValue("app")
	if _, ok := g.apps[app]; !ok {
		http.NotFound(w, r)
		return
	}
	g.render(w, r, "app-login.html", g.loginData(r, app, nextFor(r, app, r.URL.Query().Get("next"))))
}

func (g *gateway) appLogin(w http.ResponseWriter, r *http.Request) {
	app := r.PathValue("app")
	if _, ok := g.apps[app]; !ok {
		http.NotFound(w, r)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4<<10)
	ip, now := clientIP(r), g.clock()
	username := strings.ToLower(strings.TrimSpace(r.FormValue("username")))
	next := nextFor(r, app, r.FormValue("next"))
	fail := func(status int, msg string) {
		d := g.loginData(r, app, next)
		d["Username"], d["Error"] = username, msg
		g.renderStatus(w, r, status, "app-login.html", d)
	}
	// Lo que no puede ser un usuario cuenta junto, para no guardar claves
	// arbitrarias; y en la auditoría solo salen cuentas que existen: a veces
	// alguien escribe la contraseña en la casilla del usuario.
	account, who := username, "(desconocido)"
	if !validUsername().MatchString(account) {
		account = "?"
	}
	if _, ok := g.users.get(username); ok {
		who = username
	}
	try, wait, tell := g.appLogins.reserve(account, ip, g.appSessions.knownIP(account, ip, now), now)
	if try == nil {
		if tell {
			g.audit.add("app_login_bloqueado", ip, map[string]string{"app": app, "usuario": who})
		}
		fail(http.StatusTooManyRequests, tooMany(w, wait))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	u, ok, err := g.users.check(ctx, username, r.FormValue("password"))
	if err != nil {
		try.undo()
		fail(http.StatusServiceUnavailable, "Servidor ocupado, inténtalo de nuevo.")
		return
	}
	if !ok || !u.allows(app) {
		g.audit.add("app_login_fallido", ip, map[string]string{"app": app, "usuario": who})
		fail(http.StatusUnauthorized, "Usuario o contraseña incorrectos.")
		return
	}
	try.good()
	cookie, _, err := g.appSessions.create(username, ip, r.UserAgent(), now)
	if err != nil {
		fail(http.StatusInternalServerError, "No se pudo crear la sesión.")
		return
	}
	g.users.touchLogin(username, now)
	g.audit.add("app_login", ip, map[string]string{"app": app, "usuario": username})
	setAppCookie(w, cookie)
	http.Redirect(w, r, next, http.StatusSeeOther)
}

func (g *gateway) appLogout(w http.ResponseWriter, r *http.Request) {
	app := r.PathValue("app")
	if c, err := r.Cookie(appCookie); err == nil {
		g.appSessions.revokeCookie(c.Value, g.clock())
	}
	http.SetCookie(w, &http.Cookie{Name: appCookie, Path: "/", MaxAge: -1, HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode})
	// Para Libros, que guarda en el navegador la biblioteca de la persona: al
	// abrirse ve que se ha salido y la borra (app.js). No lleva ningún dato y la
	// lee JavaScript, por eso no es HttpOnly.
	http.SetCookie(w, &http.Cookie{Name: salidaCookie, Value: "1", Path: "/", MaxAge: int((365 * 24 * time.Hour).Seconds()), Secure: true, SameSite: http.SameSiteLaxMode})
	http.Redirect(w, r, appBase(r, app)+"/_login", http.StatusSeeOther)
}

// La página de cuenta pasa por appAuth: solo la ve quien ya ha entrado.
func (g *gateway) accountPage(w http.ResponseWriter, r *http.Request) {
	g.renderAccount(w, r, http.StatusOK, "", "")
}

func (g *gateway) renderAccount(w http.ResponseWriter, r *http.Request, status int, msg, errMsg string) {
	app := r.PathValue("app")
	sess := sessionFrom(r)
	if sess == nil {
		http.Error(w, "solo con sesión de usuario", http.StatusForbidden)
		return
	}
	u, _ := g.users.get(sess.User)
	var mine []session
	for _, s := range g.appSessions.list(g.clock()) {
		if s.User == sess.User {
			mine = append(mine, s)
		}
	}
	g.renderStatus(w, r, status, "app-account.html", map[string]any{
		"App": app, "Title": g.appTitle(app), "Username": sess.User, "Name": u.Name, "CSRF": taparCSRF(sess.CSRF),
		"Icon": appIcon(app), "Expires": g.appSessions.caduca(sess), "Days": int(appSessionTTL.Hours() / 24),
		"SessionID": sess.ID, "Sessions": mine, "Msg": msg, "Error": errMsg, "MinLen": minAppPassword,
	})
}

// accountName cambia el nombre visible de la cuenta desde la propia app
// (JSON). Lo protege la comprobación de origen de todas las peticiones que no
// son GET; el usuario para entrar no cambia.
func (g *gateway) accountName(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r)
	if sess == nil {
		http.Error(w, "solo con sesión de usuario", http.StatusForbidden)
		return
	}
	var in struct {
		Name string `json:"name"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<10)).Decode(&in); err != nil {
		http.Error(w, "datos no válidos", http.StatusBadRequest)
		return
	}
	name := strings.Join(strings.Fields(strings.ToValidUTF8(in.Name, "")), " ")
	if n := utf8.RuneCountInString(name); n < 1 || n > 60 {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(map[string]string{"error": "el nombre debe tener entre 1 y 60 caracteres"})
		return
	}
	if err := g.users.update(sess.User, func(u *appUser) error { u.Name = name; return nil }); err != nil {
		http.Error(w, "no se pudo guardar", http.StatusInternalServerError)
		return
	}
	g.audit.add("app_nombre", clientIP(r), map[string]string{"usuario": sess.User})
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]string{"name": name})
}

func (g *gateway) accountPost(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 4<<10)
	sess := sessionFrom(r)
	if !sess.csrfOK(r.FormValue("csrf")) {
		http.Error(w, "formulario caducado, recarga la página", http.StatusForbidden)
		return
	}
	ip, now := clientIP(r), g.clock()
	switch r.FormValue("action") {
	case "password":
		// Por sesión: quien se haya hecho con una no frena a las demás.
		if wait := g.passChanges.reserve(sess.ID, now); wait > 0 {
			g.renderAccount(w, r, http.StatusTooManyRequests, "", tooMany(w, wait))
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		_, ok, err := g.users.check(ctx, sess.User, r.FormValue("current"))
		if err != nil {
			g.passChanges.release(sess.ID)
			g.renderAccount(w, r, http.StatusServiceUnavailable, "", "Servidor ocupado, inténtalo de nuevo.")
			return
		}
		if !ok {
			g.renderAccount(w, r, http.StatusUnauthorized, "", "La contraseña actual no es correcta.")
			return
		}
		g.passChanges.forget(sess.ID)
		if r.FormValue("new") != r.FormValue("repeat") {
			g.renderAccount(w, r, http.StatusBadRequest, "", "Las contraseñas nuevas no coinciden.")
			return
		}
		if err := g.users.setPassword(sess.User, r.FormValue("new")); err != nil {
			g.renderAccount(w, r, http.StatusBadRequest, "", err.Error())
			return
		}
		g.appSessions.revokeOthers(sess.User, sess.ID, now)
		g.audit.add("app_contraseña", ip, map[string]string{"usuario": sess.User})
		g.renderAccount(w, r, http.StatusOK, "Contraseña cambiada. Se han cerrado las sesiones de los demás dispositivos.", "")
	case "logout-others":
		g.appSessions.revokeOthers(sess.User, sess.ID, now)
		g.audit.add("app_sesiones_cerradas", ip, map[string]string{"usuario": sess.User})
		g.renderAccount(w, r, http.StatusOK, "Se han cerrado las sesiones de los demás dispositivos.", "")
	default:
		http.Error(w, "acción no válida", http.StatusBadRequest)
	}
}
