package noticias

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// El resumen de IA va apagado en las cuentas nuevas y encendido en las que ya
// lo tenían; cada una puede cambiarlo.
func TestAISummaryOffForNewAccounts(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	st := h.svc.store
	var calls atomic.Int32
	h.svc.summarizer = func(context.Context, string) (string, error) {
		calls.Add(1)
		return "Resumen.", nil
	}
	h.svc.collect(ctx, readAll)

	// Una cuenta sin fila y la misma recién dada de alta: sin IA.
	if p, err := st.prefs(ctx, "nueva"); err != nil || p.AISummary {
		t.Fatalf("sin alta: %+v %v", p, err)
	}
	if err := st.ensureUser(ctx, "nueva"); err != nil {
		t.Fatal(err)
	}
	if p, err := st.prefs(ctx, "nueva"); err != nil || p.AISummary || p.DigestAt != "07:00" || p.TopCount != 10 || !p.World {
		t.Fatalf("cuenta nueva: %+v %v", p, err)
	}
	d, err := h.svc.prepare(ctx, "nueva", time.Now())
	if err != nil || len(d.Sections) == 0 || len(d.Blocks) != 0 || calls.Load() != 0 {
		t.Fatalf("la cuenta nueva llama al modelo: %d llamadas, %v", calls.Load(), err)
	}

	// La de antes sigue igual, también al volver a entrar, y se le resume.
	if err := st.ensureUser(ctx, "ana"); err != nil {
		t.Fatal(err)
	}
	if p, _ := st.prefs(ctx, "ana"); !p.AISummary {
		t.Fatal("a una cuenta que ya existía se le apaga el resumen")
	}
	if d, err := h.svc.prepare(ctx, "ana", time.Now()); err != nil || len(d.Blocks) == 0 || calls.Load() != 1 {
		t.Fatalf("cuenta de antes: %d llamadas, %+v %v", calls.Load(), d.Blocks, err)
	}

	// Y quien la quiera, la enciende.
	h2, _ := st.prefs(ctx, "nueva")
	h2.AISummary = true
	if err := st.savePrefs(ctx, "nueva", h2); err != nil {
		t.Fatal(err)
	}
	if p, _ := st.prefs(ctx, "nueva"); !p.AISummary {
		t.Fatal("no se puede encender")
	}
}

// Ni intereses, ni direcciones de feeds, ni cuentas en el log.
func TestLogsWithoutPersonalData(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	h.svc.summarizer = func(context.Context, string) (string, error) { return "", errors.New("sin modelo") }

	id, err := h.svc.store.addTopic(ctx, "ana", "Asuntotapado", "canarioansiedad")
	if err != nil {
		t.Fatal(err)
	}
	if err := h.svc.store.addOwnFeed(ctx, "ana", id, h.news.URL+"/canariopropio.xml"); err != nil {
		t.Fatal(err)
	}
	p, _ := h.svc.store.prefs(ctx, "ana")
	p.Reddit, p.DigestAt = []string{"canarioforo"}, "00:00"
	if err := h.svc.store.savePrefs(ctx, "ana", p); err != nil {
		t.Fatal(err)
	}
	h.svc.collect(ctx, readAll)
	h.svc.dueDigests(ctx, time.Now())
	// Con el servidor de noticias caído, el error de net/http lleva la URL.
	h.news.Close()
	h.svc.collect(ctx, readAll)

	out := h.logs.String()
	for _, want := range []string{"leer feed", "feed=búsqueda", "feed=subforo", "feed=\"elegido por alguien\"", "feed=a ", "digest preparado", "resumen del día"} {
		if !strings.Contains(out, want) {
			t.Errorf("falta %q en el log:\n%s", want, out)
		}
	}
	for _, bad := range []string{"canario", "Asuntotapado", "http://", "ana"} {
		if strings.Contains(out, bad) {
			t.Errorf("el log lleva %q:\n%s", bad, out)
		}
	}
	// Lo que se guarda del fallo (y ven la web y el asistente) tampoco.
	states, err := h.svc.store.feedStates(ctx, []string{topicFeedURL("canarioansiedad"), h.news.URL + "/canariopropio.xml"})
	if err != nil || len(states) != 2 {
		t.Fatalf("estados: %+v %v", states, err)
	}
	for _, s := range states {
		if s.Error == "" || strings.Contains(s.Error, "http") || strings.Contains(s.Error, "127.0.0.1") {
			t.Errorf("motivo guardado: %q", s.Error)
		}
	}
}

func TestFeedProblem(t *testing.T) {
	leak := &url.Error{Op: "Get", URL: "https://news.google.com/rss/search?q=canario", Err: context.DeadlineExceeded}
	if got := feedProblem(leak); got != "no respondió a tiempo" {
		t.Errorf("tiempo: %q", got)
	}
	if got := feedProblem(&url.Error{Op: "Get", URL: "https://x/canario", Err: errors.New("dial tcp 10.0.0.1")}); got != "no se ha podido leer" {
		t.Errorf("otro: %q", got)
	}
}
