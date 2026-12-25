package main

//lint:file-ignore SA1019 X25519 a propósito: es la clave que hay hoy; pasar a las poscuánticas se decide aparte

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"filippo.io/age"

	"homeserver/cmd/copias/formato"
)

func claveDePrueba(t *testing.T, dir string) (*age.X25519Identity, string) {
	t.Helper()
	id, err := age.GenerateX25519Identity()
	if err != nil {
		t.Fatal(err)
	}
	return id, guardar(t, filepath.Join(dir, "clave.txt"), []byte("# clave de las copias\n"+id.String()+"\n"))
}

// Las copias de antes: un solo fichero con los libros dentro y sin manifiesto.
func TestCopiaDeAntes(t *testing.T) {
	dir := t.TempDir()
	id, key := claveDePrueba(t, dir)
	good := guardar(t, filepath.Join(dir, "buena.age"), cifrar(t, id.Recipient(), tarGz([]entrada{
		{"homeserver.dump", "PGDMP…"}, {"data/libros/books/a.epub", "EPUB"}, {"LEEME.txt", "hola"}})))

	if out, err := orden("-clave", key, good); err != nil || out == "" {
		t.Fatalf("comprobar: %q %v", out, err)
	}
	fuera := filepath.Join(dir, "fuera")
	if _, err := orden("-clave", key, "-extraer", fuera, good); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(fuera, "data", "libros", "books", "a.epub")); string(b) != "EPUB" {
		t.Fatalf("extraer: %q", b)
	}
	if out, err := orden("verificar", "-clave", key, good); err != nil {
		t.Fatalf("verificar: %q %v", out, err)
	}
	_, err := orden("verificar", good)
	quiereError(t, err, "sin índice")

	// Otra clave, sin base de datos o con rutas que salen del directorio: error.
	other, _ := age.GenerateX25519Identity()
	for nombre, c := range map[string]struct {
		para   age.Recipient
		tar    []entrada
		quiere string
	}{
		"otra.age":    {other.Recipient(), []entrada{{"homeserver.dump", "PGDMP"}}, "otra clave"},
		"sindump.age": {id.Recipient(), []entrada{{"LEEME.txt", "x"}}, "falta la base de datos"},
		"mala.age":    {id.Recipient(), []entrada{{"../fuera.txt", "x"}}, "no permitido"},
		"mala2.age":   {id.Recipient(), []entrada{{`..\fuera.txt`, "x"}}, "no permitido"},
		"doble.age":   {id.Recipient(), []entrada{{"a", "x"}, {"a", "y"}}, "dos veces"},
	} {
		f := guardar(t, filepath.Join(dir, nombre), cifrar(t, c.para, tarGz(c.tar)))
		_, err := orden("-clave", key, "-extraer", filepath.Join(dir, "x"), f)
		quiereError(t, err, c.quiere)
	}
	if _, err := os.Stat(filepath.Join(dir, "fuera.txt")); err == nil {
		t.Fatal("ha escrito fuera del directorio")
	}
	for _, mal := range [][]string{{}, {"a", "b"}, {"ensayo", "a", "b"}, {"verificar"}, {"verificar", "-extraer", "x", "a"}} {
		if _, err := orden(mal...); !errors.Is(err, errUso) {
			t.Errorf("%q: %v", mal, err)
		}
	}
}

// Un nombre que en el móvil vale y en Windows no: no se pierde el resto.
func TestNombreRaro(t *testing.T) {
	dir := t.TempDir()
	id, key := claveDePrueba(t, dir)
	f := guardar(t, filepath.Join(dir, "a.age"), cifrar(t, id.Recipient(), tarGz([]entrada{
		{"data/a:b", "x"}, {"homeserver.dump", "PGDMP…"}, {"data/z", "z"}})))
	if _, err := orden("-clave", key, f); err != nil {
		t.Fatal(err)
	}
	fuera := filepath.Join(dir, "fuera")
	out, err := orden("-clave", key, "-extraer", fuera, f)
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(fuera, "data", "z")); string(b) != "z" {
		t.Fatal("no se ha extraído lo demás")
	}
	if runtime.GOOS == "windows" && !strings.Contains(out, "AVISO: sin extraer, porque este sistema no admite su nombre: data/a:b") {
		t.Fatalf("no lo dice: %s", out)
	}
}

// Los volcados de antes de desplegar, que el updater deja en <nombre>.dump.age.
func TestVolcado(t *testing.T) {
	dir := t.TempDir()
	id, key := claveDePrueba(t, dir)
	fuera := filepath.Join(dir, "fuera")
	if _, err := orden("-clave", key, "-extraer", fuera, guardar(t, filepath.Join(dir, "a.dump.age"), cifrar(t, id.Recipient(), []byte("PGDMP…")))); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(fuera, "homeserver.dump")); string(b) != "PGDMP…" {
		t.Fatalf("%q", b)
	}
	_, err := orden("-clave", key, guardar(t, filepath.Join(dir, "b.dump.age"), cifrar(t, id.Recipient(), []byte("otra cosa"))))
	quiereError(t, err, "no es un pg_dump")
}

func TestCopiaNueva(t *testing.T) {
	dir := t.TempDir()
	id, key := claveDePrueba(t, dir)
	c := copiaNueva(t, dir, id.Recipient(), nil)
	fuera := filepath.Join(dir, "fuera")
	if _, err := orden("-clave", key, "-extraer", fuera, c); err != nil {
		t.Fatal(err)
	}
	// Al extraer, los libros vuelven a su sitio.
	if b, _ := os.ReadFile(filepath.Join(fuera, "data", "libros", "books", "uno.epub")); string(b) != "un libro inventado" {
		t.Fatalf("libro: %q", b)
	}
	if b, _ := os.ReadFile(filepath.Join(fuera, "state", "a.json")); string(b) != "{}" {
		t.Fatalf("estado: %q", b)
	}
}

// Lo que se comprueba al leerla: cada fichero, las claves y los libros.
func TestCopiaNuevaNoCuadra(t *testing.T) {
	for nombre, c := range map[string]struct {
		tocar  func(*formato.Manifiesto)
		quiere string
	}{
		"falta un fichero":  {func(m *formato.Manifiesto) { m.Ficheros["state/otro.json"] = sumaDe([]byte("x")) }, "state/otro.json no está"},
		"cambia un fichero": {func(m *formato.Manifiesto) { m.Ficheros["state/a.json"] = sumaDe([]byte("[]")) }, "state/a.json no está o no es"},
		"sobra un fichero":  {func(m *formato.Manifiesto) { delete(m.Ficheros, "state/a.json") }, "no está en el manifiesto"},
		"otra clave":        {func(m *formato.Manifiesto) { m.Claves["data/notas/clave-datos"] = "0000000000000000" }, "no es la clave"},
		"otro libro":        {func(m *formato.Manifiesto) { m.Libros[0].Claro = sumaDe([]byte("otro")) }, "no es el libro"},
		"libro que se sale": {func(m *formato.Manifiesto) { m.Libros[0].Ruta = "../x" }, "no permitido"},
		"otro formato":      {func(m *formato.Manifiesto) { m.Formato = 9 }, "formato 9"},
	} {
		t.Run(nombre, func(t *testing.T) {
			dir := t.TempDir()
			id, key := claveDePrueba(t, dir)
			_, err := orden("-clave", key, copiaNueva(t, dir, id.Recipient(), c.tocar))
			quiereError(t, err, c.quiere)
		})
	}
}

// Una copia cortada se nota aunque al tar no le falte ningún fichero.
func TestCopiaCortada(t *testing.T) {
	dir := t.TempDir()
	id, key := claveDePrueba(t, dir)
	b := tarGz([]entrada{{"homeserver.dump", "PGDMP…"}})
	f := guardar(t, filepath.Join(dir, "cortada.age"), cifrar(t, id.Recipient(), b[:len(b)-4]))
	_, err := orden("-clave", key, f)
	quiereError(t, err, "dañada")
}

func TestVerificar(t *testing.T) {
	dir := t.TempDir()
	id, key := claveDePrueba(t, dir)
	c := copiaNueva(t, dir, id.Recipient(), nil)
	// Con y sin clave.
	if out, err := orden("verificar", c); err != nil {
		t.Fatalf("%q %v", out, err)
	}
	if out, err := orden("verificar", "-clave", key, c); err != nil {
		t.Fatalf("%q %v", out, err)
	}
	otra, _ := age.GenerateX25519Identity()
	_, err := orden("verificar", "-clave", guardar(t, filepath.Join(dir, "otra.txt"), []byte(otra.String())), c)
	quiereError(t, err, "otra clave")

	objetos, _ := filepath.Glob(filepath.Join(dir, formato.DirObjetos, "*.age"))
	b, _ := os.ReadFile(objetos[0])
	estropeado := append([]byte{}, b...)
	estropeado[len(b)-1] ^= 1
	guardar(t, objetos[0], estropeado)
	_, err = orden("verificar", c)
	quiereError(t, err, "SHA-256 no cuadra")
	os.Remove(objetos[0])
	_, err = orden("verificar", c)
	quiereError(t, err, "faltan 1 de 1 objetos")
	_, err = orden("-clave", key, c)
	quiereError(t, err, "faltan 1 de 1 libros")
	guardar(t, objetos[0], b)

	b, _ = os.ReadFile(c)
	guardar(t, c, b[:len(b)-1])
	_, err = orden("verificar", c)
	quiereError(t, err, "SHA-256 no cuadra")
}
