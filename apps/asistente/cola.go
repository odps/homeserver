package asistente

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"homeserver/platform/app"
)

// Un turno cada vez por conversación, venga de Telegram o de la web. Lo que espera está en
// memoria; lo guardado (turns) es lo que cuenta si el programa se para.

// maxEspera son los que pueden esperar detrás del que se está contestando. Uno de Telegram
// entra siempre: allí ya van de uno en uno y no hay a quién decirle que no cabe.
const maxEspera = 3

// cola son los que esperan. El valor cero sirve.
type cola struct {
	// entra ordena las llegadas: el orden de la cola es el de los números de turno, y el
	// mismo mensaje dos veces a la vez se guarda una.
	entra sync.Mutex

	mu    sync.Mutex
	filas map[int64]*fila

	resuelve func(ctx context.Context, c config, t turno, d destino) // nil, agent.resuelve; los tests ponen otra

	preguntas sync.Mutex      // una confirmación cada vez (resuelveAsk)
	ordenes   []ordenAtendida // las últimas de la web, por si llega otra vez la misma

	sueltos atomic.Bool // alguno se ha quedado sin cerrar: run lo recoge
}

// ordenAtendida es una orden ya hecha, por si la página la manda otra vez.
type ordenAtendida struct {
	id    string
	seq   int64
	texto string // lo que se contestó, si no va en el evento
	// Hecha, pero no se pudo contar en la conversación: si la mandan otra vez, solo falta eso.
	falta *evOrdenDada
}

// ordenDe y apuntaOrden, con q.entra.
func (q *cola) ordenDe(id string) (o ordenAtendida, ok bool) {
	i := slices.IndexFunc(q.ordenes, func(o ordenAtendida) bool { return o.id == id })
	if i < 0 {
		return o, false
	}
	return q.ordenes[i], true
}

func (q *cola) apuntaOrden(o ordenAtendida) {
	q.ordenes = slices.DeleteFunc(q.ordenes, func(v ordenAtendida) bool { return v.id == o.id })
	if q.ordenes = append(q.ordenes, o); len(q.ordenes) > 20 {
		q.ordenes = q.ordenes[1:]
	}
}

// fila es lo de una conversación.
type fila struct {
	marcha  *enCola
	espera  []*enCola
	andando bool // hay una tarea atendiéndola
}

type enCola struct {
	t      turno
	c      config
	d      destino
	fin    chan struct{}
	cancel context.CancelCauseFunc // solo el que está en marcha
}

const (
	errColaLlena = said("ya hay varios mensajes esperando; espera a que conteste")
	errParado    = said("parado")
)

var (
	errOtroMensaje = errors.New("ese id_cliente ya se usó con otro texto")
	errParando     = errors.New("el programa se está parando")
	errNoReintenta = errors.New("ese turno no se puede reintentar")
)

// recibo es lo que se sabe de un mensaje al recibirlo.
type recibo struct {
	Turno    int64
	Repetido bool            // ya se había recibido: no se ha hecho nada
	Borrado  bool            // y después se borró la conversación: no está en ninguna página
	Fin      <-chan struct{} // se cierra cuando se ha contestado, o no se ha podido
}

// yaEsta es el Fin de un turno que no está en la cola.
var yaEsta = func() chan struct{} { c := make(chan struct{}); close(c); return c }()

// recibe oculta los datos, guarda el mensaje (turns, messages y su evento, juntos) y lo pone
// en la cola. Cuando vuelve sin error, el mensaje ya no se pierde. Las órdenes no pasan por
// aquí.
func (a *agent) recibe(ctx context.Context, c config, e entrada, d destino) (recibo, error) {
	chat := conversacion(c)
	if e.Dicho.IsZero() {
		e.Dicho = a.ahora()
	}
	q := &a.piezas().cola
	q.entra.Lock() // ya: las etiquetas que ponga no se pueden borrar antes de guardarlo (chatNuevo)
	defer q.entra.Unlock()
	antes, antesSealed, err := a.repetido(ctx, chat, e.IDCliente)
	if err != nil {
		return recibo{}, err
	}
	// Borrado después: antes de ocultar, que volvería a apuntar sus datos.
	if antes != 0 && antesSealed == nil {
		return recibo{Turno: antes, Repetido: true, Borrado: true, Fin: yaEsta}, nil
	}
	// Antes de la transacción: ocultar también usa la base, y puede haber una sola conexión.
	p := newPseudonyms(a.store, chat, false)
	t := turno{Chat: chat, Dueno: c.AppsUser, entrada: e, Oculto: p.hideText(ctx, e.Texto), Intento: 1}
	guardado := t.Oculto
	if e.Etiqueta != "" { // el nombre de un fichero: «DNI_12345678Z.pdf»
		guardado = p.hideText(ctx, strings.ReplaceAll(e.Etiqueta, "_", " ")) + " " + t.Oculto
	}
	guardado = cutClean(guardado, maxTurn)
	if antes != 0 {
		return a.comoAntes(ctx, p, antes, antesSealed, guardado)
	}
	if e.Via != viaTelegram && q.esperando(chat) >= maxEspera {
		return recibo{}, errColaLlena
	}
	err = pgx.BeginFunc(ctx, a.store.db, func(tx pgx.Tx) error {
		if err := a.store.ponDueno(ctx, tx, chat, c.AppsUser); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `INSERT INTO turns (chat_id, owner, client_id, via, can_retry, said_at)
			VALUES ($1, $2, nullif($3, ''), $4, $5, $6) RETURNING id`,
			chat, c.AppsUser, e.IDCliente, string(e.Via), len(e.Partes) == 0, e.Dicho).Scan(&t.ID); err != nil {
			return err
		}
		id, err := a.store.ponMensaje(ctx, tx, chat, t.ID, "user", guardado, e.Dicho, false)
		if err != nil {
			return err
		}
		_, err = a.store.publica(ctx, tx, chat, c.AppsUser, t.ID, evMensajeNuevo, evMensaje{ID: id})
		return err
	})
	if err != nil {
		return recibo{}, err
	}
	n := &enCola{t: t, c: c, d: d, fin: make(chan struct{})}
	a.encola(n)
	a.avisaPaginas(chat)
	return recibo{Turno: t.ID, Fin: n.fin}, nil
}

// repetido busca un mensaje que ya llegó con ese id_cliente. Si luego se borró la conversación, de
// él solo queda su turno, que basta para no hacerlo otra vez.
func (a *agent) repetido(ctx context.Context, chat int64, id string) (turno int64, sealed []byte, err error) {
	if id == "" {
		return 0, nil, nil
	}
	err = a.store.db.QueryRow(ctx, `SELECT t.id, m.sealed FROM turns t LEFT JOIN messages m ON m.turn_id = t.id AND m.role = 'user'
		WHERE t.chat_id = $1 AND t.client_id = $2 ORDER BY m.id LIMIT 1`, chat, id).Scan(&turno, &sealed)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil, nil
	}
	return turno, sealed, err
}

// comoAntes es el recibo de un mensaje repetido, si dice lo mismo.
func (a *agent) comoAntes(ctx context.Context, p *pseudonyms, turno int64, sealed []byte, guardado string) (recibo, error) {
	antes, err := a.store.box.OpenString(sealTurn, sealed)
	if err != nil {
		return recibo{}, err
	}
	// Entre una vez y otra se puede haber sabido que algo de lo que dice es un dato personal,
	// y ahora lleva una etiqueta: se comparan los dos con lo que se sabe ahora.
	comoAhora := func(s string) string { return p.hideText(ctx, p.reveal(ctx, s)) }
	if antes != guardado && comoAhora(antes) != comoAhora(guardado) {
		return recibo{}, errOtroMensaje
	}
	return recibo{Turno: turno, Repetido: true, Fin: a.piezas().cola.fin(turno)}, nil
}

// ponDueno apunta que la conversación es de esa cuenta. Si era de otra, empieza de nuevo:
// ni el modelo ni la página de esta ven lo de aquella. (El microsegundo es para que el
// mensaje con el que empieza, que lleva la misma hora, sí sea del hilo nuevo.)
func (s store) ponDueno(ctx context.Context, tx pgx.Tx, chat int64, dueno string) error {
	var otra bool
	err := tx.QueryRow(ctx, `WITH antes AS (SELECT owner FROM chats WHERE chat_id = $1)
		INSERT INTO chats AS c (chat_id, reset_at, last_at, owner, owner_since) VALUES ($1, '-infinity', now(), nullif($2, ''), '-infinity')
		ON CONFLICT (chat_id) DO UPDATE SET last_at = now(),
			reset_at = CASE WHEN c.owner <> $2 AND $2 <> '' THEN now() - interval '1 microsecond' ELSE c.reset_at END,
			owner_since = CASE WHEN c.owner <> $2 AND $2 <> '' THEN now() ELSE coalesce(c.owner_since, '-infinity') END,
			owner = coalesce(nullif($2, ''), c.owner)
		RETURNING coalesce((SELECT owner FROM antes) <> $2 AND $2 <> '', false)`, chat, dueno).Scan(&otra)
	if err != nil || !otra {
		return err
	}
	for _, q := range []string{`DELETE FROM summaries WHERE chat_id = $1`, `DELETE FROM tool_results WHERE chat_id = $1`} {
		if _, err := tx.Exec(ctx, q, chat); err != nil {
			return err
		}
	}
	return nil
}

// trasElCorte es la hora de un mensaje: ahora, pero siempre después del último /nuevo. Si el reloj
// de la base se atrasa entre medias, el mensaje parecería de la conversación anterior: no se le
// daría al modelo y, con él, se perdería la marca de que se ha leído algo de fuera.
const trasElCorte = `greatest(now(), (SELECT reset_at + interval '1 microsecond' FROM chats WHERE chat_id = $1))`

// ponMensaje guarda un mensaje del hilo. turno 0, ninguno: lo que cuenta una pregunta ya
// contestada.
func (s store) ponMensaje(ctx context.Context, tx pgx.Tx, chat, turno int64, role, texto string, dicho time.Time, fuera bool) (id int64, err error) {
	err = tx.QueryRow(ctx, `INSERT INTO messages (chat_id, role, sealed, turn_id, said_at, outside, created_at)
		VALUES ($1, $2, $3, nullif($4, 0::bigint), $5, $6, `+trasElCorte+`) RETURNING id`,
		chat, role, s.box.SealString(sealTurn, texto), turno, dicho, fuera).Scan(&id)
	return id, err
}

// ---- La cola ----

func (q *cola) fila(chat int64) *fila { // con q.mu
	if q.filas == nil {
		q.filas = map[int64]*fila{}
	}
	f := q.filas[chat]
	if f == nil {
		f = &fila{}
		q.filas[chat] = f
	}
	return f
}

// esperando son los que hay detrás del que se está contestando.
func (q *cola) esperando(chat int64) int {
	q.mu.Lock()
	defer q.mu.Unlock()
	f := q.fila(chat)
	n := len(f.espera)
	if f.marcha == nil && n > 0 {
		n-- // el primero está a punto de empezar
	}
	return n
}

// ocupada dice si se está contestando algo o hay algo esperando.
func (a *agent) ocupada(chat int64) bool {
	q := &a.piezas().cola
	q.mu.Lock()
	defer q.mu.Unlock()
	f := q.fila(chat)
	return f.marcha != nil || len(f.espera) > 0
}

// busca da el que tiene ese número y dónde está. Con q.mu.
func (q *cola) busca(id int64) (f *fila, n *enCola) {
	for _, f := range q.filas {
		if f.marcha != nil && f.marcha.t.ID == id {
			return f, f.marcha
		}
		for _, n := range f.espera {
			if n.t.ID == id {
				return f, n
			}
		}
	}
	return nil, nil
}

func (q *cola) fin(id int64) <-chan struct{} {
	q.mu.Lock()
	defer q.mu.Unlock()
	if _, n := q.busca(id); n != nil {
		return n.fin
	}
	return yaEsta
}

// encola pone uno al final y, si nadie está atendiendo la conversación, arranca la tarea.
// No corre en la petición: si se cierra la página, se contesta igual.
func (a *agent) encola(n *enCola) {
	q := &a.piezas().cola
	q.mu.Lock()
	f := q.fila(n.t.Chat)
	f.espera = append(f.espera, n)
	arranca := !f.andando
	f.andando = true
	q.mu.Unlock()
	if arranca {
		a.once("turnos", func(ctx context.Context) { a.atiendeFila(ctx, f) })
	}
}

func (a *agent) atiendeFila(ctx context.Context, f *fila) {
	q := &a.piezas().cola
	for {
		q.mu.Lock()
		if len(f.espera) == 0 || ctx.Err() != nil || a.parando() { // parando: los que queden, los recoge recupera
			f.andando = false
			q.mu.Unlock()
			return
		}
		n := f.espera[0]
		f.espera, f.marcha = slices.Delete(f.espera, 0, 1), n
		tctx, cancel := context.WithCancelCause(ctx)
		n.cancel = cancel
		q.mu.Unlock()
		// Al parar, el programa cierra la base antes de cancelar las tareas: el turno se corta
		// ya, mientras aún se puede guardar por dónde iba.
		suelta := context.AfterFunc(a.piezas().directo.hastaParar(ctx), func() { cancel(errParando) })
		app.Safe(a.log, "turno", func() { a.uno(ctx, tctx, n) })
		suelta()
		cancel(nil)
		q.mu.Lock()
		f.marcha = nil
		q.mu.Unlock()
		close(n.fin)
	}
}

// uno contesta un turno. ctx es el de la tarea; tctx, el del turno, que se puede parar.
func (a *agent) uno(ctx, tctx context.Context, n *enCola) {
	t := n.t
	// Si ya no está esperando, se ha parado mientras le tocaba.
	tag, err := a.store.db.Exec(tctx, `UPDATE turns SET state = 'en_curso', error_code = NULL, finished_at = NULL WHERE id = $1 AND state = 'espera'`, t.ID)
	if err != nil {
		a.log.Error("empezar un turno", "err", app.Cause(err))
	}
	if err == nil && tag.RowsAffected() == 0 {
		return
	}
	a.progreso(t, evTurnoInicio, nil)
	resuelve := a.piezas().cola.resuelve
	if resuelve == nil {
		resuelve = a.resuelve
	}
	// Sin poder apuntar que empieza (se acaba de parar, o falla la base) no se contesta.
	ok := err == nil && app.Safe(a.log, "contestar", func() { resuelve(tctx, n.c, t, n.d) })
	a.piezas().directo.acaba(t.Chat, t.ID)
	if ctx.Err() != nil || a.parando() {
		return // se está parando: recupera lo da por interrumpido
	}
	// Quien resuelve lo deja acabado. Si no lo ha hecho (un pánico, la base que falla), no se
	// puede quedar pensando para siempre.
	var estado string
	if err := a.store.db.QueryRow(ctx, `SELECT state FROM turns WHERE id = $1`, t.ID).Scan(&estado); err != nil {
		a.log.Error("cerrar un turno", "err", app.Cause(err))
	} else if estado != string(turnoEnCurso) && estado != string(turnoEspera) {
		return
	}
	f := cierre{Estado: turnoFallido, Codigo: codInterno, Texto: textoDeCodigo(codInterno), Hecho: a.yaHecho(ctx, t.ID)}
	if context.Cause(tctx) == error(errParado) {
		f.Estado, f.Codigo, f.Texto = turnoParado, codCancelado, textoDeCodigo(codCancelado)
	}
	f.Texto += a.dudoso(ctx, t.ID)
	if len(t.Partes) > 0 && f.Codigo != codCancelado {
		f.Texto += noSeGuarda(t.Etiqueta)
	}
	if err := a.cierraTurno(ctx, t, f, nil); err != nil {
		a.log.Error("cerrar un turno", "err", app.Cause(err))
		a.piezas().cola.sueltos.Store(true)
	}
	if !ok {
		app.Safe(a.log, "avisar de un fallo", func() { n.d.falla(ctx, t, f.Texto, nil) })
	}
}

// sePuedeReintentar: ni sin la foto, que no se guarda, ni de antes de un /nuevo o de hace más
// de un día: puede que ya no esté apuntado qué llegó a hacer (tool_results), y lo repetiría.
const sePuedeReintentar = `(t.can_retry AND t.created_at > c.reset_at AND t.created_at > now() - interval '24 hours')`

// reintenta vuelve a poner en la cola un turno fallido, parado o interrumpido.
func (a *agent) reintenta(ctx context.Context, c config, id int64, d destino) (recibo, error) {
	chat := conversacion(c)
	q := &a.piezas().cola
	q.entra.Lock()
	defer q.entra.Unlock()
	if q.esperando(chat) >= maxEspera {
		return recibo{}, errColaLlena
	}
	t := turno{ID: id, Chat: chat, Dueno: c.AppsUser}
	var sealed []byte
	var cual string
	err := a.store.db.QueryRow(ctx, `SELECT t.said_at, t.via, coalesce(t.client_id, ''), m.sealed
		FROM turns t JOIN messages m ON m.turn_id = t.id AND m.role = 'user' JOIN chats c ON c.chat_id = t.chat_id
		WHERE t.id = $1 AND t.chat_id = $2 AND t.owner = $3 AND t.state IN ('fallido', 'parado', 'interrumpido')
			AND t.created_at >= coalesce(c.owner_since, '-infinity') AND `+sePuedeReintentar+`
		ORDER BY m.id LIMIT 1`, id, chat, c.AppsUser).Scan(&t.Dicho, &cual, &t.IDCliente, &sealed)
	if errors.Is(err, pgx.ErrNoRows) {
		return recibo{}, errNoReintenta
	}
	if err != nil {
		return recibo{}, err
	}
	t.Via = via(cual)
	texto, err := a.store.box.OpenString(sealTurn, sealed)
	if err != nil {
		return recibo{}, err
	}
	t.Etiqueta, t.Oculto = separaEtiqueta(texto)
	t.Texto = newPseudonyms(a.store, chat, false).reveal(ctx, t.Oculto)
	err = a.store.db.QueryRow(ctx, `UPDATE turns SET state = 'espera', attempts = attempts + 1, finished_at = NULL
		WHERE id = $1 AND state IN ('fallido', 'parado', 'interrumpido') RETURNING attempts + 1`, id).Scan(&t.Intento)
	if errors.Is(err, pgx.ErrNoRows) {
		return recibo{}, errNoReintenta
	}
	if err != nil {
		return recibo{}, err
	}
	n := &enCola{t: t, c: c, d: d, fin: make(chan struct{})}
	a.encola(n)
	a.avisaPaginas(chat)
	return recibo{Turno: id, Fin: n.fin}, nil
}

// reEtiqueta es lo que pone el programa delante de lo que no se ha escrito.
var reEtiqueta = lazyRe(`^\[(?:botón|foto|foto reenviada|reenviado|(?:imagen|PDF): [^\]\n]*)\](?:\s|$)`)

// separaEtiqueta saca la etiqueta de un mensaje guardado («[foto] mira esto»).
func separaEtiqueta(s string) (etiqueta, texto string) {
	m := reEtiqueta().FindString(s)
	etiqueta = strings.TrimSpace(m)
	if etiqueta == etiquetaFicheroReenviado {
		etiqueta = etiquetaReenviado
	}
	return etiqueta, strings.TrimSpace(s[len(m):])
}

// para cancela con errParado el turno en marcha, o quita de la cola uno que espera.
func (a *agent) para(ctx context.Context, id int64) bool {
	q := &a.piezas().cola
	q.mu.Lock()
	f, n := q.busca(id)
	if n == nil {
		q.mu.Unlock()
		return false
	}
	if n == f.marcha {
		cancel := n.cancel
		q.mu.Unlock()
		cancel(errParado)
		return true
	}
	f.espera = slices.DeleteFunc(f.espera, func(o *enCola) bool { return o == n })
	q.mu.Unlock()
	defer close(n.fin)
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	defer cancel()
	texto := textoDeCodigo(codCancelado)
	if err := a.acabaTurno(ctx, n.t, cierre{Estado: turnoParado, Codigo: codCancelado, Texto: texto}, nil); err != nil {
		a.log.Error("quitar de la cola", "err", app.Cause(err))
		q.sueltos.Store(true)
	}
	n.d.falla(ctx, n.t, texto, nil)
	return true
}

// paraSuelto da por parado un turno que figura a medias y que nadie está contestando.
func (a *agent) paraSuelto(ctx context.Context, c config, id int64) error {
	q := &a.piezas().cola
	q.entra.Lock()
	defer q.entra.Unlock()
	if a.para(ctx, id) { // estaba entrando en la cola
		return nil
	}
	return a.acabaTurno(ctx, turno{ID: id, Chat: conversacion(c), Dueno: c.AppsUser},
		cierre{Estado: turnoParado, Codigo: codCancelado, Texto: textoDeCodigo(codCancelado) + a.dudoso(ctx, id), Hecho: a.yaHecho(ctx, id)}, nil)
}

// recupera, al arrancar, da por interrumpidos los que se quedaron a medias. A los de
// Telegram les ofrece un botón para reintentar. Nada se reintenta solo: puede que ya
// hubiera apuntado algo.
func (a *agent) recupera(ctx context.Context, c config) { a.recoge(ctx, c, true) }

// recoge cierra los que figuran a medias y no está contestando nadie. Sin arranque, son los
// que no se pudieron cerrar en su momento (la base no contestaba): se dan por fallidos, y a
// Telegram no se le dice nada, porque allí ya llegó la respuesta o el fallo.
func (a *agent) recoge(ctx context.Context, c config, arranque bool) {
	estado, codigo := turnoFallido, codInterno
	if arranque {
		estado, codigo = turnoInterrumpido, codInterrumpido
	}
	q := &a.piezas().cola
	q.entra.Lock()
	defer q.entra.Unlock()
	vivos := []int64{} // los de ahora, si se llama con el programa ya en marcha
	q.mu.Lock()
	for _, f := range q.filas {
		if f.marcha != nil {
			vivos = append(vivos, f.marcha.t.ID)
		}
		for _, n := range f.espera {
			vivos = append(vivos, n.t.ID)
		}
	}
	q.mu.Unlock()
	type parada struct {
		id, chat int64
		dueno    string
		via      string
		estado   string
		creado   time.Time
		repite   bool
		sealed   []byte
	}
	rows, err := a.store.db.Query(ctx, `SELECT t.id, t.chat_id, t.owner, t.via, t.state, t.created_at, t.can_retry,
			(SELECT sealed FROM messages m WHERE m.turn_id = t.id AND m.role = 'user' ORDER BY m.id LIMIT 1)
		FROM turns t WHERE t.state IN ('espera', 'en_curso') AND t.id <> ALL($1) ORDER BY t.id`, vivos)
	if err == nil {
		var todos []parada
		todos, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (p parada, err error) {
			return p, r.Scan(&p.id, &p.chat, &p.dueno, &p.via, &p.estado, &p.creado, &p.repite, &p.sealed)
		})
		for _, p := range todos {
			t := turno{ID: p.id, Chat: p.chat, Dueno: p.dueno}
			duda := a.dudoso(ctx, p.id)
			f := cierre{Estado: estado, Codigo: codigo, Texto: textoDeCodigo(codigo) + duda, Hecho: a.yaHecho(ctx, p.id)}
			if !p.repite {
				guardado, _ := a.store.box.OpenString(sealTurn, p.sealed)
				etiqueta, _ := separaEtiqueta(guardado)
				f.Texto += noSeGuarda(etiqueta)
			}
			if err := a.acabaTurno(ctx, t, f, nil); err != nil {
				a.log.Error("turno interrumpido", "err", app.Cause(err))
				q.sueltos.Store(true)
				continue
			}
			if arranque && via(p.via) == viaTelegram && p.chat == c.TelegramUser && c.TelegramToken != "" && time.Since(p.creado) < 24*time.Hour {
				a.avisaInterrumpido(ctx, a.tg(c), t, estadoTurno(p.estado) == turnoEnCurso, p.sealed, p.repite, f.Hecho, duda)
			}
		}
	}
	if err != nil {
		a.log.Error("recuperar los turnos a medias", "err", app.Cause(err))
		q.sueltos.Store(true)
	}
}

type estadoTurno string

const (
	turnoEspera       estadoTurno = "espera"
	turnoEnCurso      estadoTurno = "en_curso"
	turnoHecho        estadoTurno = "hecho"
	turnoFallido      estadoTurno = "fallido"
	turnoParado       estadoTurno = "parado"
	turnoInterrumpido estadoTurno = "interrumpido"
)

// Los motivos de turno.error.
const (
	codPresupuesto     = "presupuesto"
	codProveedor       = "proveedor"
	codDemasiadosPasos = "demasiados_pasos"
	codCancelado       = "cancelado"
	codInterrumpido    = "interrumpido"
	codInterno         = "interno"
	codFiltro          = "filtro" // el del proveedor; lo que se escribió no se le vuelve a mandar
)

// textoFiltrado queda en el sitio de un mensaje que el filtro del proveedor no deja pasar.
const textoFiltrado = "(un mensaje que el filtro del proveedor no dejó pasar)"

// textoDeCodigo es lo que se le dice a la persona si no hay nada mejor guardado.
func textoDeCodigo(codigo string) string {
	switch codigo {
	case codPresupuesto:
		return "He llegado al tope de uso de la IA."
	case codProveedor:
		return "El modelo no ha contestado."
	case codDemasiadosPasos:
		return "La pregunta necesitaba demasiados pasos; prueba a concretarla."
	case codCancelado:
		return "Lo has parado."
	case codFiltro:
		return "El filtro del modelo ha bloqueado este mensaje; prueba a escribirlo de otra forma."
	case codInterrumpido:
		return "Me he reiniciado mientras te contestaba."
	}
	return "Algo ha fallado y no he podido contestarte."
}

// gasto es lo que ha costado un turno.
type gasto struct {
	Esfuerzo                                    string
	Vueltas                                     int
	Entrada, EnCache, Salida, Razonando, Micros int64 // Salida lleva dentro Razonando; Micros, de euro
}

// cierre es cómo ha acabado un turno. Los textos, con etiquetas: es lo que se guarda.
type cierre struct {
	Estado   estadoTurno
	Codigo   string   // si no es turnoHecho: presupuesto, proveedor, demasiados_pasos, cancelado, interno
	Texto    string   // sin opciones ni marca; de un fallo, el motivo escrito para la persona
	Opciones []opcion // con etiquetas en los dos campos
	Usadas   []string // las herramientas, para la marca del historial
	Hecho    []string // lo ya apuntado o cambiado, si el turno no ha llegado al final
	Fuera    bool     // contestado habiendo leído algo de fuera (no cuenta un botón)
	Avisos   []aviso
	Gasto    gasto
}

// soloAqui son las herramientas que la versión anterior no conoce: en la marca, las tomaría
// por contenido de fuera y pediría confirmarlo todo.
var soloAqui = map[string]bool{"memoria_guardar": true, "memoria_buscar": true, "memoria_olvidar": true,
	"fechas_calcular": true, "resultados_ver": true, "apps_abrir": true, "partes": true, toolCondiciones: true}

// marcaDe es la marca del historial. Dice siempre si se ha leído algo de fuera, porque la
// versión anterior no mira messages.outside.
func marcaDe(usadas []string, fuera bool) string {
	usadas = slices.DeleteFunc(slices.Clone(usadas), func(n string) bool { return soloAqui[n] })
	if m := toolsMark(usadas); !fuera || readOutside([]turn{{"assistant", "x" + m}}) {
		return m
	}
	return toolsMark(append(usadas, outsideText))
}

// plazoCierre es lo que se insiste en guardar cómo ha acabado un turno si la base no contesta.
const plazoCierre = 2 * time.Minute

// cierraTurno es acabaTurno insistiendo: si la base se está reiniciando, la respuesta que ya
// se tiene no se pierde. Lo deja si el fallo no es de los que se pasan, o si se está parando.
func (a *agent) cierraTurno(ctx context.Context, t turno, f cierre, preguntas []ask) error {
	hasta := time.Now().Add(plazoCierre)
	for espera := 250 * time.Millisecond; ; espera = min(2*espera, 5*time.Second) {
		err := a.guardaOtraVez(ctx, t, f, preguntas)
		if err == nil || !sePasa(err) || time.Now().After(hasta) {
			return err
		}
		select {
		case <-time.After(espera):
		case <-a.piezas().directo.parando:
			return err
		}
		if ctx.Err() != nil && context.Cause(ctx) != error(errParado) {
			return err
		}
		if f.Estado != turnoHecho { // antes tampoco se habrá podido mirar
			f.Hecho = a.yaHecho(context.WithoutCancel(ctx), t.ID)
			if duda := a.dudoso(context.WithoutCancel(ctx), t.ID); !strings.Contains(f.Texto, duda) {
				f.Texto += duda
			}
		}
	}
}

// guardaOtraVez es acabaTurno cuando las preguntas pueden estar ya enseñadas en Telegram: que
// no se pulse una mientras se guarda.
func (a *agent) guardaOtraVez(ctx context.Context, t turno, f cierre, preguntas []ask) error {
	if len(preguntas) > 0 {
		mu := &a.piezas().cola.preguntas
		mu.Lock()
		defer mu.Unlock()
	}
	return a.acabaTurno(ctx, t, f, preguntas)
}

// sePasa dice si un fallo de la base es de no llegar a ella, y no de lo que se le pide.
func sePasa(err error) bool {
	var pg *pgconn.PgError
	if errors.As(err, &pg) { // se para o arranca, sin sitio, la conexión, otra a la vez, esperando un bloqueo
		return pg.Code == "55P03" || slices.Contains([]string{"57", "53", "08", "40"}, pg.Code[:min(2, len(pg.Code))])
	}
	var conn *pgconn.ConnectError
	var red net.Error
	return errors.As(err, &conn) || errors.As(err, &red) || pgconn.SafeToRetry(err) ||
		errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, context.DeadlineExceeded)
}

// acabaTurno guarda la respuesta (messages, turns) y sus eventos en una transacción, y
// apunta las preguntas en asks. Vale con ctx cancelado: lo que se ha hecho, se guarda. Uno ya
// cerrado se queda como está: al insistir, puede que la vez anterior sí llegara.
func (a *agent) acabaTurno(ctx context.Context, t turno, f cierre, preguntas []ask) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	defer cancel()
	p := newPseudonyms(a.store, t.Chat, false)
	var guardado string
	avisos := guardaAvisos(ctx, p, f.Avisos)
	sueltas, faltan := a.lasSueltas(ctx, p, preguntas)
	motivo := evError{Codigo: f.Codigo, Mensaje: p.hideText(ctx, f.Texto), Hecho: f.Hecho}
	if f.Estado == turnoHecho {
		guardado = f.Texto
		if len(f.Opciones) > 0 {
			textos := make([]string, len(f.Opciones))
			for i, o := range f.Opciones {
				textos[i] = o.Texto
			}
			guardado += "\n(Opciones: " + strings.Join(textos, " | ") + ")"
		}
		// Lo que haya leído en una foto o un PDF viene en claro en la respuesta. La marca va
		// siempre entera: se recorta lo de antes.
		pendiente := p.hideText(ctx, pendingNote(faltan))
		guardado = cutClean(p.hideText(ctx, guardado), maxTurn-2000-utf8.RuneCountInString(pendiente)) + pendiente + marcaDe(f.Usadas, f.Fuera)
	}
	a.piezas().directo.acaba(t.Chat, t.ID) // antes de que se pueda leer la respuesta (chatWeb.directo)
	err := pgx.BeginFunc(ctx, a.store.db, func(tx pgx.Tx) error {
		g := f.Gasto
		tag, err := tx.Exec(ctx, `UPDATE turns SET state = $2, error_code = nullif($3, ''), finished_at = now(), effort = coalesce(nullif($4, ''), effort),
				rounds = rounds + $5, prompt_tokens = prompt_tokens + $6, cached_tokens = cached_tokens + $7, completion_tokens = completion_tokens + $8,
				reasoning_tokens = reasoning_tokens + $9, cost_micros = cost_micros + $10 WHERE id = $1 AND state IN ('espera', 'en_curso')`,
			t.ID, string(f.Estado), f.Codigo, g.Esfuerzo, g.Vueltas, g.Entrada, g.EnCache, g.Salida, g.Razonando, g.Micros)
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		if f.Codigo == codFiltro {
			// La versión anterior no mira error_code: con este texto guardado, el filtro le
			// bloquearía todos los mensajes siguientes.
			if _, err := tx.Exec(ctx, `UPDATE messages SET sealed = $2 WHERE turn_id = $1 AND role = 'user'`, t.ID, a.store.box.SealString(sealTurn, textoFiltrado)); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `UPDATE turns SET can_retry = false WHERE id = $1`, t.ID); err != nil {
				return err
			}
		}
		if f.Estado != turnoHecho {
			// Lo recordado antes de fallar se queda, y hay que decirlo igual.
			for _, g := range avisos {
				if _, err := a.store.publica(ctx, tx, t.Chat, t.Dueno, 0, evOrden, evOrdenDada{Aviso: g}); err != nil {
					return err
				}
			}
			_, err := a.store.publica(ctx, tx, t.Chat, t.Dueno, t.ID, evTurnoError, motivo)
			return err
		}
		id, err := a.store.ponMensaje(ctx, tx, t.Chat, t.ID, "assistant", guardado, a.ahora(), f.Fuera)
		if err != nil {
			return err
		}
		if _, err := a.store.publica(ctx, tx, t.Chat, t.Dueno, t.ID, evMensajeFin, evMensaje{ID: id, Avisos: avisos}); err != nil {
			return err
		}
		for _, q := range preguntas {
			if err := a.store.ponAsk(ctx, tx, t, q); err != nil {
				return err
			}
			if s, ok := sueltas[a.store.askKey(q.app, q.ID)]; ok {
				if err := a.ponSuelta(ctx, tx, t, q, s); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	a.piezas().directo.acaba(t.Chat, t.ID)
	a.avisaPaginas(t.Chat)
	return nil
}

// yaHecho es lo que un turno que no ha acabado sí dejó apuntado o cambiado.
func (a *agent) yaHecho(ctx context.Context, turno int64) []string {
	return a.escrituras(ctx, turno, resHecha)
}

// dudoso avisa de lo que un turno que no ha acabado pudo dejar hecho y no se sabe: se cortó
// en medio, o la app no contestó. Si lo vuelve a pedir sin mirarlo, saldría dos veces.
func (a *agent) dudoso(ctx context.Context, turno int64) string {
	l := a.escrituras(ctx, turno, resEmpezada)
	if len(l) == 0 {
		return ""
	}
	return " No sé si llegó a hacerse esto: " + strings.Join(l, ", ") + ". Míralo antes de repetirlo."
}

func (a *agent) escrituras(ctx context.Context, turno int64, estado string) []string {
	rows, err := a.store.db.Query(ctx, `SELECT tool, count(*) FROM tool_results WHERE turn_id = $1 AND writes AND state = $2 GROUP BY tool ORDER BY min(id)`, turno, estado)
	if err != nil {
		return nil
	}
	hecho, _ := pgx.CollectRows(rows, func(r pgx.CollectableRow) (string, error) {
		var tool string
		var n int
		if err := r.Scan(&tool, &n); err != nil {
			return "", err
		}
		return nombreDe(tool, n), nil
	})
	return hecho
}

// nombreDe dice en palabras qué han hecho n llamadas a una herramienta: «crear un evento en la
// agenda». Sin la suya en frases, «agenda: crear evento».
func nombreDe(tool string, n int) string {
	if f, ok := frases()[tool]; ok {
		s := f.titulo(n, false)
		r, size := utf8.DecodeRuneInString(s)
		return string(unicode.ToLower(r)) + s[size:]
	}
	if app, resto, ok := strings.Cut(tool, "_"); ok {
		tool = app + ": " + strings.ReplaceAll(resto, "_", " ")
	}
	if n > 1 {
		tool += fmt.Sprintf(" (%d veces)", n)
	}
	return tool
}
