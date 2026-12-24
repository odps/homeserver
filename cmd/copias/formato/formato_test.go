package formato

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestHuellaNoRevelaLaClave(t *testing.T) {
	a, b := []byte(strings.Repeat("a", 32)), []byte(strings.Repeat("b", 32))
	h := Huella("data/x/clave-datos", a)
	if h != Huella("data/x/clave-datos", a) || h == Huella("data/x/clave-datos", b) || h == Huella("data/y/clave-datos", a) {
		t.Fatal("la huella tiene que depender de la clave y de su ruta, y de nada más")
	}
	if len(h) != 16 {
		t.Fatalf("huella de %d caracteres", len(h))
	}
}

func TestEsClave(t *testing.T) {
	for ruta, quiere := range map[string]bool{
		"data/agenda/clave-datos": true, "data/agenda/clave-correo": true, "env/clave-datos": true,
		"data/asistente/claves.env": false, "data/papeles/archivos/clave-datos": false, "state/clave-datos": false,
	} {
		if EsClave(ruta) != quiere {
			t.Errorf("%s: %v", ruta, !quiere)
		}
	}
}

func TestLeerIndice(t *testing.T) {
	copia := filepath.Join(t.TempDir(), "homeserver-20261224-0400.tar.gz.age")
	if _, err := LeerIndice(copia); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("copia de las de antes: %v", err)
	}
	for contenido, quiere := range map[string]string{
		`{"formato":2,"objetos":[{"nombre":"` + strings.Repeat("0", 64) + `.age"}]}`: "",
		`{"formato":2,"objetos":[{"nombre":"../../fuera"}]}`:                         "índice dañado",
		`{"formato":9}`: "formato 9",
		`{`:             "índice dañado",
	} {
		os.WriteFile(RutaIndice(copia), []byte(contenido), 0o600)
		_, err := LeerIndice(copia)
		if (err == nil) != (quiere == "") || err != nil && !strings.Contains(err.Error(), quiere) {
			t.Errorf("%s: %v", contenido, err)
		}
	}
}
