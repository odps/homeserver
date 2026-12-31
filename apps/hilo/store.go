package hilo

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"homeserver/apps/hilo/telar"
	"homeserver/platform/app"
	"homeserver/platform/hora"
	"homeserver/platform/seal"
)

// Los contextos de cifrado: lo de una tabla no se descifra como otra.
const (
	sealBurrow  = "hilo/burrows"
	sealDoor    = "hilo/doors"
	sealStep    = "hilo/steps"
	sealReading = "hilo/steps.reading"
	sealReview  = "hilo/reviews"
	sealDraft   = "hilo/drafts"
)

// Los estados. Los de una madriguera, los de una puerta y los de un paso.
const (
	stateOffered = "offered"
	stateOpen    = "open"
	statePaused  = "paused"
	stateDone    = "done"

	stateChosen = "chosen"
	stateGone   = "gone"

	// De un paso o de un camino: por dónde va lo de escribirlo.
	workNone    = "none"
	workQueued  = "queued"
	workWriting = "writing"
	workReady   = "ready"
	workFailed  = "failed"
	stateRead   = "read" // y de un paso, leído

	stateClosed = "closed" // así sale un paso que necesita algo que no ha leído
)

// Lo que le pareció una lectura.
const (
	opinionLiked = "liked"
	opinionLost  = "lost"
	opinionKnown = "known"
)

type profile struct {
	UID       string
	Rev       int64
	Started   *time.Time
	CapCents  int64
	PrevCap   int64 // el último que no era 0
	CapRev    int64 // el rev que tenía cuando se cambió el tope
	Refreshed *time.Time
}

type burrow struct {
	ID      int64
	UID     string
	Rev     int64
	State   string
	Path    string
	Created time.Time
	Touched time.Time
	burrowData
}

type burrowData struct {
	Door telar.Puerta `json:"puerta"`
	Name string       `json:"nombre,omitempty"`
}

type door struct {
	ID       int64
	UID      string
	Rev      int64
	State    string
	BurrowID *int64
	telar.Puerta
}

type step struct {
	ID        int64
	UID       string
	Rev       int64
	BurrowID  int64
	BurrowUID string
	State     string
	Unlocked  bool
	Written   *time.Time
	Opened    *time.Time
	Read      *time.Time
	stepData
}

// waiting dice si es una lectura que ya está, o que estará, y que nadie ha empezado. Mientras
// haya una no se escribe otra de su madriguera.
func (s step) waiting() bool {
	return s.State == workQueued || s.State == workWriting || s.State == workReady && s.Opened == nil
}

type stepData struct {
	telar.Paso `json:"paso"`
	Opinion    string `json:"opinion,omitempty"`
	Title      string `json:"titulo,omitempty"` // el de la lectura, para no abrirla entera
	Minutes    int    `json:"minutos,omitempty"`
	Bridge     bridge `json:"puente,omitzero"` // lo que se dio como otra puerta al escribirla
}

// bridge es a dónde lleva el puente de una lectura: una puerta o una madriguera, por su uid. Vacío,
// a ninguna.
type bridge struct {
	Door   string `json:"puerta,omitempty"`
	Burrow string `json:"madriguera,omitempty"`
	Text   string `json:"texto,omitempty"` // como se le contó al modelo
}

type review struct {
	ID      int64
	UID     string
	Rev     int64
	StepUID string
	Stage   int
	Due     time.Time
	Done    *time.Time
	telar.Repaso
}

// person es lo de una persona dentro de una transacción. Todas las consultas llevan su nombre:
// nadie llega a lo de otra.
type person struct {
	tx    pgx.Tx
	box   *seal.Box
	owner string
	now   time.Time
}

// day es el día de hoy en Madrid, como lo guarda PostgreSQL en un date.
func (p person) day() time.Time { return dayOf(p.now) }

func dayOf(t time.Time) time.Time {
	y, m, d := t.In(hora.Madrid).Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

func monthOf(t time.Time) time.Time {
	d := dayOf(t)
	return d.AddDate(0, 0, 1-d.Day())
}

// one ejecuta algo que tiene que cambiar una fila de la persona, que es siempre $1.
func (p person) one(ctx context.Context, sql string, args ...any) error {
	tag, err := p.tx.Exec(ctx, sql, append([]any{p.owner}, args...)...)
	if err == nil && tag.RowsAffected() == 0 {
		return app.ErrNotFound
	}
	return err
}

// first es la primera fila, o ErrNotFound: lo que no está se dice igual que lo que es de otra.
func first[T any](rows []T, err error) (T, error) {
	var none T
	if err != nil {
		return none, err
	}
	if len(rows) == 0 {
		return none, app.ErrNotFound
	}
	return rows[0], nil
}

// ---- Persona ----

func (p person) profile(ctx context.Context) (out profile, err error) {
	err = p.tx.QueryRow(ctx, `SELECT uid::text, rev, started_at, cap_cents, prev_cap_cents, etag, refreshed_on FROM people WHERE owner = $1`, p.owner).
		Scan(&out.UID, &out.Rev, &out.Started, &out.CapCents, &out.PrevCap, &out.CapRev, &out.Refreshed)
	if errors.Is(err, pgx.ErrNoRows) {
		err = app.ErrNotFound
	}
	return out, err
}

// touch cambia el rev de la persona: algo que se enseña y no tiene fila propia en changes (el
// gasto, cómo va la búsqueda de puertas) ha cambiado.
func (p person) touch(ctx context.Context) error {
	return p.one(ctx, `UPDATE people SET rev = rev WHERE owner = $1`)
}

func (p person) spent(ctx context.Context) (micros int64, err error) {
	err = p.tx.QueryRow(ctx, `SELECT coalesce((SELECT micros FROM spending WHERE owner = $1 AND month = $2), 0)`, p.owner, monthOf(p.now)).Scan(&micros)
	return micros, err
}

// budget es el tope de la persona y lo que lleva gastado este mes.
func (p person) budget(ctx context.Context) (out budgetDTO, err error) {
	who, err := p.profile(ctx)
	if err != nil {
		return out, err
	}
	spent, err := p.spent(ctx)
	return budgetOf(who, spent), err
}

// ---- Madrigueras ----

const burrowColumns = `b.id, b.uid::text, b.rev, b.state, b.path, b.created_at, b.touched_at, b.sealed`

func (p person) burrows(ctx context.Context, where string, args ...any) ([]burrow, error) {
	rows, _ := p.tx.Query(ctx, `SELECT `+burrowColumns+` FROM burrows b WHERE b.owner = $1 AND `+where, append([]any{p.owner}, args...)...)
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (b burrow, err error) {
		var sealed []byte
		if err = row.Scan(&b.ID, &b.UID, &b.Rev, &b.State, &b.Path, &b.Created, &b.Touched, &sealed); err != nil {
			return b, err
		}
		return b, p.box.OpenJSON(sealBurrow, sealed, &b.burrowData)
	})
}

func (p person) burrow(ctx context.Context, id int64) (burrow, error) {
	return first(p.burrows(ctx, `b.id = $2`, id))
}

func (p person) burrowByUID(ctx context.Context, uid string) (burrow, error) {
	return first(p.burrows(ctx, `b.uid = $2`, uid))
}

func (p person) openBurrows(ctx context.Context) (n int, err error) {
	err = p.tx.QueryRow(ctx, `SELECT count(*) FROM burrows WHERE owner = $1 AND state = 'open'`, p.owner).Scan(&n)
	return n, err
}

func (p person) addBurrow(ctx context.Context, state string, d telar.Puerta) (id int64, err error) {
	sealed, err := p.box.SealJSON(sealBurrow, burrowData{Door: d})
	if err != nil {
		return 0, err
	}
	err = p.tx.QueryRow(ctx, `INSERT INTO burrows (owner, state, path, created_at, touched_at, sealed) VALUES ($1, $2, 'none', $3, $3, $4) RETURNING id`,
		p.owner, state, p.now, sealed).Scan(&id)
	return id, err
}

func (p person) setBurrow(ctx context.Context, id int64, state string) error {
	return p.one(ctx, `UPDATE burrows SET state = $3 WHERE owner = $1 AND id = $2`, id, state)
}

func (p person) setPath(ctx context.Context, id int64, path string) error {
	return p.one(ctx, `UPDATE burrows SET path = $3 WHERE owner = $1 AND id = $2`, id, path)
}

// ---- Puertas ----

func (p person) doors(ctx context.Context, where string, args ...any) ([]door, error) {
	rows, _ := p.tx.Query(ctx, `SELECT d.id, d.uid::text, d.rev, d.state, d.burrow_id, d.sealed FROM doors d WHERE d.owner = $1 AND `+where, append([]any{p.owner}, args...)...)
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (d door, err error) {
		var sealed []byte
		if err = row.Scan(&d.ID, &d.UID, &d.Rev, &d.State, &d.BurrowID, &sealed); err != nil {
			return d, err
		}
		return d, p.box.OpenJSON(sealDoor, sealed, &d.Puerta)
	})
}

func (p person) addDoor(ctx context.Context, d telar.Puerta) (id int64, err error) {
	sealed, err := p.box.SealJSON(sealDoor, d)
	if err != nil {
		return 0, err
	}
	err = p.tx.QueryRow(ctx, `INSERT INTO doors (owner, state, created_at, sealed) VALUES ($1, 'offered', $2, $3) RETURNING id`, p.owner, p.now, sealed).Scan(&id)
	return id, err
}

// ---- Pasos ----

func (p person) steps(ctx context.Context, where string, args ...any) ([]step, error) {
	rows, _ := p.tx.Query(ctx, `SELECT s.id, s.uid::text, s.rev, s.burrow_id, b.uid::text, s.state, s.unlocked, s.written_at, s.opened_at, s.read_at, s.sealed
		FROM steps s JOIN burrows b ON b.id = s.burrow_id WHERE s.owner = $1 AND `+where, append([]any{p.owner}, args...)...)
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (s step, err error) {
		var sealed []byte
		if err = row.Scan(&s.ID, &s.UID, &s.Rev, &s.BurrowID, &s.BurrowUID, &s.State, &s.Unlocked, &s.Written, &s.Opened, &s.Read, &sealed); err != nil {
			return s, err
		}
		return s, p.box.OpenJSON(sealStep, sealed, &s.stepData)
	})
}

func (p person) stepsOf(ctx context.Context, burrowID int64) ([]step, error) {
	return p.steps(ctx, `s.burrow_id = $2 ORDER BY s.n`, burrowID)
}

func (p person) step(ctx context.Context, id int64) (step, error) {
	return first(p.steps(ctx, `s.id = $2`, id))
}

func (p person) stepByUID(ctx context.Context, uid string) (step, error) {
	return first(p.steps(ctx, `s.uid = $2`, uid))
}

func (p person) addStep(ctx context.Context, burrowID int64, d telar.Paso) error {
	sealed, err := p.box.SealJSON(sealStep, stepData{Paso: d})
	if err != nil {
		return err
	}
	_, err = p.tx.Exec(ctx, `INSERT INTO steps (owner, burrow_id, n, state, unlocked, sealed) VALUES ($1, $2, $3, 'none', false, $4)`, p.owner, burrowID, d.N, sealed)
	return err
}

func (p person) setStep(ctx context.Context, id int64, state string) error {
	return p.one(ctx, `UPDATE steps SET state = $3 WHERE owner = $1 AND id = $2`, id, state)
}

func (p person) saveStepData(ctx context.Context, id int64, d stepData) error {
	sealed, err := p.box.SealJSON(sealStep, d)
	if err != nil {
		return err
	}
	return p.one(ctx, `UPDATE steps SET sealed = $3 WHERE owner = $1 AND id = $2`, id, sealed)
}

// reading es la lectura de un paso, o nil si no está escrita.
func (p person) reading(ctx context.Context, stepID int64) (*telar.Lectura, error) {
	var sealed []byte
	err := p.tx.QueryRow(ctx, `SELECT reading FROM steps WHERE owner = $1 AND id = $2`, p.owner, stepID).Scan(&sealed)
	if err != nil || sealed == nil {
		return nil, err
	}
	var l telar.Lectura
	return &l, p.box.OpenJSON(sealReading, sealed, &l)
}

// notebook es el cuaderno: las ideas ya leídas, de la primera a la última.
func (p person) notebook(ctx context.Context) ([]telar.Idea, error) {
	read, err := p.steps(ctx, `s.state = 'read' ORDER BY s.read_at, s.id`)
	var out []telar.Idea
	for _, s := range read {
		out = append(out, s.Explica...)
	}
	return out, err
}

// ---- Repasos ----

func (p person) reviews(ctx context.Context, where string, args ...any) ([]review, error) {
	rows, _ := p.tx.Query(ctx, `SELECT r.id, r.uid::text, r.rev, s.uid::text, r.stage, r.due_on, r.done_at, r.sealed
		FROM reviews r JOIN steps s ON s.id = r.step_id WHERE r.owner = $1 AND `+where, append([]any{p.owner}, args...)...)
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (r review, err error) {
		var sealed []byte
		if err = row.Scan(&r.ID, &r.UID, &r.Rev, &r.StepUID, &r.Stage, &r.Due, &r.Done, &sealed); err != nil {
			return r, err
		}
		return r, p.box.OpenJSON(sealReview, sealed, &r.Repaso)
	})
}

// dueReview es el repaso que toca hoy, el más antiguo; nil, ninguno.
func (p person) dueReview(ctx context.Context) (*review, error) {
	r, err := first(p.reviews(ctx, `r.done_at IS NULL AND r.due_on <= $2 ORDER BY r.due_on, r.id LIMIT 1`, p.day()))
	if errors.Is(err, app.ErrNotFound) {
		return nil, nil
	}
	return &r, err
}
