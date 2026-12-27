package apptest

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Do hace una petición a la web de la app como user, con las cabeceras que pondría la
// pasarela («» es sin cuenta), y no sigue las redirecciones. form, si no es nil, es el
// formulario; header son más cabeceras: nombre, valor, nombre, valor…
func Do(t testing.TB, method, address, user string, form url.Values, header ...string) (code int, h http.Header, body string) {
	t.Helper()
	var in io.Reader
	if form != nil {
		in = strings.NewReader(form.Encode())
	}
	req, err := http.NewRequest(method, address, in)
	if err != nil {
		t.Fatal(err)
	}
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	identify(req, user)
	for i := 0; i+1 < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, resp.Header, string(b)
}

func identify(r *http.Request, user string) {
	if user != "" {
		r.Header.Set("X-Auth-User", user)
		r.Header.Set("X-Auth-Name", url.QueryEscape(user))
	}
}

// asUser pone la identidad en cada petición.
type asUser string

func (u asUser) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	identify(r, string(u))
	return http.DefaultTransport.RoundTrip(r)
}

// Session conecta con las tools de la app como user, montadas igual que en
// platform/app. Con «», sin cuenta.
func Session(t testing.TB, server *mcp.Server, user string) *mcp.ClientSession {
	t.Helper()
	srv := httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server },
		&mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true}))
	t.Cleanup(srv.Close)
	sess, err := mcp.NewClient(&mcp.Implementation{Name: "test"}, nil).Connect(context.Background(),
		&mcp.StreamableClientTransport{Endpoint: srv.URL, HTTPClient: &http.Client{Transport: asUser(user)}, DisableStandaloneSSE: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sess.Close() })
	return sess
}

// Call llama a una tool y deja lo que responde en out, si no es nil. Si la tool
// responde con un error, devuelve «error: » y su texto, y no toca out.
func Call(t testing.TB, sess *mcp.ClientSession, name string, args map[string]any, out any) string {
	t.Helper()
	res, err := sess.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	if res.IsError {
		return "error: " + text(res)
	}
	if out != nil {
		b, _ := json.Marshal(res.StructuredContent)
		if res.StructuredContent == nil { // las de platform/ops contestan solo texto
			b = []byte(text(res))
		}
		if err := json.Unmarshal(b, out); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
	return ""
}

func text(res *mcp.CallToolResult) string {
	var b strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			b.WriteString(tc.Text)
		}
	}
	return b.String()
}

// BrokenDatabase rompe la base de datos del test y comprueba que ni la portada (page)
// ni ninguna tool cuentan por qué han fallado, que el motivo queda en logs y que ahí no
// sale nada de lo que se pedía ni de quién. Va lo último del test: borra las tablas.
func BrokenDatabase(t testing.TB, pool *pgxpool.Pool, page string, server *mcp.Server, logs *Log) {
	t.Helper()
	const canary, person = "canario-privado", "persona-privada"
	ctx := context.Background()
	sess := Session(t, server, person)
	// Sin tablas, toda consulta falla con el nombre de la tabla en el error.
	if _, err := pool.Exec(ctx, `DO $$ DECLARE t text; BEGIN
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
				return
			}
		}
	}

	code, _, body := Do(t, "GET", page, person, nil)
	if code != http.StatusInternalServerError {
		t.Errorf("la web responde %d con la base rota", code)
	}
	inside("la web", body)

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
		s := text(res)
		inside(tl.Name, s)
		if res.IsError && strings.HasPrefix(s, "algo ha fallado") {
			hidden++
		}
	}
	if hidden == 0 {
		t.Errorf("ninguna tool ha llegado a fallar: la prueba no comprueba nada")
	}
	if s := logs.String(); !strings.Contains(s, "SQLSTATE") || !strings.Contains(s, sess.InitializeResult().ServerInfo.Name+" mcp") {
		t.Errorf("el motivo no queda en el log")
	}
	for _, s := range []string{canary, person} {
		if strings.Contains(logs.String(), s) {
			t.Errorf("el log lleva %q", s)
		}
	}
}

// anyArgs inventa los argumentos obligatorios de una tool.
func anyArgs(t testing.TB, tl *mcp.Tool, text string) map[string]any {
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

// NoticesOnce comprueba /api/avisos de la app que hay en base, con un aviso de user ya
// guardado que contiene notice. Pedirlos los da por entregados: un GET (un enlace, una
// imagen de otra página) no puede hacerlo, y no salen dos veces.
func NoticesOnce(t testing.TB, base, user, notice string) {
	t.Helper()
	for _, m := range []string{"GET", "HEAD"} {
		if code, _, _ := Do(t, m, base+"/api/avisos", user, nil); code != http.StatusMethodNotAllowed {
			t.Errorf("%s /api/avisos = %d", m, code)
		}
	}
	if code, _, body := Do(t, "POST", base+"/api/avisos", user, nil); code != http.StatusOK || !strings.Contains(body, notice) {
		t.Errorf("el GET ha gastado el aviso: %d %s", code, body)
	}
	if code, _, body := Do(t, "POST", base+"/api/avisos", user, nil); code != http.StatusOK || strings.TrimSpace(body) != "[]" {
		t.Errorf("el aviso sale dos veces: %d %s", code, body)
	}
}
