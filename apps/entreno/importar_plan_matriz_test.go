package entreno

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"homeserver/platform/apptest"
)

// revEx es lo que lleva cada sesión de los planes de estas pruebas; las que sustituyen a otra, lo suyo.
var revEx = map[string]string{"A": "Press de banca", "T": "Press de banca", "T1": "Press de banca", "B": "Sentadilla", "P": "Sentadilla", "P1": "Sentadilla",
	"C": "Peso muerto", "Z": "Peso muerto", "T2": "Curl con barra", "D": "Curl con barra", "P2": "Dumbbell row"}

// revPlan es un plan de 8 semanas desde la que se diga. Los días, solo en JSON.
func revPlan(text bool, from int, order string, names []string, days []int) string {
	if text {
		out := fmt.Sprintf("# Revisado\n# Desde la semana %d\n", from)
		for _, n := range names {
			out += fmt.Sprintf("## %s\n%s: 3×8–10\n", n, revEx[n])
		}
		return out
	}
	var list []string
	for i, n := range names {
		s := planSes(n, planEx(revEx[n], fmt.Sprintf("%d,8", from)))
		if days != nil {
			s = strings.Replace(s, "{", fmt.Sprintf(`{"dias":[%d],`, days[i]), 1)
		}
		list = append(list, s)
	}
	return strings.Replace(planDoc(list...), `"semanas":8`, fmt.Sprintf(`"semanas":8,"orden":%q`, order), 1)
}

// Revisar un plan, de todas las formas: esta semana sigue como iba o la vista previa lo dice, la
// revisión empieza por donde toca y traerla otra vez no cambia nada.
func TestImportRevisionMatrix(t *testing.T) {
	const stays, now = "se queda como estaba", "valen ya"
	abc, mwf := []string{"A", "B", "C"}, []int{1, 3, 5}
	kinds := []struct {
		name  string
		names []string
		days  []int
	}{
		{"más, todas nuevas", []string{"T1", "P1", "T2", "P2"}, []int{1, 2, 4, 5}},
		{"una más", []string{"A", "B", "C", "D"}, []int{1, 2, 4, 5}},
		{"menos", []string{"A", "C"}, []int{1, 5}},
		{"renombradas", []string{"T", "P", "Z"}, mwf},
		{"renombradas dos", []string{"A", "P", "Z"}, mwf},
		{"iguales", abc, mwf},
	}
	modes := []struct {
		name     string
		order    string
		had, has bool // con días, antes y en la revisión
	}{
		{"secuencia", orderSequence, false, false},
		{"secuencia con días", orderSequence, true, true},
		{"por días", orderDays, true, true},
		{"sin días a con días", orderSequence, false, true},
		{"con días a sin días", orderSequence, true, false},
		{"por días a sin días", orderDays, true, false},
	}
	whens := []struct {
		name, day string
		from      int
		missed    bool // el lunes no se hizo la suya
	}{
		{"desde la siguiente", "2026-11-11", 3, false},
		{"desde la siguiente, sin el lunes", "2026-11-11", 3, true},
		{"desde esta", "2026-11-11", 2, false},
		{"desde esta, el lunes", "2026-11-09", 2, true},
	}
	for _, when := range whens {
		for _, mode := range modes {
			t.Run(when.name+", "+mode.name, func(t *testing.T) {
				t.Parallel()
				e, n := newWebEnv(t), 0
				for _, kind := range kinds {
					for _, text := range []bool{false, true} {
						if text && mode.had != mode.has {
							continue // el texto no dice los días: es como otra
						}
						n++
						user := fmt.Sprintf("u%d", n)
						fail := func(format string, a ...any) {
							t.Helper()
							t.Errorf("%s, texto %v: %s", kind.name, text, fmt.Sprintf(format, a...))
						}
						dated := func(ok bool, days []int) []int {
							if ok {
								return days
							}
							return nil
						}
						do := func(day, name string) { e.did(user, day, revEx[name]+" 3x8 40kg") }
						e.at("2026-11-02")
						uid := ""
						save := func(text string) (effects string, changes []string) {
							t.Helper()
							d, err := e.svc.importPlan(t.Context(), user, text, planForm{target: uid})
							if err != nil {
								t.Fatal(err)
							}
							v := (&web{svc: e.svc}).viewPlan(d)
							return strings.Join(v.Effects, "\n"), v.Changes
						}
						save(revPlan(false, 1, mode.order, abc, dated(mode.had, mwf)))
						if p, _ := e.svc.store.activePlan(t.Context(), user); p != nil {
							uid = p.UID
						}
						for i, day := range []string{"2026-11-02", "2026-11-04", "2026-11-06"} {
							do(day, abc[i])
						}
						last := "C"
						if !when.missed {
							do("2026-11-09", "A")
							last = "A"
						}
						e.at(when.day)
						// lo que queda de semana, del día en que se importa al domingo
						left := 7 - (int(apptest.Day(when.day).Weekday())+6)%7
						week := func() (out []string) {
							t.Helper()
							pr, err := e.svc.program(t.Context(), user, e.svc.now())
							if err != nil {
								t.Fatal(err)
							}
							d, err := e.svc.planDue(t.Context(), user, pr, e.svc.now())
							if err != nil {
								t.Fatal(err)
							}
							for i, r := range d.days[:left] {
								if r == nil || i == 0 && d.free {
									out = append(out, "-")
								} else {
									out = append(out, r.Name)
								}
							}
							return out
						}
						before := week()
						rev := revPlan(text, when.from, mode.order, kind.names, dated(mode.has, kind.days))
						says, _ := save(rev)
						after := week()
						again := func() {
							t.Helper()
							same := week()
							if _, changes := save(rev); len(changes) > 0 {
								fail("otra vez, no es igual: %v", changes)
							}
							if got := week(); !slices.Equal(got, same) {
								fail("otra vez: %v, y era %v", got, same)
							}
						}
						again()
						// first es por la que empieza la revisión: la primera o, si va por turnos, la que sigue a la última hecha.
						first := func(last string) string {
							byDay := mode.order == orderDays && (!text && mode.has || text && slices.Contains(kind.names, "A"))
							if byDay {
								return kind.names[0]
							}
							if i := slices.Index(kind.names, last); i >= 0 {
								return kind.names[(i+1)%len(kind.names)]
							}
							for _, x := range abc[slices.Index(abc, last)+1:] {
								if slices.Contains(kind.names, x) {
									return x
								}
							}
							return kind.names[0]
						}
						if when.from == 3 {
							same := slices.Equal(before, after)
							if strings.Contains(says, stays) != same || strings.Contains(says, now) == same {
								fail("esta semana: %v, y era %v; la vista previa no lo dice", after, before)
							}
							// Solo cambia si los días o el orden de las que siguen ya no son los mismos.
							moved := !text && mode.name != "secuencia" && slices.Contains(kind.names, "A") || mode.order == orderDays && when.missed
							if !same && !moved {
								fail("esta semana: %v, y era %v", after, before)
							}
						} else {
							if strings.Contains(says, stays) {
								fail("dice que esta semana no cambia")
							}
							for _, name := range after {
								if name != "-" && !slices.Contains(kind.names, name) {
									fail("se mezclan: %v", after)
								}
							}
							if when.missed && after[0] != first(last) {
								fail("empieza por %v", after)
							}
						}
						// Se hace lo que toca y llega el lunes.
						for i, name := range after {
							if name != "-" {
								do(apptest.Day(when.day).AddDate(0, 0, i).Format(time.DateOnly), name)
								last = name
							}
						}
						e.at("2026-11-16")
						left = 7
						monday := week()
						if want := first(last); monday[0] != want {
							fail("tras %s, el lunes: %v, y no %s", last, monday, want)
						}
						for _, name := range monday {
							if name != "-" && !slices.Contains(kind.names, name) {
								fail("sigue alguna quitada: %v", monday)
							}
						}
						again()
					}
				}
			})
		}
	}
}

// shown es lo que dice la vista previa al guardar un plan y, de hoy en adelante, lo que toca.
func (e *webEnv) shown(text, target string) (body, week string) {
	e.t.Helper()
	body = e.planUpload("ana", text, "", target)
	e.planSaved("ana", formOfPlan(body, text))
	return body, strings.TrimSpace(weekNames(e.today("ana")))
}

// Los días nuevos de las sesiones que siguen valen desde que se guarda, y se dice qué toca.
func TestImportMovedDays(t *testing.T) {
	const stays = "se queda como estaba"
	abc := revPlan(false, 1, orderDays, []string{"A", "B", "C"}, []int{1, 3, 5})
	for name, c := range map[string]struct {
		day        string
		names      []string
		days       []int
		says, week string
	}{
		"una menos": {"2026-11-11", []string{"A", "B"}, []int{1, 5},
			"Hasta la semana 2 los ejercicios son los de antes, pero los días y el orden nuevos valen ya: el viernes, B.", "- - B - - A -"},
		"ya no queda nada": {"2026-11-14", []string{"A", "B"}, []int{1, 4}, "", "- - A - - B -"},
		"no queda nada, y quedaba": {"2026-11-13", []string{"A", "C"}, []int{1, 3},
			"los días y el orden nuevos valen ya: hasta entonces no queda ninguna.", "- - - A - C -"},
		"antes de empezar": {"2026-10-28", []string{"A", "B"}, []int{1, 5},
			"Hasta la semana 2 los ejercicios son los de antes, pero los días y el orden nuevos valen ya: el lunes, A; el viernes, B.", ""},
	} {
		t.Run(name, func(t *testing.T) {
			e := newWebEnv(t)
			e.at(c.day)
			_, list := e.importPlan("ana", abc)
			body, week := e.shown(revPlan(false, 3, orderDays, c.names, c.days), list[0].Plan)
			if c.says == "" {
				c.says = "Hasta la semana 2, se queda como estaba."
			} else if strings.Contains(body, stays) {
				t.Error("dice que no cambia")
			}
			wants(t, body, c.says)
			if c.week != "" && week != c.week {
				t.Error(week)
			}
		})
	}
}

// Una revisión que empieza más tarde, corregida o sacada y vuelta a traer.
func TestImportRevisionAgain(t *testing.T) {
	for _, text := range []bool{false, true} {
		e := newWebEnv(t)
		e.at("2026-11-02")
		_, list := e.importPlan("ana", revPlan(false, 1, orderSequence, []string{"A", "B", "C"}, nil))
		e.did("ana", "2026-11-09", "Press de banca 3x8 40kg")
		e.at("2026-11-11")
		// Desde la quinta: hasta entonces siguen las de antes, también si se trae lo que saca la app.
		tpz := []string{"T", "P", "Z"}
		e.shown(revPlan(text, 5, orderSequence, tpz, nil), list[0].Plan)
		p, _ := e.svc.store.activePlan(t.Context(), "ana")
		all, _ := e.svc.store.routines(t.Context(), "ana")
		out, err := exportPlan(*p, all, nil)
		if err != nil {
			t.Fatal(err)
		}
		e.shown(string(out), list[0].Plan)
		e.at("2026-11-23")
		if got := strings.TrimSpace(weekNames(e.today("ana"))); got != "B C A B C A B" {
			t.Error(text, "en la cuarta:", got)
		}
		// Y corregida para empezar ya, no se mezclan.
		e.at("2026-11-11")
		rev := revPlan(text, 2, orderSequence, tpz, nil)
		if _, got := e.shown(rev, list[0].Plan); got != "P Z T P Z T P" {
			t.Error(text, "desde esta:", got)
		}
		body, got := e.shown(rev, list[0].Plan)
		if wants(t, body, "Nada: es igual"); got != "P Z T P Z T P" {
			t.Error(text, "otra vez:", got)
		}
		// Si en la corregida solo siguen las que ya estaban, las quitadas acaban la semana, y se dice.
		e.importPlan("luis", revPlan(false, 1, orderSequence, []string{"A", "B"}, nil))
		e.importPlan("luis", revPlan(false, 3, orderSequence, []string{"A"}, nil))
		body, _ = e.importPlan("luis", revPlan(false, 1, orderSequence, []string{"A"}, nil))
		wants(t, body, "Lo que quitaste para más adelante sigue hasta entonces: B.")
	}
}

// Sesiones sin día en un plan que los usa: se dice cuándo tocarán.
func TestImportSessionsWithoutDay(t *testing.T) {
	e := newWebEnv(t)
	e.at("2026-11-02")
	body, week := e.shown(revPlan(false, 1, orderDays, []string{"A", "B"}, nil), "")
	if wants(t, body, "ninguna sesión dice el suyo: van una detrás de otra."); week != "A B A B A B A" {
		t.Error(week)
	}
	for order, says := range map[string]string{
		orderDays:     "«B» no tiene día y el plan va por días: no te saldrá sola, ábrela tú.",
		orderSequence: "Hay sesiones sin día: el plan solo toca los que dicen las demás, lunes y jueves.",
	} {
		text := strings.Replace(revPlan(false, 1, order, []string{"A", "B", "C"}, []int{4, 2, 1}), `"dias":[2],`, "", 1)
		wants(t, e.planUpload("ana", text, "", ""), says)
	}
}
