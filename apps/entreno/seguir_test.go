package entreno

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"os/exec"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"homeserver/platform/apptest"
)

// cycle es un plan inventado: dos semanas de vuelta con la carga puesta, dos subiendo, una de
// descarga y una última. Torso los lunes, Pierna los miércoles y Extra, opcional, los viernes.
func cycle(from string) (plan, []routine) {
	g := func(a, b, sets, min, max int, kg float64, rir int) goal {
		x := goal{Weeks: [2]int{a, b}, Sets: sets, Min: min, Max: max}
		if kg > 0 {
			x.Kg = &kg
		}
		if rir >= 0 {
			x.RIR = &rir
		}
		return x
	}
	less := func(a, pct int) goal { x := g(a, a, 2, 6, 6, 0, 4); x.LoadPct = pct; return x }
	return plan{ID: "prueba", Name: "Ciclo de prueba", From: from, Weeks: 6, Order: orderSequence,
			Phases: []planPhase{{"Vuelta", [2]int{1, 2}}, {"Fuerza", [2]int{3, 4}}, {"Descarga", [2]int{5, 5}}, {"Final", [2]int{6, 6}}}},
		[]routine{
			{Slot: "torso", Name: "Torso", Days: []int{1}, Mobility: []warmLine{{Name: "Colgarse de la barra", Amount: "30 s"}, {Name: "Comba"}}, Items: []routineItem{
				{Key: "bench_press", RestSec: 150, Goals: []goal{g(1, 2, 3, 8, 10, 40, 3), g(3, 4, 4, 6, 8, 50, 2), less(5, 90), g(6, 6, 3, 4, 6, 0, 1)}},
				{Key: "lat_pulldown", RestSec: 60, Group: "1", Goals: []goal{g(1, 4, 3, 8, 10, 0, 2), less(5, 90)}},
				{Key: "dumbbell_row", RestSec: 60, Group: "1", EachSide: true, Goals: []goal{g(1, 6, 3, 10, 15, 20, -1)}}}},
			{Slot: "pierna", Name: "Pierna", Days: []int{3}, Items: []routineItem{
				{Key: "back_squat", RestSec: 180, Goals: []goal{g(1, 4, 3, 5, 7, 60, 2), less(5, 80), g(6, 6, 3, 5, 5, 0, 1)}}}},
			{Slot: "extra", Name: "Extra", Days: []int{5}, Optional: true, Items: []routineItem{
				{Key: "hollow_hold", RestSec: 45, Goals: []goal{g(2, 6, 3, 30, 45, 0, -1)}}}},
		}
}

// follow guarda el plan y lo sigue.
func (e *webEnv) follow(owner string, p plan, list []routine) string {
	e.t.Helper()
	uid, err := e.svc.store.savePlan(e.t.Context(), owner, p, list)
	if err != nil {
		e.t.Fatal(err)
	}
	return uid
}

// at pone la hora.
func (e *webEnv) at(day string) {
	now := apptest.Day(day).Add(19 * time.Hour)
	e.svc.now = func() time.Time { return now }
}

func (e *webEnv) did(owner, day, text string) {
	e.t.Helper()
	res, err := e.svc.record(e.t.Context(), owner, text, apptest.Day(day).Add(18*time.Hour), "web")
	if err != nil || len(res.Unknown) > 0 {
		e.t.Fatal(day, text, res.Unknown, err)
	}
}

// weekNames son las sesiones de la semana que da today.get, «-» si no hay.
func weekNames(d getOut) string {
	by := map[string]string{"": "-"}
	for _, r := range d.Routines {
		by[r.ID] = r.Name
	}
	var out []string
	for _, x := range d.Week {
		out = append(out, by[x.RoutineID])
	}
	return strings.Join(out, " ")
}

func TestPlanTurn(t *testing.T) {
	p, list := cycle("2027-01-04")
	for day, want := range map[string]string{
		"2026-12-30": "Semana 1 de 6 · Vuelta · Empieza el lunes 4 de enero", "2027-01-03": "Semana 1 de 6 · Vuelta · Empieza el lunes 4",
		"2027-01-04": "Semana 1 de 6 · Vuelta", "2027-01-24": "Semana 3 de 6 · Fuerza", "2027-02-14": "Semana 6 de 6 · Final", "2027-02-15": "Plan acabado",
	} {
		if got := p.turn(apptest.Day(day)).text(apptest.Day(day)); got != want {
			t.Errorf("%s: %q", day, got)
		}
	}
	on := func(week int) (out []string) {
		for _, r := range list {
			for _, it := range r.on(p.turn(p.start(week))).Items {
				out = append(out, it.Key+" "+aimText(it))
			}
		}
		return out
	}
	for week, want := range map[int][]string{
		1: {"bench_press 3 × 8–10 · 40 kg · RIR 3", "lat_pulldown 3 × 8–10 · RIR 2", "dumbbell_row 3 × 10–15 por lado · 20 kg", "back_squat 3 × 5–7 · 60 kg · RIR 2"},
		5: {"bench_press 2 × 6 · al 90 % · RIR 4", "lat_pulldown 2 × 6 · al 90 % · RIR 4", "dumbbell_row 3 × 10–15 por lado · 20 kg", "back_squat 2 × 6 · al 80 % · RIR 4", "hollow_hold 3 × 30–45 s"},
		// Acabado: lo último que no fuera descarga, sin lo que ya no tocaba entonces.
		7: {"bench_press 3 × 4–6 · RIR 1", "dumbbell_row 3 × 10–15 por lado · 20 kg", "back_squat 3 × 5 · RIR 1", "hollow_hold 3 × 30–45 s"},
	} {
		if got := on(week); !slices.Equal(got, want) {
			t.Errorf("semana %d: %q", week, got)
		}
	}
	// Un plan que acaba en descarga sigue con lo de antes de ella.
	end := routine{Items: []routineItem{{Key: "x", Goals: list[0].Items[1].Goals}}}
	if got := end.on(p.turn(p.start(9))).Items; len(got) != 1 || got[0].Sets != 3 || got[0].goal.LoadPct != 0 {
		t.Errorf("tras la descarga: %+v", got)
	}
	if len(list[0].Items) != 3 || list[0].Items[0].Sets != 0 {
		t.Error("on cambia la rutina")
	}
}

// En secuencia toca la siguiente a la última hecha; los días solo las reparten.
func TestPlanSequence(t *testing.T) {
	const torso, pierna = "Bench press 3x8 40kg\nLat machine 3x8 40kg\nDumbbell row 3x10 20kg", "Squat 3x5 60kg"
	for _, c := range []struct {
		name, today string
		done        map[string]string // qué se hizo
		want        string            // desde hoy, siete días
	}{
		{"antes de empezar, la primera, y nada antes de ese día", "2026-10-31", nil, "- - Torso - Pierna - -"},
		{"el primer día", "2026-11-02", nil, "Torso - Pierna - - - -"},
		{"lo de antes del plan no cuenta", "2026-11-02", map[string]string{"2026-10-30": torso}, "Torso - Pierna - - - -"},
		{"saltado el lunes, sigue tocando", "2026-11-04", nil, "Torso - - - - Pierna -"},
		{"hecha, hoy no es día", "2026-11-03", map[string]string{"2026-11-02": torso}, "- Pierna - - - - Torso"},
		{"lo de hoy no cambia al acabarlo", "2026-11-02", map[string]string{"2026-11-02": torso}, "Torso - Pierna - - - -"},
		{"a medias manda la empezada", "2026-11-03", map[string]string{"2026-11-02": torso, "2026-11-03": "Bench press 1x8 40kg"}, "Torso Pierna - - - - Torso"},
		{"con una suelta no se da por hecha", "2026-11-03", map[string]string{"2026-11-02": "Bench press 3x8 40kg"}, "- Torso - - - - Pierna"},
		{"dos el mismo día", "2026-11-03", map[string]string{"2026-11-02": torso + "\n" + pierna}, "- Torso - - - - Pierna"},
		{"algo que no es del plan no la mueve", "2026-11-04", map[string]string{"2026-11-02": torso, "2026-11-03": "Deadlift 3x5 80kg"}, "Pierna - - - - Torso -"},
		{"la opcional, en su turno y en su día", "2026-11-13", map[string]string{"2026-11-09": torso, "2026-11-11": pierna}, "Extra - - Torso - Pierna -"},
		{"una semana sin ir", "2026-11-18", map[string]string{"2026-11-02": torso}, "Pierna - Extra - - Torso -"},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newWebEnv(t)
			e.at(c.today)
			for day, text := range c.done {
				e.did("ana", day, text)
			}
			e.follow("ana", first(cycle("2026-11-02")), second(cycle("2026-11-02")))
			if got := weekNames(e.today("ana")); got != c.want {
				t.Errorf("%s, y no %s", got, c.want)
			}
		})
	}
}

func first(p plan, _ []routine) plan       { return p }
func second(_ plan, l []routine) []routine { return l }

// Por días manda el calendario: los demás no toca nada.
func TestPlanByDays(t *testing.T) {
	e := newWebEnv(t)
	p, list := cycle("2026-11-02")
	p.Order = orderDays
	e.at("2026-11-10") // martes de la semana 2
	e.follow("ana", p, list)
	d := e.today("ana")
	if got := weekNames(d); got != "- Pierna - Extra - - Torso" || d.Plan == nil || d.Plan.Week != 2 {
		t.Fatalf("%s %+v", got, d.Plan)
	}
	if _, body := e.get("/gimnasio", "ana"); !strings.Contains(body, "Hoy no toca nada") || !strings.Contains(body, "Lo siguiente: Pierna, mañana.") || !strings.Contains(body, ">Torso</a>") {
		t.Error("el gimnasio no lo dice")
	}
	if code, body := e.get("/", "ana"); code != 200 || !strings.Contains(body, "Hoy no toca nada") || !strings.Contains(body, "Semana 2 de 6 · Vuelta") {
		t.Error("el inicio no lo dice")
	}
	if lines, err := e.svc.todayLines(t.Context(), "ana", e.svc.now()); err != nil || strings.Contains(strings.Join(lines, "\n"), "Torso") {
		t.Errorf("la agenda de hoy: %q %v", lines, err)
	}
	// Aun así se puede hacer otra, y desde entonces es la de hoy.
	e.did("ana", "2026-11-10", "Squat 1x5 60kg")
	if got := weekNames(e.today("ana")); !strings.HasPrefix(got, "Pierna Pierna ") {
		t.Errorf("empezada: %s", got)
	}
}

func TestPlanLoads(t *testing.T) {
	p, list := cycle("2026-11-02")
	bench, row, lat, squat := list[0].Items[0], list[0].Items[2], list[0].Items[1], list[1].Items[0]
	ex := exercise{Key: "bench_press", Name: "Press", Kind: "reps", Step: 2.5}
	rir := func(n int) *int { return &n }
	past := func(day string, kg float64, reps int, r *int) done {
		return done{Day: apptest.Day(day), Entry: exerciseLog{Sets: []setLog{{Reps: reps, Kg: kg, RIR: r}, {Reps: reps, Kg: kg, RIR: r}, {Reps: reps, Kg: kg, RIR: r}}}}
	}
	old := past("2026-10-20", 70, 8, rir(2))
	for _, c := range []struct {
		name  string
		it    routineItem
		today string
		past  []done
		kg    float64
		reps  int
		says  string
	}{
		{"la primera, la del plan aunque antes levantara más", bench, "2026-11-02", []done{old}, 40, 8, "El plan empieza con 40 kg: busca 8–10 repeticiones dejando 3 en reserva."},
		{"después, progresión", bench, "2026-11-09", []done{past("2026-11-02", 40, 10, rir(3)), old}, 42.5, 8, "sube a 42,5 kg"},
		{"y si no llega, más repeticiones", bench, "2026-11-09", []done{past("2026-11-02", 40, 8, rir(3)), old}, 40, 9, "Misma carga"},
		{"tramo nuevo, la del plan si es mayor", bench, "2026-11-16", []done{past("2026-11-09", 42.5, 8, rir(3)), old}, 50, 6, "Objetivo nuevo, con 50 kg: busca 6–8 repeticiones dejando 2 en reserva."},
		{"o la suya si ya va por encima", bench, "2026-11-16", []done{past("2026-11-09", 55, 10, rir(3)), old}, 57.5, 6, "sube a 57,5 kg"},
		{"en la descarga, un tanto por ciento", bench, "2026-11-30", []done{past("2026-11-23", 52.5, 8, rir(2)), old}, 47.5, 6, "Esta semana, el 90 % de lo último (52,5 kg). Hoy no se sube."},
		{"también la segunda vez en ella", bench, "2026-12-02", []done{past("2026-11-30", 47.5, 6, rir(4)), past("2026-11-23", 52.5, 8, rir(2))}, 47.5, 6, "el 90 %"},
		{"la descarga no cuenta como bajada", bench, "2026-12-07", []done{past("2026-11-30", 47.5, 6, rir(4)), past("2026-11-23", 52.5, 8, rir(2))}, 55, 4, "sube a 55 kg"},
		{"lo que costó entonces no es un fallo ahora", bench, "2026-12-07", []done{past("2026-11-23", 52.5, 3, rir(0))}, 52.5, 4, "Objetivo nuevo, con la misma carga: busca 4–6 repeticiones dejando 1 en reserva."},
		{"sin haber hecho nada, la descarga no inventa kilos", lat, "2026-11-30", nil, 0, 6, "suave"},
		{"sin carga en el plan, lo de antes vale", lat, "2026-11-02", []done{past("2026-10-20", 45, 10, rir(2))}, 47.5, 8, "sube a 47,5 kg"},
		{"y la primera de todas, la que elija", lat, "2026-11-02", nil, 0, 8, "Primera vez"},
		{"sin RIR, no se habla de él", row, "2026-11-02", nil, 20, 10, "El plan empieza con 20 kg: busca 10–15 repeticiones por lado."},
		{"ni se decide con él", row, "2026-11-09", []done{past("2026-11-02", 20, 15, rir(0))}, 22.5, 10, "Llegaste a 15 en todas las series: sube a 22,5 kg y vuelve a 10."},
		{"saltarse el primer tramo no salta la carga del segundo", bench, "2026-11-16", []done{old}, 50, 6, "El plan empieza con 50 kg"},
	} {
		r := routine{Items: []routineItem{c.it}}.on(p.turn(apptest.Day(c.today)))
		got, says, stuck := r.turn.progress(r.Items[0], ex, c.past)
		if got.Kg != c.kg || got.Reps != c.reps || !strings.Contains(says, c.says) || stuck != 0 || (got.RIR == nil) != r.Items[0].NoRIR || got.RIR == nil && strings.Contains(says, "RIR") {
			t.Errorf("%s: %+v %q %v", c.name, got, says, stuck)
		}
	}
	// Un tramo que pide menos kilos que el anterior es una bajada a propósito: manda, y se sigue desde ahí.
	g := func(a, b int, kg float64) goal {
		return goal{Weeks: [2]int{a, b}, Sets: 3, Min: 8, Max: 10, Kg: &kg, RIR: rir(2)}
	}
	light := goal{Weeks: [2]int{3, 3}, Sets: 2, Min: 8, Max: 8, LoadPct: 60}
	for _, c := range []struct {
		name     string
		goals    []goal
		assisted bool
		today    string
		past     []done
		kg       float64
		says     string
	}{
		{"baja", []goal{g(1, 2, 70), g(3, 6, 55)}, false, "2026-11-16", []done{past("2026-11-09", 72.5, 8, rir(2)), old}, 55, "Objetivo nuevo, con 55 kg"},
		{"y se progresa desde ahí", []goal{g(1, 2, 70), g(3, 6, 55)}, false, "2026-11-18", []done{past("2026-11-16", 55, 10, rir(2)), past("2026-11-09", 72.5, 8, rir(2))}, 57.5, "sube a 57,5 kg"},
		{"baja tras una descarga", []goal{g(1, 2, 70), light, g(4, 6, 55)}, false, "2026-11-23", []done{past("2026-11-16", 42.5, 8, rir(4)), past("2026-11-09", 72.5, 8, rir(2))}, 55, "Objetivo nuevo, con 55 kg"},
		{"igual, la suya", []goal{g(1, 2, 70), g(3, 6, 70)}, false, "2026-11-16", []done{past("2026-11-09", 72.5, 8, rir(2))}, 72.5, "Misma carga"},
		{"sube menos de lo que lleva, la suya", []goal{g(1, 2, 60), g(3, 6, 65)}, false, "2026-11-16", []done{past("2026-11-09", 72.5, 8, rir(2))}, 72.5, "Misma carga"},
		{"baja aunque falte a esa semana: la siguiente igual", []goal{g(1, 2, 70), g(3, 3, 60), g(4, 6, 60)}, false, "2026-11-23", []done{past("2026-11-09", 72.5, 8, rir(2)), old}, 60, "Objetivo nuevo, con 60 kg"},
		{"o la siguiente algo más", []goal{g(1, 2, 72.5), g(3, 3, 60), g(4, 6, 62.5)}, false, "2026-11-23", []done{past("2026-11-09", 72.5, 8, rir(2)), old}, 62.5, "Objetivo nuevo, con 62,5 kg"},
		{"y hecha la bajada, lo suyo de entonces", []goal{g(1, 2, 72.5), g(3, 3, 60), g(4, 6, 60)}, false, "2026-11-23", []done{past("2026-11-16", 62.5, 8, rir(2)), past("2026-11-09", 72.5, 8, rir(2))}, 62.5, "Misma carga"},
		{"una bajada que no llegó a tocar y vuelve a lo mismo", []goal{g(1, 2, 70), g(3, 3, 60), g(4, 6, 70)}, false, "2026-11-23", []done{past("2026-11-09", 80, 8, rir(2))}, 80, "Misma carga"},
		{"con ayuda, igual si falta", []goal{g(1, 2, 20), g(3, 3, 35), g(4, 6, 30)}, true, "2026-11-23", []done{past("2026-11-09", 15, 8, rir(2))}, 30, "Objetivo nuevo, con 30 kg"},
		{"con ayuda, más es bajar", []goal{g(1, 2, 20), g(3, 6, 35)}, true, "2026-11-16", []done{past("2026-11-09", 15, 8, rir(2))}, 35, "Objetivo nuevo, con 35 kg"},
		{"y menos, no", []goal{g(1, 2, 35), g(3, 6, 30)}, true, "2026-11-16", []done{past("2026-11-09", 15, 8, rir(2))}, 15, "Misma carga"},
	} {
		x := ex
		x.Assisted = c.assisted
		r := routine{Items: []routineItem{{Key: "bench_press", Goals: c.goals}}}.on(p.turn(apptest.Day(c.today)))
		if got, says, _ := r.turn.progress(r.Items[0], x, c.past); got.Kg != c.kg || !strings.Contains(says, c.says) {
			t.Errorf("%s: %+v %q", c.name, got, says)
		}
	}
	// Sin carga, las repeticiones del tramo nuevo; después, como siempre.
	chin := routine{Items: []routineItem{{Key: "pull_up", Goals: []goal{{Weeks: [2]int{1, 2}, Sets: 4, Min: 10, Max: 12, RIR: rir(2)}, {Weeks: [2]int{3, 6}, Sets: 4, Min: 5, Max: 6, RIR: rir(2)}}}}}
	for _, c := range []struct {
		today string
		past  []done
		reps  int
		says  string
	}{
		{"2026-11-16", []done{past("2026-11-09", 0, 12, rir(2))}, 6, "Objetivo nuevo: busca 5–6 repeticiones dejando 2 en reserva. Si te sobra, añade peso."},
		{"2026-11-18", []done{past("2026-11-16", 0, 6, rir(2)), past("2026-11-09", 0, 12, rir(2))}, 7, "hoy un poco más"},
		{"2026-11-09", []done{past("2026-11-02", 0, 12, rir(2))}, 13, "hoy un poco más"},
	} {
		r := chin.on(p.turn(apptest.Day(c.today)))
		if got, says, _ := r.turn.progress(r.Items[0], ex, c.past); got.Reps != c.reps || got.Kg != 0 || !strings.Contains(says, c.says) {
			t.Errorf("sin carga, %s: %+v %q", c.today, got, says)
		}
	}
	// Lo que no llegaba al mínimo de un tramo de menos repeticiones no fue un salto fallido.
	wide := []goal{{Weeks: [2]int{1, 2}, Sets: 3, Min: 5, Max: 6, RIR: rir(2)}, {Weeks: [2]int{3, 6}, Sets: 3, Min: 10, Max: 15, RIR: rir(2)}}
	for reps, want := range map[int]float64{6: 15, 3: 10} {
		r := routine{Items: []routineItem{{Key: "face_pull", Goals: wide}}}.on(p.turn(apptest.Day("2026-11-20")))
		if got, says, _ := r.turn.progress(r.Items[0], exercise{Kind: "reps", Step: 5}, []done{past("2026-11-18", 10, 15, rir(2)), past("2026-11-09", 15, reps, rir(2)), past("2026-11-04", 10, 6, rir(2))}); got.Kg != want {
			t.Errorf("tras %d en otro tramo: %+v %q", reps, got, says)
		}
	}
	// Estancarse se cuenta dentro de un tramo: tres veces costando y sin mejorar.
	hard := []done{past("2026-11-18", 60, 5, rir(1)), past("2026-11-11", 60, 5, rir(1)), past("2026-11-04", 60, 5, rir(1))}
	r := routine{Items: []routineItem{squat}}.on(p.turn(apptest.Day("2026-11-25")))
	if got, _, stuck := r.turn.progress(r.Items[0], ex, hard); stuck != fewerSets || got.Kg != 55 {
		t.Errorf("no se ve estancado: %+v", got)
	}
	r = routine{Items: []routineItem{squat}}.on(p.turn(apptest.Day("2026-12-07")))
	if _, says, stuck := r.turn.progress(r.Items[0], ex, hard); stuck != 0 {
		t.Errorf("estancado con otro objetivo: %q", says)
	}
}

// Con ayuda, más kilos es más fácil: en la descarga no se quitan, y al estancarse se añaden.
func TestPlanAssisted(t *testing.T) {
	p, _ := cycle("2026-11-02")
	ex, _ := lookup("assisted_pull_up")
	did := func(day string, reps int) done {
		return done{Day: apptest.Day(day), Entry: exerciseLog{Sets: rep(3, reps, 40, nil)}}
	}
	stuck := []done{did("2026-11-13", 6), did("2026-11-11", 6), did("2026-11-09", 6)}
	for _, c := range []struct {
		name string
		next goal // desde la semana 3
		day  string
		past []done
		kg   float64
		says string
	}{
		{"descarga", goal{LoadPct: 60}, "2026-11-16", []done{did("2026-11-09", 8)}, 40, "con la misma ayuda que la última vez (40 kg)"},
		{"estancado", goal{}, "2026-11-15", stuck, 45, "sube la ayuda a 45 kg, con las mismas series"},
		{"tramo nuevo con menos ayuda", goal{Kg: new(20.0)}, "2026-11-16", []done{did("2026-11-09", 10)}, 20, "Objetivo nuevo, con 20 kg"},
		{"y con más de la que ya necesita", goal{Kg: new(45.0)}, "2026-11-16", []done{did("2026-11-09", 10)}, 35, "baja la ayuda a 35 kg"},
	} {
		c.next.Weeks, c.next.Sets, c.next.Min, c.next.Max = [2]int{3, 6}, 3, 8, 10
		r := routine{Items: []routineItem{{Key: ex.Key, Goals: []goal{{Weeks: [2]int{1, 2}, Sets: 3, Min: 8, Max: 10}, c.next}}}}.on(p.turn(apptest.Day(c.day)))
		if got, says, _ := r.turn.progress(r.Items[0], ex, c.past); got.Kg != c.kg || got.Reps != 8 || !strings.Contains(says, c.says) {
			t.Errorf("%s: %+v %q", c.name, got, says)
		}
	}
}

// El contrato con la app, y que sin plan no cambia nada.
func TestPlanTodayOp(t *testing.T) {
	e := newWebEnv(t)
	routinesFor(t, e.svc, "ana")
	routinesFor(t, e.svc, "luis")
	before, luis := e.op("ana", "today.get", obj{}, 200, nil), e.op("luis", "today.get", obj{}, 200, nil)
	if strings.Contains(before, `"plan"`) || strings.Contains(before, "in_plan") || strings.Contains(before, "each_side") {
		t.Fatal("sale algo del plan sin seguir ninguno")
	}
	uid := e.follow("ana", first(cycle("2026-11-02")), second(cycle("2026-11-02")))
	d := e.today("ana")
	if d.Plan == nil || *d.Plan != (followDTO{"Ciclo de prueba", 1, 6, "Vuelta", "2026-11-02", planRunning}) {
		t.Fatalf("plan: %+v", d.Plan)
	}
	var names []string
	for _, r := range d.Routines {
		names = append(names, r.Name)
	}
	if !slices.Equal(names, []string{"Torso", "Pierna", "Empuje", "Pierna"}) { // Extra, esta semana no
		t.Fatalf("rutinas: %q", names)
	}
	r := d.Routines[0]
	if !r.InPlan || r.Optional || d.Routines[2].InPlan || len(r.Mobility) != 2 || r.Mobility[0].ID == "" || r.Mobility[0].Amount != "30 s" {
		t.Errorf("sesión: %+v", r)
	}
	for _, w := range r.Warmup {
		if w.ID == r.Mobility[0].ID {
			t.Error("la movilidad tiene el id de un paso del calentamiento")
		}
	}
	if b := r.Items[0]; b.Sets != 3 || b.Target.Kg != 40 || b.Target.RIR == nil || *b.Target.RIR != 3 || b.Goal != "3×8 · 40 kg · RIR 3" || b.Group != "" || b.EachSide {
		t.Errorf("press: %+v", b)
	}
	if x := r.Items[2]; x.Group != "1" || !x.EachSide || x.Target.RIR != nil || x.Goal != "3×10 por lado · 20 kg por lado" || r.Items[1].Group != "1" {
		t.Errorf("remo: %+v", x)
	}
	if got := e.op("luis", "today.get", obj{}, 200, nil); got != luis {
		t.Error("el plan de ana cambia lo de luis")
	}

	for day, want := range map[string]followDTO{ // ninguno es día del plan
		"2026-10-28": {"Ciclo de prueba", 1, 6, "Vuelta", "2026-11-02", planWaiting},
		"2026-12-20": {"Ciclo de prueba", 6, 6, "", "2026-11-02", planDone},
	} {
		e.at(day)
		if d := e.today("ana"); d.Plan == nil || *d.Plan != want || d.Week[0].RoutineID != "" || !slices.ContainsFunc(d.Week, func(w dayDTO) bool { return w.RoutineID == r.ID }) {
			t.Errorf("%s: %+v %s", day, d.Plan, weekNames(d))
		}
	}
	e.at("2026-11-13")
	if d := e.today("ana"); !d.Routines[2].Optional {
		t.Errorf("la opcional no lo dice: %+v", d.Routines[2])
	}

	// Dejarlo devuelve lo de antes; seguirlo otra vez no pierde nada; otra persona, ni lo ve.
	e.at("2026-11-03")
	post := func(user, what string) int {
		code, _, _ := e.post("/plan/"+uid+"/"+what, user, url.Values{})
		return code
	}
	for _, what := range []string{"dejar", "seguir", "borrar"} {
		if code := post("luis", what); code != 404 {
			t.Errorf("luis puede %s el plan de ana: %d", what, code)
		}
	}
	if d := e.today("ana"); d.Plan == nil {
		t.Fatal("luis ha parado el plan de ana")
	}
	if code := post("ana", "dejar"); code != http.StatusSeeOther {
		t.Fatal(code)
	}
	if d := e.today("ana"); d.Plan != nil || weekNames(d) != "Empuje Pierna Pierna Pierna Pierna Pierna Pierna" && weekNames(d)[:6] != "Empuje" || len(d.Routines) != 4 || d.Routines[0].Name != "Empuje" || d.Routines[2].InPlan {
		t.Errorf("dejado: %s %+v", weekNames(d), d.Plan)
	}
	if _, body := e.get("/rutinas", "ana"); !strings.Contains(body, "Seguir este plan") || strings.Contains(body, "Tu plan") {
		t.Error("la página no deja volver a él")
	}
	post("ana", "seguir")
	if d := e.today("ana"); d.Plan == nil || d.Routines[0].Name != "Torso" || d.Routines[0].ID != r.ID {
		t.Error("no vuelve")
	}
	e.did("ana", "2026-11-03", "Bench press 1x8 40kg")
	if code, body := e.get("/rutinas?borrar="+uid, "ana"); code != 200 || !strings.Contains(body, "Sí, borrar el plan") {
		t.Error("sin confirmación")
	}
	if code := post("ana", "borrar"); code != http.StatusSeeOther {
		t.Fatal(code)
	}
	if d := e.today("ana"); d.Plan != nil || len(d.Routines) != 2 || d.Session == nil {
		t.Errorf("borrado: %+v", d)
	}
}

// Dejar un plan viejo desde una página de antes no para el que se sigue.
func TestStopOldPlan(t *testing.T) {
	e := newWebEnv(t)
	old := e.follow("ana", first(cycle("2026-11-02")), second(cycle("2026-11-02")))
	e.follow("ana", first(planFor("Otro", "x")), second(planFor("Otro", "x")))
	if code, _, _ := e.post("/plan/"+old+"/dejar", "ana", nil); code != http.StatusSeeOther {
		t.Fatal(code)
	}
	if p, err := e.svc.store.activePlan(t.Context(), "ana"); err != nil || p == nil || p.Name != "Otro" {
		t.Errorf("%+v %v", p, err)
	}
}

var reInput = regexp.MustCompile(`<input([^>]*)>`)

// saved son las sesiones guardadas de un plan, por nombre.
func (e *webEnv) saved(owner string) map[string]routine {
	e.t.Helper()
	list, err := e.svc.store.routines(e.t.Context(), owner)
	if err != nil {
		e.t.Fatal(err)
	}
	out := map[string]routine{}
	for _, r := range list {
		out[r.Name] = r
	}
	return out
}

// El formulario cambia el tramo de la semana y nada más.
func TestPlanForm(t *testing.T) {
	e := newWebEnv(t)
	e.at("2026-11-10") // semana 2
	e.follow("ana", first(cycle("2026-11-02")), second(cycle("2026-11-02")))
	was := e.saved("ana")["Torso"]
	path := fmt.Sprintf("/rutina/%d", was.ID)
	_, body := e.get(path, "ana")
	for _, want := range []string{"Semana 2 de 6 · Vuelta", "Semanas 1 y 2", "por lado · en pareja", `name="kg_0" value="40"`, `name="r_2" value=""`, "Colgarse de la barra"} {
		if !strings.Contains(body, want) {
			t.Errorf("no sale %q", want)
		}
	}
	form := formValues(body)
	save := func(change url.Values) (string, routine) {
		t.Helper()
		f := url.Values{}
		for k, v := range form {
			f[k] = v
		}
		for k, v := range change {
			f[k] = v
		}
		_, loc, body := e.post(path, "ana", f)
		if loc == "" {
			return body, routine{}
		}
		return "", e.saved("ana")["Torso"]
	}
	if _, got := save(nil); !reflect.DeepEqual(got, was) {
		t.Fatalf("guardar sin tocar nada cambia:\n%+v\n%+v", got, was)
	}
	_, got := save(url.Values{"s_0": {"5"}, "kg_0": {"42,5"}, "r_0": {""}, "d_0": {"200"}, "n_0": {"Pausa"}})
	first := got.Items[0].Goals[0]
	if first.Sets != 5 || first.Kg == nil || *first.Kg != 42.5 || first.RIR != nil || got.Items[0].RestSec != 200 || got.Items[0].Note != "Pausa" {
		t.Errorf("no cambia: %+v", first)
	}
	if !reflect.DeepEqual(got.Items[0].Goals[1:], was.Items[0].Goals[1:]) || !reflect.DeepEqual(got.Items[1:], was.Items[1:]) || !reflect.DeepEqual(got.Mobility, was.Mobility) || got.Slot != "torso" || got.Plan != was.Plan {
		t.Errorf("cambia lo que no se tocó: %+v", got)
	}
	back := func() {
		t.Helper()
		if _, err := e.svc.store.saveRoutine(t.Context(), "ana", was); err != nil {
			t.Fatal(err)
		}
	}
	back()
	// Otro ejercicio en su sitio: los tramos siguen, los kilos no.
	_, got = save(url.Values{"e_0": {"Press militar con barra"}})
	if it := got.Items[0]; it.Key == "bench_press" || len(it.Goals) != 4 || it.Goals[0].Kg != nil || it.Goals[1].Sets != 4 || it.Goals[1].Kg != nil || it.Goals[2].LoadPct != 90 {
		t.Errorf("otro ejercicio: %+v", it)
	}
	// Dos veces lo mismo no pierde nada; con una página de antes, se dice.
	if _, again := save(url.Values{"e_0": {"Press militar con barra"}, "k_0": {"overhead_press"}}); !reflect.DeepEqual(again.Items[1:], got.Items[1:]) || len(again.Items[0].Goals) != 4 {
		t.Errorf("otra vez: %+v", again.Items[0])
	}
	if body, _ := save(nil); !strings.Contains(body, "vuelve a abrirla") {
		t.Error("una página de antes pisa los tramos")
	}
	back()
	if body, _ := save(url.Values{"kg_0": {"mucho"}}); !strings.Contains(body, "Revisa los kg") || !strings.Contains(body, `name="kg_0" value="mucho"`) {
		t.Error("los kg malos no se dicen")
	}
	if body, _ := save(url.Values{"s_0": {"50"}}); !strings.Contains(body, `id="mal-s_0"`) {
		t.Error("50 series valen")
	}
	// Abierta una semana y guardada la siguiente: cambia lo que se veía.
	e.at("2026-11-16")
	if _, got = save(url.Values{"s_0": {"2"}}); got.Items[0].Goals[0].Sets != 2 || got.Items[0].Goals[1].Sets != 4 {
		t.Errorf("guarda en otro tramo: %+v", got.Items[0].Goals)
	}
	// Lo que esta semana no toca se ve y se queda.
	e.at("2026-11-03")
	extra := e.saved("ana")["Extra"]
	path = fmt.Sprintf("/rutina/%d", extra.ID)
	if _, body = e.get(path, "ana"); !strings.Contains(body, "Esta semana no toca · Semanas 2 a 6") {
		t.Error("no dice cuándo toca")
	}
	if e.post(path, "ana", formValues(body)); !reflect.DeepEqual(e.saved("ana")["Extra"], extra) {
		t.Errorf("cambia: %+v", e.saved("ana")["Extra"])
	}
	apptest.NoPlain(t, e.env.DB, "routines", "Torso", "Colgarse", "bench_press")
	apptest.NoPlain(t, e.env.DB, "plans", "Ciclo de prueba", "Vuelta")
}

// formValues es lo que mandaría un formulario tal como se ve.
func formValues(body string) url.Values {
	out := url.Values{"accion": {"guardar"}}
	for _, m := range reInput.FindAllStringSubmatch(body, -1) {
		attr := func(name string) string {
			_, v, _ := strings.Cut(m[1], " "+name+`="`)
			v, _, _ = strings.Cut(v, `"`)
			return v
		}
		if t := attr("type"); (t == "checkbox" || t == "radio") && !strings.Contains(m[1], " checked") || attr("name") == "" {
			continue
		}
		out.Add(attr("name"), attr("value"))
	}
	return out
}

// Cambiar un ejercicio por otro no pierde los tramos, la pareja ni la movilidad.
func TestPlanMoveExercise(t *testing.T) {
	e := newWebEnv(t)
	e.follow("ana", first(cycle("2026-11-02")), second(cycle("2026-11-02")))
	want := e.saved("ana")["Torso"]
	if _, err := e.svc.moveExercise(t.Context(), "ana", "dumbbell_row", "barbell_row", nil); err != nil {
		t.Fatal(err)
	}
	want.Items[2].Key = "barbell_row"
	if got := e.saved("ana")["Torso"]; !reflect.DeepEqual(got, want) {
		t.Errorf("%+v\n%+v", got, want)
	}
}

func TestPlanGym(t *testing.T) {
	e := newWebEnv(t)
	e.at("2026-11-02")
	routinesFor(t, e.svc, "ana")
	e.follow("ana", first(cycle("2026-11-02")), second(cycle("2026-11-02")))
	open := func() string {
		t.Helper()
		_, body := e.get("/gimnasio", "ana")
		for _, art := range strings.Split(body, `<details class="`)[1:] {
			if tag, _, _ := strings.Cut(art, ">"); strings.HasSuffix(tag, " open") {
				if _, id, ok := strings.Cut(tag, `id="`); ok {
					id, _, _ = strings.Cut(id, `"`)
					return id
				}
			}
		}
		return ""
	}
	set := func(key, more string) int {
		t.Helper()
		f, _ := url.ParseQuery("key=" + key + "&reps=8&kg=40&rir=3&id=" + newSetID() + more)
		code, _, _ := e.post("/gimnasio/serie", "ana", f)
		return code
	}
	_, body := e.get("/gimnasio", "ana")
	for _, want := range []string{"Semana 1 de 6 · Vuelta", "En pareja con", `data-pareja="1"`, ", por lado</p>", `id="movilidad"`, `data-paso="m_`, "Sesiones del plan"} {
		if !strings.Contains(body, want) {
			t.Errorf("no sale %q", want)
		}
	}
	for range 3 {
		set("bench_press", "")
	}
	// La pareja se alterna sola.
	for i, want := range []string{"lat_pulldown", "dumbbell_row", "lat_pulldown", "dumbbell_row", "lat_pulldown", "dumbbell_row"} {
		if got := open(); got != "ex-"+want {
			t.Fatalf("serie %d: toca %s y no %s", i+1, got, want)
		}
		set(want, "")
	}
	if got := open(); got != "movilidad" {
		t.Errorf("al acabar: %s", got)
	}
	if code := set("bench_press", "&tipo=cualquiera"); code == http.StatusSeeOther {
		t.Error("vale cualquier tipo")
	}
	// Una de aproximación no cuenta: falta una serie.
	day := apptest.Day("2026-11-02")
	list, err := e.svc.store.sessions(t.Context(), "ana", day, day, 1)
	if err != nil || len(list) != 1 {
		t.Fatal(err)
	}
	st := list[0].Exercises[0].Sets[0]
	f := url.Values{"antes": {st.seen()}, "reps": {"8"}, "kg": {"40"}, "tipo": {"aproximacion"}, "accion": {"guardar"}}
	if code, _, body := e.post("/serie/"+st.ID, "ana", f); code != http.StatusSeeOther {
		t.Fatalf("corregir: %d %s", code, body)
	}
	if _, body = e.get("/gimnasio", "ana"); !strings.Contains(body, `<span class="muted">aproximación</span>`) || !strings.Contains(body, `<span class="gym-count">2</span>`) {
		t.Error("la de aproximación cuenta")
	}
	if got := open(); got != "ex-bench_press" {
		t.Errorf("falta una y toca %s", got)
	}

	// Una sesión que esta semana no lleva nada lo dice.
	extra := e.saved("ana")["Extra"]
	if code, body := e.get(fmt.Sprintf("/gimnasio?rutina=%d", extra.ID), "ana"); code != 200 || !strings.Contains(body, "Esta semana no toca.") {
		t.Errorf("extra: %d", code)
	}
}

// Tras una serie de uno de la pareja toca el otro, aunque no lleven las mismas ni vayan seguidos.
func TestPlanPairs(t *testing.T) {
	item := func(key, group string, sets int) routineItem {
		return routineItem{Key: key, Group: group, RestSec: 60, Goals: []goal{{Weeks: [2]int{1, 4}, Sets: sets, Min: 8, Max: 10}}}
	}
	for want, items := range map[string][]routineItem{
		"lat_pulldown dumbbell_row lat_pulldown dumbbell_row lat_pulldown dumbbell_row lat_pulldown bench_press bench_press": {item("lat_pulldown", "1", 4), item("dumbbell_row", "1", 3), item("bench_press", "", 2)},
		"lat_pulldown dumbbell_row lat_pulldown dumbbell_row bench_press bench_press":                                        {item("lat_pulldown", "1", 2), item("bench_press", "", 2), item("dumbbell_row", "1", 2)},
	} {
		e := newWebEnv(t)
		e.at("2026-11-02")
		e.follow("ana", plan{Name: "Ciclo", From: "2026-11-02", Weeks: 4, Order: orderSequence}, []routine{{Slot: "a", Name: "Torso", Items: items}})
		_, loc, _ := e.post("/gimnasio/serie", "ana", url.Values{"key": {items[0].Key}, "reps": {"8"}, "id": {newSetID()}})
		got := []string{items[0].Key}
		for range len(strings.Fields(want)) - 1 {
			_, body := e.get(loc, "ana")
			m := regexp.MustCompile(`<details class="gym-ex[^>]*data-key="([^"]*)"[^>]* open>`).FindStringSubmatch(body)
			if m == nil {
				t.Fatalf("ninguno abierto tras %q", got)
			}
			got = append(got, m[1])
			_, loc, _ = e.post("/gimnasio/serie", "ana", url.Values{"key": {m[1]}, "reps": {"8"}, "id": {newSetID()}})
		}
		if s := strings.Join(got, " "); s != want {
			t.Errorf("%s, y no %s", s, want)
		}
	}
	// Lo mismo sin recargar (testdata/pareja_prueba.mjs).
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("sin node")
	}
	if out, err := exec.Command(node, "testdata/pareja_prueba.mjs").CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}

// Con un plan en marcha manda lo hecho en él: lo de antes, aunque aquella sesión se parezca más a
// la de hoy, solo cuenta si no hay otra cosa.
func TestPlanPast(t *testing.T) {
	item := func(key string, goals ...goal) routineItem { return routineItem{Key: key, RestSec: 90, Goals: goals} }
	g := func(from, to, lo, hi int, kg float64) goal {
		x := goal{Weeks: [2]int{from, to}, Sets: 3, Min: lo, Max: hi}
		if kg > 0 {
			x.Kg = &kg
		}
		return x
	}
	const before = "Bench press 3x10 70kg\nLat machine 3x10 70kg\nDumbbell row 3x10 30kg"
	const legs = "Squat 3x5 60kg\nLeg press 3x10 80kg\nLeg curl 3x10 30kg\nLeg extension 3x10 30kg\nCalf raise 3x10 40kg"
	torso := []routine{{Slot: "a", Name: "Torso", Items: []routineItem{item("bench_press", g(1, 6, 8, 10, 40)), item("lat_pulldown", g(1, 6, 8, 10, 0)), item("dumbbell_row", g(1, 6, 10, 12, 20))}}}
	grows := []routine{{Slot: "a", Name: "Torso", Items: []routineItem{item("bench_press", g(1, 2, 8, 10, 40), g(3, 6, 6, 8, 0)), item("lat_pulldown", g(1, 6, 8, 10, 0)),
		item("dumbbell_row", g(3, 6, 10, 12, 0)), item("lateral_raise", g(3, 6, 10, 12, 0)), item("face_pull", g(3, 6, 10, 12, 0))}}}
	ab := []routine{{Slot: "a", Name: "A", Items: []routineItem{item("bench_press", g(1, 6, 3, 5, 80)), item("back_squat", g(1, 6, 3, 5, 60)), item("face_pull", g(1, 6, 10, 12, 15))}},
		{Slot: "b", Name: "B", Items: []routineItem{item("bench_press", g(1, 6, 10, 12, 50)), item("lat_pulldown", g(1, 6, 8, 10, 40)), item("dumbbell_row", g(1, 6, 10, 12, 20))}}}
	heavy := "Bench press 3x5 80kg\nSquat 3x5 60kg\nFace pull 3x12 15kg"
	// Comparten tres de cinco, con más carga en la primera; y una corta que cabe entera en la otra.
	light := routine{Slot: "b", Name: "B", Items: []routineItem{item("leg_press", g(1, 6, 10, 12, 80)), item("lying_leg_curl", g(1, 6, 10, 12, 30)),
		item("bench_press", g(1, 6, 10, 12, 50)), item("lat_pulldown", g(1, 6, 10, 12, 40)), item("face_pull", g(1, 6, 15, 20, 10))}}
	shared := []routine{{Slot: "a", Name: "A", Items: []routineItem{item("back_squat", g(1, 6, 3, 5, 60)), item("dumbbell_row", g(1, 6, 6, 8, 30)),
		item("bench_press", g(1, 6, 3, 5, 80)), item("lat_pulldown", g(1, 6, 3, 5, 70)), item("face_pull", g(1, 6, 6, 8, 20))}}, light}
	short := []routine{{Slot: "x", Name: "Extra", Optional: true, Items: []routineItem{item("bench_press", g(1, 6, 3, 5, 80)), item("lat_pulldown", g(1, 6, 3, 5, 70))}}, light}
	const sharedA, lightB = "Squat 3x5 60kg\nDumbbell row 3x8 30kg\nBench press 3x5 80kg\nLat machine 3x5 70kg\nFace pull 3x8 20kg",
		"Leg press 3x10 80kg\nLeg curl 3x10 30kg\nBench press 3x12 50kg\nLat machine 3x11 40kg\nFace pull 3x15 10kg"
	// Casi iguales: cuatro de cinco.
	twin := light
	twin.Items = append([]routineItem{item("dumbbell_row", g(1, 6, 10, 12, 20))}, light.Items[1:]...)
	twins := []routine{{Slot: "a", Name: "A", Items: append([]routineItem{item("lying_leg_curl", g(1, 6, 6, 8, 40))}, shared[0].Items[1:]...)}, twin}
	const twinA = "Leg curl 3x8 40kg\nDumbbell row 3x8 30kg\nBench press 3x5 80kg\nLat machine 3x5 70kg\nFace pull 3x8 20kg"
	const shortX = "Bench press 3x5 80kg\nLat machine 3x5 70kg"
	// Una misma sesión que cambia dos de sus cinco ejercicios en la semana 3.
	swaps := []routine{{Slot: "a", Name: "Torso", Items: []routineItem{item("bench_press", g(1, 6, 8, 10, 40)), item("lat_pulldown", g(1, 6, 8, 10, 40)), item("face_pull", g(1, 6, 10, 12, 15)),
		item("dumbbell_row", g(1, 2, 10, 12, 20)), item("lateral_raise", g(1, 2, 10, 12, 8)), item("back_squat", g(3, 6, 5, 8, 60)), item("leg_press", g(3, 6, 10, 12, 80))}}}
	for _, c := range []struct {
		name, today string
		list        []routine
		done        map[string]string
		want        string // del último: la carga del press y del jalón, y de cuándo es la última vez
	}{
		{"la semana 3 lleva más ejercicios", "2026-11-16", grows, map[string]string{"2026-10-20": before + "\nLateral raise 3x10 10kg\nFace pull 3x10 15kg",
			"2026-11-02": "Bench press 3x10 40kg\nLat machine 3x10 40kg", "2026-11-09": "Bench press 3x10 42.5kg\nLat machine 3x9 45kg"}, "45 2026-11-09 45 2026-11-09"},
		{"se hizo algo más el mismo día", "2026-11-09", torso, map[string]string{"2026-10-20": before,
			"2026-11-02": "Bench press 3x10 40kg\nLat machine 3x9 40kg\nDumbbell row 3x10 20kg\n" + legs}, "42.5 2026-11-02 40 2026-11-02"},
		{"lo de otra sesión del plan no es lo de esta", "2026-11-04", ab, map[string]string{"2026-11-02": heavy}, "50 2026-11-02 40 "},
		{"tampoco con historial", "2026-11-04", ab, map[string]string{"2026-10-20": before, "2026-11-02": heavy}, "50 2026-11-02 40 2026-10-20"},
		{"y desde la segunda vez, lo suyo", "2026-11-11", ab, map[string]string{"2026-11-02": heavy, "2026-11-04": "Bench press 3x12 50kg\nLat machine 3x9 40kg\nDumbbell row 3x10 20kg",
			"2026-11-09": heavy}, "52.5 2026-11-04 40 2026-11-04"},
		{"ni aunque compartan más de la mitad", "2026-11-04", shared, map[string]string{"2026-11-02": sharedA}, "50 2026-11-02 40 2026-11-02"},
		{"y la segunda vez, igual", "2026-11-11", shared, map[string]string{"2026-11-02": sharedA, "2026-11-04": lightB, "2026-11-09": sharedA}, "52.5 2026-11-04 40 2026-11-04"},
		{"ni siendo casi iguales", "2026-11-04", twins, map[string]string{"2026-11-02": twinA}, "50 2026-11-02 40 2026-11-02"},
		{"ni una corta que cabe en esta", "2026-11-04", short, map[string]string{"2026-11-02": shortX}, "50 2026-11-02 40 2026-11-02"},
		{"tampoco la segunda vez", "2026-11-11", short, map[string]string{"2026-11-02": shortX, "2026-11-04": lightB, "2026-11-09": shortX}, "52.5 2026-11-04 40 2026-11-04"},
		{"la semana 3 cambia dos de cinco", "2026-11-16", swaps, map[string]string{
			"2026-11-02": "Bench press 3x10 50kg\nLat machine 3x10 55kg\nFace pull 3x10 15kg\nDumbbell row 3x10 20kg\nLateral raise 3x10 8kg",
			"2026-11-09": "Bench press 3x10 55kg\nLat machine 3x9 60kg\nFace pull 3x10 15kg\nDumbbell row 3x10 20kg\nLateral raise 3x10 8kg"}, "57.5 2026-11-09 60 2026-11-09"},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newWebEnv(t)
			e.at(c.today)
			for day, text := range c.done {
				e.did("ana", day, text)
			}
			e.follow("ana", plan{Name: "Ciclo", From: "2026-11-02", Weeks: 6, Order: orderSequence}, c.list)
			d := e.today("ana")
			var got []string
			for _, it := range d.Routines[len(d.Routines)-1].Items {
				if it.Exercise == "bench_press" || it.Exercise == "lat_pulldown" {
					last := ""
					if it.Last != nil {
						last = it.Last.Day
					}
					got = append(got, fmt.Sprint(it.Target.Kg), last)
				}
			}
			if s := strings.Join(got, " "); s != c.want {
				t.Errorf("%q, y no %q", s, c.want)
			}
		})
	}
}

// Por días, dos sesiones con los mismos ejercicios se distinguen por el día de la semana, aunque
// se salte alguno.
func TestPlanPastByDays(t *testing.T) {
	item := func(key string, lo, hi int, kg float64) routineItem {
		return routineItem{Key: key, RestSec: 90, Goals: []goal{{Weeks: [2]int{1, 6}, Sets: 3, Min: lo, Max: hi, Kg: &kg}}}
	}
	same := []routine{
		{Slot: "a", Name: "Pesado", Days: []int{1}, Items: []routineItem{item("bench_press", 3, 5, 80), item("back_squat", 3, 5, 100), item("dumbbell_row", 3, 5, 30)}},
		{Slot: "b", Name: "Ligero", Days: []int{4}, Items: []routineItem{item("bench_press", 10, 12, 50), item("back_squat", 10, 12, 60), item("dumbbell_row", 10, 12, 20)}}}
	shared := slices.Clone(same)
	shared[0].Items = append(slices.Clone(same[0].Items), item("lat_pulldown", 3, 5, 70), item("face_pull", 6, 8, 20))
	shared[1].Items = append(slices.Clone(same[1].Items), item("leg_press", 10, 12, 80), item("lying_leg_curl", 10, 12, 30))
	const heavy, heavier, light = "Bench press 3x5 80kg\nSquat 3x5 100kg\nDumbbell row 3x5 30kg", "Bench press 3x5 82.5kg\nSquat 3x5 102.5kg\nDumbbell row 3x5 30kg",
		"Bench press 3x12 50kg\nSquat 3x12 60kg\nDumbbell row 3x12 20kg"
	for _, c := range []struct {
		name, today string
		list        []routine
		done        map[string]string
		want        string // la carga del press en cada una
	}{
		{"sin saltarse ninguno", "2026-11-12", same, map[string]string{"2026-11-02": heavy, "2026-11-05": light, "2026-11-09": heavier}, "Pesado 85 Ligero 52.5"},
		{"se salta un jueves", "2026-11-12", same, map[string]string{"2026-11-02": heavy, "2026-11-09": heavier}, "Pesado 85 Ligero 50"},
		{"y el siguiente se hace", "2026-11-16", same, map[string]string{"2026-11-02": heavy, "2026-11-09": heavier, "2026-11-12": light}, "Pesado 85 Ligero 52.5"},
		{"se empieza un jueves", "2026-11-09", same, map[string]string{"2026-11-05": light}, "Pesado 80 Ligero 52.5"},
		{"un lunes, solo lo que comparten", "2026-11-12", shared, map[string]string{"2026-11-02": heavy + "\nLat machine 3x5 70kg\nFace pull 3x8 20kg", "2026-11-09": heavier}, "Pesado 85 Ligero 50"},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newWebEnv(t)
			e.at(c.today)
			for day, text := range c.done {
				e.did("ana", day, text)
			}
			e.follow("ana", plan{Name: "Ciclo", From: "2026-11-02", Weeks: 6, Order: orderDays}, c.list)
			var got []string
			for _, r := range e.today("ana").Routines {
				got = append(got, r.Name, fmt.Sprint(r.Items[0].Target.Kg))
			}
			if s := strings.Join(got, " "); s != c.want {
				t.Errorf("%q, y no %q", s, c.want)
			}
		})
	}
}

// La página dice qué queda al acabar el plan: no siempre hay una descarga que deshacer.
func TestPlanLastWeek(t *testing.T) {
	p, list := cycle("2026-11-02")
	next := func(p plan, list []routine) string {
		s, _ := nextWeek(p.turn(p.start(p.Weeks)), list, nil)
		return strings.TrimPrefix(s, "La semana que viene el plan se ha acabado: si sigues, ")
	}
	if got := next(p, list); got != "queda como esta semana." {
		t.Errorf("semana normal: %q", got)
	}
	short := p
	short.Weeks = 5
	if got := next(short, list); got != "vuelve lo de antes de la descarga." {
		t.Errorf("descarga: %q", got)
	}
	// Una sesión que acabó antes que el plan vuelve con lo suyo.
	list[1].Items[0].Goals = list[1].Items[0].Goals[:1]
	if got := next(p, list); got != "vuelve lo último de cada sesión." {
		t.Errorf("acabada antes: %q", got)
	}
}

// La app recuerda la molestia en cada ejercicio que carga la zona, sea cual sea la rutina.
func TestPlanPains(t *testing.T) {
	e := newWebEnv(t)
	e.at("2026-11-02")
	e.follow("ana", first(cycle("2026-11-02")), second(cycle("2026-11-02")))
	for _, zone := range []string{"codo", "rodilla"} {
		if err := e.svc.store.addPain(t.Context(), "ana", pain{Day: e.svc.now(), Zone: zone, Level: 6}); err != nil {
			t.Fatal(err)
		}
	}
	e.follow("luis", first(cycle("2026-11-02")), second(cycle("2026-11-02")))
	const elbow, knee = "Apuntaste molestia en el codo: 6 de 10, hoy.", "Apuntaste molestia en la rodilla: 6 de 10, hoy."
	d := e.today("ana")
	if it := d.Routines[0].Items; it[0].Pain != elbow || it[1].Pain != elbow || it[2].Pain != elbow || d.Routines[1].Items[0].Pain != knee {
		t.Errorf("%+v", d.Routines)
	}
	if body := e.op("luis", "today.get", obj{}, 200, nil); strings.Contains(body, `"pain"`) {
		t.Error("luis ve la de ana")
	}

	// «Hoy» solo si hoy toca: ni antes de empezar ni en un día libre, salvo que se empiece.
	says := func(day, want string) {
		t.Helper()
		list, err := e.svc.notices(t.Context(), "ana", apptest.Day(day).Add(19*time.Hour))
		if err != nil || len(list) == 0 || list[0].Exercise == "" || !strings.Contains(list[0].Text, want) {
			t.Errorf("%s: %+v %v", day, list, err)
		}
	}
	says("2026-11-02", " Hoy lo cargan Press de banca con barra")
	says("2026-11-03", " En la próxima sesión lo cargan Press de banca con barra")
	e.did("ana", "2026-11-03", "Bench press 1x8 40kg")
	says("2026-11-03", " Hoy lo cargan Press de banca con barra")
	if err := e.svc.store.addPain(t.Context(), "ana", pain{Day: apptest.Day("2026-10-31"), Zone: "hombro", Level: 6}); err != nil {
		t.Fatal(err)
	}
	e.at("2026-10-31")
	list, err := e.svc.notices(t.Context(), "ana", e.svc.now())
	if err != nil || !strings.Contains(texts(list), "En la próxima sesión") || strings.Contains(texts(list), "Hoy") {
		t.Errorf("antes de empezar: %+v %v", list, err)
	}
}

// A la Agenda van los días de las sesiones del plan, desde que empieza.
func TestPlanAgenda(t *testing.T) {
	e := newWebEnv(t)
	routinesFor(t, e.svc, "ana")
	e.follow("ana", first(cycle("2026-11-02")), second(cycle("2026-11-02")))
	for day, want := range map[string]string{
		"2026-10-20": "", "2026-10-28": "Torso [1]", "2026-10-29": "Torso [1], Pierna [3]", "2026-11-03": "Torso [1], Pierna [3]", "2026-11-10": "Torso [1], Pierna [3], Extra [5]",
	} {
		now := apptest.Day(day)
		pr, err := e.svc.program(t.Context(), "ana", now)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, r := range agendaRoutines(pr, now) {
			got = append(got, fmt.Sprint(r.Name, " ", r.Days))
		}
		if s := strings.Join(got, ", "); s != want {
			t.Errorf("%s: %q", day, s)
		}
	}
	lines := func(day string) string {
		l, err := e.svc.todayLines(context.Background(), "ana", apptest.Day(day))
		if err != nil {
			t.Fatal(err)
		}
		return strings.Join(l, "\n")
	}
	if got := lines("2026-11-02"); !strings.Contains(got, "Torso") || !strings.Contains(got, "Semana 1 de 6") {
		t.Errorf("día de plan: %q", got)
	}
	if got := lines("2026-11-03") + lines("2026-10-27"); strings.Contains(got, "Torso") || strings.Contains(got, "Empuje") {
		t.Errorf("ni día de plan, ni antes de empezar: %q", got)
	}
}

// El asistente ve el plan en las tools de siempre.
func TestPlanTools(t *testing.T) {
	e := newWebEnv(t)
	e.at("2026-11-02")
	p, list := cycle("2026-11-02")
	p.Order = orderDays
	e.follow("ana", p, list)
	sess := apptest.Session(t, e.env.MCP, "ana")
	hoy := func(in obj) (out todayOut, msg string) {
		msg = apptest.Call(t, sess, "entreno_hoy", in, &out)
		return out, msg
	}
	d, msg := hoy(nil)
	if msg != "" || d.Plan != "Ciclo de prueba: Semana 1 de 6 · Vuelta" || d.Rutina != "Torso" || d.Aviso != "" || len(d.Movilidad) != 2 || d.Ejercicios[1].Group != "1" || d.Ejercicios[2].Goal != "3×10 por lado · 20 kg por lado" {
		t.Errorf("%s %+v", msg, d)
	}
	if _, msg = hoy(obj{"rutina": "Extra"}); !strings.Contains(msg, "no toca") {
		t.Errorf("la que no toca esta semana: %q", msg)
	}
	e.at("2026-11-03")
	if d, msg = hoy(nil); msg != "" || d.Aviso != "Hoy no toca nada. Lo siguiente: Pierna, mañana." || d.Rutina != "" || len(d.Ejercicios) != 0 {
		t.Errorf("descanso: %s %+v", msg, d)
	}
	var all struct {
		Plan    string
		Rutinas []map[string]any
	}
	if msg := apptest.Call(t, sess, "entreno_rutinas", nil, &all); msg != "" || all.Plan == "" || len(all.Rutinas) != 3 || all.Rutinas[2]["opcional"] != true ||
		!strings.Contains(fmt.Sprint(all.Rutinas[0]), "Press de banca con barra: 3 × 8–10 · 40 kg · RIR 3 · descanso 2 min 30 s") {
		t.Errorf("rutinas: %s %+v", msg, all)
	}
	// Otra persona no ve nada.
	if msg := apptest.Call(t, apptest.Session(t, e.env.MCP, "luis"), "entreno_rutinas", nil, &all); msg != "" || len(all.Rutinas) != 0 {
		t.Errorf("luis: %s %+v", msg, all)
	}
}
