package gateway

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"sync"
	"testing"

	"homeserver/platform/proxykey"
)

// keyBackend es una app que apunta la clave y el usuario que le llegan.
type keyBackend struct {
	mu        sync.Mutex
	key, user map[string]string // ruta → valor
}

func newKeyBackend(t *testing.T) (*keyBackend, *httptest.Server) {
	kb := &keyBackend{key: map[string]string{}, user: map[string]string{}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		kb.mu.Lock()
		kb.key[r.URL.Path] = r.Header.Get(proxykey.Header)
		kb.user[r.URL.Path] = r.Header.Get("X-Auth-User")
		kb.mu.Unlock()
		if r.URL.Path == "/api/avisos" {
			w.Write([]byte(`[]`))
			return
		}
		w.Write([]byte(`{"version":"v","db":"ok"}`))
	}))
	t.Cleanup(srv.Close)
	return kb, srv
}

func (kb *keyBackend) got(path string) (key, user string) {
	kb.mu.Lock()
	defer kb.mu.Unlock()
	return kb.key[path], kb.user[path]
}

// La pasarela pone su clave en todo lo que manda a las apps (proxy, puerto
// propio, avisos y /health) y nunca deja pasar la que mande un cliente.
func TestProxyKeyToApps(t *testing.T) {
	h := newHarness(t)
	kb, backend := newKeyBackend(t)
	port := portOf(t, backend)
	h.g.apps = map[string]appSpec{
		"hola":    {Name: "hola", Port: port},
		"dossier": {Name: "dossier", Port: port, Site: &siteSpec{Listen: "127.0.0.1:0", PublicPort: 8443}},
	}
	keyFile := filepath.Join(t.TempDir(), proxykey.File)
	if _, err := proxykey.Ensure(keyFile); err != nil {
		t.Fatal(err)
	}
	key, _ := proxykey.Load(keyFile)
	h.g.appKey = newAppKey(keyFile, slog.New(slog.DiscardHandler))
	site := httptest.NewServer(h.g.siteHandler("dossier"))
	defer site.Close()

	c := h.client()
	h.appLogin(t, c, "ana", []string{"hola", "dossier"}, "usuario")
	u, _ := url.Parse(site.URL)
	gu, _ := url.Parse(h.gw.URL)
	c.Jar.SetCookies(u, c.Jar.Cookies(gu))

	send := func(base, path string) {
		t.Helper()
		req, _ := http.NewRequest("GET", base+path, nil)
		req.Header.Set(proxykey.Header, "falsa")
		resp, err := c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
	}
	send(h.gw.URL, "/hola/x")
	if k, user := kb.got("/x"); k != key || user != "ana" {
		t.Fatalf("proxy: clave correcta %v, usuario %q", k == key, user)
	}
	send(site.URL, "/perfil")
	if k, user := kb.got("/perfil"); k != key || user != "ana" {
		t.Fatalf("puerto propio: clave correcta %v, usuario %q", k == key, user)
	}
	// Los ficheros públicos van sin usuario, pero tampoco con la clave falsa.
	send(h.gw.URL, "/hola/manifest.webmanifest")
	if k, user := kb.got("/manifest.webmanifest"); k != key || user != "" {
		t.Fatalf("público: clave correcta %v, usuario %q", k == key, user)
	}

	// Llamadas propias de la pasarela: avisos y /health.
	h.g.users.create("eva", "Eva", []string{"hola"}, "usuario")
	cfg := defaultAlerts()
	cfg.User = "eva"
	h.g.alertApp(context.Background(), cfg, "hola", func(n appNotice) string { return n.Text }, func(string, appNotice) {})
	if k, user := kb.got("/api/avisos"); k != key || user != "eva" {
		t.Fatalf("avisos: clave correcta %v, usuario %q", k == key, user)
	}
	h.g.appStatuses(context.Background())
	if k, _ := kb.got("/health"); k != key {
		t.Fatal("/health sin la clave")
	}
}

// Sin fichero de clave la pasarela no manda ninguna (tampoco la del
// cliente), y la recoge en cuanto el updater la crea.
func TestProxyKeyMissing(t *testing.T) {
	h := newHarness(t)
	kb, backend := newKeyBackend(t)
	h.g.apps = map[string]appSpec{"hola": {Name: "hola", Port: portOf(t, backend)}}
	keyFile := filepath.Join(t.TempDir(), proxykey.File)
	h.g.appKey = newAppKey(keyFile, slog.New(slog.DiscardHandler))
	c := h.client()
	h.appLogin(t, c, "ana", []string{"hola"}, "usuario")

	req, _ := http.NewRequest("GET", h.gw.URL+"/hola/a", nil)
	req.Header.Set(proxykey.Header, "falsa")
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if k, _ := kb.got("/a"); k != "" {
		t.Fatalf("sin clave llega %q", k)
	}

	if _, err := proxykey.Ensure(keyFile); err != nil {
		t.Fatal(err)
	}
	key, _ := proxykey.Load(keyFile)
	h.g.appKey.mu.Lock()
	h.g.appKey.next = h.g.appKey.next.Add(-appKeyRetry) // sin esperar al siguiente intento
	h.g.appKey.mu.Unlock()
	resp, err = c.Get(h.gw.URL + "/hola/b")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if k, _ := kb.got("/b"); k != key {
		t.Fatal("no recoge la clave nueva")
	}
}
