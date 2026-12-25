package app

import (
	"errors"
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
	// Desarrollo (HS_DEV=1 sin clave): se cree lo que llegue.
	if s := through(t, "", proxyDev, "/hola", ""); s.id.User != "ana" {
		t.Errorf("desarrollo: %+v", s)
	}
	if s := through(t, "", proxyDev, "", ""); !s.internal {
		t.Error("desarrollo: interna rechazada")
	}
	// Un modo sin poner (el valor cero) con la clave vacía no abre nada.
	var zero proxyMode
	if s := through(t, "", zero, "/hola", ""); s.id.User != "" || s.internal {
		t.Errorf("valor cero: %+v", s)
	}
}

func TestLoadProxyKey(t *testing.T) {
	log := slog.New(slog.DiscardHandler)
	t.Setenv(proxykey.EnvFile, "")
	// Sin la variable no se arranca, y solo HS_DEV=1 exacto lo permite.
	for _, dev := range []string{"", "0", "true"} {
		t.Setenv(envDev, dev)
		if key, mode, err := loadProxyKey(os.Getenv, log); !errors.Is(err, errNoProxyKey) || key != "" || mode == proxyDev {
			t.Fatalf("sin variable y HS_DEV=%q: %v %v", dev, mode, err)
		}
	}
	t.Setenv(envDev, "1")
	if key, mode, err := loadProxyKey(os.Getenv, log); key != "" || mode != proxyDev || err != nil {
		t.Fatalf("desarrollo: %v %v", mode, err)
	}
	// HS_DEV no debilita nada si la variable está: ni con la clave ni sin ella.
	path := filepath.Join(t.TempDir(), proxykey.File)
	t.Setenv(proxykey.EnvFile, path)
	if key, mode, err := loadProxyKey(os.Getenv, log); key != "" || mode != proxyBroken || err != nil {
		t.Fatalf("sin fichero: %v", mode)
	}
	os.WriteFile(path, []byte(testKey+"\n"), 0o600)
	if key, mode, err := loadProxyKey(os.Getenv, log); key != testKey || mode != proxyRequired || err != nil {
		t.Fatalf("con fichero: %v", mode)
	}
}

// Sin la clave, Serve falla antes de conectar con la base (la dirección de aquí
// no vale) y antes de escuchar: el updater ve /health caído y vuelve atrás.
func TestServeNeedsProxyKey(t *testing.T) {
	t.Setenv("DATABASE_URL", "esto no es una dirección")
	t.Setenv(proxykey.EnvFile, "")
	t.Setenv(envDev, "")
	a := App{Name: "x", Setup: func(*Env) error { t.Error("Setup sin clave"); return nil }}
	if err := Serve(t.Context(), a, os.Getenv, slog.New(slog.DiscardHandler)); !errors.Is(err, errNoProxyKey) {
		t.Fatalf("arranca sin clave: %v", err)
	}
	t.Setenv(envDev, "1")
	if err := Serve(t.Context(), a, os.Getenv, slog.New(slog.DiscardHandler)); err == nil || errors.Is(err, errNoProxyKey) {
		t.Fatalf("HS_DEV=1 debe pasar de la clave: %v", err)
	}
}

func TestSignInternal(t *testing.T) {
	old := proxyKey.Load()
	t.Cleanup(func() { proxyKey.Store(old) })
	sent := func(sign func(*http.Request), url string) string {
		req, _ := http.NewRequest("POST", url, nil)
		sign(req)
		return req.Header.Get(proxykey.Header)
	}
	const inside, outside = "http://127.0.0.1:8105/interno/hoy", "https://ejemplo.com/interno/hoy"
	other := "abcdef" + testKey[6:]
	proxyKey.Store(&other)
	for name, c := range map[string]struct {
		sign func(*http.Request)
		key  string
	}{"la de la app": {(&Env{proxyKey: testKey}).SignInternal, testKey}, "la del proceso": {SignInternal, other}} {
		if got := sent(c.sign, inside); got != c.key {
			t.Errorf("%s: %q", name, got)
		}
		if got := sent(c.sign, outside); got != "" { // nunca fuera del móvil
			t.Errorf("%s, hacia fuera: %q", name, got)
		}
	}
	proxyKey.Store(nil)
	if sent(SignInternal, inside) != "" || sent((&Env{}).SignInternal, inside) != "" {
		t.Error("sin clave no debe mandar nada")
	}
}
