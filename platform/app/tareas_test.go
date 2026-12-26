package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"homeserver/platform/seal"
)

func testTasks(t *testing.T) (*tasks, *logBuffer) {
	var buf logBuffer
	ts := newTasks(slog.New(slog.NewTextHandler(&buf, nil)))
	ts.retry, ts.retryMax, ts.settled = 20*time.Millisecond, 40*time.Millisecond, time.Hour
	t.Cleanup(func() { ts.stop(5 * time.Second) })
	return ts, &buf
}

func wait(t *testing.T, what string, c <-chan struct{}) {
	t.Helper()
	select {
	case <-c:
	case <-time.After(5 * time.Second):
		t.Fatal(what)
	}
}

// Un bucle que entra en pánico se arranca otra vez, y mientras tanto /health lo dice:
// si no, el updater daría por buena una versión con las tareas rotas.
func TestGoRestartsAfterPanic(t *testing.T) {
	ts, buf := testTasks(t)
	env := &Env{tasks: ts}
	health := func() (int, string) {
		rec := httptest.NewRecorder()
		health("x", func(context.Context) error { return nil }, ts.ok, nil, time.Now, ts.log)(rec, httptest.NewRequest("GET", "/health", nil))
		return rec.Code, rec.Body.String()
	}
	if code, body := health(); code != http.StatusOK {
		t.Fatal(code, body)
	}
	runs, again, finish := 0, make(chan struct{}), make(chan struct{})
	env.Go("bucle", func(context.Context) {
		if runs++; runs < 3 {
			panic("dato privado")
		}
		close(again)
		<-finish
	})
	wait(t, "no se arranca otra vez", again)
	if code, body := health(); code != http.StatusServiceUnavailable || !strings.Contains(body, "tarea de fondo") {
		t.Fatalf("con la tarea fallando: %d %s", code, body)
	}
	log := buf.String()
	if strings.Count(log, "pánico en una tarea") != 2 || !strings.Contains(log, "tarea=bucle") || !strings.Contains(log, "TestGoRestartsAfterPanic") {
		t.Errorf("log: %s", log)
	}
	if strings.Contains(log, "dato privado") {
		t.Errorf("el log lleva el valor del pánico: %s", log)
	}
	// Si aguanta, se da por buena.
	ts.mu.Lock()
	ts.failing["bucle"] = time.Now().Add(-time.Second)
	ts.mu.Unlock()
	if code, _ := health(); code != http.StatusOK {
		t.Error("sigue dándose por mala")
	}
	close(finish)
	ts.wg.Wait() // vuelve por su pie: no se arranca otra vez
	if runs != 3 || len(ts.failing) != 0 {
		t.Errorf("%d veces, fallando %v", runs, ts.failing)
	}
}

func TestOnceDoesNotRepeat(t *testing.T) {
	ts, buf := testTasks(t)
	runs := 0
	(&Env{tasks: ts}).Once("suelto", func(context.Context) { runs++; panic("x") })
	ts.wg.Wait()
	if runs != 1 || !strings.Contains(buf.String(), "tarea=suelto") || !ts.ok() {
		t.Errorf("%d veces, bien %v: %s", runs, ts.ok(), buf.String())
	}
}

func TestStopTasks(t *testing.T) {
	ts, _ := testTasks(t)
	env, ended := &Env{tasks: ts}, make(chan struct{})
	env.Go("bucle", func(ctx context.Context) {
		<-ctx.Done()
		time.Sleep(20 * time.Millisecond) // recoge
		close(ended)
	})
	ts.stop(5 * time.Second)
	select {
	case <-ended:
	default:
		t.Fatal("stop no espera a que acabe")
	}
	env.Go("tarde", func(context.Context) { t.Error("arranca después de parar") })
	env.Once("tarde", func(context.Context) { t.Error("arranca después de parar") })
	ts.wg.Wait()

	// La que no hace caso no impide salir, y la que espera para arrancar otra vez, tampoco.
	ts, buf := testTasks(t)
	ts.retry = time.Hour
	env = &Env{tasks: ts}
	stuck := make(chan struct{})
	env.Go("rota", func(context.Context) { panic("x") })
	buf.waitFor(t, "se arranca otra vez")
	start := time.Now()
	ts.stop(5 * time.Second)
	if d := time.Since(start); d > 3*time.Second {
		t.Errorf("espera a la rota %v", d)
	}
	ts, _ = testTasks(t)
	(&Env{tasks: ts}).Go("sorda", func(context.Context) { <-stuck })
	start = time.Now()
	ts.stop(50 * time.Millisecond)
	if d := time.Since(start); d > 3*time.Second {
		t.Errorf("espera a la sorda %v", d)
	}
	close(stuck)
}

func TestEnvConfig(t *testing.T) {
	env := &Env{conf: func(k string) string { return map[string]string{"A": "a"}[k] }}
	t.Setenv("B", "del proceso")
	if a, b := env.Config("A", "x"), env.Config("B", "x"); a != "a" || b != "x" {
		t.Fatalf("%q %q", a, b)
	}
}

// serveTest ejecuta a con Serve en un schema propio y sin tocar el entorno del
// proceso. stop la para y da lo que ha devuelto.
func serveTest(t *testing.T, a App, conf map[string]string) (stop func() error) {
	t.Helper()
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("sin TEST_DATABASE_URL")
	}
	admin, err := Connect(context.Background(), dsn, "public")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(admin.Close)
	a.Name = fmt.Sprintf("test_app_%d", time.Now().UnixNano())
	if _, err := admin.Exec(context.Background(), "CREATE SCHEMA "+a.Name); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { admin.Exec(context.Background(), "DROP SCHEMA "+a.Name+" CASCADE") })
	all := map[string]string{"DATABASE_URL": dsn, envDev: "1", "ADDR": "127.0.0.1:0"}
	for k, v := range conf {
		all[k] = v
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Serve(ctx, a, func(k string) string { return all[k] }, slog.New(slog.DiscardHandler)) }()
	stop = func() error {
		cancel()
		select {
		case err := <-done:
			done <- err // por si se llama otra vez
			return err
		case <-time.After(10 * time.Second):
			return errors.New("no termina")
		}
	}
	t.Cleanup(func() { stop() })
	return stop
}

// Al parar, lo que una tarea está guardando se guarda: su contexto no se cancela
// hasta que suelta la base. Y Serve la espera.
func TestServeStopKeepsWriteInFlight(t *testing.T) {
	writing, ended := make(chan struct{}), make(chan struct{})
	var werr error
	check, err := Connect(context.Background(), os.Getenv("TEST_DATABASE_URL"), "public")
	if err != nil {
		t.Fatal(err)
	}
	defer check.Close()
	var schema string
	stop := serveTest(t, App{Setup: func(e *Env) error {
		if err := e.DB.QueryRow(t.Context(), "SELECT current_schema()").Scan(&schema); err != nil {
			return err
		}
		if _, err := e.DB.Exec(t.Context(), "CREATE TABLE escrito (n int)"); err != nil {
			return err
		}
		e.Go("escribe", func(ctx context.Context) {
			defer close(ended)
			close(writing)
			_, werr = e.DB.Exec(ctx, "INSERT INTO escrito SELECT 1 FROM pg_sleep(0.15)")
			<-ctx.Done()
		})
		return nil
	}}, nil)
	wait(t, "la tarea no arranca", writing)
	time.Sleep(50 * time.Millisecond) // que la consulta esté en el servidor
	if err := stop(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-ended:
	default:
		t.Fatal("Serve vuelve sin esperar a la tarea")
	}
	var n int
	if err := check.QueryRow(context.Background(), "SELECT count(*) FROM "+schema+".escrito").Scan(&n); werr != nil || err != nil || n != 1 {
		t.Fatalf("lo que estaba a medias no se ha guardado: %d filas, %v, %v", n, werr, err)
	}
}

// La clave de los datos va en el DATA_DIR que se le da, aunque el Spec no lo diga. Con
// Keys.Dir vacío, OpenKeys daría una clave que se pierde al salir, y con ella los datos.
func TestServeKeysInDataDir(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "datos")
	ready := make(chan struct{})
	stop := serveTest(t, App{Keys: &Keys{}, Setup: func(e *Env) error {
		if e.DataDir != dir || e.Box == nil {
			t.Errorf("DataDir %q, clave %v", e.DataDir, e.Box != nil)
		}
		close(ready)
		return nil
	}}, map[string]string{"DATA_DIR": dir})
	wait(t, "no arranca", ready)
	if err := stop(); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(dir, seal.KeyFile)); err != nil || len(b) != 32 {
		t.Fatalf("clave: %d bytes, %v", len(b), err)
	}
}
