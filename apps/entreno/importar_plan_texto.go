package entreno

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"homeserver/platform/app"
	"homeserver/platform/textx"
)

// La versión en texto de un plan, la que se pega en un chat:
//
//	# Semanas 1 y 2
//	## Torso A
//	Press de banca con mancuernas: 3×6–10 · 20 kg por mano · RIR 3 · codos cerca
//	# Desde la semana 3
//	…
//
// «Desde la semana 3» llega hasta donde empiecen las siguientes. Sin semanas, un solo objetivo
// para todo el plan.

const (
	dash      = `\s*[-–—]\s*`
	planLine  = "Va así: «Press de banca: 3×6–10 · 60 kg · RIR 2»."
	badHeader = "no entiendo estas semanas. Van así: «Semanas 1 y 2», «Semanas 8 a 11», «Semana 12» o «Desde la semana 3»."
)

var (
	reHeading  = lazyRe(`^(#+)\s*(.*)$`)
	reBullet   = lazyRe(`^(?:[-*•]|\d+[.)])\s+`)
	reWeeks    = lazyRe(`(?i)^(desde la semana|semanas?)\s+(\d+)(?:(\s+y\s+|\s+al?\s+|` + dash + `)(\d+))?(?:\s*[:·(—–-]\s*([^)]*)\)?)?$`)
	reExercise = lazyRe(`^(.+?)\s*:\s*(\d+)\s*[x×X]\s*(\d+)(?:(?:` + dash + `|\s+a\s+)(\d+))?\s*(.*)$`)
	rePlanKg   = lazyRe(`(?i)^\+?\s*(\d+(?:[.,]\d+)?)\s*kg\b\s*(.*)$`)
	rePlanWith = lazyRe(`(?i)^(?:con|lastre)\s+(\d+(?:[.,]\d+)?\s*kg(?:\s+(?:por\s+(?:mano|lado|mancuerna)|en\s+(?:cada\s+mano|total)))?)$`) // y nada más: «con 5 kg menos» es una nota
	rePlanRIR  = lazyRe(`(?i)^rir\s*(.*)$`)
	rePlanPct  = lazyRe(`(?i)^(?:al\s+)?(\d+)\s*%$`)
)

// textUnits es lo que puede ir tras las repeticiones, ya plegado y sin el «por lado».
var textUnits = map[string]struct {
	kind  string
	times int
}{"": {"", 1}, "reps": {"reps", 1}, "rep": {"reps", 1}, "repeticiones": {"reps", 1}, "s": {"time", 1}, "seg": {"time", 1}, "segundos": {"time", 1},
	"min": {"time", 60}, "minutos": {"time", 60}, "m": {"distance", 1}, "metros": {"distance", 1}}

func readPlanText(text string) (planFile, error) {
	f := planFile{short: true}
	var spans [][2]int // los tramos, en el orden en que vienen; con un 0, sin final escrito
	sess, prev := -1, -1
	for i, l := range strings.Split(text, "\n") {
		bad := func(msg string) (planFile, error) { return f, app.Bad(fmt.Sprintf("Línea %d: %s", i+1, msg)) }
		l = strings.TrimSpace(strings.ReplaceAll(l, "**", ""))
		if l == "" || strings.HasPrefix(l, "```") || strings.Trim(l, "-–—_*") == "" {
			continue
		}
		if m := reHeading().FindStringSubmatch(l); m != nil {
			title := textx.Line(m[2], 200)
			if w := reWeeks().FindStringSubmatch(title); w != nil {
				from, _ := strconv.Atoi(w[2])
				to, _ := strconv.Atoi(w[4])
				open := strings.HasPrefix(strings.ToLower(w[1]), "desde")
				if !open && w[4] == "" {
					to = from
				}
				if open && w[4] != "" || strings.TrimSpace(w[3]) == "y" && to != from+1 || !open && badWeeks([2]int{from, to}, maxPlanWeeks) || from < 1 || from > maxPlanWeeks {
					return bad(badHeader)
				}
				spans, sess = append(spans, [2]int{from, to}), -1
				if name := textx.Line(w[5], 60); name != "" {
					f.plan.Phases = append(f.plan.Phases, planPhase{name, [2]int{from, to}})
				}
				continue
			}
			words := textx.Words(title)
			switch {
			case len(words) == 0:
				return bad("a este título le falta el nombre.")
			case strings.HasPrefix(words[0], "semana") || words[0] == "desde":
				return bad(badHeader)
			case len(m[1]) == 1 && f.plan.Name == "" && len(spans)+len(f.sessions) == 0:
				f.plan.Name = textx.Line(title, 80)
				continue
			}
			name := textx.Line(title, 60)
			if sess = slices.IndexFunc(f.sessions, func(s fileSession) bool { return fold(s.Name) == fold(name) }); sess < 0 {
				if sess = len(f.sessions); sess == maxPlanSessions {
					return bad(fmt.Sprintf("un plan lleva %d sesiones como mucho.", maxPlanSessions))
				}
				f.sessions = append(f.sessions, fileSession{routine: routine{Name: name}})
			}
			prev = -1
			continue
		}
		it, msg := readPlanLine(reBullet().ReplaceAllString(l, ""))
		switch {
		case it.name == "" && msg == "" && len(spans)+len(f.sessions) == 0:
			continue // charla de antes
		case it.name == "" && msg == "":
			return bad("no lo entiendo. " + planLine)
		case msg != "":
			return bad(msg)
		case sess < 0:
			return bad("antes de los ejercicios va el nombre de su sesión: «## Torso A».")
		}
		it.Goals[0].Weeks = [2]int{1, 0}
		if len(spans) > 0 {
			it.Goals[0].Weeks = spans[len(spans)-1]
		}
		// El mismo ejercicio en otras semanas es otro tramo; uno que aparece después va detrás
		// del que lleva delante.
		items := &f.sessions[sess].items
		n := slices.IndexFunc(*items, func(x fileItem) bool { return fold(x.name) == fold(it.name) })
		if n < 0 {
			if len(*items) == maxPlanItems { // ya: buscar entre miles no acaba
				return bad(fmt.Sprintf("una sesión lleva %d ejercicios como mucho.", maxPlanItems))
			}
			prev++
			*items = slices.Insert(*items, prev, it)
			continue
		}
		prev = n
		was := &(*items)[n]
		if it.kind != "" && was.kind != "" && it.kind != was.kind {
			return bad("este ejercicio iba en otra unidad en las semanas de antes.")
		}
		for _, g := range was.Goals {
			if g.Weeks[0] == it.Goals[0].Weeks[0] {
				return bad("este ejercicio ya está en la sesión para esas semanas.")
			}
		}
		was.Goals = append(was.Goals, it.Goals[0])
		if was.kind == "" {
			was.kind = it.kind
		}
		if was.hand == "" {
			was.hand = it.hand
		}
		was.EachSide = was.EachSide || it.EachSide
		if !strings.Contains(was.Note, it.Note) {
			was.Note = textx.Line(strings.TrimPrefix(was.Note+"; "+it.Note, "; "), maxItemNote)
		}
	}
	if len(f.sessions) == 0 {
		return f, app.Bad("Aquí no veo ningún plan. Pega el JSON, o el texto con sus sesiones («## Torso A») y sus ejercicios.")
	}
	// «Desde la semana 3» acaba donde empieza lo siguiente.
	end := func(w *[2]int) {
		if w[1] != 0 {
			return
		}
		for _, s := range spans {
			if s[0] > w[0] && (w[1] == 0 || s[0] <= w[1]) {
				w[1] = s[0] - 1
			}
		}
	}
	for i := range f.plan.Phases {
		end(&f.plan.Phases[i].Weeks)
	}
	for _, s := range f.sessions {
		if err := s.fault(fmt.Sprintf("Sesión «%s»", s.Name)); err != nil {
			return f, err
		}
		for _, it := range s.items {
			for i := range it.Goals {
				end(&it.Goals[i].Weeks)
			}
		}
	}
	return f, nil
}

// readPlanLine lee un ejercicio. Sin nombre y sin error, la línea no es un ejercicio.
func readPlanLine(l string) (it fileItem, msg string) {
	m := reExercise().FindStringSubmatch(l)
	if m == nil {
		return it, ""
	}
	it.name = textx.Line(m[1], maxExName)
	g := goal{}
	g.Sets, _ = strconv.Atoi(m[2])
	g.Min, _ = strconv.Atoi(m[3])
	g.Max = g.Min
	if m[4] != "" {
		g.Max, _ = strconv.Atoi(m[4])
	}
	parts := strings.Split(m[5], "·")
	unit := fold(parts[0])
	for _, side := range []string{"por lado", "cada lado", "por pierna", "por brazo"} {
		if u, ok := strings.CutSuffix(unit, side); ok {
			unit, it.EachSide = strings.TrimSpace(u), true
		}
	}
	u, ok := textUnits[unit]
	if !ok {
		return it, "no entiendo «" + textx.Line(parts[0], 40) + "». Separa cada cosa con « · ». " + planLine
	}
	it.kind, g.Min, g.Max = u.kind, g.Min*u.times, g.Max*u.times
	var notes []string
	for _, p := range parts[1:] {
		p = textx.Line(p, maxItemNote)
		if with := rePlanWith().FindStringSubmatch(p); with != nil && g.Kg == nil {
			p = with[1]
		}
		kg, rir, pct := rePlanKg().FindStringSubmatch(p), rePlanRIR().FindStringSubmatch(p), rePlanPct().FindStringSubmatch(p)
		switch {
		case p == "":
		case kg != nil && g.Kg == nil:
			v := num(kg[1])
			switch q := " " + fold(kg[2]) + " "; {
			case strings.Contains(q, " mano ") || strings.Contains(q, " lado ") || strings.Contains(q, " mancuerna "):
				it.hand = loadHand
			case q == "  " || strings.Contains(q, " total ") || strings.Contains(q, " barra "):
			default:
				return it, "no entiendo «" + p + "». Los kilos van así: «20 kg» o «20 kg por mano»."
			}
			g.Kg = &v
		case rir != nil:
			n, err := strconv.Atoi(rir[1])
			if err != nil || g.RIR != nil {
				return it, "no entiendo «" + p + "». El RIR es un solo número: «RIR 2»."
			}
			g.RIR = &n
		case pct != nil:
			g.LoadPct, _ = strconv.Atoi(pct[1])
		case strings.Contains(" "+fold(p)+" ", " kg ") && g.Kg == nil && strings.IndexAny(strings.TrimLeft(p, "+ "), "0123456789") == 0:
			return it, "no entiendo «" + p + "». Los kilos son un solo número: «20 kg»."
		case slices.Contains([]string{"por lado", "cada lado", "repeticiones por lado"}, fold(p)):
			it.EachSide = true
		default:
			notes = append(notes, p)
		}
	}
	it.Note, it.Goals = textx.Line(strings.Join(notes, " · "), maxItemNote), []goal{g}
	return it, g.fault()
}
