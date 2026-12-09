package app

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"homeserver/platform/proxykey"
)

const testKey = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

// seen es lo que ve el handler de la app detrás de guard.
type seen struct {
	id       Identity
	internal bool
	key      string
}

func through(t *testing.T, key string, mode proxyMode, prefix, sent string) seen {
	t.Helper()
	var s seen
	h := guard(key, mode, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s = seen{id: User(r), internal: Internal(r), key: r.Header.Get(proxykey.Header)}
	}))
	r := httptest.NewRequest("GET", "/x", nil)
	r.RemoteAddr = "127.0.0.1:50000"
	r.Header.Set("X-Auth-User", "ana")
	r.Header.Set("X-Auth-Role", "admin")
	if prefix != "" {
		r.Header.Set("X-Forwarded-Prefix", prefix)
	}
	if sent != "" {
		r.Header.Set(proxykey.Header, sent)
	}
	h.ServeHTTP(httptest.NewRecorder(), r)
	return s
}

func TestGuard(t *testing.T) {
	// Con la clave buena: la identidad de la pasarela, y la clave no llega al
	// handler.
	s := through(t, testKey, proxyRequired, "/hola", testKey)
	if s.id.User != "ana" || !s.id.IsAdmin() || s.internal || s.key != "" {
		t.Fatalf("clave buena: %+v", s)
	}
	// Sin clave o con otra: anónima (cualquier app del móvil llega a 127.0.0.1).
	for name, sent := range map[string]string{"sin clave": "", "otra clave": testKey[:63] + "0", "corta": "x"} {
		s := through(t, testKey, proxyRequired, "/hola", sent)
		if s.id.User != "" || s.id.Role != "" || s.id.IsUser() || s.key != "" {
			t.Errorf("%s: %+v", name, s)
		}
	}
	// Llamadas entre apps (/interno/…): solo con la clave.
	if s := through(t, testKey, proxyRequired, "", testKey); !s.internal {
		t.Error("interna con clave rechazada")
	}
	if s := through(t, testKey, proxyRequired, "", ""); s.internal {
		t.Error("interna sin clave aceptada")
	}
	// Clave configurada pero ilegible: no se cree a nadie, ni con una clave.
	if s := through(t, "", proxyBroken, "/hola", testKey); s.id.User != "" || s.internal {
		t.Errorf("rota: %+v", s)
	}
	if s := through(t, "", proxyBroken, "", ""); s.internal {
		t.Error("rota: interna aceptada")
	}
	// Sin HS_PROXY_KEY_FILE (script anterior a la clave): como antes.
	if s := through(t, "", proxyLegacy, "/hola", ""); s.id.User != "ana" {
		t.Errorf("antiguo: %+v", s)
	}
	if s := through(t, "", proxyLegacy, "", ""); !s.internal {
		t.Error("antiguo: interna rechazada")
	}
}

func TestLoadProxyKey(t *testing.T) {
	log := slog.New(slog.DiscardHandler)
	t.Setenv(proxykey.EnvFile, "")
	if key, mode := loadProxyKey(log); key != "" || mode != proxyLegacy {
		t.Fatalf("sin variable: %v", mode)
	}
	path := filepath.Join(t.TempDir(), proxykey.File)
	t.Setenv(proxykey.EnvFile, path)
	if key, mode := loadProxyKey(log); key != "" || mode != proxyBroken {
		t.Fatalf("sin fichero: %v", mode)
	}
	os.WriteFile(path, []byte(testKey+"\n"), 0o600)
	if key, mode := loadProxyKey(log); key != testKey || mode != proxyRequired {
		t.Fatalf("con fichero: %v", mode)
	}
}

func TestSignInternal(t *testing.T) {
	old := proxyKey
	t.Cleanup(func() { proxyKey = old })
	proxyKey = testKey
	for raw, want := range map[string]string{
		"http://127.0.0.1:8105/interno/hoy": testKey,
		"https://ejemplo.com/interno/hoy":   "", // nunca fuera del móvil
	} {
		req, _ := http.NewRequest("POST", raw, nil)
		SignInternal(req)
		if req.Header.Get(proxykey.Header) != want {
			t.Errorf("%s: %q", raw, req.Header.Get(proxykey.Header))
		}
	}
	proxyKey = ""
	req, _ := http.NewRequest("POST", "http://127.0.0.1:8105/", nil)
	if SignInternal(req); req.Header.Get(proxykey.Header) != "" {
		t.Error("sin clave no debe mandar nada")
	}
}
