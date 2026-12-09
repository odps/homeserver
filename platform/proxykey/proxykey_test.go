package proxykey

import (
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestEnsure(t *testing.T) {
	path := filepath.Join(t.TempDir(), File)
	created, err := Ensure(path)
	if err != nil || !created {
		t.Fatalf("crear: %v %v", created, err)
	}
	key, err := Load(path)
	if err != nil || len(key) != 64 {
		t.Fatalf("clave nueva no válida: %v", err)
	}
	if runtime.GOOS != "windows" {
		if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o600 {
			t.Fatalf("permisos %v", fi.Mode().Perm())
		}
	}

	// Una clave válida no se cambia nunca (la tienen las apps y la pasarela),
	// pero sí se le quitan permisos de más.
	os.Chmod(path, 0o644)
	created, err = Ensure(path)
	again, _ := Load(path)
	if err != nil || created || again != key {
		t.Fatalf("la pisa: %v %v", created, err)
	}
	if runtime.GOOS != "windows" {
		if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o600 {
			t.Fatalf("permisos sin corregir %v", fi.Mode().Perm())
		}
	}

	// Un fichero vacío o roto se rehace.
	os.WriteFile(path, []byte("corta\n"), 0o600)
	created, err = Ensure(path)
	fresh, lerr := Load(path)
	if err != nil || !created || lerr != nil || fresh == key {
		t.Fatalf("rehacer: %v %v %v", created, err, lerr)
	}
	if _, err := os.Stat(path + ".tmp"); err == nil {
		t.Fatal("queda el temporal")
	}
}

func TestEqual(t *testing.T) {
	k := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	for _, c := range []struct {
		got, want string
		ok        bool
	}{
		{k, k, true},
		{"", k, false},
		{k[:63] + "0", k, false},
		{k + "0", k, false},
		{"", "", false}, // sin clave esperada nunca vale
	} {
		if Equal(c.got, c.want) != c.ok {
			t.Errorf("Equal(%q, %q) != %v", c.got, c.want, c.ok)
		}
	}
}

func TestLoopback(t *testing.T) {
	for raw, want := range map[string]bool{
		"http://127.0.0.1:8105/interno/hoy": true,
		"http://localhost:8103":             true,
		"http://[::1]:8103/x":               true,
		"https://ejemplo.com/x":             false,
		"http://10.0.0.2:8105":              false,
		"http://127.0.0.1.ejemplo.com/":     false,
	} {
		u, _ := url.Parse(raw)
		if Loopback(u) != want {
			t.Errorf("Loopback(%s) != %v", raw, want)
		}
	}
}
