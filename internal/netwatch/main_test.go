package netwatch

import (
	"bufio"
	"context"
	"encoding/json"
	"go/parser"
	"go/token"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fake simula la red: up indica si responde la puerta de enlace.
type fake struct {
	up      bool
	toggles int
}

func newTestWatcher(t *testing.T, f *fake) *watcher {
	w := &watcher{
		events:   filepath.Join(t.TempDir(), "events.jsonl"),
		failsMax: 4,
		log:      slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	w.reach = func(context.Context) bool { return f.up }
	w.toggle = func(context.Context) error { f.toggles++; return nil }
	return w
}

func TestTogglesAfterFailsWithBackoff(t *testing.T) {
	f := &fake{}
	w := newTestWatcher(t, f)
	ctx := context.Background()
	start := time.Date(2026, 10, 31, 12, 0, 0, 0, time.UTC)
	at := func(d time.Duration) { w.check(ctx, start.Add(d)) }

	// 3 fallos: aún no actúa; al 4.º reinicia la wifi.
	for i := range 3 {
		at(time.Duration(i) * 30 * time.Second)
	}
	if f.toggles != 0 {
		t.Fatalf("reinicios tras 3 fallos = %d, quiero 0", f.toggles)
	}
	at(90 * time.Second)
	if f.toggles != 1 {
		t.Fatalf("reinicios tras 4 fallos = %d, quiero 1", f.toggles)
	}

	// Sigue sin red: espera 5 min antes del segundo y 10 min antes del tercero.
	at(90*time.Second + 4*time.Minute)
	if f.toggles != 1 {
		t.Fatal("reinició antes de los 5 min")
	}
	at(90*time.Second + 5*time.Minute)
	if f.toggles != 2 {
		t.Fatalf("reinicios = %d, quiero 2", f.toggles)
	}
	at(90*time.Second + 14*time.Minute)
	if f.toggles != 2 {
		t.Fatal("reinició antes de los 10 min")
	}
	at(90*time.Second + 15*time.Minute)
	if f.toggles != 3 {
		t.Fatalf("reinicios = %d, quiero 3", f.toggles)
	}

	// Vuelve la red: se reinicia el contador y queda constancia.
	f.up = true
	at(20 * time.Minute)
	if w.fails != 0 || w.backoff != 0 || !w.downAt.IsZero() {
		t.Fatalf("estado tras recuperar: fails=%d backoff=%v downAt=%v", w.fails, w.backoff, w.downAt)
	}
	got := events(t, w.events)
	if len(got) != 4 || got[3] != "recuperada" {
		t.Fatalf("eventos = %v, quiero 3 reinicios y recuperada", got)
	}
}

func TestBackoffCaps(t *testing.T) {
	w := newTestWatcher(t, &fake{})
	w.failsMax = 1
	start := time.Now()
	for i := range 10 {
		w.check(context.Background(), start.Add(time.Duration(i)*time.Hour))
	}
	if w.backoff != maxBackoff {
		t.Fatalf("backoff = %v, quiero %v", w.backoff, maxBackoff)
	}
}

func events(t *testing.T, path string) []string {
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var out []string
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		var e struct{ Event string }
		json.Unmarshal(sc.Bytes(), &e)
		out = append(out, e.Event)
	}
	return out
}

// El fichero de eventos no crece sin fin y conserva lo último.
func TestEventosConTope(t *testing.T) {
	w := newTestWatcher(t, &fake{})
	start := time.Now()
	for i := range 3000 {
		w.event(start.Add(time.Duration(i)*time.Millisecond), "wifi_reiniciada", map[string]any{"n": i})
	}
	w.event(start.Add(time.Hour), "recuperada", nil)
	total := int64(0)
	for _, p := range []string{w.events, w.events + ".1"} {
		st, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		total += st.Size()
	}
	if total > 2*maxHistorial+1024 {
		t.Fatalf("%d bytes, el tope son %d", total, 2*maxHistorial)
	}
	all := append(events(t, w.events+".1"), events(t, w.events)...)
	if len(all) < 500 || all[len(all)-1] != "recuperada" {
		t.Fatalf("quedan %d eventos, el último %q", len(all), all[len(all)-1])
	}
}

// Dos eventos del mismo segundo se distinguen por la hora: la pasarela sabe por
// ella cuáles ha avisado ya.
func TestHoraConDecimales(t *testing.T) {
	w := newTestWatcher(t, &fake{})
	now := time.Date(2026, 11, 1, 12, 0, 0, 100_000_000, time.UTC)
	w.event(now, "wifi_reiniciada", nil)
	w.event(now.Add(300*time.Millisecond), "recuperada", nil)
	b, err := os.ReadFile(w.events)
	if err != nil {
		t.Fatal(err)
	}
	var last time.Time
	for line := range strings.Lines(string(b)) {
		var e struct{ Time time.Time }
		if json.Unmarshal([]byte(line), &e); !e.Time.After(last) {
			t.Fatalf("hora sin decimales:\n%s", b)
		}
		last = e.Time
	}
}

// Va en hs, que cambia en cada despliegue, pero el updater solo lo reinicia si cambia su
// código. Mientras no use nada más del repositorio, su código es solo este paquete.
func TestNoDependeDelResto(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil || len(files) == 0 {
		t.Fatal(files, err)
	}
	for _, name := range files {
		f, err := parser.ParseFile(token.NewFileSet(), name, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, i := range f.Imports {
			if strings.Contains(strings.Split(i.Path.Value, "/")[0], ".") || strings.HasPrefix(i.Path.Value, `"homeserver/`) {
				t.Errorf("%s importa %s: se reiniciaría cada vez que eso cambie", name, i.Path.Value)
			}
		}
	}
}

func TestConfiguracionNoValida(t *testing.T) {
	for _, kv := range [][2]string{{"INTERVAL", "mucho"}, {"FAILS", "0"}, {"FAILS", "x"}} {
		t.Run(kv[0]+"="+kv[1], func(t *testing.T) {
			t.Setenv(kv[0], kv[1])
			if code := Main(nil); code != 1 {
				t.Errorf("sale con %d", code)
			}
		})
	}
}
