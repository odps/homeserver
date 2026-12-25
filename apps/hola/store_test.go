package hola

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"homeserver/platform/dbtest"
)

func TestStore(t *testing.T) {
	ctx := context.Background()
	s := store{dbtest.Migrated(t, migrations)}

	for _, texto := range []string{"uno", "dos"} {
		if _, err := s.add(ctx, texto); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.list(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Texto != "dos" {
		t.Fatalf("list = %+v, quiero [dos uno]", got)
	}
	if _, err := s.add(ctx, ""); err == nil {
		t.Fatal("un texto vacío debería fallar")
	}
}

// identities son las cabeceras que pondría la pasarela; solo una persona pasa.
var identities = []struct {
	name string
	set  func(http.Header)
	ok   bool
}{
	{"sin identidad", func(http.Header) {}, false},
	{"token de servicio", func(h http.Header) {
		h.Set("X-Auth-User", "token:agente")
		h.Set("X-Auth-Role", "servicio")
	}, false},
	{"persona", func(h http.Header) {
		h.Set("X-Auth-User", "ana")
		h.Set("X-Auth-Role", "usuario")
	}, true},
}

func TestWebNeedsIdentity(t *testing.T) {
	ctx := context.Background()
	s := store{dbtest.Migrated(t, migrations)}
	if _, err := s.add(ctx, "de antes"); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	addWeb(mux, s, slog.New(slog.DiscardHandler))
	for _, who := range identities {
		do := func(method, path string, form url.Values) *httptest.ResponseRecorder {
			r := httptest.NewRequest(method, path, strings.NewReader(form.Encode()))
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			who.set(r.Header)
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, r)
			return rec
		}
		list, save := do("GET", "/", nil), do("POST", "/saludos", url.Values{"texto": {"nuevo"}})
		body, _ := io.ReadAll(list.Body)
		saludos, err := s.list(ctx, 10)
		if err != nil {
			t.Fatal(err)
		}
		if !who.ok {
			if list.Code != http.StatusUnauthorized || save.Code != http.StatusUnauthorized || strings.Contains(string(body), "de antes") || len(saludos) != 1 {
				t.Errorf("%s: GET %d, POST %d, %d saludos", who.name, list.Code, save.Code, len(saludos))
			}
			continue
		}
		if list.Code != http.StatusOK || save.Code != http.StatusSeeOther || !strings.Contains(string(body), "de antes") || len(saludos) != 2 {
			t.Errorf("%s: GET %d, POST %d, %d saludos", who.name, list.Code, save.Code, len(saludos))
		}
		if bad := do("POST", "/saludos", url.Values{"texto": {strings.Repeat("ñ", 501)}}); bad.Code != http.StatusBadRequest {
			t.Errorf("texto largo: %d", bad.Code)
		}
	}
}

// withHeaders añade a cada petición la identidad que pondría la pasarela.
type withHeaders func(http.Header)

func (f withHeaders) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	f(r.Header)
	return http.DefaultTransport.RoundTrip(r)
}

func TestToolsNeedIdentity(t *testing.T) {
	ctx := context.Background()
	s := store{dbtest.Migrated(t, migrations)}
	server := mcp.NewServer(&mcp.Implementation{Name: "hola", Version: "test"}, nil)
	addTools(server, s)
	srv := httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server },
		&mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true}))
	defer srv.Close()
	for _, who := range identities {
		sess, err := mcp.NewClient(&mcp.Implementation{Name: "test"}, nil).Connect(ctx, &mcp.StreamableClientTransport{
			Endpoint: srv.URL, HTTPClient: &http.Client{Transport: withHeaders(who.set)}, DisableStandaloneSSE: true}, nil)
		if err != nil {
			t.Fatal(err)
		}
		for name, args := range map[string]map[string]any{"hola_saludar": {"texto": "hey"}, "hola_listar": {}} {
			res, err := sess.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
			if err != nil {
				t.Fatalf("%s, %s: %v", who.name, name, err)
			}
			if res.IsError == who.ok {
				t.Errorf("%s, %s: error %v", who.name, name, res.IsError)
			}
		}
		sess.Close()
	}
	if saludos, err := s.list(ctx, 10); err != nil || len(saludos) != 1 {
		t.Fatalf("saludos guardados: %d %v, quiero solo el de la persona", len(saludos), err)
	}
}
