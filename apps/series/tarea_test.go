package series

import (
	"testing"

	"homeserver/platform/apptest"
	"homeserver/platform/jobs"
)

// TestNextRound: la tarea duerme hasta la puesta al día, las 9:00 o la hora del
// siguiente capítulo, y entre medias no lee nada.
func TestNextRound(t *testing.T) {
	svc, f, c := newTestService(t)
	ctx := t.Context()
	next := func(want string) {
		t.Helper()
		if got := svc.tasks.Next().In(madrid).Format("02 15:04"); got != want {
			t.Fatalf("a las %s, la siguiente a las %s, quería %s", c.Now().Format("15:04"), got, want)
		}
	}
	notices := func(want int) {
		t.Helper()
		if got, err := svc.store.takeNotices(ctx, "ana", c.Now()); err != nil || len(got) != want {
			t.Fatalf("a las %s: %+v %v, quería %d avisos", c.Now().Format("15:04"), got, err, want)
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
	c.Set(at(5, 0))
	svc.tasks = jobs.New(svc.log, c.Now, svc.refresh, svc.notices) // arranca a las 5:00
	svc.tasks.Pass(ctx)
	next("09 06:00")
	c.Set(at(6, 0))
	svc.tasks.Pass(ctx)
	next("09 09:00")
	c.Set(at(9, 0))
	svc.tasks.Pass(ctx)
	next("10 06:00") // sin seguir nada

	c.Set(at(12, 0))
	ej, _, err := svc.followShow(ctx, "ana", 1001, stateWatching)
	if err != nil {
		t.Fatal(err)
	}
	next("09 12:05")
	c.Set(at(12, 5))
	svc.tasks.Pass(ctx)
	next("09 22:00")
	notices(0)

	// Dormida, no toca la base: ni con las tablas rotas se entera.
	if _, err := svc.store.db.Exec(ctx, `ALTER TABLE follows RENAME TO otra`); err != nil {
		t.Fatal(err)
	}
	c.Set(at(21, 59))
	svc.tasks.Pass(ctx)
	next("09 22:00")
	c.Set(at(22, 0))
	svc.tasks.Pass(ctx) // falla: otra vez en 5 minutos
	next("09 22:05")
	svc.store.db.Exec(ctx, `ALTER TABLE otra RENAME TO follows`)
	c.Set(at(22, 5))
	svc.tasks.Pass(ctx)
	notices(1)
	next("09 23:30")

	// Visto antes de salir: ese ya no se espera.
	if _, _, err := svc.markWatched(ctx, "ana", ej.ID, markOne, 59002, 0, true); err != nil {
		t.Fatal(err)
	}
	next("09 22:10")
	c.Set(at(22, 10))
	svc.tasks.Pass(ctx)
	next("10 06:00")
	notices(0)

}

// TestSourceDown: si TVmaze no responde, la puesta al día sigue pendiente y no se le
// insiste antes de que pase la espera.
func TestSourceDown(t *testing.T) {
	svc, f, c := newTestService(t)
	ctx := t.Context()
	if _, _, err := svc.followShow(ctx, "ana", 1001, stateWatching); err != nil {
		t.Fatal(err)
	}
	limited := func(on bool) {
		f.mu.Lock()
		f.limited = on
		f.mu.Unlock()
	}
	updates := func(want int) {
		t.Helper()
		svc.tasks.Pass(ctx)
		if got := f.count("/updates/shows"); got != want {
			t.Fatalf("a las %s: %d peticiones, quería %d", c.Now().Format("15:04"), got, want)
		}
	}
	limited(true)
	updates(1) // a las 8:30: 429, cinco minutos de espera
	limited(false)
	c.Set(at(8, 34))
	updates(1)
	c.Set(at(8, 35))
	updates(2)
	c.Set(at(23, 0))
	updates(2) // hecha: hasta mañana
}

// TestNoticeFailsOnce: si el aviso no se puede guardar, el capítulo no consta como avisado.
func TestNoticeFailsOnce(t *testing.T) {
	e := newTestApp(t)
	ctx := t.Context()
	for _, who := range []string{"ana", "luis"} {
		if _, _, err := e.svc.followShow(ctx, who, 1001, stateWatching); err != nil {
			t.Fatal(err)
		}
	}
	check := func(fails bool, want int) {
		t.Helper()
		if _, err := e.svc.checkNotices(ctx); (err != nil) != fails {
			t.Fatalf("a las %s: %v", e.c.Now().Format("15:04"), err)
		}
		for _, who := range []string{"ana", "luis"} {
			if n, err := e.svc.store.takeNotices(ctx, who, e.c.Now()); err != nil || len(n) != want {
				t.Fatalf("a las %s, %s: %d avisos y %v, quería %d", e.c.Now().Format("15:04"), who, len(n), err, want)
			}
		}
	}
	fix := apptest.NoticesFail(t, e.env.DB)
	e.c.Set(at(9, 5))
	check(true, 0)
	fix()
	e.c.Set(at(9, 10))
	check(false, 1)
	e.c.Set(at(9, 15))
	check(false, 0)
}
