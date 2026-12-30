package gateway

import (
	"context"
	"net/http"
	"net/url"
	"strings"

	"homeserver/internal/gateway/hub"
)

// Acceso a las apps, con la sesión de una cuenta o con un token. La sesión de /login es
// otra cookie y otro fichero, y no abre ninguna app.

const appCookie = "__Host-hs_app"

// salidaCookie dice a Libros que en este navegador se ha pulsado «Salir» (cierraNavegador).
const salidaCookie = "hs_salida"

// entrada es cómo entra una petición a una app.
type entrada int

const (
	noEntra      entrada = iota // ni sesión ni token, o no valen
	entraToken                  // con un token
	entraSesion                 // con la cookie de una cuenta
	sinPermiso                  // ha entrado, pero su cuenta no tiene la app
	sinConfirmar                // y le falta confirmar que es quien dice (confirmar_apps.go)
)

type pase struct {
	como  entrada
	clave string // de quién es, para contar sus peticiones: su token o su cuenta
}

// quienEntra dice con qué entra una petición a una app que existe, y deja en ella de quién
// es (quienDe). No contesta nada: eso es de appAuth y de api. Un token rechazado queda
// apuntado, y no lo arregla que venga además una cookie buena.
func (g *gateway) quienEntra(r *http.Request, app string) (*http.Request, pase) {
	now := g.clock()
	if tok, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); ok {
		if strings.HasPrefix(tok, prefijoAcceso) && esAPI(r) { // en lo demás es uno que no vale
			return g.entraMovil(r, app)
		}
		name, entry, valid := g.tokens.check(tok, app, now)
		p := pase{entraToken, "token:" + name}
		if valid && entry.User != "" {
			// Token de un usuario: el agente actúa en su nombre.
			if u, ok := g.users.get(entry.User); ok && u.allows(app) {
				return conQuien(r, g.quienToken(entry.User, u, "token")), p
			}
			valid = false
		}
		if valid {
			return conQuien(r, quien{User: "token:" + name, Name: name, Role: "servicio", Via: "token", AMR: []string{"token"}}), p
		}
		g.audit.add("token_rechazado", clientIP(r), map[string]string{"app": app, "token": name})
		return r, pase{}
	}
	if len(r.Header.Values("Authorization")) > 0 && esAPI(r) {
		return r, pase{} // en la API solo valen los Bearer
	}
	if user, tok, ok := r.BasicAuth(); ok {
		// Clientes CalDAV/CardDAV (el calendario del móvil), que solo
		// saben de usuario y contraseña: el usuario y un token de la app
		// creado en su nombre.
		name, entry, valid := g.tokens.check(tok, app, now)
		if u, okUser := g.users.get(entry.User); valid && entry.User != "" && strings.EqualFold(user, entry.User) && okUser && u.allows(app) {
			return conQuien(r, g.quienToken(entry.User, u, "dav")), pase{entraToken, "token:" + name}
		}
		// Solo si existe: a veces alguien escribe la contraseña en su casilla.
		d := map[string]string{"app": app, "token": name}
		if _, ok := g.users.get(user); ok {
			d["usuario"] = user
		}
		g.audit.add("token_rechazado", clientIP(r), d)
		return r, pase{}
	}
	if c, err := r.Cookie(appCookie); err == nil {
		if sess, ok := g.appSessions.get(c.Value, clientIP(r), now); ok {
			if v, ok := g.visitaCon(sess, now); ok {
				p := pase{entraSesion, "cuenta:" + sess.User}
				if !v.usuario.allows(app) {
					p.como = sinPermiso
					return r, p
				}
				if g.faltaConfirmar(app, v) {
					p.como = sinConfirmar
					return r, p
				}
				return conQuien(r.WithContext(context.WithValue(r.Context(), sessionKey, sess)), v.quien), p
			}
		}
	}
	return r, pase{}
}

// appAuth deja pasar a una app con una sesión de app de una cuenta que la
// tenga permitida, o con un token válido para ella.
func (g *gateway) appAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		app := r.PathValue("app")
		if _, ok := g.apps[app]; !ok {
			g.noEncontrado(w, r)
			return
		}
		g.limpiaIdentidad(r.Header)
		// El manifiesto y los iconos son públicos: el navegador los pide sin
		// cookies al instalar la app, el login enseña el icono, y no revelan nada.
		// En el puerto propio de una app (Dossier), nada: allí el login usa los de
		// /_hs/ y las rutas son las de la app, que no cuenta con peticiones sin
		// usuario.
		if r.Method == http.MethodGet && !isSite(r) && publicAsset(strings.TrimPrefix(r.URL.Path, "/"+app+"/")) {
			next.ServeHTTP(w, r)
			return
		}
		r2, p := g.quienEntra(r, app)
		switch p.como {
		case entraSesion:
			g.renuevaCookie(w, r)
			next.ServeHTTP(w, r2)
		case entraToken:
			next.ServeHTTP(w, r2)
		case sinPermiso:
			g.sinEstaApp(w, r)
		case sinConfirmar:
			g.pideConfirmar(w, r, app, next)
		default:
			g.appDenied(w, r, app)
		}
	})
}

// quienToken es quien actúa con un token de una cuenta.
func (g *gateway) quienToken(user string, u appUser, via string) quien {
	return quien{Cuenta: g.cuentas.de(user, u).id, User: user, Name: u.Name, Role: u.Role, Via: via, AMR: []string{"token"}}
}

// sinEstaApp: ha entrado, pero su cuenta no tiene la app. Mandarle a entrar otra vez daría
// vueltas.
func (g *gateway) sinEstaApp(w http.ResponseWriter, r *http.Request) {
	g.avisa(w, r, http.StatusForbidden, "tu cuenta no tiene esta app", hub.Aviso{
		Que: "Tu cuenta no tiene esta app", Texto: "Si la necesitas, pídesela a quien lleva el servidor.", Href: inicioDe(r), Boton: "Ir al inicio"})
}

// sinCredenciales prepara lo que va a una app: dice quién lo pide y le quita las
// credenciales de la pasarela. Va dentro de Rewrite (firmar).
func (g *gateway) sinCredenciales(out *http.Request, app string, r *http.Request) {
	q, _ := quienDe(r)
	g.firmar(out.Header, app, q)
	out.Header.Del("Authorization")
	cookies := out.Cookies()
	out.Header.Del("Cookie")
	for _, c := range cookies {
		if !strings.HasPrefix(c.Name, cookiesPropias) {
			out.AddCookie(c)
		}
	}
}

// appRoutes atiende /<app>/…: el login, la salida y la cuenta van dentro de
// la ruta de cada app (para que una app instalada no salga de su ventana) y
// nunca llegan a la app; el resto pasa por appAuth al proxy.
func (g *gateway) appRoutes(w http.ResponseWriter, r *http.Request) {
	a, ok := g.apps[r.PathValue("app")]
	if !ok {
		g.noEncontrado(w, r)
		return
	}
	if g.siteMCP(w, r, a) || g.toSite(w, r, a) {
		return
	}
	if rutaViejaAPI(r.PathValue("app"), r.URL.Path) {
		g.noEncontrado(w, r)
		return
	}
	rest := strings.TrimPrefix(r.URL.Path, "/"+r.PathValue("app")+"/")
	switch {
	case !strings.HasPrefix(rest, "_"):
		g.appAuth(http.HandlerFunc(g.proxy)).ServeHTTP(w, r)
	case !g.rutasCuenta(w, r, rest):
		g.noEncontrado(w, r)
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

var iconos = map[string]string{"libros": "assets/icon.svg", "hola": ""}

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

// appDenied manda al login de la app (dentro de su ámbito, para que una app
// instalada no salga de su ventana) o responde 401 a las peticiones de API.
func (g *gateway) appDenied(w http.ResponseWriter, r *http.Request, app string) {
	if r.Method == http.MethodGet && strings.Contains(r.Header.Get("Accept"), "text/html") {
		http.Redirect(w, r, baseDe(r)+"/_login?next="+url.QueryEscape(r.URL.RequestURI()), http.StatusSeeOther)
		return
	}
	w.Header().Set("WWW-Authenticate", `Bearer realm="homeserver"`)
	if strings.HasPrefix(r.URL.Path, "/"+app+"/dav/") || r.URL.Path == "/"+app+"/dav" {
		// CalDAV/CardDAV: el cliente pide usuario y contraseña (el token).
		w.Header().Add("WWW-Authenticate", `Basic realm="homeserver `+app+`", charset="UTF-8"`)
	}
	http.Error(w, "no autorizado", http.StatusUnauthorized)
}

func (g *gateway) appTitle(app string) string {
	if t := g.apps[app].Title; t != "" {
		return t
	}
	return strings.ToUpper(app[:1]) + app[1:]
}
