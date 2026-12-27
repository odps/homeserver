package apptest

import (
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"homeserver/platform/app"
	"homeserver/platform/db"
	"homeserver/platform/dbtest"
	"homeserver/platform/seal"
)

// NewEnv es lo que recibe la app para montarse, en un test: su base de datos, ya migrada,
// una clave de un solo uso y un registro en el que buscar. No sirve para env.Go: lo que se
// repite se prueba con jobs.Loop.Pass.
func NewEnv(t *testing.T, a app.App) (*app.Env, *Log) {
	t.Helper()
	box, err := seal.Load("")
	if err != nil {
		t.Fatal(err)
	}
	var steps map[int]db.Step
	if a.Steps != nil {
		steps = a.Steps(box)
	}
	logs := &Log{}
	return &app.Env{
		Name: a.Name, Title: a.Title,
		DB:  dbtest.MigratedSteps(t, a.Migrations, steps),
		Mux: http.NewServeMux(),
		MCP: mcp.NewServer(&mcp.Implementation{Name: a.Name, Version: "test"}, nil),
		Log: slog.New(slog.NewTextHandler(logs, nil)),
		Box: box, DataDir: t.TempDir(),
	}, logs
}

// Serve pone en marcha la web de la app y da su dirección, para Do.
func Serve(t testing.TB, env *app.Env) string {
	srv := httptest.NewServer(env.Mux)
	t.Cleanup(srv.Close)
	return srv.URL
}

// See enseña la app en un navegador, como si delante estuviera la pasarela y hubiera
// entrado user, con lo que el test haya guardado. Solo si HS_VER dice dónde:
//
//	HS_VER=127.0.0.1:8899 go test ./apps/notas -run TestSee -timeout 0
//
// Hace falta porque a una app en marcha solo se llega con la clave de la pasarela.
func See(t testing.TB, prefix, user string, h http.Handler) {
	addr := os.Getenv("HS_VER")
	if addr == "" {
		t.Skip("sin HS_VER")
	}
	if host, _, err := net.SplitHostPort(addr); err != nil || !net.ParseIP(host).IsLoopback() {
		t.Fatal("HS_VER tiene que ser de este equipo: 127.0.0.1:8899")
	}
	mux := http.NewServeMux()
	mux.Handle("/", http.RedirectHandler(prefix+"/", http.StatusSeeOther))
	mux.HandleFunc(prefix+"/", func(rw http.ResponseWriter, r *http.Request) {
		r.Header.Set("X-Auth-User", strings.ToLower(user))
		r.Header.Set("X-Auth-Name", url.QueryEscape(user))
		r.Header.Set("X-Forwarded-Prefix", prefix)
		http.StripPrefix(prefix, h).ServeHTTP(&behindGateway{rw, prefix}, r)
	})
	os.Stdout.WriteString("http://" + addr + prefix + "/\n") // t.Log no sale hasta el final
	t.Fatal(http.ListenAndServe(addr, mux))
}

// behindGateway pone el prefijo en las redirecciones, como el proxy de la pasarela.
type behindGateway struct {
	http.ResponseWriter
	prefix string
}

func (w *behindGateway) WriteHeader(status int) {
	if to := w.Header().Get("Location"); strings.HasPrefix(to, "/") {
		w.Header().Set("Location", w.prefix+to)
	}
	w.ResponseWriter.WriteHeader(status)
}

// Unwrap deja que lo que va llegando poco a poco (SSE) salga al momento.
func (w *behindGateway) Unwrap() http.ResponseWriter { return w.ResponseWriter }
