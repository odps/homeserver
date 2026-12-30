package gateway

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"homeserver/internal/gateway/hub"
	"homeserver/platform/ui"
)

// Quién pide y qué puede hacer.
//
// En un navegador puede haber dos sesiones, la de una cuenta y la del panel (/login), y no
// ser de la misma persona. Cada una vale por sí sola: el código que se dio en una nunca
// hace reciente la otra.

// quien es de quién es una petición, para las apps y para firmarla (identidad.go).
type quien struct {
	Cuenta, User, Name, Role string    // Cuenta vacía: token de servicio, panel o cuentas rotas
	Via                      string    // web, app, token, dav, avisos
	AMR                      []string  // pwd, otp, rec, token; con llave de acceso, hwk y user (RFC 8176)
	Auth                     time.Time // cuándo dio lo último; cero en los tokens
}

type claveCtx int

const (
	quienKey claveCtx = iota
	visitaKey
	fondoKey
)

// sinUso es para lo que pide el navegador por su cuenta, sin que nadie esté mirando (el
// service worker de los avisos): vale la sesión, pero no cuenta como que se ha usado. Si no,
// con un aviso al día no caducaría nunca la de un móvil perdido.
func sinUso(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), fondoKey, true)))
	})
}

func deFondo(r *http.Request) bool { return r.Context().Value(fondoKey) != nil }

func conQuien(r *http.Request, q quien) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), quienKey, q))
}

// quienDe lo deja appAuth.
func quienDe(r *http.Request) (quien, bool) {
	q, ok := r.Context().Value(quienKey).(quien)
	return q, ok
}

// visita es lo que se sabe de quien abre una página de la pasarela.
type visita struct {
	quien              // de la cookie de cuenta; cero si solo hay la del panel
	Ses       *session // la de la cuenta, o nil
	Factor    bool     // la cuenta tiene código
	Completa  bool     // Ses ha dado el código, o la cuenta no tiene
	Reciente  bool     // y hace poco; nunca cuenta lo de la del panel
	Vinculada bool     // abre Administración, activa y con rol admin
	Panel     *session // la del panel, o nil
	rotas     bool     // no se sabe si la cuenta tiene código: nada delicado
	f         codigoDe // el de la cuenta
	usuario   appUser
}

// administra dice si abre Administración. Falta que el código sea reciente.
func (v visita) administra() bool { return v.Vinculada || v.Panel != nil }

// visitaDe mira las dos cookies. false: ninguna de las dos vale. Una sesión que ya no
// cuadra con su cuenta no abre nada; quitarla del fichero es cosa del repaso.
func (g *gateway) visitaDe(r *http.Request) (visita, bool) {
	if v, ok := r.Context().Value(visitaKey).(visita); ok {
		return v, v.Ses != nil || v.Panel != nil
	}
	var v visita
	now, ip := g.clock(), clientIP(r)
	if c, err := r.Cookie(appCookie); err == nil {
		var sess *session
		var ok bool
		if deFondo(r) {
			sess, ok = g.appSessions.mira(c.Value, now)
		} else {
			sess, ok = g.appSessions.get(c.Value, ip, now)
		}
		if ok {
			v, _ = g.visitaCon(sess, now)
		}
	}
	if deFondo(r) { // la del panel no pinta nada ahí
		return v, v.Ses != nil
	}
	if c, err := r.Cookie(cookieName); err == nil {
		if sess, ok := g.sessions.get(c.Value, ip, now); ok && cuadraPanel(sess, g.cuentas.panel.actual()) {
			v.Panel = sess
		}
	}
	return v, v.Ses != nil || v.Panel != nil
}

// visitaCon es la visita de una sesión de cuenta, si sigue valiendo.
func (g *gateway) visitaCon(sess *session, now time.Time) (visita, bool) {
	u, ok := g.users.get(sess.User)
	if !ok || u.Disabled {
		return visita{}, false
	}
	e := g.cuentas.de(sess.User, u)
	if !cuadra(sess, credCuenta(u.Hash), e) {
		return visita{}, false
	}
	v := visita{
		quien: quien{Cuenta: e.id, User: sess.User, Name: u.Name, Role: u.Role, Via: "web", AMR: []string{"pwd"}, Auth: sess.Created},
		Ses:   sess, usuario: u, rotas: e.err != nil, f: e.f, Vinculada: e.vinculada(u),
	}
	if sess.conCodigo() {
		v.AMR, v.Auth = strings.Split(sess.AMR, "+"), sess.FactorAt
		if sess.AMR == amrLlave {
			v.AMR = []string{"hwk", "user"}
		}
		if sess.AMR == amrMovil { // firmó el móvil; la persona aún no ha dado nada
			v.AMR = []string{"hwk"}
		}
	}
	if v.rotas {
		v.Factor = true // puede que sí: que se note
		return v, true
	}
	v.Factor = e.f.id != ""
	v.Completa = !v.Factor || sess.conCodigo()
	v.Reciente = v.Factor && sess.reciente(now)
	return v, true
}

// conocida dice si hay una sesión de esa cuenta abierta en esa red.
func (g *gateway) conocida(clave, user, ip string, now time.Time) bool {
	return user != "" && g.appSessions.knownIP(user, ip, now) || clave == clavePanel && g.sessions.knownIP("", ip, now)
}

// ponVisita deja la visita y su sesión en la petición, para lo que venga después.
func ponVisita(r *http.Request, v visita, sess *session) *http.Request {
	ctx := context.WithValue(r.Context(), visitaKey, v)
	return r.WithContext(context.WithValue(ctx, sessionKey, sess))
}

// baseDe es dónde están las páginas de la pasarela para esta petición: "" en la raíz,
// /<app> dentro de una app (que instalada no sale de su ventana) y /_hs en el puerto
// propio de una.
func baseDe(r *http.Request) string {
	if isSite(r) {
		return siteBase
	}
	if app := r.PathValue("app"); app != "" {
		return "/" + app
	}
	return ""
}

// inicioDe es la dirección del inicio, que está en el puerto normal.
func inicioDe(r *http.Request) string {
	if isSite(r) {
		return "https://" + hostDe(r) + "/"
	}
	return "/"
}

// conVisita exige una cuenta. Sin ella, al login de su base. Un token no vale: es de un
// programa, y estas páginas son de la persona.
func (g *gateway) conVisita(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			if r.URL.Path == "/" {
				g.alLogin(w, r)
				return
			}
			g.sinSesion(w, r)
			return
		}
		v, _ := g.visitaDe(r)
		if v.Ses == nil {
			// Quien solo ha entrado por /login no tiene apps: lo suyo es Administración.
			if v.Panel != nil && r.URL.Path == "/" && soloLee(r) {
				http.Redirect(w, r, rutaAdministracion, http.StatusSeeOther)
				return
			}
			if !soloLee(r) && esPagina(r) { // un formulario sin JavaScript: que se vea por dónde seguir
				g.falla(w, r, http.StatusUnauthorized, "no autorizado", fallo{Entrar: true, Avisos: strings.HasPrefix(r.URL.Path, rutaAvisos),
					What: "Tu sesión se ha cerrado", Text: "No se ha cambiado nada. Entra otra vez y repítelo."})
				return
			}
			g.alLogin(w, r)
			return
		}
		g.renuevaCookie(w, r)
		next.ServeHTTP(w, ponVisita(r, v, v.Ses))
	})
}

const rutaAdministracion = "/administracion/"

func soloLee(r *http.Request) bool { return r.Method == http.MethodGet || r.Method == http.MethodHead }

// alLogin manda a entrar a quien abre una página; a lo demás le contesta 401.
func (g *gateway) alLogin(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet && strings.Contains(r.Header.Get("Accept"), "text/html") {
		http.Redirect(w, r, baseDe(r)+"/_login?next="+url.QueryEscape(r.URL.RequestURI()), http.StatusSeeOther)
		return
	}
	w.Header().Set("WWW-Authenticate", `Bearer realm="homeserver"`)
	http.Error(w, "no autorizado", http.StatusUnauthorized)
}

// conReciente, dentro de conVisita, exige haber dado el código hace poco a quien tiene uno.
func (g *gateway) conReciente(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if v, _ := g.visitaDe(r); v.Factor && !v.Reciente {
			g.aConfirmar(w, r, r.URL.RequestURI())
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (g *gateway) aConfirmar(w http.ResponseWriter, r *http.Request, next string) {
	http.Redirect(w, r, baseDe(r)+"/_confirmar?next="+url.QueryEscape(next), http.StatusSeeOther)
}

// Un POST de Administración sin código reciente se repite con él. Estos dos campos, y
// campoLlave, son de la página que lo pide y no pasan de aquí.
const (
	campoCodigo = "_code"
	campoCon    = "_con"
	conRecupera = "recuperacion"
)

// conAdministracion deja pasar a quien abre Administración, y en este orden: permiso,
// token del formulario y código reciente.
func (g *gateway) conAdministracion(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		v, ok := g.visitaDe(r)
		trozo := strings.HasPrefix(r.URL.Path, "/panel/frag/")
		if !ok && !trozo {
			g.alLogin(w, r)
			return
		}
		if !ok {
			http.Error(w, "no autorizado", http.StatusUnauthorized)
			return
		}
		if !v.administra() {
			g.avisa(w, r, http.StatusForbidden, "tu cuenta no abre Administración", hub.Aviso{
				Que: "Tu cuenta no abre Administración", Texto: "Si llevas el servidor, puedes entrar con la contraseña de administración.",
				Href: "/login?next=" + url.QueryEscape(rutaAdministracion), Boton: "Entrar en Administración"})
			return
		}
		abre := v.Panel
		if v.Vinculada {
			abre = v.Ses
		}
		r = ponVisita(r, v, abre)
		if !soloLee(r) {
			r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
			// Vale el de cualquiera de las que la abren: una página pintada con una no se
			// pierde porque ahora mande la otra.
			csrf := r.FormValue("csrf")
			if !(v.Vinculada && v.Ses.csrfOK(csrf)) && !v.Panel.csrfOK(csrf) {
				g.formularioCaducado(w, r, fallo{Panel: true})
				return
			}
		}
		now := g.clock()
		if g.cuentas.panel.actual().id == "" {
			g.faltaCodigo(w, r)
			return
		}
		if !(v.Vinculada && v.Reciente) && !(v.Panel != nil && v.Panel.reciente(now)) {
			switch {
			case trozo:
				http.Error(w, "confirma con tu código para seguir", http.StatusForbidden)
				return
			case soloLee(r):
				g.aConfirmar(w, r, r.URL.RequestURI())
				return
			}
			if r, ok = g.repiteConCodigo(w, r, v, true, rutaAdministracion); !ok {
				return
			}
		}
		if v.Vinculada {
			g.renuevaCookie(w, r)
		}
		next.ServeHTTP(w, r)
	})
}

// faltaCodigo es Administración sin código configurado: cerrada, y dice cómo se abre.
func (g *gateway) faltaCodigo(w http.ResponseWriter, r *http.Request) {
	g.avisa(w, r, http.StatusForbidden, "falta configurar el código de verificación (gateway totp)", hub.Aviso{
		Que: "Falta el código de verificación", Texto: "Administración solo se abre con él, y todavía no hay ninguno. En el servidor: gateway totp.",
		Href: "/", Boton: "Ir al inicio"})
}

// repiteConCodigo pide el código sin perder lo que se acaba de enviar: la página lleva
// ocultos todos los campos y va a la misma dirección. No se guarda nada en el servidor.
// Con el código bueno, el envío sigue adelante. admin: el de quien abre Administración.
func (g *gateway) repiteConCodigo(w http.ResponseWriter, r *http.Request, v visita, admin bool, cancelar string) (*http.Request, bool) {
	recupera := r.PostFormValue(campoCon) == conRecupera
	status, mal := http.StatusOK, ""
	if firmada := r.PostFormValue(campoLlave); firmada != "" || r.PostFormValue(campoCodigo) != "" {
		var v2 visita
		v2, status, mal = g.confirmaCon(w, r, v, admin, firmada)
		if status == http.StatusOK {
			for _, k := range []string{campoCodigo, campoCon, campoLlave} {
				r.Form.Del(k)
				r.PostForm.Del(k)
			}
			abre := v2.Panel
			if v2.Vinculada || !admin {
				abre = v2.Ses
			}
			return ponVisita(r, v2, abre), true
		}
	}
	d := &hub.Codigo{Marco: g.marco(r, "Confirma que eres tú"), Repite: true, Multiparte: esMultiparte(r), Accion: r.URL.RequestURI(), Cancelar: cancelar, Recuperacion: recupera, Llaves: g.confirmaConLlave(r, v, admin)}
	d.Abre = g.abreConfirmada(r.URL.Path)
	d.Error = errDe(mal)
	for _, k := range clavesDe(r.PostForm) {
		if k == campoCodigo || k == campoCon || k == campoLlave {
			continue
		}
		for _, val := range r.PostForm[k] {
			d.Ocultos = append(d.Ocultos, hub.Campo{Nombre: k, Valor: val})
		}
	}
	g.pinta(w, r, status, kitHub(), "codigo", d)
	return r, false
}

func clavesDe(f url.Values) []string {
	out := make([]string, 0, len(f))
	for k := range f {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// marco es lo común de una página de la pasarela para esta petición.
func (g *gateway) marco(r *http.Request, titulo string) hub.Marco {
	m := hub.Marco{Page: ui.Page{Title: titulo, Hub: inicioDe(r), Manifest: "/static/manifest.webmanifest"}}
	switch app := r.PathValue("app"); {
	case isSite(r):
		m.Manifest = "-"
	case app != "":
		m.Raiz, m.Manifest = true, "-"
		if conManifiesto[app] {
			m.Manifest = "/" + app + "/manifest.webmanifest"
		}
	}
	if s := sessionFrom(r); s != nil {
		m.CSRF = taparCSRF(s.CSRF)
	}
	// Solo si esta página ya ha mirado quién es: aquí no se vuelve a leer la sesión.
	if v, ok := r.Context().Value(visitaKey).(visita); ok && v.Ses != nil && m.Hub != "" && !isSite(r) && r.PathValue("app") == "" {
		m.Descargas, m.Administra = true, v.administra()
	}
	return m
}

// avisa responde con una página que explica por qué no se puede seguir, o con texto a lo
// que no es una página.
func (g *gateway) avisa(w http.ResponseWriter, r *http.Request, status int, texto string, a hub.Aviso) {
	if !esPagina(r) {
		http.Error(w, texto, status)
		return
	}
	a.Marco = g.marco(r, a.Que)
	g.pinta(w, r, status, kitHub(), "aviso", &a)
}
