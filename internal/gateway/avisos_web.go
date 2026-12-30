package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"homeserver/internal/gateway/hub"
	"homeserver/platform/webpush"
)

// /avisos/: la bandeja, los navegadores y móviles donde se han activado y lo que pide su service
// worker. Todo es de la cuenta que ha entrado; un token no pasa (conVisita).

const (
	rutaAvisos    = "/avisos/"
	maxCuerpoPush = 4 << 10
)

func (g *gateway) rutasAvisos(mux *http.ServeMux) {
	ve := func(ruta string, h http.HandlerFunc) { mux.Handle("GET "+ruta, g.conVisita(h)) }
	hace := func(ruta string, h http.HandlerFunc) { mux.Handle("POST "+ruta, g.conVisita(g.conCSRF(h))) }
	mux.Handle("GET /avisos", http.RedirectHandler(rutaAvisos, http.StatusMovedPermanently))
	ve(rutaAvisos+"{$}", g.verAvisos)
	mux.Handle("GET "+rutaAvisos+"sw.js", sinUso(g.conVisita(http.HandlerFunc(g.serviceWorker))))
	mux.Handle("GET "+rutaAvisos+"api/aviso/{id}", sinUso(g.conVisita(http.HandlerFunc(g.verAviso))))
	ve(rutaAvisos+"api/estado", g.estadoAvisos)
	hace(rutaAvisos+"leidos", g.leeAvisos)
	hace(rutaAvisos+"borrar", g.borraAvisos)
	hace(rutaAvisos+"hecho", g.haceAviso)
	hace(rutaAvisos+"posponer", g.posponAviso)
	hace(rutaAvisos+"api/push", g.altaPush)
	hace(rutaAvisos+"push/quitar", g.bajaPush)
	hace(rutaAvisos+"push/prueba", g.pruebaPush)
}

// conCSRF exige el token de los formularios, en el campo de siempre o, si no es un
// formulario, en la cabecera X-CSRF. Pone también el tope del cuerpo.
func (g *gateway) conCSRF(next http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if g.alerts == nil {
			g.noEncontrado(w, r)
			return
		}
		if r.ContentLength > maxCuerpoPush {
			http.Error(w, "es demasiado grande", http.StatusRequestEntityTooLarge)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, maxCuerpoPush)
		token := r.Header.Get("X-CSRF")
		if token == "" {
			token = r.PostFormValue("csrf")
		}
		if v, _ := g.visitaDe(r); !v.Ses.csrfOK(token) {
			g.formularioCaducado(w, r, fallo{Avisos: true})
			return
		}
		next(w, r)
	})
}

// duenoDeVisita es la cuenta que ha entrado.
func duenoDeVisita(v visita) duenoAvisos {
	return duenoAvisos{ID: v.Cuenta, User: v.User, Desde: v.usuario.Created}
}

func jsonAvisos(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

// hecho contesta a un envío que ha ido bien: de vuelta a la bandeja quien espera una
// página, y nada a los demás.
func hecho(w http.ResponseWriter, r *http.Request, ok string) {
	if !pideHTML(r.Header) {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	http.Redirect(w, r, rutaAvisos+ok, http.StatusSeeOther)
}

// bandejaRota contesta cuando no se puede leer o guardar. El motivo, al log.
func (g *gateway) bandejaRota(w http.ResponseWriter, r *http.Request, err error) {
	g.log.Error("bandeja de avisos", "err", err)
	g.falla(w, r, http.StatusServiceUnavailable, "No se ha podido leer o guardar la bandeja. Prueba dentro de un rato.", fallo{
		What: "La bandeja de avisos no va", Text: "No se ha podido leer o guardar. Prueba dentro de un rato."})
}

func (g *gateway) avisoQueNoEsta(w http.ResponseWriter, r *http.Request) {
	g.falla(w, r, http.StatusNotFound, "Eso ya no está.", fallo{Avisos: true, What: "Eso ya no está", Text: "Puede que lo hayas quitado desde otro sitio, o que haya pasado su plazo."})
}

// ---- La página ----

var flashAvisos = map[string]string{
	"quitado": "Quitado: ese dispositivo ya no recibe avisos.",
	"prueba":  "Aviso de prueba enviado. Tarda unos segundos en salir.",
}

func (g *gateway) verAvisos(w http.ResponseWriter, r *http.Request) {
	if g.alerts == nil {
		g.noEncontrado(w, r)
		return
	}
	v, _ := g.visitaDe(r)
	dueno, now := duenoDeVisita(v), g.clock()
	list, err := g.alerts.bandeja.lista(dueno)
	if err != nil {
		g.bandejaRota(w, r, err)
		return
	}
	d := &hub.Avisos{Marco: g.marco(r, "Avisos"), Telegram: g.tambienTelegram(v.User)}
	d.Flash = flashAvisos[r.URL.Query().Get("ok")]
	for _, a := range list {
		titulo := tituloDia(a.Hora, now)
		if n := len(d.Dias); n == 0 || d.Dias[n-1].Titulo != titulo {
			d.Dias = append(d.Dias, hub.DiaAvisos{Titulo: titulo})
		}
		dia := &d.Dias[len(d.Dias)-1]
		app, letra := appDeTipo(a.Tipo), ""
		if g.apps[app].Name != "" {
			l, _ := utf8.DecodeRuneInString(g.appTitle(app))
			letra = strings.ToUpper(string(l))
		}
		corto, largo := recorta(a.Cuerpo)
		dia.Avisos = append(dia.Avisos, hub.AvisoBandeja{ID: a.ID, Titulo: a.Titulo, Cuerpo: corto, Entero: largo, Enlace: a.Enlace, Leido: a.Leido,
			Hora: a.Hora.In(madrid).Format("15:04"), Icono: g.iconoSuyo(app), Letra: letra, Hecho: a.Ref != "", Posponer: a.Posponer, Vuelve: vuelveCuando(a.Vuelve, now)})
		if !a.Leido {
			d.SinLeer++
		}
	}
	if len(list) > 0 {
		d.Ultimo, d.UltimaHora = list[0].ID, list[0].Hora.UTC().Format(time.RFC3339Nano)
	}
	switch {
	case !g.recibeAvisos(v.User):
		d.Parado = "Esta cuenta no recibe avisos."
	case !g.alerts.config().Enabled:
		d.Parado = "Los avisos están apagados en Administración: no llega ninguno nuevo."
	}
	subs, err := g.alerts.push.de(dueno)
	if err != nil { // la bandeja se lee igual
		g.log.Error("suscripciones de avisos", "err", err)
	}
	for _, s := range subs {
		ap := hub.Aparato{ID: s.ID, Nombre: s.Aparato, Desde: s.Creada.In(madrid).Format("02/01/2006"), Este: s.Sesion == v.Ses.ID}
		if ap.Este {
			d.Push = slices.Insert(d.Push, 0, ap)
		} else {
			d.Push = append(d.Push, ap)
		}
	}
	g.pinta(w, r, http.StatusOK, kitHub(), "avisos", d)
}

// Un aviso puede ser tan largo como el resumen de la mañana: de esos se ve el principio, y
// lo demás al pedirlo.
const (
	letrasCorto = 200
	lineasCorto = 5
)

// recorta da lo que se ve de un cuerpo y, si no es todo, el cuerpo entero.
func recorta(cuerpo string) (corto, entero string) {
	corto = cuerpo
	if l := strings.SplitAfterN(corto, "\n", lineasCorto+1); len(l) > lineasCorto {
		corto = strings.Join(l[:lineasCorto], "")
	}
	if r := []rune(corto); len(r) > letrasCorto {
		corto = string(r[:letrasCorto])
		if i := strings.LastIndexByte(corto, '\n'); i > len(corto)/2 { // con la última línea entera
			corto = corto[:i]
		} else if i := strings.LastIndexAny(corto, " \n"); i > 0 { // o sin partir una palabra
			corto = corto[:i]
		}
	}
	// Por unas pocas letras de más no se esconde nada.
	if len(cuerpo)-len(corto) < 60 {
		return cuerpo, ""
	}
	return strings.TrimRight(corto, " \n.,;:") + "…", cuerpo
}

// tituloDia es cómo se llama un día en la lista: «Hoy», «Ayer», «sáb 26 dic».
func tituloDia(t, now time.Time) string {
	t, now = t.In(madrid), now.In(madrid)
	switch dia := t.Format(time.DateOnly); dia {
	case now.Format(time.DateOnly):
		return "Hoy"
	case time.Date(now.Year(), now.Month(), now.Day()-1, 12, 0, 0, 0, madrid).Format(time.DateOnly):
		return "Ayer"
	}
	return [...]string{"dom", "lun", "mar", "mié", "jue", "vie", "sáb"}[t.Weekday()] + " " + strconv.Itoa(t.Day()) + " " +
		[...]string{"ene", "feb", "mar", "abr", "may", "jun", "jul", "ago", "sep", "oct", "nov", "dic"}[t.Month()-1]
}

// vuelveCuando dice cuándo vuelve uno pospuesto; vacío, no lo está.
func vuelveCuando(t, now time.Time) string {
	if t.IsZero() {
		return ""
	}
	t, now = t.In(madrid), now.In(madrid)
	dia := ""
	switch t.Format(time.DateOnly) {
	case now.Format(time.DateOnly):
	case time.Date(now.Year(), now.Month(), now.Day()+1, 12, 0, 0, 0, madrid).Format(time.DateOnly):
		dia = "mañana "
	default:
		dia = "el " + tituloDia(t, now) + " "
	}
	return "Vuelve " + dia + "a las " + t.Format("15:04")
}

// recibeAvisos dice si esa cuenta es la de los avisos.
func (g *gateway) recibeAvisos(user string) bool {
	para := g.alerts.config().User
	if para == "" {
		para = readEnvFile(g.alerts.keysPath)["APPS_USER"]
	}
	return user != "" && user == para
}

// tambienTelegram dice si a esa cuenta le siguen llegando avisos también por Telegram.
func (g *gateway) tambienTelegram(user string) bool {
	c := g.alerts.config()
	return g.recibeAvisos(user) && c.Enabled && g.alerts.hayBot() &&
		(c.porTelegram(grupoApps) || c.porTelegram(grupoServidor))
}

// avisosDeInicio dice si el inicio enseña la bandeja y cuántos hay sin leer: a quien los
// recibe, y a quien los recibía y aún tiene alguno.
func (g *gateway) avisosDeInicio(v visita) (hay bool, sinLeer int) {
	if g.alerts == nil {
		return false, 0
	}
	list, err := g.alerts.bandeja.lista(duenoDeVisita(v))
	if err != nil {
		g.log.Error("bandeja de avisos", "err", err)
	}
	return len(list) > 0 || g.recibeAvisos(v.User), sinLeerDe(list)
}

func sinLeerDe(list []avisoGuardado) (n int) {
	for _, a := range list {
		if !a.Leido {
			n++
		}
	}
	return n
}

// ---- Para el service worker ----

func (g *gateway) serviceWorker(w http.ResponseWriter, r *http.Request) {
	b, err := hub.ServiceWorker()
	if err != nil {
		g.noEncontrado(w, r)
		return
	}
	h := w.Header()
	h.Set("Content-Type", "text/javascript; charset=utf-8")
	h.Set("Cache-Control", "no-cache")
	h.Set("Content-Security-Policy", gatewayCSP)
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(b))
}

func (g *gateway) verAviso(w http.ResponseWriter, r *http.Request) {
	if g.alerts == nil {
		g.noEncontrado(w, r)
		return
	}
	v, _ := g.visitaDe(r)
	a, ok, err := g.alerts.bandeja.uno(duenoDeVisita(v), r.PathValue("id"))
	if err != nil {
		g.bandejaRota(w, r, err)
		return
	}
	if !ok {
		w.Header().Set("Cache-Control", "no-store")
		http.Error(w, "ese aviso no está", http.StatusNotFound)
		return
	}
	jsonAvisos(w, http.StatusOK, map[string]any{"id": a.ID, "titulo": a.Titulo, "cuerpo": a.Cuerpo, "enlace": a.Enlace,
		"hora": a.Hora.In(madrid).Format(time.RFC3339), "silencioso": a.Silencioso})
}

type suscripcionVista struct {
	ID      string `json:"id"`
	Aparato string `json:"aparato"`
	Desde   string `json:"desde"`
	Este    bool   `json:"este"` // la activó esta misma sesión
}

func (g *gateway) estadoAvisos(w http.ResponseWriter, r *http.Request) {
	if g.alerts == nil {
		g.noEncontrado(w, r)
		return
	}
	v, _ := g.visitaDe(r)
	dueno := duenoDeVisita(v)
	list, err := g.alerts.bandeja.lista(dueno)
	subs, errSubs := g.alerts.push.de(dueno)
	if err = errors.Join(err, errSubs); err != nil {
		g.bandejaRota(w, r, err)
		return
	}
	ultimo, clave := "", ""
	if len(list) > 0 {
		ultimo = list[0].ID
	}
	// Sin clave no se pueden activar en el navegador, pero la bandeja sigue.
	if em, err := g.alerts.push.emisor(); err != nil {
		g.log.Error("clave de los avisos en el navegador", "err", err)
	} else {
		clave = em.Clave()
	}
	vistas := []suscripcionVista{}
	for _, s := range subs {
		vistas = append(vistas, suscripcionVista{s.ID, s.Aparato, s.Creada.In(madrid).Format(time.RFC3339), s.Sesion == v.Ses.ID})
	}
	jsonAvisos(w, http.StatusOK, map[string]any{"sin_leer": sinLeerDe(list), "ultimo": ultimo, "clave": clave, "suscripciones": vistas})
}

// ---- Leer y borrar ----

func (g *gateway) leeAvisos(w http.ResponseWriter, r *http.Request) {
	id, todos := r.PostFormValue("id"), r.PostFormValue("todos") == "1"
	if todos {
		id = r.PostFormValue("hasta")
	}
	if id == "" {
		http.Error(w, "falta cuál", http.StatusBadRequest)
		return
	}
	v, _ := g.visitaDe(r)
	hay, err := true, error(nil)
	if todos {
		// Si el último que se veía ya no está ni se sabe de cuándo era, no se marca nada: se
		// vuelve a la bandeja de ahora.
		hora, _ := time.Parse(time.RFC3339Nano, r.PostFormValue("hora"))
		err = g.alerts.bandeja.leeHasta(duenoDeVisita(v), id, hora)
	} else {
		hay, err = g.alerts.bandeja.lee(duenoDeVisita(v), id)
	}
	switch {
	case err != nil:
		g.bandejaRota(w, r, err)
	case !hay:
		g.avisoQueNoEsta(w, r)
	case todos:
		hecho(w, r, "")
	default:
		hecho(w, r, "#a-"+id)
	}
}

// haceAviso es «Hecho»: se lo dice a su app, como desde el móvil (hubHecho).
func (g *gateway) haceAviso(w http.ResponseWriter, r *http.Request) {
	v, _ := g.visitaDe(r)
	a, ok, err := g.alerts.bandeja.uno(duenoDeVisita(v), r.PostFormValue("id"))
	switch {
	case err != nil:
		g.bandejaRota(w, r, err)
		return
	case !ok:
		g.avisoQueNoEsta(w, r)
		return
	case a.Hecho: // en otro sitio, con esta página abierta
		hecho(w, r, "#a-"+a.ID)
		return
	case a.Ref == "":
		g.falla(w, r, http.StatusConflict, "Ese aviso no se puede dar por hecho.", fallo{
			Avisos: true, What: "Eso no se puede dar por hecho", Text: "Ese aviso solo cuenta algo: no hay nada que marcar en su app."})
		return
	}
	switch g.daPorHecho(r.Context(), v.User, v.usuario, a) {
	case http.StatusOK:
		if err := g.alerts.bandeja.hecho(duenoDeVisita(v), a.ID); err != nil {
			g.bandejaRota(w, r, err)
			return
		}
		hecho(w, r, "#a-"+a.ID)
	case http.StatusServiceUnavailable:
		g.falla(w, r, http.StatusServiceUnavailable, "La app de ese aviso no responde. Prueba otra vez en un momento.", fallo{
			Avisos: true, What: "La app de ese aviso no responde", Text: "No se ha marcado nada. Prueba otra vez en un momento."})
	default:
		g.falla(w, r, http.StatusBadGateway, "La app de ese aviso no lo ha podido dar por hecho.", fallo{
			Avisos: true, What: "No se ha podido dar por hecho", Text: "Su app ha dicho que no. Ábrela y márcalo allí."})
	}
}

// posponAviso lo deja leído hasta la hora elegida, contada desde que se pulsa.
func (g *gateway) posponAviso(w http.ResponseWriter, r *http.Request) {
	now := g.clock()
	var hasta time.Time
	switch r.PostFormValue("cuando") {
	case "15min":
		hasta = now.Add(15 * time.Minute)
	case "1h":
		hasta = now.Add(time.Hour)
	case "manana":
		l := now.In(madrid)
		hasta = time.Date(l.Year(), l.Month(), l.Day()+1, 9, 0, 0, 0, madrid)
	default:
		http.Error(w, "falta hasta cuándo", http.StatusBadRequest)
		return
	}
	v, _ := g.visitaDe(r)
	id := r.PostFormValue("id")
	hay, puede, err := g.alerts.bandeja.pospon(duenoDeVisita(v), id, hasta)
	switch {
	case err != nil:
		g.bandejaRota(w, r, err)
	case !hay:
		g.avisoQueNoEsta(w, r)
	case !puede:
		g.falla(w, r, http.StatusConflict, "Ese aviso no se puede posponer.", fallo{
			Avisos: true, What: "Eso no se puede posponer", Text: "Puede que ya esté hecho en otro sitio."})
	default:
		hecho(w, r, "#a-"+id)
	}
}

func (g *gateway) borraAvisos(w http.ResponseWriter, r *http.Request) {
	id, leidos := r.PostFormValue("id"), r.PostFormValue("leidos") == "1"
	if id == "" && !leidos {
		http.Error(w, "falta cuál", http.StatusBadRequest)
		return
	}
	v, _ := g.visitaDe(r)
	err := g.alerts.bandeja.borra(duenoDeVisita(v), func(a avisoGuardado) bool {
		if id != "" {
			return a.ID == id
		}
		return a.Leido && a.Vuelve.IsZero() // el pospuesto aún tiene que volver
	})
	if err != nil {
		g.bandejaRota(w, r, err)
		return
	}
	hecho(w, r, "") // si no estaba, ya está hecho
}

// ---- Los navegadores y los móviles ----

// altaPush apunta este navegador, o lo que haya cambiado de él.
func (g *gateway) altaPush(w http.ResponseWriter, r *http.Request) {
	if mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); mt != "application/json" {
		http.Error(w, "tiene que ser application/json", http.StatusUnsupportedMediaType)
		return
	}
	b, err := io.ReadAll(r.Body)
	if grande := (*http.MaxBytesError)(nil); errors.As(err, &grande) {
		http.Error(w, "es demasiado grande", http.StatusRequestEntityTooLarge)
		return
	}
	var d webpush.Destino
	if err != nil || json.Unmarshal(b, &d) != nil {
		http.Error(w, "datos no válidos", http.StatusBadRequest)
		return
	}
	// La petición la hará el servidor: solo a los servicios que se conocen.
	if err := webpush.Valida(d); err != nil {
		http.Error(w, "ese servicio de avisos no vale", http.StatusBadRequest)
		return
	}
	v, _ := g.visitaDe(r)
	now := g.clock()
	s := suscripcion{Dueno: duenoDeVisita(v), Sesion: v.Ses.ID, Disp: dispDe(r), Cred: credCuenta(v.usuario.Hash), Destino: d, Aparato: aparato(r.UserAgent())}
	id, nueva, fuera, err := g.alerts.push.alta(s, now)
	if err != nil {
		g.log.Error("suscripciones de avisos", "err", err)
		http.Error(w, "no se ha podido guardar", http.StatusServiceUnavailable)
		return
	}
	g.apuntaBajas(fuera)
	if nueva {
		g.audit.add("push_alta", clientIP(r), map[string]string{"usuario": v.User, "aparato": s.Aparato})
	}
	// Si la sesión se ha cerrado mientras tanto, nadie más la quitaría.
	if !slices.ContainsFunc(g.appSessions.list(now), func(x session) bool { return x.ID == v.Ses.ID }) {
		g.alCerrarSesion([]string{v.Ses.ID})
		g.alLogin(w, r)
		return
	}
	jsonAvisos(w, http.StatusCreated, map[string]string{"id": id})
}

// pushSuya da una suscripción de esa cuenta.
func (g *gateway) pushSuya(v visita, id string) (suscripcion, bool) {
	subs, err := g.alerts.push.de(duenoDeVisita(v))
	if err != nil {
		g.log.Error("suscripciones de avisos", "err", err)
	}
	i := slices.IndexFunc(subs, func(s suscripcion) bool { return s.ID == id })
	if i < 0 {
		return suscripcion{}, false
	}
	return subs[i], true
}

// tienePush dice si esa cuenta recibe avisos en algún navegador.
func (g *gateway) tienePush(v visita) bool {
	if g.alerts == nil {
		return false
	}
	subs, _ := g.alerts.push.de(duenoDeVisita(v))
	return slices.ContainsFunc(subs, func(s suscripcion) bool { return s.Movil == "" })
}

func (g *gateway) bajaPush(w http.ResponseWriter, r *http.Request) {
	v, _ := g.visitaDe(r)
	s, ok := g.pushSuya(v, r.PostFormValue("id"))
	if !ok {
		g.avisoQueNoEsta(w, r)
		return
	}
	if s.Movil != "" {
		// Antes de quitarla: si no se puede apuntar, la app la volvería a poner al abrirse.
		g.cuentas.op.Lock()
		defer g.cuentas.op.Unlock()
		if err := g.cuentas.moviles.sinAvisos(s.Movil, true); err != nil {
			g.log.Error("móviles con la app", "err", err)
			g.falla(w, r, http.StatusServiceUnavailable, "No se ha podido quitar. Prueba dentro de un rato.", fallo{
				Avisos: true, What: "No se ha podido quitar", Text: "Prueba dentro de un rato, o desactívalos en la app."})
			return
		}
	}
	g.quitaPush(func(x suscripcion) string {
		if x.ID == s.ID {
			return "quitada"
		}
		return ""
	})
	hecho(w, r, "?ok=quitado")
}

// mandaPrueba manda un aviso de prueba. No espera a la ronda ni se reintenta: quien lo pide
// está mirando. dentro dice si ha llegado a la bandeja; sin eso no hay nada que enseñar.
func (g *gateway) mandaPrueba(ctx context.Context, s suscripcion, now time.Time) (dentro bool, err error) {
	p := g.alerts.push
	a := avisoGuardado{ID: randomToken(6), Hora: now, Tipo: "prueba", Grupo: grupoServidor, Titulo: "Aviso de prueba",
		Cuerpo: "Si ves esto en una notificación, los avisos llegan bien a este navegador.", Enlace: rutaAvisos}
	if s.Movil != "" {
		a.Cuerpo, a.Enlace = "Si ves esto en una notificación, los avisos llegan bien a este móvil.", ""
	}
	if dentro, err := g.alerts.bandeja.mete([]porGuardar{{s.Dueno, a}}); !dentro {
		return false, err
	} else if err != nil {
		g.log.Error("bandeja de avisos", "err", err)
	}
	em, err := p.emisor()
	if err != nil {
		return true, err
	}
	err = mandaA(ctx, em, s, a.ID, urgeAviso)
	g.apuntaBajas(p.resultado(s.ID, a.ID, true, err, g.clock()))
	if errGuarda := p.apunta(); errGuarda != nil {
		g.log.Error("suscripciones de avisos", "err", errGuarda)
	}
	return true, err
}

// pruebaPush manda el de prueba a uno de sus navegadores, y dice si ha salido. El de un
// móvil se pide desde él.
func (g *gateway) pruebaPush(w http.ResponseWriter, r *http.Request) {
	v, _ := g.visitaDe(r)
	s, ok := g.pushSuya(v, r.PostFormValue("id"))
	if !ok || s.Movil != "" {
		g.avisoQueNoEsta(w, r)
		return
	}
	now := g.clock()
	if !g.alerts.push.pruebas.reserve(v.User, now) {
		w.Header().Set("Retry-After", strconv.Itoa(int(entrePrueba.Seconds())))
		g.falla(w, r, http.StatusTooManyRequests, "Espera unos segundos antes de mandar otra.", fallo{
			Avisos: true, What: "Espera un momento", Text: "Acabas de mandar una prueba. Espera unos segundos antes de mandar otra."})
		return
	}
	dentro, err := g.mandaPrueba(r.Context(), s, now)
	switch {
	case !dentro:
		g.bandejaRota(w, r, err)
	case err == nil:
		hecho(w, r, "?ok=prueba")
	case errors.Is(err, webpush.ErrBaja):
		g.falla(w, r, http.StatusGone, "Ese navegador ya no recibe avisos: actívalos otra vez en él.", fallo{
			Avisos: true, What: "Ese navegador ya no recibe avisos", Text: "Se ha quitado de la lista. Ábrelo y actívalos otra vez."})
	default:
		g.log.Warn("aviso de prueba al navegador", "err", err)
		g.falla(w, r, http.StatusBadGateway, "El servicio de avisos del navegador no lo ha aceptado. Prueba dentro de un rato.", fallo{
			Avisos: true, What: "La prueba no ha salido", Text: "El servicio de avisos del navegador no la ha aceptado. Prueba dentro de un rato."})
	}
}
