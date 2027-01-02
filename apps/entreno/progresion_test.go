package entreno

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"homeserver/platform/apptest"
)

func ir(n int) *int { return &n }

func pastOf(sets ...[]setLog) []done {
	var out []done
	day := time.Date(2026, 10, 27, 0, 0, 0, 0, madrid)
	for i, s := range sets {
		out = append(out, done{Day: day.AddDate(0, 0, -7*i), Entry: exerciseLog{Key: "bench_press", Sets: s}})
	}
	return out
}

func rep(n int, reps int, kg float64, rir *int) []setLog {
	var out []setLog
	for i := 0; i < n; i++ {
		out = append(out, setLog{Reps: reps, Kg: kg, RIR: rir})
	}
	return out
}

func TestProgress(t *testing.T) {
	bench, _ := lookup("bench_press")
	it := routineItem{Key: "bench_press", Sets: 4, Min: 6, Max: 8, RIR: 2}

	// Arriba del rango con RIR objetivo: sube carga.
	tg, adv, st := progress(it, bench, pastOf(rep(4, 8, 20, ir(2))))
	if st != 0 || tg.Kg != 22.5 || tg.Reps != 6 || !strings.Contains(adv, "sube a 22,5 kg") {
		t.Fatalf("subir: %+v %q %v", tg, adv, st)
	}
	// En el rango: misma carga, una más.
	if tg, _, _ := progress(it, bench, pastOf(rep(4, 6, 20, ir(2)))); tg.Kg != 20 || tg.Reps != 7 {
		t.Fatalf("una más: %+v", tg)
	}
	// Más duro de la cuenta (RIR 0): mantiene.
	if tg, adv, _ := progress(it, bench, pastOf(rep(4, 6, 20, ir(0)))); tg.Kg != 20 || tg.Reps != 6 || !strings.Contains(adv, "más duro") {
		t.Fatalf("mantener: %+v %q", tg, adv)
	}
	// Estancado: tres veces igual (4x6 20 kg a RIR 0).
	tg, adv, st = progress(it, bench, pastOf(rep(4, 6, 20, ir(0)), rep(4, 6, 20, ir(0)), rep(4, 6, 20, ir(0)), rep(4, 6, 20, ir(0))))
	if st != fewerSets || tg.Kg != 20 || !strings.Contains(adv, "4 sesiones sin progresar") {
		t.Fatalf("estancado: %+v %q %v", tg, adv, st)
	}
	// Si la anterior era peor, sí progresa.
	if _, _, st := progress(it, bench, pastOf(rep(4, 6, 20, ir(0)), rep(4, 6, 20, ir(0)), rep(4, 6, 17.5, ir(2)))); st != 0 {
		t.Fatal("no está estancado: venía de menos")
	}
	// Por tiempo: +5 s.
	hold, _ := lookup("hollow_hold")
	ih := routineItem{Key: "hollow_hold", Sets: 3, Min: 30, Max: 45, RIR: 2}
	if tg, _, _ := progress(ih, hold, []done{{Entry: exerciseLog{Sets: []setLog{{Seconds: 30}, {Seconds: 30}}}}}); tg.Seconds != 35 {
		t.Fatalf("tiempo: %+v", tg)
	}
	// Primera vez.
	if tg, adv, _ := progress(it, bench, nil); tg.Reps != 6 || !strings.Contains(adv, "Primera vez") {
		t.Fatalf("primera vez: %+v %q", tg, adv)
	}
	// Las series de calentamiento (menos carga) no cuentan.
	warm := append([]setLog{{Reps: 10, Kg: 10}}, rep(4, 8, 20, ir(3))...)
	if tg, _, _ := progress(it, bench, pastOf(warm)); tg.Kg != 22.5 {
		t.Fatalf("con calentamiento: %+v", tg)
	}
}

func TestRoutinesDetectPlanAndLog(t *testing.T) {
	svc := newTestService(t)
	ctx := context.Background()
	monday := time.Date(2026, 10, 5, 20, 0, 0, 0, madrid) // lunes
	for w := 0; w < 4; w++ {
		d := monday.AddDate(0, 0, 7*w)
		svc.record(ctx, "ana", "Back squat 4x5 70kg rir 2\nRomanian 3x6 60kg rir 2\nSeated calf 3x20 50kg rir 2", d, "web")
		svc.record(ctx, "ana", "Bench press 4x6 20kg rir 0\nLateral raise 3x8 10kg rir 2\nDead bug 3x10", d.AddDate(0, 0, 1), "web")
	}
	sugg, err := svc.detectRoutines(ctx, "ana", monday.AddDate(0, 0, 30))
	if err != nil || len(sugg) != 2 {
		t.Fatalf("detectar: %+v %v", sugg, err)
	}
	leg, push := sugg[0], sugg[1]
	if !strings.HasPrefix(leg.Name, "Pierna") || len(leg.Days) != 1 || leg.Days[0] != 1 || len(leg.Items) != 3 || leg.Items[0].Key != "back_squat" ||
		leg.Items[0].Sets != 4 || leg.Items[0].Min != 5 || leg.Items[0].Max != 7 || leg.Items[0].RIR != 2 {
		t.Fatalf("pierna: %+v", leg)
	}
	if push.Name != "Empuje" || push.Days[0] != 2 {
		t.Fatalf("empuje: %+v", push)
	}
	for _, r := range sugg {
		if _, err := svc.store.saveRoutine(ctx, "ana", r); err != nil {
			t.Fatal(err)
		}
	}
	// El martes toca empuje, con la banca estancada.
	tuesday := monday.AddDate(0, 0, 29)
	r, ok, err := svc.todayRoutine(ctx, "ana", tuesday)
	if err != nil || !ok || r.Name != "Empuje" {
		t.Fatalf("hoy: %+v %v %v", r, ok, err)
	}
	items, err := svc.plan(ctx, "ana", r, tuesday)
	if err != nil || len(items) != 3 || !items[0].Stalled || items[0].Sets != 3 || !strings.Contains(items[0].LastText, "4×6 · 20 kg · RIR 0") {
		t.Fatalf("plan: %+v %v", items, err)
	}
	// Serie a serie, sin duplicar al reenviar.
	st := setLog{Reps: 6, Kg: 17.5, RIR: ir(3), ID: "s1"}
	sid, err := svc.logSet(ctx, "ana", "bench_press", st, tuesday)
	if err != nil {
		t.Fatal(err)
	}
	if sid2, _ := svc.logSet(ctx, "ana", "bench_press", st, tuesday); sid2 != sid {
		t.Fatal("otra sesión al reenviar")
	}
	svc.logSet(ctx, "ana", "bench_press", setLog{Reps: 6, Kg: 17.5, ID: "s2"}, tuesday)
	items, _ = svc.plan(ctx, "ana", r, tuesday)
	if len(items[0].DoneToday) != 2 {
		t.Fatalf("hechas hoy: %+v", items[0].DoneToday)
	}
	if _, err := svc.logSet(ctx, "ana", "no_existe", st, tuesday); err == nil {
		t.Fatal("acepta un ejercicio que no existe")
	}
	// Nadie ve las rutinas de otro; nada en claro.
	if l, _ := svc.store.routines(ctx, "luis"); len(l) != 0 {
		t.Fatal("otro ve las rutinas")
	}
	if err := svc.store.deleteRoutine(ctx, "luis", r.ID); err == nil {
		t.Fatal("otro borra la rutina")
	}
	apptest.NoPlain(t, poolOf(svc), "routines", "Empuje", "bench_press", "Pierna")
	if _, err := svc.store.saveRoutine(ctx, "ana", routine{Name: "Mala", Items: []routineItem{{Key: "u999"}}}); err == nil {
		t.Fatal("acepta un ejercicio propio que no existe")
	}
}

// Por metros o segundos, arriba del rango sube la carga; sin carga, se queda ahí.
func TestProgressTimed(t *testing.T) {
	for _, c := range []struct {
		key      string
		min, max int
		st       setLog
		want     setLog
		says     string
	}{
		{"farmer_carry", 30, 40, setLog{Meters: 35, Kg: 22}, setLog{Meters: 40, Kg: 22}, "Misma carga"},
		{"farmer_carry", 30, 40, setLog{Meters: 40, Kg: 22}, setLog{Meters: 30, Kg: 24}, "Llegaste a 40 m en todas las series: sube a 24 kg y vuelve a 30 m."},
		{"plank", 30, 45, setLog{Seconds: 45}, setLog{Seconds: 45}, "lo más alto del rango"},
		{"plank", 30, 45, setLog{Seconds: 60}, setLog{Seconds: 45}, "lo más alto del rango"},
		{"assisted_pull_up", 6, 8, setLog{Reps: 8, Kg: 20}, setLog{Reps: 6, Kg: 15}, "baja la ayuda a 15 kg"},
		{"push_up", 10, 15, setLog{Reps: 15}, setLog{Reps: 16}, "un poco más"},
	} {
		e, _ := lookup(c.key)
		got, says, stuck := progress(routineItem{Key: c.key, Sets: 1, Min: c.min, Max: c.max, NoRIR: true}, e, []done{{Entry: exerciseLog{Key: c.key, Sets: []setLog{c.st}}}})
		if got != c.want || !strings.Contains(says, c.says) || stuck != 0 {
			t.Errorf("%s %+v: %+v %q %v", c.key, c.st, got, says, stuck)
		}
	}
}

// Estancado, con escalones pequeños y grandes: cuánto se baja y con cuántas series.
func TestProgressStalled(t *testing.T) {
	const same = "Hoy, igual pero con una serie menos."
	for _, c := range []struct {
		step     float64
		assisted bool
		kg       float64
		reps     int // de 15 a 20
		want     setLog
		how      stall
		says     string
	}{
		// El escalón es el 10 % o menos: como siempre.
		{2.5, false, 100, 12, setLog{Reps: 15, Kg: 90}, fewerSets, "(baja a 90 kg, una serie menos)"},
		{2.5, false, 25, 12, setLog{Reps: 15, Kg: 22.5}, fewerSets, "(baja a 22,5 kg, una serie menos)"},
		{5, true, 60, 12, setLog{Reps: 15, Kg: 65}, fewerSets, "(más ayuda, una serie menos)"},
		// Grande y por debajo del mínimo: un escalón entero y las mismas series.
		{5, false, 15, 12, setLog{Reps: 15, Kg: 10}, stepBack, "Llevas 3 sesiones sin progresar con 15 kg y no llegas a 15 repeticiones: baja a 10 kg, con las mismas series."},
		{5, false, 7.5, 12, setLog{Reps: 15, Kg: 5}, stepBack, "baja a 5 kg"},
		{5, true, 20, 12, setLog{Reps: 15, Kg: 25}, stepBack, "con 20 kg de ayuda y no llegas a 15 repeticiones: sube la ayuda a 25 kg, con las mismas series."},
		{5, true, 0, 12, setLog{Reps: 15, Kg: 5}, stepBack, "sin ayuda y no llegas"},
		// Dentro del rango: igual, con una serie menos.
		{5, false, 15, 16, setLog{Reps: 16, Kg: 15}, fewerSets, same},
		{5, true, 20, 16, setLog{Reps: 16, Kg: 20}, fewerSets, same},
		// No queda más que un escalón, o nada.
		{5, false, 5, 12, setLog{Reps: 15, Kg: 5}, fewerSets, same},
		{2.5, false, 2, 12, setLog{Reps: 15, Kg: 2}, fewerSets, same},
		{2.5, false, 0, 12, setLog{Reps: 15}, fewerSets, "sin progresar sin carga y costándote. " + same},
	} {
		it := routineItem{Sets: 3, Min: 15, Max: 20, RIR: 2}
		c.want.RIR = ir(2)
		day := rep(3, c.reps, c.kg, ir(1))
		got, says, how := progress(it, exercise{Kind: "reps", Step: c.step, Assisted: c.assisted}, pastOf(day, day, day))
		if how != c.how || !sameSet(got, c.want) || !strings.Contains(says, c.says) {
			t.Errorf("%v de %v en %v: %+v %q %v", c.kg, c.step, c.step, got, says, how)
		}
	}
	// La serie menos es solo de esa sesión: después se empieza a contar otra vez.
	it := routineItem{Sets: 3, Min: 8, Max: 10, RIR: 2}
	ex := exercise{Kind: "reps", Step: 5}
	full, less := rep(3, 8, 15, ir(1)), rep(2, 8, 15, ir(1))
	for i, c := range []struct {
		past [][]setLog
		how  stall
	}{
		{[][]setLog{full, full, full}, fewerSets},
		{[][]setLog{less, full, full, full}, moving},
		{[][]setLog{full, full, less, full, full, full}, moving},
		{[][]setLog{full, full, full, less, full, full}, fewerSets},
		{[][]setLog{less, less, less}, fewerSets}, // siempre hace dos
		{[][]setLog{less, less, less, less}, fewerSets},
		{[][]setLog{less, less, less, less, less}, fewerSets},
	} {
		if _, says, how := progress(it, ex, pastOf(c.past...)); how != c.how {
			t.Errorf("serie menos, %d: %q %v", i, says, how)
		}
	}
}

// Tras un salto que no salió, para volver a subir se pide más; y si tampoco, otra cosa.
func TestProgressFailedJump(t *testing.T) {
	const between = "No llegaste a 10 repeticiones con 15 kg, ni viniendo de 20 con 10 kg. Prueba algo intermedio (un disco pequeño, otra polea) o haz con 15 kg solo la primera serie."
	it := routineItem{Sets: 3, Min: 10, Max: 15, RIR: 2}
	poly, help := exercise{Kind: "reps", Step: 5}, exercise{Kind: "reps", Step: 5, Assisted: true}
	at := func(reps int, kg float64) []setLog { return rep(3, reps, kg, ir(2)) }
	for _, c := range []struct {
		name string
		e    exercise
		max  int
		past [][]setLog
		reps int
		kg   float64
		how  stall
		says string
	}{
		{"al bajar, a lo que ya hacía", poly, 15, [][]setLog{at(8, 15), at(8, 15), at(8, 15), at(15, 10)}, 15, 10, stepBack, "baja a 10 kg"},
		{"arriba otra vez, no se repite", poly, 15, [][]setLog{at(15, 10), at(8, 15), at(8, 15), at(8, 15), at(15, 10)}, 16, 10, moving, "No llegaste a 10 repeticiones con 15 kg: antes de volver a subir, llega a 20 repeticiones en todas las series."},
		{"hasta 5 más", poly, 15, [][]setLog{at(19, 10), at(15, 10), at(8, 15)}, 20, 10, moving, "llega a 20"},
		{"y entonces sí", poly, 15, [][]setLog{at(20, 10), at(15, 10), at(8, 15), at(15, 10)}, 10, 15, moving, "Llegaste a 20 con RIR 2 o más en todas las series: sube a 15 kg y vuelve a 10."},
		{"30 como mucho", poly, 28, [][]setLog{at(28, 10), at(8, 15), at(28, 10)}, 29, 10, moving, "llega a 30"},
		{"un salto que salió no cuenta", poly, 15, [][]setLog{at(15, 10), at(10, 15), at(8, 15), at(15, 10)}, 10, 15, moving, "sube a 15 kg"},
		{"ni uno a más kilos que los de ahora", poly, 15, [][]setLog{at(15, 10), at(8, 20)}, 10, 15, moving, "sube a 15 kg"},
		{"si no se ve, no se aplica", poly, 15, [][]setLog{at(15, 10), at(14, 10)}, 10, 15, moving, "sube a 15 kg"},
		{"el primer salto que falla se vuelve a intentar", poly, 15, [][]setLog{at(8, 15), at(15, 10)}, 10, 15, moving, "más duro"},
		{"el segundo, no", poly, 15, [][]setLog{at(8, 15), at(20, 10), at(8, 15)}, 20, 10, moving, between},
		{"aunque insista", poly, 15, [][]setLog{at(8, 15), at(8, 15), at(8, 15), at(21, 10)}, 20, 10, moving, "ni viniendo de 21 con 10 kg"},
		{"ni de vuelta abajo", poly, 15, [][]setLog{at(20, 10), at(8, 15), at(20, 10)}, 20, 10, moving, between},
		{"con ayuda, lo mismo", help, 15, [][]setLog{at(15, 20), at(8, 15), at(15, 20)}, 16, 20, moving, "No llegaste a 10 repeticiones con 15 kg de ayuda: antes de volver a bajarla, llega a 20"},
		{"y la ayuda intermedia", help, 15, [][]setLog{at(8, 15), at(20, 20)}, 20, 20, moving, "No llegaste a 10 repeticiones con 15 kg de ayuda, ni viniendo de 20 con 20 kg de ayuda. Prueba una ayuda intermedia o haz con 15 kg de ayuda solo la primera serie."},
		{"con un escalón pequeño, como siempre", exercise{Kind: "reps", Step: 2.5}, 15, [][]setLog{at(15, 50), at(8, 52.5), at(15, 50)}, 10, 52.5, moving, "sube a 52,5 kg"},
	} {
		x := it
		x.Max = c.max
		got, says, how := progress(x, c.e, pastOf(c.past...))
		if got.Reps != c.reps || got.Kg != c.kg || how != c.how || !strings.Contains(says, c.says) {
			t.Errorf("%s: %+v %q %v", c.name, got, says, how)
		}
	}
}

// Quien hace lo que se le propone no va y viene: con 10 kg puede con 22 y con 15 no llega a 10.
func TestProgressNoLoop(t *testing.T) {
	it := routineItem{Sets: 3, Min: 10, Max: 15, RIR: 2}
	ex := exercise{Kind: "reps", Step: 5}
	past := pastOf(rep(3, 15, 10, ir(2)))
	best, jumps := 15, []int{}
	for range 40 {
		want, says, _ := progress(it, ex, past[:min(len(past), pastTimes)])
		did := min(want.Reps, 22)
		if want.Kg == 15 {
			did = min(want.Reps, 8)
			if topKg(past[0].Entry) == 10 {
				jumps = append(jumps, best)
			}
			best = 0
		} else if want.Kg != 10 {
			t.Fatalf("%+v %q", want, says)
		}
		best = max(best, did)
		past = append(pastOf(rep(3, did, want.Kg, ir(2))), past...)
	}
	if len(jumps) < 2 || jumps[0] != 15 || slices.Min(jumps[1:]) < 20 || len(jumps) > 8 {
		t.Errorf("sube viniendo de %v", jumps)
	}
}
