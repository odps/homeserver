package gateway

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"homeserver/internal/gateway/hub"
)

// Entrar, en dos pasos: el usuario con su contraseña y, si la cuenta tiene, el código de
// verificación. Son las mismas páginas en cualquier base (baseDe).
//
// La cookie es nueva en cada entrada y en cada confirmación: quien hubiera puesto o robado
// la de antes se queda como estaba.

const (
	pasoCookie = "__Host-hs_paso" // une los dos pasos de entrar
	dispCookie = "__Host-hs_disp" // reconoce el dispositivo; no abre nada
	// cookiesPropias es como empiezan todas las de la pasarela: ninguna llega a una app.
	cookiesPropias = "__Host-hs_"

	pasoVida   = 5 * time.Minute
	pasoFallos = 5 // códigos mal con los que hay que empezar otra vez
	maxPasos   = 200

	caducado = "Has tardado demasiado; empieza otra vez."
	ocupado  = "Servidor ocupado, inténtalo de nuevo."
	sinSitio = "No se ha podido guardar: mira si el servidor tiene espacio libre. No ha cambiado nada."
	rotasMal = "Las cuentas necesitan una reparación. Entra por /login."
)

func errDe(texto string) error {
	if texto == "" {
		return nil
	}
	return errors.New(texto)
}

func ponCookie(w http.ResponseWriter, nombre, valor string, dura time.Duration) {
	http.SetCookie(w, &http.Cookie{
		Name: nombre, Value: valor, Path: "/", MaxAge: int(dura.Seconds()),
		HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode,
	})
}

func quitaCookie(w http.ResponseWriter, nombre string) { ponCookie(w, nombre, "", -time.Second) }

// ponSesion manda la cookie de una sesión, con lo que le quede de vida.
func (g *gateway) ponSesion(w http.ResponseWriter, valor string, s *session) {
	nombre, st := appCookie, g.appSessions
	if s.User == "" {
		nombre, st = cookieName, g.sessions
	}
	ponCookie(w, nombre, valor, max(st.caduca(s).Sub(g.clock()), time.Second))
}

// renuevaCookie vuelve a mandar la de la cuenta al abrir una página, una vez al día.
func (g *gateway) renuevaCookie(w http.ResponseWriter, r *http.Request) {
	if deFondo(r) || r.Method != http.MethodGet || !strings.Contains(r.Header.Get("Accept"), "text/html") {
		return
	}
	if c, err := r.Cookie(appCookie); err == nil {
		if sess, ok := g.appSessions.toca(c.Value, g.clock()); ok {
			g.ponSesion(w, c.Value, &sess)
		}
	}
}

// ---- Lo que hay entre los dos pasos ----

// paso es alguien que ya ha dado su contraseña y al que le falta el código. Vive en
// memoria: si la pasarela se reinicia, se empieza otra vez.
type paso struct {
	user, cred  string
	f           codigoDe
	sitio, next string
	llave       string // con cuál se entra, si es con llave de acceso; entonces no hay dos pasos
	movil       string // o desde qué móvil, si es desde la app
	vence       time.Time
	fallos      int
}

// altaCodigo es un código de verificación que se está estrenando: hasta que se comprueba,
// solo está aquí. Por sesión, y con un resguardo que solo va en la página que lo enseña:
// quien tenga la cookie robada no puede pedirla y quedarse con la clave.
type altaCodigo struct {
	secreto, resguardo string
	vence              time.Time
}

type pasos struct {
	mu    sync.Mutex
	m     map[string]*paso       // por hash de la cookie
	altas map[string]*altaCodigo // por id de sesión
}

func newPasos() *pasos { return &pasos{m: map[string]*paso{}, altas: map[string]*altaCodigo{}} }

func (p *pasos) abre(x paso, now time.Time) (cookie string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	var viejo string
	for k, v := range p.m {
		if now.After(v.vence) {
			delete(p.m, k)
		} else if viejo == "" || v.vence.Before(p.m[viejo].vence) {
			viejo = k
		}
	}
	if len(p.m) >= maxPasos {
		delete(p.m, viejo)
	}
	cookie, x.vence = randomToken(32), now.Add(pasoVida)
	p.m[hashSession(cookie)] = &x
	return cookie
}

func (p *pasos) mira(cookie string, now time.Time) (paso, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	x, ok := p.m[hashSession(cookie)]
	if !ok || now.After(x.vence) || x.vence.Sub(now) > pasoVida+time.Minute { // o el reloj ha saltado atrás
		return paso{}, false
	}
	return *x, true
}

// falla cuenta un código mal; al quinto el paso muere.
func (p *pasos) falla(cookie string) (muerto bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	h := hashSession(cookie)
	x, ok := p.m[h]
	if !ok {
		return true
	}
	if x.fallos++; x.fallos < pasoFallos {
		return false
	}
	delete(p.m, h)
	return true
}

func (p *pasos) quita(cookie string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.m, hashSession(cookie))
}

// ---- Adónde se vuelve ----

// deEntrar son las páginas a las que no se vuelve después de entrar: darían vueltas o,
// peor, sacarían a quien acaba de entrar.
var deEntrar = map[string]bool{"_login": true, "_codigo": true, "_confirmar": true, "_logout": true, "_reto": true}

// nextDe da una dirección a la que se puede volver desde la base de esta petición: dentro
// de una app, solo a sus rutas; en su puerto propio, a las suyas y a Mi cuenta; en la
// raíz, a cualquiera del puerto normal.
func (g *gateway) nextDe(r *http.Request, next string) string {
	base := baseDe(r)
	inicio := base + "/"
	if isSite(r) {
		inicio = "/"
	}
	next = safeNext(next)
	segs := strings.Split(strings.TrimPrefix(rutaDe(next), "/"), "/")
	// Dentro de una base, lo que empieza por «_» es de la pasarela, y solo se vuelve a Mi
	// cuenta.
	deCuenta := func(s []string) bool { return len(s) == 0 || !strings.HasPrefix(s[0], "_") || s[0] == "_cuenta" }
	switch {
	case isSite(r):
		if "/"+segs[0] == siteBase && !(len(segs) > 1 && segs[1] == "_cuenta") {
			return inicio
		}
	case base != "":
		if "/"+segs[0] != base || !deCuenta(segs[1:]) {
			return inicio
		}
	default:
		if deEntrar[segs[0]] || len(segs) > 1 && deEntrar[segs[1]] || segs[0] == "login" || segs[0] == "logout" {
			return inicio
		}
		// De un formulario no se puede saltar a otro puerto: lo corta form-action.
		if g.apps[segs[0]].Site != nil {
			return inicio
		}
	}
	return next
}

// ---- Primer paso ----

func (g *gateway) paginaEntrar(w http.ResponseWriter, r *http.Request, status int, next, user, mal string) {
	d := &hub.Entrar{Marco: g.marco(r, "Entrar"), Titulo: "homeserver", Icono: "/static/icon.svg", Next: next, Usuario: user}
	if app := r.PathValue("app"); app != "" {
		d.Titulo, d.Icono = g.appTitle(app), appIcon(app)
	}
	if isSite(r) {
		d.Icono = siteBase + "/static/icon.svg"
	}
	d.Llaves = g.hayLlaves(r)
	d.Error = errDe(mal)
	g.pinta(w, r, status, kitHub(), "entrar", d)
}

// entra es GET y POST <base>/_login.
func (g *gateway) entra(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		next := g.nextDe(r, r.URL.Query().Get("next"))
		if v, _ := g.visitaDe(r); v.Ses != nil {
			w.Header().Set("Cache-Control", "no-store")
			http.Redirect(w, r, next, http.StatusSeeOther)
			return
		}
		mal := ""
		if r.URL.Query().Has("caducado") {
			mal = caducado
		}
		g.paginaEntrar(w, r, http.StatusOK, next, "", mal)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxCuerpoLlave)
	ip, now, app := clientIP(r), g.clock(), r.PathValue("app")
	username := strings.ToLower(strings.TrimSpace(r.FormValue("username")))
	next := g.nextDe(r, r.FormValue("next"))
	fail := func(status int, msg string) { g.paginaEntrar(w, r, status, next, username, msg) }
	if _, err := g.cuentas.lee(); err != nil {
		// No se sabe quién tiene código: nadie entra sin él por no saberlo.
		fail(http.StatusServiceUnavailable, rotasMal)
		return
	}
	if r.PostFormValue("llave") != "" {
		g.entraConLlave(w, r, next, g.clock()) // la de ahora: el cuerpo puede haber tardado en llegar
		return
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
	detalle := func() map[string]string {
		m := map[string]string{"usuario": who}
		if app != "" {
			m["app"] = app
		}
		return m
	}
	try, wait, tell := g.appLogins.reserve(account, ip, g.appSessions.knownIP(account, ip, now), now)
	if try == nil {
		if tell {
			g.audit.add("app_login_bloqueado", ip, detalle())
		}
		fail(http.StatusTooManyRequests, tooMany(w, wait))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	u, ok, err := g.users.check(ctx, username, r.FormValue("password"))
	if err != nil {
		try.undo()
		fail(http.StatusServiceUnavailable, ocupado)
		return
	}
	if !ok {
		g.audit.add("app_login_fallido", ip, detalle())
		fail(http.StatusUnauthorized, "Usuario o contraseña incorrectos.")
		return
	}
	try.good()
	e := g.cuentas.de(username, u)
	if e.err == nil && e.id == "" { // creada hace nada, y el repaso aún no ha pasado
		g.repaso(now)
		e = g.cuentas.de(username, u)
	}
	if e.err != nil {
		fail(http.StatusServiceUnavailable, rotasMal)
		return
	}
	p := paso{user: username, cred: credCuenta(u.Hash), f: e.f, sitio: siteApp(r), next: next}
	if e.f.id == "" {
		g.abreCuenta(w, r, p, amrPwd, now)
		return
	}
	ponCookie(w, pasoCookie, g.pasos.abre(p, now), pasoVida)
	http.Redirect(w, r, baseDe(r)+"/_codigo", http.StatusSeeOther)
}

// abreCuenta abre la sesión de una cuenta: con la huella de la contraseña y del código que
// se han comprobado, no de los que haya ahora en el disco.
func (g *gateway) abreCuenta(w http.ResponseWriter, r *http.Request, p paso, amr string, now time.Time) {
	ip := clientIP(r)
	antes, _ := g.visitaDe(r)
	conocido := g.reconoce(w, r, p.f.clave, p.user, now)
	sess := session{User: p.user, IP: ip, Agent: r.UserAgent(), Cred: p.cred, Fac: p.f.id, AMR: amr, Llave: p.llave, Movil: p.movil}
	if amr != amrPwd && amr != amrMovil {
		sess.FactorAt = now
	}
	cookie, abierta, err := g.appSessions.abre(sess, now)
	if err != nil { // vale en memoria: con el disco lleno hay que poder entrar a hacer sitio
		g.log.Error("sesiones", "err", err)
	}
	vieja := ""
	if antes.Ses != nil {
		vieja = antes.Ses.ID
	}
	g.entraPush(p.user, vieja, dispDe(r), abierta.ID)
	if c, err := r.Cookie(appCookie); err == nil {
		g.appSessions.revokeCookie(c.Value, now)
	}
	g.users.touchLogin(p.user, now)
	detalle := map[string]string{"usuario": p.user, "factor": amr}
	if app := r.PathValue("app"); app != "" {
		detalle["app"] = app
	}
	g.audit.add("app_login", ip, detalle)
	if !conocido && amr != amrMovil { // de un móvil se avisa al unirlo
		nuevo := map[string]string{"usuario": p.user}
		if amr == amrLlave {
			nuevo["factor"] = amr // se agrupa, como la entrada
		}
		g.audit.add("dispositivo_nuevo", ip, nuevo)
	}
	g.ponSesion(w, cookie, abierta)
	http.Redirect(w, r, p.next, http.StatusSeeOther)
}

// dispDe es el navegador de una petición, como se guarda; vacío, no se sabe.
func dispDe(r *http.Request) string {
	c, err := r.Cookie(dispCookie)
	if err != nil || c.Value == "" {
		return ""
	}
	return hashSession(c.Value)
}

// reconoce dice si esa cuenta ya había entrado en este navegador, y lo recuerda. clave
// vacía: una cuenta sin entrada todavía.
func (g *gateway) reconoce(w http.ResponseWriter, r *http.Request, clave, user string, now time.Time) bool {
	// Con una sesión suya abierta aquí, no es nuevo: es la primera vez con esta versión.
	conocido := false
	if v, _ := g.visitaDe(r); user != "" && v.User == user || user == "" && v.Panel != nil {
		conocido = true
	}
	valor := ""
	if c, err := r.Cookie(dispCookie); err == nil && g.cuentas.esDispositivo(hashSession(c.Value)) {
		valor = c.Value
	} else {
		valor = randomToken(32)
	}
	if user != "" { // sus dispositivos están en su entrada, aunque su código sea el del panel
		if u, ok := g.users.get(user); ok {
			clave = g.cuentas.de(user, u).id
		}
	}
	if g.cuentas.dispositivo(clave, hashSession(valor)) {
		conocido = true
	}
	ponCookie(w, dispCookie, valor, 365*24*time.Hour)
	return conocido
}

// ---- Segundo paso ----

func (g *gateway) alEmpezar(w http.ResponseWriter, r *http.Request, next string) {
	quitaCookie(w, pasoCookie)
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, baseDe(r)+"/_login?caducado=1&next="+url.QueryEscape(next), http.StatusSeeOther)
}

// codigo es GET y POST <base>/_codigo.
func (g *gateway) codigo(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 4<<10)
	now, ip := g.clock(), clientIP(r)
	var p paso
	ok := false
	c, err := r.Cookie(pasoCookie)
	if err == nil {
		p, ok = g.pasos.mira(c.Value, now)
	}
	next := g.nextDe(r, r.FormValue("next"))
	if ok && p.sitio == siteApp(r) {
		next = g.nextDe(r, p.next)
	}
	// Si entretanto ha cambiado la contraseña o el código, o llega por otro puerto, no vale.
	if ok {
		u, existe := g.users.get(p.user)
		e := g.cuentas.de(p.user, u)
		ok = existe && !u.Disabled && p.cred == credCuenta(u.Hash) && e.err == nil && e.f.id == p.f.id && p.sitio == siteApp(r)
	}
	if !ok {
		g.alEmpezar(w, r, next)
		return
	}
	recupera := r.FormValue("con") == conRecupera
	pagina := func(status int, mal string) {
		d := &hub.Codigo{Marco: g.marco(r, "Código de verificación"), Accion: baseDe(r) + "/_codigo", Next: next, Cancelar: baseDe(r) + "/_login", Recuperacion: recupera}
		d.Error = errDe(mal)
		g.pinta(w, r, status, kitHub(), "codigo", d)
	}
	if r.Method != http.MethodPost {
		pagina(http.StatusOK, "")
		return
	}
	how, status, mal := g.compruebaCodigo(w, r, p.f, p.user, "codigo_fallido", now)
	switch {
	case how != "":
		g.pasos.quita(c.Value)
		quitaCookie(w, pasoCookie)
		p.next = next
		g.abreCuenta(w, r, p, how, now)
	case status == http.StatusUnauthorized && g.pasos.falla(c.Value):
		quitaCookie(w, pasoCookie)
		g.log.Info("entrar: demasiados códigos mal", "ip", ip)
		g.paginaEntrar(w, r, status, next, p.user, "Demasiados códigos mal; empieza otra vez.")
	default:
		pagina(status, mal)
	}
}

// compruebaCodigo prueba el código de un formulario (code, o _code en uno repetido), con
// sus frenos y su auditoría. how vacío: no vale, y status y mal dicen por qué.
func (g *gateway) compruebaCodigo(w http.ResponseWriter, r *http.Request, c codigoDe, user, malo string, now time.Time) (how string, status int, mal string) {
	ip := clientIP(r)
	detalle := map[string]string{}
	if user != "" {
		detalle["usuario"] = user
	}
	code := r.PostFormValue("code")
	if code == "" {
		code = r.PostFormValue(campoCodigo)
	}
	code = truncate(code, 60)
	try, wait, tell := g.codigos.reserve(c.clave, ip, g.conocida(c.clave, user, ip, now), now)
	if try == nil {
		if tell {
			g.audit.add("codigo_bloqueado", ip, detalle)
		}
		return "", http.StatusTooManyRequests, tooMany(w, wait)
	}
	if how = g.prueba(c, code, now); how == "" {
		g.audit.add(malo, ip, detalle)
		g.cuentaFallo(c.clave, user, ip, now)
		return "", http.StatusUnauthorized, g.textoCodigoMal(c, code, now)
	}
	try.bien()
	if how == amrRec {
		g.avisaRecuperacion(c.clave, user, ip)
	}
	return how, http.StatusOK, ""
}

func (g *gateway) avisaRecuperacion(clave, user, ip string) {
	d := map[string]string{"quedan": strconv.Itoa(g.quedan(clave))}
	if user != "" {
		d["usuario"] = user
	}
	g.audit.add("codigo_recuperacion", ip, d)
}

// cuentaFallo apunta un código mal de quien ya sabía la contraseña o tenía una sesión.
func (g *gateway) cuentaFallo(clave, user, ip string, now time.Time) {
	if g.codigos.falla(clave, now) {
		d := map[string]string{}
		if user != "" {
			d["usuario"] = user
		}
		g.audit.add("codigos_fallados", ip, d)
	}
}

// ---- Confirmar ----

// haciaAdministracion dice si se confirma para volver a Administración.
func haciaAdministracion(r *http.Request, next string) bool {
	p := rutaDe(next)
	return baseDe(r) == "" && (p == "/administracion" || strings.HasPrefix(p, rutaAdministracion) || strings.HasPrefix(p, "/panel/"))
}

// confirmar es GET y POST <base>/_confirmar: pide solo el código, o una llave de acceso, y
// vuelve a donde se estaba. Hacia Administración, el de quien la abre; hacia lo demás, el de la cuenta.
func (g *gateway) confirmar(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxCuerpoLlave)
	next := g.nextDe(r, r.FormValue("next"))
	admin := haciaAdministracion(r, next)
	v, ok := g.visitaDe(r)
	sess, reciente := v.Ses, v.Reciente || !v.Factor
	if admin && !v.Vinculada && v.Panel != nil {
		sess, reciente = v.Panel, v.Panel.reciente(g.clock())
	}
	w.Header().Set("Cache-Control", "no-store")
	switch {
	case !ok || sess == nil:
		http.Redirect(w, r, baseDe(r)+"/_login?next="+url.QueryEscape(next), http.StatusSeeOther)
		return
	case admin && !v.administra():
		http.Redirect(w, r, next, http.StatusSeeOther) // allí se dice por qué no
		return
	case admin && g.cuentas.panel.actual().id == "":
		g.faltaCodigo(w, r)
		return
	case !admin && v.rotas:
		g.avisaRotas(w, r)
		return
	}
	r = ponVisita(r, v, sess)
	recupera := r.FormValue("con") == conRecupera
	pagina := func(status int, mal string) {
		d := &hub.Codigo{Marco: g.marco(r, "Confirma que eres tú"), Accion: baseDe(r) + "/_confirmar", Next: next, Cancelar: inicioDe(r), Recuperacion: recupera,
			Llaves: g.confirmaConLlave(r, v, admin)}
		if !admin {
			d.Cancelar = baseDe(r) + "/_cuenta"
		}
		if d.Abre = g.abreConfirmada(next); d.Abre != "" {
			d.Cancelar = inicioDe(r)
		}
		d.Error = errDe(mal)
		g.pinta(w, r, status, kitHub(), "codigo", d)
	}
	if r.Method != http.MethodPost {
		if reciente {
			http.Redirect(w, r, next, http.StatusSeeOther)
			return
		}
		pagina(http.StatusOK, "")
		return
	}
	if !v.Ses.csrfOK(r.PostFormValue("csrf")) && !v.Panel.csrfOK(r.PostFormValue("csrf")) {
		g.formularioCaducado(w, r, fallo{Panel: admin, Cuenta: !admin})
		return
	}
	if _, status, mal := g.confirmaCon(w, r, v, admin, r.PostFormValue("llave")); status != http.StatusOK {
		pagina(status, mal)
		return
	}
	http.Redirect(w, r, next, http.StatusSeeOther)
}

// confirmaCon comprueba el código del formulario y sube la sesión que toca: la de la
// cuenta o, hacia Administración, la del panel si la cuenta no la abre. El permiso va en
// una cookie nueva. firmada, si no está vacía, es la respuesta de una llave de acceso, que
// vale por el código: solo la de esa cuenta, y nunca para la sesión del panel.
func (g *gateway) confirmaCon(w http.ResponseWriter, r *http.Request, v visita, admin bool, firmada string) (visita, int, string) {
	now, ip := g.clock(), clientIP(r)
	sess, st, nombre, c := v.Ses, g.appSessions, appCookie, v.f
	if admin {
		c = codigoDe{clavePanel, g.cuentas.panel.actual()}
		if !v.Vinculada {
			sess, st, nombre = v.Panel, g.sessions, cookieName
		}
	}
	if sess == nil || c.id == "" {
		return v, http.StatusUnauthorized, "Entra otra vez."
	}
	how, llave := amrLlave, ""
	if firmada != "" {
		if sess != v.Ses {
			return v, http.StatusUnauthorized, llaveNoConfirma
		}
		var status int
		var mal string
		if llave, status, mal = g.pruebaLlave(w, r, v, firmada, now); status != http.StatusOK {
			return v, status, mal
		}
		// Con op, como al quitarla: o la ve quitada, o quien la quita ve esta sesión.
		g.cuentas.op.Lock()
		defer g.cuentas.op.Unlock()
		if !g.sigueLlave(sess.User, llave) {
			return v, http.StatusUnauthorized, llaveNoConfirma
		}
	} else {
		if wait := g.confirma.reserve(sess.ID, now); wait > 0 {
			return v, http.StatusTooManyRequests, tooMany(w, wait)
		}
		var status int
		var mal string
		if how, status, mal = g.compruebaCodigo(w, r, c, sess.User, "confirmacion_fallida", now); how == "" {
			if status == http.StatusTooManyRequests {
				g.confirma.release(sess.ID)
			}
			return v, status, mal
		}
		g.confirma.forget(sess.ID)
	}
	nueva, ok := g.cambiaSesion(w, r, st, nombre, func(s *session) {
		s.AMR, s.Fac, s.FactorAt = how, c.id, now
		if s.Llave == "" { // la que ya tuviera es con la que se abrió
			s.Llave = llave
		}
	}, now)
	if !ok {
		return v, http.StatusUnauthorized, "Entra otra vez."
	}
	d := map[string]string{"factor": how}
	if sess.User != "" {
		d["usuario"] = sess.User
	}
	g.audit.add("confirmacion", ip, d)
	if sess.User == "" {
		v.Panel = nueva
		return v, http.StatusOK, ""
	}
	v2, _ := g.visitaCon(nueva, now)
	v2.Panel = v.Panel
	return v2, http.StatusOK, ""
}

// cambiaSesion da a la sesión de este navegador una cookie nueva y la manda.
func (g *gateway) cambiaSesion(w http.ResponseWriter, r *http.Request, st *sessionStore, nombre string, f func(*session), now time.Time) (*session, bool) {
	c, err := r.Cookie(nombre)
	if err != nil {
		return nil, false
	}
	valor, sess, ok := st.cambia(c.Value, now, f)
	if !ok {
		return nil, false
	}
	g.ponSesion(w, valor, sess)
	return sess, true
}

// ---- Salir ----

// sale es POST <base>/_logout y POST /logout: cierra lo que hay abierto en este navegador.
func (g *gateway) sale(w http.ResponseWriter, r *http.Request) {
	g.cierraNavegador(w, r)
	http.Redirect(w, r, baseDe(r)+"/_login", http.StatusSeeOther)
}

func (g *gateway) cierraNavegador(w http.ResponseWriter, r *http.Request) {
	now := g.clock()
	if c, err := r.Cookie(appCookie); err == nil {
		g.appSessions.revokeCookie(c.Value, now)
	}
	if c, err := r.Cookie(cookieName); err == nil {
		// Solo si cierra algo: con una cookie inventada, cualquiera llenaría la auditoría.
		if g.sessions.revokeCookie(c.Value, now) {
			g.audit.add("logout", clientIP(r), nil)
		}
	}
	quitaCookie(w, appCookie)
	quitaCookie(w, cookieName)
	// Para Libros, que guarda en el navegador la biblioteca de la persona: al
	// abrirse ve que se ha salido y la borra (app.js). No lleva ningún dato y la
	// lee JavaScript, por eso no es HttpOnly.
	http.SetCookie(w, &http.Cookie{Name: salidaCookie, Value: "1", Path: "/", MaxAge: int((365 * 24 * time.Hour).Seconds()), Secure: true, SameSite: http.SameSiteLaxMode})
}

// ---- /login, la segunda forma de abrir Administración ----

func (g *gateway) paginaPanel(w http.ResponseWriter, r *http.Request, status int, next, mal string) {
	d := &hub.Entrar{Marco: g.marco(r, "Entrar en Administración"), Titulo: "Administración", Icono: "/static/icon.svg", Next: next,
		DelPanel: true, SinCodigo: g.cuentas.panel.actual().id == ""}
	d.Error = errDe(mal)
	g.pinta(w, r, status, kitHub(), "entrar", d)
}

func (g *gateway) nextPanel(next string) string {
	if next = safeNext(next); next == "/" || deEntrar[strings.TrimPrefix(rutaDe(next), "/")] || rutaDe(next) == "/login" {
		return rutaAdministracion
	}
	return next
}

func (g *gateway) loginPage(w http.ResponseWriter, r *http.Request) {
	next := g.nextPanel(r.URL.Query().Get("next"))
	if v, _ := g.visitaDe(r); v.administra() {
		w.Header().Set("Cache-Control", "no-store")
		http.Redirect(w, r, next, http.StatusSeeOther)
		return
	}
	g.paginaPanel(w, r, http.StatusOK, next, "")
}

// login es la contraseña del panel y el código, juntos, como siempre. Sirve aunque el
// fichero de cuentas esté roto o no haya ninguna.
func (g *gateway) login(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 4<<10)
	ip, now := clientIP(r), g.clock()
	next := g.nextPanel(r.FormValue("next"))
	fail := func(status int, msg string) { g.paginaPanel(w, r, status, next, msg) }
	f := g.cuentas.panel.actual()
	if f.id == "" {
		fail(http.StatusServiceUnavailable, "")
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
		fail(http.StatusServiceUnavailable, ocupado)
		return
	}
	how := ""
	if okPass {
		how = g.prueba(codigoDe{clavePanel, f}, truncate(r.FormValue("code"), 60), now)
	}
	if how == "" {
		reason := "contraseña"
		if okPass {
			reason = "código"
			g.cuentaFallo(clavePanel, "", ip, now)
		}
		g.audit.add("login_fallido", ip, map[string]string{"motivo": reason})
		fail(http.StatusUnauthorized, "Contraseña o código incorrectos. En el servidor son las "+now.In(madrid).Format("15:04:05")+".")
		return
	}
	try.good()
	conocido := g.reconoce(w, r, clavePanel, "", now)
	if c, err := r.Cookie(cookieName); err == nil {
		g.sessions.revokeCookie(c.Value, now)
	}
	cookie, sess, err := g.sessions.abre(session{IP: ip, Agent: r.UserAgent(), Fac: f.id, AMR: how, FactorAt: now}, now)
	if err != nil {
		g.log.Error("sesiones", "err", err)
	}
	g.audit.add("login", ip, map[string]string{"factor": how})
	if how == amrRec {
		g.avisaRecuperacion(clavePanel, "", ip)
	}
	if !conocido {
		g.audit.add("dispositivo_nuevo", ip, nil)
	}
	g.ponSesion(w, cookie, sess)
	http.Redirect(w, r, next, http.StatusSeeOther)
}

// tooMany es el mensaje para quien tiene que esperar antes de probar otra vez.
func tooMany(w http.ResponseWriter, wait time.Duration) string {
	min := int(math.Ceil(wait.Minutes()))
	w.Header().Set("Retry-After", strconv.Itoa(min*60))
	return fmt.Sprintf("Demasiados intentos. Prueba dentro de %d %s.", min, plural(min, "minuto", "minutos"))
}
