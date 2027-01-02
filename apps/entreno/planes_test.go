package entreno

import (
	"testing"
	"time"

	"homeserver/platform/apptest"
)

func TestPlanWeek(t *testing.T) {
	p := plan{From: "2027-03-22", Weeks: 3, Phases: []planPhase{{"Base", [2]int{1, 2}}, {"Descarga", [2]int{3, 3}}}}
	for day, want := range map[string]int{"2027-03-21": 0, "2027-03-22": 1, "2027-03-28": 1, "2027-03-29": 2, "2027-04-05": 3, "2027-04-12": 4} { // el 28 cambia la hora
		d, _ := time.ParseInLocation("2006-01-02 15:04", day+" 23:30", madrid)
		if got := p.week(d); got != want {
			t.Errorf("%s: semana %d, y no %d", day, got, want)
		}
	}
	if p.phase(2) != "Base" || p.phase(3) != "Descarga" || p.phase(4) != "" {
		t.Error("fases")
	}
}

func planFor(name string, slots ...string) (plan, []routine) {
	kg, rir := 20.0, 3
	p := plan{ID: "ciclo", Name: name, From: "2027-01-04", Weeks: 4, Order: orderSequence, Phases: []planPhase{{"Vuelta de Marta", [2]int{1, 4}}}}
	var list []routine
	for _, s := range slots {
		list = append(list, routine{Slot: s, Name: "Sesión " + s, Items: []routineItem{{Key: "bench_press", Sets: 3, Min: 6, Max: 10,
			Goals: []goal{{Weeks: [2]int{3, 4}, Sets: 4, Min: 6, Max: 10, RIR: &rir}, {Weeks: [2]int{1, 2}, Sets: 3, Min: 6, Max: 10, Kg: &kg, RIR: &rir}}}}})
	}
	return p, list
}

func TestSavePlan(t *testing.T) {
	e := newWebEnv(t)
	s, ctx := e.svc.store, t.Context()
	own, _ := routinesFor(t, e.svc, "ana")
	before, _ := s.routines(ctx, "ana")
	p, list := planFor("Ciclo de prueba", "a", "b")
	uid, err := s.savePlan(ctx, "ana", p, list)
	if err != nil {
		t.Fatal(err)
	}
	of := func(uid string) (out []routine) {
		t.Helper()
		all, err := s.routines(ctx, "ana")
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range all {
			if r.Plan == uid {
				out = append(out, r)
			}
		}
		return out
	}
	got := of(uid)
	if len(got) != 2 || got[0].Slot != "a" || got[0].Items[0].goalAt(3).Sets != 4 || got[0].Items[0].goalAt(1).Kg == nil || got[0].Items[0].goalAt(5) != nil {
		t.Fatalf("%+v", got)
	}
	if len(of("")) != len(before) {
		t.Fatal("las rutinas de antes cambian")
	}
	// Otra vez el mismo: lo de la persona se queda, lo que ya no viene se va y nada se repite.
	r := got[1]
	r.Hour, r.Minutes, r.Warmup = "18:30", 60, &[]warmLine{{Name: "Comba"}}
	if _, err := s.saveRoutine(ctx, "ana", r); err != nil {
		t.Fatal(err)
	}
	p, list = planFor("Ciclo revisado", "b", "c")
	p.UID = uid
	if again, err := s.savePlan(ctx, "ana", p, list); err != nil || again != uid {
		t.Fatal(again, err)
	}
	got = of(uid)
	if len(got) != 2 || got[0].ID != r.ID || got[0].UID != r.UID || got[0].Hour != "18:30" || got[0].Warmup == nil || got[1].Slot != "c" {
		t.Fatalf("%+v", got)
	}
	// Otro plan para al primero, y el de otra persona no se toca.
	p, list = planFor("Otro", "x")
	second, err := s.savePlan(ctx, "ana", p, list)
	if err != nil {
		t.Fatal(err)
	}
	if a, err := s.activePlan(ctx, "ana"); err != nil || a == nil || a.UID != second {
		t.Fatal(a, err)
	}
	if a, err := s.activePlan(ctx, "luis"); err != nil || a != nil {
		t.Fatal(a, err)
	}
	p.UID = uid
	for name, err := range map[string]error{"guardar": func() error { _, err := s.savePlan(ctx, "luis", p, list); return err }(), "seguir": s.setPlanActive(ctx, "luis", uid, true), "borrar": s.deletePlan(ctx, "luis", uid)} {
		if err == nil {
			t.Errorf("luis puede %s el de ana", name)
		}
	}
	if err := s.setPlanActive(ctx, "ana", uid, true); err != nil {
		t.Fatal(err)
	}
	apptest.NoPlain(t, e.env.DB, "plans", "Ciclo", "Marta", "secuencia")
	apptest.NoPlain(t, e.env.DB, "routines", "Sesión", "Comba")
	if err := s.deletePlan(ctx, "ana", uid); err != nil || len(of(uid)) != 0 {
		t.Fatal(err)
	}
	if all, _ := s.routine(ctx, "ana", own); all.ID != own {
		t.Error("se ha borrado una rutina de antes")
	}
}

func TestPlanCheck(t *testing.T) {
	s := newWebEnv(t).svc.store
	for name, bad := range map[string]func(p *plan, r *routine){
		"sin nombre":           func(p *plan, r *routine) { p.Name = " " },
		"semanas":              func(p *plan, r *routine) { p.Weeks = 53 },
		"fecha":                func(p *plan, r *routine) { p.From = "4/1/2027" },
		"fase fuera":           func(p *plan, r *routine) { p.Phases = []planPhase{{"a", [2]int{4, 5}}} },
		"tramos que se pisan":  func(p *plan, r *routine) { r.Items[0].Goals[0].Weeks = [2]int{2, 4} },
		"tramo fuera del plan": func(p *plan, r *routine) { r.Items[0].Goals[0].Weeks = [2]int{3, 5} },
		"sin sesión":           func(p *plan, r *routine) { r.Slot = "" },
		"ejercicio":            func(p *plan, r *routine) { r.Items[0].Key = "u999" },
	} {
		p, list := planFor("x", "a")
		bad(&p, &list[0])
		if _, err := s.savePlan(t.Context(), "ana", p, list); err == nil {
			t.Error(name)
		}
	}
}
