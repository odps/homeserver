package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"homeserver/platform/identidad"
	"homeserver/platform/proxykey"
)

// Por dónde ha entrado la persona sale solo de la firma: una app se fía de ello para no
// enseñarle algo a un token. La cabecera que llegue se borra, también en desarrollo.
func TestVia(t *testing.T) {
	g := newFakeGateway(t)
	ver := func(d *door, h http.Header) (via string) {
		via = "(no ha llegado)"
		r := httptest.NewRequest("GET", "/x", nil)
		for k, v := range h {
			r.Header[k] = v
		}
		d.guard(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { via = User(r).Via })).ServeHTTP(httptest.NewRecorder(), r)
		return via
	}
	token := ana
	token.Via = "token"
	for _, c := range []struct {
		name string
		door *door
		h    http.Header
		want string
	}{
		{"sesión", testDoor(proxyRequired, testKey, g.url), headers(identidad.Header, g.sign(ana, time.Now())), "web"},
		{"token que dice ser sesión", testDoor(proxyRequired, testKey, g.url), headers(identidad.Header, g.sign(token, time.Now()), "X-Auth-Via", "web"), "token"},
		{"desarrollo", testDoor(proxyDev, "", g.url), headers("X-Auth-User", "eva", "X-Auth-Via", "web"), ""},
		{"solo la clave", testDoor(proxyRequired, testKey, closedURL()), headers("X-Auth-User", "eva", proxykey.Header, testKey, "X-Auth-Via", "web"), ""},
	} {
		if got := ver(c.door, c.h); got != c.want {
			t.Errorf("%s: %q, quiero %q", c.name, got, c.want)
		}
	}
}

// Parando se cierra en cuanto se pide parar, antes de esperar a las peticiones abiertas: un
// stream que lo mira no agota el plazo.
func TestParando(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("sin TEST_DATABASE_URL")
	}
	t.Setenv("DATABASE_URL", dsn)
	t.Setenv("HS_PROXY_KEY_FILE", "")
	t.Setenv(envDev, "1")
	ctx, parar := context.WithCancel(t.Context())
	admin, err := Connect(t.Context(), dsn, "public")
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	schema := fmt.Sprintf("test_parando_%d", time.Now().UnixNano())
	if _, err := admin.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	defer admin.Exec(context.Background(), "DROP SCHEMA "+schema+" CASCADE")
	fin := errors.New("fin")
	done := make(chan error, 1)
	go func() {
		done <- Serve(ctx, App{Name: schema, Setup: func(e *Env) error {
			select {
			case <-e.Parando():
				t.Error("cerrado antes de parar")
			default:
			}
			parar()
			select {
			case <-e.Parando():
			case <-time.After(5 * time.Second):
				t.Error("no se cierra al parar")
			}
			return fin
		}}, os.Getenv, slog.New(slog.DiscardHandler))
	}()
	select {
	case err := <-done:
		if !errors.Is(err, fin) {
			t.Fatal(err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("no sale")
	}
	if (&Env{}).Parando() != nil {
		t.Error("sin Serve no se cierra nunca")
	}
}
