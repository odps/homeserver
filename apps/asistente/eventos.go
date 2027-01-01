package asistente

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
)

// Lo que ve la página. Los que duran se guardan 48 horas con su número; los de progreso solo
// llegan a quien esté mirando.
//
// Un evento no repite lo que ya está guardado en otra parte: de un mensaje, una pregunta o
// un recuerdo lleva el número, y el texto se busca al servirlo. Así, lo que se borra deja de
// estar también aquí.

const sealEvento = "asistente/events"

// Los topes de lo que puede haber abierto a la vez.
const (
	maxStreams = 4
	maxLargas  = 8
)

// directo reparte los eventos entre las páginas abiertas. El valor cero sirve.
type directo struct {
	parando <-chan struct{} // env.Parando; nil en los tests: nunca

	mu      sync.Mutex
	oyentes map[int64]map[*oyente]struct{}
	marcha  map[int64]enMarcha // lo que se está contestando en cada conversación
	streams int
	largas  int
}

// hastaParar es ctx, pero lo que lo cancela es que el programa empiece a parar.
func (d *directo) hastaParar(ctx context.Context) context.Context { return mientras{ctx, d.parando} }

type mientras struct {
	context.Context
	fin <-chan struct{}
}

func (m mientras) Done() <-chan struct{} { return m.fin }

func (m mientras) Err() error {
	select {
	case <-m.fin:
		return context.Canceled
	default:
		return nil
	}
}

func (a *agent) parando() bool { return mientras{fin: a.piezas().directo.parando}.Err() != nil }

// oyente es una página abierta.
type oyente struct {
	despierta chan struct{} // hay algo nuevo en la base
	vivos     chan vivo     // de progreso; si no caben, se pierden
}

type vivo struct {
	Tipo  tipoEvento
	Datos any
}

type enMarcha struct {
	Turno int64  `json:"turno"`
	Texto string `json:"texto,omitempty"` // lo que está haciendo
	Bien  *bool  `json:"bien,omitempty"`

	ultimo  string // el de la última tanda, ya acabada
	otraVez bool   // es un reintento
}

type tipoEvento string

const (
	// Duran.
	evMensajeNuevo tipoEvento = "mensaje.nuevo"
	evMensajeFin   tipoEvento = "mensaje.fin"
	evTurnoError   tipoEvento = "turno.error"
	evPedida       tipoEvento = "aprobacion.pedida"
	evResuelta     tipoEvento = "aprobacion.resuelta"
	evOrden        tipoEvento = "orden"
	evNueva        tipoEvento = "conversacion.nueva"
	evBorrada      tipoEvento = "conversacion.borrada"
	evOlvidado     tipoEvento = "recuerdo.olvidado"
	// De progreso.
	evTurnoInicio tipoEvento = "turno.inicio"
	evHerrInicio  tipoEvento = "herramienta.inicio"
	evHerrFin     tipoEvento = "herramienta.fin"
	evTextoDelta  tipoEvento = "texto.delta" // reservado: en 4a no se manda
	evReconectar  tipoEvento = "reconectar"
	evResinc      tipoEvento = "resincronizar"
)

// Lo que se guarda de cada uno.
type (
	evMensaje struct { // mensaje.nuevo y mensaje.fin
		ID     int64           `json:"id"`
		Avisos []avisoGuardado `json:"avisos,omitempty"`
	}
	evError struct {
		Codigo  string   `json:"codigo"`
		Mensaje string   `json:"mensaje"`
		Hecho   []string `json:"hecho,omitempty"`
	}
	evAsk struct { // aprobacion.pedida y aprobacion.resuelta
		ID string `json:"id"`
	}
	evOlvido struct { // recuerdo.olvidado: cuáles, nunca qué decían
		IDs []string `json:"ids"`
	}
	evOrdenDada struct {
		Pide  string        `json:"pide"`
		Aviso avisoGuardado `json:"aviso"`
	}
	avisoGuardado struct {
		Texto    string   `json:"texto,omitempty"`
		Botones  []opcion `json:"botones,omitempty"`
		Recuerdo string   `json:"recuerdo,omitempty"` // el texto es el de este recuerdo, si aún está
		Cambio   bool     `json:"cambio,omitempty"`
	}
)

// reOlvidar es el botón de un aviso que habla de un recuerdo.
var reOlvidar = lazyRe(`^m:o:([0-9a-f]{8}-[0-9a-f-]{27})$`)

func guardaAvisos(ctx context.Context, p *pseudonyms, avisos []aviso) []avisoGuardado {
	var out []avisoGuardado
	for _, v := range avisos {
		g := avisoGuardado{Texto: p.hideText(ctx, v.Texto), Botones: v.Botones}
		for _, b := range v.Botones {
			if m := reOlvidar().FindStringSubmatch(b.Dato); m != nil {
				g = avisoGuardado{Recuerdo: m[1], Cambio: strings.HasPrefix(v.Texto, "He cambiado"), Botones: v.Botones}
				break
			}
		}
		out = append(out, g)
	}
	return out
}

// publica guarda en tx un evento que dura, cifrado. Los textos de datos van con etiquetas: el
// dato real se pone al servirlo. Hay que llamar a avisaPaginas cuando tx se haya confirmado.
// El número lo da la fila de chats, que tx deja cogida: van en orden y sin huecos.
func (s store) publica(ctx context.Context, tx pgx.Tx, chat int64, dueno string, turno int64, tipo tipoEvento, datos any) (seq int64, err error) {
	sealed, err := s.box.SealJSON(sealEvento, datos)
	if err != nil {
		return 0, err
	}
	err = tx.QueryRow(ctx, `WITH n AS (
			INSERT INTO chats AS c (chat_id, reset_at, last_seq) VALUES ($1, '-infinity', 1)
			ON CONFLICT (chat_id) DO UPDATE SET last_seq = c.last_seq + 1 RETURNING last_seq)
		INSERT INTO events (chat_id, seq, owner, kind, turn_id, sealed)
			SELECT $1, last_seq, $2, $3, nullif($4, 0::bigint), $5 FROM n RETURNING seq`,
		chat, dueno, string(tipo), turno, sealed).Scan(&seq)
	return seq, err
}

// publicaOlvido cuenta a las páginas abiertas qué recuerdos ya no están, para que los quiten
// de la vista. Lo que decían no se guarda en ningún sitio.
func (s store) publicaOlvido(ctx context.Context, tx pgx.Tx, chat int64, dueno string, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	_, err := s.publica(ctx, tx, chat, dueno, 0, evOlvidado, evOlvido{ids})
	return err
}

// avisaPaginas despierta a quien esté mirando esa conversación.
func (a *agent) avisaPaginas(chat int64) {
	d := &a.piezas().directo
	d.mu.Lock()
	defer d.mu.Unlock()
	d.despierta(chat)
}

func (d *directo) despierta(chat int64) { // con d.mu
	for o := range d.oyentes[chat] {
		select {
		case o.despierta <- struct{}{}:
		default: // ya está avisado
		}
	}
}

// progreso cuenta que empieza o acaba una tanda de herramientas. El texto lo pone el código
// («Mirando la agenda…»): del modelo, ni los argumentos ni lo que razona.
func (a *agent) progreso(t turno, tipo tipoEvento, herramientas []string) {
	m := enMarcha{Turno: t.ID, otraVez: t.Intento > 1}
	if tipo != evTurnoInicio {
		m.Texto = etiquetaDe(herramientas)
	}
	if tipo == evHerrFin {
		bien := true
		m.Bien = &bien
	}
	d := &a.piezas().directo
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.marcha == nil {
		d.marcha = map[int64]enMarcha{}
	}
	if tipo == evHerrFin {
		d.marcha[t.Chat] = enMarcha{Turno: t.ID, ultimo: m.Texto, otraVez: m.otraVez}
	} else {
		d.marcha[t.Chat] = m
	}
	for o := range d.oyentes[t.Chat] {
		select {
		case o.vivos <- vivo{tipo, m}:
		default:
		}
	}
}

// acaba quita lo que se estaba contando de un turno. También despierta: la app espera por
// estado (chat.get), y la respuesta ya se publicó antes de esto.
func (d *directo) acaba(chat, turno int64) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.marcha[chat].Turno == turno {
		delete(d.marcha, chat)
		d.despierta(chat)
	}
}

func (d *directo) ahora(chat int64) (enMarcha, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	m, ok := d.marcha[chat]
	return m, ok
}

// entra apunta a una página. n es su contador (streams o largas); ok es false si no cabe.
func (d *directo) entra(chat int64, n *int, tope int) (o *oyente, sale func(), ok bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if *n >= tope {
		return nil, nil, false
	}
	*n++
	o = &oyente{despierta: make(chan struct{}, 1), vivos: make(chan vivo, 32)}
	if d.oyentes == nil {
		d.oyentes = map[int64]map[*oyente]struct{}{}
	}
	if d.oyentes[chat] == nil {
		d.oyentes[chat] = map[*oyente]struct{}{}
	}
	d.oyentes[chat][o] = struct{}{}
	return o, func() {
		d.mu.Lock()
		defer d.mu.Unlock()
		*n--
		if delete(d.oyentes[chat], o); len(d.oyentes[chat]) == 0 {
			delete(d.oyentes, chat)
		}
	}, true
}

// ---- Lo que está haciendo, en palabras ----

var progresoApp = sync.OnceValue(func() map[string]string {
	return map[string]string{
		"agenda": "Mirando la agenda…", "tareas": "Mirando las tareas…", "contactos": "Buscando en los contactos…", "correo": "Mirando el correo…",
		"rutinas": "Mirando las rutinas…", "mapa": "Buscando cómo llegar…", "libros": "Mirando los libros…", "comics": "Mirando los cómics…", "noticias": "Leyendo las noticias…",
		"entreno": "Mirando el entreno…", "papeles": "Mirando los papeles…", "compra": "Mirando la lista de la compra…", "cartera": "Mirando la cartera…",
		"gastos": "Mirando los gastos…", "casa": "Mirando la casa…", "coche": "Mirando el coche…", "habitos": "Mirando los hábitos…", "diario": "Mirando el diario…",
		"leer": "Mirando lo que tienes en Guardados…", "series": "Mirando las series…", "pelis": "Mirando las pelis…", "hilo": "Mirando Hilo…", "juegos": "Mirando los juegos…",
		"notas": "Mirando las notas…", "memoria": "Haciendo memoria…", "web": "Buscando en internet…", "dossier": "Mirando Dossier…",
		"bus": "Mirando el autobús…", "metro": "Mirando el metro…", "paradas": "Buscando paradas…",
	}
})

// progresoTool son las que se cuentan mejor por su nombre. Con %d, para varias iguales.
var progresoTool = sync.OnceValue(func() map[string][2]string {
	return map[string][2]string{
		"correo_leer": {"Leyendo un correo…", "Leyendo %d correos…"}, "correo_buscar": {"Buscando en el correo…"}, "correo_borrador": {"Escribiendo un borrador…"},
		"agenda_crear_evento": {"Apuntándolo en la agenda…"}, "agenda_modificar": {"Cambiando la agenda…"}, "agenda_huecos": {"Buscando un hueco en la agenda…"},
		"tareas_crear": {"Apuntando una tarea…", "Apuntando %d tareas…"}, "compra_anadir": {"Apuntándolo en la compra…"}, "gastos_apuntar": {"Apuntando el gasto…", "Apuntando %d gastos…"},
		"notas_guardar": {"Guardando una nota…"}, "web_leer": {"Leyendo una página…", "Leyendo %d páginas…"},
		"tiempo": {"Mirando el tiempo…"}, "lugares_cerca": {"Buscando sitios cerca…"}, "mi_ubicacion": {"Mirando dónde estás…"}, "como_llegar": {"Buscando cómo llegar…"},
		"memoria_guardar": {"Tomando nota de lo que dices…"}, "fechas_calcular": {"Mirando el calendario…"}, "resultados_ver": {"Repasando lo de antes…"},
		"apps_abrir": {"Buscando con qué hacerlo…"}, "partes": {"Repasando que no falte nada…"}, toolCondiciones: {"Comprobando las condiciones…"},
		"search_jobs": {"Buscando ofertas…"},
	}
})

const progresoOtra = "Mirando una app…"

// etiquetaDe cuenta una tanda de herramientas en una línea: la de la primera que se sepa
// contar, y el número si son varias iguales.
func etiquetaDe(tools []string) string {
	for _, name := range tools {
		if t, ok := progresoTool()[name]; ok {
			n := 0
			for _, o := range tools {
				if o == name {
					n++
				}
			}
			if n > 1 && t[1] != "" {
				return fmt.Sprintf(t[1], n)
			}
			return t[0]
		}
		app, _, _ := strings.Cut(name, "_")
		if s, ok := progresoApp()[app]; ok {
			return s
		}
	}
	return progresoOtra
}

// ---- Leerlos ----

// evento es uno de los que duran, tal como está guardado.
type evento struct {
	Seq    int64
	Tipo   tipoEvento
	Turno  int64
	Cuando time.Time
	sealed []byte
}

// ultimoSeq es el número del último evento; 0, ninguno.
func (s store) ultimoSeq(ctx context.Context, chat int64) (seq int64, err error) {
	err = s.db.QueryRow(ctx, `SELECT last_seq FROM chats WHERE chat_id = $1`, chat).Scan(&seq)
	if errors.Is(err, pgx.ErrNoRows) {
		err = nil
	}
	return seq, err
}

// eventosDesde da los que hay detrás de seq, cien como mucho. falta es que se ha borrado
// alguno de los que pide (o que su número no es de aquí): tiene que empezar de nuevo.
func (s store) eventosDesde(ctx context.Context, chat int64, dueno string, seq int64) (evs []evento, falta bool, err error) {
	ultimo, err := s.ultimoSeq(ctx, chat)
	if err != nil {
		return nil, false, err
	}
	if seq > ultimo {
		return nil, true, nil
	}
	rows, err := s.db.Query(ctx, `SELECT x.seq, x.kind, coalesce(x.turn_id, 0), x.created_at, x.sealed FROM events x, chats c
		WHERE `+deEstaCuenta+` AND x.owner = $2 AND x.seq > $3 ORDER BY x.seq LIMIT 100`, chat, dueno, seq)
	if err != nil {
		return nil, false, err
	}
	evs, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (e evento, err error) {
		var tipo string
		err = r.Scan(&e.Seq, &tipo, &e.Turno, &e.Cuando, &e.sealed)
		e.Tipo = tipoEvento(tipo)
		return e, err
	})
	if err != nil {
		return nil, false, err
	}
	if len(evs) == 0 {
		return nil, seq < ultimo, nil
	}
	// Con la conversación borrada, lo de antes no falta: ya no hay que enseñarlo.
	return evs, evs[0].Seq != seq+1 && evs[0].Tipo != evBorrada, nil
}

func (s store) abreEvento(e evento, v any) error { return s.box.OpenJSON(sealEvento, e.sealed, v) }

// vista es un evento como lo recibe la página: con los datos reales y los textos en trozos.
// nil: ya no hay nada que enseñar.
func (a *agent) vista(ctx context.Context, c config, p *pseudonyms, e evento) (any, error) {
	chat := conversacion(c)
	switch e.Tipo {
	case evMensajeNuevo, evMensajeFin:
		var g evMensaje
		if err := a.store.abreEvento(e, &g); err != nil {
			return nil, err
		}
		ms, err := a.store.mensajes(ctx, chat, c.AppsUser, `x.id = $3`, g.ID)
		if err != nil || len(ms) == 0 {
			return nil, err
		}
		v := a.vistaMensaje(ctx, c, p, ms[0])
		v.Avisos = a.vistaAvisos(ctx, c, p, g.Avisos)
		return v, nil
	case evTurnoError:
		var g evError
		if err := a.store.abreEvento(e, &g); err != nil {
			return nil, err
		}
		var repite bool
		if err := a.store.db.QueryRow(ctx, `SELECT `+sePuedeReintentar+` FROM turns t JOIN chats c ON c.chat_id = t.chat_id WHERE t.id = $1`, e.Turno).Scan(&repite); err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return nil, err
		}
		return vistaError{e.Turno, g.Codigo, p.reveal(ctx, g.Mensaje), repite, g.Hecho}, nil
	case evPedida, evResuelta:
		var g evAsk
		if err := a.store.abreEvento(e, &g); err != nil {
			return nil, err
		}
		asks, err := a.store.asks(ctx, chat, c.AppsUser, `x.id = $3`, g.ID)
		if err != nil || len(asks) == 0 {
			return nil, err
		}
		return a.vistaAsk(asks[0]), nil
	case evOrden:
		var g evOrdenDada
		if err := a.store.abreEvento(e, &g); err != nil {
			return nil, err
		}
		return a.vistaOrden(ctx, c, p, e, g), nil
	case evOlvidado:
		var g evOlvido
		if err := a.store.abreEvento(e, &g); err != nil {
			return nil, err
		}
		return g, nil
	case evNueva, evBorrada:
		return map[string]any{"cuando": e.Cuando.In(madrid)}, nil
	}
	return nil, nil
}

// enviado es un evento listo para salir.
type enviado struct {
	Seq   int64           `json:"seq"`
	Tipo  tipoEvento      `json:"tipo"`
	Datos json.RawMessage `json:"datos"`
}

// pendientes da lo que le falta a una página, y el último número que ya tiene.
func (a *agent) pendientes(ctx context.Context, c config, desde int64) (out []enviado, hasta int64, falta bool, err error) {
	evs, falta, err := a.store.eventosDesde(ctx, conversacion(c), c.AppsUser, desde)
	if err != nil || falta {
		return nil, desde, falta, err
	}
	p := newPseudonyms(a.store, conversacion(c), false)
	hasta = desde
	for _, e := range evs {
		v, err := a.vista(ctx, c, p, e)
		if err != nil {
			return nil, desde, false, err
		}
		hasta = e.Seq
		if v == nil {
			continue
		}
		b, err := json.Marshal(v)
		if err != nil {
			return nil, desde, false, err
		}
		out = append(out, enviado{e.Seq, e.Tipo, b})
	}
	return out, hasta, false, nil
}

// ---- Los textos, en trozos ----

// bloque es un párrafo o un elemento de una lista. La plantilla y chat.js pintan lo mismo, y
// solo texto: el modelo no escribe HTML.
type bloque struct {
	B string  `json:"b"` // p | li
	T []trozo `json:"t"`
}

type trozo struct {
	V string `json:"v"`
	U string `json:"u,omitempty"` // enlace: https, o una app de aquí
	N bool   `json:"n,omitempty"` // negrita
}
