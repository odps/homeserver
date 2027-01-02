package entreno

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"

	"homeserver/platform/fmtes"
)

// Seguir un plan: en qué semana va, qué piden esa semana sus ejercicios y qué sesión toca. Nada
// de esto se guarda: sale del calendario y de lo entrenado.

// Por dónde va un plan.
const (
	planWaiting = "waiting" // aún no ha empezado: se ve la semana 1
	planRunning = "running"
	planDone    = "done" // se ha acabado: se sigue con lo último que no fuera descarga
)

// turn es en qué punto está un plan un día.
type turn struct {
	plan
	week  int // 1, la primera, también antes de empezar; Weeks+1, acabado
	state string
}

func (p plan) turn(day time.Time) turn {
	switch w := p.week(day); {
	case w < 1:
		return turn{p, 1, planWaiting}
	case w > p.Weeks:
		return turn{p, p.Weeks + 1, planDone}
	default:
		return turn{p, w, planRunning}
	}
}

// start es el primer día de una semana.
func (p plan) start(week int) time.Time {
	from, _ := time.ParseInLocation("2006-01-02", p.From, madrid)
	return from.AddDate(0, 0, 7*(week-1))
}

// text es «Semana 3 de 12 · Acumulación».
func (t turn) text(now time.Time) string {
	if t.state == planDone {
		return "Plan acabado"
	}
	s := fmt.Sprintf("Semana %d de %d", t.week, t.Weeks)
	if f := t.phase(t.week); f != "" {
		s += " · " + f
	}
	if t.state == planWaiting {
		s += " · " + t.startText(now)
	}
	return s
}

// startText es «Empieza el lunes 4», con el mes si no es este.
func (t turn) startText(now time.Time) string {
	from := t.start(1)
	s := fmt.Sprintf("Empieza el %s %d", weekdays[from.Weekday()], from.Day())
	if fmtes.Month(from) != fmtes.Month(now.In(madrid)) {
		s += " de " + fmtes.Month(from)
	}
	return s
}

// goalIn es el tramo que manda en un ejercicio de la sesión; nil, no toca. Acabado el plan, el
// de la última semana en que la sesión no era descarga; si él ya descargaba, el suyo de antes.
func (r routine) goalIn(it routineItem, t turn) *goal {
	if t.state != planDone {
		return it.goalAt(t.week)
	}
	last := 0
	for _, x := range r.Items {
		for _, g := range x.Goals {
			if g.LoadPct == 0 {
				last = max(last, g.Weeks[1])
			}
		}
	}
	if it.goalAt(last) == nil {
		return nil
	}
	for i := len(it.Goals) - 1; i >= 0; i-- {
		if g := &it.Goals[i]; g.LoadPct == 0 && g.Weeks[0] <= last {
			return g
		}
	}
	return nil
}

// asks dice si la sesión pide algo de esa semana.
func (r routine) asks(week int) bool {
	return slices.ContainsFunc(r.Items, func(it routineItem) bool { return it.goalAt(week) != nil })
}

// last es la última semana de la que pide algo.
func (r routine) last() (week int) {
	for _, it := range r.Items {
		if n := len(it.Goals); n > 0 {
			week = max(week, it.Goals[n-1].Weeks[1])
		}
	}
	return week
}

// on es la sesión como toca en ese punto del plan: solo los ejercicios de la semana, con su
// objetivo. Es para enseñarla y seguirla; guardarla así perdería los demás.
func (r routine) on(t turn) routine {
	r.turn = &t
	all, gone := r.Items, r.Left && !r.asks(t.week)
	r.Items = nil
	if gone {
		return r
	}
	for _, it := range all {
		if len(it.Goals) > 0 {
			g := routine{Items: all}.goalIn(it, t)
			if g == nil {
				continue
			}
			it.goal, it.Sets, it.Min, it.Max, it.NoRIR = g, g.Sets, g.Min, g.Max, g.RIR == nil
			if g.RIR != nil {
				it.RIR = *g.RIR
			}
		}
		r.Items = append(r.Items, it)
	}
	return r
}

// program son las rutinas de una persona un día.
type program struct {
	turn *turn     // el plan en marcha; nil, ninguno
	mine []routine // las que deciden lo que toca, enteras: las del plan o, sin él, las de siempre
	rest []routine // las demás: se abren a mano
}

// program lee las rutinas y el plan que se sigue.
func (s *service) program(ctx context.Context, owner string, now time.Time) (pr program, err error) {
	list, err := s.store.routines(ctx, owner)
	if err != nil {
		return pr, err
	}
	turns := map[string]*turn{}
	for _, r := range list {
		if r.Plan != "" && len(turns) == 0 { // sin ninguno, ni se pregunta
			plans, err := s.store.plans(ctx, owner)
			if err != nil {
				return pr, err
			}
			for _, p := range plans {
				for _, x := range list {
					if x.Plan == p.UID {
						p.sessions = append(p.sessions, x)
					}
				}
				t := p.turn(now)
				turns[p.UID] = &t
				if p.Active {
					pr.turn = &t
				}
			}
			break
		}
	}
	for _, r := range list {
		t := turns[r.Plan]
		switch {
		case pr.turn != nil && t == pr.turn, pr.turn == nil && t == nil:
			pr.mine = append(pr.mine, r)
		case t != nil:
			pr.rest = append(pr.rest, r.on(*t))
		default:
			pr.rest = append(pr.rest, r)
		}
	}
	return pr, nil
}

// inPlan dice si la rutina es del plan en marcha.
func (pr program) inPlan(r routine) bool { return pr.turn != nil && r.Plan == pr.turn.UID }

// all son todas como se ven hoy, las que deciden primero. Las del plan pueden venir sin
// ejercicios: esta semana no tocan.
func (pr program) all() []routine {
	var out []routine
	for _, r := range pr.mine {
		if pr.turn != nil {
			r = r.on(*pr.turn)
		}
		out = append(out, r)
	}
	return append(out, pr.rest...)
}

// ---- Qué toca ----

// pace es por dónde va un plan: la última sesión hecha (-1, ninguna) y las opcionales que se han
// hecho después.
type pace struct {
	last  int
	extra map[int]bool
	byDay bool // el plan va por días de la semana
}

func (p plan) pace() pace { return pace{last: -1, extra: map[int]bool{}, byDay: p.Order == orderDays} }

// did apunta una sesión como hecha. Una opcional no mueve el turno de las demás.
func (p *pace) did(list []routine, i int) {
	if list[i].Optional {
		p.extra[i] = true
		return
	}
	p.last, p.extra = i, map[int]bool{}
}

// next es la que toca un día (-1, ninguna): la siguiente a la última, sin las que esa semana no
// llevan nada ni las opcionales que no son de ese día.
func (p *pace) next(list []routine, keys []keySet, day time.Time) int {
	for k := range list {
		i := (p.last + 1 + k) % len(list)
		if r := list[i]; len(keys[i]) > 0 && (!r.Optional || r.falls(day) && !p.extra[i]) {
			return i
		}
	}
	return -1
}

// trained reconoce las sesiones del plan en lo que se hizo un día y las apunta: la mitad de sus
// ejercicios o más. Puede haber varias; si dos se parecen igual, es la de ese día de la semana
// en un plan por días y, si no, la que tocaba antes.
func (p *pace) trained(list []routine, keys []keySet, done keySet, day time.Time) map[int]bool {
	left, taken := maps.Clone(done), map[int]bool{}
	ahead := -1
	for {
		best, most := -1, 0.0
		for k := range list {
			i := (p.last + 1 + k) % len(list)
			if n := common(keys[i], left); taken[i] || n == 0 || 2*n < len(keys[i]) {
				continue
			}
			sc := jaccard(keys[i], left)
			if sc > most || sc == most && p.byDay && list[i].falls(day) && !list[(p.last+1+best)%len(list)].falls(day) {
				best, most = k, sc
			}
		}
		if best < 0 {
			break
		}
		i := (p.last + 1 + best) % len(list)
		taken[i] = true
		maps.DeleteFunc(left, func(k string, _ bool) bool { return keys[i][k] })
		if !list[i].Optional {
			ahead = max(ahead, best)
		}
	}
	if ahead >= 0 {
		p.did(list, (p.last+1+ahead)%len(list))
	}
	for i := range taken {
		if list[i].Optional {
			p.did(list, i)
		}
	}
	return taken
}

// keySet son unos ejercicios, por su clave.
type keySet = map[string]bool

func (r routine) keys() keySet {
	out := keySet{}
	for _, it := range r.Items {
		out[it.Key] = true
	}
	return out
}

func common(a, b keySet) (n int) {
	for k := range a {
		if b[k] {
			n++
		}
	}
	return n
}

// falls dice si ese día de la semana es suyo.
func (r routine) falls(day time.Time) bool { return containsInt(r.Days, int(day.Weekday())) }

// due es lo que toca hoy y los seis días siguientes; nil, nada.
type due struct {
	days [7]*routine
	free bool // hoy no es de los días del plan, ni se ha empezado: lo de hoy es lo siguiente, sin prisa
}

// planDue reparte las sesiones del plan en marcha desde hoy.
func (s *service) planDue(ctx context.Context, owner string, pr program, now time.Time) (d due, err error) {
	days, free, err := s.spread(ctx, owner, pr, now, len(d.days))
	d.free = free
	copy(d.days[:], days)
	return d, err
}

// spread es planDue con los días que se quieran.
func (s *service) spread(ctx context.Context, owner string, pr program, now time.Time, n int) (out []*routine, free bool, err error) {
	p, list, today := pr.turn.plan, pr.mine, dayOf(now)
	days, err := s.store.trainedDays(ctx, owner, list, p.start(1), today)
	if err != nil || len(list) == 0 {
		return nil, false, err
	}
	out = make([]*routine, n)
	keysOn, pc := p.keysOn(list), p.pace()
	var started keySet // lo de hoy
	for _, x := range days {
		if x.day.Equal(today) {
			started = x.keys
		} else {
			pc.trained(list, keysOn(x.day), x.keys, x.day)
		}
	}
	for i := range out {
		day := today.AddDate(0, 0, i)
		t, keys := p.turn(day), keysOn(day)
		uses := t.state != planWaiting && usesDay(list, keys, day)
		pick := -1
		switch {
		case i == 0 && t.state == planWaiting, p.Order == orderSequence && (i == 0 || uses):
			pick = pc.next(list, keys, day)
		case p.Order == orderDays && uses:
			pick = onDay(list, keys, day)
		}
		if i == 0 { // no cambia a media sesión: manda la que se ha empezado
			most := 0
			if pick >= 0 {
				most = common(keys[pick], started)
			}
			for j := range list {
				if n := common(keys[j], started); n > most {
					pick, most = j, n
				}
			}
			uses = uses || most > 0
			free = !uses
		}
		if pick < 0 {
			continue
		}
		r := list[pick].on(t)
		out[i] = &r
		if (i > 0 || len(pc.trained(list, keys, started, today)) == 0) && uses {
			pc.did(list, pick)
		}
	}
	return out, free, nil
}

// keysOn da los ejercicios de cada sesión un día, según su semana.
func (p plan) keysOn(list []routine) func(day time.Time) []keySet {
	weeks := map[int][]keySet{}
	return func(day time.Time) []keySet {
		t := p.turn(day)
		if weeks[t.week] == nil {
			for _, r := range list {
				weeks[t.week] = append(weeks[t.week], r.on(t).keys())
			}
		}
		return weeks[t.week]
	}
}

// otherDays son los días en que se hizo otra sesión del plan de r, y no ella, antes de hoy.
func (s *service) otherDays(ctx context.Context, owner string, r routine, today time.Time) (out []string, err error) {
	p := r.turn.plan
	days, err := s.store.trainedDays(ctx, owner, p.sessions, p.start(1), today.AddDate(0, 0, -1))
	if err != nil {
		return nil, err
	}
	me := slices.IndexFunc(p.sessions, func(x routine) bool { return x.ID == r.ID })
	keysOn, pc := p.keysOn(p.sessions), p.pace()
	for _, x := range days {
		if did := pc.trained(p.sessions, keysOn(x.day), x.keys, x.day); len(did) > 0 && !did[me] {
			out = append(out, x.day.Format("2006-01-02"))
		}
	}
	return out, nil
}

// eased dice si esa semana alguna sesión del plan llevaba el ejercicio en descarga.
func (p plan) eased(key string, week int) bool {
	for _, r := range p.sessions {
		for _, it := range r.Items {
			if g := it.goalAt(week); it.Key == key && g != nil && g.LoadPct > 0 {
				return true
			}
		}
	}
	return false
}

// onDay es la sesión de ese día de la semana, o -1.
func onDay(list []routine, keys []keySet, day time.Time) int {
	for i, r := range list {
		if r.falls(day) && len(keys[i]) > 0 {
			return i
		}
	}
	return -1
}

// usesDay dice si el plan entrena ese día de la semana. Si las sesiones de esa semana no dicen
// ninguno, cualquiera vale.
func usesDay(list []routine, keys []keySet, day time.Time) bool {
	for i, r := range list {
		if len(r.Days) > 0 && len(keys[i]) > 0 {
			return onDay(list, keys, day) >= 0
		}
	}
	return true
}

// label dice qué es lo de hoy, si no es que toca sin más.
func (t turn) label(d due) string {
	switch {
	case t.state == planWaiting:
		return "La primera sesión"
	case d.free:
		return "Lo siguiente"
	}
	return ""
}

// next es lo que viene después de hoy: «Torso B, el jueves»; vacío, nada en seis días.
func (d due) next(now time.Time) string {
	for i, r := range d.days[1:] {
		if r == nil {
			continue
		}
		if i == 0 {
			return r.Name + ", mañana"
		}
		return r.Name + ", el " + weekdays[now.In(madrid).AddDate(0, 0, i+1).Weekday()]
	}
	return ""
}

// trainedDay es lo que se entrenó un día.
type trainedDay struct {
	day  time.Time
	keys keySet
}

// trainedDays son los días entrenados entre dos, en orden, con sus ejercicios. Solo se miran las
// huellas, sin descifrar nada: los que no son de list salen con otro nombre.
func (s store) trainedDays(ctx context.Context, owner string, list []routine, from, to time.Time) ([]trainedDay, error) {
	names := map[int64]string{}
	for _, r := range list {
		for _, it := range r.Items {
			names[s.exToken(it.Key)] = it.Key
		}
	}
	rows, _ := s.db.Query(ctx, `SELECT s.day, e.ex_token FROM entries e JOIN sessions s ON s.id = e.session_id
		WHERE e.owner = $1 AND s.owner = $1 AND s.day >= $2 AND s.day <= $3 ORDER BY s.day`, owner, from.Format("2006-01-02"), to.Format("2006-01-02"))
	var out []trainedDay
	var day time.Time
	var tok int64
	_, err := pgx.ForEachRow(rows, []any{&day, &tok}, func() error {
		if at := dayOf(day); len(out) == 0 || !out[len(out)-1].day.Equal(at) {
			out = append(out, trainedDay{at, keySet{}})
		}
		name := names[tok]
		if name == "" {
			name = strconv.FormatInt(tok, 10)
		}
		out[len(out)-1].keys[name] = true
		return nil
	})
	return out, err
}
