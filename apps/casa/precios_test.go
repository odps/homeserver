package casa

import (
	"context"
	"testing"
	"time"

	"homeserver/platform/apptest"
)

// simulate corre la tarea periódica de from a to, durmiendo lo que dormiría, y
// devuelve a qué horas ha pedido algo a Red Eléctrica.
func simulate(svc *service, f *fakeREE, c *apptest.Clock, from, to time.Time) []string {
	ctx := context.Background()
	var asked []string
	c.Set(from)
	for !c.Now().After(to) {
		n := f.count()
		svc.tasks.Pass(ctx)
		if f.count() > n {
			asked = append(asked, c.Now().In(madrid).Format("15:04"))
		}
		c.Set(svc.tasks.Next())
	}
	return asked
}

// TestTomorrowPrices: los precios de mañana no se piden antes de las 20:15 y,
// si no llegan, cada vez menos; en cuanto están, no se pide más.
func TestTomorrowPrices(t *testing.T) {
	svc, f, c := newTestService(t)
	if _, err := svc.addTask(context.Background(), "ana", taskInput{Name: "Filtros", Every: 3, Unit: unitMonths}); err != nil {
		t.Fatal(err)
	}
	if got := simulate(svc, f, c, at("2026-11-09", 0, 1), at("2026-11-09", 20, 14)); len(got) != 1 || got[0] != "00:01" {
		t.Fatalf("antes de las 20:15 solo los de hoy: %v", got)
	}
	got := simulate(svc, f, c, at("2026-11-09", 20, 14), at("2026-11-09", 23, 59))
	want := []string{"20:15", "20:25", "20:35", "20:55", "21:35", "22:35", "23:35"}
	if len(got) != len(want) {
		t.Fatalf("sin publicar: %v, quería %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("sin publicar: %v, quería %v", got, want)
		}
	}

	svc, f, c = newTestService(t)
	svc.addTask(context.Background(), "ana", taskInput{Name: "Filtros", Every: 3, Unit: unitMonths})
	simulate(svc, f, c, at("2026-11-09", 12, 0), at("2026-11-09", 20, 0))
	f.set(func(f *fakeREE) { f.published["2026-11-10"] = true })
	if got := simulate(svc, f, c, at("2026-11-09", 20, 1), at("2026-11-10", 20, 14)); len(got) != 1 || got[0] != "20:15" {
		t.Fatalf("publicados a su hora: %v", got)
	}
}

// TestEarlyPrices: si Red Eléctrica da ya los de mañana al pedir los de hoy, se
// avisa entonces y se duerme hasta lo siguiente.
func TestEarlyPrices(t *testing.T) {
	svc, f, c := newTestService(t)
	ctx := context.Background()
	if err := svc.store.saveSettings(ctx, "ana", settingsData{PriceLow: true}); err != nil {
		t.Fatal(err)
	}
	f.set(func(f *fakeREE) { f.published["2026-11-10"] = true })
	svc.tasks.Pass(ctx)
	if got, _ := svc.store.takeNotices(ctx, "ana", c.Now()); len(got) != 1 {
		t.Fatalf("aviso: %+v", got)
	}
	if next := svc.tasks.Next(); !next.Equal(at("2026-11-10", 0, 0)) {
		t.Fatalf("siguiente: %v", next)
	}
}

// TestUnusedCasa: si nadie ha apuntado nada, los precios no se piden solos,
// pero la página los pide al abrirla (una vez).
func TestUnusedCasa(t *testing.T) {
	svc, f, c := newTestService(t)
	ctx := context.Background()
	f.set(func(f *fakeREE) { f.published["2026-11-10"] = true })
	if got := simulate(svc, f, c, at("2026-11-09", 0, 1), at("2026-11-09", 21, 0)); len(got) != 0 {
		t.Fatalf("sin que nadie lo use, pide a las %v", got)
	}
	look := func(want int, tomorrow bool) {
		t.Helper()
		svc.askPrices(ctx)
		hoy, man, err := svc.luz(ctx)
		if err != nil || hoy == nil || (man != nil) != tomorrow || f.count() != want {
			t.Fatalf("a las %s: hoy %v, mañana %v, %d peticiones, %v", c.Now().Format("15:04"), hoy != nil, man != nil, f.count(), err)
		}
	}
	svc.lastFetch, svc.known = time.Time{}, nil
	c.Set(at("2026-11-09", 12, 0))
	f.set(func(f *fakeREE) { f.published["2026-11-10"] = false })
	look(1, false)
	look(1, false)
	c.Set(at("2026-11-09", 20, 14))
	look(1, false)
	f.set(func(f *fakeREE) { f.published["2026-11-10"] = true })
	c.Set(at("2026-11-09", 20, 31))
	look(2, true)
	c.Add(time.Hour)
	look(2, true)

	// Con el primer ajuste, vuelven a pedirse solos.
	if err := svc.store.saveSettings(ctx, "ana", settingsData{PriceLow: true}); err != nil {
		t.Fatal(err)
	}
	f.set(func(f *fakeREE) { f.published["2026-11-11"] = true })
	if got := simulate(svc, f, c, at("2026-11-10", 0, 1), at("2026-11-10", 20, 30)); len(got) != 1 || got[0] != "20:15" {
		t.Fatalf("con ajustes: %v", got)
	}
}

// TestMaintenanceOnce: el mantenimiento se mira una vez al día, a las 9:00, y
// otra vez si algo falla.
func TestMaintenanceOnce(t *testing.T) {
	svc, _, c := newTestService(t)
	ctx := context.Background()
	if _, err := svc.addTask(ctx, "ana", taskInput{Name: "Filtros", Every: 1, Unit: unitMonths, Due: day0("2026-11-10")}); err != nil {
		t.Fatal(err)
	}
	svc.tasks.Pass(ctx) // la del arranque, el 9
	svc.mu.Lock()       // el precio de hoy, ya guardado
	svc.known = map[time.Time]bool{day0("2026-11-10"): true}
	svc.mu.Unlock()
	next := func() string { return svc.tasks.Next().In(madrid).Format("02 15:04") }
	c.Set(at("2026-11-10", 0, 1))
	svc.tasks.Pass(ctx)
	c.Set(at("2026-11-10", 8, 59))
	svc.tasks.Pass(ctx)
	if got, _ := svc.store.takeNotices(ctx, "ana", c.Now()); len(got) != 0 {
		t.Fatalf("avisa antes de las 9:00: %+v", got)
	}
	if next() != "10 09:00" {
		t.Fatalf("siguiente: %s", next())
	}
	// Con la base rota a esa hora, se vuelve a mirar.
	if _, err := svc.store.db.Exec(ctx, `ALTER TABLE tasks RENAME TO otra`); err != nil {
		t.Fatal(err)
	}
	c.Set(at("2026-11-10", 9, 0))
	svc.tasks.Pass(ctx)
	if next() != "10 09:10" {
		t.Fatalf("tras fallar: %s", next())
	}
	svc.store.db.Exec(ctx, `ALTER TABLE otra RENAME TO tasks`)
	c.Set(at("2026-11-10", 9, 10))
	svc.tasks.Pass(ctx)
	if got, _ := svc.store.takeNotices(ctx, "ana", c.Now()); len(got) != 1 {
		t.Fatalf("aviso: %+v", got)
	}
	if next() != "10 20:15" {
		t.Fatalf("ya avisado: %s", next())
	}
}
