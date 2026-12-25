package noticias

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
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
	h.svc.redditPause = 0
	var buf bytes.Buffer
	h.svc.log = slog.New(slog.NewTextHandler(&buf, nil))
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

	out := buf.String()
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
	_, err := newFetcher(false).fetch(context.Background(), "https://127.0.0.1:1/canario")
	if got := feedProblem(err); got != "dirección no permitida" {
		t.Errorf("red local: %q", got)
	}
}

// Un fallo de la base de datos no enseña su detalle ni en la web ni por MCP.
func TestInternalErrorsStayInside(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	var buf bytes.Buffer
	h.svc.log = slog.New(slog.NewTextHandler(&buf, nil))
	server := mcp.NewServer(&mcp.Implementation{Name: "noticias", Version: "test"}, nil)
	addTools(server, h.svc)
	srv := httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, &mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true}))
	defer srv.Close()
	client := mcp.NewClient(&mcp.Implementation{Name: "test"}, nil)
	sess, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: srv.URL, HTTPClient: &http.Client{Transport: asUser{"ana"}}, DisableStandaloneSSE: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	// Se rompe una tabla de cada consulta: el error de pgx nombra la relación.
	for _, table := range []string{"digests", "topics"} {
		if _, err := h.svc.store.db.Exec(ctx, `ALTER TABLE `+table+` RENAME TO `+table+`_rota`); err != nil {
			t.Fatal(err)
		}
	}
	leaks := func(where, body string) {
		t.Helper()
		for _, bad := range []string{"SQLSTATE", "relation", "ERROR", "42P01"} {
			if strings.Contains(body, bad) {
				t.Errorf("%s enseña el error interno (%s): %s", where, bad, body)
			}
		}
		if !strings.Contains(body, string(errInternal)) {
			t.Errorf("%s no dice que ha fallado: %s", where, body)
		}
	}
	for _, p := range []string{"/", "/dias", "/ajustes", "/api/digest/texto", "/dia/2026-01-02"} {
		_, body := h.do(t, "GET", p, nil)
		leaks(p, body)
	}
	_, body := h.do(t, "POST", "/temas", url.Values{"name": {"X"}, "query": {"y"}})
	leaks("POST /temas", body)
	for _, tool := range []string{"noticias_hoy", "noticias_ajustes_ver"} {
		res, err := sess.CallTool(ctx, &mcp.CallToolParams{Name: tool})
		if err != nil || !res.IsError {
			t.Fatalf("%s: %v %+v", tool, err, res)
		}
		leaks(tool, res.Content[0].(*mcp.TextContent).Text)
	}
	if !strings.Contains(buf.String(), "SQLSTATE") {
		t.Error("el error interno no queda en el log")
	}
}
