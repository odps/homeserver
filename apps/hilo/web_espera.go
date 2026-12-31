package hilo

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"

	"homeserver/platform/hora"
	"homeserver/platform/ui"
)

// Esperar es lo que más se hace en Hilo: una lectura tarda minutos. Aquí está para cuándo se dice
// que estará, y cómo se entera la página.

// waitView es cómo va algo que se ha pedido. Las horas van como «17:42»; vacías, no se saben.
type waitView struct {
	Writing bool   // ya se ha cogido; si no, está en la cola
	Since   string // cuándo se pidió
	Ready   string // para cuándo estará, poco más o menos
	Late    bool   // debería estar ya
	Retry   string // no salió, y se repite a esta hora
	Capped  bool   // está parado: lo que queda del tope no llega
	Short   bool   // un camino para el que queda, pero no para su primera lectura
}

// waiting es un trabajo que se está haciendo o que espera.
type waiting struct {
	ID         int64
	State      string
	Asked, Due time.Time // cuándo se pidió y cuándo le toca, como pronto
	Affordable bool
	Left       int64 // lo que le queda a su dueño este mes, en micros
}

// waitFor es cómo va la búsqueda de puertas, el trabajo de una madriguera (su camino) o el de un
// paso (su lectura). work es lo que dice su fila.
func (p person) waitFor(ctx context.Context, kind string, id int64, work string) (waitView, error) {
	rows, _ := p.tx.Query(ctx, `SELECT j.id, j.state, j.created_at, j.run_at,`+affordable+`, p.cap_cents * 10000 - coalesce(m.micros, 0)`+withMoney+`
		WHERE j.owner = $4 AND j.kind = $5 AND j.state <> 'failed' AND coalesce(j.step_id, j.burrow_id, 0) = $6`, prices(p.now, p.owner, kind, id)...)
	found, err := pgx.CollectRows(rows, pgx.RowToStructByPos[waiting])
	if err != nil || len(found) == 0 {
		return waitView{Writing: work == workWriting}, err
	}
	j := found[0]
	line, err := p.line(ctx)
	if err != nil {
		return waitView{}, err
	}
	v := waitOf(j, p.now, readyIn(line, j.ID))
	if kind == jobPath && !v.Capped {
		need := measured[jobWrite].Cents
		if !v.Writing {
			need += measured[jobPath].Cents
		}
		if v.Short = j.Left < need*microsPerCent; v.Short { // la hora es la de la lectura
			v.Ready, v.Late = "", false
		}
	}
	return v, nil
}

// waitOf lo dice con horas. left es cuánto falta, según la cola.
func waitOf(j waiting, now time.Time, left time.Duration) waitView {
	clock := func(t time.Time) string { return t.In(hora.Madrid).Format("15:04") }
	v := waitView{Writing: j.State == "running"}
	switch {
	case !v.Writing && !j.Affordable:
		v.Capped = true
		return v
	case !v.Writing && j.Due.After(now): // solo espera a su hora lo que ya ha fallado
		v.Retry = clock(j.Due)
		return v
	}
	ready := now.Add(left + 5*time.Minute - 1).Truncate(5 * time.Minute) // «hacia las 18:00», no las 17:57
	if v.Late = !ready.After(now); !v.Late {
		v.Ready = clock(ready)
	}
	if dayOf(j.Asked).Equal(dayOf(now)) {
		v.Since = clock(j.Asked)
	}
	return v
}

// canRetry dice si queda con qué probar otra vez algo que no ha salido: a una lectura a medias le falta
// menos.
func (p person) canRetry(ctx context.Context, kind string, id int64) (ok bool, err error) {
	err = p.tx.QueryRow(ctx, `SELECT`+affordable+withMoney+` WHERE j.owner = $4 AND j.kind = $5 AND coalesce(j.step_id, j.burrow_id) = $6`,
		prices(p.now, p.owner, kind, id)...).Scan(&ok)
	if errors.Is(err, pgx.ErrNoRows) { // sin su trabajo se pide como nuevo, y ya se verá
		return true, nil
	}
	return ok, err
}

// waitBurrow es cómo va lo siguiente de una madriguera, o nil si no se está preparando nada.
func (p person) waitBurrow(ctx context.Context, b burrow) (*waitView, error) {
	kind, id, work := jobPath, b.ID, b.Path
	if !working(b.Path) {
		path, err := p.stepsOf(ctx, b.ID)
		s := next(path)
		if err != nil || s == nil || !working(s.State) {
			return nil, err
		}
		kind, id, work = jobWrite, s.ID, s.State
	}
	v, err := p.waitFor(ctx, kind, id, work)
	return &v, err
}

// ---- Cómo se entera la página ----

// Cada cuánto se mira solo si ya está lo que se espera: una lectura tarda minutos; un camino o
// unas puertas, menos.
const (
	refreshWrite = 60
	refreshSoon  = 20
)

// watch es lo que dice una página que espera algo: que se mira sola, y cómo pararlo, o dónde mirar.
type watch struct {
	Here string
	Page *ui.Page
}

// watch prepara una página que espera algo. Solo se recarga sola si en ella no hay nada más que
// hacer (idle): al recargarse se pierde el foco, y quien va con teclado o de oído empieza de cero.
// Tampoco tras un formulario: su dirección no es la de una página, y con ?ok= se repetiría el aviso.
func (w *web) watch(r *http.Request, p *ui.Page, here string, seconds int, idle bool) *watch {
	q := r.URL.Query()
	if idle && r.Method == http.MethodGet && !q.Has("ok") && !q.Has("quieta") {
		p.Refresh = seconds
	}
	return &watch{here, p}
}
