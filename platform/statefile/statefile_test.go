package statefile

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"testing"
	"time"
)

func names(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		out = append(out, e.Name())
	}
	return out
}

func TestWrite(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "nueva", "dentro")
	path := filepath.Join(dir, "estado.json")
	for _, want := range []string{"uno", "dos, más largo", ""} {
		if err := Write(path, []byte(want)); err != nil {
			t.Fatal(err)
		}
		if b, err := os.ReadFile(path); err != nil || string(b) != want {
			t.Fatalf("%q %v, quiero %q", b, err, want)
		}
	}
	if n := names(t, dir); !slices.Equal(n, []string{"estado.json"}) {
		t.Errorf("deja %v", n)
	}
	if runtime.GOOS == "windows" {
		return // no tiene estos permisos
	}
	os.Chmod(path, 0o644)
	if err := Write(path, nil); err != nil {
		t.Fatal(err)
	}
	for p, want := range map[string]fs.FileMode{path: 0o600, dir: 0o700} {
		if i, err := os.Stat(p); err != nil || i.Mode().Perm() != want {
			t.Errorf("%s: %v %v", p, i.Mode(), err)
		}
	}
}

// Si no llega al disco, se queda el de antes y no quedan restos. El cambio de nombre
// va después de esperar al contenido, no antes.
func TestWriteFails(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "estado.json")
	if err := Write(path, []byte("bueno")); err != nil {
		t.Fatal(err)
	}
	old := fsync
	defer func() { fsync = old }()
	full := errors.New("disco lleno")
	fsync = func(f *os.File) error {
		if b, _ := os.ReadFile(path); string(b) != "bueno" {
			t.Errorf("ya ha cambiado el fichero: %q", b)
		}
		return full
	}
	if err := Write(path, []byte("nuevo")); !errors.Is(err, full) {
		t.Fatalf("error: %v", err)
	}
	if b, _ := os.ReadFile(path); string(b) != "bueno" || len(names(t, dir)) != 1 {
		t.Errorf("queda %q en %v", b, names(t, dir))
	}
	fsync = old
	// Con una carpeta en su sitio no se puede: tampoco deja restos.
	if err := os.MkdirAll(filepath.Join(dir, "carpeta", "llena"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := Write(filepath.Join(dir, "carpeta"), nil); err == nil || len(names(t, dir)) != 2 {
		t.Errorf("sobre una carpeta: %v, %v", err, names(t, dir))
	}
}

// Quien lee mientras otros escriben ve siempre uno entero.
func TestWriteTogether(t *testing.T) {
	path := filepath.Join(t.TempDir(), "estado")
	var wg sync.WaitGroup
	for i := range 4 {
		wg.Go(func() {
			for range 25 {
				// Windows no deja cambiarle el nombre a un fichero que otro está leyendo.
				if err := Write(path, bytes.Repeat([]byte{'a' + byte(i)}, 10_000)); err != nil && runtime.GOOS != "windows" {
					t.Error(err)
				}
			}
		})
	}
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	for {
		if b, err := os.ReadFile(path); err == nil && (len(b) != 10_000 || len(bytes.Trim(b, string(b[:1]))) != 0) {
			t.Fatalf("a medias: %d bytes", len(b))
		}
		select {
		case <-done:
			return
		default:
		}
	}
}

func TestClean(t *testing.T) {
	dir, now := t.TempDir(), time.Now()
	for name, age := range map[string]time.Duration{"a.json.123.tmp": time.Hour, "b.json.9.tmp": time.Minute, "a.json": time.Hour, "otro.tmp": time.Hour, "x.12.tmp.bak": time.Hour} {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		os.Chtimes(p, now.Add(-age), now.Add(-age))
	}
	Clean(now, filepath.Join(dir, "no-existe"), dir)
	if n := names(t, dir); !slices.Equal(n, []string{"a.json", "b.json.9.tmp", "otro.tmp", "x.12.tmp.bak"}) {
		t.Errorf("quedan %v", n)
	}
	// Los nombres que limpia son los que pone Write.
	old := fsync
	defer func() { fsync = old }()
	fsync = func(f *os.File) error {
		if n := filepath.Base(f.Name()); n != filepath.Base(dir) && !temporary.MatchString(n) {
			t.Errorf("Write usa %s, que Clean no borraría", n)
		}
		return nil
	}
	if err := Write(filepath.Join(dir, "c"), nil); err != nil {
		t.Fatal(err)
	}
}
