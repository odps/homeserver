package entreno

import (
	"cmp"
	"context"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"homeserver/platform/fmtes"
)

// Avisos: hechos que salen de lo apuntado, para el inicio y la app del móvil. Sin IA, sin
// consejos y sin push. Se calculan al mirar; no se guardan.

const (
	noticePain = "pain"
	noticeJump = "jump"
	noticeIdle = "idle"

	maxNotices = 3

	// Una subida: un 50 % más que la media y un 15 % más que lo más alto (de la carga, solo
	// esto), y además tanto como para que se note.
	jumpMean   = 1.5
	jumpTop    = 1.15
	jumpSets   = 4
	jumpVolume = 1000  // kg
	jumpDays   = 5 * 7 // lo que se mira: los últimos 7 días y las cuatro semanas de antes

	idleDays = 14
	usedDays = 8 * 7 // lo que se mira antes, para saber qué grupos entrena
	maxIdle  = 4     // grupos con nombre en la frase
)

// notice es un aviso. Exercise es la clave de un ejercicio, si va de uno.
type notice struct {
	Kind     string `json:"kind" jsonschema:"jump (sube de golpe), idle (grupos sin trabajar) o pain (una molestia apuntada)"`
	Text     string `json:"text"`
	Exercise string `json:"exercise,omitempty" jsonschema:"la clave del ejercicio, si va de uno"`
}

// notices son los avisos de hoy, maxNotices como mucho: primero las molestias, luego lo que
// ha subido de golpe y luego los grupos parados.
func (s *service) notices(ctx context.Context, owner string, now time.Time) ([]notice, error) {
	today := dayOf(now)
	list, err := s.store.sessions(ctx, owner, today.AddDate(0, 0, 1-idleDays-usedDays), today, 0)
	if err != nil {
		return nil, err
	}
	pains, err := s.store.pains(ctx, owner, today.AddDate(0, 0, 1-idleDays), 0)
	if err != nil {
		return nil, err
	}
	asked, err := s.askedNow(ctx, owner, now)
	if err != nil {
		return nil, err
	}
	custom, err := s.store.customNames(ctx, owner)
	if err != nil {
		return nil, err
	}
	var out []notice
	if hurt := hurting(pains, now, painDays); len(hurt) > 0 {
		pr, err := s.program(ctx, owner, now)
		if err != nil {
			return nil, err
		}
		r, d, err := s.today(ctx, owner, pr, now)
		if err != nil {
			return nil, err
		}
		if r == nil {
			r = &routine{} // hoy no toca nada
		}
		for _, p := range hurt {
			if n := painNotice(p, *r, d.free, custom, now); n.Exercise != "" || len(pr.mine) == 0 && p.where() != "" { // sin rutinas no se sabe qué hará hoy
				out = append(out, n)
			}
		}
	}
	out = append(out, jumps(list, asked, custom, now)...)
	out = append(out, idle(list, asked, hurting(pains, now, idleDays), now)...)
	return out[:min(len(out), maxNotices)], nil
}

// painNotice recuerda una molestia con lo que carga esa zona en la rutina de hoy, o en la
// siguiente si es día libre (free). Va con el primero de ellos, si hay alguno.
func painNotice(p pain, r routine, free bool, custom map[string]string, now time.Time) notice {
	z, _ := zoneOf(p.Zone)
	var keys []string
	for _, it := range r.Items {
		if z.loads(it.Key, exerciseName(it.Key, "", custom)) && !slices.Contains(keys, it.Key) {
			keys = append(keys, it.Key)
		}
	}
	if len(keys) == 0 {
		return notice{Kind: noticePain, Text: p.text(now)}
	}
	verb, more := "carga", ""
	if n := len(keys) - 1; n > 0 {
		verb, more = "cargan", " y "+fmtes.Plural(n, "ejercicio", "ejercicios")+" más"
	}
	pronoun := "lo"
	if strings.HasPrefix(z.In, "la ") {
		pronoun = "la"
	}
	when := "Hoy"
	if free {
		when = "En la próxima sesión"
	}
	return notice{noticePain, fmt.Sprintf("%s %s %s %s %s%s.", p.text(now), when, pronoun, verb, exerciseName(keys[0], "", custom), more), keys[0]}
}

// asked es lo que pide el plan en marcha en las semanas que tocan los últimos 7 días. El cero
// vale: no hay plan, o aún no ha empezado, o ya ha acabado.
type asked struct {
	sets    map[string]int     // series de cada ejercicio en una semana, las de la que más
	kg      map[string]float64 // y la carga más alta, si la dice
	muscles map[string]bool    // los grupos que lleva desde hace idleDays; lo opcional no cuenta
}

func (s *service) askedNow(ctx context.Context, owner string, now time.Time) (a asked, err error) {
	p, err := s.store.activePlan(ctx, owner)
	if err != nil || p == nil {
		return a, err
	}
	list, err := s.store.routines(ctx, owner)
	if err != nil {
		return a, err
	}
	mine := slices.DeleteFunc(list, func(r routine) bool { return r.Plan != p.UID })
	return askedBy(*p, mine, now), nil
}

func askedBy(p plan, sessions []routine, now time.Time) asked {
	a := asked{map[string]int{}, map[string]float64{}, map[string]bool{}}
	week := p.week(now)
	if week > p.Weeks {
		return a
	}
	for _, w := range slices.Compact([]int{p.week(now.AddDate(0, 0, -6)), week}) {
		sets := map[string]int{}
		for _, r := range sessions {
			for _, it := range r.Items {
				if g := it.goalAt(w); g != nil {
					sets[it.Key] += g.Sets
					if g.Kg != nil {
						a.kg[it.Key] = math.Max(a.kg[it.Key], *g.Kg)
					}
				}
			}
		}
		for key, n := range sets {
			a.sets[key] = max(a.sets[key], n)
		}
	}
	if before := p.week(now.AddDate(0, 0, -idleDays)); before > 0 {
		for _, r := range sessions {
			for _, it := range r.Items {
				if !r.Optional && it.goalAt(before) != nil && it.goalAt(week) != nil {
					e, _ := lookup(it.Key)
					for _, m := range e.Muscles {
						a.muscles[m] = true
					}
				}
			}
		}
	}
	return a
}

// ---- Subidas ----

// load es lo de un ejercicio en unos días.
type load struct {
	sets, volume, kg float64 // kg es la carga de trabajo más alta
}

// loads es lo de un ejercicio cada día; 0, hoy.
type loads [jumpDays]load

// week son los 7 días que acaban hace ago.
func (d *loads) week(ago int) (w load) {
	for _, l := range d[ago : ago+7] {
		w.sets, w.volume, w.kg = w.sets+l.sets, w.volume+l.volume, math.Max(w.kg, l.kg)
	}
	return w
}

// jumps son los ejercicios que en los últimos 7 días han subido de golpe frente a las cuatro
// semanas anteriores. Hacen falta dos con datos, que son las que hacen la media: volver de un
// parón no es subir. Lo que pide el plan tampoco se dice.
func jumps(list []session, a asked, custom map[string]string, now time.Time) []notice {
	by := map[string]*loads{}
	var keys []string // en el orden en que se hicieron, para que salga siempre igual
	for _, x := range list {
		ago := fmtes.DaysBetween(x.Day, fmtes.Day(now))
		if ago < 0 || ago >= jumpDays {
			continue
		}
		for _, e := range x.Exercises {
			if by[e.Key] == nil {
				by[e.Key] = &loads{}
				keys = append(keys, e.Key)
			}
			ex, _ := lookup(e.Key)
			var c cell
			c.add(e, ex)
			l := &by[e.Key][ago]
			l.sets, l.volume = l.sets+float64(c.Sets), l.volume+c.Volume
			for _, st := range workingSets(e, ex) {
				l.kg = math.Max(l.kg, st.Kg)
			}
		}
	}
	type jump struct {
		ratio float64
		notice
	}
	var out []jump
	for _, key := range keys {
		e, _ := lookup(key)
		week, last, n := by[key].week(0), by[key].week(7), 0.0
		var mean, top load // top, los 7 días seguidos que más
		for ago := 7; ago <= jumpDays-7; ago++ {
			w := by[key].week(ago)
			top = load{math.Max(top.sets, w.sets), math.Max(top.volume, w.volume), math.Max(top.kg, w.kg)}
			if ago%7 == 0 && w.sets > 0 {
				n++
				mean.sets, mean.volume = mean.sets+w.sets, mean.volume+w.volume
			}
		}
		if n < 2 || week.sets == 0 {
			continue
		}
		mean.sets, mean.volume = mean.sets/n, mean.volume/n
		// Lo que faltó la semana anterior se descuenta: entrenar el martes y el lunes siguiente
		// mete dos sesiones en los mismos 7 días, y no es subir.
		jumped := func(week, last, mean, top, least float64) bool {
			week -= math.Max(0, mean-last)
			return week >= mean*jumpMean && week >= top*jumpTop && week-mean >= least
		}
		kg := math.Max(top.kg, a.kg[key])
		text, ratio := "", 0.0
		switch {
		case top.kg > 0 && !e.Bodyweight && !e.Assisted && week.kg >= kg*jumpTop && week.kg-kg > cmp.Or(e.Step, 2.5):
			text, ratio = fmt.Sprintf("%s kg en los últimos 7 días; en las cuatro semanas de antes, %s como mucho.", trimNum(week.kg), trimNum(top.kg)), week.kg/top.kg
		case a.sets[key] > 0 && week.sets < float64(a.sets[key]+jumpSets): // las del plan, o casi
		case jumped(week.sets, last.sets, mean.sets, top.sets, jumpSets):
			text, ratio = fmt.Sprintf("%.0f series en los últimos 7 días; antes, %.0f por semana de media.", week.sets, mean.sets), week.sets/mean.sets
		case !e.Bodyweight && !e.Assisted && jumped(week.volume, last.volume, mean.volume, top.volume, jumpVolume):
			text, ratio = fmt.Sprintf("%s kg movidos en los últimos 7 días; antes, %s por semana de media.", thousands(week.volume), thousands(mean.volume)), week.volume/mean.volume
		}
		if text != "" {
			out = append(out, jump{ratio, notice{noticeJump, "Has subido de golpe en " + exerciseName(key, "", custom) + ": " + text, key}})
		}
	}
	slices.SortStableFunc(out, func(a, b jump) int { return cmp.Compare(b.ratio, a.ratio) })
	res := make([]notice, len(out))
	for i, j := range out {
		res[i] = j.notice
	}
	return res
}

// ---- Grupos parados ----

// idle dice, en una frase, qué grupos llevan idleDays sin trabajarse: los que entrena (en dos
// semanas distintas de las ocho anteriores) y los de su plan. Ayudar en otro ejercicio ya es
// trabajar. Si en una de las dos semanas no ha entrenado nada, es un parón y no se dice; ni los
// de una zona que molesta.
func idle(list []session, a asked, hurt []pain, now time.Time) []notice {
	used, worked := map[string]map[int]bool{}, map[string]bool{}
	var trained [2]bool
	for _, x := range list {
		ago := fmtes.DaysBetween(x.Day, fmtes.Day(now))
		for _, e := range x.Exercises {
			ex, _ := lookup(e.Key)
			if len(workingSets(e, ex)) == 0 {
				continue
			}
			if ago < idleDays {
				trained[ago/7] = true
				for _, m := range slices.Concat(ex.Muscles, ex.Secondary) {
					worked[m] = true
				}
				continue
			}
			for _, m := range ex.Muscles {
				if used[m] == nil {
					used[m] = map[int]bool{}
				}
				used[m][ago/7] = true
			}
		}
	}
	if !trained[0] || !trained[1] {
		return nil
	}
	for _, p := range hurt {
		z, _ := zoneOf(p.Zone)
		for _, m := range z.Muscles {
			worked[m] = true
		}
	}
	var names []string
	for _, m := range muscleGroups {
		if m != "cuerpo entero" && !worked[m] && (len(used[m]) >= 2 || a.muscles[m]) {
			names = append(names, strings.ToLower(muscleLabel(m)))
		}
	}
	if len(names) == 0 {
		return nil
	}
	last := len(names) - 1
	tail := " ni " + names[last]
	if len(names) > maxIdle {
		last = maxIdle - 1
		tail = fmt.Sprintf(" y %d grupos más", len(names)-last)
	} else if last == 0 {
		return []notice{{Kind: noticeIdle, Text: fmt.Sprintf("Llevas %d días sin trabajar %s.", idleDays, names[0])}}
	}
	return []notice{{Kind: noticeIdle, Text: fmt.Sprintf("Llevas %d días sin trabajar %s%s.", idleDays, strings.Join(names[:last], ", "), tail)}}
}
