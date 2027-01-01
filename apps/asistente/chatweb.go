package asistente

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"homeserver/platform/app"
	"homeserver/platform/httpx"
	"homeserver/platform/textx"
	"homeserver/platform/ui"
)

// La página del chat. Es la misma conversación que Telegram; lo que se escribe aquí no se
// copia allí. Sin JavaScript funciona con formularios.

const (
	maxPagina   = 60               // mensajes de una vez
	maxTexto    = 8000             // letras de un mensaje
	maxCuerpo   = 32 << 10         // de una petición JSON
	latido      = 20 * time.Second // para que nadie dé el stream por muerto
	vidaStream  = 5 * time.Minute  // quién mira lo comprueba la pasarela al abrirlo: con la sesión cerrada, no más
	maxLarga    = 25 * time.Second
	esperaForma = 20 * time.Second // lo que espera la página sin JavaScript a la respuesta
)

// Por dónde se entra al chat (identidad.Quien.Via). Lo de uno no vale en las rutas del otro.
const (
	soloWeb = "web" // una sesión en el navegador
	soloApp = "app" // un móvil unido (api.go)
)

// quienPide dice si quien pide es la cuenta unida al asistente y viene por via: ni un token,
// tampoco el del propio asistente, ni otra cuenta. Si no, status y why son lo que se contesta.
func (a *agent) quienPide(r *http.Request, via string) (c config, status int, why string) {
	c, who := a.cfg(), app.User(r)
	switch {
	case !who.IsUser():
		return c, http.StatusUnauthorized, "Entra con tu cuenta para hablar con Talia."
	case c.AppsUser == "":
		return c, http.StatusForbidden, "Talia todavía no está unida a ninguna cuenta. Se hace en Administración, Talia."
	case who.User != c.AppsUser:
		return c, http.StatusForbidden, esDeOtra
	case who.Via == "": // aún no se tiene la clave con la que firma la pasarela
		return c, http.StatusServiceUnavailable, "Talia acaba de arrancar y todavía no puede comprobar quién eres. Vuelve a cargar la página en un momento."
	case who.Via != via && via == soloApp:
		return c, http.StatusForbidden, "Esto solo lo puede pedir la app, en un móvil unido a tu cuenta."
	case who.Via != via:
		return c, http.StatusForbidden, "El chat solo se abre entrando con tu cuenta en el navegador. Con un token no se puede."
	}
	return c, 0, ""
}

const esDeOtra = "Esta Talia es de otra cuenta, y sus conversaciones solo las ve ella."

// persona es quienPide para la página. Si no es ella, contesta aquí (una página que lo
// explica, o el error en JSON) y ok es false.
func (a *agent) persona(rw http.ResponseWriter, r *http.Request) (c config, ok bool) {
	c, status, why := a.quienPide(r, soloWeb)
	if status == 0 {
		return c, true
	}
	if quiereJSON(r) {
		fallaJSON(rw, status, "sin_permiso", why)
	} else {
		rw.Header().Set("Cache-Control", "no-store")
		noPuede(rw, status, why)
	}
	return config{}, false
}

// noPuede explica por qué no se atiende algo; httpx lo pone en una página.
func noPuede(rw http.ResponseWriter, status int, why string) { http.Error(rw, why, status) }

func quiereJSON(r *http.Request) bool {
	return strings.HasPrefix(r.URL.Path, "/chat/")
}

func fallaJSON(rw http.ResponseWriter, status int, codigo, mensaje string) {
	rw.Header().Set("Content-Type", "application/json")
	rw.Header().Set("Cache-Control", "no-store")
	rw.WriteHeader(status)
	json.NewEncoder(rw).Encode(map[string]any{"error": map[string]string{"codigo": codigo, "mensaje": mensaje}})
}

func daJSON(rw http.ResponseWriter, status int, v any) {
	rw.Header().Set("Content-Type", "application/json")
	rw.Header().Set("Cache-Control", "no-store")
	rw.WriteHeader(status)
	json.NewEncoder(rw).Encode(v)
}

// propia dice si la petición sale de una página de aquí. Los navegadores ponen la cabecera
// en todas, y una página no la puede cambiar.
func propia(r *http.Request) bool { return r.Header.Get("Sec-Fetch-Site") == "same-origin" }

// pideJSON comprueba una petición de chat.js y lee su cuerpo en in.
func (a *agent) pideJSON(rw http.ResponseWriter, r *http.Request, in any) (c config, ok bool) {
	if c, ok = a.persona(rw, r); !ok {
		return c, false
	}
	if mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); mt != "application/json" || !propia(r) {
		fallaJSON(rw, http.StatusForbidden, "sin_permiso", "Esto solo se puede pedir desde la página del chat.")
		return c, false
	}
	if mal := (errPedido{}); errors.As(leeJSON(rw, r, maxCuerpo, in), &mal) {
		fallaJSON(rw, mal.status, mal.codigo, mal.mensaje)
		return c, false
	}
	return c, true
}

// leeJSON lee en in el cuerpo de una petición. Uno vacío vale: in se queda como estaba.
func leeJSON(rw http.ResponseWriter, r *http.Request, tope int64, in any) error {
	err := json.NewDecoder(http.MaxBytesReader(rw, r.Body, tope)).Decode(in)
	var grande *http.MaxBytesError
	switch {
	case errors.As(err, &grande):
		return errPedido{http.StatusRequestEntityTooLarge, "demasiado_largo", muyLargo}
	case err != nil && !errors.Is(err, io.EOF):
		return noSeEntiende
	}
	return nil
}

var noSeEntiende = errPedido{http.StatusBadRequest, codInterno, "No se ha entendido la petición."}

const muyLargo = "Es demasiado largo: caben 8.000 letras."

// chatRutas pone las rutas del chat.
func (a *agent) chatRutas(site *httpx.Site) {
	w := chatWeb{a, site}
	site.HandleFunc("GET /{$}", w.pagina)
	site.HandleFunc("POST /{$}", w.formEscribe)
	site.HandleFunc("POST /preguntas/{id}", w.formPregunta)
	site.HandleFunc("POST /turnos/{id}/{que}", w.formTurno)
	site.HandleFunc("POST /acciones", w.formAccion)
	site.HandleFunc("POST /vaciar", w.formVacia)
	site.HandleFunc("POST /chat/vaciar", w.vacia)
	site.HandleFunc("POST /chat/mensajes", w.escribe)
	s := &subidas{chatWeb: w, marcha: map[string]chan struct{}{}}
	adjuntosRutas(site, s)
	apiRutas(site, s)
	site.HandleFunc("POST /chat/turnos/{id}/{que}", w.turno)
	site.HandleFunc("POST /chat/preguntas/{id}", w.pregunta)
	site.HandleFunc("POST /chat/acciones", w.accion)
	site.HandleFunc("GET /chat/directo", w.directo)
	site.HandleFunc("GET /chat/sync", w.sync)
}

type chatWeb struct {
	a    *agent
	site *httpx.Site
}

// ---- Escribir ----

type opcionElegida struct {
	Mensaje int64 `json:"mensaje"`
	N       int   `json:"n"`
}

type pedido struct {
	IDCliente string         `json:"id_cliente"`
	Texto     string         `json:"texto"`
	Hace      float64        `json:"hace"` // segundos que ha esperado en la página, sin red
	Opcion    *opcionElegida `json:"opcion"`
}

// errPedido es algo que hay que corregir de lo que ha llegado.
type errPedido struct {
	status          int
	codigo, mensaje string
}

func (e errPedido) Error() string { return e.mensaje }

// deWeb es el destino de un turno escrito aquí: lo que hay que enseñar ya va en los eventos.
type deWeb struct{}

func (deWeb) empieza(context.Context, turno) func()            { return func() {} }
func (deWeb) contesta(context.Context, turno, respuesta) error { return nil }
func (deWeb) falla(context.Context, turno, string, []aviso)    {}

// recibeWeb es lo que hacen el formulario y chat.js. seq es el evento de una orden.
func (a *agent) recibeWeb(ctx context.Context, c config, in pedido) (r recibo, seq int64, err error) {
	texto := strings.TrimSpace(strings.ReplaceAll(in.Texto, "\r\n", "\n"))
	if !idVale(in.IDCliente) {
		return r, 0, noSeEntiende
	}
	e := entrada{Texto: texto, Dicho: a.ahora(), Via: viaWeb, IDCliente: in.IDCliente}
	if in.Hace > 0 && in.Hace <= 48*3600 {
		e.Dicho = e.Dicho.Add(-time.Duration(in.Hace * float64(time.Second)))
	}
	if in.Opcion != nil {
		// Lo que pone en un botón lo escribió el modelo: el texto sale de lo guardado, y entra
		// diciendo que es un botón. La página no lo puede hacer pasar por escrito.
		op, err := a.store.opcionDe(ctx, conversacion(c), c.AppsUser, *in.Opcion)
		if err != nil {
			return r, 0, err
		}
		e.Texto, e.Etiqueta = op, buttonLabel
	}
	switch n := utf8.RuneCountInString(e.Texto); {
	case n == 0:
		return r, 0, errPedido{http.StatusBadRequest, codInterno, "Escribe algo primero."}
	case n > maxTexto:
		return r, 0, errPedido{http.StatusRequestEntityTooLarge, "demasiado_largo", muyLargo}
	}
	if in.Opcion == nil && strings.HasPrefix(texto, "/") {
		if seq, ok, err := a.ordenWeb(ctx, c, in.IDCliente, texto); ok || err != nil {
			return recibo{Fin: yaEsta}, seq, err
		}
	}
	r, err = a.recibe(ctx, c, e, deWeb{})
	switch {
	case errors.Is(err, errColaLlena):
		err = errPedido{http.StatusConflict, "cola_llena", "Ya hay varios mensajes esperando. Espera a que conteste."}
	case errors.Is(err, errOtroMensaje):
		err = errPedido{http.StatusConflict, "repetido", "Ese mensaje ya se había mandado con otro texto."}
	}
	return r, 0, err
}

// idVale dice si un id_cliente puede serlo. Los que empiezan por tg: son los de Telegram.
func idVale(id string) bool {
	return len(id) >= 8 && len(id) <= 64 && !strings.HasPrefix(id, "tg:")
}

// ordenWeb atiende una orden escrita en la página. No entra en el hilo: es un evento.
func (a *agent) ordenWeb(ctx context.Context, c config, id, texto string) (seq int64, ok bool, err error) {
	chat, q := conversacion(c), &a.piezas().cola
	q.entra.Lock()
	defer q.entra.Unlock()
	o, ya := q.ordenDe(id)
	if !ya {
		g, ok := a.ordenDada(ctx, c, chat, texto)
		if !ok {
			return 0, false, nil
		}
		o = ordenAtendida{id: id, falta: &g}
		q.apuntaOrden(o) // antes de guardar nada: si eso falla y la repiten, no se hace dos veces
	}
	if o.falta == nil {
		return o.seq, true, nil
	}
	err = pgx.BeginFunc(ctx, a.store.db, func(tx pgx.Tx) error {
		if err := a.store.ponDueno(ctx, tx, chat, c.AppsUser); err != nil {
			return err
		}
		seq, err = a.store.publica(ctx, tx, chat, c.AppsUser, 0, evOrden, *o.falta)
		return err
	})
	if err != nil {
		return 0, true, err
	}
	q.apuntaOrden(ordenAtendida{id: id, seq: seq})
	a.avisaPaginas(chat)
	return seq, true, nil
}

// ordenDada hace una orden y da lo que se cuenta de ella; false, no es ninguna.
func (a *agent) ordenDada(ctx context.Context, c config, chat int64, texto string) (g evOrdenDada, ok bool) {
	var r aviso
	if cmd, _ := parteOrden(texto); (cmd == "/nuevo" || cmd == "/new") && a.ocupada(chat) {
		r, ok = aviso{Texto: "Espera a que conteste, o páralo, y luego empezamos de nuevo."}, true
	} else {
		r, ok = a.orden(ctx, c, viaWeb, texto)
	}
	if !ok {
		return g, false
	}
	p := newPseudonyms(a.store, chat, false)
	g = evOrdenDada{Pide: p.hideText(ctx, cutClean(texto, 200))}
	if !ordenViva(texto) {
		if cmd, _ := parteOrden(texto); cmd == "/memoria" { // de lo olvidado no queda copia
			r.Texto = reCitado().ReplaceAllString(r.Texto, "…")
		}
		g.Aviso = avisoGuardado{Texto: p.hideText(ctx, r.Texto), Botones: r.Botones}
	}
	return g, true
}

var reCitado = lazyRe(`«[^»]*»`)

// ordenViva dice si una orden solo enseña lo que hay. De esas no se guarda la respuesta: se
// vuelve a mirar, y así no queda copia de una nota o un recuerdo que se ha borrado.
func ordenViva(texto string) bool {
	cmd, resto := parteOrden(texto)
	return resto == "" && slices.Contains([]string{"/notas", "/memoria", "/ubicacion", "/ubicación"}, cmd)
}

// contestaErr responde en JSON a un error.
func (w chatWeb) contestaErr(rw http.ResponseWriter, err error) {
	mal := w.a.paraContar(err)
	fallaJSON(rw, mal.status, mal.codigo, mal.mensaje)
}

// paraContar es un error como se le dice a la persona. Lo que no está escrito para ella, al log.
func (a *agent) paraContar(err error) (mal errPedido) {
	if !errors.As(err, &mal) {
		a.log.Error("chat", "err", app.Cause(err))
		mal = errPedido{http.StatusInternalServerError, codInterno, "Algo ha fallado. Prueba otra vez."}
	}
	return mal
}

func (w chatWeb) escribe(rw http.ResponseWriter, r *http.Request) {
	var in pedido
	c, ok := w.a.pideJSON(rw, r, &in)
	if !ok {
		return
	}
	rec, seq, err := w.a.recibeWeb(r.Context(), c, in)
	if err != nil {
		w.contestaErr(rw, err)
		return
	}
	status := http.StatusAccepted
	if rec.Repetido {
		status = http.StatusOK
	}
	out := map[string]any{"turno": rec.Turno, "seq": seq}
	if rec.Borrado { // que no se quede esperando a verlo en el hilo
		out["borrado"] = true
	}
	daJSON(rw, status, out)
}

// formEscribe es el formulario sin JavaScript: espera un rato a la respuesta y vuelve a la
// página, que la enseña o se recarga sola hasta que esté.
func (w chatWeb) formEscribe(rw http.ResponseWriter, r *http.Request) {
	c, ok := w.formulario(rw, r)
	if !ok {
		return
	}
	in := pedido{IDCliente: r.PostForm.Get("id_cliente"), Texto: r.PostForm.Get("texto")}
	if cmd, resto := parteOrden(in.Texto); cmd == "/borrar" && resto == "" {
		httpx.Back(rw, r, "/?vaciar=1#vaciar", "")
		return
	}
	if m, n, ok := strings.Cut(r.PostForm.Get("opcion"), ":"); ok {
		id, _ := strconv.ParseInt(m, 10, 64)
		num, err := strconv.Atoi(n)
		if err != nil {
			num = -1
		}
		in.Opcion = &opcionElegida{id, num}
	}
	rec, _, err := w.a.recibeWeb(r.Context(), c, in)
	var mal errPedido
	switch {
	case errors.As(err, &mal):
		if mal.codigo == "repetido" { // ya había llegado: no se le vuelve a poner en la caja
			in.Texto = ""
		}
		w.pinta(rw, r, c, app.Bad(mal.mensaje), in.Texto)
		return
	case err != nil:
		w.site.Fail(rw, r, "escribir", err)
		return
	}
	espera := time.After(esperaForma)
	if r.PostForm.Get("directo") != "" { // desde el inicio: se contesta ya en la página del chat
		espera = time.After(0)
	}
	select {
	case <-rec.Fin:
	case <-espera:
	case <-r.Context().Done():
	case <-w.a.piezas().directo.parando:
	}
	httpx.Back(rw, r, "/#fin", "")
}

// formulario comprueba un POST de la página sin JavaScript. Que venga de aquí lo mira ya la
// pasarela; si el navegador lo dice, se mira también.
func (w chatWeb) formulario(rw http.ResponseWriter, r *http.Request) (c config, ok bool) {
	if c, ok = w.a.persona(rw, r); !ok {
		return c, false
	}
	if r.Header.Get("Sec-Fetch-Site") != "" && !propia(r) {
		noPuede(rw, http.StatusForbidden, "Esto solo se puede pedir desde la página del chat.")
		return c, false
	}
	return c, httpx.Form(rw, r, 64<<10) // 8.000 letras con tilde, escapadas, pasan de 32 KB
}

// ---- Los turnos ----

func (a *agent) sobreTurno(ctx context.Context, c config, id int64, que string) error {
	switch que {
	case "parar":
		var estado string
		err := a.store.db.QueryRow(ctx, `SELECT state FROM turns WHERE id = $1 AND chat_id = $2 AND owner = $3`,
			id, conversacion(c), c.AppsUser).Scan(&estado)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		switch {
		case err == nil && a.para(ctx, id):
			return nil
		case estado == string(turnoEspera), estado == string(turnoEnCurso):
			return a.paraSuelto(ctx, c, id)
		}
		return errPedido{http.StatusConflict, "ya_no_vale", "Eso ya no se está contestando."}
	case "reintentar":
		_, err := a.reintenta(ctx, c, id, deWeb{})
		switch {
		case errors.Is(err, errNoReintenta):
			return errPedido{http.StatusConflict, "ya_no_vale", "Eso ya no se puede reintentar. Escríbemelo otra vez."}
		case errors.Is(err, errColaLlena):
			return errPedido{http.StatusConflict, "cola_llena", "Ya hay varios mensajes esperando. Espera a que conteste."}
		}
		return err
	}
	return errPedido{http.StatusNotFound, "ya_no_vale", "Eso no existe."}
}

func (w chatWeb) turno(rw http.ResponseWriter, r *http.Request) {
	c, ok := w.a.pideJSON(rw, r, &struct{}{})
	if !ok {
		return
	}
	que := r.PathValue("que")
	if err := w.a.sobreTurno(r.Context(), c, httpx.ID(r), que); err != nil {
		w.contestaErr(rw, err)
		return
	}
	status := http.StatusOK
	if que == "reintentar" {
		status = http.StatusAccepted
	}
	daJSON(rw, status, map[string]any{"turno": httpx.ID(r)})
}

func (w chatWeb) formTurno(rw http.ResponseWriter, r *http.Request) {
	if c, ok := w.formulario(rw, r); ok {
		w.vuelve(rw, r, c, w.a.sobreTurno(r.Context(), c, httpx.ID(r), r.PathValue("que")))
	}
}

// vuelve a la página después de un formulario, o la enseña con lo que ha ido mal.
func (w chatWeb) vuelve(rw http.ResponseWriter, r *http.Request, c config, err error) {
	var mal errPedido
	switch {
	case errors.As(err, &mal):
		w.pinta(rw, r, c, app.Bad(mal.mensaje), "")
	case err != nil:
		w.site.Fail(rw, r, "chat", err)
	default:
		httpx.Back(rw, r, "/#fin", "")
	}
}

// ---- Las preguntas ----

// sobrePregunta contesta a una confirmación. id es el nuestro: el código de la app no sale
// nunca del servidor.
func (a *agent) sobrePregunta(ctx context.Context, c config, id string, si bool) (filaAsk, error) {
	var q filaAsk
	if !reUUIDEntero().MatchString(id) {
		return q, errPedido{http.StatusNotFound, "ya_no_vale", saidGone}
	}
	list, err := a.store.asks(ctx, conversacion(c), c.AppsUser, `x.id = $3`, id)
	if err != nil {
		return q, err
	}
	if len(list) == 0 {
		return q, errPedido{http.StatusNotFound, "ya_no_vale", saidGone}
	}
	q, err = a.resuelveAsk(ctx, c, list[0], si, viaWeb)
	if errors.Is(err, errRetry) {
		return q, errPedido{http.StatusServiceUnavailable, codInterno, saidRetry}
	}
	return q, err
}

var reUUIDEntero = lazyRe(`^[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}$`)

func (w chatWeb) pregunta(rw http.ResponseWriter, r *http.Request) {
	var in struct {
		Si *bool `json:"si"`
	}
	c, ok := w.a.pideJSON(rw, r, &in)
	if !ok {
		return
	}
	if in.Si == nil {
		fallaJSON(rw, http.StatusBadRequest, codInterno, "No se ha entendido la petición.")
		return
	}
	q, err := w.a.sobrePregunta(r.Context(), c, r.PathValue("id"), *in.Si)
	if err != nil {
		w.contestaErr(rw, err)
		return
	}
	v := w.a.vistaAsk(q)
	daJSON(rw, http.StatusOK, map[string]string{"estado": v.Estado, "texto": v.Fin})
}

func (w chatWeb) formPregunta(rw http.ResponseWriter, r *http.Request) {
	c, ok := w.formulario(rw, r)
	if !ok {
		return
	}
	si := r.PostForm.Get("si")
	if si != "1" && si != "0" {
		http.Error(rw, "error", http.StatusBadRequest)
		return
	}
	_, err := w.a.sobrePregunta(r.Context(), c, r.PathValue("id"), si == "1")
	w.vuelve(rw, r, c, err)
}

// ---- Los botones de los avisos ----

// sobreAviso atiende un botón de los que pone el programa («Olvidar»).
func (a *agent) sobreAviso(ctx context.Context, c config, dato string) (aviso, error) {
	if len(dato) <= 64 {
		if r, ok := a.accionMemoria(ctx, c, dato); ok {
			return r, nil
		}
	}
	return aviso{}, errPedido{http.StatusConflict, "ya_no_vale", saidGone}
}

func (w chatWeb) accion(rw http.ResponseWriter, r *http.Request) {
	var in struct {
		Dato string `json:"dato"`
	}
	c, ok := w.a.pideJSON(rw, r, &in)
	if !ok {
		return
	}
	v, err := w.a.sobreAviso(r.Context(), c, in.Dato)
	if err != nil {
		w.contestaErr(rw, err)
		return
	}
	daJSON(rw, http.StatusOK, vistaAviso{Texto: trozos(v.Texto, c.Apps), Botones: botones(v.Botones)})
}

// formAccion, además de hacerlo, tiene que enseñar lo que se contesta: puede ser otra
// pregunta («¿Olvido todo?»).
func (w chatWeb) formAccion(rw http.ResponseWriter, r *http.Request) {
	c, ok := w.formulario(rw, r)
	if !ok {
		return
	}
	v, err := w.a.sobreAviso(r.Context(), c, r.PostForm.Get("dato"))
	if err == nil {
		err = w.a.avisoSuelto(r.Context(), c, v)
	}
	w.vuelve(rw, r, c, err)
}

func (a *agent) avisoSuelto(ctx context.Context, c config, v aviso) error {
	chat := conversacion(c)
	g := evOrdenDada{Aviso: avisoGuardado{Texto: newPseudonyms(a.store, chat, false).hideText(ctx, v.Texto), Botones: v.Botones}}
	err := pgx.BeginFunc(ctx, a.store.db, func(tx pgx.Tx) error {
		_, err := a.store.publica(ctx, tx, chat, c.AppsUser, 0, evOrden, g)
		return err
	})
	a.avisaPaginas(chat)
	return err
}

// ---- En directo ----

// directo es el stream de eventos (SSE). No se queda con una conexión a la base: la usa el
// momento de leer y espera a que lo despierten.
func (w chatWeb) directo(rw http.ResponseWriter, r *http.Request) {
	c, ok := w.a.persona(rw, r)
	if !ok {
		return
	}
	if s := r.Header.Get("Sec-Fetch-Site"); s != "" && s != "same-origin" {
		fallaJSON(rw, http.StatusForbidden, "sin_permiso", "Esto solo se puede pedir desde la página del chat.")
		return
	}
	chat, d := conversacion(c), &w.a.piezas().directo
	desde := numero(r.URL.Query().Get("desde"))
	if n := numero(r.Header.Get("Last-Event-ID")); n > desde { // el navegador, al volver solo
		desde = n
	}
	o, sale, ok := d.entra(chat, &d.streams, maxStreams)
	if !ok {
		rw.Header().Set("Retry-After", "10")
		fallaJSON(rw, http.StatusServiceUnavailable, codInterno, "Hay demasiadas páginas del chat abiertas.")
		return
	}
	defer sale()
	h := rw.Header()
	h.Set("Content-Type", "text/event-stream; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Accel-Buffering", "no")
	rc := http.NewResponseController(rw)
	manda := func(id int64, tipo tipoEvento, datos any) error {
		b, err := json.Marshal(datos)
		if err != nil {
			return err
		}
		if id > 0 {
			fmt.Fprintf(rw, "id: %d\n", id)
		}
		_, err = fmt.Fprintf(rw, "event: %s\ndata: %s\n\n", tipo, b)
		return err
	}
	// Si se contesta enseguida, la respuesta sale antes que lo de progreso: contarlo después
	// dejaría la página pensando para siempre.
	progresa := func(v vivo) {
		de, _ := v.Datos.(enMarcha)
		if m, ok := d.ahora(chat); ok && m.Turno == de.Turno {
			manda(0, v.Tipo, v.Datos)
		}
	}
	fmt.Fprint(rw, "retry: 3000\n\n")
	latir := time.NewTicker(latido)
	defer latir.Stop()
	fin := time.NewTimer(vidaStream)
	defer fin.Stop()
	primera, leer := true, true
	for {
		if leer {
			if w.a.cfg().AppsUser != c.AppsUser || conversacion(w.a.cfg()) != chat {
				manda(0, evResinc, struct{}{}) // el asistente es ahora de otra cuenta
				rc.Flush()
				return
			}
			evs, hasta, falta, err := w.a.pendientes(r.Context(), c, desde)
			if err != nil {
				if r.Context().Err() == nil {
					w.a.log.Error("chat en directo", "err", app.Cause(err))
				}
				return // el navegador vuelve solo
			}
			if falta {
				manda(0, evResinc, struct{}{})
				rc.Flush()
				return
			}
			for _, e := range evs {
				if manda(e.Seq, e.Tipo, e.Datos) != nil {
					return
				}
			}
			leer, desde = hasta > desde, hasta // hasta que no quede nada
			if leer {
				continue
			}
			if primera {
				primera = false
				if m, ok := d.ahora(chat); ok {
					manda(0, evTurnoInicio, enMarcha{Turno: m.Turno})
					if m.Texto != "" {
						manda(0, evHerrInicio, m)
					}
				}
			}
			if rc.Flush() != nil {
				return
			}
		}
		select {
		case <-o.despierta:
			leer = true
			// Lo de progreso que quede es de antes de esto.
			for vacio := false; !vacio; {
				select {
				case v := <-o.vivos:
					progresa(v)
				default:
					vacio = true
				}
			}
		case v := <-o.vivos:
			progresa(v)
			if rc.Flush() != nil {
				return
			}
		case <-latir.C:
			fmt.Fprint(rw, ": .\n\n")
			if rc.Flush() != nil {
				return
			}
		case <-fin.C:
			manda(0, evReconectar, map[string]string{"motivo": "maximo"})
			rc.Flush()
			return
		case <-d.parando:
			manda(0, evReconectar, map[string]string{"motivo": "despliegue"})
			rc.Flush()
			return
		case <-r.Context().Done():
			return
		}
	}
}

func numero(s string) int64 {
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n < 0 {
		return 0
	}
	return n
}

// sync es el respaldo del stream: espera a que haya algo, como mucho lo que se le diga.
func (w chatWeb) sync(rw http.ResponseWriter, r *http.Request) {
	c, ok := w.a.persona(rw, r)
	if !ok {
		return
	}
	if !propia(r) {
		fallaJSON(rw, http.StatusForbidden, "sin_permiso", "Esto solo se puede pedir desde la página del chat.")
		return
	}
	chat, d, q := conversacion(c), &w.a.piezas().directo, r.URL.Query()
	desde := numero(q.Get("desde"))
	o, sale, ok := d.entra(chat, &d.largas, maxLargas)
	if !ok {
		rw.Header().Set("Retry-After", "10")
		fallaJSON(rw, http.StatusServiceUnavailable, codInterno, "Hay demasiadas páginas del chat abiertas.")
		return
	}
	defer sale()
	tope := time.NewTimer(min(time.Duration(numero(q.Get("esperar")))*time.Second, maxLarga))
	defer tope.Stop()
	for espera := true; ; {
		evs, hasta, falta, err := w.a.pendientes(r.Context(), c, desde)
		if err != nil {
			w.contestaErr(rw, err)
			return
		}
		if falta || len(evs) > 0 || !espera {
			if evs == nil {
				evs = []enviado{}
			}
			out := map[string]any{"eventos": evs, "hasta": hasta, "resincronizar": falta}
			if m, ok := d.ahora(chat); ok {
				out["marcha"] = m
			}
			daJSON(rw, http.StatusOK, out)
			return
		}
		desde = hasta
		select {
		case <-o.despierta:
		case <-o.vivos:
			espera = false
		case <-tope.C:
			espera = false
		case <-d.parando:
			espera = false
		case <-r.Context().Done():
			return
		}
	}
}

// ---- Lo que se ve ----

type (
	vistaMensaje struct {
		ID       int64         `json:"id"`
		Turno    int64         `json:"turno"`
		De       string        `json:"de"` // persona | talia
		Via      string        `json:"via,omitempty"`
		Cuando   time.Time     `json:"cuando"`
		Texto    []bloque      `json:"texto"`
		Etiqueta string        `json:"etiqueta,omitempty"`
		Cliente  string        `json:"id_cliente,omitempty"` // el que le puso la página: sabe así que le llegó
		Opciones []vistaOpcion `json:"opciones,omitempty"`
		Avisos   []vistaAviso  `json:"avisos,omitempty"`
	}
	vistaOpcion struct {
		N     int    `json:"n"`
		Texto string `json:"texto"`
	}
	vistaBoton struct {
		Texto string `json:"texto"`
		Dato  string `json:"dato"`
	}
	vistaAviso struct {
		Texto   []bloque     `json:"texto"`
		Botones []vistaBoton `json:"botones,omitempty"`
	}
	vistaError struct {
		Turno        int64    `json:"turno"`
		Codigo       string   `json:"codigo"`
		Mensaje      string   `json:"mensaje"`
		Reintentable bool     `json:"reintentable"`
		Hecho        []string `json:"hecho,omitempty"`
	}
	vistaAsk struct {
		ID     string    `json:"id"`
		Turno  int64     `json:"turno"`
		Titulo string    `json:"titulo"`
		Texto  string    `json:"texto"`
		Porque string    `json:"porque,omitempty"`
		Borra  bool      `json:"borra"`
		Caduca time.Time `json:"caduca"`
		Estado string    `json:"estado"`
		Fin    string    `json:"fin,omitempty"`
	}
	vistaOrden struct {
		Seq     int64        `json:"seq"`
		Pide    string       `json:"pide,omitempty"`
		Texto   []bloque     `json:"texto"`
		Botones []vistaBoton `json:"botones,omitempty"`
		Cuando  time.Time    `json:"cuando"`
	}
)

// Hora y Dia son los de España, vaya como vaya el reloj de quien mira.
func (v *vistaMensaje) Hora() string { return v.Cuando.In(madrid).Format("15:04") }
func (v *vistaOrden) Hora() string   { return v.Cuando.In(madrid).Format("15:04") }

func botones(ops []opcion) []vistaBoton {
	var out []vistaBoton
	for _, o := range ops {
		out = append(out, vistaBoton{o.Texto, o.Dato})
	}
	return out
}

// mensajeGuardado es una fila de messages con lo que se sabe de su turno.
type mensajeGuardado struct {
	ID       int64
	Role     string
	Texto    string
	Cuando   time.Time
	Guardado time.Time
	Turno    int64
	Via      string
	Estado   string
	Codigo   string
	Repite   bool
	Cliente  string // solo de la web
}

// mensajes lee los de la cuenta que cumplan where, del más nuevo al más viejo. No están los
// que solo cuentan cómo acabó una pregunta (sin turno, pero con said_at): se ven en ella.
func (s store) mensajes(ctx context.Context, chat int64, dueno, where string, args ...any) ([]mensajeGuardado, error) {
	rows, err := s.db.Query(ctx, `SELECT x.id, x.role, x.sealed, coalesce(x.said_at, x.created_at), x.created_at, coalesce(x.turn_id, 0),
			coalesce(t.via, 'telegram'), coalesce(t.state, ''), coalesce(t.error_code, ''), coalesce(`+sePuedeReintentar+`, false),
			CASE WHEN t.via = 'web' THEN coalesce(t.client_id, '') ELSE '' END
		FROM chats c, messages x LEFT JOIN turns t ON t.id = x.turn_id
		WHERE `+deEstaCuenta+` AND NOT (x.turn_id IS NULL AND x.said_at IS NOT NULL) AND `+where+`
		ORDER BY x.id DESC LIMIT `+strconv.Itoa(maxPagina), append([]any{chat, dueno}, args...)...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (m mensajeGuardado, err error) {
		var sealed []byte
		if err := r.Scan(&m.ID, &m.Role, &sealed, &m.Cuando, &m.Guardado, &m.Turno, &m.Via, &m.Estado, &m.Codigo, &m.Repite, &m.Cliente); err != nil {
			return m, err
		}
		m.Texto, err = s.box.OpenString(sealTurn, sealed)
		return m, err
	})
}

var (
	rePendiente = lazyRe(`\n\(Pendiente de que la persona pulse el botón: [^\n]*\)\s*$`)
	reOpciones  = lazyRe(`\n\(Opciones: ([^\n]*)\)\s*$`)
)

// separaRespuesta quita de una respuesta guardada lo que solo es para el modelo.
func separaRespuesta(s string) (texto string, opciones []string) {
	s = rePendiente().ReplaceAllString(stripToolsMark(s), "")
	if m := reOpciones().FindStringSubmatchIndex("\n" + s); m != nil {
		s = "\n" + s
		opciones, s = strings.Split(s[m[2]:m[3]], " | "), s[:m[0]]
	}
	return strings.TrimSpace(s), opciones
}

func (a *agent) vistaMensaje(ctx context.Context, c config, p *pseudonyms, m mensajeGuardado) *vistaMensaje {
	v := &vistaMensaje{ID: m.ID, Turno: m.Turno, De: "persona", Via: m.Via, Cuando: m.Cuando.In(madrid)}
	texto := m.Texto
	if m.Role == "user" {
		v.Cliente = m.Cliente
		if v.Etiqueta, texto = separaEtiqueta(texto); v.Etiqueta == buttonLabel { // eso es para el modelo
			v.Etiqueta, v.Texto = "", sinFormato(p.revealAnswer(ctx, texto)) // y lo que pone lo escribió él
			return v
		}
		v.Etiqueta = mayuscula(textx.Line(p.reveal(ctx, strings.Trim(v.Etiqueta, "[]")), maxTexto))
		if v.Etiqueta != "" && texto == miraEsto { // eso no lo ha escrito la persona
			return v
		}
		v.Texto = sinFormato(p.reveal(ctx, texto))
		return v
	}
	v.De = "talia"
	texto, opciones := separaRespuesta(texto)
	v.Texto = trozos(p.revealAnswer(ctx, texto), c.Apps)
	for i, o := range opciones {
		v.Opciones = append(v.Opciones, vistaOpcion{i, textx.Line(p.reveal(ctx, o), maxTexto)})
	}
	return v
}

func (a *agent) vistaAvisos(ctx context.Context, c config, p *pseudonyms, avisos []avisoGuardado) []vistaAviso {
	var out []vistaAviso
	for _, g := range avisos {
		texto, bs := p.reveal(ctx, g.Texto), g.Botones
		if g.Recuerdo != "" {
			// ok, aunque ya no esté: entonces dice que se ha olvidado, y sin botón.
			v, _ := a.avisoRecuerdo(ctx, c.AppsUser, "m:o:"+g.Recuerdo)
			if texto, bs = v.Texto, v.Botones; g.Cambio && len(bs) > 0 {
				texto = strings.Replace(texto, loRecordare, "He cambiado un recuerdo. Ahora es: ", 1)
			}
		}
		out = append(out, vistaAviso{trozos(texto, c.Apps), botones(bs)})
	}
	return out
}

func (a *agent) vistaAsk(q filaAsk) *vistaAsk {
	v := &vistaAsk{ID: q.ID, Turno: q.Turno, Titulo: q.Titulo, Texto: q.Texto, Porque: q.Porque, Borra: q.Borra,
		Caduca: q.Caduca.In(madrid), Estado: q.Estado, Fin: q.Fin}
	if v.Estado == askPendiente && !a.ahora().Before(q.Caduca) {
		// Qué era, y nada de si se hizo: se pudo contestar en la versión anterior, y eso solo lo
		// sabe la app.
		v.Estado, v.Fin = askCaducada, strings.TrimPrefix(q.Texto+" — Ha caducado.", " — ")
	}
	return v
}

func (a *agent) vistaOrden(ctx context.Context, c config, p *pseudonyms, e evento, g evOrdenDada) *vistaOrden {
	v := &vistaOrden{Seq: e.Seq, Pide: p.reveal(ctx, g.Pide), Cuando: e.Cuando.In(madrid)}
	if g.Aviso.Recuerdo != "" { // de un turno que no llegó al final
		o := a.vistaAvisos(ctx, c, p, []avisoGuardado{g.Aviso})[0]
		v.Texto, v.Botones = o.Texto, o.Botones
		return v
	}
	texto, bs := p.reveal(ctx, g.Aviso.Texto), g.Aviso.Botones
	if ordenViva(v.Pide) {
		if r, ok := a.orden(ctx, c, viaWeb, v.Pide); ok {
			texto, bs = r.Texto, r.Botones
		}
	}
	v.Texto, v.Botones = trozos(texto, c.Apps), botones(bs)
	return v
}

// opcionDe da el texto (con etiquetas) de un botón que puso el modelo.
func (s store) opcionDe(ctx context.Context, chat int64, dueno string, o opcionElegida) (string, error) {
	ms, err := s.mensajes(ctx, chat, dueno, `x.role = 'assistant' AND x.id = $3`, o.Mensaje)
	if err != nil {
		return "", err
	}
	if len(ms) == 1 {
		if _, ops := separaRespuesta(ms[0].Texto); o.N >= 0 && o.N < len(ops) {
			return ops[o.N], nil
		}
	}
	return "", errPedido{http.StatusConflict, "ya_no_vale", "Ese botón ya no vale. Escríbemelo."}
}

// elemento es una cosa de la conversación, en su orden. Solo lleva una.
type elemento struct {
	Dia      string        `json:"dia,omitempty"`  // una raya con la fecha
	Raya     string        `json:"raya,omitempty"` // o con otra cosa
	Mensaje  *vistaMensaje `json:"mensaje,omitempty"`
	Pregunta *vistaAsk     `json:"pregunta,omitempty"`
	Orden    *vistaOrden   `json:"orden,omitempty"`
	Error    *vistaError   `json:"error,omitempty"`
	Espera   int64         `json:"espera,omitempty"` // turno sin contestar todavía
}

type paginaChat struct {
	ui.Page
	Cuenta    string
	Hilo      []elemento
	Seq       int64 // lo último que ya está pintado
	Antes     int64 // hay más, de antes de este
	Viejos    bool  // se están viendo los de antes
	EnMarcha  bool
	Otra      int64 // cambia cada vez: a la misma dirección con #fin, sin JavaScript, no se recarga
	Borrador  string
	IDCliente string
	Falta     string // qué falta por configurar
	Vacio     bool
	Vaciar    bool       // pregunta si se borra (?vaciar=1)
	Telegram  bool       // está conectado
	Recuerdos []recuerdo // los últimos, al lado en una pantalla ancha
}

// ejemplos son lo que se puede tocar con la conversación vacía. Se mandan tal cual: solo
// preguntan, que un toque no apunte nada.
var ejemplos = []string{"¿Qué tengo mañana por la tarde?", "¿Cómo va el mes de gastos?", "¿Qué me queda por hacer esta semana?"}

const recuerdosAlLado = 12

func (w chatWeb) pagina(rw http.ResponseWriter, r *http.Request) {
	if c, ok := w.a.persona(rw, r); ok {
		w.pinta(rw, r, c, nil, "")
	}
}

func (w chatWeb) pinta(rw http.ResponseWriter, r *http.Request, c config, mal error, borrador string) {
	p := &paginaChat{Cuenta: c.AppsUser, Borrador: borrador, IDCliente: nuevoUUID(), Otra: time.Now().Unix()}
	p.Tab, p.Script, p.Error, p.Class = "chat", "chat.js", mal, "con-chat"
	if mal != nil {
		p.Status = http.StatusUnprocessableEntity
	}
	p.Falta, p.Telegram = c.falta(), c.TelegramToken != "" && c.TelegramUser != 0
	antes := int64(0)
	if r.Method == http.MethodGet {
		antes = numero(r.URL.Query().Get("antes"))
	}
	if err := w.a.monta(r.Context(), c, p, antes); err != nil {
		w.site.Fail(rw, r, "chat", err)
		return
	}
	if p.Vacio {
		p.Class += " chat-vacio"
	}
	p.Vaciar = !p.Vacio && !p.Viejos && r.URL.Query().Get("vaciar") == "1"
	if list, err := w.a.store.recuerdos(r.Context(), c.AppsUser); err != nil {
		w.a.log.Error("recuerdos al lado del chat", "err", app.Cause(err)) // el chat sale igual
	} else {
		// Los delicados no salen sin buscarlos: la pantalla la puede ver cualquiera.
		list = slices.DeleteFunc(list, func(m recuerdo) bool { return m.Delicado })
		slices.Reverse(list)
		p.Recuerdos = list[:min(len(list), recuerdosAlLado)]
	}
	if err := w.site.Render(rw, r, "chat.html", p); err != nil {
		w.site.Fail(rw, r, "chat", err)
	}
}

// falta es lo que hay que configurar para que se conteste; vacío, nada.
func (c config) falta() string {
	if c.BaseURL == "" || c.APIKey == "" {
		return "Falta elegir el modelo en Administración, Talia. Hasta entonces no puedo contestar."
	}
	return ""
}

// monta lee la conversación para la página.
func (a *agent) monta(ctx context.Context, c config, d *paginaChat, antes int64) error {
	chat := conversacion(c)
	// El número, lo primero: lo que llegue mientras se lee lo volverá a mandar el stream, y
	// chat.js no pinta dos veces lo mismo.
	var reset time.Time
	err := a.store.db.QueryRow(ctx, `SELECT last_seq, greatest(reset_at, '0001-01-02'::timestamptz) FROM chats WHERE chat_id = $1`, chat).Scan(&d.Seq, &reset)
	if errors.Is(err, pgx.ErrNoRows) {
		d.Vacio = true
		return nil
	}
	if err != nil {
		return err
	}
	where, args := `true`, []any{}
	if d.Viejos = antes > 0; d.Viejos {
		where, args = `x.id < $3`, []any{antes}
	}
	ms, err := a.store.mensajes(ctx, chat, c.AppsUser, where, args...)
	if err != nil {
		return err
	}
	if len(ms) == maxPagina {
		d.Antes = ms[len(ms)-1].ID
	}
	slices.Reverse(ms)
	turnos := []int64{}
	for _, m := range ms {
		if m.Turno != 0 && !slices.Contains(turnos, m.Turno) {
			turnos = append(turnos, m.Turno)
		}
	}
	asks, err := a.store.asks(ctx, chat, c.AppsUser, `x.turn_id = ANY($3)`, turnos)
	if err != nil {
		return err
	}
	rows, err := a.store.db.Query(ctx, `SELECT x.seq, x.kind, coalesce(x.turn_id, 0), x.created_at, x.sealed FROM events x, chats c
		WHERE `+deEstaCuenta+` AND x.owner = $2 AND x.kind IN ('mensaje.fin', 'turno.error', 'orden') ORDER BY x.seq`, chat, c.AppsUser)
	if err != nil {
		return err
	}
	evs, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (e evento, err error) {
		var tipo string
		err = r.Scan(&e.Seq, &tipo, &e.Turno, &e.Cuando, &e.sealed)
		e.Tipo = tipoEvento(tipo)
		return e, err
	})
	if err != nil {
		return err
	}
	p := newPseudonyms(a.store, chat, false)
	avisos, errores, ordenes := map[int64][]avisoGuardado{}, map[int64]evError{}, []*vistaOrden{}
	for _, e := range evs {
		var err error
		switch e.Tipo {
		case evMensajeFin:
			var g evMensaje
			err = a.store.abreEvento(e, &g)
			avisos[g.ID] = g.Avisos
		case evTurnoError:
			var g evError
			err = a.store.abreEvento(e, &g)
			errores[e.Turno] = g // el último intento
		case evOrden:
			var g evOrdenDada
			if err = a.store.abreEvento(e, &g); err == nil && !d.Viejos {
				ordenes = append(ordenes, a.vistaOrden(ctx, c, p, e, g))
			}
		}
		if err != nil {
			return err
		}
	}

	dia := ""
	pon := func(cuando time.Time, e elemento) {
		if s := diaTexto(cuando); s != dia {
			dia = s
			d.Hilo = append(d.Hilo, elemento{Dia: s})
		}
		d.Hilo = append(d.Hilo, e)
	}
	nuevo := func(cuando time.Time) { // la raya de /nuevo, antes de lo primero que hay detrás
		if !reset.IsZero() && reset.Year() > 1 && cuando.After(reset) {
			if len(d.Hilo) > 0 {
				d.Hilo = append(d.Hilo, elemento{Raya: "Conversación nueva"})
			}
			reset = time.Time{}
		}
	}
	ponOrdenes := func(hasta time.Time) {
		for len(ordenes) > 0 && ordenes[0].Cuando.Before(hasta) {
			nuevo(ordenes[0].Cuando)
			pon(ordenes[0].Cuando, elemento{Orden: ordenes[0]})
			ordenes = ordenes[1:]
		}
	}
	contestado := map[int64]bool{}
	for _, m := range ms {
		if m.Role == "assistant" {
			contestado[m.Turno] = true
		}
	}
	for i, m := range ms {
		ponOrdenes(m.Guardado)
		nuevo(m.Guardado)
		v := a.vistaMensaje(ctx, c, p, m)
		v.Avisos = a.vistaAvisos(ctx, c, p, avisos[m.ID])
		if i < len(ms)-1 || d.Viejos {
			v.Opciones = nil // ya se ha seguido hablando
		}
		pon(m.Cuando, elemento{Mensaje: v})
		if m.Role == "assistant" {
			for _, q := range asks {
				if q.Turno == m.Turno && m.Turno != 0 {
					d.Hilo = append(d.Hilo, elemento{Pregunta: a.vistaAsk(q)})
				}
			}
			continue
		}
		switch estadoTurno(m.Estado) {
		case turnoEspera, turnoEnCurso:
			d.Hilo, d.EnMarcha = append(d.Hilo, elemento{Espera: m.Turno}), true
		case turnoFallido, turnoParado, turnoInterrumpido:
			if contestado[m.Turno] {
				continue
			}
			g, ok := errores[m.Turno]
			if !ok {
				g = evError{Codigo: m.Codigo, Mensaje: textoDeCodigo(m.Codigo)}
			}
			d.Hilo = append(d.Hilo, elemento{Error: &vistaError{m.Turno, g.Codigo, p.reveal(ctx, g.Mensaje), m.Repite, g.Hecho}})
		}
	}
	ponOrdenes(time.Now().Add(time.Hour))
	if !d.Viejos { // recién empezada, aún sin nada detrás
		nuevo(time.Now().Add(time.Hour))
	}
	d.Vacio = len(d.Hilo) == 0
	// Sin JavaScript, la página se recarga hasta que esté la respuesta (chat.html).
	return nil
}

// diaTexto es la fecha de una raya: «martes 3 de noviembre».
func diaTexto(t time.Time) string {
	s, _, _ := strings.Cut(nowText(t), " de 2") // sin el año ni la hora
	return s
}
