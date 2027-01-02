package asistente

import (
	"cmp"
	"context"
	"mime"
	"net/http"
	"time"

	"homeserver/platform/httpx"
)

// El chat para la app de Android: POST /api/v1/<op>, que llega por /api/v1/asistente/<op> de la
// pasarela y solo con el token de un móvil unido. Es la misma conversación de la página, con sus
// mismas vistas; el sobre va en inglés, como el resto de /api/v1. Los ejemplos de lo que contesta
// están en api/fixtures/asistente.

const maxCuerpoAPI = 64 << 10 // como el de la pasarela

func apiRutas(site *httpx.Site, s *subidas) {
	site.HandleFunc("POST /api/v1/chat.get", opAPI(s, s.apiGet))
	site.HandleFunc("POST /api/v1/chat.send", opAPI(s, s.apiSend))
	site.HandleFunc("POST /api/v1/chat.attach", s.apiAttach)
	site.HandleFunc("POST /api/v1/chat.location", opAPI(s, s.apiLocation))
	site.HandleFunc("POST /api/v1/chat.stop", opAPI(s, s.apiTurno("parar")))
	site.HandleFunc("POST /api/v1/chat.retry", opAPI(s, s.apiTurno("reintentar")))
	site.HandleFunc("POST /api/v1/chat.answer", opAPI(s, s.apiAnswer))
	site.HandleFunc("POST /api/v1/chat.action", opAPI(s, s.apiAction))
	site.HandleFunc("POST /api/v1/chat.clear", opAPI(s, s.apiClear))
	site.HandleFunc("/api/v1/", func(rw http.ResponseWriter, r *http.Request) {
		_, err := s.movil(r)
		if err == nil {
			err = errPedido{http.StatusNotFound, "not_found", "Eso no existe."}
		}
		s.contestaAPI(rw, r, nil, err)
	})
}

// opAPI es una operación que recibe JSON.
func opAPI[T any](s *subidas, haz func(context.Context, config, T) (any, error)) http.HandlerFunc {
	return func(rw http.ResponseWriter, r *http.Request) {
		var in T
		var out any
		c, err := s.movil(r)
		if err == nil {
			err = leeJSON(rw, r, maxCuerpoAPI, &in)
		}
		if err == nil {
			out, err = haz(r.Context(), c, in)
		}
		s.contestaAPI(rw, r, out, err)
	}
}

// movil dice si quien pide es la app, con la cuenta del asistente.
func (s *subidas) movil(r *http.Request) (config, error) {
	c, status, why := s.a.quienPide(r, soloApp)
	switch status {
	case 0:
		return c, nil
	case http.StatusUnauthorized: // un token sin cuenta: la app no tiene que pedir otro
		status = http.StatusForbidden
	}
	return c, errPedido{status, "sin_permiso", why}
}

// contestaAPI contesta siempre 200 si va bien. La app da por definitivo un 4xx y repite lo demás.
func (s *subidas) contestaAPI(rw http.ResponseWriter, r *http.Request, out any, err error) {
	if r.Context().Err() != nil { // se ha ido
		return
	}
	if err == nil {
		daJSON(rw, http.StatusOK, out)
		return
	}
	mal := s.a.paraContar(err)
	switch mal.codigo {
	case "sin_voz": // un 503 se repetiría sin fin; y «el móvil», en la app, es el de la persona
		mal.status, mal.mensaje = http.StatusConflict, "Tu servidor no puede escuchar notas de voz todavía. Escríbemelo."
	case "ya_no_vale": // con un 404 la app miraría si el servidor es de antes de esto
		mal.status = http.StatusConflict
	}
	daJSON(rw, mal.status, map[string]any{"error": map[string]string{
		"code": mal.codigo, "message": mal.mensaje, "request_id": r.Header.Get("X-Request-Id")}})
}

// ---- Leer ----

type (
	haciendoAPI struct {
		Turno int64  `json:"turn"`
		Texto string `json:"text,omitempty"`
	}
	pideChat struct {
		Seq    *int64      `json:"seq"`
		Doing  haciendoAPI `json:"doing"`
		Wait   int         `json:"wait"` // segundos
		Before int64       `json:"before"`
	}
	paginaAPI struct {
		Seq     int64       `json:"seq"`
		Doing   haciendoAPI `json:"doing,omitzero"`
		Items   []elemento  `json:"items,omitzero"` // nil, los que ya tiene; vacío, ninguno
		More    int64       `json:"more,omitempty"`
		Missing string      `json:"missing,omitempty"`
	}
)

// haciendo es lo que se está haciendo o, mientras el modelo sigue, lo último: mirar algo dura
// muy poco y, preguntando por el estado, casi nunca se vería.
// otraVez es que se está reintentando.
func (d *directo) haciendo(chat int64) (h haciendoAPI, otraVez bool) {
	m, _ := d.ahora(chat)
	return haciendoAPI{m.Turno, cmp.Or(m.Texto, m.ultimo)}, m.otraVez
}

// apiGet es el historial y también la espera. Compara el estado que tiene la app con el de
// ahora, no eventos: lo que cambie entre dos peticiones se ve en la siguiente.
func (s *subidas) apiGet(ctx context.Context, c config, in pideChat) (any, error) {
	if in.Before > 0 || in.Seq == nil {
		return s.a.paginaAPI(ctx, c, in.Before)
	}
	chat, d := conversacion(c), &s.a.piezas().directo
	espera, o := in.Wait > 0, &oyente{}
	if espera { // se apunta antes de mirar: si cambia justo después, se entera
		var sale func()
		var ok bool
		if o, sale, ok = d.entra(chat, &d.largas, maxLargas); !ok {
			return nil, errPedido{http.StatusServiceUnavailable, codInterno, "Hay demasiadas páginas del chat abiertas."}
		}
		defer sale()
	}
	tope := time.NewTimer(min(time.Duration(min(in.Wait, 60))*time.Second, maxLarga))
	defer tope.Stop()
	for {
		if s.a.cfg().AppsUser != c.AppsUser { // ha cambiado mientras esperaba
			return nil, errPedido{http.StatusForbidden, "sin_permiso", esDeOtra}
		}
		seq, err := s.a.store.ultimoSeq(ctx, chat)
		if err != nil {
			return nil, err
		}
		if seq != *in.Seq { // también si es menor: una copia restaurada
			return s.a.paginaAPI(ctx, c, 0)
		}
		out := paginaAPI{Seq: seq}
		var otraVez bool
		out.Doing, otraVez = d.haciendo(chat)
		// Reintentar cambia la página, un error por una espera, y no deja ningún evento.
		if otraVez && out.Doing.Turno != in.Doing.Turno {
			return s.a.paginaAPI(ctx, c, 0)
		}
		if out.Doing != in.Doing || !espera {
			return out, nil
		}
		select {
		case <-o.despierta:
		case <-o.vivos:
		case <-tope.C:
			espera = false
		case <-d.parando:
			espera = false
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// paginaAPI es la de la web (monta). Con antes, solo lo de antes de ese mensaje.
func (a *agent) paginaAPI(ctx context.Context, c config, antes int64) (any, error) {
	var d paginaChat
	if err := a.monta(ctx, c, &d, antes); err != nil {
		return nil, err
	}
	out := paginaAPI{Seq: d.Seq, Items: d.Hilo, More: d.Antes}
	if out.Items == nil {
		out.Items = []elemento{}
	}
	if antes <= 0 {
		out.Doing, _ = a.piezas().directo.haciendo(conversacion(c))
		out.Missing = c.falta()
	}
	return out, nil
}

// ---- Escribir ----

type (
	pideEnvio struct {
		ID      string  `json:"id"`
		Text    string  `json:"text"`
		Message int64   `json:"message"`
		Option  *int    `json:"option"`
		Ago     float64 `json:"ago"` // segundos que ha esperado en el móvil, sin red
	}
	recibido struct {
		Turn int64  `json:"turn,omitempty"`
		Seq  int64  `json:"seq,omitempty"` // el evento de una orden
		Text string `json:"text,omitempty"`
	}
)

func (s *subidas) apiSend(ctx context.Context, c config, in pideEnvio) (any, error) {
	p := pedido{IDCliente: in.ID, Texto: in.Text, Hace: in.Ago}
	if in.Option != nil {
		p.Opcion = &opcionElegida{in.Message, *in.Option}
	}
	rec, seq, err := s.a.recibeWeb(ctx, c, p)
	if err == nil && rec.Borrado {
		seq, err = s.a.store.ultimoSeq(ctx, conversacion(c))
	}
	return recibido{Turn: rec.Turno, Seq: seq}, err
}

// apiAttach es chat.attach: el mismo formulario que /chat/adjuntos.
func (s *subidas) apiAttach(rw http.ResponseWriter, r *http.Request) {
	var out recibido
	c, err := s.movil(r)
	if mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); err == nil && mt != "multipart/form-data" {
		err = noSeEntiende
	}
	if err == nil {
		var rec recibo
		_, rec, out.Text, err = s.recibeSubida(rw, r, c)
		out.Turn = rec.Turno
		if err == nil && rec.Borrado {
			out.Seq, err = s.a.store.ultimoSeq(r.Context(), conversacion(c))
		}
	}
	s.contestaAPI(rw, r, out, err)
}

type pideUbicacion struct {
	sitio
	ID string `json:"id"`
}

func (s *subidas) apiLocation(ctx context.Context, c config, in pideUbicacion) (any, error) {
	if !idVale(in.ID) {
		return nil, noSeEntiende
	}
	texto, seq, err := s.a.recibeUbicacion(ctx, c, in.ID, in.sitio)
	return struct {
		Text string `json:"text"`
		Seq  int64  `json:"seq,omitempty"`
	}{texto, seq}, err
}

type pideTurno struct {
	Turn int64 `json:"turn"`
}

func (s *subidas) apiTurno(que string) func(context.Context, config, pideTurno) (any, error) {
	return func(ctx context.Context, c config, in pideTurno) (any, error) {
		return struct{}{}, s.a.sobreTurno(ctx, c, in.Turn, que)
	}
}

type pideRespuesta struct {
	Ask string `json:"ask"`
	Yes *bool  `json:"yes"`
}

func (s *subidas) apiAnswer(ctx context.Context, c config, in pideRespuesta) (any, error) {
	if in.Yes == nil {
		return nil, noSeEntiende
	}
	q, err := s.a.sobrePregunta(ctx, c, in.Ask, *in.Yes)
	if err != nil {
		return nil, err
	}
	v := s.a.vistaAsk(q)
	return struct {
		State string `json:"state"`
		Text  string `json:"text"`
	}{v.Estado, v.Fin}, nil
}

type pideAccion struct {
	Data string `json:"data"`
}

func (s *subidas) apiAction(ctx context.Context, c config, in pideAccion) (any, error) {
	v, err := s.a.sobreAviso(ctx, c, in.Data)
	return vistaAviso{Texto: trozos(v.Texto, c.Apps), Botones: botones(v.Botones)}, err
}

// apiClear es chat.clear: borra la conversación o, con keep, solo empieza otra.
func (s *subidas) apiClear(ctx context.Context, c config, in struct {
	Keep bool `json:"keep"`
}) (any, error) {
	seq, err := s.a.chatNuevo(ctx, c, in.Keep)
	return struct {
		Seq int64 `json:"seq"`
	}{seq}, err
}
