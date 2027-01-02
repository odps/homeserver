package entreno

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"homeserver/platform/app"
	"homeserver/platform/fmtes"
	"homeserver/platform/textx"
)

// Del plan leído a lo que se guardaría: qué ejercicio de la app es cada uno, lo que no dice y qué
// plan cambia. Se enseña antes (importar_plan_web.go) y nunca apunta series. El servidor no se
// queda con nada entre una cosa y otra: el texto vuelve en el formulario y se lee de nuevo.

const (
	stateExact   = "exacto"
	stateLikely  = "parecido"
	stateUnknown = "desconocido"

	pickNew   = "nuevo" // crear un ejercicio propio
	pickOther = "otro"  // el que se escriba
	newKey    = "u0"    // un propio que aún no existe

	pastedID   = "pegado-" // el id de un plan que no trae el suyo: pegarlo otra vez no lo repite
	usualWeeks = 12
)

// planPick es un ejercicio del fichero y cuál es en la app.
type planPick struct {
	ID, Name string
	State    string
	Why      string   // por qué hay que confirmarlo, si no salta a la vista
	Options  []option // los que pueden ser
	New      string   // cómo se llamaría al crearlo; vacío, no se puede
	Sel      string   // una clave de Options, pickNew o pickOther
	Other    string   // lo escrito en «otro»

	kind     string // reps, time o distance; vacío si no lo dice
	key      string // el elegido; newKey, si hay que crearlo
	remember bool   // el nombre no es el de ningún otro: se recuerda
}

// planForm es lo que manda la persona además del texto.
type planForm struct {
	target            string // uid del plan que cambia; vacío, uno nuevo
	sent              bool   // ya ha visto la vista previa: cuenta lo de abajo
	name, from, weeks string // solo si el plan no lo dice
	pick              func(id string) (sel, other string)
}

// planDraft es lo que se guardaría.
type planDraft struct {
	file                       planFile
	plan                       plan
	was, active                *plan // el que cambia y el que se sigue ahora
	before                     []routine
	routines                   int // las que no son de ningún plan
	sessions                   []routine
	picks                      []*planPick
	kept                       [][]routineItem // de cada sesión, los que salen: se quedan con sus semanas ya hechas
	left                       []routine       // las que ya no vienen: siguen en las semanas que se quedan
	lost                       []string        // y las que no caben y tocaban todavía
	past                       int             // las semanas del plan que cambia que se quedan: las hechas y las de antes de la primera del fichero
	week                       int             // la de ahora en él, si va por alguna
	done                       map[string]bool // las sesiones ya hechas en ella, por Slot: también se queda
	loose                      keySet          // y los ejercicios hechos sueltos
	held                       []string        // de lo ya hecho, lo que el fichero cambiaba esta semana
	keeps                      bool            // y en alguna pedía algo
	moved                      bool            // pero en ellas no toca lo mismo que antes: los días y el orden valen desde que se guarda
	soon                       []string        // y entonces, lo que toca: «el lunes, Torso»
	of                         [][]*planPick   // de quién es cada ejercicio de sessions
	AskName, AskFrom, AskWeeks bool            // lo que el plan no dice
	field                      string          // el campo que está mal
	custom                     map[string]string
	names                      *matcher
}

func (d *planDraft) Name() string      { return d.plan.Name }
func (d *planDraft) From() string      { return d.plan.From }
func (d *planDraft) Weeks() int        { return d.plan.Weeks }
func (d *planDraft) Short() bool       { return d.file.short }
func (d *planDraft) Skipped() []string { return d.file.skipped }

// draftPlan lee un plan y dice qué se guardaría, sin guardar nada. Con un error de lo elegido da
// también el borrador; sin borrador, es el texto lo que está mal.
func (s *service) draftPlan(ctx context.Context, owner, text string, in planForm) (*planDraft, error) {
	f, err := readPlan(text)
	if err != nil {
		return nil, err
	}
	d := &planDraft{file: f, plan: f.plan}
	plans, err := s.store.plans(ctx, owner)
	if err != nil {
		return nil, err
	}
	all, err := s.store.routines(ctx, owner)
	if err != nil {
		return nil, err
	}
	if d.custom, err = s.store.customNames(ctx, owner); err != nil {
		return nil, err
	}
	if d.names, err = s.store.matcherFor(ctx, owner); err != nil {
		return nil, err
	}
	if d.plan.ID == "" {
		sum := sha256.Sum256([]byte(strings.Join(strings.Fields(text), " ")))
		d.plan.ID = pastedID + hex.EncodeToString(sum[:8])
	}
	// El id del fichero manda; si no trae, lo elegido; y si no, puede ser el mismo texto.
	for _, same := range []func(p plan) bool{
		func(p plan) bool { return f.plan.ID != "" && p.ID == f.plan.ID },
		func(p plan) bool { return p.UID == in.target },
		func(p plan) bool { return in.target == "" && p.ID == d.plan.ID },
	} {
		if i := slices.IndexFunc(plans, same); i >= 0 {
			d.was = &plans[i]
			break
		}
	}
	if d.was == nil && in.target != "" {
		return nil, app.Bad("Ese plan ya no está. Di otra vez qué hacer con este.")
	}
	if i := slices.IndexFunc(plans, func(p plan) bool { return p.Active }); i >= 0 {
		d.active = &plans[i]
	}
	for _, r := range all {
		switch {
		case r.Plan == "":
			d.routines++
		case d.was != nil && r.Plan == d.was.UID:
			d.before = append(d.before, r)
		}
	}
	if d.was != nil {
		if err := s.doneThisWeek(ctx, owner, d, s.now()); err != nil {
			return nil, err
		}
	}
	bad := d.fill(in, s.now())
	if err := s.foresee(ctx, owner, d, s.now()); err != nil {
		return nil, err
	}
	return d, bad
}

// doneThisWeek apunta qué se ha hecho ya esta semana del plan que cambia.
func (s *service) doneThisWeek(ctx context.Context, owner string, d *planDraft, now time.Time) error {
	p, list := *d.was, d.before
	week := p.week(now)
	if week < 1 || week > p.Weeks {
		return nil
	}
	days, err := s.store.trainedDays(ctx, owner, list, p.start(1), dayOf(now))
	if err != nil {
		return err
	}
	d.week, d.done, d.loose = week, map[string]bool{}, keySet{}
	keysOn, pc := p.keysOn(list), p.pace()
	for _, x := range days {
		keys := keysOn(x.day)
		did := pc.trained(list, keys, x.keys, x.day)
		if p.week(x.day) != week {
			continue
		}
		for i := range did {
			d.done[list[i].Slot] = true
			maps.DeleteFunc(x.keys, func(k string, _ bool) bool { return keys[i][k] })
		}
		maps.Copy(d.loose, x.keys)
	}
	return nil
}

// foresee mira si hasta que empieza el fichero sigue tocando lo mismo: reparte esos días con lo de
// antes y con lo nuevo.
func (s *service) foresee(ctx context.Context, owner string, d *planDraft, now time.Time) error {
	if !d.keeps || d.past < d.plan.week(now) {
		return nil
	}
	if from := d.plan.start(1); now.Before(from) {
		now = from
	}
	today := dayOf(now)
	slots := func(p plan, list []routine) (slots, names []string, err error) {
		t := p.turn(now)
		days, free, err := s.spread(ctx, owner, program{turn: &t, mine: list}, now, fmtes.DaysBetween(today, p.start(d.past+1)))
		for i, r := range days {
			if r == nil || i == 0 && free {
				slots = append(slots, "")
				continue
			}
			slots = append(slots, r.Slot)
			if i < 7 {
				names = append(names, fmt.Sprintf("el %s, %s", weekdays[today.AddDate(0, 0, i).Weekday()], r.Name))
			}
		}
		return slots, names, err
	}
	was, _, err := slots(*d.was, d.before)
	if err != nil {
		return err
	}
	will, names, err := slots(d.plan, d.withLeft(d.whole(nil)))
	d.moved, d.soon = !slices.Equal(was, will), names
	return err
}

// whole son las sesiones como se guardan: también con los ejercicios que salen, y sin los que no
// llegan a entrar. made son las claves de los que se han creado, por su nombre.
func (d *planDraft) whole(made map[string]string) []routine {
	out := slices.Clone(d.sessions)
	for i := range out {
		var items []routineItem
		for j, it := range out[i].Items {
			if it.Key == newKey {
				it.Key = cmp.Or(made[fold(d.of[i][j].New)], newKey)
			}
			if len(it.Goals) > 0 {
				items = append(items, it)
			}
		}
		out[i].Items = append(items, d.kept[i]...)
	}
	return out
}

// firstBad se queda con el primer fallo y su campo.
type firstBad struct {
	field string
	err   error
}

func (b *firstBad) add(field, msg string) {
	if b.err == nil {
		b.field, b.err = field, app.Bad(msg)
	}
}

func (d *planDraft) fill(in planForm, now time.Time) error {
	var bad firstBad
	d.fillPlan(in, now, &bad)
	if d.was != nil && d.was.From == d.plan.From {
		if d.past = d.file.firstWeek() - 1; d.plan.week(now) <= d.plan.Weeks { // acabado, se sigue con lo que diga el fichero
			d.past = min(max(d.plan.week(now)-1, d.past), d.plan.Weeks)
		}
		d.keepPhases()
	}
	for i := range d.file.sessions {
		d.addSession(i, in, &bad)
	}
	if d.plan.Order == orderDays && !slices.ContainsFunc(d.sessions, func(r routine) bool { return len(r.Days) > 0 }) {
		d.plan.Order = orderSequence // por días, sin ninguno no tocaría nunca nada
	}
	if d.was != nil && d.was.From == d.plan.From {
		d.leave(d.plan.week(now))
	}
	for _, p := range d.picks { // de uno que se crea, la medida puede venir solo en otra sesión
		for _, q := range d.picks {
			if p.kind == "" && p.key == newKey && q.key == newKey && fold(p.New) == fold(q.New) {
				p.kind = q.kind
			}
		}
	}
	if bad.err == nil && (in.sent || d.plan.Name != "") {
		bad.err = d.plan.check()
	}
	d.field = bad.field
	return bad.err
}

// fillPlan pone lo que el plan no dice: lo que haya escrito la persona o, para empezar, lo del
// que cambia o lo de costumbre.
func (d *planDraft) fillPlan(in planForm, now time.Time, bad *firstBad) {
	p := &d.plan
	today := dayOf(now)
	usual := plan{Weeks: usualWeeks, Order: orderSequence, From: today.AddDate(0, 0, (8-int(today.Weekday()))%7).Format(time.DateOnly)} // el lunes que viene, o hoy
	if d.was != nil {
		usual, p.UID = *d.was, d.was.UID
		if d.file.plan.ID == "" && !strings.HasPrefix(d.was.ID, pastedID) {
			p.ID = d.was.ID // el de su fichero: que se le siga reconociendo
		}
	}
	d.AskName, d.AskFrom, d.AskWeeks = p.Name == "", p.From == "", p.Weeks == 0
	last, open := d.file.lastWeek()
	if d.AskName {
		if p.Name = usual.Name; in.sent {
			if p.Name = textx.Line(in.name, 80); p.Name == "" {
				bad.add("nombre", "Ponle un nombre al plan.")
			}
		}
	}
	if d.AskFrom {
		if p.From = usual.From; in.sent {
			p.From = strings.TrimSpace(in.from)
		}
	}
	if t, err := time.Parse(time.DateOnly, p.From); err != nil || t.Year() < 2000 || t.Year() > 2100 {
		bad.add("desde", "El comienzo del plan es una fecha: AAAA-MM-DD.")
	}
	if d.AskWeeks {
		if p.Weeks = last; open {
			p.Weeks = max(last, usual.Weeks)
		}
		if in.sent {
			n, err := strconv.Atoi(strings.TrimSpace(in.weeks))
			if err != nil || n < last || n > maxPlanWeeks {
				bad.add("semanas", fmt.Sprintf("Las semanas van de %d, las que trae el plan, a %d.", last, maxPlanWeeks))
			} else {
				p.Weeks = n
			}
		}
	}
	if p.Order == "" {
		p.Order = usual.Order
	}
	if d.file.short && p.Phases == nil {
		p.Phases = slices.DeleteFunc(slices.Clone(usual.Phases), func(f planPhase) bool { return badWeeks(f.Weeks, p.Weeks) })
	}
	for i := range p.Phases {
		if w := &p.Phases[i].Weeks; w[1] == 0 {
			w[1] = p.Weeks
		}
	}
}

// keepPhases deja las fases de las semanas que se quedan, si el fichero empieza después.
func (d *planDraft) keepPhases() {
	end, list := d.past, slices.Clone(d.plan.Phases)
	for _, f := range list {
		end = min(end, f.Weeks[0]-1)
	}
	var past []planPhase
	for _, f := range d.was.Phases {
		if f.Weeks[0] > end {
			continue
		}
		f.Weeks[1] = min(f.Weeks[1], end)
		if i := slices.IndexFunc(list, func(n planPhase) bool { return n.Name == f.Name && n.Weeks[0] == f.Weeks[1]+1 }); i >= 0 {
			list[i].Weeks[0] = f.Weeks[0] // es la misma, que sigue
			continue
		}
		past = append(past, f)
	}
	d.plan.Phases = append(past, list...)
}

// leave aparta las sesiones que ya no vienen, con sus semanas que se quedan. Las que apartó otra
// revisión siguen hasta donde decía, mientras el fichero no ponga nada nuevo en esas semanas.
func (d *planDraft) leave(week int) {
	until := d.past
	for until < d.plan.Weeks && !slices.ContainsFunc(d.sessions, func(r routine) bool {
		return r.asks(until+1) && !slices.ContainsFunc(d.before, func(b routine) bool { return b.Slot == r.Slot && !b.Left && b.asks(until+1) })
	}) {
		until++
	}
	for _, r := range d.before {
		if hasSlot(d.sessions, r.Slot) {
			continue
		}
		to := d.past
		if r.Left {
			to = until
		}
		var items []routineItem
		for _, b := range r.Items {
			it := b
			if it.Goals = nil; d.keepPast(&it, b.goals(d.was.Weeks), to) {
				it.sumUp()
				items = append(items, it)
			}
		}
		if len(items) == 0 {
			continue
		}
		unpair(items)
		r.Items, r.Left = items, true
		d.left = append(d.left, r)
	}
	for len(d.left) > 0 && len(d.sessions)+len(d.left) > maxPlanSessions { // sobra la que acabó antes
		n := 0
		for i, r := range d.left {
			if r.last() < d.left[n].last() || r.last() == d.left[n].last() && r.last() >= week {
				n = i
			}
		}
		if d.left[n].last() >= week {
			d.lost = append([]string{d.left[n].Name}, d.lost...)
		}
		d.left = slices.Delete(d.left, n, n+1)
	}
}

func hasSlot(list []routine, slot string) bool {
	return slices.ContainsFunc(list, func(r routine) bool { return r.Slot == slot })
}

// withLeft mete las apartadas donde estaban, para que la secuencia siga por donde iba: delante de
// la siguiente que queda del plan de antes. Si no queda ninguna, al final: tras ellas se empieza
// por la primera.
func (d *planDraft) withLeft(sessions []routine) []routine {
	out := slices.Clone(sessions)
	for n, b := range d.before {
		i := slices.IndexFunc(d.left, func(r routine) bool { return r.Slot == b.Slot })
		if i < 0 {
			continue
		}
		at := slices.IndexFunc(d.before[n+1:], func(r routine) bool { return hasSlot(out, r.Slot) })
		if at < 0 {
			at = len(out)
		} else {
			next := d.before[n+1+at].Slot
			at = slices.IndexFunc(out, func(r routine) bool { return r.Slot == next })
		}
		out = slices.Insert(out, at, d.left[i])
	}
	return out
}

// unpair quita la pareja de los que se han quedado solos.
func unpair(items []routineItem) {
	n := map[string]int{}
	for _, it := range items {
		n[it.Group]++
	}
	for i := range items {
		if n[items[i].Group] == 1 {
			items[i].Group = ""
		}
	}
}

func (d *planDraft) addSession(i int, in planForm, bad *firstBad) {
	f := d.file.sessions[i]
	r := f.routine
	at := fmt.Sprintf("Sesión «%s»: ", r.Name)
	n, name := -1, fold(r.Name)
	if r.Slot == "" && name != "" {
		n = slices.IndexFunc(d.before, func(b routine) bool { return fold(b.Name) == name && !b.Left })
		if n < 0 {
			n = slices.IndexFunc(d.before, func(b routine) bool { return fold(b.Name) == name })
		}
	}
	if n < 0 {
		if r.Slot == "" {
			r.Slot = cmp.Or(strings.ReplaceAll(name, " ", "-"), fmt.Sprintf("sesion-%d", i+1)) // «💪» no tiene letras
		}
		n = slices.IndexFunc(d.before, func(b routine) bool { return b.Slot == r.Slot })
	}
	var was routine
	if n >= 0 {
		was = d.before[n]
		r.Slot = was.Slot
	}
	if hasSlot(d.sessions, r.Slot) {
		bad.add("", at+"hay dos con el mismo id, o con el mismo nombre y sin id.")
	}
	if d.file.short { // lo que el texto no puede decir se queda como estaba
		r.Days, r.Optional, r.Mobility = was.Days, was.Optional, was.Mobility
	}
	// Lo que ya se ha hecho esta semana se queda como estaba hasta el domingo.
	whole, same := d.past, d.was != nil && d.was.From == d.plan.From && d.week <= d.plan.Weeks
	if same && d.done[r.Slot] {
		whole = max(whole, d.week)
	}
	keep := func(it *routineItem, old []goal, to int, name string) bool {
		if to > d.past && !sameGoal(it.goalAt(to), routineItem{Goals: old}.goalAt(to)) && !slices.Contains(d.held, name) {
			d.held = append(d.held, name)
		}
		return d.keepPast(it, old, to)
	}
	var of []*planPick
	seen := map[string]string{}
	for _, fi := range f.items {
		p := d.pick(fi, in, bad)
		it := fi.routineItem
		it.Hand = fi.hand
		it.Key = p.key
		name := p.appName(d.custom)
		if seen[fold(name)] != "" {
			bad.add("", fmt.Sprintf("%s«%s» sale dos veces. La app lleva cada ejercicio una vez por sesión: júntalos.", at, name))
		}
		seen[fold(name)] = name
		for g := range it.Goals {
			if w := &it.Goals[g].Weeks; w[1] == 0 {
				w[1] = max(w[0], d.plan.Weeks)
			}
		}
		if err := it.checkGoals(); err != nil { // los deja en orden
			bad.add("", fmt.Sprintf("%s«%s», %s.", at, name, err))
		}
		if k := slices.IndexFunc(was.Items, func(b routineItem) bool { return b.Key == it.Key }); k >= 0 {
			b := was.Items[k]
			if to := d.week; same && whole < to && d.loose[it.Key] {
				keep(&it, b.goals(d.was.Weeks), to, name)
			} else {
				keep(&it, b.goals(d.was.Weeks), whole, was.Name)
			}
			if d.file.short {
				it.RestSec, it.Group, it.EachSide, it.Hand = b.RestSec, b.Group, b.EachSide || it.EachSide, cmp.Or(it.Hand, b.Hand)
			}
		} else if n >= 0 {
			keep(&it, nil, whole, was.Name)
		}
		if len(it.Goals) == 0 { // solo salía en semanas que se quedan como estaban
			it.Group = ""
		} else {
			it.sumUp()
		}
		r.Items, of = append(r.Items, it), append(of, p)
	}
	unpair(r.Items)
	if err := r.check(); err != nil {
		bad.add("", at+err.Error())
	}
	var kept []routineItem
	for _, b := range was.Items {
		if slices.ContainsFunc(r.Items, func(it routineItem) bool { return it.Key == b.Key }) || len(r.Items)+len(kept) >= maxPlanItems {
			continue
		}
		it := b
		if it.Goals = nil; keep(&it, b.goals(d.was.Weeks), whole, was.Name) {
			it.Group = ""
			it.sumUp()
			kept = append(kept, it)
		}
	}
	d.sessions, d.of, d.kept = append(d.sessions, r), append(d.of, of), append(d.kept, kept)
}

// keepPast deja en it lo que pedía old hasta la semana to, diga lo que diga el fichero: de ahí salen
// la sesión que toca y qué fue una descarga. Lo que no estaba entra después. Si no caben todos los
// tramos, los últimos. Dice si se ha quedado con alguno.
func (d *planDraft) keepPast(it *routineItem, old []goal, to int) bool {
	to = min(to, d.was.Weeks) // las de después de su final son del fichero
	past := cutGoals(old, 1, to)
	it.Goals = joinGoals(append(past, cutGoals(it.Goals, to+1, maxPlanWeeks)...))
	it.Goals = it.Goals[max(0, len(it.Goals)-maxGoals):]
	d.keeps = d.keeps || len(past) > 0
	return len(past) > 0
}

// cutGoals son los tramos, recortados a esas semanas.
func cutGoals(list []goal, from, to int) (out []goal) {
	for _, g := range list {
		if g.Weeks = [2]int{max(from, g.Weeks[0]), min(to, g.Weeks[1])}; g.Weeks[0] <= g.Weeks[1] {
			out = append(out, g)
		}
	}
	return out
}

// sameGoal dice si dos tramos piden lo mismo, sin mirar en qué semanas.
func sameGoal(a, b *goal) bool {
	if a == nil || b == nil {
		return a == b
	}
	x := *a
	x.Weeks = b.Weeks
	return reflect.DeepEqual(x, *b)
}

// joinGoals hace uno de los tramos seguidos que piden lo mismo.
func joinGoals(list []goal) (out []goal) {
	for _, g := range list {
		if n := len(out) - 1; n >= 0 && out[n].Weeks[1]+1 == g.Weeks[0] && sameGoal(&out[n], &g) {
			out[n].Weeks[1] = g.Weeks[1]
			continue
		}
		out = append(out, g)
	}
	return out
}

// sumUp pone lo que vale sin mirar la semana: el primer objetivo y el primer RIR que se pida.
func (it *routineItem) sumUp() {
	g := it.Goals[0]
	it.Sets, it.Min, it.Max, it.RIR, it.NoRIR = g.Sets, g.Min, g.Max, 0, true
	for _, g := range slices.Backward(it.Goals) {
		if g.RIR != nil {
			it.RIR, it.NoRIR = *g.RIR, false
		}
	}
}

// pick dice qué ejercicio es uno del fichero. Con la clave y el nombre de acuerdo, o con uno de
// los dos y seguro, es exacto; si no, lo confirma la persona.
func (d *planDraft) pick(it fileItem, in planForm, bad *firstBad) *planPick {
	sum := sha256.Sum256([]byte(it.key + "\n" + fold(it.name) + "\n" + it.kind))
	id := hex.EncodeToString(sum[:6])
	if i := slices.IndexFunc(d.picks, func(p *planPick) bool { return p.ID == id }); i >= 0 {
		return d.picks[i]
	}
	e, valid := lookup(it.key)
	p := &planPick{ID: id, Name: it.name, State: stateLikely, kind: it.kind}
	d.picks = append(d.picks, p)
	if p.Name == "" {
		if p.Name = it.key; valid {
			p.Name = e.Name
		}
	}
	found, how := d.names.match(p.Name)
	sure := how >= matchSure || valid && fold(p.Name) == fold(e.Name)
	switch {
	case valid && (found == it.key && sure || fold(p.Name) == fold(e.Name)):
		p.State, p.key = stateExact, it.key
	case valid:
		p.Why = "La clave y el nombre no son del mismo ejercicio."
		if found == "" || found == it.key {
			p.Why = "La clave es de este ejercicio, pero el nombre no me suena."
		}
		d.offer(p, it.key, e.Name)
		d.offer(p, found, exerciseName(found, "", d.custom))
	case sure:
		p.State, p.key = stateExact, found
	case found != "":
		d.offer(p, found, exerciseName(found, "", d.custom))
	default:
		p.State = stateUnknown
	}
	if p.State == stateExact && !d.fits(p, p.key) {
		// La plancha por repeticiones no es la de la app: 10 serían segundos.
		p.New = fmt.Sprintf("%s (por %s)", p.Name, kindWords[p.kind])
		if key, ok := d.names.exact(p.New); ok {
			p.key = key
			return p
		}
		p.Why = fmt.Sprintf("En la app va por %s, y el plan lo pide por %s.", kindWords[d.names.kind(p.key)], kindWords[p.kind])
		p.State, p.key, p.Sel = stateLikely, "", pickNew
	} else if p.State == stateExact {
		return p
	} else if !sure {
		p.New, p.remember = p.Name, true
		if slices.ContainsFunc(d.picks, func(q *planPick) bool {
			return fold(q.New) == fold(p.Name) && q.kind != "" && p.kind != "" && q.kind != p.kind
		}) { // el mismo nombre con otra medida: son dos, y el nombre es del primero
			p.New, p.remember = fmt.Sprintf("%s (por %s)", p.Name, kindWords[p.kind]), false
		}
	}
	if p.New != "" && (it.own || p.State == stateUnknown) {
		p.Sel = pickNew // un parecido no sale elegido: se confirma tocándolo
	}
	d.choose(p, in, bad)
	return p
}

// kindWords es cómo se mide un ejercicio.
var kindWords = map[string]string{"reps": "repeticiones", "time": "segundos", "distance": "metros"}

// fits dice si un ejercicio se mide como pide el plan. De los propios no se sabe.
func (d *planDraft) fits(p *planPick, key string) bool {
	return p.kind == "" || d.names.kind(key) == p.kind
}

func (d *planDraft) offer(p *planPick, key, name string) {
	if key != "" && d.fits(p, key) && !slices.Contains(p.Options, option{key, name}) {
		p.Options = append(p.Options, option{key, name})
	}
}

// choose apunta lo que ha elegido la persona. Si aún no lo ha visto, no hay nada que reprocharle.
func (d *planDraft) choose(p *planPick, in planForm, bad *firstBad) {
	field := "e_" + p.ID
	if in.sent {
		sel, other := in.pick(p.ID)
		p.Sel, p.Other = sel, textx.Line(other, maxExName)
	}
	switch {
	case p.Sel == pickNew && p.New != "":
		p.key = newKey
	case p.Sel == "" && !in.sent:
		p.key = newKey // por ahora, para mirar lo demás
	case p.Sel == pickOther:
		if p.key = keyOfName(p.Other, d.custom, d.names); p.key == "" {
			bad.add("o_"+p.ID, fmt.Sprintf("No conozco «%s»: elige uno de la lista.", p.Other))
		} else if !d.fits(p, p.key) {
			bad.add("o_"+p.ID, fmt.Sprintf("«%s» va por %s, y el plan lo pide por %s.", p.Other, kindWords[d.names.kind(p.key)], kindWords[p.kind]))
		}
	case slices.ContainsFunc(p.Options, func(o option) bool { return o.Key == p.Sel }):
		p.key = p.Sel
	default:
		bad.add(field, fmt.Sprintf("Di qué ejercicio es «%s».", p.Name))
	}
}

// appName es como se llama en la app lo elegido.
func (p *planPick) appName(custom map[string]string) string {
	switch {
	case p.key == newKey && p.New != "":
		return p.New
	case p.key == newKey || p.key == "":
		return p.Name
	}
	return exerciseName(p.key, p.Name, custom)
}

// importPlan lee el plan con lo elegido y lo guarda. Va todo con el mismo cerrojo: el segundo de
// dos envíos a la vez encuentra lo del primero, y si algo falla no queda nada a medias.
func (s *service) importPlan(ctx context.Context, owner, text string, in planForm) (d *planDraft, err error) {
	err = s.store.locked(ctx, owner, func(st store) error {
		svc := *s
		svc.store = st
		var err error
		if d, err = svc.draftPlan(ctx, owner, text, in); err != nil {
			return err
		}
		return svc.savePlanDraft(ctx, owner, d)
	})
	return d, err
}

// savePlanDraft crea los ejercicios propios que falten, recuerda los nombres confirmados y guarda
// el plan. El borrador no cambia: si no se guarda, se vuelve a enseñar.
func (s *service) savePlanDraft(ctx context.Context, owner string, d *planDraft) error {
	made := map[string]string{}
	for _, p := range d.picks {
		if name := fold(p.New); p.key == newKey && made[name] == "" {
			key, err := s.store.addCustom(ctx, owner, p.New, p.kind)
			if err != nil {
				return err
			}
			made[name] = key
		} else if p.key != newKey && p.State != stateExact && p.remember && named(p.Name) {
			if err := s.store.setAlias(ctx, owner, p.Name, p.key); err != nil {
				return err
			}
		}
	}
	_, err := s.store.savePlan(ctx, owner, d.plan, d.withLeft(d.whole(made)))
	return err
}

// plain es el ejercicio para compararlo: sin tramos es lo mismo que uno con todo el plan, y dos
// seguidos iguales, que uno.
func (it routineItem) plain(weeks int) routineItem {
	it.Goals = joinGoals(it.goals(weeks))
	it.sumUp()
	return it
}

// sameItem compara dos ejercicios como se guardan. Qué son los kilos no cuenta: solo sirve para
// volver a sacarlo, y la app lo pone aunque nadie lo dijera.
func sameItem(a, b routineItem) bool {
	a.Hand, b.Hand = "", ""
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}
