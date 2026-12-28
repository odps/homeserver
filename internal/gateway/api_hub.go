package gateway

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
)

// /api/v1/hub/…: lo que la app de Android pide a la propia pasarela. Tres operaciones van sin
// token, porque son las que lo dan; las demás, solo con el de un móvil unido (moviles.go).
// Los ejemplos de lo que contestan están en api/fixtures/hub.

const appHub = "hub"

type (
	altaMovil struct {
		Code       string `json:"code"`
		Verifier   string `json:"verifier"`
		PublicKey  string `json:"public_key"`
		Signature  string `json:"signature"`
		Model      string `json:"model"`
		OS         string `json:"os"`
		AppVersion string `json:"app_version"`
	}
	movilUnido struct {
		DeviceID string `json:"device_id"`
		User     string `json:"user"`
		Name     string `json:"name"`
	}
	retoMovil struct {
		Challenge string `json:"challenge"`
		ExpiresIn int    `json:"expires_in"`
	}
	pideAcceso struct {
		DeviceID   string `json:"device_id"`
		Challenge  string `json:"challenge"`
		Signature  string `json:"signature"`
		AppVersion string `json:"app_version"`
	}
	accesoDado struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
		User        string `json:"user"`
		Name        string `json:"name"`
	}
	appInicio struct {
		ID    string `json:"id"`
		Title string `json:"title"`
		Note  string `json:"note,omitempty"`
	}
	inicioApp struct {
		User   string      `json:"user"`
		Name   string      `json:"name"`
		Apps   []appInicio `json:"apps"`
		Unread int         `json:"unread"`
		Web    bool        `json:"web"` // sabe abrir páginas con web.open
	}
	avisoApp struct {
		ID    string    `json:"id"`
		At    time.Time `json:"at"`
		Title string    `json:"title"`
		Body  string    `json:"body,omitempty"`
		App   string    `json:"app,omitempty"`
		Link  string    `json:"link,omitempty"`
		Read  bool      `json:"read"`
	}
	avisosApp struct {
		Notices []avisoApp `json:"notices"`
		Next    string     `json:"next,omitempty"`
		Unread  int        `json:"unread"`
	}
	sinLeerApp struct {
		Unread int `json:"unread"`
	}
	webAbierta struct {
		URL       string `json:"url"`
		ExpiresIn int    `json:"expires_in"`
	}
)

// Las que no piden token y las que sí.
var (
	hubSinToken = map[string]func(*gateway, http.ResponseWriter, *http.Request, time.Time){
		"device.link": (*gateway).hubUne, "device.challenge": (*gateway).hubReto, "device.token": (*gateway).hubAcceso,
	}
	hubConToken = map[string]func(*gateway, http.ResponseWriter, *http.Request, movilVivo, time.Time){
		"home.get": (*gateway).hubInicio, "notice.list": (*gateway).hubAvisos, "notice.read": (*gateway).hubLee, "notice.delete": (*gateway).hubBorra,
		"web.open": (*gateway).hubAbre, "device.unlink": (*gateway).hubDesune,
	}
)

// apiHub atiende una operación; api ya ha mirado que sea un POST.
func (g *gateway) apiHub(w http.ResponseWriter, r *http.Request, op string) {
	now, s := g.clock(), g.cuentas.moviles
	sin, con := hubSinToken[op], hubConToken[op]
	if sin == nil && con == nil {
		g.fallaAPI(w, r, http.StatusNotFound, "")
		return
	}
	if mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mt != "application/json" {
		g.fallaAPI(w, r, http.StatusBadRequest, "El cuerpo tiene que ser JSON (Content-Type: application/json).")
		return
	}
	if sin != nil {
		red := ipKey(clientIP(r))
		if s.fallos.lleno(red, now) || !s.red.reserve(red, now) {
			g.fallaAPI(w, r, http.StatusTooManyRequests, "")
			return
		}
		if g.limitarCuerpo(w, r, maxCuerpoLlave) {
			sin(g, w, r, now)
		}
		return
	}
	m, err := g.conAcceso(r)
	switch {
	case errors.Is(err, errMovilNoVale): // si se ha quitado, se lo dirá device.token
		g.fallaAPI(w, r, http.StatusUnauthorized, "")
	case err != nil:
		g.log.Error("móviles con la app", "err", err)
		g.fallaAPI(w, r, http.StatusServiceUnavailable, "")
	case !g.apiLimite.reserve("movil:"+m.ID, now):
		g.fallaAPI(w, r, http.StatusTooManyRequests, "")
	case g.limitarCuerpo(w, r, maxCuerpoLlave):
		con(g, w, r, m, now)
	}
}

// pideHub lee lo que se pide. Un campo que no existe es un error: mejor que se note.
func (g *gateway) pideHub(w http.ResponseWriter, r *http.Request, v any) bool {
	b, err := io.ReadAll(r.Body)
	if grande := (*http.MaxBytesError)(nil); errors.As(err, &grande) {
		g.fallaAPI(w, r, http.StatusRequestEntityTooLarge, "")
		return false
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err != nil || dec.Decode(v) != nil || dec.Decode(new(any)) != io.EOF {
		g.fallaAPI(w, r, http.StatusBadRequest, "")
		return false
	}
	return true
}

func daHub(w http.ResponseWriter, r *http.Request, v any) {
	b, _ := json.Marshal(v)
	cabecerasAPI(w.Header(), pedidoDe(r))
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", strconv.Itoa(len(b)))
	w.Write(b)
}

// ---- Sin token ----

const (
	movilOtraVez = "El enlace ha caducado. Vuelve a pulsar «Unir este móvil»."
	movilOtro    = "Este móvil no ha podido demostrar que es el que se unió. Desvincúlalo y únelo otra vez."
)

// movilFallido cuenta y apunta algo que no vale.
func (g *gateway) movilFallido(r *http.Request, user, motivo string, now time.Time) {
	ip := clientIP(r)
	g.cuentas.moviles.fallos.reserve(ipKey(ip), now)
	d := map[string]string{"motivo": motivo}
	if user != "" {
		d["usuario"] = user
	}
	g.audit.add("movil_fallido", ip, d)
}

// hubUne es device.link: el código que dio la página de unir, por un móvil unido.
func (g *gateway) hubUne(w http.ResponseWriter, r *http.Request, now time.Time) {
	var in altaMovil
	if !g.pideHub(w, r, &in) {
		return
	}
	s := g.cuentas.moviles
	clave, ok := leeClave(in.PublicKey)
	if !ok {
		g.fallaAPI(w, r, http.StatusBadRequest, "La clave del móvil no vale: tiene que ser P-256.")
		return
	}
	// La firma, antes que el código: solo lo gasta quien tiene la clave.
	if !firmaBuena(clave, "homeserver/alta\n"+in.Code, in.Signature) {
		g.movilFallido(r, "", "firma", now)
		g.fallaAPI(w, r, http.StatusBadRequest, movilOtraVez)
		return
	}
	c, ok := s.tomaCodigo(in.Code, usoAlta, now)
	sum := sha256.Sum256([]byte(in.Verifier))
	if !ok || subtle.ConstantTimeCompare([]byte(base64.RawURLEncoding.EncodeToString(sum[:])), []byte(c.reto)) != 1 {
		g.movilFallido(r, c.user, "código", now)
		g.fallaAPI(w, r, http.StatusBadRequest, movilOtraVez)
		return
	}
	g.cuentas.op.Lock()
	defer g.cuentas.op.Unlock()
	u, existe := g.users.get(c.user)
	e := g.cuentas.de(c.user, u)
	switch {
	case e.err != nil:
		g.fallaAPI(w, r, http.StatusServiceUnavailable, "")
		return
	case !existe || u.Disabled || e.id != c.cuenta || credCuenta(u.Hash) != c.cred || e.f.id != c.fac || c.fac == "":
		g.movilFallido(r, c.user, "la cuenta ha cambiado", now)
		g.fallaAPI(w, r, http.StatusBadRequest, movilOtraVez)
		return
	case !s.nuevos.reserve(e.id, now):
		g.fallaAPI(w, r, http.StatusTooManyRequests, "")
		return
	}
	g.saneaMoviles(true)
	n := movil{ID: "dev_" + randomToken(16), Modelo: modeloDe(in.Model), SO: textoCorto(in.OS, 40), Clave: clave,
		Alta: now.UTC(), Uso: now.UTC(), Version: textoCorto(in.AppVersion, 40)}
	n.Nombre = n.Modelo
	antes, err := s.pon(e.id, c.cred, c.fac, n)
	switch {
	case errors.Is(err, errMovilesLleno):
		s.nuevos.release(e.id)
		g.fallaCon(w, r, http.StatusConflict, "conflict", err.Error())
		return
	case err != nil:
		s.nuevos.release(e.id)
		g.log.Error("móviles con la app", "err", err)
		g.fallaAPI(w, r, http.StatusServiceUnavailable, "")
		return
	}
	if len(antes) > 0 { // de quien fuera: era este mismo móvil
		g.appSessions.repasa(now, func(x *session) bool { return x.Movil != "" && slices.Contains(antes, x.Movil) })
	}
	g.audit.add("movil_nuevo", clientIP(r), map[string]string{"usuario": c.user, "aparato": n.Modelo})
	daHub(w, r, movilUnido{n.ID, c.user, cmp.Or(u.Name, c.user)})
}

// hubReto es device.challenge. Contesta igual exista o no el móvil.
func (g *gateway) hubReto(w http.ResponseWriter, r *http.Request, now time.Time) {
	var in struct {
		DeviceID string `json:"device_id"`
	}
	if g.pideHub(w, r, &in) {
		daHub(w, r, retoMovil{g.cuentas.moviles.daReto(in.DeviceID, now), int(vidaRetoMovil.Seconds())})
	}
}

// hubAcceso es device.token.
func (g *gateway) hubAcceso(w http.ResponseWriter, r *http.Request, now time.Time) {
	var in pideAcceso
	if !g.pideHub(w, r, &in) {
		return
	}
	s := g.cuentas.moviles
	m, err := g.vivo(in.DeviceID)
	switch {
	case errors.Is(err, errMovilNoVale):
		g.movilFallido(r, "", "no está", now)
		g.fallaCon(w, r, http.StatusUnauthorized, "device_revoked", "Este móvil ya no está unido a tu cuenta.")
		return
	case err != nil: // no se sabe: que la app no borre nada
		g.log.Error("móviles con la app", "err", err)
		g.fallaAPI(w, r, http.StatusServiceUnavailable, "")
		return
	case !firmaBuena(m.Clave, "homeserver/token\n"+in.DeviceID+"\n"+in.Challenge, in.Signature):
		g.movilFallido(r, m.user, "firma", now)
		g.fallaAPI(w, r, http.StatusUnauthorized, movilOtro)
		return
	case !s.gastaReto(in.Challenge, in.DeviceID, now): // lo último: solo lo gasta quien tiene la clave
		g.movilFallido(r, m.user, "reto", now)
		g.fallaCon(w, r, http.StatusUnauthorized, "invalid_challenge", "Has tardado demasiado. Prueba otra vez.")
		return
	case !s.piden.reserve(m.ID, now):
		g.fallaAPI(w, r, http.StatusTooManyRequests, "")
		return
	}
	if err := s.usa(m.cuenta, m.movil, textoCorto(in.AppVersion, 40), now); err != nil {
		g.log.Error("móviles con la app: el último uso", "err", err)
	}
	daHub(w, r, accesoDado{s.daAcceso(m.ID, now), int(vidaAcceso.Seconds()), m.user, cmp.Or(m.u.Name, m.user)})
}

// ---- Con el token de un móvil ----

func (g *gateway) hubInicio(w http.ResponseWriter, r *http.Request, m movilVivo, _ time.Time) {
	if !g.pideHub(w, r, &struct{}{}) {
		return
	}
	out := inicioApp{User: m.user, Name: cmp.Or(m.u.Name, m.user), Apps: []appInicio{}, Web: true}
	// Como quien no abre Administración: así no sale lo que el inicio manda allí.
	for _, t := range g.tarjetas(r, m.user, m.u, false) {
		out.Apps = append(out.Apps, appInicio{t.App, t.Titulo, t.Nota})
	}
	if list, err := g.avisosDe(m); err != nil { // las apps se ven igual
		g.log.Error("bandeja de avisos", "err", err)
	} else {
		out.Unread = sinLeerDe(list)
	}
	daHub(w, r, out)
}

func duenoDeMovil(m movilVivo) duenoAvisos {
	return duenoAvisos{ID: m.cuenta, User: m.user, Desde: m.u.Created}
}

func (g *gateway) avisosDe(m movilVivo) ([]avisoGuardado, error) {
	if g.alerts == nil {
		return nil, nil
	}
	return g.alerts.bandeja.lista(duenoDeMovil(m))
}

// daSinLeer contesta a un cambio de la bandeja.
func (g *gateway) daSinLeer(w http.ResponseWriter, r *http.Request, m movilVivo, err error) {
	var list []avisoGuardado
	if err == nil {
		list, err = g.avisosDe(m)
	}
	if err != nil {
		g.log.Error("bandeja de avisos", "err", err)
		g.fallaAPI(w, r, http.StatusServiceUnavailable, "")
		return
	}
	daHub(w, r, sinLeerApp{sinLeerDe(list)})
}

const (
	pocosAvisos  = 50
	muchosAvisos = 100
)

func (g *gateway) hubAvisos(w http.ResponseWriter, r *http.Request, m movilVivo, _ time.Time) {
	in := struct {
		Limit  *int   `json:"limit"`
		Before string `json:"before"`
	}{}
	if !g.pideHub(w, r, &in) {
		return
	}
	n := pocosAvisos
	if in.Limit != nil {
		n = *in.Limit
	}
	if n < 1 || n > muchosAvisos {
		g.fallaAPI(w, r, http.StatusBadRequest, "limit va de 1 a 100.")
		return
	}
	list, err := g.avisosDe(m)
	if err != nil {
		g.daSinLeer(w, r, m, err)
		return
	}
	out := avisosApp{Notices: []avisoApp{}, Unread: sinLeerDe(list)}
	if in.Before != "" {
		desde, ok := sigueEn(list, in.Before)
		if !ok {
			g.fallaAPI(w, r, http.StatusBadRequest, "before no es de una lista anterior.")
			return
		}
		list = list[desde:]
	}
	for _, a := range list[:min(n, len(list))] {
		x := avisoApp{ID: a.ID, At: a.Hora.UTC(), Title: a.Titulo, Body: a.Cuerpo, Read: a.Leido}
		if app := appDeTipo(a.Tipo); g.apps[app].Name != "" {
			x.App = app
		}
		if strings.HasPrefix(a.Enlace, "/") && safeNext(a.Enlace) == a.Enlace { // el de otro puerto, no
			x.Link = a.Enlace
		}
		out.Notices = append(out.Notices, x)
	}
	if n < len(list) {
		u := list[n-1]
		out.Next = u.ID + "." + strconv.FormatInt(u.Hora.UnixNano(), 10)
	}
	daHub(w, r, out)
}

// sigueEn es por dónde sigue la lista después del aviso de un «next». Si lo han borrado, por
// su hora.
func sigueEn(list []avisoGuardado, next string) (int, bool) {
	i := strings.LastIndexByte(next, '.')
	if i < 0 {
		return 0, false
	}
	ns, err := strconv.ParseInt(next[i+1:], 10, 64)
	if err != nil {
		return 0, false
	}
	if j := slices.IndexFunc(list, func(a avisoGuardado) bool { return a.ID == next[:i] }); j >= 0 {
		return j + 1, true
	}
	if j := slices.IndexFunc(list, func(a avisoGuardado) bool { return a.Hora.UnixNano() < ns }); j >= 0 {
		return j, true
	}
	return len(list), true
}

func (g *gateway) hubLee(w http.ResponseWriter, r *http.Request, m movilVivo, _ time.Time) {
	var in struct {
		ID   string    `json:"id"`
		UpTo string    `json:"up_to"`
		At   time.Time `json:"at"`
	}
	if !g.pideHub(w, r, &in) {
		return
	}
	if (in.ID == "") == (in.UpTo == "") {
		g.fallaAPI(w, r, http.StatusBadRequest, "Hay que decir uno (id) o hasta cuál (up_to y at).")
		return
	}
	if g.alerts == nil {
		g.daSinLeer(w, r, m, nil)
		return
	}
	if in.UpTo != "" {
		g.daSinLeer(w, r, m, g.alerts.bandeja.leeHasta(duenoDeMovil(m), in.UpTo, in.At))
		return
	}
	hay, err := g.alerts.bandeja.lee(duenoDeMovil(m), in.ID)
	if err == nil && !hay {
		g.fallaAPI(w, r, http.StatusNotFound, "Ese aviso ya no está.")
		return
	}
	g.daSinLeer(w, r, m, err)
}

func (g *gateway) hubBorra(w http.ResponseWriter, r *http.Request, m movilVivo, _ time.Time) {
	var in struct {
		ID string `json:"id"`
	}
	if !g.pideHub(w, r, &in) {
		return
	}
	if in.ID == "" {
		g.fallaAPI(w, r, http.StatusBadRequest, "Falta cuál (id).")
		return
	}
	var err error
	if g.alerts != nil {
		err = g.alerts.bandeja.borra(duenoDeMovil(m), func(a avisoGuardado) bool { return a.ID == in.ID })
	}
	g.daSinLeer(w, r, m, err)
}

// hubAbre es web.open: una dirección de un solo uso que abre esa página en el navegador con
// la sesión puesta (abreDesdeApp).
func (g *gateway) hubAbre(w http.ResponseWriter, r *http.Request, m movilVivo, now time.Time) {
	var in struct {
		Path string `json:"path"`
		App  string `json:"app"`
	}
	if !g.pideHub(w, r, &in) {
		return
	}
	switch {
	case (in.Path == "") == (in.App == ""):
		g.fallaAPI(w, r, http.StatusBadRequest, "Hay que decir una ruta (path) o una app (app).")
		return
	case in.App != "" && (g.apps[in.App].Name == "" || !m.u.allows(in.App)):
		g.fallaAPI(w, r, http.StatusForbidden, "Tu cuenta no tiene esta app.")
		return
	case in.Path != "" && !rutaAbrible(in.Path):
		g.fallaAPI(w, r, http.StatusBadRequest, "Solo se puede abrir una ruta de este servidor.")
		return
	}
	c := g.cuentas.moviles.daCodigo(codigoApp{uso: usoWeb, movil: m.ID, app: in.App, ruta: in.Path}, now)
	daHub(w, r, webAbierta{origenDe(r) + rutaAbrir + "?c=" + c, int(vidaCodigoApp.Seconds())})
}

func (g *gateway) hubDesune(w http.ResponseWriter, r *http.Request, m movilVivo, now time.Time) {
	if !g.pideHub(w, r, &struct{}{}) {
		return
	}
	g.cuentas.op.Lock()
	defer g.cuentas.op.Unlock()
	if err := g.bajaMovil(r, m.user, m.ID, "", now); err != nil { // no vale, y el repaso lo guarda
		g.log.Error("móviles con la app", "err", err)
	}
	daHub(w, r, struct{}{})
}
