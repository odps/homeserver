package entreno

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"regexp"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/jackc/pgx/v5"

	"homeserver/platform/apptest"
	"homeserver/platform/db"
	"homeserver/platform/dbtest"
	"homeserver/platform/seal"
)

type obj = map[string]any

// op llama a una operación y exige ese estado. out puede ser nil.
func (e *webEnv) op(user, op string, in any, want int, out any, header ...string) string {
	e.t.Helper()
	code, _, body := apptest.API(e.t, e.url, user, op, in, header...)
	if code != want {
		e.t.Fatalf("%s: %d, y no %d: %s", op, code, want, body)
	}
	if out != nil {
		if err := json.Unmarshal([]byte(body), out); err != nil {
			e.t.Fatal(err)
		}
	}
	return body
}

func (e *webEnv) today(user string) (out getOut) {
	e.t.Helper()
	e.op(user, "today.get", obj{}, 200, &out)
	return out
}

// done es lo apuntado hoy: «bench_press: 8×60 6×55 | …».
func (e *webEnv) done(user string) string {
	e.t.Helper()
	s := e.today(user).Session
	if s == nil {
		return "nada"
	}
	var out []string
	for _, x := range s.Exercises {
		line := x.Exercise + ":"
		for _, st := range x.Sets {
			line += fmt.Sprintf(" %d×%s", st.Reps, trimNum(st.Kg))
		}
		out = append(out, line)
	}
	return strings.Join(out, " | ")
}

func (e *webEnv) wantDone(user, want string) {
	e.t.Helper()
	if got := e.done(user); got != want {
		e.t.Fatalf("lo apuntado: %q, y no %q", got, want)
	}
}

const (
	setA  = "aaaaaaaaaaaaaaaa"
	setB  = "019b5a603f1c7d2a8a510c9f6e2b7d14"
	atNow = "2026-11-03T19:20:00+01:00" // el reloj de newWebEnv son las 19:30
)

func saveIn(id, key, at string, reps int, kg float64) obj {
	return obj{"exercise": key, "at": at, "set": obj{"id": id, "reps": reps, "kg": kg}}
}

// routinesFor deja dos rutinas: la de los martes y otra sin día.
func routinesFor(t *testing.T, svc *service, owner string) (push, legs int64) {
	t.Helper()
	save := func(r routine) int64 {
		id, err := svc.store.saveRoutine(t.Context(), owner, r)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	push = save(routine{Name: "Empuje", Days: []int{2}, Items: []routineItem{
		{Key: "bench_press", Sets: 3, Min: 6, Max: 8, RIR: 2, RestSec: 150, Note: "Pausa abajo"},
		{Key: "hollow_hold", Sets: 2, Min: 30, Max: 45, RIR: 1, RestSec: 60}}})
	legs = save(routine{Name: "Pierna", Items: []routineItem{{Key: "back_squat", Sets: 3, Min: 5, Max: 7, RIR: 2, RestSec: 180}}})
	return push, legs
}

func TestOpsToday(t *testing.T) {
	e := newWebEnv(t)
	ctx := t.Context()
	e.op("", "today.get", obj{}, 401, nil)
	if d := e.today("ana"); d.Day != "2026-11-03" || len(d.Week) != 7 || d.Week[0].RoutineID != "" || d.Session != nil || d.Weight != nil {
		t.Fatalf("sin nada: %+v", d)
	}
	routinesFor(t, e.svc, "ana")
	week := time.Date(2026, 10, 27, 19, 0, 0, 0, madrid)
	if _, err := e.svc.record(ctx, "ana", "Bench press 3x8 60kg rir 2", week, "web"); err != nil {
		t.Fatal(err)
	}
	d := e.today("ana")
	push, legs := d.Routines[0], d.Routines[1]
	if len(push.ID) != 36 || push.Name != "Empuje" || !slices.Equal(push.Days, []int{2}) || len(push.Items) != 2 || legs.Name != "Pierna" || len(legs.Days) != 0 {
		t.Fatalf("rutinas: %+v", d.Routines)
	}
	bench, hold := push.Items[0], push.Items[1]
	if bench.Exercise != "bench_press" || bench.Kind != "reps" || bench.Sets != 3 || bench.RestS != 150 || bench.Note != "Pausa abajo" ||
		bench.Target.Kg <= 60 || bench.Target.Reps != 6 || *bench.Target.RIR != 2 || bench.Advice == "" || bench.Goal == "" ||
		bench.Last == nil || *bench.Last != (lastDTO{"2026-10-27", "3×8 · 60 kg · RIR 2"}) {
		t.Fatalf("press: %+v", bench)
	}
	if hold.Kind != "time" || hold.Target.Seconds != 30 || hold.Target.Reps != 0 || hold.Last != nil {
		t.Fatalf("por tiempo: %+v", hold)
	}
	// Los martes, la suya; los demás días, la rotación.
	if w := d.Week; w[0].RoutineID != push.ID || w[7-1].Day != "2026-11-09" || w[1].RoutineID != legs.ID {
		t.Fatalf("semana: %+v", w)
	}
	// Talia apunta otra cosa hoy: sale, con ids para poder corregirla.
	if _, err := e.svc.record(ctx, "ana", "Farmer carry 2x20m 22kg/ea", e.svc.clock(), "asistente"); err != nil {
		t.Fatal(err)
	}
	s := e.today("ana").Session
	if s == nil || s.Day != "2026-11-03" || s.StartedAt != "2026-11-03T19:30:00+01:00" || s.FinishedAt != "" || len(s.Exercises) != 1 {
		t.Fatalf("sesión: %+v", s)
	}
	if x := s.Exercises[0]; x.Kind != "distance" || !x.PerSide || len(x.Sets) != 2 || x.Sets[0].Meters != 20 || x.Sets[0].ID == "" || x.Sets[0].ID == x.Sets[1].ID {
		t.Fatalf("sin id: %+v", x)
	}
}

// Un ejercicio propio que se apuntó en segundos o metros sale así: por repeticiones, corregirlo
// le vaciaría lo que tiene. Y dicho dos veces, sale dos veces.
func TestOpsOwnExercise(t *testing.T) {
	e := newWebEnv(t)
	for _, x := range []struct{ name, sets, kind string }{{"Cosa quieta", "2x40s", "time"}, {"Cosa andando", "2x20m", "distance"}, {"Cosa normal", "2x8 20kg", "reps"}} {
		key, err := e.svc.store.addCustom(t.Context(), "ana", x.name, "reps")
		if err != nil {
			t.Fatal(err)
		}
		for range 2 {
			if _, err := e.svc.record(t.Context(), "ana", x.name+" "+x.sets, e.svc.clock(), "asistente"); err != nil {
				t.Fatal(err)
			}
		}
		n := 0
		for _, d := range e.today("ana").Session.Exercises {
			if d.Exercise == key {
				if n++; d.Kind != x.kind || len(d.Sets) != 2 {
					t.Errorf("%s: %+v", x.name, d)
				}
			}
		}
		if n != 2 {
			t.Errorf("%s sale %d veces", x.name, n)
		}
	}
}

// El catálogo entero, y en lo que la persona ha hecho, por dónde empezar.
func TestOpsExercises(t *testing.T) {
	e := newWebEnv(t)
	ctx := t.Context()
	e.op("", "exercises.get", obj{}, 401, nil)
	own, err := e.svc.store.addCustom(ctx, "ana", "Aparato raro", "reps")
	if err != nil {
		t.Fatal(err)
	}
	still, err := e.svc.store.addCustom(ctx, "ana", "Postura rara", "time")
	if err != nil {
		t.Fatal(err)
	}
	for day, text := range map[string]string{
		"2026-10-20": "Bench press 3x8 55kg",
		"2026-10-27": "Bench press 3x6 60kg rir 0\nAparato raro 2x40s",
		"2026-11-03": "Bench press 3x1 90kg", // hoy no es «la última vez»
	} {
		if _, err := e.svc.record(ctx, "ana", text, apptest.Day(day).Add(18*time.Hour), "web"); err != nil {
			t.Fatal(err)
		}
	}
	get := func(user string) map[string]knownDTO {
		var out exercisesOut
		e.op(user, "exercises.get", obj{}, 200, &out)
		by, names := map[string]knownDTO{}, map[string]bool{}
		for _, x := range out.Exercises {
			if by[x.Exercise].Name != "" || names[fold(x.Name)] || x.Name == "" || !slices.Contains([]string{"reps", "time", "distance"}, x.Kind) {
				t.Errorf("repetido o a medias: %+v", x)
			}
			by[x.Exercise], names[fold(x.Name)] = x, true
		}
		return by
	}
	ana := get("ana")
	if len(ana) < 800 {
		t.Errorf("solo hay %d", len(ana))
	}
	bench := ana["bench_press"]
	if bench.Name != "Press de banca con barra" || bench.About != "Pecho · barra" || !slices.Contains(bench.Aliases, "bench press") ||
		bench.Last == nil || bench.Last.Day != "2026-10-27" || bench.Start == nil || *bench.Start != (amountDTO{Reps: 6, Kg: 60}) {
		t.Errorf("press: %+v %+v", bench, bench.Last)
	}
	if x := ana[own]; x.Name != "Aparato raro" || x.Kind != "time" || x.Start == nil || x.Start.Seconds != 40 {
		t.Errorf("el suyo: %+v", x)
	}
	if x := ana[still]; x.Name != "Postura rara" || x.Kind != "time" || x.Last != nil {
		t.Errorf("el suyo por tiempo, sin hacer: %+v", x)
	}
	if x := ana["hollow_hold"]; x.Kind != "time" || x.Last != nil || x.Start != nil {
		t.Errorf("uno sin hacer: %+v", x)
	}
	luis := get("luis")
	if luis[own].Name != "" || luis["bench_press"].Last != nil {
		t.Error("luis ve lo de ana")
	}
	// Todo lo que sale se puede apuntar.
	for _, key := range []string{own, "w9", "farmer_carry"} {
		if ana[key].Name == "" {
			t.Errorf("falta %s", key)
		}
		e.op("ana", "set.save", saveIn(newSetID(), key, atNow, 8, 20), 200, nil)
	}
	// Una serie mal apuntada no cambia cómo se mide el suyo.
	if _, err := e.svc.logSet(ctx, "ana", still, setLog{Reps: 40}, apptest.Day("2026-10-27").Add(18*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if x := get("ana")[still]; x.Kind != "time" || x.Start != nil || x.Last == nil {
		t.Errorf("el suyo, mal apuntado: %+v", x)
	}
}

// A media sesión, la rutina de hoy sigue siendo la de hoy aunque vaya por rotación.
func TestOpsRotation(t *testing.T) {
	e := newWebEnv(t)
	for _, r := range []routine{{Name: "A", Items: []routineItem{{Key: "bench_press", Sets: 1, Min: 6, Max: 8}}}, {Name: "B", Items: []routineItem{{Key: "back_squat", Sets: 1, Min: 6, Max: 8}}}} {
		if _, err := e.svc.store.saveRoutine(t.Context(), "ana", r); err != nil {
			t.Fatal(err)
		}
	}
	e.op("ana", "set.save", saveIn(setA, "bench_press", atNow, 8, 60), 200, nil)
	d := e.today("ana")
	if a, b := d.Routines[0].ID, d.Routines[1].ID; d.Week[0].RoutineID != a || d.Week[1].RoutineID != b {
		t.Fatalf("semana: %+v", d.Week)
	}
}

func TestOpsSet(t *testing.T) {
	e := newWebEnv(t)
	ctx := t.Context()
	var out saveSetOut
	e.op("ana", "set.save", saveIn(setA, "bench_press", atNow, 8, 60), 200, &out)
	if out.Day != "2026-11-03" || out.Set.ID != setA || out.Set.Reps != 8 || out.Set.Kg != 60 {
		t.Fatalf("apuntar: %+v", out)
	}
	e.op("ana", "set.save", saveIn(setB, "bench_press", atNow, 8, 60), 200, nil)
	// Otra vez lo mismo, con otra clave: no se repite.
	e.op("ana", "set.save", saveIn(setA, "bench_press", atNow, 8, 60), 200, nil)
	e.wantDone("ana", "bench_press: 8×60 8×60")
	// Corregir: va entera, se queda en su sitio y no la mueven ni la hora ni el ejercicio.
	e.op("ana", "set.save", obj{"exercise": "back_squat", "at": "2026-10-20T10:00:00+02:00", "set": obj{"id": setA, "reps": 6, "kg": 62.504, "rir": 1}}, 200, &out)
	if out.Day != "2026-11-03" || out.Set.Kg != 62.5 {
		t.Fatalf("corregir: %+v", out)
	}
	e.wantDone("ana", "bench_press: 6×62,5 8×60")
	e.op("ana", "set.save", obj{"exercise": "bench_press", "at": atNow, "set": obj{"id": setA, "reps": 5}}, 200, nil)
	if x := e.today("ana").Session.Exercises[0].Sets[0]; x.RIR != nil || x.Kg != 0 || x.Reps != 5 {
		t.Fatalf("lo que no se manda se vacía: %+v", x)
	}
	// La que se apuntó en la web también.
	in := `{"key":"bench_press","reps":9,"kg":50,"id":"bbbbbbbbbbbbbbbb"}`
	if code, _, body := e.do("POST", "/api/serie", "ana", strings.NewReader(in), "application/json"); code != 200 {
		t.Fatalf("%d %s", code, body)
	}
	e.op("ana", "set.save", saveIn("bbbbbbbbbbbbbbbb", "bench_press", atNow, 10, 50), 200, nil)
	e.wantDone("ana", "bench_press: 5×0 8×60 10×50")
	// Lo apuntado se ha pasado a otro ejercicio: la corrección va a donde esté.
	if _, err := e.svc.moveExercise(ctx, "ana", "bench_press", "dumbbell_bench_press", nil); err != nil {
		t.Fatal(err)
	}
	e.op("ana", "set.save", saveIn(setA, "bench_press", atNow, 7, 20), 200, nil)
	e.wantDone("ana", "dumbbell_bench_press: 7×20 8×60 10×50")
	e.op("ana", "set.delete", obj{"set_id": setB}, 200, nil)
	e.op("ana", "set.delete", obj{"set_id": setB}, 200, nil) // ya no está
	e.wantDone("ana", "dumbbell_bench_press: 7×20 10×50")

	for name, in := range map[string]obj{
		"sin id":         saveIn("", "bench_press", atNow, 8, 60),
		"id raro":        saveIn("NO-ES-UN-ID", "bench_press", atNow, 8, 60),
		"sin cantidad":   saveIn("cccccccccccccccc", "bench_press", atNow, 0, 60),
		"negativa":       saveIn("cccccccccccccccc", "bench_press", atNow, -1, 60),
		"mucha carga":    saveIn("cccccccccccccccc", "bench_press", atNow, 8, 1001),
		"otro ejercicio": saveIn("cccccccccccccccc", "no_existe", atNow, 8, 60),
		"clave rara":     saveIn("cccccccccccccccc", "\x00", atNow, 8, 60),
		"hora":           saveIn("cccccccccccccccc", "bench_press", "ayer", 8, 60),
		"rir":            {"exercise": "bench_press", "at": atNow, "set": obj{"id": setA, "reps": 8, "rir": 11}},
	} {
		if body := e.op("ana", "set.save", in, 400, nil); strings.Contains(body, "json") {
			t.Errorf("%s: %s", name, body)
		}
	}
	for _, id := range []string{"", "\x00", "no", strings.Repeat("a", 5000)} {
		e.op("ana", "set.delete", obj{"set_id": id}, 200, nil)
	}
	e.wantDone("ana", "dumbbell_bench_press: 7×20 10×50")
}

// Las series que no traen id tienen uno que no cambia al quitar o corregir otra: la app puede
// llevar en la cola varias cosas que hizo viendo lo mismo.
func TestOpsSetWithoutID(t *testing.T) {
	e := newWebEnv(t)
	if _, err := e.svc.record(t.Context(), "luis", "Bench press 1x8 60kg\n1x7 60kg\n1x6 60kg\nDolor de hombro", e.svc.clock(), "asistente"); err != nil {
		t.Fatal(err)
	}
	sets := e.today("luis").Session.Exercises[0].Sets
	e.op("luis", "set.delete", obj{"set_id": sets[0].ID}, 200, nil)
	e.op("luis", "set.save", saveIn(sets[1].ID, "bench_press", atNow, 9, 60), 200, nil)
	e.op("luis", "set.delete", obj{"set_id": sets[2].ID}, 200, nil)
	e.wantDone("luis", "bench_press: 9×60")
	// Sin series, el ejercicio se va; la sesión no, que tiene una nota.
	e.op("luis", "set.delete", obj{"set_id": sets[1].ID}, 200, nil)
	if s := e.today("luis").Session; s == nil || len(s.Exercises) != 0 {
		t.Fatalf("queda: %+v", s)
	}
	// Una que creó la propia app, sí.
	e.op("eva", "set.save", saveIn(setA, "bench_press", atNow, 8, 60), 200, nil)
	e.op("eva", "set.delete", obj{"set_id": setA}, 200, nil)
	if list, err := e.svc.store.sessions(t.Context(), "eva", time.Time{}, e.svc.clock(), 0); err != nil || len(list) != 0 {
		t.Fatalf("deja una sesión vacía: %+v %v", list, err)
	}
}

// Lo que llega tarde va al día en que se hizo, y una hora imposible, al límite.
func TestOpsLate(t *testing.T) {
	e := newWebEnv(t)
	for i, x := range []struct{ at, day string }{
		{"2026-10-30T20:00:00+01:00", "2026-10-30"},
		{"2026-10-31T23:30:00Z", "2026-11-01"}, // en Madrid ya es mañana
		{"1970-01-01T00:00:00Z", "2026-10-04"},
		{"2031-01-01T00:00:00Z", "2026-11-03"},
	} {
		var out saveSetOut
		in := saveIn(fmt.Sprintf("%016x", i+1), "bench_press", x.at, 8, 60)
		if e.op("ana", "set.save", in, 200, &out); out.Day != x.day {
			t.Errorf("%s: %s, y no %s", x.at, out.Day, x.day)
		}
		if e.op("ana", "set.save", in, 200, &out); out.Day != x.day {
			t.Errorf("%s, otra vez: %s", x.at, out.Day)
		}
	}
	list, err := e.svc.store.sessions(t.Context(), "ana", time.Time{}, e.svc.clock(), 0)
	if err != nil || len(list) != 4 {
		t.Fatalf("sesiones: %+v %v", list, err)
	}
}

func TestOpsFinish(t *testing.T) {
	e := newWebEnv(t)
	if body := e.op("ana", "session.finish", obj{"day": "2026-11-03", "at": atNow}, 200, nil); body != "{}" {
		t.Fatalf("sin nada apuntado: %s", body)
	}
	e.op("ana", "set.save", saveIn(setA, "bench_press", "2026-11-03T19:00:00+01:00", 8, 60), 200, nil)
	e.op("luis", "set.save", saveIn(setA, "bench_press", "2026-11-03T19:00:00+01:00", 8, 60), 200, nil)
	for _, x := range []struct{ day, at, want string }{
		{"2026-11-03", atNow, atNow},
		{"2026-11-03", "2026-11-03T18:25:00Z", "2026-11-03T19:25:00+01:00"}, // otra vez, y la cambia
		{"2026-11-03", "2026-11-03T10:00:00+01:00", "2026-11-03T19:00:00+01:00"},
		{"2031-01-01", "2031-01-01T00:00:00Z", "2026-11-03T19:30:00+01:00"},
	} {
		var out finishOut
		e.op("ana", "session.finish", obj{"day": x.day, "at": x.at}, 200, &out)
		if s := out.Session; s == nil || s.Day != "2026-11-03" || s.FinishedAt != x.want || len(s.Exercises) != 1 {
			t.Errorf("%+v: %+v", x, s)
		}
	}
	// Terminar no cierra nada, y la sesión no es la de otra persona.
	e.op("ana", "set.save", saveIn(setB, "bench_press", atNow, 7, 60), 200, nil)
	if s := e.today("ana").Session; s.FinishedAt == "" || len(s.Exercises[0].Sets) != 2 {
		t.Errorf("después de terminar: %+v", s)
	}
	if s := e.today("luis").Session; s.FinishedAt != "" {
		t.Errorf("la de luis: %+v", s)
	}
	for _, in := range []obj{{"day": "ayer", "at": atNow}, {"day": "2026-11-03", "at": ""}} {
		e.op("ana", "session.finish", in, 400, nil)
	}
}

func TestOpsWeight(t *testing.T) {
	e := newWebEnv(t)
	ctx := t.Context()
	fat := 18.5
	e.svc.store.saveBody(ctx, "ana", e.svc.clock(), bodyLog{Fat: &fat}, true)
	var out saveWeightOut
	e.op("ana", "weight.save", obj{"day": "2026-10-28", "kg": 79}, 200, nil)
	e.op("ana", "weight.save", obj{"day": "2026-11-03", "kg": 80}, 200, nil)
	e.op("ana", "weight.save", obj{"day": "2026-11-03", "kg": 78}, 200, &out)
	if w := out.Weight; w == nil || w.Day != "2026-11-03" || w.Kg != 78 || w.Avg7 != 78.5 {
		t.Fatalf("peso: %+v", w)
	}
	if w := e.today("ana").Weight; w == nil || w.Kg != 78 {
		t.Fatalf("en lo de hoy: %+v", w)
	}
	if b, _, err := e.svc.store.bodyOn(ctx, "ana", e.svc.clock()); err != nil || b.Fat == nil || *b.Fat != fat {
		t.Fatalf("se ha llevado lo demás del día: %+v %v", b, err)
	}
	e.op("ana", "weight.save", obj{"day": "1970-01-01", "kg": 70}, 200, nil)
	e.op("ana", "weight.save", obj{"day": "2031-01-01", "kg": 77}, 200, nil)
	list, _ := e.svc.store.bodyLogs(ctx, "ana", time.Time{}, time.Time{})
	if len(list) != 3 || *list[0].Kg != 77 || list[2].Day.Format(time.DateOnly) != "2026-10-04" {
		t.Fatalf("días: %+v", list)
	}
	for _, in := range []obj{{"day": "2026-11-03", "kg": 7}, {"day": "2026-11-03", "kg": 1000}, {"day": "", "kg": 70}} {
		e.op("ana", "weight.save", in, 400, nil)
	}
	if w := e.today("luis").Weight; w != nil {
		t.Fatalf("luis ve el de ana: %+v", w)
	}
}

func TestOpsProgress(t *testing.T) {
	e := newWebEnv(t)
	for at, text := range map[string]string{"2026-09-22": "Bench press 3x8 60kg", "2026-10-27": "Bench press 3x8 65kg", "2026-10-29": "Lat machine 3x8 40kg"} {
		if _, err := e.svc.record(t.Context(), "ana", text, apptest.Day(at).Add(18*time.Hour), "web"); err != nil {
			t.Fatal(err)
		}
	}
	var out progressOut
	e.op("ana", "progress.get", obj{}, 200, &out)
	if w := out.Weeks; len(w) != 12 || w[11] != (weekDTO{"2026-11-02", 0}) || w[10] != (weekDTO{"2026-10-26", 2}) || w[5].Sessions != 1 {
		t.Errorf("semanas: %+v", w)
	}
	if r := out.Records; len(r) != 1 || r[0].Exercise != "bench_press" || r[0].Day != "2026-10-27" || r[0].Kg <= r[0].PrevKg || r[0].Name == "" {
		t.Errorf("récords: %+v", r)
	}
	if e.op("luis", "progress.get", obj{}, 200, &out); len(out.Records) != 0 || out.Weeks[10].Sessions != 0 {
		t.Errorf("luis ve lo de ana: %+v", out)
	}
}

// Repetir una petición con su clave, porque se perdió la respuesta, no la hace otra vez: una
// serie quitada después no vuelve.
func TestOpsRepeat(t *testing.T) {
	e := newWebEnv(t)
	key := []string{"Idempotency-Key", "prueba-0123456789"}
	in := saveIn(setA, "bench_press", atNow, 8, 60)
	first := e.op("ana", "set.save", in, 200, nil, key...)
	e.op("ana", "set.delete", obj{"set_id": setA}, 200, nil)
	if again := e.op("ana", "set.save", in, 200, nil, key...); again != first {
		t.Fatalf("repetida: %s y %s", first, again)
	}
	e.wantDone("ana", "nada")
	e.op("ana", "set.save", saveIn(setA, "bench_press", atNow, 9, 60), 422, nil, key...)
	e.op("luis", "set.save", in, 200, nil, key...)
	e.wantDone("luis", "bench_press: 8×60")
}

// Lo de otra persona no se ve ni se toca, aunque los ids sean los mismos.
func TestOpsForeign(t *testing.T) {
	e := newWebEnv(t)
	routinesFor(t, e.svc, "ana")
	e.op("ana", "set.save", saveIn(setA, "bench_press", atNow, 8, 60), 200, nil)
	key, err := e.svc.store.addCustom(t.Context(), "ana", "Aparato raro", "reps")
	if err != nil {
		t.Fatal(err)
	}
	before := e.op("ana", "today.get", obj{}, 200, nil)
	e.op("luis", "set.save", saveIn("cccccccccccccccc", key, atNow, 8, 60), 400, nil)
	e.op("luis", "set.save", saveIn(setA, "bench_press", atNow, 1, 1), 200, nil)
	e.wantDone("luis", "bench_press: 1×1")
	e.op("luis", "set.delete", obj{"set_id": setA}, 200, nil)
	e.op("luis", "session.finish", obj{"day": "2026-11-03", "at": atNow}, 200, nil)
	e.op("luis", "weight.save", obj{"day": "2026-11-03", "kg": 90}, 200, nil)
	if after := e.op("ana", "today.get", obj{}, 200, nil); after != before {
		t.Errorf("luis ha tocado lo de ana:\n%s\n%s", before, after)
	}
	if d := e.today("luis"); len(d.Routines) != 0 || d.Session != nil {
		t.Errorf("luis ve lo de ana: %+v", d)
	}
}

// La huella cambia con todo lo que sale en la respuesta, lo escriba quien lo escriba.
func TestOpsETag(t *testing.T) {
	e := newWebEnv(t)
	ctx, st := t.Context(), e.svc.store
	now := e.svc.clock()
	e.svc.now = func() time.Time { return now }
	ask := func(op, tag string) (int, string) {
		code, h, _ := apptest.API(t, e.url, "ana", op, obj{}, "If-None-Match", tag)
		return code, h.Get("ETag")
	}
	kg := 78.4
	var push, sid int64
	tags := map[string]string{}
	for _, x := range []struct {
		name string
		do   func() error
	}{
		{"nada", func() error { return nil }},
		{"una rutina", func() error { push, _ = routinesFor(t, e.svc, "ana"); return nil }},
		{"Talia apunta", func() error {
			res, err := e.svc.record(ctx, "ana", "Bench press 3x8 60kg", now, "asistente")
			sid = res.SessionID
			return err
		}},
		{"la web apunta", func() error {
			_, err := e.svc.logSet(ctx, "ana", "bench_press", setLog{Reps: 8, ID: setB}, now)
			return err
		}},
		{"terminar", func() error { return st.finishDay(ctx, "ana", now, now) }},
		{"el peso", func() error { _, err := st.saveBody(ctx, "ana", now, bodyLog{Kg: &kg}, true); return err }},
		{"quitar el peso", func() error { return st.deleteBody(ctx, "ana", now) }},
		{"borrar la sesión", func() error { return st.deleteSession(ctx, "ana", sid) }},
		{"borrar la rutina", func() error { return st.deleteRoutine(ctx, "ana", push) }},
		{"mañana", func() error { now = now.AddDate(0, 0, 1); return nil }},
	} {
		if err := x.do(); err != nil {
			t.Fatalf("%s: %v", x.name, err)
		}
		for _, op := range []string{"today.get", "progress.get", "exercises.get"} {
			code, tag := ask(op, tags[op])
			if code != 200 || tag == tags[op] || tag == "" {
				t.Errorf("%s, tras %s: %d con la misma huella", op, x.name, code)
			}
			if code, _ := ask(op, tag); code != 304 {
				t.Errorf("%s, tras %s y sin cambiar nada más: %d", op, x.name, code)
			}
			tags[op] = tag
		}
	}
}

// Todo lo que escribe en una tabla con disparadores toma antes que nada el cerrojo del motor.
// Con dos, la serie de la web y la de la app a la vez se pisarían.
func TestOneLock(t *testing.T) {
	// Aquí, con más de una conexión: uno escribe y otro mira.
	env, logs := apptest.NewEnv(t, Spec())
	ctx, now := t.Context(), time.Date(2026, 11, 3, 19, 30, 0, 0, madrid)
	svc := newService(env, func() time.Time { return now })
	svc.reg.Mount()
	e := &webEnv{t, env, logs, svc, apptest.Serve(t, env)}
	st := svc.store
	push, _ := routinesFor(t, e.svc, "ana")
	kg := 78.4
	var sid int64
	for name, write := range map[string]func() error{
		"sesión":        func() error { _, err := st.saveSession(ctx, "ana", now, "web", nil, nil); return err },
		"añadir":        func() error { return st.addToSession(ctx, "ana", sid, []string{"nota"}, nil) },
		"borrar sesión": func() error { return st.deleteSession(ctx, "ana", sid) },
		"serie":         func() error { _, err := e.svc.logSet(ctx, "ana", "bench_press", setLog{Reps: 8}, now); return err },
		"terminar":      func() error { return st.finishDay(ctx, "ana", now, now) },
		"peso":          func() error { _, err := st.saveBody(ctx, "ana", now, bodyLog{Kg: &kg}, true); return err },
		"borrar peso":   func() error { return st.deleteBody(ctx, "ana", now) },
		"ejercicio":     func() error { _, err := st.addCustom(ctx, "ana", "Raro", ""); return err },
		"pasar":         func() error { _, err := st.moveExercise(ctx, "ana", "bench_press", "back_squat", nil); return err },
		"rutina":        func() error { routinesFor(t, e.svc, "ana"); return nil },
		"borrar rutina": func() error { return st.deleteRoutine(ctx, "ana", push) },
		"cambiar rutina": func() error {
			r, _ := st.routines(ctx, "ana")
			_, err := st.saveRoutine(ctx, "ana", r[len(r)-1])
			return err
		},
		"operación": func() error {
			if code, _, body := apptest.API(t, e.url, "ana", "set.save", saveIn(setA, "bench_press", atNow, 8, 60)); code != 200 {
				return errors.New(body)
			}
			return nil
		},
	} {
		t.Run(name, func(t *testing.T) {
			res, err := e.svc.record(ctx, "ana", "Bench press 3x8 60kg", now, "web")
			if err != nil {
				t.Fatal(err)
			}
			sid = res.SessionID
			done := make(chan error, 1)
			var waiting, rows int
			err = e.svc.reg.Write(ctx, "ana", func(_ context.Context, tx pgx.Tx) error {
				go func() { done <- write() }()
				for waiting == 0 { // con el plazo del test
					if err := tx.QueryRow(ctx, `SELECT count(DISTINCT w.pid), count(r.relation) FROM pg_locks h
						JOIN pg_locks w ON w.locktype = 'advisory' AND NOT w.granted AND (w.classid, w.objid, w.objsubid) = (h.classid, h.objid, h.objsubid)
						LEFT JOIN pg_locks r ON r.pid = w.pid AND r.mode = 'RowExclusiveLock'
							AND r.relation IN ('sessions'::regclass, 'entries'::regclass, 'routines'::regclass, 'custom_exercises'::regclass, 'body_logs'::regclass)
						WHERE h.locktype = 'advisory' AND h.granted AND h.pid = pg_backend_pid()`).Scan(&waiting, &rows); err != nil {
						return err
					}
					select {
					case err := <-done:
						done <- err
						return fmt.Errorf("ha escrito sin esperar: %v", err)
					default:
					}
				}
				return nil
			})
			if err != nil || rows != 0 {
				t.Fatalf("filas cogidas antes del cerrojo: %d, %v", rows, err)
			}
			if err := <-done; err != nil {
				t.Fatal(err)
			}
		})
	}
}

// Talia apunta mientras llega la primera serie de la app: queda una sesión, no dos.
func TestRecordOneSession(t *testing.T) {
	env, _ := apptest.NewEnv(t, Spec())
	ctx, now := t.Context(), time.Date(2026, 11, 3, 19, 30, 0, 0, madrid)
	svc := newService(env, func() time.Time { return now })
	done := make(chan error, 1)
	err := svc.reg.Write(ctx, "ana", func(_ context.Context, tx pgx.Tx) error {
		go func() {
			_, err := svc.record(ctx, "ana", "Lat machine 3x10 50kg", now, "asistente")
			done <- err
		}()
		for waiting := 0; waiting == 0; { // con el plazo del test
			if err := tx.QueryRow(ctx, `SELECT count(*) FROM pg_locks h JOIN pg_locks w ON w.locktype = 'advisory' AND NOT w.granted
				AND (w.classid, w.objid, w.objsubid) = (h.classid, h.objid, h.objsubid)
				WHERE h.locktype = 'advisory' AND h.granted AND h.pid = pg_backend_pid()`).Scan(&waiting); err != nil {
				return err
			}
		}
		st := svc.store
		st.db, st.write = tx, nil
		_, err := st.appendSet(ctx, "ana", now, "bench_press", setLog{Reps: 8, ID: setA})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if list, err := svc.store.sessions(ctx, "ana", now, now, 0); err != nil || len(list) != 1 || len(list[0].Exercises) != 2 {
		t.Fatalf("sesiones: %+v %v", list, err)
	}
}

func TestOpsPrivacy(t *testing.T) {
	e := newWebEnv(t)
	routinesFor(t, e.svc, "ana")
	e.op("ana", "set.save", saveIn(setA, "bench_press", atNow, 8, 61.25), 200, nil)
	e.op("ana", "set.save", saveIn(setB, "bench_press", atNow, 8, 61.25), 200, nil)
	e.op("ana", "session.finish", obj{"day": "2026-11-03", "at": atNow}, 200, nil)
	e.op("ana", "weight.save", obj{"day": "2026-11-03", "kg": 78.45}, 200, nil)
	e.op("ana", "set.delete", obj{"set_id": setA}, 200, nil)
	words := []string{"bench_press", "banca", "Empuje", "Pausa", "61.25", "78.45", "reps", setA}
	for _, table := range []string{"sessions", "entries", "routines", "body_logs", "changes", "idempotency"} {
		apptest.NoPlain(t, e.env.DB, table, words...)
	}
	e.op("ana", "set.save", saveIn("cccccccccccccccc", "secreto_mio", atNow, 8, 60), 400, nil)
	for _, w := range append(words, "secreto_mio") {
		if strings.Contains(e.logs.String(), w) {
			t.Errorf("en el log sale %q", w)
		}
	}
	// El motor tira lo caducado, con su tarea.
	later := e.svc.clock().AddDate(0, 0, 40)
	e.svc.now = func() time.Time { return later }
	if err := e.svc.reg.Purge(t.Context()); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := e.env.DB.QueryRow(t.Context(), `SELECT count(*) FROM idempotency`).Scan(&n); err != nil || n != 0 {
		t.Errorf("quedan %d respuestas guardadas: %v", n, err)
	}
}

// TestMigrateOperations: una base de la versión anterior, con datos, pasa a la 005 y no cambia
// nada de lo que había; y el SQL de aquella versión sigue valiendo, que el updater puede
// volver a ella.
func TestMigrateOperations(t *testing.T) {
	ctx := t.Context()
	name, pool := dbtest.Schema(t)
	old := fstest.MapFS{}
	files, _ := fs.Glob(migrations, "migrations/00[1-4]_*.sql")
	for _, f := range files {
		b, err := migrations.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		old[f] = &fstest.MapFile{Data: b}
	}
	if len(old) != 4 {
		t.Fatalf("migraciones: %v", files)
	}
	if err := db.Migrate(ctx, pool, name, old, "migrations"); err != nil {
		t.Fatal(err)
	}
	box, err := seal.New(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	st := store{db: pool, box: box}
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	sealed := func(ctx string, v any) []byte { b, _ := box.SealJSON(ctx, v); return b }
	entry := func(n int) []byte {
		return sealed(sealEntry, exerciseLog{Key: "bench_press", Sets: slices.Repeat([]setLog{{Reps: 8, Kg: 60}}, n)})
	}
	// Lo que escribe la versión anterior, tal como lo escribe.
	write := func(day string) {
		t.Helper()
		var sid int64
		if err := pool.QueryRow(ctx, `INSERT INTO sessions (owner, day, started_at, source, sealed) VALUES ($1, $2, $3, 'web', $4) RETURNING id`,
			"ana", day, apptest.Day(day), sealed(sealSession, sessionData{Notes: []string{"nota"}})).Scan(&sid); err != nil {
			t.Fatal(err)
		}
		exec(`INSERT INTO entries (session_id, owner, position, ex_token, sealed) VALUES ($1, $2, 0, $3, $4)`, sid, "ana", st.exToken("bench_press"), entry(2))
		exec(`INSERT INTO routines (owner, position, sealed) VALUES ($1, (SELECT coalesce(max(position) + 1, 0) FROM routines WHERE owner = $1), $2)`,
			"ana", sealed(sealRoutine, routine{Name: "Empuje " + day, Items: []routineItem{{Key: "bench_press", Sets: 3, Min: 6, Max: 8}}}))
		exec(`INSERT INTO custom_exercises (owner, sealed) VALUES ($1, $2)`, "ana", sealed(sealCustom, customData{Name: "Raro", Kind: "reps"}))
		exec(`INSERT INTO body_logs (owner, day, sealed) VALUES ($1, $2, $3) ON CONFLICT (owner, day) DO UPDATE SET sealed = EXCLUDED.sealed, updated_at = now()`,
			"ana", day, sealed(sealBody, bodyLog{Note: "x"}))
	}
	tables := []string{"sessions", "entries", "routines", "custom_exercises", "body_logs"}
	dump := func(table string) []string {
		t.Helper()
		rows, _ := pool.Query(ctx, `SELECT (to_jsonb(x) - 'uid' - 'rev' - 'finished_at')::text FROM `+table+` x ORDER BY 1`)
		out, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	write("2026-10-27")
	write("2026-10-29")
	before := map[string][]string{}
	for _, table := range tables {
		before[table] = dump(table)
	}
	if err := db.Migrate(ctx, pool, name, migrations, "migrations"); err != nil {
		t.Fatal(err)
	}
	for _, table := range tables {
		if after := dump(table); len(after) != 2 || !slices.Equal(after, before[table]) {
			t.Fatalf("la migración ha cambiado %s:\n%q\n%q", table, before[table], after)
		}
	}
	// Cada fila, con su línea al día.
	check := func(alive, dead int) {
		t.Helper()
		sum := 0
		for _, table := range tables {
			var n, bad int
			if err := pool.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE x.rev = 0 OR c.seq IS DISTINCT FROM x.rev OR c.deleted)
				FROM `+table+` x LEFT JOIN changes c ON c.entity_id = x.uid AND c.owner = x.owner`).Scan(&n, &bad); err != nil || bad != 0 {
				t.Fatalf("%s: %d filas sin su línea, %v", table, bad, err)
			}
			sum += n
		}
		var gone int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM changes WHERE deleted`).Scan(&gone); err != nil || sum != alive || gone != dead {
			t.Fatalf("filas: %d, y no %d; lápidas: %d, y no %d (%v)", sum, alive, gone, dead, err)
		}
	}
	check(10, 0)
	write("2026-10-31")
	write("2026-10-27") // el peso de ese día ya estaba
	check(19, 0)
	exec(`UPDATE entries SET sealed = $2 WHERE owner = $1`, "ana", entry(3))
	exec(`DELETE FROM sessions WHERE owner = $1 AND day = '2026-10-29'`, "ana") // y sus ejercicios, en cascada
	exec(`DELETE FROM routines WHERE owner = $1 AND position = 0`, "ana")
	check(16, 3)
	list, err := st.sessions(ctx, "ana", time.Time{}, apptest.Day("2026-11-03"), 0)
	if err != nil || len(list) != 3 || list[0].Finished != nil || len(list[0].Exercises[0].Sets) != 3 {
		t.Fatalf("sesiones: %+v %v", list, err)
	}
}

var uuids = regexp.MustCompile(`[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f-]{21}`)

// Los ejemplos que leen también los tests de la app de Android: un entreno inventado.
func TestFixtures(t *testing.T) {
	e := newWebEnv(t)
	ctx := t.Context()
	// Los ids salen al azar: en los ejemplos, por el orden en que aparecen, y siempre el mismo
	// para la misma cosa.
	fixed := map[string]string{}
	save := func(name, op string, in any, code int) {
		t.Helper()
		body := e.op("ana", op, in, code, nil, "X-Request-Id", "prueba-entreno")
		apptest.Fixture(t, "entreno", name, []byte(uuids.ReplaceAllStringFunc(body, func(id string) string {
			if fixed[id] == "" {
				fixed[id] = fmt.Sprintf("019b5a60-3f1c-7d2a-8a51-%012d", len(fixed)+1)
			}
			return fixed[id]
		})))
	}
	record := func(day, text string) {
		t.Helper()
		if res, err := e.svc.record(ctx, "ana", text, apptest.Day(day).Add(18*time.Hour), "web"); err != nil || len(res.Unknown) > 0 {
			t.Fatalf("%s: %+v %v", day, res, err)
		}
	}
	save("today.get-vacio", "today.get", obj{}, 200)
	save("progress.get-vacio", "progress.get", obj{}, 200)
	save("session.finish-nada", "session.finish", obj{"day": "2026-11-03", "at": atNow}, 200)

	custom, err := e.svc.store.addCustom(ctx, "ana", "Máquina de press inclinado convergente con agarre neutro y apoyo en el pecho", "reps")
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range []routine{
		{Name: "Empuje", Days: []int{2, 5}, Items: []routineItem{
			{Key: "bench_press", Sets: 3, Min: 6, Max: 8, RIR: 2, RestSec: 150, Note: "Pausa abajo y escápulas juntas durante toda la serie, sin rebotar en el pecho"},
			{Key: "overhead_press", Sets: 3, Min: 6, Max: 8, RIR: 2, RestSec: 120},
			{Key: custom, Sets: 4, Min: 10, Max: 12, RIR: 1, RestSec: 90},
			{Key: "hollow_hold", Sets: 3, Min: 30, Max: 45, RIR: 1, RestSec: 60},
			{Key: "farmer_carry", Sets: 3, Min: 20, Max: 30, RIR: 2, RestSec: 90}}},
		{Name: "Tirón", Warmup: &[]warmLine{{Name: "Remo suave", Amount: "500 m"}, {Name: "gato y camello"}, {Name: "Colgarse de la barra", Amount: "40 s"}, {Name: "Lo de la fisio"}},
			Items: []routineItem{{Key: "lat_pulldown", Sets: 3, Min: 8, Max: 10, RIR: 2, RestSec: 90}}},
		{Name: "Pierna larga de los sábados, también con cadena posterior", Days: []int{6}, Items: []routineItem{{Key: "back_squat", Sets: 3, Min: 5, Max: 7, RIR: 2, RestSec: 180}}},
	} {
		if _, err := e.svc.store.saveRoutine(ctx, "ana", r); err != nil {
			t.Fatal(err)
		}
	}
	for _, day := range []string{"2026-09-22", "2026-10-13", "2026-10-20"} { // el militar, estancado
		record(day, "Bench press 3x6 57.5kg rir 2\nOverhead press 3x6 40kg rir 0\nHollow hold 3x35s")
	}
	record("2026-10-27", "Bench press 3x8 60kg rir 2\nOverhead press 3x6 40kg rir 0\nHollow hold 3x35s\nFarmer carry 3x20m 22kg/ea")
	record("2026-10-29", "Lat machine 3x8 50kg rir 2")
	for day, kg := range map[string]float64{"2026-10-24": 79.2, "2026-10-31": 78.8} {
		e.op("ana", "weight.save", obj{"day": day, "kg": kg}, 200, nil)
	}
	save("weight.save", "weight.save", obj{"day": "2026-11-03", "kg": 78.4}, 200)
	save("set.save", "set.save", obj{"exercise": "bench_press", "at": "2026-11-03T18:40:00+01:00", "set": obj{"id": setA, "reps": 6, "kg": 62.5, "rir": 2}}, 200)
	save("set.save-corregida", "set.save", obj{"exercise": "bench_press", "at": "2026-11-03T18:40:00+01:00", "set": obj{"id": setA, "reps": 5, "kg": 62.5}}, 200)
	save("set.save-rechazo", "set.save", obj{"exercise": "bench_press", "at": atNow, "set": obj{"id": setB, "kg": 60}}, 400)
	e.op("ana", "set.save", obj{"exercise": "hollow_hold", "at": atNow, "set": obj{"id": setB, "seconds": 40}}, 200, nil)
	e.op("ana", "set.save", obj{"exercise": "back_squat", "at": atNow, "set": obj{"id": "cccccccccccccccc", "reps": 5, "kg": 80, "rir": 0}}, 200, nil)
	record("2026-11-03", "Bench press 1x12 40kg") // dicho a Talia: el mismo ejercicio, otra vez
	save("today.get", "today.get", obj{}, 200)
	save("set.delete", "set.delete", obj{"set_id": setB}, 200)
	save("session.finish", "session.finish", obj{"day": "2026-11-03", "at": "2026-11-03T19:25:00+01:00"}, 200)
	save("progress.get", "progress.get", obj{}, 200)
	e.follow("ana", first(cycle("2026-10-19")), second(cycle("2026-10-19")))
	save("today.get-plan", "today.get", obj{}, 200)

	// El catálogo, con unos pocos: entero son cientos, y cambia con cada uno que se añade.
	var all exercisesOut
	e.op("ana", "exercises.get", obj{}, 200, &all)
	few := []string{"bench_press", "dumbbell_bench_press", "incline_dumbbell_press", "back_squat", "hollow_hold", "farmer_carry", "w132", custom}
	all.Exercises = slices.DeleteFunc(all.Exercises, func(x knownDTO) bool { return !slices.Contains(few, x.Exercise) })
	body, err := json.Marshal(all)
	if err != nil {
		t.Fatal(err)
	}
	apptest.Fixture(t, "entreno", "exercises.get", body)
}
