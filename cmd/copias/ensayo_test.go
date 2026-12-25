package main

import (
	"context"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"homeserver/platform/seal"
)

// conDocker salta el test si no hay Docker con la imagen (el PC sin Docker
// Desktop, ci-local.sh). En CI están los dos, y allí no se salta.
func conDocker(t *testing.T) {
	t.Helper()
	if testing.Short() {
		t.Skip("necesita Docker")
	}
	if err := exec.Command("docker", "image", "inspect", imagenPostgres).Run(); err != nil {
		if os.Getenv("CI") != "" {
			t.Fatal("en CI tiene que haber Docker con la imagen de PostgreSQL")
		}
		t.Skip("no hay Docker con ", imagenPostgres)
	}
}

func contenedores(t *testing.T) string {
	t.Helper()
	out, err := exec.Command("docker", "ps", "--all", "--quiet", "--filter", "name=copias-ensayo-").Output()
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

const (
	claveNotas  = "0123456789abcdef0123456789abcdef"
	textoSecret = "cita inventada con la dentista"
)

// volcadoDePrueba hace en un PostgreSQL desechable una base inventada y devuelve su
// volcado, sus roles y sus recuentos, como remoto.sh en la copia de emergencia.
func volcadoDePrueba(t *testing.T) (dump, roles, recuento string) {
	t.Helper()
	ctx := context.Background()
	pg, err := arrancarPostgres(ctx, "300m")
	if err != nil {
		t.Fatal(err)
	}
	defer pg.quitar()
	// Lo descifrado no puede acabar en el intercambio, que está en el disco.
	if b, err := pg.docker(ctx, nil, "sh", "-c", "cat /sys/fs/cgroup/memory.swap.max || echo 0"); err != nil || strings.TrimSpace(string(b)) != "0" {
		t.Errorf("el contenedor puede usar intercambio: %q %v", b, err)
	}
	box, _ := seal.New([]byte(claveNotas))
	sql := func(base, s string) {
		if _, err := pg.psqlEn(ctx, base, strings.NewReader(s)); err != nil {
			t.Fatal(err)
		}
	}
	sql("postgres", "CREATE ROLE app_notas LOGIN; CREATE DATABASE homeserver;")
	sql("homeserver", fmt.Sprintf(`CREATE SCHEMA notas AUTHORIZATION app_notas;
		CREATE EXTENSION citext WITH SCHEMA public;
		SET ROLE app_notas;
		CREATE TABLE notas.notas (id bigint PRIMARY KEY, titulo public.citext, sealed bytea NOT NULL);
		CREATE TABLE notas."Con Mayúsculas" (id bigint);
		CREATE TABLE notas.avisos (id bigint, sealed bytea);
		INSERT INTO notas.notas SELECT i, 'n' || i, '\x%s' FROM generate_series(1, 500) i;`,
		hex.EncodeToString(box.Seal("notas/notas", []byte(textoSecret)))))
	leer := func(args ...string) string {
		b, err := pg.docker(ctx, nil, args...)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	return leer("pg_dump", "-U", "postgres", "--format=custom", "homeserver"),
		leer("pg_dumpall", "-U", "postgres", "--roles-only", "--no-role-passwords"),
		"notas.Con Mayúsculas 0\nnotas.avisos 0\nnotas.notas 500\n"
}

// El ensayo completo con la forma de la copia de emergencia: volcado, roles y
// recuentos sueltos, sin manifiesto. El de las copias nuevas, hechas con el código
// de verdad, está en internal/updater (TestCopiaIdaYVuelta).
func TestEnsayoEmergencia(t *testing.T) {
	conDocker(t)
	antes := contenedores(t)
	dump, roles, recuento := volcadoDePrueba(t)
	dir := t.TempDir()
	id, key := claveDePrueba(t, dir)
	// Entre los dos recuentos, las apps siguen escribiendo.
	despues := strings.Replace(recuento, "notas.notas 500", "notas.notas 502", 1)
	n := 0
	hacer := func(clave, dump, antes, despues string) string {
		n++
		return guardar(t, filepath.Join(dir, fmt.Sprintf("emergencia-%d.tar.gz.age", n)), cifrar(t, id.Recipient(), tarGz([]entrada{
			{"homeserver.dump", dump}, {"recuento-antes.txt", antes}, {"recuento-despues.txt", despues}, {"roles.sql", roles},
			{"VERSION", "v1\n"}, {"data/notas/clave-datos", clave}, {"state/a.json", "{}"}})))
	}

	out, err := orden("ensayo", "-clave", key, "-ram", "300m", hacer(claveNotas, dump, recuento, despues))
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	for _, quiere := range []string{"Cuadran las 3 tablas y sus 500 filas", "notas: su clave abre lo cifrado en 1 columnas (1 vacías", "Ensayo correcto"} {
		if !strings.Contains(out, quiere) {
			t.Errorf("falta %q en:\n%s", quiere, out)
		}
	}
	if strings.Contains(out, "dentista") {
		t.Error("el ensayo enseña lo que descifra")
	}
	if _, err := os.Stat(filepath.Join(dir, ficheroEnsayo)); err != nil {
		t.Error("no queda apuntado cuándo se hizo")
	}
	os.Remove(filepath.Join(dir, ficheroEnsayo))

	// Lo que tiene que fallar.
	_, err = orden("ensayo", "-clave", key, "-ram", "300m", hacer(claveNotas, dump, "notas.notas 501\n", "notas.notas 502\n"))
	quiereError(t, err, "notas.notas: 500 filas y en el móvil 501 a 502")
	_, err = orden("ensayo", "-clave", key, "-ram", "300m", hacer(strings.Repeat("x", 32), dump, recuento, recuento))
	quiereError(t, err, "su clave no abre nada de lo cifrado (notas.notas.sealed)")
	_, err = orden("ensayo", "-clave", key, "-ram", "300m", hacer(claveNotas, dump[:len(dump)*2/3], recuento, recuento))
	quiereError(t, err, "pg_restore")
	if _, err := os.Stat(filepath.Join(dir, ficheroEnsayo)); err == nil {
		t.Error("un ensayo fallido queda apuntado como hecho")
	}
	// Bien o mal, no queda ningún contenedor con los datos.
	if despues := contenedores(t); despues != antes {
		t.Errorf("quedan contenedores: %q (antes %q)", despues, antes)
	}
}

func TestRecuentos(t *testing.T) {
	c := &copia{pequenos: map[string][]byte{recuentoAntes: []byte("a.t 5\na.u 0\n"), recuentoDespues: []byte("a.t 3\r\na.u 0\r\n")}}
	r, err := c.recuentos()
	if err != nil || r["a.t"] != (rango{3, 5}) || r["a.u"] != (rango{0, 0}) {
		t.Fatalf("%v %v", r, err)
	}
	if err := compararFilas(r, map[string]int64{"a.t": 4, "a.u": 0}); err != nil {
		t.Fatal(err)
	}
	err = compararFilas(r, map[string]int64{"a.t": 6, "a.z": 1})
	for _, quiere := range []string{"a.t: 6 filas y en el móvil 3 a 5", "a.u: falta", "a.z: no estaba"} {
		quiereError(t, err, quiere)
	}
	c.pequenos[recuentoDespues] = []byte("a.t 3\n")
	_, err = c.recuentos()
	quiereError(t, err, "a.u está en un recuento y no en el otro")
	if r, err := (&copia{pequenos: map[string][]byte{}}).recuentos(); r != nil || err != nil {
		t.Fatalf("sin recuentos: %v %v", r, err)
	}
}

// Los errores de PostgreSQL enseñan filas enteras; de ahí no puede salir nada.
func TestSinDatos(t *testing.T) {
	got := sinDatos(`pg_restore: error: COPY failed for table "notas": ERROR:  invalid input syntax for type integer: "juan"
CONTEXT:  COPY notas, line 1, column n: "juan perez"
pg_restore: error: could not execute query: ERROR:  duplicate key value violates unique constraint "notas_pkey"
DETAIL:  Key (correo)=(ana@example.com) already exists.
Command was: INSERT INTO x VALUES ('secreto');`)
	for _, dato := range []string{"juan", "ana@", "secreto"} {
		if strings.Contains(got, dato) {
			t.Errorf("enseña %q: %s", dato, got)
		}
	}
	for _, util := range []string{`table "notas"`, `constraint "notas_pkey"`, "invalid input syntax"} {
		if !strings.Contains(got, util) {
			t.Errorf("no dice %q: %s", util, got)
		}
	}
}

func TestTopeMemoria(t *testing.T) {
	for ram, want := range map[string]string{"4g": "5120m", "300m": "1324m", "0g": "", "4": "", "9999999g": "", "4G": ""} {
		if got, err := topeMemoria(ram); got != want || (err == nil) != (want != "") {
			t.Errorf("%s: %q %v", ram, got, err)
		}
	}
}
