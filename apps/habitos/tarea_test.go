package habitos

import (
	"context"
	"testing"
	"time"

	"homeserver/platform/apptest"
	"homeserver/platform/fmtes"
)

// TestNextReminder: tras cada pasada se duerme hasta el siguiente recordatorio
// (o el cambio de día), y lo que cambia una hora despierta a la tarea.
func TestNextReminder(t *testing.T) {
	svc, c := newTestService(t)
	ctx := context.Background()
	d := fmtes.Day(testNow())
	at := func(days, h, m int) time.Time {
		return time.Date(d.Year(), d.Month(), d.Day()+days, h, m, 0, 0, madrid)
	}
	next := func(what string, want time.Time) {
		t.Helper()
		if got := svc.tasks.Next(); !got.Equal(want) {
			t.Fatalf("%s, a las %s: el siguiente a las %v, quería %v", what, c.Now().Format("15:04"), got, want)
		}
	}
	// pass deja que la tarea haga lo suyo: prepara sent avisos y duerme hasta then.
	pass := func(sent int, then time.Time) {
		t.Helper()
		svc.tasks.Pass(ctx)
		if n, err := svc.store.takeNotices(ctx, "ana", c.Now()); err != nil || len(n) != sent {
			t.Fatalf("a las %s: %d avisos, %v", c.Now().Format("15:04"), len(n), err)
		}
		next("tras la pasada", then)
	}
	c.Set(at(0, 7, 0))
	pass(0, at(1, 0, 0))
	h, err := svc.createHabit(ctx, "ana", habitInput{Name: "Meditar", Remind: "09:00"})
	if err != nil {
		t.Fatal(err)
	}
	next("un hábito nuevo", c.Now())
	pass(0, at(0, 9, 0))
	if err := svc.saveSettings(ctx, "ana", settingsData{Nudge: true, NudgeTime: "21:30"}); err != nil {
		t.Fatal(err)
	}
	next("el aviso del diario", c.Now())
	c.Set(at(0, 9, 0))
	pass(1, at(0, 21, 30)) // justo a su hora
	if _, err := svc.editHabit(ctx, "ana", h.ID, habitInput{Name: "Meditar", Remind: "10:15"}); err != nil {
		t.Fatal(err)
	}
	next("cambiar la hora", c.Now())
	pass(0, at(0, 10, 15))
	if err := svc.setArchived(ctx, "ana", h.ID, true); err != nil {
		t.Fatal(err)
	}
	next("archivar", c.Now())
	pass(0, at(0, 21, 30))
	c.Set(at(0, 21, 30))
	pass(1, at(1, 0, 0))

	// Si falla, otra vez al minuto.
	if _, err := svc.store.db.Exec(ctx, `ALTER TABLE habits RENAME TO otra`); err != nil {
		t.Fatal(err)
	}
	svc.reminders.Soon(0)
	svc.tasks.Pass(ctx)
	next("con la base rota", c.Now().Add(time.Minute))
}

// Si el aviso no se puede guardar, hoy no consta como dado: sale a la siguiente, y uno solo.
func TestReminderFailsOnce(t *testing.T) {
	e := newTestApp(t)
	svc, ctx := e.svc, t.Context()
	d := fmtes.Day(testNow())
	at := func(h, m int) time.Time { return time.Date(d.Year(), d.Month(), d.Day(), h, m, 0, 0, madrid) }
	taken := func(want int) {
		t.Helper()
		svc.tasks.Pass(ctx)
		if n, err := svc.store.takeNotices(ctx, "ana", e.c.Now()); err != nil || len(n) != want {
			t.Fatalf("a las %s: %d avisos y %v, quería %d", e.c.Now().Format("15:04"), len(n), err, want)
		}
	}
	e.c.Set(at(8, 0))
	broken, err := svc.createHabit(ctx, "ana", habitInput{Name: "Meditar", Remind: "21:30"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.createHabit(ctx, "ana", habitInput{Name: "Leer", Remind: "21:30"}); err != nil {
		t.Fatal(err)
	}
	if err := svc.saveSettings(ctx, "ana", settingsData{Nudge: true, NudgeTime: "21:30"}); err != nil {
		t.Fatal(err)
	}
	taken(0)
	fix := apptest.NoticesFail(t, e.env.DB)
	e.c.Set(at(21, 30))
	taken(0)
	fix()
	e.c.Set(at(21, 31))
	taken(3)
	e.c.Set(at(21, 33))
	taken(0)

	// Lo que falla en uno no deja a los demás sin su aviso.
	if err := svc.setAmount(ctx, "ana", broken, svc.today(), 1, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.store.db.Exec(ctx, `UPDATE checkins SET sealed = 'roto'`); err != nil {
		t.Fatal(err)
	}
	e.c.Set(at(21, 30).AddDate(0, 0, 1))
	taken(2)
	e.c.Add(time.Minute)
	taken(0)
}
