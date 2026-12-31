package hilo

import (
	"cmp"
	"context"
	"maps"
	"slices"
	"time"

	"homeserver/apps/hilo/telar"
	"homeserver/platform/ops"
)

// Qué se escribe y cuándo. La regla de todas las demás: no se escribe por escribir. Escribir solo
// lo piden estas funciones, y todas miran antes si ya hay algo sin leer. Si la persona no lee, no
// se gasta.

const (
	maxOpen     = 3 // madrigueras abiertas a la vez
	doorsAtOnce = 3
)

// reviewDays son a los cuántos días de leer algo se pregunta por ello.
var reviewDays = [...]int{3, 10, 30}

// known son los ids de las ideas que ya se han leído.
func known(ideas []telar.Idea) map[string]bool {
	out := map[string]bool{}
	for _, i := range ideas {
		out[i.ID] = true
	}
	return out
}

// missing son las ideas que le faltan a un paso para entenderse y que cuenta otro de su
// madriguera. Una que no cuente ninguno no lo cierra: quien trazó el camino la dio por sabida, y
// esperar por ella sería un callejón.
func missing(s step, path []step, have map[string]bool) (out []telar.Idea) {
	for _, id := range s.Necesita {
		if have[id] {
			continue
		}
		for _, other := range path {
			if i := slices.IndexFunc(other.Explica, func(i telar.Idea) bool { return i.ID == id }); i >= 0 && other.ID != s.ID {
				out = append(out, other.Explica[i])
				break
			}
		}
	}
	return out
}

// place es un paso en su madriguera, con lo que ya se ha leído.
type place struct {
	step   step
	burrow burrow
	path   []step
	have   map[string]bool
}

func (p person) place(ctx context.Context, s step) (out place, err error) {
	out.step = s
	if out.burrow, err = p.burrow(ctx, s.BurrowID); err != nil {
		return out, err
	}
	if out.path, err = p.stepsOf(ctx, s.BurrowID); err != nil {
		return out, err
	}
	ideas, err := p.notebook(ctx)
	out.have = known(ideas)
	return out, err
}

// need es algo que hay que leer antes, y dónde.
type need struct {
	Idea string
	N    int
	Row  int64
}

func needs(s step, path []step, have map[string]bool) (out []need) {
	for _, idea := range missing(s, path, have) {
		for _, other := range path {
			if other.ID != s.ID && slices.ContainsFunc(other.Explica, func(i telar.Idea) bool { return i.ID == idea.ID }) {
				out = append(out, need{idea.Idea, other.N, other.ID})
				break
			}
		}
	}
	return out
}

// onward es por dónde se sigue al acabar este paso: el primero de los de después que se podrá
// entender y, si no hay, el que quede de antes.
func (l place) onward() *step {
	have := maps.Clone(l.have)
	for _, i := range l.step.Explica {
		have[i.ID] = true
	}
	var before, closed *step
	for i := range l.path {
		s := &l.path[i]
		switch {
		case s.ID == l.step.ID || s.State == stateRead:
		case !s.Unlocked && len(missing(*s, l.path, have)) > 0:
			closed = cmp.Or(closed, s)
		case s.N > l.step.N:
			return s
		default:
			before = cmp.Or(before, s)
		}
	}
	return cmp.Or(before, closed)
}

// unlock abre los pasos que ya se pueden entender.
func (p person) unlock(ctx context.Context, burrowID int64) error {
	ideas, err := p.notebook(ctx)
	if err != nil {
		return err
	}
	path, err := p.stepsOf(ctx, burrowID)
	if err != nil {
		return err
	}
	have := known(ideas)
	for _, s := range path {
		if !s.Unlocked && len(missing(s, path, have)) == 0 {
			if err := p.one(ctx, `UPDATE steps SET unlocked = true WHERE owner = $1 AND id = $2`, s.ID); err != nil {
				return err
			}
		}
	}
	return nil
}

// advance encola lo siguiente de una madriguera, si hace falta: el camino, si no lo tiene, o el
// primer paso que se entendería con lo leído y lo que ya se ha empezado a leer. Con una lectura
// esperando, nada. Tampoco si la última no ha salido: eso lo decide la persona.
func (p person) advance(ctx context.Context, burrowID int64) error {
	b, err := p.burrow(ctx, burrowID)
	if err != nil || b.State != stateOpen && b.State != stateOffered {
		return err
	}
	switch b.Path {
	case workNone:
		return p.enqueue(ctx, jobPath, b.ID, 0)
	case workReady:
	default:
		return nil
	}
	path, err := p.stepsOf(ctx, b.ID)
	if err != nil {
		return err
	}
	ideas, err := p.notebook(ctx)
	if err != nil {
		return err
	}
	have := known(ideas)
	for _, s := range path {
		if s.waiting() || s.State == workFailed {
			return nil
		}
		if s.Opened != nil {
			for _, i := range s.Explica {
				have[i.ID] = true
			}
		}
	}
	for _, s := range path {
		if s.State == workNone && len(missing(s, path, have)) == 0 {
			return p.enqueue(ctx, jobWrite, b.ID, s.ID)
		}
	}
	return nil
}

// seekDoors encola la búsqueda de tres puertas si no queda ninguna y cabe otra madriguera.
func (p person) seekDoors(ctx context.Context) error {
	var enough bool
	err := p.tx.QueryRow(ctx, `SELECT (SELECT started_at IS NULL FROM people WHERE owner = $1)
		OR EXISTS (SELECT FROM doors WHERE owner = $1 AND state = 'offered') OR EXISTS (SELECT FROM jobs WHERE owner = $1 AND kind = 'doors')
		OR (SELECT count(*) FROM burrows WHERE owner = $1 AND state = 'open') >= $2`, p.owner, maxOpen).Scan(&enough)
	if err != nil || enough {
		return err
	}
	return p.enqueue(ctx, jobDoors, 0, 0)
}

// finish da un paso por leído, abre los que dependían de él y encola el siguiente.
func (p person) finish(ctx context.Context, s step) error {
	if err := p.one(ctx, `UPDATE steps SET state = 'read', read_at = $3, opened_at = coalesce(opened_at, $3) WHERE owner = $1 AND id = $2`, s.ID, p.now); err != nil {
		return err
	}
	if err := p.unlock(ctx, s.BurrowID); err != nil {
		return err
	}
	var left int
	if err := p.tx.QueryRow(ctx, `SELECT count(*) FROM steps WHERE owner = $1 AND burrow_id = $2 AND state <> 'read'`, p.owner, s.BurrowID).Scan(&left); err != nil {
		return err
	}
	state := `state`
	if left == 0 {
		state = `'done'`
	}
	if err := p.one(ctx, `UPDATE burrows SET touched_at = $3, state = `+state+` WHERE owner = $1 AND id = $2`, s.BurrowID, p.now); err != nil {
		return err
	}
	if err := p.advance(ctx, s.BurrowID); err != nil {
		return err
	}
	return p.seekDoors(ctx)
}

// askLater apunta el repaso de una lectura. La que se dio por sabida sin escribirse no tiene.
func (p person) askLater(ctx context.Context, s step) error {
	l, err := p.reading(ctx, s.ID)
	if err != nil || l == nil {
		return err
	}
	return p.addReview(ctx, s.ID, l.Repaso)
}

func (p person) addReview(ctx context.Context, stepID int64, r telar.Repaso) error {
	if r.Pregunta == "" {
		return nil
	}
	sealed, err := p.box.SealJSON(sealReview, r)
	if err != nil {
		return err
	}
	_, err = p.tx.Exec(ctx, `INSERT INTO reviews (owner, step_id, stage, due_on, sealed) VALUES ($1, $2, 1, $3, $4) ON CONFLICT (step_id) DO NOTHING`,
		p.owner, stepID, p.day().AddDate(0, 0, reviewDays[0]), sealed)
	return err
}

// answer apunta un repaso. Si se acuerda, el siguiente es más tarde, contando desde hoy: quien
// llega tarde no se encuentra dos seguidos. Si no, se le vuelve a preguntar en tres días.
func (p person) answer(ctx context.Context, r review, remembered bool) error {
	stage, wait := r.Stage, reviewDays[0]
	if remembered {
		if stage == len(reviewDays) {
			return p.one(ctx, `UPDATE reviews SET done_at = $3 WHERE owner = $1 AND id = $2`, r.ID, p.now)
		}
		wait = reviewDays[stage] - reviewDays[stage-1]
		stage++
	}
	return p.one(ctx, `UPDATE reviews SET stage = $3, due_on = $4 WHERE owner = $1 AND id = $2`, r.ID, stage, p.day().AddDate(0, 0, wait))
}

// ---- La cola, desde dentro de una transacción ----

const (
	jobDoors = "doors"
	jobPath  = "path"
	jobWrite = "write"
)

// enqueue apunta un trabajo y lo dice en lo que se va a hacer. Si había uno que no salió, o que se
// aparcó, es ese otra vez, con sus intentos y con las fases que se le guardaron (work): ya están pagadas.
func (p person) enqueue(ctx context.Context, kind string, burrowID, stepID int64) error {
	null := func(id int64) *int64 {
		if id == 0 {
			return nil
		}
		return &id
	}
	b, s := null(burrowID), null(stepID)
	if _, err := p.tx.Exec(ctx, `UPDATE jobs SET state = 'queued', attempts = 0, run = NULL, run_at = $5, created_at = $5
		WHERE owner = $1 AND kind = $2 AND state = 'failed' AND burrow_id IS NOT DISTINCT FROM $3 AND step_id IS NOT DISTINCT FROM $4`, p.owner, kind, b, s, p.now); err != nil {
		return err
	}
	if _, err := p.tx.Exec(ctx, `INSERT INTO jobs (owner, kind, burrow_id, step_id, run_at, created_at) VALUES ($1, $2, $3, $4, $5, $5) ON CONFLICT DO NOTHING`, p.owner, kind, b, s, p.now); err != nil {
		return err
	}
	return p.mark(ctx, job{Kind: kind, BurrowID: b, StepID: s}, workQueued)
}

// mark dice cómo va un trabajo en la fila de lo que hace, que es donde lo ve la persona.
func (p person) mark(ctx context.Context, j job, work string) error {
	switch j.Kind {
	case jobPath:
		return p.setPath(ctx, *j.BurrowID, work)
	case jobWrite:
		return p.setStep(ctx, *j.StepID, work)
	}
	return p.touch(ctx)
}

// park aparta un trabajo de una madriguera que se ha dejado: a la vuelta se pide otra vez (enqueue),
// con las fases que ya se habían pagado. Su fila queda como si no se hubiera pedido.
func (p person) park(ctx context.Context, j job) error {
	if err := p.one(ctx, `UPDATE jobs SET state = 'failed', run = NULL, started_at = NULL, run_at = $3 WHERE owner = $1 AND id = $2`, j.ID, p.now); err != nil {
		return err
	}
	return p.mark(ctx, j, workNone)
}

// dropJobs quita los trabajos que cumplen where y deja lo suyo como si no se hubieran pedido. Da
// sus ids, para cortar el que se esté haciendo (queue.cut) cuando ya esté guardado.
func (p person) dropJobs(ctx context.Context, where string, args ...any) (ids []int64, err error) {
	jobs, err := p.jobs(ctx, where, args...)
	if err != nil {
		return nil, err
	}
	for _, j := range jobs {
		if err := p.one(ctx, `DELETE FROM jobs WHERE owner = $1 AND id = $2`, j.ID); err != nil {
			return nil, err
		}
		if err := p.mark(ctx, j, workNone); err != nil {
			return nil, err
		}
		ids = append(ids, j.ID)
	}
	return ids, nil
}

// doorsWork es cómo va la búsqueda de puertas: none, queued, writing o failed.
func (p person) doorsWork(ctx context.Context) (string, error) {
	jobs, err := p.jobs(ctx, `kind = 'doors'`)
	if err != nil || len(jobs) == 0 {
		return workNone, err
	}
	switch jobs[0].State {
	case "running":
		return workWriting, nil
	case "failed":
		return workFailed, nil
	}
	return workQueued, nil
}

// ---- Lo que pide la persona ----

func (p person) start(ctx context.Context, capCents int64) error {
	if err := p.one(ctx, `UPDATE people SET started_at = coalesce(started_at, $2) WHERE owner = $1`, p.now); err != nil {
		return err
	}
	if err := p.setCap(ctx, capCents); err != nil {
		return err
	}
	return p.seekDoors(ctx)
}

// setCap cambia el tope. Con 0 no se empieza nada más, y lo que se está escribiendo se acaba, que ya
// está casi pagado. El de antes se guarda, para proponerlo al volver. Lo vio cambiado quien tenga un
// rev mayor que etag.
func (p person) setCap(ctx context.Context, cents int64) error {
	if err := validCap(cents); err != nil {
		return err
	}
	return p.one(ctx, `UPDATE people SET cap_cents = $2::bigint, etag = rev, prev_cap_cents = CASE WHEN $2::bigint > 0 THEN $2::bigint ELSE prev_cap_cents END WHERE owner = $1`, cents)
}

const maxCapCents = 100_00

func validCap(cents int64) error {
	if cents < 0 || cents > maxCapCents {
		return ops.Invalid("monthly_cap_cents", "El tope va de 0 a 100 € al mes.")
	}
	if least := leastCap(); cents > 0 && cents < least {
		return ops.Invalid("monthly_cap_cents", "Con menos de "+euros(least)+" al mes no sale ninguna lectura. Para no escribir, pon 0.")
	}
	return nil
}

func (p person) mustHaveStarted(ctx context.Context) error {
	who, err := p.profile(ctx)
	if err == nil && who.Started == nil {
		err = ops.Conflict("Antes tienes que empezar: hasta entonces no se escribe nada.", nil)
	}
	return err
}

func (p person) room(ctx context.Context) error {
	n, err := p.openBurrows(ctx)
	if err == nil && n >= maxOpen {
		err = ops.Conflict("Ya tienes tres madrigueras abiertas. Deja una y podrás seguir con esta.", nil)
	}
	return err
}

// choose abre la madriguera de una puerta. La que se había preparado sola ya tiene la suya.
func (p person) choose(ctx context.Context, d door) (burrowID int64, err error) {
	if err := p.mustHaveStarted(ctx); err != nil {
		return 0, err
	}
	if d.State == stateGone || d.State == stateChosen && d.BurrowID == nil {
		return 0, ops.Conflict("Esa puerta ya no está.", nil) // puede que tampoco quede otra que elegir
	}
	if d.State == stateChosen { // otra vez: si el camino no salió, se prueba de nuevo
		if err := p.again(ctx, *d.BurrowID); err != nil {
			return 0, err
		}
		return *d.BurrowID, nil
	}
	if err := p.room(ctx); err != nil {
		return 0, err
	}
	if d.BurrowID != nil {
		burrowID = *d.BurrowID
		if err := p.one(ctx, `UPDATE burrows SET state = 'open', touched_at = $3 WHERE owner = $1 AND id = $2`, burrowID, p.now); err != nil {
			return 0, err
		}
	} else if burrowID, err = p.addBurrow(ctx, stateOpen, d.Puerta); err != nil {
		return 0, err
	}
	if err := p.one(ctx, `UPDATE doors SET state = 'chosen', burrow_id = $3 WHERE owner = $1 AND id = $2`, d.ID, burrowID); err != nil {
		return 0, err
	}
	if err := p.again(ctx, burrowID); err != nil {
		return 0, err
	}
	if err := p.advance(ctx, burrowID); err != nil {
		return 0, err
	}
	return burrowID, p.seekDoors(ctx)
}

// again prueba otra vez lo que no salió de una madriguera, si es que hay algo.
func (p person) again(ctx context.Context, burrowID int64) error {
	b, err := p.burrow(ctx, burrowID)
	if err != nil || b.State != stateOpen { // elegir otra vez la puerta de una que se dejó no la escribe
		return err
	}
	if b.Path == workFailed {
		return p.enqueue(ctx, jobPath, b.ID, 0)
	}
	path, err := p.stepsOf(ctx, b.ID)
	if err != nil {
		return err
	}
	if slices.ContainsFunc(path, step.waiting) { // con una sin leer no se escribe otra, tampoco la que no salió
		return nil
	}
	for _, s := range path {
		if s.State == workFailed {
			return p.enqueue(ctx, jobWrite, b.ID, s.ID)
		}
	}
	return nil
}

// mayRefresh dice si se pueden pedir otras puertas, y cómo va la búsqueda. Si no se puede, el error es
// un ops.Conflict que cuenta por qué.
func (p person) mayRefresh(ctx context.Context) (work string, err error) {
	if work, err = p.doorsWork(ctx); err != nil {
		return work, err
	}
	who, err := p.profile(ctx)
	if err != nil {
		return work, err
	}
	money, err := p.budget(ctx)
	if err != nil {
		return work, err
	}
	open, err := p.openBurrows(ctx)
	if err != nil {
		return work, err
	}
	var offered bool
	if err := p.tx.QueryRow(ctx, `SELECT EXISTS (SELECT FROM doors WHERE owner = $1 AND state = 'offered')`, p.owner).Scan(&offered); err != nil {
		return work, err
	}
	switch {
	case who.Started == nil:
		return work, p.mustHaveStarted(ctx)
	case !offered && open >= maxOpen: // no se podría abrir ninguna, y la primera se escribe sola
		return work, ops.Conflict("Ya tienes tres madrigueras abiertas. Deja una y se buscan otras puertas.", nil)
	case money.Reached:
		return work, ops.Conflict(money.Why()+" Ahora no se pueden buscar otras puertas.", nil)
	case work != workNone: // o se están buscando, o se prueba otra vez, que no tira nada ni gasta la de hoy
		return work, nil
	case who.Refreshed != nil && !who.Refreshed.Before(p.day()):
		return work, ops.Conflict("Hoy ya has pedido otras puertas. Mañana puedes volver a hacerlo.", nil)
	case !offered:
		return work, nil
	}
	flying, err := p.flying(ctx, 0)
	if err != nil {
		return work, err
	}
	if money.left()*microsPerCent-flying < newDoorCents()*microsPerCent {
		return work, ops.Conflict("Lo que queda este mes, "+euros(money.left())+", no llega para buscar otras puertas y escribir una. Se quedan estas.", nil)
	}
	return work, nil
}

// refresh cambia las puertas por otras tres. Lo que se hubiera preparado de las de antes sin que
// nadie lo eligiera se tira: hay una puerta lista, como mucho. Por eso, si lo que queda no llega para
// buscar, trazar y escribir otra, no se toca nada: se perdería la que ya está pagada a cambio de ninguna.
func (p person) refresh(ctx context.Context) (cut []int64, err error) {
	work, err := p.mayRefresh(ctx)
	if err != nil {
		return nil, err
	}
	switch work {
	case workNone:
	case workFailed:
		return nil, p.enqueue(ctx, jobDoors, 0, 0)
	default:
		return nil, p.touch(ctx) // ya se están buscando
	}
	if cut, err = p.dropJobs(ctx, `burrow_id IN (SELECT id FROM burrows WHERE owner = $1 AND state = 'offered')`); err != nil {
		return nil, err
	}
	for _, sql := range []string{
		`DELETE FROM burrows WHERE owner = $1 AND state = 'offered'`,
		`UPDATE doors SET state = 'gone' WHERE owner = $1 AND state = 'offered'`,
	} {
		if _, err := p.tx.Exec(ctx, sql, p.owner); err != nil {
			return nil, err
		}
	}
	if err := p.one(ctx, `UPDATE people SET refreshed_on = $2 WHERE owner = $1`, p.day()); err != nil {
		return nil, err
	}
	return cut, p.enqueue(ctx, jobDoors, 0, 0)
}

// pause deja una madriguera. Lo que esperaba turno se aparca; lo que ya se está escribiendo se
// acaba, que está casi pagado y estará ahí a la vuelta.
func (p person) pause(ctx context.Context, b burrow) error {
	switch b.State {
	case stateOffered:
		return ops.Conflict("Esa aún no la has abierto.", nil)
	case stateDone:
		return ops.Conflict("Esa ya la has acabado.", nil)
	}
	if err := p.setBurrow(ctx, b.ID, statePaused); err != nil {
		return err
	}
	waiting, err := p.jobs(ctx, `burrow_id = $2 AND state = 'queued'`, b.ID)
	if err != nil {
		return err
	}
	for _, j := range waiting {
		if err := p.park(ctx, j); err != nil {
			return err
		}
	}
	return p.seekDoors(ctx)
}

func (p person) resume(ctx context.Context, b burrow) error {
	switch b.State {
	case stateOffered:
		return ops.Conflict("Esa aún no la has abierto.", nil)
	case stateDone:
		return ops.Conflict("Esa ya la has acabado.", nil)
	case statePaused:
		if err := p.room(ctx); err != nil {
			return err
		}
	}
	if err := p.one(ctx, `UPDATE burrows SET state = 'open', touched_at = $3 WHERE owner = $1 AND id = $2`, b.ID, p.now); err != nil {
		return err
	}
	if err := p.again(ctx, b.ID); err != nil {
		return err
	}
	return p.advance(ctx, b.ID)
}

// readable dice si se puede leer o pedir un paso: su madriguera es de las que ha elegido, y tiene
// lo que hace falta para entenderlo.
func (p person) readable(ctx context.Context, s step) (burrow, error) {
	b, err := p.burrow(ctx, s.BurrowID)
	switch {
	case err != nil:
	case b.State == stateOffered:
		err = ops.Conflict("Elige antes su puerta.", nil)
	case !s.Unlocked:
		err = ops.Conflict("Este paso necesita algo que aún no has leído.", nil)
	}
	return b, err
}

// open empieza a leer un paso, y con eso se encola el siguiente: tarda, y así se puede seguir
// tirando el mismo día. Uno que no está escrito lo pide.
func (p person) open(ctx context.Context, s step) error {
	if s.State == workNone {
		return p.ask(ctx, s)
	}
	if _, err := p.readable(ctx, s); err != nil {
		return err
	}
	if s.State != workReady || s.Opened != nil {
		return nil
	}
	if err := p.one(ctx, `UPDATE steps SET opened_at = $3 WHERE owner = $1 AND id = $2`, s.ID, p.now); err != nil {
		return err
	}
	if err := p.one(ctx, `UPDATE burrows SET touched_at = $3 WHERE owner = $1 AND id = $2`, s.BurrowID, p.now); err != nil {
		return err
	}
	return p.advance(ctx, s.BurrowID)
}

// ask pide que se escriba un paso, o que se pruebe otra vez el que no salió.
func (p person) ask(ctx context.Context, s step) error {
	b, err := p.readable(ctx, s)
	if err != nil {
		return err
	}
	if s.State != workNone && s.State != workFailed {
		return nil // ya está, o ya se está haciendo
	}
	if b.State == statePaused {
		return ops.Conflict("Esa madriguera la has dejado. Vuelve a ella y se escribe.", nil)
	}
	path, err := p.stepsOf(ctx, s.BurrowID)
	if err != nil {
		return err
	}
	for _, other := range path {
		if other.waiting() {
			return ops.Conflict("En esta madriguera ya hay una lectura esperándote. Cuando la abras, se escribe la siguiente.", nil)
		}
	}
	return p.enqueue(ctx, jobWrite, b.ID, s.ID)
}

// end acaba una lectura, con lo que le ha parecido. Una que ya sabía se puede dar por leída sin
// esperar a que esté escrita. Con la misma se puede cambiar de opinión después.
func (p person) end(ctx context.Context, s step, opinion string) (cut []int64, err error) {
	if opinion != "" && opinion != opinionLiked && opinion != opinionLost && opinion != opinionKnown {
		return nil, ops.Invalid("opinion", "«opinion» es liked, lost o known.")
	}
	if _, err := p.readable(ctx, s); err != nil {
		return nil, err
	}
	before := s.Opinion
	if opinion != "" {
		s.Opinion = opinion
		if err := p.saveStepData(ctx, s.ID, s.stepData); err != nil {
			return nil, err
		}
	}
	if s.State == stateRead {
		switch {
		case opinion == "" || opinion == before:
		case opinion == opinionKnown: // de lo que ya sabía no se pregunta
			_, err = p.tx.Exec(ctx, `DELETE FROM reviews WHERE owner = $1 AND step_id = $2 AND done_at IS NULL`, p.owner, s.ID)
		case before == opinionKnown:
			err = p.askLater(ctx, s)
		}
		return nil, err
	}
	if s.State != workReady && opinion != opinionKnown {
		return nil, ops.Conflict("Esa lectura aún no está escrita.", nil)
	}
	if opinion != opinionKnown {
		if err := p.askLater(ctx, s); err != nil {
			return nil, err
		}
	}
	if cut, err = p.dropJobs(ctx, `step_id = $2`, s.ID); err != nil {
		return nil, err
	}
	return cut, p.finish(ctx, s)
}

// remove borra una madriguera con todo lo suyo. De su puerta queda solo el tema del que salió, para no
// volver a sacarlo: la pregunta ni se guarda ni se manda más al modelo, tampoco desde los puentes que
// llevaban a ella.
func (p person) remove(ctx context.Context, b burrow) (cut []int64, err error) {
	if cut, err = p.dropJobs(ctx, `burrow_id = $2`, b.ID); err != nil {
		return nil, err
	}
	doors, err := p.doors(ctx, `d.burrow_id = $2`, b.ID)
	if err != nil {
		return nil, err
	}
	for _, d := range doors {
		sealed, err := p.box.SealJSON(sealDoor, telar.Puerta{Campo: d.Campo, Semilla: d.Semilla})
		if err != nil {
			return nil, err
		}
		if err := p.one(ctx, `UPDATE doors SET state = 'gone', sealed = $3 WHERE owner = $1 AND id = $2`, d.ID, sealed); err != nil {
			return nil, err
		}
	}
	others, err := p.steps(ctx, `s.burrow_id <> $2`, b.ID)
	if err != nil {
		return nil, err
	}
	for _, s := range others {
		if s.Bridge.Burrow != b.UID && !slices.ContainsFunc(doors, func(d door) bool { return d.UID == s.Bridge.Door }) {
			continue
		}
		s.Bridge = bridge{}
		if err := p.saveStepData(ctx, s.ID, s.stepData); err != nil {
			return nil, err
		}
	}
	if err := p.one(ctx, `DELETE FROM burrows WHERE owner = $1 AND id = $2`, b.ID); err != nil {
		return nil, err
	}
	return cut, p.seekDoors(ctx)
}

// pathDone guarda el camino recién trazado y pide su primer paso.
func (p person) pathDone(ctx context.Context, b burrow, c telar.Camino) error {
	b.Name = c.Madriguera
	sealed, err := p.box.SealJSON(sealBurrow, b.burrowData)
	if err != nil {
		return err
	}
	if err := p.one(ctx, `UPDATE burrows SET path = 'ready', sealed = $3 WHERE owner = $1 AND id = $2`, b.ID, sealed); err != nil {
		return err
	}
	for _, s := range c.Pasos {
		if err := p.addStep(ctx, b.ID, s); err != nil {
			return err
		}
	}
	if err := p.unlock(ctx, b.ID); err != nil {
		return err
	}
	return p.advance(ctx, b.ID)
}

// writeDone guarda una lectura.
func (p person) writeDone(ctx context.Context, s step, l telar.Lectura) error {
	sealed, err := p.box.SealJSON(sealReading, l)
	if err != nil {
		return err
	}
	s.Title, s.Minutes = l.Titulo, l.Minutos
	if err := p.saveStepData(ctx, s.ID, s.stepData); err != nil {
		return err
	}
	return p.one(ctx, `UPDATE steps SET state = 'ready', reading = $3, written_at = $4 WHERE owner = $1 AND id = $2`, s.ID, sealed, p.now)
}

// doorsDone guarda las puertas y prepara la primera, si no hay ya otra lista.
func (p person) doorsDone(ctx context.Context, doors []telar.Puerta) error {
	for i, d := range doors {
		id, err := p.addDoor(ctx, d)
		if err != nil {
			return err
		}
		var prepared bool
		if err := p.tx.QueryRow(ctx, `SELECT EXISTS (SELECT FROM burrows WHERE owner = $1 AND state = 'offered')`, p.owner).Scan(&prepared); err != nil {
			return err
		}
		if i > 0 || prepared {
			continue
		}
		b, err := p.addBurrow(ctx, stateOffered, d)
		if err != nil {
			return err
		}
		if err := p.one(ctx, `UPDATE doors SET burrow_id = $3 WHERE owner = $1 AND id = $2`, id, b); err != nil {
			return err
		}
		if err := p.advance(ctx, b); err != nil {
			return err
		}
	}
	return p.touch(ctx)
}

// next es el paso que toca en una madriguera: el primero sin leer que se puede entender, antes el
// que ya está escrito.
func next(path []step) *step {
	if i := nextIn(dtos(path)); i >= 0 {
		return &path[i]
	}
	return nil
}

// nextIn es lo mismo con un camino como sale de las operaciones; -1, ninguno.
func nextIn(path []stepDTO) int {
	if i := slices.IndexFunc(path, func(s stepDTO) bool { return s.State == workReady }); i >= 0 {
		return i
	}
	return slices.IndexFunc(path, func(s stepDTO) bool { return s.State != stateRead && s.State != stateClosed })
}

// lost son los títulos de las últimas lecturas en las que se perdió.
func lost(read []step) (out []string) {
	for _, s := range read {
		if s.Opinion == opinionLost && s.Title != "" {
			out = append(out, s.Title)
		}
	}
	return out[max(0, len(out)-3):]
}

func isToday(t *time.Time, now time.Time) bool { return t != nil && dayOf(*t).Equal(dayOf(now)) }
