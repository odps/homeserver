package entreno

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"homeserver/platform/app"
	"homeserver/platform/fmtes"
	"homeserver/platform/httpx"
	"homeserver/platform/ui"
)

// planImportPage es la página de importar un plan: el formulario o, con Draft, la vista previa.
type planImportPage struct {
	ui.Page
	Text   string
	Target string // uid del plan que cambia
	Plans  []plan
	Draft  *planDraft
	View   *importView
	Names  []string // los ejercicios que se pueden elegir
}

// importView es un borrador para enseñar.
type importView struct {
	Starts   string // «Empieza el lunes 4 de enero»
	Counts   string // «30 ejercicios: 28 exactos y 2 por confirmar»
	Ask      []*planPick
	Effects  []string // qué pasa al guardarlo
	Changes  []string // qué cambia del que ya había
	Phases   []planLineView
	Sessions []planSessionView
}

type planLineView struct{ Weeks, Text string }

type planSessionView struct {
	Name, Days       string
	Optional         bool
	Warmup, Mobility []string
	Items            []planItemView
}

type planItemView struct {
	Name, Written string // Written, si en el plan se llama de otra forma
	State         string
	Goals         []planLineView
	More          []string
}

func (w *web) planImportPage(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	w.renderPlanForm(rw, r, who, planImportPage{})
}

func (w *web) renderPlanForm(rw http.ResponseWriter, r *http.Request, who app.Identity, d planImportPage) {
	var err error
	if d.Plans, err = w.svc.store.plans(r.Context(), who.User); err != nil {
		w.fail(rw, r, "importar plan", err)
		return
	}
	w.renderPlanPage(rw, r, d)
}

func (w *web) renderPlanPage(rw http.ResponseWriter, r *http.Request, d planImportPage) {
	d.Tab, d.Title = "rutinas", "Importar un plan"
	if err := w.Render(rw, r, "importar_plan.html", &d); err != nil {
		w.fail(rw, r, "importar plan", err)
	}
}

// planUpload enseña la vista previa de lo pegado o subido. Todo en memoria.
func (w *web) planUpload(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	r.Body = http.MaxBytesReader(rw, r.Body, 2*maxPlanText+64<<10)
	text, target, err := readPlanUpload(r)
	if err != nil {
		w.renderPlanForm(rw, r, who, planImportPage{Page: ui.Page{Error: err, Field: "texto"}, Text: text, Target: target})
		return
	}
	draft, err := w.svc.draftPlan(r.Context(), who.User, text, planForm{target: target})
	w.renderDraft(rw, r, who, text, target, draft, err)
}

// readPlanUpload lee el formulario. Con un fichero elegido, es él; si no, lo pegado.
func readPlanUpload(r *http.Request) (text, target string, err error) {
	const big = app.Bad("El plan pasa de 256 KB.")
	mr, err := r.MultipartReader()
	if err != nil {
		return "", "", app.Bad("Pega el plan o elige el fichero.")
	}
	for {
		part, err := mr.NextPart()
		if err == io.EOF {
			return text, target, nil
		}
		if err != nil {
			return "", target, big
		}
		b, err := io.ReadAll(io.LimitReader(part, 2*maxPlanText))
		if err != nil {
			return "", target, big
		}
		switch part.FormName() {
		case "plan":
			target = string(b)
		case "texto":
			if text == "" {
				text = string(b)
			}
		case "fichero":
			if len(b) > maxPlanText {
				return "", target, big
			}
			if len(b) > 0 {
				text = string(b)
			}
		}
	}
}

// renderDraft es la vista previa, con lo que le falte; si el texto no se entiende, el formulario.
func (w *web) renderDraft(rw http.ResponseWriter, r *http.Request, who app.Identity, text, target string, draft *planDraft, err error) {
	if err != nil && !app.IsBad(err) {
		w.fail(rw, r, "importar plan", err)
		return
	}
	if draft == nil {
		w.renderPlanForm(rw, r, who, planImportPage{Page: ui.Page{Error: err, Field: "texto"}, Text: text, Target: target})
		return
	}
	d := planImportPage{Page: ui.Page{Error: err, Field: draft.field}, Text: text, Draft: draft, View: w.viewPlan(draft)}
	stays, err := w.svc.stays(r.Context(), who.User, draft, w.now())
	if err != nil {
		w.fail(rw, r, "importar plan", err)
		return
	}
	d.View.Changes = append(d.View.Changes, stays...)
	if draft.was != nil {
		d.Target = draft.was.UID
	}
	if len(d.View.Ask) > 0 {
		for _, g := range append(customGroup(draft.custom), catalogGroups()...) {
			for _, o := range g.Options {
				d.Names = append(d.Names, o.Name)
			}
		}
	}
	w.renderPlanPage(rw, r, d)
}

// planSave lee el texto otra vez, con lo elegido, y lo guarda si no falta nada.
func (w *web) planSave(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	if !httpx.Form(rw, r, 4*maxPlanText) {
		return
	}
	pf := r.PostForm
	text := pf.Get("texto")
	if pf.Get("accion") == "texto" {
		w.renderPlanForm(rw, r, who, planImportPage{Text: text, Target: pf.Get("plan")})
		return
	}
	in := planForm{sent: true, target: pf.Get("plan"), name: pf.Get("nombre"), from: pf.Get("desde"), weeks: pf.Get("semanas"),
		pick: func(id string) (string, string) { return pf.Get("e_" + id), pf.Get("o_" + id) }}
	draft, err := w.svc.importPlan(r.Context(), who.User, text, in)
	if errors.Is(err, errNotFound) {
		err = app.Bad("Ese plan ya no está. Vuelve a mirar qué se guardaría.")
	}
	if err != nil {
		w.renderDraft(rw, r, who, text, in.target, draft, err)
		return
	}
	w.svc.syncAgendaQuiet(r.Context(), who.User)
	httpx.Back(rw, r, "/rutinas", "plan-importado")
}

// ---- Lo que se enseña ----

func spanText(w [2]int, all int) string {
	switch {
	case w[0] == w[1]:
		return fmt.Sprintf("Semana %d", w[0])
	case w == [2]int{1, all}:
		return "Todo el plan"
	case w[1] == w[0]+1:
		return fmt.Sprintf("Semanas %d y %d", w[0], w[1])
	}
	return fmt.Sprintf("Semanas %d a %d", w[0], w[1])
}

func (w *web) viewPlan(d *planDraft) *importView {
	v := &importView{Changes: d.changes(w.now())}
	now := w.now()
	if from, err := time.ParseInLocation(time.DateOnly, d.plan.From, madrid); err == nil {
		switch week := d.plan.week(now); {
		case week == 0:
			v.Starts = "Empieza el " + fmtes.LongDate(from, now)
		case week > d.plan.Weeks:
			v.Starts = "Por sus fechas, acabó: empezaba el " + fmtes.LongDate(from, now)
		default:
			v.Starts = fmt.Sprintf("Empezó el %s: vas por la semana %d", fmtes.LongDate(from, now), week)
			if dayOf(now).Equal(from) {
				v.Starts = "Empieza hoy"
			}
		}
	}
	for _, p := range d.picks {
		if p.State != stateExact {
			v.Ask = append(v.Ask, p)
		}
	}
	v.Counts = fmtes.Plural(len(d.picks), "ejercicio", "ejercicios") + ", reconocido"
	if len(d.picks) != 1 {
		v.Counts += "s"
	}
	if n := len(v.Ask); n > 0 {
		v.Counts = fmt.Sprintf("%s, %d por confirmar", fmtes.Plural(len(d.picks), "ejercicio", "ejercicios"), n)
	}
	switch {
	case d.was != nil && d.was.Active:
		v.Effects = append(v.Effects, fmt.Sprintf("Cambia el plan que sigues, «%s».", d.was.Name))
	case d.was != nil:
		v.Effects = append(v.Effects, fmt.Sprintf("Cambia «%s», que ya tenías, y vuelves a seguirlo.", d.was.Name))
	default:
		v.Effects = append(v.Effects, "Empiezas a seguirlo: lo que toca saldrá de sus sesiones.")
	}
	switch {
	case len(d.lost) > 0:
		v.Effects = append(v.Effects, fmt.Sprintf("Un plan lleva %d sesiones como mucho: ya no %s %s.", maxPlanSessions,
			map[bool]string{true: "toca", false: "tocan"}[len(d.lost) == 1], listText(d.lost)))
	case d.moved:
		next := "hasta entonces no queda ninguna"
		if len(d.soon) > 0 {
			next = strings.Join(d.soon, "; ")
		}
		v.Effects = append(v.Effects, fmt.Sprintf("Hasta la semana %d los ejercicios son los de antes, pero los días y el orden nuevos valen ya: %s.", d.past, next))
	case d.keeps && d.past != d.plan.week(now)-1:
		v.Effects = append(v.Effects, fmt.Sprintf("Hasta la semana %d, se queda como estaba.", d.past))
	case d.keeps:
		v.Effects = append(v.Effects, "Las semanas ya hechas se quedan como estaban.")
	}
	if len(d.held) > 0 {
		v.Effects = append(v.Effects, fmt.Sprintf("Lo que ya has hecho esta semana sigue igual hasta el domingo: %s.", listText(d.held)))
	}
	var still []string // de una revisión anterior, que empezaba más tarde
	until := max(d.past, d.plan.week(now)-1)
	for _, r := range d.left {
		if r.last() > until {
			still = append(still, r.Name)
		}
	}
	if len(still) > 0 {
		v.Effects = append(v.Effects, fmt.Sprintf("Lo que quitaste para más adelante sigue hasta entonces: %s.", listText(still)))
	}
	if a := d.active; a != nil && (d.was == nil || d.was.UID != a.UID) {
		v.Effects = append(v.Effects, fmt.Sprintf("Dejas de seguir «%s». No se borra.", a.Name))
	}
	if d.routines == 1 {
		v.Effects = append(v.Effects, "Tu otra rutina se queda como está.")
	} else if d.routines > 1 {
		v.Effects = append(v.Effects, fmt.Sprintf("Tus otras %d rutinas se quedan como están.", d.routines))
	}
	v.Effects = append(v.Effects, "Lo que has entrenado no se toca, y no se apunta ninguna serie.")
	for _, p := range d.plan.Phases {
		v.Phases = append(v.Phases, planLineView{spanText(p.Weeks, 0), p.Name})
	}
	var days []int // los que usa el plan
	free := false  // alguna no dice el suyo
	for i, r := range d.sessions {
		switch days = append(days, r.Days...); {
		case len(r.Days) > 0:
		case r.Optional:
			v.Effects = append(v.Effects, fmt.Sprintf("«%s» es opcional y no tiene día: no te saldrá sola, ábrela tú.", r.Name))
		case d.plan.Order == orderDays:
			v.Effects = append(v.Effects, fmt.Sprintf("«%s» no tiene día y el plan va por días: no te saldrá sola, ábrela tú.", r.Name))
		default:
			free = true
		}
		x := planSessionView{Name: r.Name, Days: daysText(r.Days), Optional: r.Optional, Mobility: stepTexts(r.Mobility)}
		if r.Warmup != nil {
			x.Warmup = stepTexts(*r.Warmup)
		}
		for j, it := range r.Items {
			if len(it.Goals) > 0 {
				x.Items = append(x.Items, d.viewItem(i, j, it))
			}
		}
		v.Sessions = append(v.Sessions, x)
	}
	if d.file.plan.Order != "" && d.file.plan.Order != d.plan.Order {
		v.Effects = append(v.Effects, "El plan va por días, pero ninguna sesión dice el suyo: van una detrás de otra.")
	}
	if free && len(days) > 0 {
		slices.Sort(days)
		v.Effects = append(v.Effects, fmt.Sprintf("Hay sesiones sin día: el plan solo toca los que dicen las demás, %s.", daysText(slices.Compact(days))))
	}
	return v
}

func stepTexts(lines []warmLine) (out []string) {
	for _, l := range lines {
		out = append(out, warmStep{Name: l.Name, Amount: l.Amount}.text())
	}
	return out
}

func (d *planDraft) viewItem(i, j int, it routineItem) planItemView {
	p, hand := d.of[i][j], d.file.sessions[i].items[j].hand
	v := planItemView{Name: p.appName(d.custom), State: p.State}
	if fold(v.Name) != fold(p.Name) {
		v.Written = p.Name
	}
	kind := p.kind
	if kind == "" {
		kind = d.names.kind(it.Key)
	}
	kilos := false
	for _, g := range it.Goals {
		kilos = kilos || g.Kg != nil && *g.Kg > 0
		v.Goals = append(v.Goals, planLineView{spanText(g.Weeks, d.plan.Weeks), goalText(g, kind, it.EachSide, hand == loadHand)})
	}
	v.More = append(v.More, "descanso "+restText(it.RestSec))
	var with []string
	for k, other := range d.sessions[i].Items {
		if k != j && it.Group != "" && other.Group == it.Group {
			with = append(with, d.of[i][k].appName(d.custom))
		}
	}
	if len(with) > 0 {
		v.More = append(v.More, "alternando con "+strings.Join(with, ", "))
	}
	if it.Note != "" {
		v.More = append(v.More, it.Note)
	}
	if e, ok := lookup(it.Key); ok && kilos && hand != "" && e.PerSide != (hand == loadHand) {
		v.More = append(v.More, map[bool]string{true: "ojo: la app cuenta estos kilos por lado", false: "ojo: la app cuenta estos kilos como el total"}[e.PerSide])
	}
	return v
}

// changes dice qué cambia del plan que ya había.
func (d *planDraft) changes(now time.Time) (out []string) {
	was := d.was
	if was == nil {
		return nil
	}
	day := func(s string) string {
		t, err := time.Parse(time.DateOnly, s)
		if err != nil {
			return s
		}
		return fmtes.LongDate(t, now)
	}
	p := d.plan
	if p.Name != was.Name {
		out = append(out, fmt.Sprintf("Se llama «%s».", p.Name))
	}
	if p.From != was.From {
		out = append(out, fmt.Sprintf("Empieza el %s, y no el %s.", day(p.From), day(was.From)))
	}
	if p.Weeks != was.Weeks {
		out = append(out, fmt.Sprintf("Dura %d semanas, y no %d.", p.Weeks, was.Weeks))
	}
	if p.Order != was.Order {
		out = append(out, map[string]string{orderSequence: "Las sesiones van una detrás de otra.", orderDays: "Las sesiones van por el día de la semana."}[p.Order])
	}
	if !slices.Equal(p.Phases, was.Phases) {
		out = append(out, "Cambian las fases.")
	}
	var names []string
	last, moved := -1, false
	for i, r := range d.sessions {
		names = append(names, r.Name)
		n := slices.IndexFunc(d.before, func(b routine) bool { return b.Slot == r.Slot })
		if n < 0 || d.before[n].Left {
			out = append(out, fmt.Sprintf("Sesión nueva: %s.", r.Name))
			continue
		}
		moved, last = moved || n < last, n
		if parts := d.sessionChanges(i, d.before[n]); len(parts) > 0 {
			out = append(out, d.before[n].Name+": "+strings.Join(parts, "; ")+".")
		}
	}
	for _, b := range d.before {
		if !b.Left && !hasSlot(d.sessions, b.Slot) {
			out = append(out, fmt.Sprintf("Se quita la sesión %s.", b.Name))
		}
	}
	if moved {
		out = append(out, fmt.Sprintf("Cambia el orden de las sesiones: %s.", strings.Join(names, ", ")))
	}
	return out
}

// stays dice qué ejercicios siguen con lo que la persona ya levanta, porque los kilos que les pone
// el plan se quedan cortos y no son una bajada (routineItem.eases).
func (s *service) stays(ctx context.Context, owner string, d *planDraft, now time.Time) (out []string, err error) {
	week := d.plan.week(now)
	if d.was == nil || d.was.From != d.plan.From || week < 1 || week > d.plan.Weeks {
		return nil, nil // se empieza con los del plan
	}
	p, old, seen := d.plan, *d.was, keySet{}
	p.sessions, old.sessions = d.withLeft(d.whole(nil)), d.before
	for _, r := range d.sessions {
		n := slices.IndexFunc(d.before, func(b routine) bool { return b.Slot == r.Slot })
		if n < 0 {
			continue
		}
		was := d.before[n].on(old.turn(now))
		var pasts map[string][]done
		for _, it := range r.Items {
			k := slices.IndexFunc(was.Items, func(b routineItem) bool { return b.Key == it.Key })
			if k < 0 || seen[it.Key] {
				continue
			}
			g := newLoad(it, was.Items[k], week, p.Weeks)
			if g == nil {
				continue
			}
			if pasts == nil {
				if pasts, err = s.pasts(ctx, owner, was, dayOf(now)); err != nil {
					return nil, err
				}
			}
			_, within := p.turn(now).since(it, pasts[it.Key])
			if len(within) == 0 || within[0].other {
				continue
			}
			e, _ := lookup(it.Key)
			kg := topKg(within[0].Entry)
			if !e.tougher(kg, *g.Kg) || it.eases(g, e, p.week(within[0].Day)) {
				continue
			}
			seen[it.Key] = true
			help := ""
			if e.Assisted {
				help = " de ayuda"
			}
			out = append(out, fmt.Sprintf("%s: llevas %s kg%s y el plan pone %s; sigues con %[2]s.", exerciseName(it.Key, "", d.custom), trimNum(kg), help, trimNum(*g.Kg)))
		}
	}
	return out, nil
}

// newLoad es el primer tramo, desde esa semana, que pone otros kilos que antes.
func newLoad(it, was routineItem, week, weeks int) *goal {
	for ; week <= weeks; week++ {
		g, b := it.goalAt(week), was.goalAt(week)
		if g != nil && g.Kg != nil && (b == nil || b.Kg == nil || *b.Kg != *g.Kg) {
			return g
		}
	}
	return nil
}

func (d *planDraft) sessionChanges(i int, was routine) (parts []string) {
	r := d.sessions[i]
	same := func(a, b routineItem) bool { return sameItem(a.plain(d.was.Weeks), b.plain(d.was.Weeks)) }
	var in, changed, gone []string
	last, moved := -1, false
	for j, it := range r.Items {
		if len(it.Goals) == 0 { // no llega a entrar
			continue
		}
		n := slices.IndexFunc(was.Items, func(b routineItem) bool { return b.Key == it.Key })
		name := d.of[i][j].appName(d.custom)
		if n < 0 {
			in = append(in, name)
			continue
		}
		if !same(it, was.Items[n]) {
			changed = append(changed, name)
		}
		moved, last = moved || n < last, n
	}
	for n, b := range was.Items {
		isIt := func(it routineItem) bool { return b.Key == it.Key && len(it.Goals) > 0 }
		switch {
		case slices.ContainsFunc(d.kept[i], func(it routineItem) bool { return same(it, b) }): // ya había salido
		case !slices.ContainsFunc(r.Items, isIt), slices.ContainsFunc(was.Items[:n], isIt): // o estaba repetido
			gone = append(gone, exerciseName(b.Key, "", d.custom))
		}
	}
	for _, x := range []struct {
		what  string
		names []string
	}{{"entra ", in}, {"sale ", gone}, {"cambia ", changed}} {
		if len(x.names) > 0 {
			parts = append(parts, x.what+strings.Join(x.names, ", "))
		}
	}
	if moved {
		parts = append(parts, "cambia el orden de los ejercicios")
	}
	if r.Name != was.Name {
		parts = append(parts, "se llama "+r.Name)
	}
	if !slices.Equal(r.Days, was.Days) || r.Optional != was.Optional {
		parts = append(parts, "cambian sus días")
	}
	if !slices.Equal(r.Mobility, was.Mobility) || r.Warmup != nil && (was.Warmup == nil || !slices.Equal(*r.Warmup, *was.Warmup)) {
		parts = append(parts, "cambian el calentamiento o la movilidad")
	}
	return parts
}
