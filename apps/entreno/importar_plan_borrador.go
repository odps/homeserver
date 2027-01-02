package entreno

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"homeserver/platform/app"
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

// planMatch es el ejercicio de un nombre, y si es seguro.
func planMatch(m *matcher, name string) (key string, sure bool) {
	if key, sure = m.exact(name); !sure {
		key, _ = m.resolve(name)
	}
	return key, sure
}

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
	of                         [][]*planPick // de quién es cada ejercicio de sessions
	AskName, AskFrom, AskWeeks bool          // lo que el plan no dice
	field                      string        // el campo que está mal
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
	return d, d.fill(in, s.now())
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
	for i := range d.file.sessions {
		d.addSession(i, in, &bad)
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

func (d *planDraft) addSession(i int, in planForm, bad *firstBad) {
	f := d.file.sessions[i]
	r := f.routine
	at := fmt.Sprintf("Sesión «%s»: ", r.Name)
	n := slices.IndexFunc(d.before, func(b routine) bool {
		return b.Slot == r.Slot || r.Slot == "" && fold(b.Name) == fold(r.Name)
	})
	var was routine
	if n >= 0 {
		was = d.before[n]
		r.Slot = was.Slot
	} else if r.Slot == "" {
		r.Slot = strings.ReplaceAll(fold(r.Name), " ", "-")
	}
	if slices.ContainsFunc(d.sessions, func(x routine) bool { return x.Slot == r.Slot }) {
		bad.add("", at+"hay dos con el mismo id, o con el mismo nombre y sin id.")
	}
	if d.file.short { // lo que el texto no puede decir se queda como estaba
		r.Days, r.Optional, r.Mobility = was.Days, was.Optional, was.Mobility
	}
	var of []*planPick
	seen, groups := map[string]string{}, map[string]int{}
	for _, fi := range f.items {
		p := d.pick(fi, in, bad)
		it := fi.routineItem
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
		g := it.Goals[0]
		it.Sets, it.Min, it.Max, it.NoRIR = g.Sets, g.Min, g.Max, true
		for _, g := range slices.Backward(it.Goals) {
			if g.RIR != nil {
				it.RIR, it.NoRIR = *g.RIR, false
			}
		}
		if k := slices.IndexFunc(was.Items, func(b routineItem) bool { return b.Key == it.Key }); d.file.short && k >= 0 {
			b := was.Items[k]
			it.RestSec, it.Group, it.EachSide = b.RestSec, b.Group, b.EachSide || it.EachSide
		}
		groups[it.Group]++
		r.Items, of = append(r.Items, it), append(of, p)
	}
	for j := range r.Items { // una pareja de uno no es una pareja
		if groups[r.Items[j].Group] == 1 {
			r.Items[j].Group = ""
		}
	}
	if err := r.check(); err != nil {
		bad.add("", at+err.Error())
	}
	d.sessions, d.of = append(d.sessions, r), append(d.of, of)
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
	found, sure := planMatch(d.names, p.Name)
	sure = sure || valid && fold(p.Name) == fold(e.Name)
	switch {
	case valid && (found == it.key && sure || fold(p.Name) == fold(e.Name)):
		p.State, p.key = stateExact, it.key
	case valid:
		p.Why = "La clave y el nombre no son del mismo ejercicio."
		if found == "" || found == it.key {
			p.Why = "La clave es de este ejercicio, pero el nombre no me suena."
		}
		p.offer(it.key, e.Name)
		p.offer(found, exerciseName(found, "", d.custom))
	case sure:
		p.State, p.key = stateExact, found
	case found != "":
		p.offer(found, exerciseName(found, "", d.custom))
	default:
		p.State = stateUnknown
	}
	if p.State == stateExact && !p.fits(p.key) {
		// La plancha por repeticiones no es la de la app: 10 serían segundos.
		p.New = fmt.Sprintf("%s (por %s)", p.Name, kindWords[p.kind])
		if key, ok := d.names.exact(p.New); ok {
			p.key = key
			return p
		}
		p.Why = fmt.Sprintf("En la app va por %s, y el plan lo pide por %s.", kindWords[kindOfKey(p.key)], kindWords[p.kind])
		p.State, p.key, p.Sel = stateLikely, "", pickNew
	} else if p.State == stateExact {
		return p
	} else if !sure {
		p.New, p.remember = p.Name, true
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
func (p *planPick) fits(key string) bool {
	e, ok := lookup(key)
	return p.kind == "" || !ok || e.Kind == p.kind
}

func (p *planPick) offer(key, name string) {
	if key != "" && p.fits(key) && !slices.Contains(p.Options, option{key, name}) {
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
		} else if !p.fits(p.key) {
			bad.add("o_"+p.ID, fmt.Sprintf("«%s» va por %s, y el plan lo pide por %s.", p.Other, kindWords[kindOfKey(p.key)], kindWords[p.kind]))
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

// savePlanDraft crea los ejercicios propios que falten, recuerda los nombres confirmados y guarda
// el plan. Un borrador sin errores solo puede fallar por la base de datos, y repetirlo no crea
// los ejercicios otra vez: ya se reconocen por su nombre.
func (s *service) savePlanDraft(ctx context.Context, owner string, d *planDraft) error {
	made := map[string]string{}
	for _, p := range d.picks {
		if p.key == newKey {
			if made[fold(p.New)] == "" {
				key, err := s.store.addCustom(ctx, owner, p.New, p.kind)
				if err != nil {
					return err
				}
				made[fold(p.New)] = key
			}
			p.key = made[fold(p.New)]
		} else if p.State != stateExact && p.remember {
			if err := s.store.setAlias(ctx, owner, p.Name, p.key); err != nil {
				return err
			}
		}
	}
	for i := range d.sessions {
		for j := range d.sessions[i].Items {
			d.sessions[i].Items[j].Key = d.of[i][j].key
		}
	}
	_, err := s.store.savePlan(ctx, owner, d.plan, d.sessions)
	return err
}

// sameItem compara dos ejercicios como se guardan.
func sameItem(a, b routineItem) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}
