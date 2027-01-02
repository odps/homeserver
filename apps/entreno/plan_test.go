package entreno

import (
	"context"
	"math/rand/v2"
	"reflect"
	"strings"
	"testing"
	"time"
)

// pastByReadingAll es lo que hacía el plan: seis meses de sesiones enteras y
// el historial completo del ejercicio. Sirve de referencia para pastFor.
func pastByReadingAll(t *testing.T, s store, owner string, r routine, key string, today time.Time) []done {
	t.Helper()
	ctx := context.Background()
	recent, err := s.sessions(ctx, owner, today.AddDate(0, -6, 0), today.AddDate(0, 0, -1), 0)
	if err != nil {
		t.Fatal(err)
	}
	mine := map[int64]bool{}
	for _, x := range recent {
		if overlap(r, x) >= 0.5 {
			mine[x.ID] = true
		}
	}
	hist, err := s.history(ctx, owner, key, 0)
	if err != nil {
		t.Fatal(err)
	}
	var past, own []done
	for _, d := range hist {
		if d.Day.Before(today) {
			past = append(past, d)
			if mine[d.SessionID] {
				own = append(own, d)
			}
		}
	}
	if len(own) > 0 {
		past = own
	}
	return past[:min(len(past), 6)]
}

// Con historiales y rutinas al azar, pastFor elige las mismas veces que
// leyéndolo todo: el parecido justo en la mitad, los seis meses, los repetidos.
func TestPastForMatchesFullHistory(t *testing.T) {
	svc := newTestService(t)
	ctx := context.Background()
	rnd := rand.New(rand.NewPCG(7, 11))
	keys := []string{"bench_press", "lateral_raise", "dead_bug", "back_squat", "romanian_deadlift", "lat_pulldown", "face_pull", "leg_press"}
	pick := func(n int) []string {
		var out []string
		for _, i := range rnd.Perm(len(keys))[:n] {
			out = append(out, keys[i])
		}
		return out
	}
	now := time.Date(2026, 11, 2, 19, 30, 0, 0, madrid)
	for d := 270; d >= 0; d -= 3 {
		var exs []exerciseLog
		for _, k := range pick(1 + rnd.IntN(5)) {
			for n := 1 + rnd.IntN(6)/5; n > 0; n-- { // a veces, dos veces el mismo día
				exs = append(exs, exerciseLog{Key: k, Name: k, Sets: []setLog{{Reps: 1 + rnd.IntN(20), Kg: float64(rnd.IntN(50))}}})
			}
		}
		if _, err := svc.store.saveSession(ctx, "ana", now.AddDate(0, 0, -d), "web", nil, exs); err != nil {
			t.Fatal(err)
		}
	}
	exact, limited := 0, 0
	for i := 0; i < 60; i++ {
		var r routine
		names := pick(1 + rnd.IntN(5))
		if i%6 == 0 {
			names = append(names, names[0])
		}
		for _, k := range names {
			r.Items = append(r.Items, routineItem{Key: k})
		}
		today := dayOf(now).AddDate(0, 0, -rnd.IntN(90)+1)
		got, err := svc.store.pastFor(ctx, "ana", names, today, pastTimes)
		if err != nil {
			t.Fatal(err)
		}
		recent, _ := svc.store.sessions(ctx, "ana", today.AddDate(0, -6, 0), today.AddDate(0, 0, -1), 0)
		for _, x := range recent {
			if overlap(r, x) == 0.5 {
				exact++
			}
		}
		for _, k := range names {
			want := pastByReadingAll(t, svc.store, "ana", r, k, today)
			if len(want) == 6 {
				limited++
			}
			if len(got[k]) != len(want) || (len(want) > 0 && !reflect.DeepEqual(got[k], want)) {
				t.Fatalf("rutina %v, %s, hoy %s:\n%+v\nquería\n%+v", names, k, today.Format("2006-01-02"), got[k], want)
			}
		}
	}
	if exact == 0 || limited == 0 {
		t.Fatalf("el caso no prueba el límite: %d a la mitad justa, %d recortados", exact, limited)
	}
}

// matcherFromScratch es el reconocedor montado entero para una persona, con
// sus alias encima de los del catálogo en el mismo mapa.
func matcherFromScratch(user map[string]string) *matcher {
	all := map[string]string{}
	for a, key := range catalogAliases() {
		all[a] = key
	}
	for a, key := range user {
		all[fold(a)] = key
	}
	return &matcher{user: all}
}

// El catálogo se monta una vez y no cambia; los alias de cada persona mandan
// sobre él y no pasan a otra.
func TestMatcherSharesCatalog(t *testing.T) {
	user := map[string]string{"Sentadilla": "u1", "Lat machin": "u2", "Maquinón raro": "u3", "Bench pres": "leg_press"}
	ana, ref := newMatcher(user), matcherFromScratch(user)
	if reflect.ValueOf(ana.catalog).Pointer() != reflect.ValueOf(newMatcher(nil).catalog).Pointer() {
		t.Fatal("vuelve a montar el catálogo")
	}
	names := []string{"Sentadilla", "sentadila", "Sentadilla trasera", "Lat machine", "lat machin", "lat machinee", "Maquinon rara", "bench press", "bench pres",
		"Front swuat", "Bsrbell row", "Incline bench press 30°", "zzzz", "", "press"}
	for i, e := range allExercises() {
		if i%9 != 0 || e.Name == "" {
			continue
		}
		names = append(names, e.Name, strings.ToUpper(e.Name)+" 3", e.Name[:len(e.Name)-1])
	}
	for _, n := range names {
		k1, ok1 := ana.resolve(n)
		k2, ok2 := ref.resolve(n)
		e1, x1 := ana.exact(n)
		e2, x2 := ref.exact(n)
		if k1 != k2 || ok1 != ok2 || e1 != e2 || x1 != x2 {
			t.Errorf("%q: %q %v / %q %v, montado entero %q %v / %q %v", n, k1, ok1, e1, x1, k2, ok2, e2, x2)
		}
	}
	if key, _ := newMatcher(nil).resolve("Sentadilla"); key == "u1" || key == "" {
		t.Fatalf("el alias de una persona llega a otra: %q", key)
	}
}

func BenchmarkMatcher(b *testing.B) {
	user := map[string]string{"Pressa": "leg_press"}
	for b.Loop() {
		newMatcher(user)
	}
}
