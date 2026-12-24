package app_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"homeserver/platform/app"
	"homeserver/platform/dbtest"
	"homeserver/platform/seal"
)

// keysTest es un schema y una carpeta de claves con los que probar OpenKeys.
type keysTest struct {
	t      *testing.T
	schema string
	pool   *pgxpool.Pool
	keys   app.Keys
	log    *slog.Logger
}

func newKeysTest(t *testing.T, tables string) *keysTest {
	schema, pool := dbtest.Schema(t)
	k := &keysTest{t: t, schema: schema, pool: pool, keys: app.Keys{Dir: filepath.Join(t.TempDir(), "datos")},
		log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	k.exec(tables)
	return k
}

func (k *keysTest) exec(sql string, args ...any) {
	k.t.Helper()
	if _, err := k.pool.Exec(context.Background(), sql, args...); err != nil {
		k.t.Fatal(err)
	}
}

// putKey pone una clave en su fichero, como la dejó la versión anterior.
func (k *keysTest) putKey(file string) []byte {
	k.t.Helper()
	key := make([]byte, 32)
	rand.Read(key)
	if err := os.MkdirAll(k.keys.Dir, 0o700); err != nil {
		k.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(k.keys.Dir, file), key, 0o600); err != nil {
		k.t.Fatal(err)
	}
	return key
}

func (k *keysTest) box(key []byte) *seal.Box {
	b, err := seal.New(key)
	if err != nil {
		k.t.Fatal(err)
	}
	return b
}

func (k *keysTest) open() (*seal.Box, error) {
	return app.OpenKeys(context.Background(), k.pool, k.schema, k.keys, k.log)
}

func (k *keysTest) mustOpen() *seal.Box {
	k.t.Helper()
	b, err := k.open()
	if err != nil {
		k.t.Fatal(err)
	}
	return b
}

// refuses comprueba que no arranca, que lo explica, y que no deja nada hecho: ni
// una clave nueva ni el valor de comprobación de la que no es.
func (k *keysTest) refuses(file, why string) {
	k.t.Helper()
	path := filepath.Join(k.keys.Dir, file)
	before, _ := os.ReadFile(path)
	check := k.check(file)
	if _, err := k.open(); err == nil || !strings.Contains(err.Error(), why) || !strings.Contains(err.Error(), file) {
		k.t.Fatalf("quería que no arrancara (%s): %v", why, err)
	}
	if after, _ := os.ReadFile(path); !bytes.Equal(before, after) {
		k.t.Fatal("ha tocado el fichero de la clave")
	}
	if !bytes.Equal(check, k.check(file)) {
		k.t.Fatal("ha cambiado el valor de comprobación")
	}
}

// check es el valor de comprobación guardado; nil si no hay.
func (k *keysTest) check(file string) []byte {
	var v []byte
	k.pool.QueryRow(context.Background(), "SELECT value FROM platform_meta WHERE key = $1", "clave/"+file).Scan(&v)
	return v
}

const itemsTable = "CREATE TABLE items (id int, sealed bytea)"

func TestKeysNewSchema(t *testing.T) {
	k := newKeysTest(t, "SELECT 1")
	first := k.mustOpen()
	key, err := os.ReadFile(filepath.Join(k.keys.Dir, seal.KeyFile))
	if err != nil || len(key) != 32 {
		t.Fatalf("clave creada: %d bytes, %v", len(key), err)
	}
	if v := k.check(seal.KeyFile); !bytes.Equal(v, seal.CheckValue(key, seal.KeyFile)) {
		t.Fatalf("valor de comprobación: %x", v)
	}
	c := first.SealString("x", "hola")
	if s, err := k.mustOpen().OpenString("x", c); err != nil || s != "hola" {
		t.Fatalf("en el segundo arranque: %q, %v", s, err)
	}

	// Se cortó entre crear la clave y guardar su valor: se sigue con ella.
	k.exec("DELETE FROM platform_meta")
	if s, err := k.mustOpen().OpenString("x", c); err != nil || s != "hola" || k.check(seal.KeyFile) == nil {
		t.Fatalf("tras un arranque a medias: %q, %v", s, err)
	}

	// Otra clave, o ninguna: no arranca, aunque el schema siga sin una sola tabla.
	k.putKey(seal.KeyFile)
	k.refuses(seal.KeyFile, "no es la clave")
	os.Remove(filepath.Join(k.keys.Dir, seal.KeyFile))
	k.refuses(seal.KeyFile, "falta")
	k.keys.Dir = filepath.Join(t.TempDir(), "otra")
	k.refuses(seal.KeyFile, "falta")
	if _, err := os.Stat(k.keys.Dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("ha creado la carpeta equivocada")
	}
}

// El primer arranque de esta versión sobre lo que dejó la anterior.
func TestKeysFirstCheck(t *testing.T) {
	k := newKeysTest(t, itemsTable)
	key := k.putKey(seal.KeyFile)
	k.exec("INSERT INTO items VALUES (1, NULL), (2, $1)", k.box(key).SealString(k.schema+"/items", "hola"))

	k.putKey(seal.KeyFile) // no es la que cifró la fila
	k.refuses(seal.KeyFile, "no es la clave")
	os.Remove(filepath.Join(k.keys.Dir, seal.KeyFile))
	k.refuses(seal.KeyFile, "falta")

	os.WriteFile(filepath.Join(k.keys.Dir, seal.KeyFile), key, 0o600)
	k.mustOpen()
	if v := k.check(seal.KeyFile); !bytes.Equal(v, seal.CheckValue(key, seal.KeyFile)) {
		t.Fatalf("valor de comprobación: %x", v)
	}
	k.exec("DELETE FROM items") // ya no hace falta ninguna fila
	k.mustOpen()
	k.putKey(seal.KeyFile)
	k.refuses(seal.KeyFile, "no es la clave")
}

// Una app migrada que nadie ha usado todavía: su clave vale; sin ella no se crea
// otra, porque lo normal es que DATA_DIR no sea el suyo.
func TestKeysEmptyTables(t *testing.T) {
	k := newKeysTest(t, itemsTable)
	k.refuses(seal.KeyFile, "falta")
	k.putKey(seal.KeyFile)
	k.mustOpen()
	if k.check(seal.KeyFile) == nil {
		t.Fatal("no guarda el valor de comprobación")
	}
}

// Una app con datos que hasta ahora no cifraba nada empieza a hacerlo.
func TestKeysAppStartsSealing(t *testing.T) {
	k := newKeysTest(t, "CREATE TABLE items (id int); INSERT INTO items VALUES (1)")
	k.mustOpen()
	if k.check(seal.KeyFile) == nil {
		t.Fatal("no guarda el valor de comprobación")
	}
}

func TestKeysContexts(t *testing.T) {
	k := newKeysTest(t, itemsTable+"; CREATE TABLE posters (sealed bytea)")
	box := k.box(k.putKey(seal.KeyFile))

	// Contexto propio, y otro que cambia en cada fila y no se puede comprobar.
	k.keys.Contexts = map[string]string{"items.sealed": "x/cosas", "posters.sealed": ""}
	k.exec("INSERT INTO posters VALUES ($1)", box.SealString("x/posters/1", "a"))
	k.mustOpen()
	k.exec("DELETE FROM platform_meta; ")
	k.exec("INSERT INTO items VALUES (1, $1)", box.SealString("x/cosas", "a"))
	k.mustOpen()

	// Lo dañado, o lo de otra clave, no impide arrancar mientras algo se abra: la
	// app ya funcionaba así.
	k.exec("DELETE FROM platform_meta")
	k.exec("INSERT INTO items VALUES (2, 'roto'), (3, $1)", k.box(make([]byte, 32)).SealString("x/cosas", "a"))
	k.mustOpen()
	k.exec("DELETE FROM platform_meta")
	k.exec("DELETE FROM items WHERE id = 1")
	k.refuses(seal.KeyFile, "no es la clave")
}

func TestKeysDamagedFile(t *testing.T) {
	k := newKeysTest(t, "SELECT 1")
	k.putKey(seal.KeyFile)
	os.WriteFile(filepath.Join(k.keys.Dir, seal.KeyFile), []byte("corta"), 0o600)
	k.refuses(seal.KeyFile, "dañada")
}

// La segunda clave de una app se comprueba igual, con sus columnas.
func TestKeysExtra(t *testing.T) {
	const file = "clave-otra"
	k := newKeysTest(t, itemsTable+"; CREATE TABLE accounts (secret bytea)")
	k.keys.Extra = []app.ExtraKey{{File: file, Columns: []string{"accounts.secret"}, Open: func(b []byte) error {
		key, err := os.ReadFile(filepath.Join(k.keys.Dir, file))
		if err != nil {
			return err
		}
		_, err = k.box(key).Open("s", b)
		return err
	}}}
	k.putKey(seal.KeyFile)
	k.mustOpen() // sin nada suyo que descifrar, se crea
	key, err := os.ReadFile(filepath.Join(k.keys.Dir, file))
	if err != nil || !bytes.Equal(k.check(file), seal.CheckValue(key, file)) {
		t.Fatalf("segunda clave: %v", err)
	}

	// Lo suyo no cuenta para la primera clave, ni al revés.
	k.exec("DELETE FROM platform_meta")
	k.exec("INSERT INTO accounts VALUES ($1)", k.box(key).SealString("s", "secreto"))
	k.mustOpen()

	k.exec("DELETE FROM platform_meta WHERE key = $1", "clave/"+file)
	k.putKey(file)
	k.refuses(file, "no es la clave")
	os.Remove(filepath.Join(k.keys.Dir, file))
	k.refuses(file, "falta")
}

// Sin carpeta (tests), una clave que no se guarda y nada en la base.
func TestKeysWithoutDir(t *testing.T) {
	k := newKeysTest(t, itemsTable)
	k.keys.Dir = ""
	k.mustOpen()
	if k.check(seal.KeyFile) != nil {
		t.Fatal("guarda el valor de una clave de un solo uso")
	}
}

// Dos arranques a la vez de una app nueva acaban con la misma clave.
func TestKeysTwoAtOnce(t *testing.T) {
	k := newKeysTest(t, "SELECT 1")
	type result struct {
		box *seal.Box
		err error
	}
	c := make(chan result)
	for range 2 {
		go func() {
			b, err := k.open()
			c <- result{b, err}
		}()
	}
	a, b := <-c, <-c
	if a.err != nil || b.err != nil {
		t.Fatal(a.err, b.err)
	}
	if s, err := a.box.OpenString("x", b.box.SealString("x", "hola")); err != nil || s != "hola" {
		t.Fatalf("claves distintas: %v", err)
	}
}
