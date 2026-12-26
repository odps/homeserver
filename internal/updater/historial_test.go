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
	const total = 120 // pocos y largos: cada uno espera al disco
	detail := strings.Repeat("x", 1500)
	for i := range total {
		u.event("descartada", fmt.Sprint("v", i), "v0", detail)
	}
	var tags []string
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
			if err := json.Unmarshal([]byte(line), &e); err != nil {
				t.Fatalf("%v: %s", err, line)
			}
			tags = append(tags, e.Tag)
			decimales = decimales || e.Time.Nanosecond() > 0
		}
	}
	if size > 2*maxHistorial+2*len(detail) {
		t.Errorf("%d bytes, el tope son %d", size, 2*maxHistorial)
	}
	if !decimales {
		t.Error("horas sin decimales")
	}
	if len(tags) < 40 {
		t.Fatalf("solo quedan %d", len(tags))
	}
	for i, tag := range tags {
		if want := fmt.Sprint("v", total-len(tags)+i); tag != want {
			t.Fatalf("falta %s: hay %s", want, tag)
		}
	}
}

// Lo que un apagón deja a medias al final del historial no se lleva por delante lo siguiente.
func TestHistorialTrasApagon(t *testing.T) {
	for _, resto := range []string{"", "{\"time\":\"2026-", strings.Repeat("\x00", 120)} {
		u := newUpdater(config{SrvDir: t.TempDir()}, slog.New(slog.DiscardHandler))
		path := u.path("state", "deploys.jsonl")
		u.event("desplegada", "v1", "v0", "")
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, append(b, resto...), 0o600); err != nil {
			t.Fatal(err)
		}
		u.event("separada", "v2", "", "bb no responde")
		u.event("desplegada", "v2", "v1", "")
		b, err = os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for line := range strings.Lines(string(b)) {
			var e struct{ Event, Tag string }
			if json.Unmarshal([]byte(line), &e) == nil {
				got = append(got, e.Event+" "+e.Tag)
			}
		}
		if want := "desplegada v1|separada v2|desplegada v2"; strings.Join(got, "|") != want {
			t.Errorf("detrás de %q se lee %q", resto, got)
		}
	}
}
