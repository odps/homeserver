package gateway

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"homeserver/platform/statefile"
)

// guardaCon cambia la escritura en el disco durante el test.
func guardaCon(t *testing.T, f func(string, []byte) error) {
	t.Helper()
	guardarFichero = f
	t.Cleanup(func() { guardarFichero = statefile.Write })
}

// Cada fichero de estado se escribe con guardarFichero, y si falla se dice y queda el de
// antes. Que llegue al disco antes de sustituir al otro lo prueba statefile.
func TestEstadoEnteroONada(t *testing.T) {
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
		guardaCon(t, func(path string, b []byte) error {
			if path != c.path || len(b) == 0 || string(b) == string(before) {
				t.Errorf("%s: escribe %d bytes en %s", c.name, len(b), path)
			}
			return errors.New("sin espacio")
		})
		if err := c.write(); err == nil {
			t.Errorf("%s: el fallo del disco no se ve", c.name)
		}
		if b, _ := os.ReadFile(c.path); string(b) != string(before) {
			t.Errorf("%s: el fallo del disco estropea lo que había", c.name)
		}
		guardarFichero = statefile.Write
	}
	for _, d := range []string{dir, filepath.Join(dir, "state")} {
		if left, _ := filepath.Glob(filepath.Join(d, "*.tmp")); len(left) > 0 {
			t.Errorf("quedan temporales: %v", left)
		}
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
		if strings.HasSuffix(f, "_test.go") {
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
	guardaCon(t, func(path string, b []byte) error { n++; return statefile.Write(path, b) })
	for _, v := range []int{1, 1, 1, 2} {
		if err := writeJSONFile(path, map[string]int{"a": v}); err != nil {
			t.Fatal(err)
		}
	}
	if n != 2 {
		t.Fatalf("%d escrituras, quiero 2", n)
	}
}
