package gastos

import (
	"context"
	"testing"

	"homeserver/platform/hora"
)

// TestNextRound: los cobros se miran una vez al día, a las 9:00, y diez minutos
// después de cambiar una suscripción; si algo falla, otra vez en diez minutos.
func TestNextRound(t *testing.T) {
	e := newTestApp(t)
	svc, c := e.svc, e.c
	ctx := context.Background()
	next := func(want string) {
		t.Helper()
		if got := svc.tasks.Next().In(hora.Madrid).Format("02 15:04"); got != want {
			t.Fatalf("a las %s, la siguiente a las %s, quería %s", c.Now().Format("15:04"), got, want)
		}
	}
	notices := func(want int) {
		t.Helper()
		if n, err := svc.store.takeNotices(ctx, "ana", c.Now()); err != nil || len(n) != want {
			t.Fatalf("a las %s: %+v %v, quería %d avisos", c.Now().Format("15:04"), n, err, want)
		}
	}
	c.Set(at(7, 0))
	next("09 07:00") // recién arrancada: ya
	svc.tasks.Pass(ctx)
	next("09 09:00")
	c.Set(at(9, 0))
	svc.tasks.Pass(ctx)
	next("10 00:00")

	// Una suscripción que se cobra mañana, apuntada por la tarde.
	c.Set(at(15, 0))
	if _, err := svc.addSub(ctx, "ana", subInput{Name: "Plataforma de ejemplo", Amount: 9.99, Period: "mensual", Next: day("2026-11-10"), Notice: 1}); err != nil {
		t.Fatal(err)
	}
	next("09 15:10")
	c.Set(at(15, 9))
	svc.tasks.Pass(ctx)
	notices(0)
	if _, err := svc.store.db.Exec(ctx, `ALTER TABLE owners RENAME TO otra`); err != nil {
		t.Fatal(err)
	}
	c.Set(at(15, 10))
	svc.tasks.Pass(ctx) // falla
	next("09 15:20")
	svc.store.db.Exec(ctx, `ALTER TABLE otra RENAME TO owners`)
	c.Set(at(15, 20))
	svc.tasks.Pass(ctx)
	notices(1)
	next("10 00:00")
	c.Set(at(24, 0))
	svc.tasks.Pass(ctx)
	next("10 09:00")
}
