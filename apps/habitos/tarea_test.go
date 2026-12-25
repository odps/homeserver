package habitos

import (
	"context"
	"testing"
	"time"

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
