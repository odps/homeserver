package statefile

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// Leer, sumar uno y escribir, muchos a la vez: sin candado se pierden sumas.
func TestLockNoPierdeCambios(t *testing.T) {
	// Nadie guarda turno: en un PC cargado, a uno puede no tocarle en los 5 segundos de siempre.
	defer func(d time.Duration) { esperaLock = d }(esperaLock)
	esperaLock = 2 * time.Minute
	dir := t.TempDir()
	lock, path := filepath.Join(dir, "state", "x.lock"), filepath.Join(dir, "n")
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for range 10 {
				release, err := Lock(lock)
				if err != nil {
					t.Error(err)
					return
				}
				b, err := os.ReadFile(path)
				if err != nil && !errors.Is(err, os.ErrNotExist) {
					t.Error(err)
				}
				n, _ := strconv.Atoi(string(b))
				if err := Write(path, []byte(strconv.Itoa(n+1))); err != nil {
					t.Error(err)
				}
				release()
			}
		})
	}
	wg.Wait()
	if b, _ := os.ReadFile(path); string(b) != "80" {
		t.Fatalf("quedan %s de 80", b)
	}
}

func TestLockOcupado(t *testing.T) {
	defer func(d time.Duration) { esperaLock = d }(esperaLock)
	esperaLock = 50 * time.Millisecond
	lock := filepath.Join(t.TempDir(), "x.lock")
	release, err := Lock(lock)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Lock(lock); !errors.Is(err, ErrLocked) {
		t.Fatalf("dos a la vez: %v", err)
	}
	release()
	if release, err = Lock(lock); err != nil {
		t.Fatalf("suelto: %v", err)
	}
	release()
}

func TestAside(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.json")
	seen := map[string]bool{}
	for _, text := range []string{"{uno", "{dos"} { // en el mismo segundo no se pisan
		os.WriteFile(path, []byte(text), 0o600)
		aside, err := Aside(path)
		if err != nil || !strings.HasPrefix(aside, path+".roto-") || seen[aside] {
			t.Fatal(aside, err)
		}
		seen[aside] = true
		if b, _ := os.ReadFile(aside); string(b) != text {
			t.Fatalf("apartado: %q", b)
		}
		if _, err := os.Stat(path); err == nil {
			t.Fatal("sigue en su sitio")
		}
	}
	if _, err := Aside(path); err == nil {
		t.Fatal("aparta lo que no está")
	}
}
