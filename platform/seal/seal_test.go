package seal

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestSealRoundTrip(t *testing.T) {
	dir := t.TempDir()
	b, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	st, _ := os.Stat(filepath.Join(dir, KeyFile))
	if st.Mode().Perm()&0o077 != 0 && os.PathSeparator == '/' {
		t.Fatalf("permisos de la clave: %v", st.Mode())
	}
	c := b.SealString("t/c", "Cita en el dentista")
	if bytes.Contains(c, []byte("dentista")) {
		t.Fatal("el texto se ve en claro")
	}
	if s, err := b.OpenString("t/c", c); err != nil || s != "Cita en el dentista" {
		t.Fatalf("OpenString = %q, %v", s, err)
	}
	if _, err := b.Open("t/otra", c); err == nil {
		t.Fatal("se ha descifrado con otro contexto")
	}
	c[len(c)-1] ^= 1
	if _, err := b.Open("t/c", c); err == nil {
		t.Fatal("se ha aceptado un dato alterado")
	}
	// La misma clave se vuelve a leer del fichero.
	b2, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if s, _ := b2.OpenString("t/c", b.SealString("t/c", "x")); s != "x" {
		t.Fatal("la clave guardada no es la misma")
	}
	os.WriteFile(filepath.Join(dir, KeyFile), []byte("corta"), 0o600)
	if _, err := Load(dir); err == nil {
		t.Fatal("quería un error con la clave dañada")
	}
	var v struct{ A string }
	j, _ := b.SealJSON("t/j", struct{ A string }{"ñ"})
	if err := b.OpenJSON("t/j", j, &v); err != nil || v.A != "ñ" {
		t.Fatalf("JSON = %+v, %v", v, err)
	}
}

func TestKeyFiles(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nueva", "clave-x")
	if _, err := ReadKey(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("sin fichero: %v", err)
	}
	key, err := CreateKey(path)
	if err != nil {
		t.Fatal(err)
	}
	// Con el fichero ya puesto no se crea otra: se usa la que hay.
	if again, err := CreateKey(path); err != nil || !bytes.Equal(again, key) {
		t.Fatalf("CreateKey ha cambiado la clave (%v)", err)
	}
	v := CheckValue(key, "clave-x")
	if len(v) != 32 || bytes.Contains(v, key) || !bytes.Equal(v, CheckValue(key, "clave-x")) {
		t.Fatal("el valor de comprobación no sirve")
	}
	other := bytes.Clone(key)
	other[0] ^= 1
	if bytes.Equal(v, CheckValue(other, "clave-x")) || bytes.Equal(v, CheckValue(key, "clave-y")) {
		t.Fatal("dos claves o dos ficheros dan el mismo valor de comprobación")
	}
}

func TestIndexAndQuery(t *testing.T) {
	b, _ := Load("")
	idx := b.Index(nil, "x", "Reunión con María en Córdoba, juan.perez@gmail.com, de 9 a 10, extraordinariamente")
	has := func(q string) bool {
		for _, t := range b.Query("x", q) {
			if !slices.Contains(idx, t) {
				return false
			}
		}
		return true
	}
	for _, q := range []string{"reunion", "Reu", "maria cordoba", "MARÍA", "juan.perez@gmail.com", "perez", "de", "9", "extraordinariamente", "extraordinarios"} {
		if !has(q) {
			t.Errorf("%q no se encuentra", q)
		}
	}
	for _, q := range []string{"re", "madrid", "maria sevilla", "d"} {
		if has(q) {
			t.Errorf("%q no debería encontrarse", q)
		}
	}
	if b.Token("x", "a") == b.Token("y", "a") {
		t.Fatal("los campos no separan las huellas")
	}
	other, _ := Load("")
	if other.Token("x", "a") == b.Token("x", "a") {
		t.Fatal("dos claves dan la misma huella")
	}
	// Sin repetir y con tope.
	again := b.Index(idx, "x", "reunión")
	if len(again) != len(idx) {
		t.Fatal("se han repetido huellas")
	}
}
