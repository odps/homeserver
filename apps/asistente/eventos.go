package asistente

import (
	"context"
	"fmt"
	"strings"
	"sync"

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

// avisaPaginas despierta a quien esté mirando esa conversación.
func (a *agent) avisaPaginas(chat int64) {
	d := &a.piezas().directo
	d.mu.Lock()
	defer d.mu.Unlock()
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
	m := enMarcha{Turno: t.ID}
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
		d.marcha[t.Chat] = enMarcha{Turno: t.ID}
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

// acaba quita lo que se estaba contando de un turno.
func (d *directo) acaba(chat, turno int64) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.marcha[chat].Turno == turno {
		delete(d.marcha, chat)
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
		"leer": "Mirando lo guardado para leer…", "series": "Mirando las series…", "pelis": "Mirando las pelis…", "juegos": "Mirando los juegos…",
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
		"apps_abrir": {"Buscando con qué hacerlo…"}, "partes": {"Repasando que no falte nada…"},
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
