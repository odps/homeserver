package entreno

import (
	"strings"
	"testing"
	"time"

	"homeserver/platform/fmtes"
)

// did es una sesión de hace ago días con n series iguales de un ejercicio.
func did(now time.Time, ago int, key string, n, reps int, kg float64) session {
	e := exerciseLog{Key: key}
	for range n {
		e.Sets = append(e.Sets, setLog{Reps: reps, Kg: kg})
	}
	return session{Day: fmtes.Day(now).AddDate(0, 0, -ago), Exercises: []exerciseLog{e}}
}

func texts(list []notice) string {
	var out []string
	for _, n := range list {
		out = append(out, n.Text)
	}
	return strings.Join(out, "\n")
}

func TestJumps(t *testing.T) {
	now := time.Date(2027, 3, 31, 8, 0, 0, 0, madrid) // la hora cambió el 28
	on := func(key string, n, reps int, kg float64, agos ...int) (out []session) {
		for _, ago := range agos {
			out = append(out, did(now, ago, key, n, reps, kg))
		}
		return out
	}
	usual := on("back_squat", 3, 5, 80, 8, 11, 15, 18, 22, 25, 29, 32) // 6 series por semana
	light := on("lateral_raise", 3, 12, 10, 8, 15, 22)
	for name, c := range map[string]struct {
		list []session
		a    asked
		want string
	}{
		"como siempre":                    {append(on("back_squat", 3, 5, 80, 1, 4), usual...), asked{}, ""},
		"el doble de series":              {append(on("back_squat", 6, 5, 80, 1, 4), usual...), asked{}, "12 series en los últimos 7 días; antes, 6 por semana de media."},
		"tres más son pocas":              {append(on("lateral_raise", 6, 12, 10, 1), light...), asked{}, ""},
		"más carga":                       {append(on("back_squat", 3, 5, 100, 1, 4), usual...), asked{}, "100 kg en los últimos 7 días; en las cuatro semanas de antes, 80 como mucho."},
		"un escalón de mancuerna":         {append(on("lateral_raise", 3, 12, 12, 1), light...), asked{}, ""},
		"más volumen":                     {append(on("back_squat", 4, 8, 80, 1, 4), usual...), asked{}, "5.120 kg movidos en los últimos 7 días; antes, 2.400 por semana de media."},
		"sin nada antes":                  {on("back_squat", 6, 5, 100, 1, 4), asked{}, ""},
		"una sola semana antes":           {on("back_squat", 6, 5, 100, 1, 4, 8), asked{}, ""},
		"vuelta de un parón":              {on("back_squat", 4, 5, 80, 1, 4, 22, 25, 29, 32), asked{}, ""},
		"un día antes que otras semanas":  {on("back_squat", 5, 5, 80, 0, 6, 14, 21, 28), asked{}, ""},
		"rotando cada seis días":          {on("back_squat", 5, 5, 80, 0, 6, 12, 18, 24, 30), asked{}, ""},
		"de un peso corporal, el lastre":  {append(on("pull_up", 3, 5, 10, 1), on("pull_up", 3, 5, 5, 8, 15, 22)...), asked{}, ""},
		"asistidas, con más ayuda":        {append(on("assisted_pull_up", 3, 8, 40, 1), on("assisted_pull_up", 3, 8, 20, 8, 15, 22)...), asked{}, ""},
		"asistidas, con más repeticiones": {append(on("assisted_pull_up", 5, 12, 50, 1), on("assisted_pull_up", 3, 8, 50, 8, 15, 22)...), asked{}, ""},
		"asistidas, el doble de series":   {append(on("assisted_pull_up", 8, 8, 50, 1), on("assisted_pull_up", 3, 8, 50, 8, 15, 22)...), asked{}, "8 series"},
		"por tiempo no hay repeticiones":  {append(on("plank", 8, 0, 0, 1), on("plank", 3, 0, 0, 8, 15, 22)...), asked{}, "8 series en los últimos 7 días; antes, 3 por semana de media."},
		"lo pide el plan":                 {append(on("back_squat", 6, 5, 100, 1, 4), usual...), asked{sets: map[string]int{"back_squat": 12}, kg: map[string]float64{"back_squat": 100}}, ""},
		"el plan pide menos de lo hecho":  {append(on("back_squat", 6, 5, 80, 1, 4), usual...), asked{sets: map[string]int{"back_squat": 7}}, "12 series"},
		"el plan pide menos carga":        {append(on("back_squat", 3, 5, 120, 1, 4), usual...), asked{sets: map[string]int{"back_squat": 6}, kg: map[string]float64{"back_squat": 90}}, "120 kg"},
		"hace más de cinco semanas no va": {on("back_squat", 6, 5, 100, 1, 4, 36, 43), asked{}, ""},
	} {
		got := texts(jumps(c.list, c.a, nil, now))
		if c.want == "" && got != "" || !strings.Contains(got, c.want) {
			t.Errorf("%s: %q, y no %q", name, got, c.want)
		}
	}
	// El que más, delante.
	both := append(append(on("back_squat", 6, 5, 80, 1, 4), usual...), append(on("u7", 4, 8, 20, 1, 2, 3), on("u7", 3, 8, 20, 8, 15)...)...)
	if got := jumps(both, asked{}, map[string]string{"u7": "Blorpo"}, now); len(got) != 2 || got[0].Exercise != "u7" || !strings.HasPrefix(got[0].Text, "Has subido de golpe en Blorpo: 12 series") {
		t.Errorf("%+v", got)
	}
}

func TestIdle(t *testing.T) {
	now := time.Date(2027, 3, 31, 8, 0, 0, 0, madrid)
	at := func(key string, agos ...int) (out []session) {
		for _, ago := range agos {
			out = append(out, did(now, ago, key, 3, 8, 20))
		}
		return out
	}
	join := func(l ...[]session) (out []session) {
		for _, x := range l {
			out = append(out, x...)
		}
		return out
	}
	press := at("bench_press", 1, 8, 15, 22)
	for name, c := range map[string]struct {
		list []session
		a    asked
		hurt []pain
		want string
	}{
		"todo al día":             {list: press},
		"gemelo parado":           {list: join(press, at("standing_calf_raise", 14, 22)), want: "Llevas 14 días sin trabajar gemelo."},
		"hecho hace trece":        {list: join(press, at("standing_calf_raise", 13, 22))},
		"solo una semana":         {list: join(press, at("standing_calf_raise", 15, 16))},
		"dos grupos":              {list: join(press, at("standing_calf_raise", 15, 22), at("tibialis_raise", 15, 22)), want: "sin trabajar gemelo ni tibial."},
		"ayuda en otro":           {list: join(press, at("triceps_pushdown", 15, 22))},
		"muchos":                  {list: join(press, at("deadlift", 15, 22), at("lat_pulldown", 15, 22), at("hip_adduction_machine", 15, 22), at("tibialis_raise", 15, 22)), want: "sin trabajar espalda, isquiotibiales, glúteo y 3 grupos más."},
		"sin entrenar nada":       {list: join(at("bench_press", 15, 22))},
		"recién vuelto":           {list: join(at("bench_press", 1, 3, 22, 29), at("back_squat", 24, 31))},
		"del plan, aunque no":     {list: press, a: asked{muscles: map[string]bool{"tibial": true}}, want: "sin trabajar tibial."},
		"le molesta":              {list: join(press, at("standing_calf_raise", 15, 22)), hurt: []pain{{Zone: "tobillo", Level: 5}}},
		"de cuerpo entero no hay": {list: join(press, at("turkish_get_up", 15, 22))},
	} {
		got := texts(idle(c.list, c.a, c.hurt, now))
		if c.want == "" && got != "" || !strings.Contains(got, c.want) {
			t.Errorf("%s: %q, y no %q", name, got, c.want)
		}
	}
}

func TestAskedBy(t *testing.T) {
	kg := 60.0
	g := func(from, to, sets int, kg *float64) goal {
		return goal{Weeks: [2]int{from, to}, Sets: sets, Min: 8, Max: 10, Kg: kg}
	}
	p := plan{From: "2027-01-04", Weeks: 4}
	list := []routine{
		{Items: []routineItem{{Key: "back_squat", Goals: []goal{g(1, 2, 3, &kg), g(3, 4, 5, nil)}}, {Key: "tibialis_raise", Goals: []goal{g(1, 1, 2, nil)}}}},
		{Items: []routineItem{{Key: "back_squat", Goals: []goal{g(1, 4, 2, nil)}}}},
		{Optional: true, Items: []routineItem{{Key: "standing_calf_raise", Goals: []goal{g(1, 4, 2, nil)}}}},
	}
	for day, want := range map[string]struct {
		squats, calves int
		kg             float64
		legs, tibial   bool
	}{
		"2027-01-03": {},                                         // mañana empieza
		"2027-01-04": {squats: 5, calves: 2, kg: 60},             // y los grupos, aún no
		"2027-01-18": {squats: 7, calves: 2, kg: 60, legs: true}, // semana 3, con 7 días a caballo
		"2027-01-24": {squats: 7, calves: 2, legs: true},
		"2027-02-01": {}, // acabado
	} {
		d, _ := time.ParseInLocation("2006-01-02", day, madrid)
		a := askedBy(p, list, d.Add(20*time.Hour))
		if a.sets["back_squat"] != want.squats || a.sets["standing_calf_raise"] != want.calves || a.kg["back_squat"] != want.kg ||
			a.muscles["cuadriceps"] != want.legs || a.muscles["tibial"] != want.tibial || a.muscles["gemelo"] {
			t.Errorf("%s: %+v", day, a)
		}
	}
}

func TestNotices(t *testing.T) {
	e := newWebEnv(t)
	s, ctx, now := e.svc, t.Context(), e.svc.clock()
	get := func(user string) []notice {
		t.Helper()
		list, err := s.notices(ctx, user, now)
		if err != nil {
			t.Fatal(err)
		}
		return list
	}
	if got := get("ana"); len(got) != 0 {
		t.Fatalf("sin nada: %+v", got)
	}
	hurts := func(zone string, level, ago int) {
		t.Helper()
		if err := s.store.addPain(ctx, "ana", pain{Day: now.AddDate(0, 0, -ago), Zone: zone, Level: level}); err != nil {
			t.Fatal(err)
		}
	}
	// Sin rutinas no se sabe qué carga hoy, y se dice sola.
	hurts("aductor", 5, 4)
	if got := get("ana"); len(got) != 1 || got[0] != (notice{"pain", "Apuntaste molestia en el aductor: 5 de 10, el viernes.", ""}) {
		t.Fatalf("%+v", got)
	}
	// Con rutinas, solo si hoy la carga algo: los martes toca empuje.
	routinesFor(t, s, "ana")
	if got := get("ana"); len(got) != 0 {
		t.Fatalf("%+v", got)
	}
	hurts("hombro", 4, 0)
	if got := get("ana"); len(got) != 1 || got[0] != (notice{"pain", "Apuntaste molestia en el hombro: 4 de 10, hoy. Hoy lo carga Press de banca con barra.", "bench_press"}) {
		t.Fatalf("%+v", got)
	}
	hurts("muneca", 6, 1)
	// Tres como mucho, con las molestias delante.
	for _, key := range []string{"back_squat", "leg_press", "lat_pulldown", "barbell_curl"} {
		for _, d := range []struct{ ago, n int }{{1, 12}, {8, 4}, {15, 4}} {
			x := did(now, d.ago, key, d.n, 8, 40)
			if _, err := s.store.saveSession(ctx, "ana", x.Day.Add(12*time.Hour), "web", nil, x.Exercises); err != nil {
				t.Fatal(err)
			}
		}
	}
	got := get("ana")
	if len(got) != 3 || got[0].Kind != "pain" || got[1].Kind != "pain" || got[2].Kind != "jump" {
		t.Fatalf("%+v", got)
	}
	if len(get("luis")) != 0 {
		t.Error("luis ve los de ana")
	}
}

// Con un plan: lo que pide no es una subida, y de la sesión de hoy solo cuenta lo que esta
// semana toca.
func TestNoticesPlan(t *testing.T) {
	e := newWebEnv(t)
	s, ctx, now := e.svc, t.Context(), e.svc.clock()
	g := func(from, to, sets int) []goal {
		return []goal{{Weeks: [2]int{from, to}, Sets: sets, Min: 8, Max: 10}}
	}
	p := plan{Name: "Ciclo", From: "2026-11-02", Weeks: 4, Order: orderDays}
	if _, err := s.store.savePlan(ctx, "ana", p, []routine{{Slot: "a", Name: "Pierna", Days: []int{2}, Items: []routineItem{
		{Key: "hip_adduction_machine", Sets: 3, Min: 8, Max: 10, Goals: g(3, 4, 3)},
		{Key: "back_squat", Sets: 12, Min: 8, Max: 10, Goals: g(1, 4, 10)},
	}}}); err != nil {
		t.Fatal(err)
	}
	for _, d := range []struct{ ago, n int }{{0, 10}, {7, 4}, {14, 4}} {
		x := did(now, d.ago, "back_squat", d.n, 8, 60)
		if _, err := s.store.saveSession(ctx, "ana", x.Day.Add(12*time.Hour), "web", nil, x.Exercises); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.store.addPain(ctx, "ana", pain{Day: now, Zone: "aductor", Level: 7}); err != nil {
		t.Fatal(err)
	}
	got, err := s.notices(ctx, "ana", now)
	if err != nil || len(got) != 1 || got[0].Exercise != "back_squat" || got[0].Kind != "pain" {
		t.Fatalf("%+v %v", got, err)
	}
	// Sin seguirlo, sí lo es.
	pl, _ := s.store.activePlan(ctx, "ana")
	if err := s.store.setPlanActive(ctx, "ana", pl.UID, false); err != nil {
		t.Fatal(err)
	}
	if got, err := s.notices(ctx, "ana", now); err != nil || len(got) != 2 || got[1].Kind != "jump" {
		t.Fatalf("%+v %v", got, err)
	}
}
