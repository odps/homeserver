package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// runit mata a los 7 s: entre todo hay que acabar antes, con algo de margen.
func TestStopFitsBeforeKill(t *testing.T) {
	if total := drainTime + poolClose; total > 6500*time.Millisecond {
		t.Fatalf("parar puede tardar %v", total)
	}
}

// listen arranca el servidor común con una ruta que espera a release (o a que se
// corte la petición) y avisa al entrar y al salir.
func listen(t *testing.T, release <-chan struct{}) (srv *http.Server, url string, in chan struct{}, out chan error) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	in, out = make(chan struct{}, 1), make(chan error, 1)
	srv = newServer("", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		in <- struct{}{}
		select {
		case <-release:
			io.WriteString(w, "entera")
		case <-r.Context().Done():
		}
		out <- r.Context().Err()
	}))
	srv.ErrorLog = slog.NewLogLogger(slog.DiscardHandler, slog.LevelError)
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	return srv, "http://" + ln.Addr().String(), in, out
}

func TestDrain(t *testing.T) {
	type answer struct {
		body string
		err  error
	}
	get := func(url string) chan answer {
		c := make(chan answer, 1)
		go func() {
			resp, err := http.Get(url)
			if err != nil {
				c <- answer{err: err}
				return
			}
			defer resp.Body.Close()
			b, err := io.ReadAll(resp.Body)
			c <- answer{string(b), err}
		}()
		return c
	}

	// La que acaba a tiempo llega entera.
	release := make(chan struct{})
	srv, url, in, _ := listen(t, release)
	got := get(url)
	<-in
	time.AfterFunc(100*time.Millisecond, func() { close(release) })
	if err := drain(srv, 5*time.Second); err != nil {
		t.Fatal(err)
	}
	if a := <-got; a.err != nil || a.body != "entera" {
		t.Fatalf("la petición a medias: %+v", a)
	}

	// La que no, se corta, y su contexto también.
	srv, url, in, out := listen(t, nil)
	got = get(url)
	<-in
	start := time.Now()
	if err := drain(srv, 100*time.Millisecond); err == nil {
		t.Fatal("no dice que ha cortado una petición")
	}
	if d := time.Since(start); d > 3*time.Second {
		t.Fatalf("ha tardado %v", d)
	}
	select {
	case err := <-out:
		if err == nil {
			t.Fatal("la petición no se ha cancelado")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("la petición sigue después de parar")
	}
	if a := <-got; a.err == nil {
		t.Fatalf("la cortada parece completa: %+v", a)
	}
}

// run sale a tiempo aunque una tarea de fondo tenga una conexión en uso: no espera
// a que la devuelva (closePool, y no pool.Close).
func TestRunDoesNotWaitForJobs(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("sin TEST_DATABASE_URL")
	}
	t.Setenv("DATABASE_URL", dsn)
	t.Setenv("HS_PROXY_KEY_FILE", "")
	t.Setenv(envDev, "1")
	old := proxyKey
	defer func() { proxyKey = old }()

	ctx := context.Background()
	admin, err := Connect(ctx, dsn, "public")
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	schema := fmt.Sprintf("test_parada_%d", time.Now().UnixNano())
	if _, err := admin.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	defer admin.Exec(ctx, "DROP SCHEMA "+schema+" CASCADE")

	var job *pgxpool.Conn
	fin := errors.New("fin")
	done := make(chan error, 1)
	start := time.Now()
	go func() {
		done <- run(App{Name: schema, Setup: func(e *Env) (err error) {
			if job, err = e.DB.Acquire(ctx); err != nil {
				return err
			}
			return fin
		}}, slog.New(slog.DiscardHandler))
	}()
	select {
	case err := <-done:
		if !errors.Is(err, fin) {
			t.Fatal(err)
		}
		t.Logf("ha salido en %v", time.Since(start))
		job.Release()
	case <-time.After(10 * time.Second):
		t.Fatal("run espera a la conexión de la tarea")
	}
}

// Una tarea de fondo con una conexión en uso no impide salir a tiempo.
func TestClosePoolDoesNotWaitForJobs(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("sin TEST_DATABASE_URL")
	}
	pool, err := Connect(context.Background(), dsn, "app_de_prueba")
	if err != nil {
		t.Fatal(err)
	}
	conn, err := pool.Acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	start := time.Now()
	closePool(pool.Close, 100*time.Millisecond)
	if d := time.Since(start); d < 50*time.Millisecond || d > 3*time.Second {
		t.Fatalf("ha tardado %v", d)
	}
	// Lo que la tarea tiene a medias sigue valiendo hasta que sale el proceso.
	if _, err := conn.Exec(context.Background(), "SELECT 1"); err != nil {
		t.Fatalf("la tarea se ha quedado sin conexión: %v", err)
	}
	conn.Release()
	closePool(pool.Close, 5*time.Second) // y ya libre, se cierra
}
