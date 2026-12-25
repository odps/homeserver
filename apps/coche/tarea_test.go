package coche

import (
	"context"
	"testing"
	"time"
)

func (c *clock) set(t time.Time) { c.add(t.Sub(c.now())) }

// TestNextRound: los precios se miran cuando caducan, no cada diez minutos; si
// el Ministerio falla, se vuelve pronto.
func TestNextRound(t *testing.T) {
	svc, fm, c := newTestService(t)
	ctx := context.Background()
	svc.kickOnce.Do(func() { svc.kickC = make(chan struct{}, 1) })
	const valencia = "/EstacionesTerrestres/FiltroMunicipio/7214"
	start := c.now()
	in := func(want time.Duration) {
		t.Helper()
		if got := svc.nextRound(c.now()).Sub(c.now()); got != want {
			t.Fatalf("a las %s, faltan %v, quería %v", c.now().Format("15:04"), got, want)
		}
	}
	in(0) // recién arrancada: ya
	svc.round(ctx)
	in(dueEvery)

	fm.set(func(f *fakeMinisterio) { f.fail = true })
	if err := svc.setPrefs(ctx, "ana", "goa", false); err != nil {
		t.Fatal(err)
	}
	if len(svc.kickC) != 1 {
		t.Fatal("la primera vez que alguien elige algo, no despierta a la tarea")
	}
	svc.round(ctx)
	if fm.count(valencia) != 1 {
		t.Fatal("no pide los precios")
	}
	in(priceCheck)
	fm.set(func(f *fakeMinisterio) { f.fail = false })
	c.set(start.Add(30 * time.Minute)) // pasada la espera tras el error
	svc.round(ctx)
	if fm.count(valencia) != 2 {
		t.Fatalf("tras fallar: %d peticiones", fm.count(valencia))
	}
	// Ya solo quedan los vencimientos, cada hora, hasta que caduquen.
	in(30 * time.Minute)
	for range 5 {
		c.add(time.Hour)
		svc.round(ctx)
	}
	if fm.count(valencia) != 2 {
		t.Fatal("pide precios que aún valen")
	}
	fm.set(func(f *fakeMinisterio) { f.fail = true })
	c.add(time.Hour)
	svc.round(ctx)
	if fm.count(valencia) != 3 {
		t.Fatal("no los pide al caducar")
	}
	in(priceCheck) // ha fallado
}

// runUntil ejecuta la tarea de fondo hasta que ok, o falla a los 5 segundos.
func runUntil(t *testing.T, svc *service, what string, ok func() bool) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); svc.run(ctx) }()
	defer func() { cancel(); <-done }()
	for end := time.Now().Add(5 * time.Second); !ok(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal(what)
		}
	}
}

// TestRunRepeatsUnfinishedRound: si la tarea entra en pánico a media pasada, al
// arrancar otra vez la repite, como cuando se reiniciaba el proceso entero.
func TestRunRepeatsUnfinishedRound(t *testing.T) {
	svc, _, c := newTestService(t)
	ctx := context.Background()
	id, err := svc.addVehicle(ctx, "ana", vehicleInput{Name: "Utilitario", Fuel: "gasolina"})
	if err != nil {
		t.Fatal(err)
	}
	svc.round(ctx) // apuntada como hecha
	if _, err := svc.store.addTask(ctx, "ana", task{VehicleID: id, taskData: taskData{Kind: "itv", Name: "ITV", NextDay: dayOf(c.now())}}); err != nil {
		t.Fatal(err)
	}
	runUntil(t, svc, "no repite la pasada", func() bool {
		n, err := svc.store.takeNotices(ctx, "ana", c.now())
		if err != nil {
			t.Fatal(err)
		}
		return len(n) == 1
	})
}
