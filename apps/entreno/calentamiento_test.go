package entreno

import (
	"fmt"
	"net/http"
	"net/url"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"homeserver/platform/apptest"
)

func itemsOf(keys string) (out []routineItem) {
	for _, k := range strings.Fields(keys) {
		out = append(out, routineItem{Key: k, Sets: 3})
	}
	return out
}

func stepIDs(steps []warmStep) string {
	var out []string
	for _, s := range steps {
		out = append(out, s.ID)
	}
	return strings.Join(out, " ")
}

func TestWarmCatalog(t *testing.T) {
	ids, names, covered := map[string]bool{}, map[string]bool{}, map[string]int{}
	for _, m := range knownWarmups() {
		if ids[m.ID] || names[fold(m.Name)] {
			t.Errorf("repetido: %s", m.ID)
		}
		ids[m.ID], names[fold(m.Name)] = true, true
		if (warmLine{m.Name, m.Amount}).bad() != "" || m.Amount == "" || len([]rune(m.How)) < 20 || len([]rune(m.How)) > 100 {
			t.Errorf("mal: %+v", m)
		}
		for _, g := range m.For {
			if !slices.Contains(muscleGroups, g) {
				t.Errorf("%s: no existe el músculo %q", m.ID, g)
			}
			covered[g]++
		}
	}
	for _, g := range muscleGroups { // sin ninguno, un día de ese músculo no tendría con qué
		if covered[g] == 0 {
			t.Errorf("nada para %s", g)
		}
	}
	all := allExercises()
	// Cualquier ejercicio solo, y cualquier par: lo suave y de tres a cinco sin repetir.
	for i, e := range all {
		for _, keys := range []string{e.Key, e.Key + " " + all[(i*7+3)%len(all)].Key} {
			steps := autoWarmup(itemsOf(keys))
			seen := map[string]bool{}
			for _, s := range steps {
				if seen[s.ID] || slices.ContainsFunc(strings.Fields(keys), func(k string) bool { return k == s.ID || warmTwins()[k] == s.ID }) {
					t.Errorf("%s: %s", keys, stepIDs(steps))
				}
				seen[s.ID] = true
			}
			if len(steps) < 4 || len(steps) > 6 || steps[0].ID != warmEasy.ID {
				t.Errorf("%s: %s", keys, stepIDs(steps))
			}
		}
	}
}

func TestAutoWarmup(t *testing.T) {
	for name, c := range map[string]struct{ keys, want string }{
		"pierna":                   {"back_squat romanian_deadlift leg_extension seated_calf_raise", "ankle_rocks leg_swings adductor_rocks bodyweight_squat"},
		"empuje":                   {"bench_press overhead_press lateral_raise triceps_pushdown", "arm_circles band_external_rotation incline_push_up"},
		"tirón":                    {"lat_pulldown barbell_row face_pull barbell_curl", "thoracic_extension scapular_pull band_external_rotation"},
		"cuerpo entero":            {"back_squat bench_press lat_pulldown", "adductor_rocks open_book band_external_rotation bodyweight_squat"},
		"abdomen, y uno ya toca":   {"dead_bug plank", "inchworm cat_cow bird_dog"},
		"uno que también calienta": {"pull_up barbell_row scapular_pull barbell_curl", "cat_cow arm_circles band_external_rotation"},
		"solo propios":             {"u1 u2", "lunge_twist inchworm arm_circles"},
		"uno propio":               {"u1 back_squat", "ankle_rocks adductor_rocks bodyweight_squat"},
	} {
		if got := stepIDs(autoWarmup(itemsOf(c.keys))); got != "easy_cardio "+c.want {
			t.Errorf("%s: %s", name, got)
		}
	}
}

func TestRamp(t *testing.T) {
	for _, c := range []struct {
		key  string
		kg   float64
		want string
	}{
		{"bench_press", 60, "10×20 6×35 3×50"},
		{"bench_press", 100, "10×32.5 6×57.5 3×82.5"},
		{"bench_press", 40, "10×20 3×32.5"}, // 22,5 tras la barra no es un escalón
		{"bench_press", 30, "6×20"},
		{"bench_press", 22.5, ""},
		{"bench_press", 20, ""}, // la barra vacía
		{"bench_press", 61.3, "10×20 6×35 3×50"},
		{"incline_dumbbell_press", 18, "6×10"},
		{"incline_dumbbell_press", 24, "10×10 3×18"},
		{"lateral_raise", 8, ""},
		{"leg_press", 200, "10×65 6×115 3×165"},
		{"dip", 20, "6×12.5"}, // más el propio peso
		{"assisted_pull_up", 40, ""},
		{"u1", 50, "10×17.5 6×30 3×42.5"}, // de un ejercicio propio no se sabe el escalón
	} {
		e, _ := lookup(c.key)
		var got []string
		for _, s := range ramp(e, c.kg, false) {
			got = append(got, fmt.Sprintf("%d×%g", s.Reps, s.Kg))
		}
		if s := strings.Join(got, " "); s != c.want {
			t.Errorf("%s, %g kg: %q, y no %q", c.key, c.kg, s, c.want)
		}
	}
	// Con cualquier peso: de menos a más, por debajo del de trabajo y que se pueda poner.
	for _, key := range []string{"bench_press", "goblet_squat", "leg_press", "kettlebell_swing", "u1"} {
		e, _ := lookup(key)
		for kg := .5; kg < 300; kg += .7 {
			last := 0.0
			for _, s := range ramp(e, kg, false) {
				if s.Kg <= last || s.Kg > kg*.9 || (e.Equipment == "barra" && s.Kg < 20) || (e.Step > 0 && roundTo(s.Kg, e.Step) != s.Kg) {
					t.Fatalf("%s, %g kg: %+v", key, kg, ramp(e, kg, false))
				}
				last = s.Kg
			}
		}
	}
}

// Las series de aproximación, en su sitio: el primero con carga, y una en lo que aún está frío.
func TestRampPlaces(t *testing.T) {
	r := routine{}
	plan := []planItem{
		{Key: "hollow_hold", Kind: "time", Target: setLog{Seconds: 30, Kg: 20}},
		{Key: "leg_press", Kind: "reps", Target: setLog{Reps: 8}}, // primera vez, sin carga conocida
		{Key: "back_squat", Kind: "reps", Target: setLog{Reps: 6, Kg: 80}},
		{Key: "romanian_deadlift", Kind: "reps", Target: setLog{Reps: 8, Kg: 60}}, // el glúteo ya ha trabajado
		{Key: "bench_press", Kind: "reps", Target: setLog{Reps: 8, Kg: 60}},
		{Key: "farmer_carry", Kind: "distance", Target: setLog{Meters: 20, Kg: 30}},
		{Key: "cable_fly", Kind: "reps", Target: setLog{Reps: 10, Kg: 20}},
		{Key: "u1", Kind: "reps", Target: setLog{Reps: 10, Kg: 40}}, // no se sabe qué trabaja
	}
	r.warmup(plan)
	// Uno asistido o muy ligero no gasta las del primero.
	for _, light := range []planItem{{Key: "assisted_pull_up", Kind: "reps", Target: setLog{Reps: 8, Kg: 30}}, {Key: "cable_external_rotation", Kind: "reps", Target: setLog{Reps: 15, Kg: 5}}} {
		two := []planItem{light, {Key: "back_squat", Kind: "reps", Target: setLog{Reps: 5, Kg: 100}}}
		if r.warmup(two); len(two[0].Ramp) != 0 || len(two[1].Ramp) != 3 {
			t.Errorf("tras %s: %v", light.Key, two[1].Ramp)
		}
	}
	var got []int
	for _, p := range plan {
		got = append(got, len(p.Ramp))
	}
	if !slices.Equal(got, []int{0, 0, 3, 0, 1, 0, 0, 0}) {
		t.Fatalf("aproximación: %v", got)
	}
	// Sin calentamiento no hay nada; con el suyo, siguen.
	for _, c := range []struct {
		lines []warmLine
		want  int
	}{{nil, 0}, {[]warmLine{{Name: "Comba"}}, 3}} {
		plan[2].Ramp = nil
		r.Warmup = &c.lines
		if steps := r.warmup(plan); len(steps) != len(c.lines) || len(plan[2].Ramp) != c.want {
			t.Errorf("%v: %v %v", c.lines, steps, plan[2].Ramp)
		}
	}
}

func TestOwnWarmup(t *testing.T) {
	got := ownWarmup([]warmLine{{"ALMEJA", ""}, {"Almeja", "20 por lado"}, {"Comba", "3 min"}, {"Comba", "3 min"}, {"Comba", "1 min"}})
	if got[0].ID != "clamshell" || got[0].Name != "Almeja" || got[0].Amount != "12 por lado" || got[0].How == "" || got[1].Amount != "20 por lado" ||
		got[2].Name != "Comba" || got[2].Amount != "3 min" || got[2].How != "" {
		t.Fatalf("%+v", got)
	}
	seen := map[string]bool{}
	for _, s := range got {
		if seen[s.ID] || s.ID == "" {
			t.Errorf("id repetido: %+v", got)
		}
		seen[s.ID] = true
	}
	if again := ownWarmup([]warmLine{{"Comba", "3 min"}}); again[0].ID != got[2].ID {
		t.Error("el id cambia")
	}
}

// El formulario guarda las tres opciones, y lo que copia o cambia una rutina lo conserva.
func TestWebWarmup(t *testing.T) {
	e := newWebEnv(t)
	push, _ := routinesFor(t, e.svc, "ana")
	if _, err := e.svc.record(t.Context(), "ana", "Bench press 3x8 60kg rir 2", time.Date(2026, 10, 27, 19, 0, 0, 0, madrid), "web"); err != nil {
		t.Fatal(err)
	}
	path := fmt.Sprintf("/rutina/%d", push)
	form := func(extra ...string) url.Values {
		f := url.Values{"nombre": {"Empuje"}, "dia": {"2"}, "filas": {"1"}, "k_0": {"bench_press"}, "s_0": {"3"}, "mn_0": {"6"}, "mx_0": {"8"}}
		for i := 0; i < len(extra); i += 2 {
			f.Set(extra[i], extra[i+1])
		}
		return f
	}
	save := func(f url.Values) {
		t.Helper()
		if code, loc, _ := e.post(path, "ana", f); code != http.StatusSeeOther || loc != "/rutinas?ok=guardada" {
			t.Fatalf("guardar: %d %s", code, loc)
		}
	}
	now := func() (string, int) { r := e.today("ana").Routines[0]; return stepIDs(r.Warmup), len(r.Items[0].Ramp) }
	want := func(when, steps string, ramps int) {
		t.Helper()
		if s, n := now(); s != steps || n != ramps {
			t.Fatalf("%s: %q y %d", when, s, n)
		}
	}

	if _, body := e.get(path, "ana"); !strings.Contains(body, `value="auto" checked`) || !strings.Contains(body, `name="c_0" value="Bici, remo o cinta"`) || strings.Count(body, `name="q_`) != maxWarmLines {
		t.Fatalf("automático:\n%s", body)
	}
	save(form("calienta", "auto", "c_0", "Comba")) // lo escrito no cuenta si no es «El mío»
	want("automático", "easy_cardio open_book arm_circles band_external_rotation", 3)
	save(form("calienta", "mio", "c_0", "Comba de Marta", "q_0", "3 min", "c_3", "almeja"))
	own, _ := now()
	if !strings.HasSuffix(own, " clamshell") || len(strings.Fields(own)) != 2 {
		t.Fatalf("el mío: %s", own)
	}
	apptest.NoPlain(t, e.env.DB, "routines", "Comba", "almeja", "Marta")

	// Se queda con el formulario de antes, al cambiar un ejercicio en todas y al exportar.
	save(form())
	want("sin decir nada", own, 3)
	if res, err := e.svc.moveExercise(t.Context(), "ana", "bench_press", "dumbbell_bench_press", nil); err != nil || res.Routines != 1 {
		t.Fatalf("%+v %v", res, err)
	}
	if s, _ := now(); s != own {
		t.Fatalf("al cambiar de ejercicio: %s", s)
	}
	if _, body := e.get(path, "ana"); !strings.Contains(body, `value="mio" checked`) || !strings.Contains(body, `name="c_0" value="Comba de Marta"`) || !strings.Contains(body, `name="q_0" value="3 min"`) {
		t.Fatalf("el mío, al editar:\n%s", body)
	}

	// Lo que no vale, en su campo y sin perder lo escrito.
	for _, c := range [][]string{{"c_0"}, {"c_2", "q_2", "10"}, {"c_1", "c_1", strings.Repeat("a", 61)}, {"c_0", "c_0", "Comba", "q_0", strings.Repeat("b", 31)}} {
		code, _, body := e.post(path, "ana", form(append([]string{"calienta", "mio"}, c[1:]...)...))
		if code != 200 || !strings.Contains(body, `aria-describedby="mal-`+c[0]+`"`) || strings.Count(body, `id="mal-`) != 1 || !strings.Contains(body, `value="mio" checked`) {
			t.Errorf("%v: %d", c, code)
		}
		if len(c) > 1 && !strings.Contains(body, `value="`+c[len(c)-1]+`"`) {
			t.Errorf("%v: se pierde lo escrito", c)
		}
	}
	if s, _ := now(); s != own {
		t.Fatalf("un error lo ha cambiado: %s", s)
	}
	nine := make([]warmLine, 9)
	for i := range nine {
		nine[i].Name = "Comba"
	}
	if _, err := e.svc.store.saveRoutine(t.Context(), "ana", routine{Name: "X", Items: itemsOf("bench_press"), Warmup: &nine}); err == nil {
		t.Error("nueve pasos")
	}

	save(form("calienta", "no", "c_0", "Comba"))
	want("sin calentamiento", "", 0)
	if _, body := e.get("/gimnasio", "ana"); strings.Contains(body, "Calentamiento") || strings.Contains(body, "data-paso") {
		t.Error("sigue saliendo en el gimnasio")
	}
}

// El gimnasio empieza por el calentamiento, sin que estorbe, y no cuenta para nada.
func TestWebGymWarmup(t *testing.T) {
	e := newWebEnv(t)
	push, legs := routinesFor(t, e.svc, "ana")
	if _, err := e.svc.record(t.Context(), "ana", "Bench press 3x8 60kg rir 2", time.Date(2026, 10, 27, 19, 0, 0, 0, madrid), "web"); err != nil {
		t.Fatal(err)
	}
	// open dice qué está abierto.
	open := func(path string) string {
		t.Helper()
		code, body := e.get(path, "ana")
		if code != 200 || strings.Count(body, `id="calienta"`) != 1 {
			t.Fatalf("%s: %d", path, code)
		}
		var out []string
		for _, id := range []string{"calienta", "ex-bench_press", "ex-hollow_hold", "ex-back_squat"} {
			if _, tag, ok := strings.Cut(body, `id="`+id+`"`); ok {
				if tag, _, _ = strings.Cut(tag, ">"); strings.HasSuffix(tag, " open") {
					out = append(out, id)
				}
			}
		}
		return strings.Join(out, " ")
	}
	_, body := e.get("/gimnasio", "ana")
	start := fmt.Sprintf("/gimnasio?rutina=%d&amp;en=bench_press#toca", push)
	for _, s := range []string{`data-dia="2026-11-03"`, `data-paso="easy_cardio"`, "4 pasos", "10 × 20 kg", `data-paso="bench_press:52.5"`, start, `id="gym-hechas">0<`} {
		if !strings.Contains(body, s) {
			t.Errorf("falta %q", s)
		}
	}
	if strings.Count(body, `class="serie-form"`) != 5 {
		t.Error("el calentamiento parece una serie")
	}
	for _, c := range [][2]string{{"/gimnasio", "calienta"}, {"/gimnasio?en=bench_press", "ex-bench_press"}, {"/gimnasio?ver=hollow_hold", "ex-hollow_hold"}} {
		if got := open(c[0]); got != c[1] {
			t.Errorf("%s: abierto %q", c[0], got)
		}
	}
	if code, _, body := e.post("/gimnasio/serie", "ana", url.Values{"key": {"bench_press"}, "reps": {"x"}, "rutina": {fmt.Sprint(push)}}); code != 200 || strings.Contains(body, `id="calienta" open`) {
		t.Error("con una serie mal, tapa el error")
	}
	if got := e.done("ana"); got != "nada" {
		t.Fatalf("apunta algo: %s", got)
	}
	// Con una serie hecha hoy ya no se abre solo, tampoco en otra rutina.
	e.op("ana", "set.save", saveIn(setA, "bench_press", atNow, 8, 60), 200, nil)
	if got := open("/gimnasio"); got != "ex-bench_press" {
		t.Errorf("empezada: %q", got)
	}
	if got := open(fmt.Sprintf("/gimnasio?rutina=%d", legs)); got != "ex-back_squat" {
		t.Errorf("la otra: %q", got)
	}
}

// El asistente lo ve en las tools de siempre.
func TestToolsWarmup(t *testing.T) {
	e := newWebEnv(t)
	push, _ := routinesFor(t, e.svc, "ana")
	sess := apptest.Session(t, e.env.MCP, "ana")
	r, err := e.svc.store.routine(t.Context(), "ana", push)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.record(t.Context(), "ana", "Bench press 3x8 60kg rir 2", time.Date(2026, 10, 27, 19, 0, 0, 0, madrid), "web"); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		own   *[]warmLine
		text  string
		steps string
		ramps int
	}{
		{nil, "automático: Bici, remo o cinta, 5 min; ", "easy_cardio ", 3},
		{&[]warmLine{{Name: "almeja"}, {Name: "Puente de glúteo", Amount: "20 veces"}}, "Almeja, 12 por lado; Puente de glúteo, 20 veces", "clamshell glute_bridge", 3},
		{&[]warmLine{}, "sin calentamiento", "", 0},
	} {
		r.Warmup = c.own
		if _, err := e.svc.store.saveRoutine(t.Context(), "ana", r); err != nil {
			t.Fatal(err)
		}
		var all struct {
			Rutinas []struct{ Calentamiento string }
		}
		if msg := apptest.Call(t, sess, "entreno_rutinas", nil, &all); msg != "" || len(all.Rutinas) != 2 || !strings.HasPrefix(all.Rutinas[0].Calentamiento, c.text) {
			t.Errorf("rutinas: %s %+v", msg, all)
		}
		var today todayOut
		if msg := apptest.Call(t, sess, "entreno_hoy", nil, &today); msg != "" || !strings.HasPrefix(stepIDs(today.Calentamiento), c.steps) ||
			(c.steps == "") != (len(today.Calentamiento) == 0) || len(today.Ejercicios[0].Ramp) != c.ramps {
			t.Errorf("hoy: %s %+v", msg, today)
		}
	}
}

// Lo marcado es de ese día y de esa cuenta (testdata/calienta_prueba.mjs).
func TestWarmupMarks(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("sin node")
	}
	if out, err := exec.Command(node, "testdata/calienta_prueba.mjs").CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}
