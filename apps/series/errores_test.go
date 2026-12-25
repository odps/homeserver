package series

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// logBuffer recoge lo que registra la app, para buscar en ello.
type logBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *logBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *logBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// TestInternalErrors: con la base de datos rota, ni la web ni ninguna tool
// cuentan por qué, el motivo queda en el log y en el log no sale nada de lo
// que se pedía ni de quién.
func TestInternalErrors(t *testing.T) {
	const canary = "canario-privado"
	e := newWebEnv(t)
	logs := &logBuffer{}
	e.svc.log = slog.New(slog.NewTextHandler(logs, nil))
	ctx := context.Background()

	server := mcp.NewServer(&mcp.Implementation{Name: "series", Version: "test"}, nil)
	addTools(server, e.svc)
	srv := httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, &mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true}))
	defer srv.Close()
	sess, err := mcp.NewClient(&mcp.Implementation{Name: "test"}, nil).Connect(ctx,
		&mcp.StreamableClientTransport{Endpoint: srv.URL, HTTPClient: &http.Client{Transport: asUser{"persona-privada"}}, DisableStandaloneSSE: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	// Sin tablas, toda consulta falla con el nombre de la tabla en el error.
	if _, err := e.svc.store.db.Exec(ctx, `DO $$ DECLARE t text; BEGIN
		FOR t IN SELECT tablename FROM pg_tables WHERE schemaname = current_schema() LOOP
			EXECUTE format('DROP TABLE %I CASCADE', t);
		END LOOP; END $$`); err != nil {
		t.Fatal(err)
	}
	inside := func(where, text string) {
		t.Helper()
		for _, s := range []string{"SQLSTATE", "relation", "ERROR:"} {
			if strings.Contains(text, s) {
				t.Errorf("%s cuenta el error interno: %s", where, text)
			}
		}
	}

	req, _ := http.NewRequest("GET", e.srv.URL+"/", nil)
	req.Header.Set("X-Auth-User", "persona-privada")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusInternalServerError {
		t.Errorf("la web responde %d con la base rota", resp.StatusCode)
	}
	inside("la web", string(body))

	tools, err := sess.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	hidden := 0
	for _, tl := range tools.Tools {
		res, err := sess.CallTool(ctx, &mcp.CallToolParams{Name: tl.Name, Arguments: anyArgs(t, tl, canary)})
		if err != nil {
			inside(tl.Name, err.Error())
			continue
		}
		var text string
		for _, c := range res.Content {
			if tc, ok := c.(*mcp.TextContent); ok {
				text += tc.Text
			}
		}
		inside(tl.Name, text)
		if res.IsError && strings.HasPrefix(text, "algo ha fallado") {
			hidden++
		}
	}
	if hidden == 0 {
		t.Error("ninguna tool ha llegado a fallar: la prueba no comprueba nada")
	}
	if !strings.Contains(logs.String(), "SQLSTATE") || !strings.Contains(logs.String(), "series mcp") {
		t.Error("el motivo no queda en el log")
	}
	for _, s := range []string{canary, "persona-privada"} {
		if strings.Contains(logs.String(), s) {
			t.Errorf("el log lleva %q", s)
		}
	}
}

// anyArgs inventa los argumentos obligatorios de una tool.
func anyArgs(t *testing.T, tl *mcp.Tool, text string) map[string]any {
	t.Helper()
	var schema struct {
		Required   []string `json:"required"`
		Properties map[string]struct {
			Type any `json:"type"`
		} `json:"properties"`
	}
	b, _ := json.Marshal(tl.InputSchema)
	if err := json.Unmarshal(b, &schema); err != nil {
		t.Fatal(err)
	}
	args := map[string]any{}
	for _, k := range schema.Required {
		switch schema.Properties[k].Type {
		case "integer", "number":
			args[k] = 1
		case "boolean":
			args[k] = true
		case "string":
			args[k] = text
			if k == "fecha" || k == "dia" {
				args[k] = "2026-10-01"
			}
		}
	}
	return args
}

// TestNoticesNeedPost: pedir los avisos los da por entregados, así que un GET
// (un enlace, una imagen de otra página) no puede hacerlo.
func TestNoticesNeedPost(t *testing.T) {
	e := newWebEnv(t)
	ctx := context.Background()
	if _, err := e.svc.store.db.Exec(ctx, `INSERT INTO notices (owner, created_at, sealed) VALUES ('ana', $1, $2)`,
		e.svc.clock(), e.svc.store.box.SealString(sealNotice, "aviso de prueba")); err != nil {
		t.Fatal(err)
	}
	ask := func(method string) (int, string) {
		t.Helper()
		req, _ := http.NewRequest(method, e.srv.URL+"/api/avisos", nil)
		req.Header.Set("X-Auth-User", "ana")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}
	for _, m := range []string{"GET", "HEAD"} {
		if code, _ := ask(m); code != http.StatusMethodNotAllowed {
			t.Errorf("%s /api/avisos = %d", m, code)
		}
	}
	if code, body := ask("POST"); code != http.StatusOK || !strings.Contains(body, "aviso de prueba") {
		t.Errorf("el GET ha gastado el aviso: %d %s", code, body)
	}
	if code, body := ask("POST"); code != http.StatusOK || strings.TrimSpace(body) != "[]" {
		t.Errorf("el aviso sale dos veces: %d %s", code, body)
	}
}

// TestCanceledRequestHidesURL: si se cancela a medias, el error de net/http
// lleva la dirección, con lo que se pedía; el que sale de aquí, no.
func TestCanceledRequestHidesURL(t *testing.T) {
	arrived := make(chan struct{}, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		arrived <- struct{}{}
		<-r.Context().Done()
	}))
	defer srv.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { <-arrived; cancel() }()
	tv := newTVmaze(tvURLs{API: srv.URL, Images: srv.URL}, true)
	tv.gap = 0
	err := tv.getJSON(ctx, "/search/shows?q=canario", new(any))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelada: %v", err)
	}
	if strings.Contains(err.Error(), "canario") || strings.Contains(err.Error(), "http") {
		t.Fatalf("el error lleva la dirección: %v", err)
	}
}
