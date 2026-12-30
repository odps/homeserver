package gateway

import (
	"context"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"rsc.io/qr"

	"homeserver/internal/gateway/hub"
)

// Lo que hacen los formularios de Mi cuenta (micuenta.go). Cambiar la contraseña o el
// código da a esta sesión una cookie nueva y cierra las demás.

// altaVida es lo que se tiene para comprobar un código de verificación nuevo.
const altaVida = 10 * time.Minute

// maxCodigosNuevos es cuántas veces puede hacer códigos de recuperación una sesión en
// loginWindow. No piden la contraseña: sin freno llenarían la auditoría, y más si se
// gastan confirmando.
const maxCodigosNuevos = 5

// paginaDe es la página del formulario de cada acción, adonde se vuelve tras confirmar.
var paginaDe = map[string]string{
	"password": "/_cuenta/clave", "factor-start": "/_cuenta/codigo", "factor-confirm": "/_cuenta/codigo",
	"factor-remove": "/_cuenta/codigo", "recovery-new": "/_cuenta/codigos",
	"logout-others": "/_cuenta", "logout-all": "/_cuenta", "logout-one": "/_cuenta",
	"key-add": "/_cuenta/llaves", "key-remove": "/_cuenta/llaves", "device-remove": "/_cuenta/moviles",
	"ask-on": "/_cuenta/confirmar", "ask-off": "/_cuenta/confirmar",
	"export": rutaCuentaExportar,
}

func (g *gateway) avisaRotas(w http.ResponseWriter, r *http.Request) {
	g.avisa(w, r, http.StatusForbidden, rotasMal, hub.Aviso{
		Que: "Las cuentas necesitan una reparación", Texto: "Tus apps siguen abiertas. Lo demás vuelve cuando quien lleva el servidor lo arregle.",
		Href: inicioDe(r), Boton: "Ir al inicio"})
}

// postCuenta es POST <base>/_cuenta, dentro de conVisita.
func (g *gateway) postCuenta(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxCuerpoLlave)
	v, _ := g.visitaDe(r)
	if !v.Ses.csrfOK(r.PostFormValue("csrf")) {
		g.formularioCaducado(w, r, fallo{Cuenta: true})
		return
	}
	action := r.PostFormValue("action")
	if action == "name" {
		if _, err := g.cambiaNombre(r, v.User, r.PostFormValue("name")); err != nil {
			g.paginaCuenta(w, r, http.StatusBadRequest, "", err)
			return
		}
		g.paginaCuenta(w, r, http.StatusOK, "Nombre cambiado.", nil)
		return
	}
	pagina, ok := paginaDe[action]
	cierra := strings.HasPrefix(action, "logout-")
	switch {
	case !ok:
		http.Error(w, "acción no válida", http.StatusBadRequest)
	case v.rotas:
		g.avisaRotas(w, r)
	case cierra && !v.Completa, !cierra && v.Factor && !v.Reciente:
		// Lleva contraseñas: no se repite en una página, se vuelve al formulario vacío.
		g.aConfirmar(w, r, baseDe(r)+pagina)
	case cierra:
		g.cierraSesiones(w, r, v, action)
	case action == "password":
		g.cambiaClave(w, r, v)
	case action == "key-add":
		g.ponLlave(w, r, v)
	case action == "key-remove":
		g.quitaMiLlave(w, r, v)
	case action == "device-remove":
		g.quitaMiMovil(w, r, v)
	case action == "ask-on" || action == "ask-off":
		g.ponConfirmar(w, r, v, action == "ask-on")
	case action == "export":
		g.exporta(w, r, v)
	case action == "factor-start":
		g.empiezaCodigo(w, r, v)
	case action == "factor-confirm":
		g.estrenaCodigo(w, r, v)
	case action == "factor-remove":
		g.quitaMiCodigo(w, r, v)
	default:
		g.codigosNuevos(w, r, v)
	}
}

// claveActual comprueba la contraseña de quien ya está dentro. Con ella mal, contesta y
// da false.
func (g *gateway) claveActual(w http.ResponseWriter, r *http.Request, v visita) (appUser, bool) {
	now := g.clock()
	// Por sesión: quien se haya hecho con una no frena a las demás.
	if wait := g.passChanges.reserve(v.Ses.ID, now); wait > 0 {
		g.paginaCuenta(w, r, http.StatusTooManyRequests, "", errDe(tooMany(w, wait)))
		return appUser{}, false
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	u, ok, err := g.users.check(ctx, v.User, r.PostFormValue("current"))
	if err != nil {
		g.passChanges.release(v.Ses.ID)
		g.paginaCuenta(w, r, http.StatusServiceUnavailable, "", errDe(ocupado))
		return appUser{}, false
	}
	if !ok {
		g.paginaCuenta(w, r, http.StatusUnauthorized, "", errDe("La contraseña actual no es correcta."))
		return appUser{}, false
	}
	g.passChanges.forget(v.Ses.ID)
	return u, true
}

var errEntretanto = errDe("La cuenta ha cambiado entretanto. Vuelve a probar.")

func (g *gateway) cambiaClave(w http.ResponseWriter, r *http.Request, v visita) {
	u, ok := g.claveActual(w, r, v)
	if !ok {
		return
	}
	nueva, minimo := r.PostFormValue("new"), minAppPassword
	if v.Vinculada {
		minimo = minClaveVinculada
	}
	switch {
	case nueva != r.PostFormValue("repeat"):
		g.paginaCuenta(w, r, http.StatusBadRequest, "", errDe("Las contraseñas nuevas no coinciden."))
		return
	case utf8.RuneCountInString(nueva) < minimo:
		g.paginaCuenta(w, r, http.StatusBadRequest, "", errDe(fmt.Sprintf("La contraseña nueva debe tener al menos %d caracteres.", minimo)))
		return
	}
	hash := hashPassword(nueva)
	g.cuentas.op.Lock()
	defer g.cuentas.op.Unlock()
	err := g.users.update(v.User, func(x *appUser) error {
		if x.Hash != u.Hash {
			return errEntretanto
		}
		x.Hash = hash
		return nil
	})
	if err != nil {
		g.noGuardado(w, r, err)
		return
	}
	conPush, llaves := g.tienePush(v), g.siguenLlaves(v, credCuenta(hash), v.f.id)
	if r, ok = g.sesionPropia(w, r, v, func(s *session) { s.Cred = credCuenta(hash) }); !ok {
		return
	}
	// Ya, y no en el repaso: si no había otra sesión que cerrar, nadie las ha quitado aún, y
	// en Avisos se verían activados.
	g.limpiaPush(time.Time{})
	g.audit.add("app_contraseña", clientIP(r), map[string]string{"usuario": v.User})
	aviso := "Contraseña cambiada. Se han cerrado las sesiones de los demás dispositivos."
	if conPush {
		aviso += " Los avisos en el navegador se han quitado de todos, también de este: se vuelven a activar en Avisos."
	}
	if llaves != "" {
		aviso += " " + llaves
	}
	g.paginaCuenta(w, r, http.StatusOK, aviso, nil)
}

// noGuardado contesta a un cambio que no se ha hecho.
func (g *gateway) noGuardado(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, errEntretanto) {
		g.paginaCuenta(w, r, http.StatusConflict, "", err)
		return
	}
	g.log.Error("mi cuenta", "err", err)
	g.paginaCuenta(w, r, http.StatusInternalServerError, "", errDe(sinSitio))
}

// sesionPropia cambia la sesión de quien acaba de cambiar su contraseña o su código, y
// cierra las demás; las del panel también, si es la cuenta que abre Administración. La
// petición que devuelve ya va con la nueva.
func (g *gateway) sesionPropia(w http.ResponseWriter, r *http.Request, v visita, f func(*session)) (*http.Request, bool) {
	now := g.clock()
	nueva, ok := g.cambiaSesion(w, r, g.appSessions, appCookie, f, now)
	g.appSessions.revokeOthers(v.User, v.Ses.ID, now)
	if v.Vinculada {
		g.sessions.revoke("", now)
	}
	if ok {
		var v2 visita
		if v2, ok = g.visitaCon(nueva, now); ok {
			return ponVisita(r, v2, nueva), true
		}
	}
	http.Redirect(w, r, baseDe(r)+"/_login", http.StatusSeeOther)
	return r, false
}

// ---- El código de verificación ----

// abreAlta guarda el secreto que se va a estrenar en esa sesión y da su resguardo.
func (p *pasos) abreAlta(id, secreto string, now time.Time) (resguardo string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for k, a := range p.altas {
		if now.After(a.vence) {
			delete(p.altas, k)
		}
	}
	makeRoom(p.altas, func(a *altaCodigo) time.Time { return a.vence })
	resguardo = randomToken(16)
	p.altas[id] = &altaCodigo{secreto: secreto, resguardo: resguardo, vence: now.Add(altaVida)}
	return resguardo
}

// miraAlta da el secreto que está estrenando esa sesión a quien trae el resguardo.
func (p *pasos) miraAlta(id, resguardo string, now time.Time) (secreto string, ok bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	a, ok := p.altas[id]
	if !ok || now.After(a.vence) || a.vence.Sub(now) > altaVida+time.Minute ||
		subtle.ConstantTimeCompare([]byte(resguardo), []byte(a.resguardo)) != 1 {
		return "", false
	}
	return a.secreto, true
}

func (p *pasos) quitaAlta(id string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.altas, id)
}

// puedeCambiar dice si esa cuenta puede cambiar su código desde aquí. El de Administración
// lo cambia quien la abre, y el primero se pone en el servidor: hacerlo solo con la
// contraseña sería abrirla solo con ella.
func puedeCambiar(v visita) error {
	if v.f.clave == clavePanel && (!v.Vinculada || !v.Factor) {
		return errDe("El código de esta cuenta es el de Administración. Se pone en el servidor, con «gateway totp».")
	}
	return nil
}

func (g *gateway) empiezaCodigo(w http.ResponseWriter, r *http.Request, v visita) {
	if err := puedeCambiar(v); err != nil {
		g.paginaCuenta(w, r, http.StatusConflict, "", err)
		return
	}
	if _, ok := g.claveActual(w, r, v); !ok {
		return
	}
	secreto := newTOTPSecret()
	resguardo := g.pasos.abreAlta(v.Ses.ID, secreto, g.clock())
	g.enseñaCodigo(w, r, v, http.StatusOK, secreto, resguardo, nil)
}

// enseñaCodigo pinta el QR y la clave.
func (g *gateway) enseñaCodigo(w http.ResponseWriter, r *http.Request, v visita, status int, secreto, resguardo string, mal error) {
	c, err := qr.Encode(otpauthURI(secreto, v.User), qr.M)
	if err != nil {
		g.log.Error("código QR", "err", err)
		g.paginaCuenta(w, r, http.StatusInternalServerError, "", errDe("No se ha podido preparar el código QR."))
		return
	}
	d := &hub.Activar{Marco: g.marco(r, "Código de verificación"), Manual: secreto, Resguardo: resguardo, Cambia: v.Factor, Vinculada: v.Vinculada,
		QR: template.URL("data:image/png;base64," + base64.StdEncoding.EncodeToString(c.PNG()))}
	d.Error = mal
	g.pinta(w, r, status, kitHub(), "cuenta-codigo", d)
}

func (g *gateway) estrenaCodigo(w http.ResponseWriter, r *http.Request, v visita) {
	if err := puedeCambiar(v); err != nil {
		g.paginaCuenta(w, r, http.StatusConflict, "", err)
		return
	}
	now, resguardo := g.clock(), r.PostFormValue("alta")
	secreto, ok := g.pasos.miraAlta(v.Ses.ID, resguardo, now)
	if !ok {
		g.paginaCuenta(w, r, http.StatusBadRequest, "", errDe(caducado))
		return
	}
	b, err := leeSecreto(secreto)
	paso, ok := compruebaTOTP(b, r.PostFormValue("code"), 0, now)
	if err != nil || !ok {
		// No hay nada que acertar: la clave la tiene delante quien escribe.
		g.enseñaCodigo(w, r, v, http.StatusUnauthorized, secreto, resguardo,
			errDe("Ese código no vale. En el servidor son las "+now.In(madrid).Format("15:04:05")+"; si no coincide con tu móvil, corrige su hora."))
		return
	}
	g.cuentas.op.Lock()
	defer g.cuentas.op.Unlock()
	id, codes, err := g.guardaCodigo(v, secreto, b, paso, now)
	if id == "" {
		g.noGuardado(w, r, err)
		return
	}
	g.pasos.quitaAlta(v.Ses.ID)
	llaves := g.siguenLlaves(v, credCuenta(v.usuario.Hash), id)
	r, ok = g.sesionPropia(w, r, v, func(s *session) { s.Fac, s.AMR, s.FactorAt = id, amrOTP, now })
	evento := "codigo_activado"
	if v.Factor {
		evento = "codigo_cambiado"
	}
	g.audit.add(evento, clientIP(r), map[string]string{"usuario": v.User})
	if !ok {
		return
	}
	if err != nil {
		g.log.Error("códigos de recuperación", "err", err)
		g.paginaCuenta(w, r, http.StatusOK, strings.TrimSpace("El código ya es el nuevo, pero los de recuperación siguen siendo los de antes: haz otros. "+llaves), nil)
		return
	}
	g.enseñaCodigos(w, r, codes, llaves)
}

// guardaCodigo pone el código nuevo. id vacío: no ha cambiado nada; con id y un error, lo
// que falta son los de recuperación.
func (g *gateway) guardaCodigo(v visita, secreto string, b []byte, paso uint64, now time.Time) (id string, codes []string, err error) {
	if v.f.clave != clavePanel {
		codes, hashes := nuevosCodigos(nCodigos)
		id, err = g.cuentas.ponFactor(v.Cuenta, secreto, paso, hashes, now)
		return id, codes, err
	}
	return ponFactorPanel(g.cuentas, g.recovery, secreto, b, paso)
}

// ponFactorPanel cambia el código de Administración: gateway.env, el paso ya usado y los
// de recuperación, en ese orden. Lo usan Mi cuenta y «gateway totp».
func ponFactorPanel(s *cuentaStore, recovery *recoveryStore, secreto string, b []byte, paso uint64) (id string, codes []string, err error) {
	id = idFactor(b)
	s.estrena(clavePanel, id, paso)
	if err := setEnv(s.panel.path, claveTOTP, secreto); err != nil {
		return "", nil, err
	}
	s.guardaPasos() // si no se puede, está en memoria y lo guarda el repaso
	codes, err = recovery.generate(nCodigos)
	return id, codes, err
}

func (g *gateway) enseñaCodigos(w http.ResponseWriter, r *http.Request, codes []string, llaves string) {
	g.pinta(w, r, http.StatusOK, kitHub(), "cuenta-codigos", &hub.Codigos{Marco: g.marco(r, "Códigos de recuperación"), Lista: codes, Llaves: llaves})
}

func (g *gateway) quitaMiCodigo(w http.ResponseWriter, r *http.Request, v visita) {
	switch {
	case v.f.clave == clavePanel:
		g.paginaCuenta(w, r, http.StatusConflict, "", errDe("Protege Administración y no se puede quitar; puedes cambiarlo."))
		return
	case !v.Factor:
		g.paginaCuenta(w, r, http.StatusConflict, "", errDe("No tienes código de verificación."))
		return
	}
	if _, ok := g.claveActual(w, r, v); !ok {
		return
	}
	g.cuentas.op.Lock()
	defer g.cuentas.op.Unlock()
	if err := g.cuentas.sinFactor(v.Cuenta); err != nil {
		g.noGuardado(w, r, err)
		return
	}
	aviso := "Código quitado. Se han cerrado las sesiones de los demás dispositivos."
	if len(g.llavesDe(v)) > 0 { // la visita es la de antes de quitarlo
		aviso = "Código quitado, y con él tus llaves de acceso. Se han cerrado las sesiones de los demás dispositivos."
	}
	if len(g.movilesDeCuenta(v)) > 0 {
		aviso += " Los móviles con la app ya no están unidos."
	}
	if apps := g.susConfirmadas(v.usuario); apps != "" && g.cuentas.confirmar.puesto(v.User, v.usuario) {
		aviso += " " + apps + " ya no pueden pedirte que confirmes."
	}
	g.quitaLlaves(v.Cuenta, v.User, "sin código")
	r, ok := g.sesionPropia(w, r, v, func(s *session) { s.Fac, s.AMR, s.FactorAt, s.Llave, s.Movil = "", amrPwd, time.Time{}, "", "" })
	g.audit.add("codigo_quitado", clientIP(r), map[string]string{"usuario": v.User})
	if ok {
		g.paginaCuenta(w, r, http.StatusOK, aviso, nil)
	}
}

func (g *gateway) codigosNuevos(w http.ResponseWriter, r *http.Request, v visita) {
	if !v.Factor {
		g.paginaCuenta(w, r, http.StatusConflict, "", errDe("Activa antes el código de verificación."))
		return
	}
	if err := puedeCambiar(v); err != nil {
		g.paginaCuenta(w, r, http.StatusConflict, "", err)
		return
	}
	if !g.masCodigos.reserve(v.Ses.ID, g.clock()) {
		g.paginaCuenta(w, r, http.StatusTooManyRequests, "", errDe(tooMany(w, loginWindow)))
		return
	}
	var codes []string
	var err error
	if v.f.clave == clavePanel {
		codes, err = g.recovery.generate(nCodigos)
	} else {
		var hashes []string
		codes, hashes = nuevosCodigos(nCodigos)
		err = g.cuentas.cambia(func(m map[string]cuenta) error {
			c, ok := m[v.Cuenta]
			if !ok || c.Factor == nil || c.Factor.ID != v.f.id {
				return errEntretanto
			}
			c.Recovery = hashes
			m[v.Cuenta] = c
			return nil
		})
	}
	if err != nil {
		g.masCodigos.release(v.Ses.ID)
		g.noGuardado(w, r, err)
		return
	}
	g.audit.add("codigos_nuevos", clientIP(r), map[string]string{"usuario": v.User})
	g.enseñaCodigos(w, r, codes, "")
}

// ---- Sesiones y nombre ----

func (g *gateway) cierraSesiones(w http.ResponseWriter, r *http.Request, v visita, action string) {
	now, panel := g.clock(), ""
	if v.Panel != nil {
		panel = v.Panel.ID
	}
	aviso := "Se han cerrado las sesiones de los demás dispositivos."
	switch action {
	case "logout-one":
		id := r.PostFormValue("id")
		if !g.appSessions.revokeSuya(v.User, id, now) && !(v.Vinculada && g.sessions.revokeSuya("", id, now)) {
			g.paginaCuenta(w, r, http.StatusNotFound, "", errDe("Esa sesión ya no está abierta."))
			return
		}
		aviso = "Sesión cerrada."
	case "logout-others":
		g.appSessions.revokeOthers(v.User, v.Ses.ID, now)
		if v.Vinculada {
			g.sessions.revokeOthers("", panel, now)
		}
	case "logout-all":
		g.appSessions.revokeUser(v.User, now)
		if v.Vinculada {
			g.sessions.revoke("", now)
		}
	}
	g.audit.add("app_sesiones_cerradas", clientIP(r), map[string]string{"usuario": v.User})
	if action == "logout-all" {
		g.sale(w, r)
		return
	}
	if len(g.llavesDe(v)) > 0 {
		aviso += " Tus llaves de acceso siguen valiendo: si has perdido un dispositivo, quita la suya."
	}
	if len(g.movilesDeCuenta(v)) > 0 {
		aviso += " Los móviles con la app siguen unidos: si has perdido uno, quítalo."
	}
	if g.appSessions.sinGuardar() || g.sessions.sinGuardar() {
		aviso += " No se ha podido guardar en el disco: si el servidor se reinicia antes de tener sitio, volverían a valer."
	}
	g.paginaCuenta(w, r, http.StatusOK, aviso, nil)
}

var errNombre = errDe("el nombre debe tener entre 1 y 60 caracteres")

// cambiaNombre cambia el nombre visible; el usuario para entrar no cambia.
func (g *gateway) cambiaNombre(r *http.Request, user, name string) (string, error) {
	name = strings.Join(strings.Fields(strings.ToValidUTF8(name, "")), " ")
	if n := utf8.RuneCountInString(name); n < 1 || n > 60 {
		return "", errNombre
	}
	if err := g.users.update(user, func(u *appUser) error { u.Name = name; return nil }); err != nil {
		g.log.Error("cambiar el nombre", "err", err)
		return "", errDe(sinSitio)
	}
	g.audit.add("app_nombre", clientIP(r), map[string]string{"usuario": user})
	return name, nil
}

// postNombre es cambiaNombre desde la propia app (JSON). Lo protege la comprobación de
// origen de todas las peticiones que no son GET.
func (g *gateway) postNombre(w http.ResponseWriter, r *http.Request) {
	v, _ := g.visitaDe(r)
	var in struct {
		Name string `json:"name"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<10)).Decode(&in); err != nil {
		http.Error(w, "datos no válidos", http.StatusBadRequest)
		return
	}
	name, err := g.cambiaNombre(r, v.User, in.Name)
	w.Header().Set("Content-Type", "application/json")
	switch {
	case err == nil:
		json.NewEncoder(w).Encode(map[string]string{"name": name})
		return
	case errors.Is(err, errNombre):
		w.WriteHeader(http.StatusBadRequest)
	default:
		w.WriteHeader(http.StatusInternalServerError)
	}
	json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
}

// rutasCuenta atiende lo de la pasarela dentro de una base; rest es la ruta sin ella.
// false: no es suyo.
func (g *gateway) rutasCuenta(w http.ResponseWriter, r *http.Request, rest string) bool {
	post := r.Method == http.MethodPost
	if !post && !soloLee(r) {
		return false
	}
	switch {
	case rest == "_login":
		g.entra(w, r)
	case rest == "_codigo":
		g.codigo(w, r)
	case rest == "_confirmar":
		g.confirmar(w, r)
	case rest == "_reto" && !post:
		g.reto(w, r)
	case rest == "_logout" && post:
		g.sale(w, r)
	case rest == "_cuenta" && post:
		g.conVisita(http.HandlerFunc(g.postCuenta)).ServeHTTP(w, r)
	case rest == "_cuenta/nombre" && post:
		g.conVisita(http.HandlerFunc(g.postNombre)).ServeHTTP(w, r)
	case rest == "_cuenta" && !post:
		g.conVisita(http.HandlerFunc(g.verCuenta)).ServeHTTP(w, r)
	case !post && (rest == "_cuenta/clave" || rest == "_cuenta/codigo" || rest == "_cuenta/codigos" || rest == "_cuenta/llaves" || rest == "_cuenta/moviles" || rest == "_cuenta/confirmar" || "/"+rest == rutaCuentaExportar):
		g.conVisita(g.conReciente(http.HandlerFunc(g.verCuenta))).ServeHTTP(w, r)
	default:
		return false
	}
	return true
}
