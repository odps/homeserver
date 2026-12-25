package gateway

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"homeserver/platform/proxykey"
)

// mcpHit es lo que llegó a la app: cuántas peticiones y cómo era la última.
type mcpHit struct {
	hits                         int
	path, user, key, authz, body string
}

// mcpBackend es una app con MCP en /api/mcp que apunta lo que le llega.
type mcpBackend struct {
	mu  sync.Mutex
	hit mcpHit
}

func newMCPBackend(t *testing.T) (*mcpBackend, *httptest.Server) {
	mb := &mcpBackend{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mb.mu.Lock()
		mb.hit = mcpHit{mb.hit.hits + 1, r.URL.Path, r.Header.Get("X-Auth-User"), r.Header.Get(proxykey.Header), r.Header.Get("Authorization"), string(b)}
		mb.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"jsonrpc":"2.0","id":1,"result":{"tools":[]}}`)
	}))
	t.Cleanup(srv.Close)
	return mb, srv
}

func (mb *mcpBackend) last() mcpHit {
	mb.mu.Lock()
	defer mb.mu.Unlock()
	return mb.hit
}

// El MCP de Dossier con un token de la pasarela: por su puerto propio en
// /api/mcp y por el puerto normal en /dossier/mcp (donde lo busca el
// asistente), con la identidad y la clave de la pasarela y sin el token.
func TestSiteMCPWithToken(t *testing.T) {
	h := newHarness(t)
	mb, backend := newMCPBackend(t)
	h.g.apps["dossier"] = appSpec{Name: "dossier", Port: portOf(t, backend), Title: "Dossier", Site: &siteSpec{Listen: "127.0.0.1:0", PublicPort: 8443, MCP: "/api/mcp"}}
	keyFile := filepath.Join(t.TempDir(), proxykey.File)
	if _, err := proxykey.Ensure(keyFile); err != nil {
		t.Fatal(err)
	}
	key, _ := proxykey.Load(keyFile)
	h.g.appKey = newAppKey(keyFile, slog.New(slog.DiscardHandler))
	site := httptest.NewServer(h.g.siteHandler("dossier"))
	defer site.Close()

	if _, err := h.g.users.create("ana", "Ana", []string{"dossier", "hola"}, "usuario"); err != nil {
		t.Fatal(err)
	}
	agent, _ := h.g.tokens.create("agente", "", []string{"dossier"}, 0)
	talia, _ := h.g.tokens.create("asistente", "ana", []string{"dossier", "hola"}, 0)
	other, _ := h.g.tokens.create("otra", "", []string{"hola"}, 0)

	const body = `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`
	post := func(target, token string) *http.Response {
		t.Helper()
		req, _ := http.NewRequest("POST", target, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		// Un cliente no puede hacerse pasar por la pasarela.
		req.Header.Set("X-Auth-User", "intruso")
		req.Header.Set(proxykey.Header, "falsa")
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		resp, err := h.client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		return resp
	}

	// Puerto propio: un token de servicio para dossier.
	if resp := post(site.URL+"/api/mcp", agent); resp.StatusCode != 200 {
		t.Fatalf("puerto propio con token: %d", resp.StatusCode)
	}
	got := mb.last()
	if got.path != "/api/mcp" || got.user != "token:agente" || got.key != key || got.authz != "" || got.body != body {
		t.Fatalf("puerto propio: %+v", got)
	}

	// Puerto normal, como el asistente: un token en nombre de una cuenta.
	if resp := post(h.gw.URL+"/dossier/mcp", talia); resp.StatusCode != 200 {
		t.Fatalf("/dossier/mcp con token: %d", resp.StatusCode)
	}
	got = mb.last()
	if got.path != "/api/mcp" || got.user != "ana" || got.key != key || got.authz != "" || got.body != body {
		t.Fatalf("/dossier/mcp: %+v", got)
	}

	// Sin token, o con uno de otra app, no llega a la app.
	before := mb.last().hits
	for name, resp := range map[string]*http.Response{
		"sin token (puerto propio)":      post(site.URL+"/api/mcp", ""),
		"otra app (puerto propio)":       post(site.URL+"/api/mcp", other),
		"sin token (/dossier/mcp)":       post(h.gw.URL+"/dossier/mcp", ""),
		"otra app (/dossier/mcp)":        post(h.gw.URL+"/dossier/mcp", other),
		"token inventado (/dossier/mcp)": post(h.gw.URL+"/dossier/mcp", "hs_inventado"),
	} {
		if resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("%s: %d", name, resp.StatusCode)
		}
	}
	if mb.last().hits != before {
		t.Fatal("una petición sin permiso llegó a la app")
	}

	// El resto de /dossier/… sigue llevando a la dirección propia.
	resp, _ := h.client().Get(h.gw.URL + "/dossier/mcp/otra")
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("/dossier/mcp/otra: %d", resp.StatusCode)
	}
	// Una app con puerto propio y sin MCP no tiene /<app>/mcp.
	h.g.apps["sinmcp"] = appSpec{Name: "sinmcp", Port: portOf(t, backend), Site: &siteSpec{Listen: "127.0.0.1:0", PublicPort: 8444}}
	if resp := post(h.gw.URL+"/sinmcp/mcp", agent); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("/sinmcp/mcp: %d", resp.StatusCode)
	}
}

// Una herramienta de Dossier que tarda minutos no se corta con el plazo del
// puerto normal.
func TestSiteMCPPlazoLargo(t *testing.T) {
	h := newHarness(t)
	p := plazosNormales
	p.respuesta, p.sitio = 200*time.Millisecond, 20*time.Second
	h.g.plazos = &p
	lenta := atiende(t, func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(600 * time.Millisecond):
			io.WriteString(w, "acabada")
		case <-r.Context().Done():
		}
	})
	h.g.apps["hola"] = appSpec{Name: "hola", Port: portOf(t, lenta)}
	h.g.apps["dossier"] = appSpec{Name: "dossier", Port: portOf(t, lenta), Site: &siteSpec{Listen: "127.0.0.1:0", PublicPort: 8443, MCP: "/api/mcp"}}
	tok, _ := h.g.tokens.create("agente", "", []string{"dossier", "hola"}, 0)
	if r := <-pideEnSegundoPlano(h.gw.URL+"/dossier/mcp", tok); r.err != nil || r.status != 200 || r.body != "acabada" {
		t.Errorf("el MCP de Dossier se corta: %+v", r)
	}
	if r := <-pideEnSegundoPlano(h.gw.URL+"/hola/mcp", tok); r.status != http.StatusGatewayTimeout {
		t.Errorf("las demás apps siguen con el plazo corto: %+v", r)
	}
}
