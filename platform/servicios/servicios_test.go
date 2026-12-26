package servicios

import (
	"os"
	"path/filepath"
	"testing"
)

func TestState(t *testing.T) {
	sv := t.TempDir()
	for app, down := range map[string]*string{"suelta": nil, "marcada": new(Mark), "apagada": new(""), "otra": new("homeserver-updater")} {
		os.MkdirAll(filepath.Join(sv, app), 0o755)
		if down != nil {
			os.WriteFile(filepath.Join(sv, app, "down"), []byte(*down), 0o644)
		}
	}
	for app, want := range map[string]Down{"suelta": Up, "marcada": Marked, "apagada": Off, "otra": Off, "no_esta": Up} {
		if got := State(sv, app); got != want {
			t.Errorf("%s: %v, quiero %v", app, got, want)
		}
	}
}

func TestOf(t *testing.T) {
	units := []Unit{{Name: "suite", Apps: []string{"a", "b", "c", "d"}}}
	for name, c := range map[string]struct {
		down map[string]string // app → contenido de su down
		want map[string]string // app → servicio
	}{
		"una app por proceso":          {want: map[string]string{"a": "a", "b": "b", "fuera": "fuera"}},
		"agrupada":                     {down: map[string]string{"b": Mark, "c": Mark, "d": Mark}, want: map[string]string{"a": "a", "b": "a", "d": "a", "fuera": "fuera"}},
		"la primera, apagada":          {down: map[string]string{"a": "", "c": Mark, "d": Mark}, want: map[string]string{"a": "", "b": "b", "c": "b"}},
		"todas marcadas":               {down: map[string]string{"a": Mark, "b": Mark, "c": Mark, "d": Mark}, want: map[string]string{"a": "", "b": ""}},
		"retirada, que no va en units": {down: map[string]string{"fuera": Mark}, want: map[string]string{"fuera": ""}},
	} {
		t.Run(name, func(t *testing.T) {
			sv := t.TempDir()
			for app, down := range c.down {
				os.MkdirAll(filepath.Join(sv, app), 0o755)
				os.WriteFile(filepath.Join(sv, app, "down"), []byte(down), 0o644)
			}
			for app, want := range c.want {
				if got := Of(sv, units, app); got != want {
					t.Errorf("%s corre en %q, quiero %q", app, got, want)
				}
			}
		})
	}
}
