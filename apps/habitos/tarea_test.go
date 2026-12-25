package habitos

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
	svc, c := newTestService(t)
	ctx := context.Background()
	if _, err := svc.remind(ctx); err != nil { // apuntada como hecha
		t.Fatal(err)
	}
	h, err := checkHabit(habitInput{Name: "Meditar", Remind: "11:30"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.store.addHabit(ctx, "ana", h, c.now()); err != nil {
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
