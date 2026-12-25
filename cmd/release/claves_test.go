package main

import (
	"bufio"
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"filippo.io/age"

	"homeserver/platform/firma"
)

const frase = "nube cuchara tren violeta martes"

// prueba es una consola que contesta sola: frases, a lo que se pide sin eco, y
// lineas, a lo demás.
func prueba(frases []string, lineas ...string) (*consola, *bytes.Buffer) {
	var out bytes.Buffer
	return &consola{
		in: bufio.NewReader(strings.NewReader(strings.Join(append(lineas, ""), "\n"))), out: &out,
		secret: func(_ io.Writer, _ string) (string, error) {
			if len(frases) == 0 {
				return "", errors.New("no esperaba que se pidiera la frase")
			}
			f := frases[0]
			frases = frases[1:]
			return f, nil
		},
	}, &out
}

func almacenPrueba(t *testing.T) *almacen {
	return &almacen{dir: filepath.Join(t.TempDir(), ".homeserver"), proteger: func(string) error { return nil },
		otroDisco: func(_, _ string) bool { return true }, factor: 1}
}

func conClaves(t *testing.T) (*almacen, clavesPublicas) {
	t.Helper()
	a := almacenPrueba(t)
	c, _ := prueba([]string{frase, frase})
	if err := a.crear(c); err != nil {
		t.Fatal(err)
	}
	pub, err := a.publicas()
	if err != nil {
		t.Fatal(err)
	}
	return a, pub
}

func TestCrearClaves(t *testing.T) {
	a := almacenPrueba(t)
	protegida := false
	a.proteger = func(dir string) error {
		entries, err := os.ReadDir(dir)
		protegida = err == nil && len(entries) == 0
		return err
	}
	// Una mala, dos que no coinciden y la buena.
	c, out := prueba([]string{"corta", frase, frase + "x", frase, frase})
	if err := a.crear(c); err != nil {
		t.Fatal(err)
	}
	if !protegida {
		t.Error("la carpeta se tiene que cerrar antes de escribir nada en ella")
	}
	pub, err := a.publicas()
	if err != nil {
		t.Fatal(err)
	}
	if pub.Actual == pub.Siguiente || pub.Actual == "" || !strings.HasPrefix(pub.Copias, "age1pq1") {
		t.Fatalf("%+v", pub)
	}

	// Las privadas no están en claro en ningún sitio: ni en pantalla ni en disco.
	ids, err := a.identidadesCopias(frase)
	if err != nil || len(ids) != 1 {
		t.Fatal(ids, err)
	}
	secretos := []string{ids[0].(*age.HybridIdentity).String(), "AGE-SECRET-KEY", cabeceraFirma, frase}
	for _, f := range []string{ficheroActual, ficheroSiguiente} {
		k, err := a.claveFirma(f, frase)
		if err != nil {
			t.Fatal(err)
		}
		secretos = append(secretos, base64.StdEncoding.EncodeToString(k.Seed()), string(k.Seed()))
	}
	donde := map[string]string{"la pantalla": out.String()}
	entries, _ := os.ReadDir(a.dir)
	if len(entries) != 4 {
		t.Errorf("tiene que haber 4 ficheros y hay %d", len(entries))
	}
	for _, e := range entries {
		b, _ := os.ReadFile(a.path(e.Name()))
		donde[e.Name()] = string(b)
	}
	for name, text := range donde {
		for _, s := range secretos {
			if strings.Contains(text, s) {
				t.Errorf("%s enseña un secreto", name)
			}
		}
	}
	// Lo que hay que copiar en claves.go sale en pantalla, y se puede leer de vuelta.
	for _, s := range []string{pub.Actual, pub.Siguiente, claveCorta(pub.Copias), a.path(ficheroPublicas), a.dir, "DOS copias"} {
		if !strings.Contains(out.String(), s) {
			t.Errorf("el resumen no dice %q", s)
		}
	}

	// No se pisan nunca, aunque solo quede una.
	antes := donde[ficheroCopias]
	os.Remove(a.path(ficheroPublicas))
	os.Remove(a.path(ficheroActual))
	c, _ = prueba([]string{frase, frase})
	if err := a.crear(c); err == nil || !strings.Contains(err.Error(), "ya hay claves") {
		t.Fatalf("ha creado claves encima de otras: %v", err)
	}
	if b, _ := os.ReadFile(a.path(ficheroCopias)); string(b) != antes {
		t.Error("ha cambiado la clave de las copias")
	}
}

// Los ficheros los abre también cualquier programa de age, sin esta herramienta.
func TestClavesEnFormatoEstandar(t *testing.T) {
	a, pub := conClaves(t)
	f, err := os.Open(a.path(ficheroCopias))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	scrypt, _ := age.NewScryptIdentity(frase)
	r, err := age.Decrypt(f, scrypt)
	if err != nil {
		t.Fatal(err)
	}
	ids, err := age.ParseIdentities(r)
	if err != nil || len(ids) != 1 || ids[0].(*age.HybridIdentity).Recipient().String() != pub.Copias {
		t.Fatalf("%v %v", ids, err)
	}
}

func TestEnsayo(t *testing.T) {
	a, _ := conClaves(t)
	c, out := prueba([]string{frase})
	if err := a.ensayo(c); err != nil || !strings.Contains(out.String(), "Bien") {
		t.Fatalf("%v\n%s", err, out)
	}
	c, _ = prueba([]string{"otra frase cualquiera, larga"})
	if err := a.ensayo(c); err == nil || !strings.Contains(err.Error(), "no es esa") {
		t.Fatalf("con otra frase: %v", err)
	}
	// Una privada que no es la de la pública: se firmaría algo que nadie acepta.
	a2, _ := conClaves(t)
	b, _ := os.ReadFile(a2.path(ficheroSiguiente))
	os.WriteFile(a.path(ficheroSiguiente), b, 0o600)
	c, _ = prueba([]string{frase})
	if err := a.ensayo(c); err == nil || !strings.Contains(err.Error(), "pareja") {
		t.Fatalf("con la clave de otro: %v", err)
	}
	// Dañado en el disco.
	b[len(b)-1] ^= 1
	os.WriteFile(a.path(ficheroSiguiente), b, 0o600)
	c, _ = prueba([]string{frase})
	if err := a.ensayo(c); err == nil {
		t.Fatal("no se nota que el fichero está dañado")
	}
}

func TestRotar(t *testing.T) {
	a, antes := conClaves(t)
	// Rotar tiene que servir también cuando la actual se ha perdido.
	os.Remove(a.path(ficheroActual))
	c, _ := prueba([]string{frase}, "no")
	if err := a.rotar(c); err == nil {
		t.Fatal("ha rotado sin confirmación")
	}
	c, out := prueba([]string{frase}, "sí")
	if err := a.rotar(c); err != nil {
		t.Fatal(err)
	}
	ahora, err := a.publicas()
	if err != nil {
		t.Fatal(err)
	}
	if ahora.Actual != antes.Siguiente || ahora.Siguiente == antes.Siguiente || ahora.Siguiente == antes.Actual || ahora.Copias != antes.Copias {
		t.Fatalf("de %+v a %+v", antes, ahora)
	}
	if !strings.Contains(out.String(), ahora.Siguiente) {
		t.Error("no dice la clave nueva")
	}
	c, _ = prueba([]string{frase})
	if err := a.ensayo(c); err != nil {
		t.Fatal(err)
	}
	// Una release firmada después de rotar la acepta un móvil con las claves de antes.
	k, _ := a.claveFirma(ficheroActual, frase)
	msg := []byte(contextoEnsayo + "x")
	viejas := firma.ParseKeys(antes.Actual, antes.Siguiente)
	if !ed25519.Verify(viejas[1].Key, msg, ed25519.Sign(k, msg)) {
		t.Error("el móvil no aceptaría la clave después de rotar")
	}
	if old, _ := filepath.Glob(a.path("antiguas/*/*")); len(old) != 2 { // la siguiente y las públicas
		t.Errorf("no se ha apartado lo viejo: %v", old)
	}

	// Si algo falla al final, todo vuelve a su sitio.
	a.factor = 1
	os.Mkdir(a.path(ficheroActual)+".nueva", 0o700)
	os.WriteFile(a.path(ficheroActual)+".nueva/x", nil, 0o600)
	c, _ = prueba([]string{frase}, "sí")
	if err := a.rotar(c); err == nil {
		t.Fatal("esperaba un fallo")
	}
	if p, err := a.publicas(); err != nil || p != ahora {
		t.Fatalf("un fallo al rotar ha cambiado las claves: %+v %v", p, err)
	}
}

// Quien ya tenía una clave de las de antes (X25519) pasa a una poscuántica, y con el
// mismo fichero sigue abriendo las copias hechas con la vieja.
func TestRotarCopias(t *testing.T) {
	a, antes := conClaves(t)
	//lint:ignore SA1019 es la que creaba esta herramienta antes de las poscuánticas
	vieja, err := age.GenerateX25519Identity()
	if err != nil {
		t.Fatal(err)
	}
	antes.Copias = vieja.Recipient().String()
	b, err := cifrar([]byte("# Clave de las copias de seguridad del homeserver.\n"+vieja.String()+"\n"), frase, 1)
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(a.path(ficheroCopias), b, 0o600)
	js, _ := json.Marshal(antes)
	os.WriteFile(a.path(ficheroPublicas), js, 0o600)

	// Mientras no se cambie, todo sigue funcionando con ella.
	c, _ := prueba([]string{frase})
	if err := a.ensayo(c); err != nil {
		t.Fatal(err)
	}
	c, _ = prueba([]string{frase}, "no")
	if err := a.rotarCopias(c); err == nil {
		t.Fatal("la ha cambiado sin confirmación")
	}
	if p, _ := a.publicas(); p != antes {
		t.Fatalf("%+v", p)
	}
	c, out := prueba([]string{frase}, "sí")
	if err := a.rotarCopias(c); err != nil {
		t.Fatal(err)
	}
	ahora, err := a.publicas()
	if err != nil || !strings.HasPrefix(ahora.Copias, "age1pq1") || ahora.Actual != antes.Actual || ahora.Siguiente != antes.Siguiente {
		t.Fatalf("de %+v a %+v (%v)", antes, ahora, err)
	}
	if !strings.Contains(out.String(), claveCorta(ahora.Copias)) || strings.Contains(out.String(), "AGE-SECRET-KEY") {
		t.Errorf("resumen:\n%s", out)
	}
	ids, err := a.identidadesCopias(frase)
	if err != nil || len(ids) != 2 {
		t.Fatal(ids, err)
	}
	for name, id := range map[string]age.Identity{"nueva": ids[0], "vieja": vieja} {
		r, err := publicaCopias(id)
		if err != nil {
			t.Fatal(err)
		}
		var sealed bytes.Buffer
		w, err := age.Encrypt(&sealed, r)
		if err != nil {
			t.Fatal(err)
		}
		w.Close()
		if _, err := age.Decrypt(&sealed, ids...); err != nil {
			t.Errorf("no se abre lo cifrado con la %s: %v", name, err)
		}
	}
	if old, _ := filepath.Glob(a.path("antiguas/*/*")); len(old) != 2 { // la de las copias y las públicas
		t.Errorf("no se ha apartado lo viejo: %v", old)
	}

	// Lo demás sigue: el ensayo, y rotar la de firma sin perder ninguna de las dos.
	c, _ = prueba([]string{frase})
	if err := a.ensayo(c); err != nil {
		t.Fatal(err)
	}
	c, _ = prueba([]string{frase}, "sí")
	if err := a.rotar(c); err != nil {
		t.Fatal(err)
	}
	if p, _ := a.publicas(); p.Copias != ahora.Copias {
		t.Error("rotar la firma cambia la de las copias")
	}

	// Una pública que no es la suya: se cifrarían copias que nadie abre.
	ahora.Copias = antes.Copias
	js, _ = json.Marshal(ahora)
	os.WriteFile(a.path(ficheroPublicas), js, 0o600)
	c, _ = prueba([]string{frase}, "sí")
	if err := a.rotarCopias(c); err == nil || !strings.Contains(err.Error(), "pareja") {
		t.Fatalf("con la pública de otra: %v", err)
	}
}

func TestFraseBuena(t *testing.T) {
	for _, p := range []string{frase, "Mi perra Lola come 3 galletas", "xK9#mQ2$vL7@pW4!"} {
		if err := fraseBuena(p); err != nil {
			t.Errorf("%q: %v", p, err)
		}
	}
	for _, p := range []string{
		"", "corta", "quince-letras-1", "aaaaaaaaaaaaaaaaaaaa", "abababababababababab", "contraseña1234567890",
		"homeserver homeserver", "melocotón melocotón melocotón", " " + frase, frase + " ", "con tabulador\tdentro de ella", "qwertyuiopasdfghjkl",
	} {
		if fraseBuena(p) == nil {
			t.Errorf("%q se da por buena", p)
		}
	}
}

// La copia guardada con las claves es la única en la que se escribe la frase.
func TestInstalar(t *testing.T) {
	falla := false
	construye := func(dir string, _ []string, name string, args ...string) ([]byte, error) {
		if dir != "raiz" || name != "go" || args[0] != "build" {
			t.Fatalf("%s: %s %q", dir, name, args)
		}
		if falla {
			return nil, errors.New("no compila")
		}
		return nil, os.WriteFile(args[3], []byte(args[4]), 0o700)
	}
	c, out := prueba(nil)
	if err := almacenPrueba(t).instalar(c, construye, "raiz"); err == nil {
		t.Fatal("instala sin claves")
	}
	a, _ := conClaves(t)
	otra := filepath.Join(t.TempDir(), "release")
	os.WriteFile(otra, []byte("x"), 0o700)
	if err := a.soloLaGuardada(otra, nil); err != nil {
		t.Fatalf("sin copia guardada vale cualquiera: %v", err)
	}
	if err := a.instalar(c, construye, "raiz"); err != nil || !strings.Contains(out.String(), a.herramienta("release")) {
		t.Fatalf("%v %s", err, out)
	}
	for _, h := range herramientas {
		if b, _ := os.ReadFile(a.herramienta(h)); string(b) != "./cmd/"+h {
			t.Errorf("%s: %q", h, b)
		}
	}
	if err := a.soloLaGuardada(otra, []string{"aprobar", "v1"}); err == nil || !strings.Contains(err.Error(), a.herramienta("release")+`" aprobar v1`) {
		t.Fatalf("pide la frase fuera de la copia guardada: %v", err)
	}
	if err := a.soloLaGuardada(a.herramienta("release"), nil); err != nil {
		t.Fatal(err)
	}
	// Si la nueva no compila, se queda la de antes.
	if falla = true; a.instalar(c, construye, "raiz") == nil {
		t.Fatal("no dice que ha fallado")
	}
	if err := a.soloLaGuardada(a.herramienta("release"), nil); err != nil {
		t.Fatal(err)
	}
}
