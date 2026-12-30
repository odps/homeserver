package gateway

import (
	"cmp"
	"crypto/sha256"
	"encoding/base64"
	"html/template"
	"net/http"
	"net/url"
	"strings"

	"rsc.io/qr"

	"homeserver/internal/gateway/hub"
)

// Las páginas de la app de Android: unir un móvil, abrir desde ella una página con la sesión
// puesta, y descargarla.

const (
	rutaVincular  = "/_app/vincular"
	rutaAbrir     = "/_app/abrir"
	rutaDescargas = "/descargas/"

	// esquemaApp es el de los enlaces que abren la app.
	esquemaApp = "io.github.odps.homeserver"
	apkApp     = "https://github.com/odps/homeserver/releases/download/app/homeserver.apk"
)

func (g *gateway) rutasApp(mux *http.ServeMux) {
	mux.Handle("GET "+rutaVincular, g.conVisita(http.HandlerFunc(g.vincular)))
	mux.Handle("POST "+rutaVincular, g.conVisita(http.HandlerFunc(g.vincular)))
	mux.Handle("GET "+rutaAbrir, http.HandlerFunc(g.abreDesdeApp))
	mux.Handle("POST "+rutaAbrir, http.HandlerFunc(g.abreDesdeApp))
	mux.Handle("GET /descargas", http.RedirectHandler(rutaDescargas, http.StatusMovedPermanently))
	mux.Handle("GET "+rutaDescargas+"{$}", g.conVisita(http.HandlerFunc(g.descargas)))
}

// aLaApp es un enlace que abre la app. Sale siempre de aquí y con todo escapado: por eso la
// plantilla puede creérselo.
func aLaApp(sitio string, q url.Values) template.URL {
	return template.URL(esquemaApp + "://" + sitio + "?" + q.Encode())
}

// origenDe es la dirección de este servidor. Por http solo se prueba, y solo en localhost.
func origenDe(r *http.Request) string {
	if rpDe(r) == "localhost" {
		return "http://" + r.Host
	}
	return "https://" + r.Host
}

// modeloDe es cómo se llama un móvil.
func modeloDe(s string) string {
	if s = textoCorto(s, 60); s == "" {
		return "Un móvil"
	}
	return s
}

// ---- Unir ----

// esReto dice si es un code_challenge: un SHA-256.
func esReto(s string) bool {
	b, err := enB64.DecodeString(s)
	return err == nil && len(b) == sha256.Size
}

// vincular es GET y POST /_app/vincular, dentro de conVisita: pregunta si se une el móvil y,
// con el sí, vuelve a la app con un código que ella cambia por el alta (hubUne).
func (g *gateway) vincular(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 4<<10)
	v, _ := g.visitaDe(r)
	reto, state, modelo := r.FormValue("code_challenge"), r.FormValue("state"), modeloDe(r.FormValue("model"))
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Cache-Control", "no-store")
	if r.Method == http.MethodPost && !v.Ses.csrfOK(r.PostFormValue("csrf")) {
		g.formularioCaducado(w, r, fallo{})
		return
	}
	switch {
	case !esReto(reto) || state == "" || len(state) > 200:
		g.avisa(w, r, http.StatusBadRequest, "petición no válida", hub.Aviso{
			Que: "Ese enlace no vale", Texto: "Vuelve a la app y pulsa otra vez «Unir este móvil».", Href: "/", Boton: "Ir al inicio"})
		return
	case v.rotas:
		g.avisaRotas(w, r)
		return
	case !v.Factor:
		g.avisa(w, r, http.StatusConflict, "activa antes el código de verificación", hub.Aviso{
			Que: "Antes, activa el código de verificación", Texto: "Es con lo que entrarás si pierdes este móvil. Se activa en un minuto; después vuelve a la app y pulsa otra vez «Unir este móvil».",
			Href: "/_cuenta/codigo", Boton: "Activar el código"})
		return
	case !v.Reciente:
		g.aConfirmar(w, r, rutaVincular+"?"+url.Values{"code_challenge": {reto}, "state": {state}, "model": {modelo}}.Encode())
		return
	case len(g.movilesDeCuenta(v)) >= maxMoviles:
		g.avisa(w, r, http.StatusConflict, errMovilesLleno.Error(), hub.Aviso{
			Que: "No caben más móviles", Texto: "Ya hay 10 unidos a tu cuenta. Quita uno que ya no uses y vuelve a la app.", Href: "/_cuenta/moviles", Boton: "Ver tus móviles"})
		return
	}
	d := &hub.Vincular{Marco: g.marco(r, "Unir este móvil"), Modelo: modelo, Usuario: v.User, Nombre: v.Name, Reto: reto, State: state,
		No: aLaApp("vinculado", url.Values{"error": {"cancelled"}, "state": {state}})}
	if r.Method == http.MethodPost {
		code := g.cuentas.moviles.daCodigo(codigoApp{uso: usoAlta, user: v.User, cuenta: v.Cuenta, cred: credCuenta(v.usuario.Hash), fac: v.f.id, reto: reto}, g.clock())
		d.Vuelve = aLaApp("vinculado", url.Values{"code": {code}, "state": {state}})
		if r.PostFormValue("vuelve") == "" {
			w.Header().Set("Location", string(d.Vuelve))
			w.WriteHeader(http.StatusSeeOther)
			return
		}
	}
	// form-action manda también en las redirecciones de un formulario: sin el esquema de la
	// app, Chrome cortaría la vuelta.
	w.Header().Set("Content-Security-Policy", gatewayCSP+" "+esquemaApp+":")
	g.pinta(w, r, http.StatusOK, kitHub(), "app-vincular", d)
}

// ---- Abrir una página desde la app ----

// noAbribles son las primeras partes de una ruta que la app no puede abrir: las que cambian
// la sesión y las que no son páginas.
var noAbribles = map[string]bool{"_app": true, "login": true, "logout": true, "api": true}

// rutaAbrible dice si path es una ruta de este servidor que la app puede abrir. No se arregla
// lo que no vale: se rechaza.
func rutaAbrible(path string) bool {
	if len(path) > 2048 || path[0] != '/' || path != "/" && safeNext(path) != path {
		return false
	}
	segs := strings.Split(strings.TrimPrefix(rutaDe(path), "/"), "/")
	return !noAbribles[segs[0]] && !deEntrar[segs[0]] && !(len(segs) > 1 && deEntrar[segs[1]])
}

// abreDesdeApp es GET /_app/abrir?c=…: cambia el código de web.open por una sesión en este
// navegador. Dura como cualquiera, pero es de ese móvil: se cierra al quitarlo, y lo delicado
// pide el código.
//
// Con la sesión de otra cuenta abierta, antes lo pregunta y se dice que sí con un POST: el
// enlace lo puede mandar cualquiera, y quien lo abriera seguiría en una cuenta ajena.
func (g *gateway) abreDesdeApp(w http.ResponseWriter, r *http.Request) {
	now := g.clock()
	r.Body = http.MaxBytesReader(w, r.Body, 4<<10)
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Cache-Control", "no-store")
	v, _ := g.visitaDe(r)
	if r.Method == http.MethodPost && (v.Ses == nil || !v.Ses.csrfOK(r.PostFormValue("csrf"))) {
		g.formularioCaducado(w, r, fallo{})
		return
	}
	code := r.FormValue("c")
	if c, ok := g.cuentas.moviles.miraCodigo(code, usoWeb, now); ok && r.Method == http.MethodGet && v.Ses != nil {
		if m, err := g.vivo(c.movil); err == nil && m.user != v.User {
			r = ponVisita(r, v, v.Ses) // de ahí sale el csrf del formulario
			g.pinta(w, r, http.StatusOK, kitHub(), "app-abrir", &hub.CambiaCuenta{Marco: g.marco(r, "Cambiar de cuenta"),
				De: cmp.Or(v.Name, v.User), A: cmp.Or(m.u.Name, m.user), Codigo: code})
			return
		}
	}
	c, ok := g.cuentas.moviles.tomaCodigo(code, usoWeb, now)
	var m movilVivo
	if ok {
		g.cuentas.op.Lock() // como al entrar con llave: quien lo quita a la vez ve lo que se abre
		defer g.cuentas.op.Unlock()
		var err error
		if m, err = g.vivo(c.movil); err != nil {
			ok = false
		}
	}
	if !ok {
		g.avisa(w, r, http.StatusBadRequest, "ese enlace ya no vale", hub.Aviso{
			Que: "Ese enlace ya no vale", Texto: "Dura un minuto y se usa una sola vez. Vuelve a la app y ábrelo otra vez.", Href: "/", Boton: "Ir al inicio"})
		return
	}
	next := c.ruta
	if c.app != "" {
		next = "/" + c.app + "/"
		if s := g.apps[c.app].Site; s != nil {
			next = siteURL(r, s)
		}
	}
	if v.Ses != nil && v.User == m.user {
		http.Redirect(w, r, next, http.StatusSeeOther)
		return
	}
	g.abreCuenta(w, r, paso{user: m.user, cred: credCuenta(m.u.Hash), f: m.f, movil: m.ID, next: next}, amrMovil, now)
}

// ---- Descargarla ----

func (g *gateway) descargas(w http.ResponseWriter, r *http.Request) {
	d := &hub.Descargas{Marco: g.marco(r, "La app para Android"), APK: apkApp,
		Abrir: aLaApp("servidor", url.Values{"u": {origenDe(r)}}), Origen: origenDe(r)}
	if !strings.Contains(r.UserAgent(), "Android") {
		if c, err := qr.Encode(origenDe(r)+rutaDescargas, qr.M); err == nil {
			d.QR = template.URL("data:image/png;base64," + base64.StdEncoding.EncodeToString(c.PNG()))
		}
	}
	g.pinta(w, r, http.StatusOK, kitHub(), "descargas", d)
}
