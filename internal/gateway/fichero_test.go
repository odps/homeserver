package gateway

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// sincroniza cambia la espera al disco durante el test.
func sincroniza(t *testing.T, f func(*os.File) error) {
	t.Helper()
	sincronizar = f
	t.Cleanup(func() { sincronizar = (*os.File).Sync })
}

// Cada fichero de estado se escribe aparte, entero, y llega al disco antes de
// sustituir al de antes. Si no llega, queda el de antes y nada más.
func TestEstadoEnElDiscoAntesDeSustituir(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	users := &userStore{path: filepath.Join(dir, "u.json")}
	tokens := &tokenStore{path: filepath.Join(dir, "t.json")}
	rec := &recoveryStore{path: filepath.Join(dir, "r.json")}
	ses, _ := newSessionStore(filepath.Join(dir, "s.json"), sessionTTL, sessionIdle)
	al := newAlerter(dir)
	os.Mkdir(filepath.Join(dir, "state"), 0o700)
	envs, claves := filepath.Join(dir, "gateway.env"), filepath.Join(dir, "claves.env")
	n := 0
	for _, c := range []struct {
		name, path string
		write      func() error
	}{
		{"cuentas", users.path, func() error { _, err := users.create("ana"+strings.Repeat("a", n), "", nil, "usuario"); return err }},
		{"tokens", tokens.path, func() error { _, err := tokens.create("t"+strings.Repeat("t", n), "", []string{"*"}, 0); return err }},
		{"códigos", rec.path, func() error { _, err := rec.generate(1); return err }},
		{"sesiones", ses.path, func() error { _, _, err := ses.create("", "", "", now); return err }},
		{"ajustes", al.configPath, func() error { c := defaultAlerts(); c.Network.MinMinutes = n; return al.saveConfig(c) }},
		{"gateway.env", envs, func() error { return setEnv(envs, "CLAVE", strings.Repeat("x", n)) }},
		{"claves.env", claves, func() error { return writeEnvFile(claves, map[string]string{"A": strings.Repeat("x", n)}) }},
	} {
		n++
		if err := c.write(); err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		before, err := os.ReadFile(c.path)
		if err != nil {
			t.Fatal(err)
		}

		n++
		var escrito []byte
		sincroniza(t, func(f *os.File) error {
			if f.Name() == filepath.Dir(c.path) {
				return nil
			}
			if escrito, _ = os.ReadFile(f.Name()); filepath.Dir(f.Name()) != filepath.Dir(c.path) {
				t.Errorf("%s: el temporal está en otro directorio", c.name)
			}
			if b, _ := os.ReadFile(c.path); string(b) != string(before) {
				t.Errorf("%s: sustituido antes de llegar al disco", c.name)
			}
			return nil
		})
		if err := c.write(); err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		after, _ := os.ReadFile(c.path)
		if len(escrito) == 0 || string(escrito) != string(after) || string(after) == string(before) {
			t.Errorf("%s: no se espera a que el contenido nuevo llegue al disco", c.name)
		}

		n++
		sincroniza(t, func(*os.File) error { return errors.New("sin espacio") })
		if err := c.write(); err == nil {
			t.Errorf("%s: el fallo del disco no se ve", c.name)
		}
		if b, _ := os.ReadFile(c.path); string(b) != string(after) {
			t.Errorf("%s: el fallo del disco estropea lo que había", c.name)
		}
		sincronizar = (*os.File).Sync
	}
	for _, d := range []string{dir, filepath.Join(dir, "state")} {
		if left, _ := filepath.Glob(filepath.Join(d, "*.tmp")); len(left) > 0 {
			t.Errorf("quedan temporales: %v", left)
		}
	}
}

// Lo que quedó a medias al morir el proceso se borra al arrancar; lo reciente y lo
// que no es de guardarFichero, no.
func TestTemporalesViejosFuera(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "claves.env")
	var viejo string
	sincroniza(t, func(f *os.File) error {
		if viejo == "" {
			viejo = f.Name()
		}
		return nil
	})
	if err := guardarFichero(path, []byte("A=1")); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	for name, age := range map[string]time.Duration{
		viejo: time.Hour, path + ".77.tmp": time.Minute, path: time.Hour, filepath.Join(dir, "descarga.tmp"): time.Hour,
	} {
		if err := os.WriteFile(name, []byte("A=1"), 0o600); err != nil {
			t.Fatal(err)
		}
		os.Chtimes(name, now.Add(-age), now.Add(-age))
	}
	limpiarTemporales(now, dir, filepath.Join(dir, "no-existe"))
	left, _ := filepath.Glob(filepath.Join(dir, "*"))
	for i := range left {
		left[i] = filepath.Base(left[i])
	}
	if got := strings.Join(left, " "); got != "claves.env claves.env.77.tmp descarga.tmp" {
		t.Fatalf("quedan: %s", got)
	}
}

// Nadie escribe un fichero de estado por su cuenta.
func TestSoloUnaFormaDeGuardar(t *testing.T) {
	files, _ := filepath.Glob("*.go")
	directo := regexp.MustCompile(`os\.(WriteFile|Rename|Create)\([^\n]*`)
	permitido := map[string]string{
		"audit.go":   `os.Rename(a.path, a.path+".1")`, // la rotación
		"backups.go": `"copia-ahora"), nil,`,           // una marca vacía
	}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") || f == "fichero.go" {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range directo.FindAllString(string(b), -1) {
			if p := permitido[f]; p == "" || !strings.Contains(m, p) {
				t.Errorf("%s: usa guardarFichero en vez de %s", f, m)
			}
		}
	}
}

// Una ronda de avisos sin novedades no escribe.
func TestGuardarLoMismoNoEscribe(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x.json")
	n := 0
	sincroniza(t, func(f *os.File) error {
		if strings.HasSuffix(f.Name(), ".tmp") {
			n++
		}
		return nil
	})
	for _, v := range []int{1, 1, 1, 2} {
		if err := writeJSONFile(path, map[string]int{"a": v}); err != nil {
			t.Fatal(err)
		}
	}
	if n != 2 {
		t.Fatalf("%d escrituras, quiero 2", n)
	}
}
