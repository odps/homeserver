package hilo

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"homeserver/apps/hilo/telar"
	"homeserver/platform/app"
	"homeserver/platform/ops"
	"homeserver/platform/seal"
)

// weaver es lo que hace falta de telar: quien escribe. Los tests ponen otro.
type weaver interface {
	Puertas(ctx context.Context, in telar.PuertasIn) ([]telar.Puerta, telar.Gasto, error)
	Camino(ctx context.Context, in telar.CaminoIn) (telar.Camino, telar.Gasto, error)
	Lectura(ctx context.Context, in telar.LecturaIn) (telar.Lectura, telar.Gasto, error)
}

type service struct {
	db    *pgxpool.Pool
	box   *seal.Box
	log   *slog.Logger
	now   func() time.Time
	reg   *ops.Registry // lo pone newOps: las escrituras toman su cerrojo
	motor telar.Motor
	weave func(telar.Motor) weaver
	queue *queue
	known sync.Map // quién tiene ya su fila en people

	owing sync.Mutex
	owed  []debt // lo gastado que aún no consta en la base
}

func newService(env *app.Env, m telar.Motor, weave func(telar.Motor) weaver, now func() time.Time) *service {
	s := &service{db: env.DB, box: env.Box, log: env.Log, now: now, motor: m, weave: weave}
	s.queue = &queue{s: s, wake: make(chan struct{}, 1)}
	return s
}

// ready apunta a la persona la primera vez que entra, sin empezar nada.
func (s *service) ready(ctx context.Context, owner string) error {
	if _, ok := s.known.Load(owner); ok {
		return nil
	}
	// Se mira antes de escribir: un INSERT que no hace nada toma igual el cerrojo de la persona.
	_, err := s.db.Exec(ctx, `INSERT INTO people (owner, created_at) SELECT $1, $2 WHERE NOT EXISTS (SELECT FROM people WHERE owner = $1) ON CONFLICT DO NOTHING`, owner, s.now())
	if err == nil {
		s.known.Store(owner, true)
	}
	return err
}

func (s *service) person(tx pgx.Tx, owner string, now time.Time) person {
	return person{tx: tx, box: s.box, owner: owner, now: now}
}

// write es una transacción de la cola, con el cerrojo de la persona.
func (s *service) write(ctx context.Context, owner string, do func(ctx context.Context, p person) error) error {
	in := func(ctx context.Context, tx pgx.Tx) error { return do(ctx, s.person(tx, owner, s.now())) }
	if !s.queue.isStopped() {
		return s.reg.Write(ctx, owner, in)
	}
	// Al parar sin peticiones a medias, la base de la app se cierra a la vez que se corta el trabajo
	// (app.Serve), y no da tiempo a devolverlo a la cola ni a apuntar lo gastado: eso va por una
	// conexión aparte.
	conn, err := pgx.ConnectConfig(ctx, s.db.Config().ConnConfig)
	if err != nil {
		return err
	}
	defer conn.Close(context.WithoutCancel(ctx))
	return s.reg.WriteOn(ctx, conn, owner, in)
}

// read es una sola foto de lo de una persona.
func (s *service) read(ctx context.Context, owner string, do func(p person) error) error {
	return pgx.BeginTxFunc(ctx, s.db, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly},
		func(tx pgx.Tx) error { return do(s.person(tx, owner, s.now())) })
}

// ---- Trabajos ----

type job struct {
	ID       int64
	Owner    string
	Kind     string
	BurrowID *int64
	StepID   *int64
	State    string
	Attempts int
	Run      string // el de esta vez
}

func (p person) jobs(ctx context.Context, where string, args ...any) ([]job, error) {
	rows, _ := p.tx.Query(ctx, `SELECT id, owner, kind, burrow_id, step_id, state, attempts, coalesce(run::text, '') FROM jobs WHERE owner = $1 AND `+where, append([]any{p.owner}, args...)...)
	return pgx.CollectRows(rows, pgx.RowToStructByPos[job])
}

const (
	maxAttempts = 3                // la primera y dos más
	jobLimit    = 45 * time.Minute // más del doble de lo que tarda una lectura (measured)
	saveLimit   = 5 * time.Second
	// idleNap es lo que duerme la cola sin nada que hacer: la despierta quien encola. cappedNap,
	// si solo queda lo que espera a que haya dinero, que puede ser el mes que viene.
	idleNap   = 6 * time.Hour
	cappedNap = time.Hour
	errorNap  = time.Minute
)

// retryWait es lo que se espera tras cada intento que falla.
var retryWait = [maxAttempts - 1]time.Duration{5 * time.Minute, 30 * time.Minute}

var (
	errGone  = errors.New("el trabajo ya no hace falta")
	errPanic = errors.New("pánico al escribir")
)

// queue hace los trabajos de uno en uno, los de todos. Están en la base: aquí solo está el que se
// está haciendo, para poder cortarlo.
type queue struct {
	s    *service
	wake chan struct{}

	mu      sync.Mutex
	stopped bool
	id      int64
	cancel  context.CancelFunc
}

// poke despierta a la cola: hay algo nuevo, o dinero.
func (q *queue) poke() {
	select {
	case q.wake <- struct{}{}:
	default:
	}
}

// cut corta el trabajo que se esté haciendo, si es uno de esos: ya no lo quiere nadie, y cada
// minuto cuesta.
func (q *queue) cut(ids []int64) {
	q.mu.Lock()
	defer q.mu.Unlock()
	for _, id := range ids {
		if q.cancel != nil && q.id == id {
			q.cancel()
		}
	}
}

// stop corta lo que se esté haciendo y no empieza nada más. Se llama en cuanto la app empieza a
// parar, con la base aún abierta: así da tiempo a devolver el trabajo a la cola, y nadie espera a que
// acabe una lectura.
func (q *queue) stop() {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.stopped = true
	if q.cancel != nil {
		q.cancel()
	}
}

func (q *queue) isStopped() bool { q.mu.Lock(); defer q.mu.Unlock(); return q.stopped }

// begin apunta el trabajo que empieza; false, la app está parando.
func (q *queue) begin(id int64, cancel context.CancelFunc) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.stopped {
		return false
	}
	q.id, q.cancel = id, cancel
	return true
}

func (q *queue) end() { q.mu.Lock(); defer q.mu.Unlock(); q.id, q.cancel = 0, nil }

func (q *queue) run(ctx context.Context) {
	recovered := false
	for ctx.Err() == nil && !q.isStopped() {
		nap := time.Duration(0)
		var err error
		if !recovered {
			err = q.s.recover(ctx)
			recovered = err == nil
		}
		if err == nil {
			var did bool
			if did, err = q.s.work(ctx); err == nil && !did {
				nap, err = q.s.nap(ctx)
			}
		}
		if err != nil {
			if ctx.Err() != nil || q.isStopped() {
				return
			}
			q.s.log.Warn("la cola no puede seguir, se repetirá", "err", app.Cause(err))
			// Si lo que ha fallado es apuntar cómo ha acabado un trabajo, se ha quedado en marcha sin
			// que nadie lo haga: hay que recogerlo.
			nap, recovered = errorNap, false
		}
		if nap <= 0 {
			continue
		}
		t := time.NewTimer(nap)
		select {
		case <-ctx.Done():
		case <-q.wake:
		case <-t.C:
		}
		t.Stop()
	}
}

// recover devuelve a la cola lo que se quedó a medias al cerrarse el proceso de golpe, o al fallar
// la base. Cuenta como un intento: si es el trabajo el que tira el proceso, no puede tirarlo siempre.
func (s *service) recover(ctx context.Context) error {
	if err := s.settle(ctx); err != nil { // lo que ya se sabe cuánto ha costado no se estima
		return err
	}
	rows, _ := s.db.Query(ctx, `SELECT id, owner FROM jobs WHERE state = 'running' OR asked <> '{}' ORDER BY id`)
	type half struct {
		ID    int64
		Owner string
	}
	left, err := pgx.CollectRows(rows, pgx.RowToStructByPos[half])
	if err != nil {
		return err
	}
	for _, h := range left {
		err := s.write(ctx, h.Owner, func(ctx context.Context, p person) error {
			if err := p.payLost(ctx, h.ID); err != nil {
				return err
			}
			j, err := first(p.jobs(ctx, `id = $2 AND state = 'running'`, h.ID))
			if errors.Is(err, app.ErrNotFound) {
				return nil
			}
			if err != nil {
				return err
			}
			if j.Attempts >= maxAttempts { // por si es lo guardado lo que tira el proceso
				if _, err := p.tx.Exec(ctx, `DELETE FROM drafts WHERE job_id = $1`, j.ID); err != nil {
					return err
				}
			}
			return p.failed(ctx, j, 0)
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// failed deja un trabajo que ha fallado para dentro de wait, o lo da por perdido si ya no le quedan
// intentos.
func (p person) failed(ctx context.Context, j job, wait time.Duration) error {
	if j.BurrowID != nil {
		b, err := p.burrow(ctx, *j.BurrowID)
		if err != nil {
			return err
		}
		if b.State == statePaused { // la han dejado mientras tanto: repetirlo es gastar en algo que ya no mira nadie
			return p.park(ctx, j)
		}
	}
	if j.Attempts >= maxAttempts {
		return p.putBack(ctx, j, "failed", workFailed, wait)
	}
	return p.putBack(ctx, j, "queued", workQueued, wait)
}

func (p person) putBack(ctx context.Context, j job, state, work string, wait time.Duration) error {
	if err := p.one(ctx, `UPDATE jobs SET state = $3, run = NULL, started_at = NULL, run_at = $4 WHERE owner = $1 AND id = $2`, j.ID, state, p.now.Add(wait)); err != nil {
		return err
	}
	return p.mark(ctx, j, work)
}

// withMoney son los trabajos con lo que lleva gastado su dueño este mes ($1) y su tope. affordable,
// los que se pueden empezar: queda para uno como ese ($2, un camino; $3, una lectura), y de una
// lectura a medias, para lo que le falta. Los tres los da prices.
const (
	withMoney  = ` FROM jobs j JOIN people p USING (owner) LEFT JOIN spending m ON m.owner = j.owner AND m.month = $1`
	affordable = ` coalesce(m.micros, 0) + CASE j.kind WHEN 'path' THEN $2::bigint
		WHEN 'write' THEN greatest(1, $3::bigint - (SELECT coalesce(sum(d.micros), 0) FROM drafts d WHERE d.job_id = j.id)) ELSE 1 END <= p.cap_cents * 10000`
	// spare son los de la puerta que se prepara sola: aún no la ha elegido nadie.
	spare = ` EXISTS (SELECT FROM burrows b WHERE b.id = j.burrow_id AND b.state = 'offered')`
	// inTurn es en qué orden se cogen. Lo que nadie ha elegido va detrás de todo. Y escribir, detrás
	// de lo demás: tarda minutos, y las puertas y los caminos los espera alguien delante de la pantalla.
	inTurn = spare + `, j.kind = 'write', j.run_at, j.id`
)

func prices(now time.Time, more ...any) []any {
	return append([]any{monthOf(now), measured[jobPath].Cents * microsPerCent, measured[jobWrite].Cents * microsPerCent}, more...)
}

// nap es cuánto se puede dormir.
func (s *service) nap(ctx context.Context) (time.Duration, error) {
	now := s.now()
	var next *time.Time
	var waiting int
	if err := s.db.QueryRow(ctx, `SELECT min(j.run_at) FILTER (WHERE`+affordable+`), count(*)`+withMoney+` WHERE j.state = 'queued'`, prices(now)...).Scan(&next, &waiting); err != nil {
		return 0, err
	}
	switch {
	case next != nil:
		return min(max(next.Sub(now), time.Second), cappedNap), nil
	case waiting > 0:
		return cappedNap, nil
	}
	return idleNap, nil
}

// claim coge el siguiente trabajo de alguien que aún tenga con qué pagarlo.
func (s *service) claim(ctx context.Context) (j job, ok bool, err error) {
	now := s.now()
	err = s.db.QueryRow(ctx, `SELECT j.id, j.owner`+withMoney+` WHERE j.state = 'queued' AND j.run_at <= $4 AND`+affordable+` ORDER BY`+inTurn+` LIMIT 1`, prices(now, now)...).Scan(&j.ID, &j.Owner)
	if errors.Is(err, pgx.ErrNoRows) {
		return j, false, nil
	}
	if err != nil {
		return j, false, err
	}
	err = s.write(ctx, j.Owner, func(ctx context.Context, p person) error {
		if err := p.one(ctx, `UPDATE jobs SET state = 'running', attempts = attempts + 1, run = gen_random_uuid(), started_at = $3 WHERE owner = $1 AND id = $2 AND state = 'queued'`, j.ID, p.now); err != nil {
			return err
		}
		if j, err = first(p.jobs(ctx, `id = $2`, j.ID)); err != nil {
			return err
		}
		return p.mark(ctx, j, workWriting)
	})
	if errors.Is(err, app.ErrNotFound) { // lo acaban de quitar
		return j, false, nil
	}
	return j, err == nil, err
}

// work hace el siguiente trabajo, si hay alguno. Su error es de la cola; que un trabajo no salga
// no lo es: queda apuntado en él.
func (s *service) work(ctx context.Context) (did bool, err error) {
	if err := s.settle(ctx); err != nil { // sin poder apuntar lo que cuesta, no se gasta más
		return false, err
	}
	j, ok, err := s.claim(ctx)
	if err != nil || !ok {
		return false, err
	}
	jctx, cancel := context.WithTimeout(ctx, jobLimit)
	defer cancel()
	start := time.Now()
	m := &meter{Motor: s.motor, s: s, job: j}
	fail := errPanic
	if s.queue.begin(j.ID, cancel) {
		app.Safe(s.log, "escribir", func() { fail = s.do(jctx, j, m) })
		s.queue.end()
	} else {
		fail = context.Canceled
	}
	// Desde aquí se apunta cómo ha acabado, aunque se esté parando.
	sctx, done := context.WithTimeout(context.WithoutCancel(ctx), 3*saveLimit)
	defer done()
	if err := s.settle(sctx); err != nil { // si se está parando, no hay otra ocasión
		s.log.Error("no se ha podido apuntar lo gastado", "err", app.Cause(err))
	}
	switch {
	case fail == nil:
		s.log.Info("escrito", "trabajo", j.Kind, "segundos", int(time.Since(start).Seconds()), "micros", m.total())
		return true, nil
	case errors.Is(fail, errGone):
		return true, nil
	}
	stopping := ctx.Err() != nil || s.queue.isStopped()
	err = s.write(sctx, j.Owner, func(ctx context.Context, p person) error {
		held, err := first(p.jobs(ctx, `id = $2 AND run = $3 FOR UPDATE`, j.ID, j.Run))
		if errors.Is(err, app.ErrNotFound) {
			return nil // lo han quitado, y por eso se ha cortado
		}
		if err != nil {
			return err
		}
		if stopping { // no ha fallado: este intento no cuenta
			if err := p.one(ctx, `UPDATE jobs SET attempts = attempts - 1 WHERE owner = $1 AND id = $2`, j.ID); err != nil {
				return err
			}
			return p.putBack(ctx, held, "queued", workQueued, 0)
		}
		s.log.Warn("no ha salido", "trabajo", j.Kind, "intento", held.Attempts, "micros", m.total(), "err", app.Cause(fail))
		if held.Attempts >= maxAttempts && !passing(fail) { // con lo mismo, probar otra vez daría lo mismo
			if _, err := p.tx.Exec(ctx, `DELETE FROM drafts WHERE job_id = $1`, held.ID); err != nil {
				return err
			}
		}
		return p.failed(ctx, held, retryWait[min(held.Attempts, len(retryWait))-1])
	})
	return true, err
}

// passing dice si un fallo es de los que se pasan solos (el asistente, el proveedor o la red no
// contestan) y no de lo que se ha escrito.
func passing(err error) bool {
	var np *telar.NoPasa
	if errors.As(err, &np) {
		return false
	}
	for _, own := range []error{telar.ErrIlegible, telar.ErrSinArticulos, errNoRoom, errPanic} {
		if errors.Is(err, own) {
			return false
		}
	}
	se, ok := errors.AsType[*statusError](err)
	return !ok || se.code >= http.StatusInternalServerError || se.code == http.StatusTooManyRequests
}

// save guarda lo hecho, si el trabajo sigue siendo de esta vez, y lo quita de la cola.
func (s *service) save(ctx context.Context, j job, do func(ctx context.Context, p person) error) error {
	// Ya está pagado: que no se pierda porque justo ahora se corte.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), saveLimit)
	defer cancel()
	return s.write(ctx, j.Owner, func(ctx context.Context, p person) error {
		tag, err := p.tx.Exec(ctx, `DELETE FROM jobs WHERE owner = $1 AND id = $2 AND run = $3`, p.owner, j.ID, j.Run)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return errGone
		}
		return do(ctx, p)
	})
}

// do hace un trabajo: lee lo que hace falta, escribe sin nada abierto en la base y lo guarda.
func (s *service) do(ctx context.Context, j job, m *meter) error {
	w := s.weave(m)
	switch j.Kind {
	case jobDoors:
		return s.doDoors(ctx, j, w, m)
	case jobPath:
		return s.doPath(ctx, j, w, m)
	}
	return s.doWrite(ctx, j, w, m)
}

func (s *service) doDoors(ctx context.Context, j job, w weaver, m *meter) error {
	var seen []door
	if err := s.read(ctx, j.Owner, func(p person) (err error) {
		seen, err = p.doors(ctx, `true ORDER BY d.id`)
		return err
	}); err != nil {
		return err
	}
	var in telar.PuertasIn
	var used []telar.Semilla
	var fields []string
	for _, d := range seen {
		if d.Pregunta != "" { // la de una madriguera borrada ya no la tiene
			in.Vistas = append(in.Vistas, d.Pregunta)
		}
		used = append(used, d.Semilla)
		fields = append(fields, d.Semilla.Campo)
	}
	// Las elige el código y no el modelo, que acabaría proponiendo siempre lo mismo.
	in.Semillas = telar.Elige(doorsAtOnce, used, fields, rand.New(rand.NewPCG(rand.Uint64(), rand.Uint64())))
	if len(in.Semillas) == 0 {
		return errors.New("no quedan temas de los que sacar una puerta")
	}
	doors, cost, err := w.Puertas(ctx, in)
	m.square(ctx, cost)
	if err != nil {
		return err
	}
	if len(doors) == 0 {
		return errors.New("no ha salido ninguna puerta")
	}
	return s.save(ctx, j, func(ctx context.Context, p person) error { return p.doorsDone(ctx, doors) })
}

func (s *service) doPath(ctx context.Context, j job, w weaver, m *meter) error {
	var in telar.CaminoIn
	if err := s.read(ctx, j.Owner, func(p person) error {
		b, err := p.burrow(ctx, *j.BurrowID)
		if err != nil {
			return err
		}
		in.Puerta = b.Door
		in.Sabe, err = p.notebook(ctx)
		return err
	}); err != nil {
		return err
	}
	c, cost, err := w.Camino(ctx, in)
	m.square(ctx, cost)
	if err != nil {
		return err
	}
	if len(c.Pasos) == 0 {
		return errors.New("el camino no tiene pasos")
	}
	return s.save(ctx, j, func(ctx context.Context, p person) error {
		b, err := p.burrow(ctx, *j.BurrowID)
		if err != nil {
			return err
		}
		return p.pathDone(ctx, b, c)
	})
}

func (s *service) doWrite(ctx context.Context, j job, w weaver, m *meter) error {
	var in telar.LecturaIn
	if err := s.write(ctx, j.Owner, func(ctx context.Context, p person) (err error) { in, err = p.assignment(ctx, j); return err }); err != nil {
		return err
	}
	in.Guarda = func(phase string, data json.RawMessage) error { return s.draft(ctx, j, phase, m.phase(), data) }
	l, cost, err := w.Lectura(ctx, in)
	m.square(ctx, cost)
	if err != nil {
		return err
	}
	return s.save(ctx, j, func(ctx context.Context, p person) error {
		st, err := p.step(ctx, *j.StepID)
		if err != nil {
			return err
		}
		return p.writeDone(ctx, st, l)
	})
}

// assignment es el encargo de una lectura. Apunta en su paso a dónde lleva el puente; lo que ya tiene
// algo escrito sigue con el que se le dio, que es del que habla.
func (p person) assignment(ctx context.Context, j job) (in telar.LecturaIn, err error) {
	b, err := p.burrow(ctx, *j.BurrowID)
	if err != nil {
		return in, err
	}
	path, err := p.stepsOf(ctx, b.ID)
	if err != nil {
		return in, err
	}
	var mine step
	in.Camino = telar.Camino{Madriguera: b.Name, PreguntaGrande: b.Door.PreguntaGrande}
	read, err := p.steps(ctx, `s.state = 'read' ORDER BY s.read_at, s.id`)
	if err != nil {
		return in, err
	}
	in.Perdido = lost(read)
	for _, s := range read {
		in.Sabe = append(in.Sabe, s.Explica...)
	}
	for _, s := range path {
		in.Camino.Pasos = append(in.Camino.Pasos, s.Paso)
		if s.ID == *j.StepID {
			in.N, mine = s.N, s
		} else if s.State != stateRead && s.Opened != nil { // la está leyendo: cuando llegue a esta, la habrá acabado
			in.Sabe = append(in.Sabe, s.Explica...)
		}
	}
	rows, _ := p.tx.Query(ctx, `SELECT d.phase, d.sealed FROM drafts d JOIN jobs j ON j.id = d.job_id WHERE j.owner = $1 AND j.id = $2`, p.owner, j.ID)
	in.Guardado = map[string]json.RawMessage{}
	var phase string
	var sealed []byte
	_, err = pgx.ForEachRow(rows, []any{&phase, &sealed}, func() error {
		b, err := p.box.Open(sealDraft, sealed)
		in.Guardado[phase] = b
		return err
	})
	if err == nil && len(in.Guardado) == 0 {
		if mine.Bridge, err = p.elsewhere(ctx, b.ID); err == nil {
			err = p.saveStepData(ctx, *j.StepID, mine.stepData)
		}
	}
	in.OtraPuerta = mine.Bridge.Text
	return in, err
}

// elsewhere es a dónde puede llevar el puente de una lectura: a una puerta de las que tiene
// delante o, si no hay, a otra de sus madrigueras.
func (p person) elsewhere(ctx context.Context, burrowID int64) (to bridge, err error) {
	doors, err := p.doors(ctx, `d.state = 'offered' AND d.burrow_id IS DISTINCT FROM $2 ORDER BY d.id LIMIT 1`, burrowID)
	if err != nil {
		return to, err
	}
	if len(doors) > 0 {
		return bridge{Door: doors[0].UID, Text: bridgeText(doors[0].Puerta)}, nil
	}
	others, err := p.burrows(ctx, `b.state = 'open' AND b.id <> $2 ORDER BY b.touched_at DESC LIMIT 1`, burrowID)
	if err != nil || len(others) == 0 {
		return to, err
	}
	return bridge{Burrow: others[0].UID, Text: bridgeText(others[0].Door)}, nil
}

func bridgeText(d telar.Puerta) string { return d.Pregunta + " (madriguera: " + d.PreguntaGrande + ")" }

// follow es a dónde lleva hoy un puente: a la madriguera, si ya la ha elegido, o a la puerta, si aún
// se puede elegir. Ninguna de las dos, si ya no está.
func (p person) follow(ctx context.Context, to bridge) (*door, *burrow, error) {
	var there []burrow
	var err error
	switch {
	case to.Door != "":
		doors, err := p.doors(ctx, `d.uid = $2`, to.Door)
		if err != nil || len(doors) == 0 {
			return nil, nil, err
		}
		d := doors[0]
		if d.State == stateOffered {
			return &d, nil, nil
		}
		if d.State != stateChosen || d.BurrowID == nil { // se cambió por otras, o su madriguera se borró
			return nil, nil, nil
		}
		there, err = p.burrows(ctx, `b.id = $2`, *d.BurrowID)
		if err != nil {
			return nil, nil, err
		}
	case to.Burrow != "":
		if there, err = p.burrows(ctx, `b.uid = $2`, to.Burrow); err != nil {
			return nil, nil, err
		}
	}
	if len(there) == 0 {
		return nil, nil, nil
	}
	return nil, &there[0], nil
}

// draft guarda una fase, con lo que ha costado. Si el trabajo ya no es de esta vez, lo dice, y no se sigue gastando.
func (s *service) draft(ctx context.Context, j job, phase string, micros int64, data json.RawMessage) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), saveLimit)
	defer cancel()
	return s.write(ctx, j.Owner, func(ctx context.Context, p person) error {
		tag, err := p.tx.Exec(ctx, `INSERT INTO drafts (job_id, phase, micros, sealed) SELECT id, $4, $5, $6 FROM jobs WHERE id = $1 AND owner = $2 AND run = $3
			ON CONFLICT (job_id, phase) DO UPDATE SET micros = excluded.micros, sealed = excluded.sealed`, j.ID, p.owner, j.Run, phase, micros, s.box.Seal(sealDraft, data))
		if err == nil && tag.RowsAffected() == 0 {
			err = errGone
		}
		return err
	})
}

// ---- Para cuándo ----

// turn es un trabajo de la cola, y lo que le queda. Al que ya va tarde le queda menos que nada.
type turn struct {
	ID    int64
	Kind  string
	Left  time.Duration
	Spare bool // de la puerta que se prepara sola
}

// after dice si va detrás de otro que se pidió más tarde, como en inTurn.
func (t turn) after(o turn) bool {
	if t.Spare != o.Spare {
		return t.Spare
	}
	return t.Kind == jobWrite && o.Kind != jobWrite
}

// line es la cola como se va a ir haciendo, de la que está en marcha a la última. Es la de todos,
// porque los trabajos de los demás también se esperan, y por eso solo dice qué clase de trabajo es
// cada uno: ni de quién, ni sobre qué.
func (p person) line(ctx context.Context) ([]turn, error) {
	rows, _ := p.tx.Query(ctx, `SELECT j.id, j.kind, j.started_at,`+spare+withMoney+` WHERE j.state = 'running' OR j.state = 'queued' AND j.run_at <= $4 AND`+affordable+`
		ORDER BY j.state = 'queued',`+inTurn, prices(p.now, p.now)...)
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (t turn, err error) {
		var started *time.Time
		err = row.Scan(&t.ID, &t.Kind, &started, &t.Spare)
		if t.Left = measured[t.Kind].Takes; started != nil {
			t.Left -= p.now.Sub(*started)
		}
		return t, err
	})
}

// readyIn es cuánto falta para que esté lo de un trabajo: si es un camino, también su primera
// lectura. Hace la cola de mentira, con lo que cada trabajo pone detrás de sí: unas puertas, el
// camino de la primera; un camino, su lectura.
func readyIn(line []turn, id int64) (total time.Duration) {
	line = slices.Clone(line)
	for len(line) > 0 {
		t := line[0]
		line = line[1:]
		if t.ID != id {
			t.Left = max(0, t.Left)
		}
		total += t.Left
		switch {
		case t.Kind == jobPath:
			line = inLine(line, turn{t.ID, jobWrite, measured[jobWrite].Takes, t.Spare})
		case t.ID == id:
			return total
		case t.Kind == jobDoors:
			line = inLine(line, turn{Kind: jobPath, Left: measured[jobPath].Takes, Spare: true})
		}
	}
	return total
}

// inLine pone un trabajo nuevo donde le toca.
func inLine(line []turn, t turn) []turn {
	i := slices.IndexFunc(line, func(o turn) bool { return o.after(t) })
	if i < 0 {
		i = len(line)
	}
	return slices.Insert(line, i, t)
}

// ifChosen es cuánto tardaría en estar la lectura de una puerta que se eligiera ahora.
func ifChosen(line []turn) time.Duration {
	const new = -1
	i := min(1, len(line)) // lo que está en marcha no se deja a medias
	return readyIn(append(slices.Clone(line[:i]), inLine(slices.Clone(line[i:]), turn{ID: new, Kind: jobPath, Left: measured[jobPath].Takes})...), new)
}

// ---- Lo que cuesta ----

// meter es el motor de un trabajo: apunta lo que cuesta cada respuesta en cuanto llega. Así consta
// aunque el trabajo falle, y aunque el proceso se cierre a la mitad.
type meter struct {
	telar.Motor
	s   *service
	job job

	mu    sync.Mutex
	asked int   // cuántas van
	seen  int64 // lo que ha pasado por aquí
	kept  int64 // de ello, lo de las fases que ya se han guardado
}

func (m *meter) IA(ctx context.Context, p telar.Peticion) (telar.Respuesta, error) {
	m.mu.Lock()
	m.asked++
	key := strconv.Itoa(m.asked)
	m.mu.Unlock()
	// Antes de pedirlo: si el proceso se cae, lo cobran igual. Y si no se puede apuntar, no se pide.
	if err := m.s.asking(ctx, m.job, key, p); err != nil {
		return telar.Respuesta{}, err
	}
	r, err := m.Motor.IA(ctx, p) // también cuesta si falla
	m.mu.Lock()
	m.seen += r.Micros
	m.mu.Unlock()
	m.s.charge(ctx, debt{m.job, key, r.Micros})
	return r, err
}

// square cuadra con lo que dice telar que ha gastado, por si algo no ha pasado por IA.
func (m *meter) square(ctx context.Context, cost telar.Gasto) {
	m.mu.Lock()
	rest := max(0, cost.Micros-m.seen)
	m.seen += rest
	m.mu.Unlock()
	if rest > 0 {
		m.s.charge(ctx, debt{m.job, "", rest})
	}
}

// phase es lo que ha costado lo que se va a guardar: lo gastado desde la fase anterior.
func (m *meter) phase() int64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := m.seen - m.kept
	m.kept = m.seen
	return n
}

func (m *meter) total() int64 { m.mu.Lock(); defer m.mu.Unlock(); return m.seen }

// debt es lo que ha costado una petición de un trabajo (Asked, en jobs.asked), o algo suelto.
type debt struct {
	Job    job
	Asked  string
	Micros int64
}

// charge apunta un gasto. Si no se puede, queda a deber: hasta que conste no se empieza nada.
func (s *service) charge(ctx context.Context, d debt) {
	s.owing.Lock()
	s.owed = append(s.owed, d)
	s.owing.Unlock()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), saveLimit)
	defer cancel()
	if err := s.settle(ctx); err != nil {
		s.log.Error("no se ha podido apuntar lo gastado", "micros", d.Micros, "err", app.Cause(err))
	}
}

// settle apunta lo que se deba.
func (s *service) settle(ctx context.Context) error {
	s.owing.Lock()
	defer s.owing.Unlock()
	for len(s.owed) > 0 {
		d := s.owed[0]
		if err := s.write(ctx, d.Job.Owner, func(ctx context.Context, p person) error {
			if d.Asked != "" {
				if _, err := p.tx.Exec(ctx, `UPDATE jobs SET asked = asked - $3::text WHERE owner = $1 AND id = $2`, p.owner, d.Job.ID, d.Asked); err != nil {
					return err
				}
			}
			return p.spend(ctx, d.Micros)
		}); err != nil {
			return err
		}
		s.owed = s.owed[1:]
	}
	return nil
}

func (p person) spend(ctx context.Context, micros int64) error {
	if micros == 0 {
		return nil
	}
	// Si a la persona la han borrado mientras tanto, ya no hay dónde ni a quién apuntarlo.
	tag, err := p.tx.Exec(ctx, `INSERT INTO spending (owner, month, micros) SELECT owner, $2, $3 FROM people WHERE owner = $1
		ON CONFLICT (owner, month) DO UPDATE SET micros = spending.micros + excluded.micros`, p.owner, monthOf(p.now), micros)
	if err != nil || tag.RowsAffected() == 0 {
		return err
	}
	return p.touch(ctx)
}

// request es una petición en marcha, para saber lo que ha costado si no vuelve (lostCost).
type request struct {
	At   time.Time `json:"at"`
	In   int64     `json:"in"`   // letras
	Most int       `json:"most"` // tokens de salida
}

// asking apunta que se va a pedir algo al modelo.
func (s *service) asking(ctx context.Context, j job, key string, p telar.Peticion) error {
	ctx, cancel := context.WithTimeout(ctx, saveLimit)
	defer cancel()
	b, err := json.Marshal(map[string]request{key: {s.now(), letters(p), p.Salida}})
	if err != nil {
		return err
	}
	return s.write(ctx, j.Owner, func(ctx context.Context, p person) error {
		_, err := p.tx.Exec(ctx, `UPDATE jobs SET asked = asked || $3::jsonb WHERE owner = $1 AND id = $2`, p.owner, j.ID, string(b))
		return err
	})
}

// flying es lo que habría que pagar por lo que se le ha pedido al modelo y no ha contestado, si se
// cortara ahora. id es un trabajo, o 0, todos los de la persona.
func (p person) flying(ctx context.Context, id int64) (micros int64, err error) {
	rows, _ := p.tx.Query(ctx, `SELECT asked FROM jobs WHERE owner = $1 AND $2::bigint IN (0, id) AND asked <> '{}'`, p.owner, id)
	list, err := pgx.CollectRows(rows, pgx.RowTo[map[string]request])
	for _, asked := range list {
		for _, r := range asked {
			micros += costUntil(r.In, r.Most, p.now.Sub(r.At))
		}
	}
	return micros, err
}

// payLost apunta lo que se le había pedido al modelo cuando se cerró el proceso: se ha cobrado, y ya no
// lo va a contar nadie.
func (p person) payLost(ctx context.Context, id int64) error {
	micros, err := p.flying(ctx, id)
	if err != nil {
		return err
	}
	if _, err := p.tx.Exec(ctx, `UPDATE jobs SET asked = '{}' WHERE owner = $1 AND id = $2`, p.owner, id); err != nil {
		return err
	}
	return p.spend(ctx, micros)
}

// ---- Limpiar ----

// purge borra lo que ya no hace falta, una vez al día.
func (s *service) purge(ctx context.Context) error {
	now := s.now()
	for _, x := range []struct {
		sql    string
		before time.Time
	}{
		// Las de una madriguera que sigue ahí se quedan con ella.
		{`DELETE FROM doors WHERE state <> 'offered' AND burrow_id IS NULL AND created_at < $1`, now.AddDate(-1, 0, 0)},
		{`DELETE FROM spending WHERE month < $1`, monthOf(now).AddDate(-2, 0, 0)},
		// Lo escrito a medias de algo que no salió y nadie ha vuelto a pedir, o que no se puede pagar.
		{`DELETE FROM drafts USING jobs WHERE jobs.id = drafts.job_id AND jobs.state <> 'running' AND jobs.run_at < $1`, now.AddDate(0, 0, -30)},
	} {
		if _, err := s.db.Exec(ctx, x.sql, x.before); err != nil {
			return err
		}
	}
	return s.reg.Purge(ctx)
}
