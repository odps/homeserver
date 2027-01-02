package entreno

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"homeserver/platform/app"
	"homeserver/platform/httpx"
)

// Los planes en la página de Rutinas: el que se sigue, con sus sesiones y lo que cambia la semana
// que viene, y los dejados.

// planView es un plan para enseñar.
type planView struct {
	UID, Name string
	Active    bool
	Line      string // «Semana 3 de 12 · Acumulación»
	Sessions  []routineView
	Next      string       // «La semana que viene cambia: Intensificación»
	Changes   []planChange // y qué
	Deleting  bool         // ha pulsado «Borrar…»
}

// listCtx son unas rutinas y su página, para la plantilla que las pinta.
type listCtx struct {
	List []routineView
	P    *pageData
}

// planCtx es un plan y su página.
type planCtx struct {
	Plan planView
	P    *pageData
}

// planChange es lo que cambia en una sesión.
type planChange struct {
	Session string
	Lines   []routineLine
}

// fillPlans reparte las rutinas entre los planes y las demás.
func (w *web) fillPlans(ctx context.Context, owner string, d *pageData, deleting string) error {
	now := w.now()
	pr, err := w.svc.program(ctx, owner, now)
	if err != nil {
		return err
	}
	plans, err := w.svc.store.plans(ctx, owner)
	if err != nil {
		return err
	}
	custom, err := w.svc.store.customNames(ctx, owner)
	if err != nil {
		return err
	}
	var today due
	if pr.turn != nil {
		if today, err = w.svc.planDue(ctx, owner, pr, now); err != nil {
			return err
		}
	}
	views := make([]planView, len(plans))
	at := map[string]int{}
	for i, p := range plans {
		views[i], at[p.UID] = planView{UID: p.UID, Name: p.Name, Active: p.Active, Line: p.turn(now).text(now), Deleting: p.UID == deleting}, i
	}
	for _, r := range pr.all() {
		if r.gone() {
			continue
		}
		v := viewRoutine(r, custom)
		v.Agenda = v.Agenda && pr.turn == nil
		i, ok := at[r.Plan]
		if !ok {
			d.Routines = append(d.Routines, v)
			continue
		}
		v.Optional, v.Agenda = r.Optional, false
		if x := today.days[0]; x != nil && x.ID == r.ID {
			v.Due = "Toca"
			if l := pr.turn.label(today); l != "" {
				v.Due = l
			}
		}
		views[i].Sessions = append(views[i].Sessions, v)
	}
	for i, p := range plans {
		if !p.Active {
			d.Plans = append(d.Plans, views[i])
			continue
		}
		v := views[i]
		if t := p.turn(now); t.state == planRunning {
			v.Next, v.Changes = nextWeek(t, pr.mine, custom)
		}
		d.Plan = &v
	}
	return nil
}

// nextWeek es lo que cambia de una semana a la siguiente.
func nextWeek(t turn, list []routine, custom map[string]string) (string, []planChange) {
	next := t.plan.turn(t.start(t.week + 1))
	var out []planChange
	light := false // esta semana es de descarga
	for _, r := range list {
		now, then := r.on(t).Items, r.on(next).Items
		light = light || slices.ContainsFunc(now, func(it routineItem) bool { return it.goal != nil && it.goal.LoadPct > 0 })
		c := planChange{Session: r.Name}
		for _, it := range then {
			i := slices.IndexFunc(now, func(o routineItem) bool { return o.Key == it.Key })
			l := routineLine{Name: exerciseName(it.Key, "", custom), Text: aimText(it), Note: "nuevo"}
			if i >= 0 {
				l.Note = "(ahora " + aimText(now[i]) + ")"
				now = slices.Delete(slices.Clone(now), i, i+1)
			}
			if l.Note != "(ahora "+l.Text+")" {
				c.Lines = append(c.Lines, l)
			}
		}
		for _, it := range now {
			c.Lines = append(c.Lines, routineLine{Name: exerciseName(it.Key, "", custom), Text: "no toca"})
		}
		if len(c.Lines) > 0 {
			out = append(out, c)
		}
	}
	if next.state == planDone {
		back := "vuelve lo último de cada sesión"
		if light {
			back = "vuelve lo de antes de la descarga"
		} else if len(out) == 0 {
			back = "queda como esta semana"
		}
		return "La semana que viene el plan se ha acabado: si sigues, " + back + ".", nil
	}
	switch f := next.phase(next.week); {
	case len(out) == 0:
		return "La semana que viene, lo mismo.", nil
	case f != "" && f != t.phase(t.week):
		return "La semana que viene cambia: " + f, out
	}
	return "Qué cambia la semana que viene", out
}

// planPost es «Seguir este plan», «Dejar el plan» o «Borrar el plan».
func (w *web) planPost(do func(ctx context.Context, owner, uid string) error, flash string) http.HandlerFunc {
	return w.User(func(rw http.ResponseWriter, r *http.Request, who app.Identity) {
		err := do(r.Context(), who.User, r.PathValue("uid"))
		if errors.Is(err, errNotFound) {
			w.NotFound(rw, r)
			return
		}
		if err != nil {
			w.fail(rw, r, "plan", err)
			return
		}
		w.svc.syncAgendaQuiet(r.Context(), who.User)
		httpx.Back(rw, r, "/rutinas", flash)
	})
}

func (w *web) planRoutes() {
	s := w.svc.store
	w.HandleFunc("POST /plan/{uid}/seguir", w.planPost(func(ctx context.Context, owner, uid string) error {
		return s.setPlanActive(ctx, owner, uid, true)
	}, "plan-seguido"))
	w.HandleFunc("POST /plan/{uid}/dejar", w.planPost(func(ctx context.Context, owner, uid string) error {
		return s.setPlanActive(ctx, owner, uid, false)
	}, "plan-dejado"))
	w.HandleFunc("POST /plan/{uid}/borrar", w.planPost(s.deletePlan, "plan-borrado"))
}

// weeksText es «Semana 12», «Semanas 1 y 2» o «Semanas 3 a 7».
func weeksText(w [2]int) string {
	switch w[1] - w[0] {
	case 0:
		return fmt.Sprintf("Semana %d", w[0])
	case 1:
		return fmt.Sprintf("Semanas %d y %d", w[0], w[1])
	}
	return fmt.Sprintf("Semanas %d a %d", w[0], w[1])
}

// ---- El formulario de una sesión ----

// formTurn es en qué semana está una rutina para su formulario; nil, no es de un plan.
func (w *web) formTurn(ctx context.Context, owner string, r routine) (*turn, error) {
	if r.Plan == "" {
		return nil, nil
	}
	plans, err := w.svc.store.plans(ctx, owner)
	for _, p := range plans {
		if p.UID == r.Plan {
			t := p.turn(w.now())
			return &t, err
		}
	}
	return nil, err
}

// at es el mismo plan en la semana que enseñaba un formulario: entre verlo y guardarlo puede
// haber cambiado.
func (t turn) at(week string) turn {
	if n, err := strconv.Atoi(week); err == nil && n >= 1 && n <= t.Weeks+1 {
		t.week = n
		if t.state = planRunning; n > t.Weeks {
			t.state = planDone
		}
	}
	return t
}

// fillGoal pone en una fila el objetivo de la semana, si el ejercicio los lleva.
func (row *itemRow) fillGoal(x routine, it routineItem) {
	num := func(p *int) string {
		if p == nil {
			return ""
		}
		return strconv.Itoa(*p)
	}
	if it.NoRIR {
		row.RIR = ""
	}
	if it.EachSide {
		row.Tags = append(row.Tags, "por lado")
	}
	if it.Group != "" {
		row.Tags = append(row.Tags, "en pareja")
	}
	if x.turn == nil || len(it.Goals) == 0 {
		return
	}
	row.Goal = true
	g := x.goalIn(it, *x.turn)
	if row.Off = g == nil; row.Off {
		var when []string
		for _, g := range it.Goals {
			when = append(when, weeksText(g.Weeks))
		}
		row.Weeks = "Esta semana no toca · " + listText(when)
		return
	}
	row.Weeks, row.Pct = weeksText(g.Weeks), g.LoadPct
	row.Sets, row.Min, row.Max, row.RIR = strconv.Itoa(g.Sets), strconv.Itoa(g.Min), strconv.Itoa(g.Max), num(g.RIR)
	if g.Kg != nil {
		row.Kg = trimNum(*g.Kg)
	}
}

// readGoal pasa a un objetivo los números de su fila; num los lee y bad dice cuál no vale.
func (row itemRow) readGoal(g *goal, num func(field, s string, def int) int, bad func(field string)) {
	g.Sets, g.Min, g.Max = num("s", row.Sets, g.Sets), num("mn", row.Min, g.Min), num("mx", row.Max, g.Max)
	if g.Max < g.Min {
		g.Min, g.Max = g.Max, g.Min
	}
	if g.RIR = nil; row.RIR != "" {
		g.RIR = new(num("r", row.RIR, 0))
	}
	switch {
	case g.Sets < 1 || g.Sets > 10:
		bad("s")
	case g.Min < 1 || g.Max > 600:
		bad("mn")
	case g.RIR != nil && *g.RIR > 5:
		bad("r")
	}
	if g.LoadPct > 0 { // no se enseñan
		return
	}
	if g.Kg = nil; row.Kg != "" {
		kg, err := strconv.ParseFloat(strings.ReplaceAll(row.Kg, ",", "."), 64)
		if err != nil || badNum(kg, 1000) {
			bad("kg")
		}
		g.Kg = new(math.Round(kg*100) / 100)
	}
}

// takeItem saca de left el ejercicio que había en una fila, con sus tramos y lo demás que el
// formulario no enseña.
func takeItem(left *[]routineItem, key string) (routineItem, bool) {
	i := slices.IndexFunc(*left, func(it routineItem) bool { return it.Key == key })
	if key == "" || i < 0 {
		return routineItem{}, false
	}
	it := (*left)[i]
	it.Goals = slices.Clone(it.Goals)
	*left = slices.Delete(slices.Clone(*left), i, i+1)
	return it, true
}
