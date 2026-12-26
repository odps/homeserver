package app_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"homeserver/platform/app"
	"homeserver/platform/dbtest"
)

// syncBuffer guarda el log mientras la unidad sigue escribiendo.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func freeAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().String()
}

// unit prepara las apps de una unidad y la arranca.
type unit struct {
	dir     string
	members []app.Member
	log     syncBuffer
	stop    context.CancelFunc
	code    chan int
}

// add mete en la unidad una app que se monta con setup.
func (u *unit) add(t *testing.T, name, dsn string, setup func(*app.Env) error) *app.Member {
	t.Helper()
	if u.dir == "" {
		u.dir = t.TempDir()
	}
	m := app.Member{Name: name, Addr: freeAddr(t), EnvFile: filepath.Join(u.dir, name+".env"), DataDir: filepath.Join(u.dir, name),
		New: func() app.App { return app.App{Name: name, Title: name, Setup: setup} }}
	u.putEnv(t, name, "DATABASE_URL='"+dsn+"'\n")
	u.members = append(u.members, m)
	return &u.members[len(u.members)-1]
}

func (u *unit) putEnv(t *testing.T, name, text string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(u.dir, name+".env"), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func (u *unit) start(t *testing.T, limit time.Duration) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	u.stop, u.code = cancel, make(chan int, 1)
	process := func(k string) string { return map[string]string{"HS_DEV": "1", "DATABASE_URL": "la del proceso"}[k] }
	go func() {
		u.code <- app.ServeUnit(ctx, u.members, process, slog.New(slog.NewTextHandler(&u.log, nil)), limit)
	}()
	t.Cleanup(func() {
		cancel()
		if t.Failed() {
			t.Logf("log:\n%s", u.log.String())
		}
	})
}

// health es lo que dice la app, o 0 si no responde.
func health(addr string) (int, map[string]string) {
	c := http.Client{Timeout: 5 * time.Second}
	resp, err := c.Get("http://" + addr + "/health")
	if err != nil {
		return 0, nil
	}
	defer resp.Body.Close()
	var h map[string]string
	json.NewDecoder(resp.Body).Decode(&h)
	return resp.StatusCode, h
}

func waitHealth(t *testing.T, m app.Member, want int) {
	t.Helper()
	for end := time.Now().Add(30 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		code, h := health(m.Addr)
		if code == want && (code == 0 || h["app"] == m.Name) {
			return
		}
		if time.Now().After(end) {
			t.Fatalf("%s: %d %v, quiero %d", m.Name, code, h, want)
		}
	}
}

// Lo que le pase a una app de la unidad no lo notan las demás, y cada una vuelve sola en
// cuanto se arregla lo suyo.
func TestUnitIsolatesFailures(t *testing.T) {
	names := []string{"buena", "error", "panico", "ocupada", "ilegible", "bucle", "otra"}
	dsn := dbtest.Database(t, names...)
	var u unit
	var fixed atomic.Bool
	var setups atomic.Int32
	sound := func(e *app.Env) error {
		setups.Add(1)
		e.Mux.HandleFunc("GET /dos-veces", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204); w.WriteHeader(204) })
		return nil
	}
	u.add(t, "buena", dsn, sound)
	u.add(t, "error", dsn, func(*app.Env) error {
		if !fixed.Load() {
			return errors.New("le falta algo")
		}
		return nil
	})
	u.add(t, "panico", dsn, func(e *app.Env) error {
		e.Go("de fondo", func(ctx context.Context) { <-ctx.Done() })
		if !fixed.Load() {
			panic("canario")
		}
		return nil
	})
	u.add(t, "ocupada", dsn, func(*app.Env) error { return nil })
	u.add(t, "ilegible", dsn, func(*app.Env) error { return nil })
	u.putEnv(t, "ilegible", `DATABASE_URL="canario $x"`)
	u.add(t, "bucle", dsn, func(e *app.Env) error {
		e.Go("se cae", func(context.Context) { panic("canario") })
		return nil
	})
	u.members = append(u.members, app.Member{Name: "futura", Addr: freeAddr(t)}) // este binario no la conoce
	u.add(t, "otra", dsn, sound)
	by := map[string]app.Member{}
	for _, m := range u.members {
		by[m.Name] = m
	}
	busy, err := net.Listen("tcp", by["ocupada"].Addr)
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()

	u.start(t, app.UnitStop)
	for _, name := range []string{"buena", "otra"} {
		waitHealth(t, by[name], http.StatusOK)
	}
	if resp, err := http.Get("http://" + by["otra"].Addr + "/dos-veces"); err != nil { // se queja net/http, no la app
		t.Error(err)
	} else {
		resp.Body.Close()
	}
	waitHealth(t, by["bucle"], http.StatusServiceUnavailable) // vive, pero dice que no está bien
	time.Sleep(3500 * time.Millisecond)                       // dos o tres intentos de las que fallan
	for _, name := range []string{"error", "panico", "ilegible", "futura"} {
		if code, _ := health(by[name].Addr); code != 0 {
			t.Errorf("%s responde %d sin estar montada", name, code)
		}
	}
	for _, name := range []string{"buena", "otra"} {
		waitHealth(t, by[name], http.StatusOK)
	}

	fixed.Store(true)
	busy.Close()
	u.putEnv(t, "ilegible", "DATABASE_URL='"+dsn+"'\n")
	for _, name := range []string{"error", "panico", "ocupada", "ilegible"} {
		waitHealth(t, by[name], http.StatusOK)
	}
	if n := setups.Load(); n != 2 {
		t.Errorf("las dos sanas se han montado %d veces", n)
	}
	u.stop()
	if code := <-u.code; code != 0 {
		t.Errorf("al parar sale con %d", code)
	}
	log := u.log.String()
	if strings.Contains(log, "canario") {
		t.Error("el log lleva el valor de un pánico o de la configuración")
	}
	for line := range strings.Lines(log) {
		if !strings.Contains(line, " app=") {
			t.Errorf("sin app=: %s", line)
		}
	}
	for _, want := range []string{"app=futura", "app=ilegible", "línea 1", "le falta algo", "app=ocupada", "superfluous"} {
		if !strings.Contains(log, want) {
			t.Errorf("falta %q en el log", want)
		}
	}
}

// Una segunda copia de la app no consigue el puerto, y no llega a tocar la base: ni migra
// ni repite tareas mientras la primera siga.
func TestSecondCopyLeavesDatabaseAlone(t *testing.T) {
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	db, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var asked atomic.Int32
	go func() {
		for {
			c, err := db.Accept()
			if err != nil {
				return
			}
			asked.Add(1)
			c.Close()
		}
	}()
	addr := busy.Addr().String()
	conf := func(k string) string {
		return map[string]string{"HS_DEV": "1", "ADDR": addr, "DATABASE_URL": "postgres://x@" + db.Addr().String() + "/x?sslmode=disable"}[k]
	}
	a := app.App{Name: "x", Setup: func(*app.Env) error { return errors.New("montada") }}
	if err := app.Serve(t.Context(), a, conf, slog.New(slog.DiscardHandler)); err == nil || asked.Load() != 0 {
		t.Errorf("con el puerto ocupado: %v, %d conexiones a la base", err, asked.Load())
	}
	// Y si falla después, lo suelta para el siguiente intento.
	addr = freeAddr(t)
	for range 2 {
		if err := app.Serve(t.Context(), a, conf, slog.New(slog.DiscardHandler)); err == nil || asked.Load() == 0 {
			t.Fatalf("con el puerto libre: %v", err)
		}
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		t.Fatalf("no suelta el puerto: %v", err)
	}
	ln.Close()
}

// Al parar, todas acaban lo que tienen a medias a la vez, y dentro de lo que da runit
// aunque en cada una haya algo que no acaba nunca.
func TestUnitStopsTogether(t *testing.T) {
	names := []string{"una", "dos", "tres"}
	dsn := dbtest.Database(t, names...)
	var u unit
	in := make(chan struct{}, 2*len(names))
	forever := make(chan struct{})
	defer close(forever)
	for _, name := range names {
		u.add(t, name, dsn, func(e *app.Env) error {
			e.Mux.HandleFunc("GET /corta", func(w http.ResponseWriter, _ *http.Request) {
				in <- struct{}{}
				time.Sleep(time.Second)
				io.WriteString(w, "entera")
			})
			e.Mux.HandleFunc("GET /sorda", func(http.ResponseWriter, *http.Request) { in <- struct{}{}; <-forever })
			return nil
		})
	}
	u.start(t, app.UnitStop)
	short := make(chan string, len(names))
	for _, m := range u.members {
		waitHealth(t, m, http.StatusOK)
		go http.Get("http://" + m.Addr + "/sorda")
		go func() {
			resp, err := http.Get("http://" + m.Addr + "/corta")
			if err != nil {
				short <- err.Error()
				return
			}
			defer resp.Body.Close()
			b, _ := io.ReadAll(resp.Body)
			short <- string(b)
		}()
	}
	for range cap(in) {
		<-in
	}
	start := time.Now()
	u.stop()
	select {
	case <-u.code:
		t.Logf("ha parado en %v", time.Since(start))
	case <-time.After(7 * time.Second):
		t.Fatal("runit la habría matado")
	}
	for range names {
		if got := <-short; got != "entera" {
			t.Errorf("una petición a medias: %q", got)
		}
	}
}

// Si una no para, el proceso sale igual, y lo dice.
func TestUnitStopLimit(t *testing.T) {
	dsn := dbtest.Database(t, "atascada")
	var u unit
	in, forever := make(chan struct{}), make(chan struct{})
	u.add(t, "atascada", dsn, func(*app.Env) error { close(in); <-forever; return errors.New("tarde") })
	u.start(t, 200*time.Millisecond)
	<-in
	u.stop()
	select {
	case code := <-u.code:
		if code == 0 {
			t.Error("sale como si hubiera ido bien")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("espera a la atascada")
	}
	close(forever)
	time.Sleep(100 * time.Millisecond) // que suelte la base antes de borrarla
}
