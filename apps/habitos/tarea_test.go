package main

import (
	"context"
	"testing"
	"time"
)

// TestNextReminder: tras cada pasada se duerme hasta el siguiente recordatorio
// (o el cambio de día), y lo que cambia una hora despierta a la tarea.
func TestNextReminder(t *testing.T) {
	svc, c := newTestService(t)
	ctx := context.Background()
	d := dayOf(testNow())
	at := func(days, h, m int) time.Time {
		return time.Date(d.Year(), d.Month(), d.Day()+days, h, m, 0, 0, madrid)
	}
	pass := func(sent int, next time.Time) {
		t.Helper()
		if n, err := svc.remind(ctx); err != nil || n != sent {
			t.Fatalf("a las %s: %d avisos, %v", c.now().Format("15:04"), n, err)
		}
		if !svc.next.Equal(next) {
			t.Fatalf("a las %s, el siguiente a las %v, quería %v", c.now().Format("15:04"), svc.next, next)
		}
	}
	woken := func(what string) {
		t.Helper()
		if len(svc.kickC) != 1 {
			t.Fatalf("%s no despierta a la tarea", what)
		}
		<-svc.kickC
	}
	c.set(at(0, 7, 0))
	pass(0, at(1, 0, 0))
	h, err := svc.createHabit(ctx, "ana", habitInput{Name: "Meditar", Remind: "09:00"})
	if err != nil {
		t.Fatal(err)
	}
	woken("un hábito nuevo")
	pass(0, at(0, 9, 0))
	if err := svc.saveSettings(ctx, "ana", settingsData{Nudge: true, NudgeTime: "21:30"}); err != nil {
		t.Fatal(err)
	}
	woken("el aviso del diario")
	c.set(at(0, 9, 0))
	pass(1, at(0, 21, 30)) // justo a su hora
	if _, err := svc.editHabit(ctx, "ana", h.ID, habitInput{Name: "Meditar", Remind: "10:15"}); err != nil {
		t.Fatal(err)
	}
	woken("cambiar la hora")
	pass(0, at(0, 10, 15))
	if err := svc.setArchived(ctx, "ana", h.ID, true); err != nil {
		t.Fatal(err)
	}
	woken("archivar")
	pass(0, at(0, 21, 30))
	c.set(at(0, 21, 30))
	pass(1, at(1, 0, 0))

	// Si falla, otra vez al minuto.
	if _, err := svc.store.db.Exec(ctx, `ALTER TABLE habits RENAME TO otra`); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.remind(ctx); err == nil || !svc.next.Equal(c.now().Add(time.Minute)) {
		t.Fatalf("con la base rota: %v, %v", svc.next, err)
	}
}
