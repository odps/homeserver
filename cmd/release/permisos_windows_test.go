package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// La carpeta de claves y lo que se crea en ella solo lo puede leer esta cuenta.
func TestSoloEstaCuenta(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "claves")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := soloEstaCuenta(dir); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "x")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{dir, file} {
		out, err := exec.Command("icacls", p).Output()
		if err != nil {
			t.Fatal(err)
		}
		// Un permiso por línea, «CUENTA:(…)(F)».
		if n := strings.Count(string(out), ":("); n != 1 {
			t.Errorf("%s tiene %d permisos, esperaba uno:\n%s", p, n, out)
		}
	}
	if b, err := os.ReadFile(file); err != nil || string(b) != "x" {
		t.Fatal("no puedo leer lo mío", err)
	}
}
