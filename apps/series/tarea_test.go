package series

import (
	"context"
	"testing"
	"time"
)

// TestNextRound: la tarea duerme hasta la puesta al día, las 9:00 o la hora del
// siguiente capítulo, y entre medias no lee nada.
func TestNextRound(t *testing.T) {
	svc, f, c := newTestService(t)
	ctx := context.Background()
	svc.kickOnce.Do(func() { svc.kickC = make(chan struct{}, 1) })
	next := func(want string) {
		t.Helper()
		if got := svc.nextRound(c.now()).In(madrid).Format("02 15:04"); got != want {
			t.Fatalf("a las %s, la siguiente a las %s, quería %s", c.now().Format("15:04"), got, want)
		}
	}
	notices := func(want int) {
		t.Helper()
		if got, err := svc.store.takeNotices(ctx, "ana", c.now()); err != nil || len(got) != want {
			t.Fatalf("a las %s: %+v %v, quería %d avisos", c.now().Format("15:04"), got, err, want)
		}
	}
	// Dos capítulos hoy: a las 22:00 y a las 23:30.
	f.edit(1001, func(m map[string]any) {
		emb := m["_embedded"].(map[string]any)
		var eps []any
		for _, e := range emb["episodes"].([]any) {
			if e.(map[string]any)["airdate"].(string) < "2026-11-07" {
				eps = append(eps, e)
			}
		}
		for i, h := range []string{"21:00", "22:30"} {
			eps = append(eps, map[string]any{"id": 59001 + i, "name": "De noche", "season": 9, "number": 5 + i, "type": "regular",
				"airdate": "2026-11-09", "airtime": h, "airstamp": "2026-11-09T" + h + ":00+00:00", "runtime": 30})
		}
		emb["episodes"] = eps
	})
	c.set(at(5, 0))
	if svc.nextRound(c.now()).After(c.now()) {
		t.Fatal("recién arrancada, la primera pasada es ya")
	}
	svc.round(ctx)
	next("09 06:00")
	c.set(at(6, 0))
	svc.round(ctx)
	next("09 09:00")
	c.set(at(9, 0))
	svc.round(ctx)
	next("10 06:00") // sin seguir nada

	c.set(at(12, 0))
	ej, _, err := svc.followShow(ctx, "ana", 1001, stateWatching)
	if err != nil {
		t.Fatal(err)
	}
	if len(svc.kickC) != 1 {
		t.Fatal("seguir una serie no despierta a la tarea")
	}
	<-svc.kickC
	next("09 12:05")
	c.set(at(12, 5))
	svc.round(ctx)
	next("09 22:00")
	notices(0)

	// Dormida, no toca la base: ni con las tablas rotas se entera.
	if _, err := svc.store.db.Exec(ctx, `ALTER TABLE follows RENAME TO otra`); err != nil {
		t.Fatal(err)
	}
	c.set(at(21, 59))
	svc.round(ctx)
	next("09 22:00")
	c.set(at(22, 0))
	svc.round(ctx) // falla: otra vez en 5 minutos
	next("09 22:05")
	svc.store.db.Exec(ctx, `ALTER TABLE otra RENAME TO follows`)
	c.set(at(22, 5))
	svc.round(ctx)
	notices(1)
	next("09 23:30")

	// Visto antes de salir: ese ya no se espera.
	if _, _, err := svc.markWatched(ctx, "ana", ej.ID, markOne, 59002, 0, true); err != nil {
		t.Fatal(err)
	}
	next("09 22:10")
	c.set(at(22, 10))
	svc.round(ctx)
	next("10 06:00")
	notices(0)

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
	svc, f, c := newTestService(t)
	ctx := context.Background()
	f.edit(1001, func(m map[string]any) {
		m["_embedded"].(map[string]any)["episodes"] = []any{map[string]any{"id": 59001, "name": "De hoy", "season": 9, "number": 5, "type": "regular",
			"airdate": "2026-11-09", "airtime": "10:00", "airstamp": "2026-11-09T09:00:00+00:00", "runtime": 30}}
	})
	c.set(at(7, 0))
	if _, _, err := svc.followShow(ctx, "ana", 1001, stateWatching); err != nil {
		t.Fatal(err)
	}
	<-svc.kickC
	// A las 12:00, una revisión que se queda a medias: la siguiente, a los 5 minutos.
	c.set(at(12, 0))
	if _, err := svc.store.db.Exec(ctx, `ALTER TABLE follows RENAME TO otra`); err != nil {
		t.Fatal(err)
	}
	svc.round(ctx)
	if _, err := svc.store.db.Exec(ctx, `ALTER TABLE otra RENAME TO follows`); err != nil {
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
