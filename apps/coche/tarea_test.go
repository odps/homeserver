package coche

import (
	"context"
	"testing"
	"time"
)

// TestNextRound: los precios se miran cuando caducan, no cada diez minutos; si
// el Ministerio falla, se vuelve pronto.
func TestNextRound(t *testing.T) {
	svc, fm, c := newTestService(t)
	ctx := context.Background()
	const valencia = "/EstacionesTerrestres/FiltroMunicipio/7214"
	start := c.Now()
	in := func(want time.Duration) {
		t.Helper()
		if got := svc.tasks.Next().Sub(c.Now()); got != want {
			t.Fatalf("a las %s, faltan %v, quería %v", c.Now().Format("15:04"), got, want)
		}
	}
	in(0) // recién arrancada: ya
	svc.tasks.Pass(ctx)
	in(dueEvery)

	fm.set(func(f *fakeMinisterio) { f.fail = true })
	if err := svc.setPrefs(ctx, "ana", "goa", false); err != nil {
		t.Fatal(err)
	}
	in(0) // la primera vez que alguien elige algo, ya
	svc.tasks.Pass(ctx)
	if fm.count(valencia) != 1 {
		t.Fatal("no pide los precios")
	}
	in(priceCheck)
	fm.set(func(f *fakeMinisterio) { f.fail = false })
	c.Set(start.Add(30 * time.Minute)) // pasada la espera tras el error
	svc.tasks.Pass(ctx)
	if fm.count(valencia) != 2 {
		t.Fatalf("tras fallar: %d peticiones", fm.count(valencia))
	}
	// Ya solo quedan los vencimientos, cada hora, hasta que caduquen.
	in(30 * time.Minute)
	for range 5 {
		c.Add(time.Hour)
		svc.tasks.Pass(ctx)
	}
	if fm.count(valencia) != 2 {
		t.Fatal("pide precios que aún valen")
	}
	fm.set(func(f *fakeMinisterio) { f.fail = true })
	c.Add(time.Hour)
	svc.tasks.Pass(ctx)
	if fm.count(valencia) != 3 {
		t.Fatal("no los pide al caducar")
	}
	in(priceCheck) // ha fallado
}

// TestDueAtMidnight: los vencimientos se miran cada hora y, además, al cambiar de día.
func TestDueAtMidnight(t *testing.T) {
	svc, _, c := newTestService(t)
	for _, x := range [][2]string{{"22:40", "23:40"}, {"23:40", "00:00"}} {
		now, _ := time.ParseInLocation("2006-01-02 15:04", "2026-11-06 "+x[0], madrid)
		c.Set(now)
		svc.due.Soon(0)
		svc.tasks.Pass(context.Background())
		if got := svc.tasks.Next().In(madrid).Format("15:04"); got != x[1] {
			t.Errorf("tras las %s, a las %s", x[0], got)
		}
	}
}
