package updater

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"
)

// El historial de despliegues no crece sin fin, conserva lo último y lleva la
// hora con decimales: la pasarela sabe por ella lo que ya ha avisado.
func TestHistorialConTope(t *testing.T) {
	u := newUpdater(config{SrvDir: t.TempDir()}, slog.New(slog.DiscardHandler))
	path := u.path("state", "deploys.jsonl")
	const total = 500
	detail := strings.Repeat("x", 300)
	for i := range total {
		u.event("descartada", fmt.Sprint("v", i), "v0", detail)
	}
	var tags []string
	var last time.Time
	size, decimales := 0, false
	for _, p := range []string{path + ".1", path} {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		size += len(b)
		for line := range strings.Lines(string(b)) {
			var e struct {
				Time time.Time
				Tag  string
			}
			if err := json.Unmarshal([]byte(line), &e); err != nil || e.Time.Before(last) {
				t.Fatalf("%v: %s", err, line)
			}
			last, tags = e.Time, append(tags, e.Tag)
			decimales = decimales || e.Time.Nanosecond() > 0
		}
	}
	if size > 2*maxHistorial+1024 {
		t.Errorf("%d bytes, el tope son %d", size, 2*maxHistorial)
	}
	if !decimales {
		t.Error("horas sin decimales")
	}
	if len(tags) < 100 {
		t.Fatalf("solo quedan %d", len(tags))
	}
	for i, tag := range tags {
		if want := fmt.Sprint("v", total-len(tags)+i); tag != want {
			t.Fatalf("falta %s: hay %s", want, tag)
		}
	}
}
