package gastos

import (
	"context"
	"testing"
	"time"
)

// TestNextRound: los cobros se miran una vez al día, a las 9:00, y diez minutos
// después de cambiar una suscripción; si algo falla, otra vez en diez minutos.
func TestNextRound(t *testing.T) {
	svc, c := newTestService(t)
	ctx := context.Background()
	at := func(h, m int) time.Time { return time.Date(2026, 11, 9, h, m, 0, 0, madrid) }
	next := func(want string) {
		t.Helper()
		if got := svc.nextRound(c.now()).In(madrid).Format("02 15:04"); got != want {
			t.Fatalf("a las %s, la siguiente a las %s, quería %s", c.now().Format("15:04"), got, want)
		}
	}
	notices := func(want int) {
		t.Helper()
		if n, err := svc.store.takeNotices(ctx, "ana", c.now()); err != nil || len(n) != want {
			t.Fatalf("a las %s: %+v %v, quería %d avisos", c.now().Format("15:04"), n, err, want)
		}
	}
	c.set(at(7, 0))
	next("09 07:00") // recién arrancada: ya
	svc.round(ctx)
	next("09 09:00")
	c.set(at(9, 0))
	svc.round(ctx)
	next("10 00:00")

	// Una suscripción que se cobra mañana, apuntada por la tarde.
	c.set(at(15, 0))
	if _, err := svc.addSub(ctx, "ana", subInput{Name: "Plataforma de ejemplo", Amount: 9.99, Period: "mensual", Next: day("2026-11-10"), Notice: 1}); err != nil {
		t.Fatal(err)
	}
	if len(svc.wakeC) != 1 {
		t.Fatal("una suscripción nueva no despierta a la tarea")
	}
	next("09 15:10")
	c.set(at(15, 9))
	svc.round(ctx)
	notices(0)
	if _, err := svc.store.db.Exec(ctx, `ALTER TABLE owners RENAME TO otra`); err != nil {
		t.Fatal(err)
	}
	c.set(at(15, 10))
	svc.round(ctx) // falla
	next("09 15:20")
	svc.store.db.Exec(ctx, `ALTER TABLE otra RENAME TO owners`)
	c.set(at(15, 20))
	svc.round(ctx)
	notices(1)
	next("10 00:00")
	c.set(at(24, 0))
	svc.round(ctx)
	next("10 09:00")
}

// TestRunRepeatsUnfinishedRound: si la tarea entra en pánico a media pasada, al
// arrancar otra vez la repite, como cuando se reiniciaba el proceso entero.
func TestRunRepeatsUnfinishedRound(t *testing.T) {
	svc, c := newTestService(t)
	ctx, cancel := context.WithCancel(context.Background())
	c.set(time.Date(2026, 11, 9, 10, 0, 0, 0, madrid))
	svc.round(ctx) // apuntada como hecha
	if _, err := svc.addSub(ctx, "ana", subInput{Name: "Plataforma de ejemplo", Amount: 9.99, Period: "mensual", Next: day("2026-11-10"), Notice: 1}); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { defer close(done); svc.run(ctx) }()
	defer func() { cancel(); <-done }()
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if n, err := svc.store.takeNotices(ctx, "ana", c.now()); err != nil {
			t.Fatal(err)
		} else if len(n) == 1 {
			return
		}
		if time.Now().After(end) {
			t.Fatal("no repite la pasada")
		}
	}
}
