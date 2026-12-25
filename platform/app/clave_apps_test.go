package app_test

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"homeserver/platform/dbtest"
	"homeserver/platform/seal"
)

// sealedApps son las apps que cifran, con las columnas cuyo contexto no es
// «<app>/<tabla>». Está escrito aparte de los main.go a propósito: es lo que hay
// en las bases de datos de verdad, y cambiarlo sin migrar deja de leerlo.
var sealedApps = map[string]map[string]string{
	"agenda":    {"users.prefs_sealed": "agenda/prefs", "mail_accounts.secret": mailSecret},
	"asistente": {}, "cartera": {}, "casa": {}, "compra": {}, "gastos": {}, "habitos": {}, "noticias": {}, "papeles": {},
	"coche": {"prices.sealed": "coche/prices/28079"},
	"entreno": {"custom_exercises.sealed": "entreno/custom", "body_logs.sealed": "entreno/body",
		"nutrition_goals.sealed": "entreno/goals", "foods.sealed": "entreno/food", "food_logs.sealed": "entreno/meal"},
	"leer":   {"articles.body": "leer/articles.body"},
	"series": {"posters.sealed": "series/posters/1"},
}

// mailSecret marca lo que no se cifra con platform/seal, sino con la clave del correo.
const mailSecret = "(clave-correo)"

// unchecked son las columnas cuyo contexto lleva algo de la fila: si es lo único
// que hay, la clave no se puede comprobar y se da por buena.
var unchecked = []string{"coche prices.sealed", "series posters.sealed"}

// Cada app, con su binario de verdad, sobre el schema que dejó la versión
// anterior: con su clave arranca, haya lo que haya cifrado, y con otra o sin ella
// no. Es lo que pasa en el móvil al desplegar.
//
// Para que ninguna llegue a Setup (que arranca sus tareas y sale a internet), la
// última migración no consta como aplicada: después de mirar la clave, la app
// intenta repetirla, falla y termina.
func TestAppsWithPreviousSchema(t *testing.T) {
	if testing.Short() {
		t.Skip("compila todas las apps")
	}
	dsn := dbtest.Database(t)
	// Las apps que son un paquete van en hs, y su Spec está en app.go; las que quedan
	// tienen su propio binario.
	bin := t.TempDir()
	args := []string{"build", "-o", bin + string(filepath.Separator), "homeserver/cmd/hs"}
	commands := map[string][]string{}
	dirs, _ := filepath.Glob("../../apps/*")
	for _, dir := range dirs {
		name := filepath.Base(dir)
		b, err := os.ReadFile(filepath.Join(dir, "app.go"))
		commands[name] = []string{filepath.Join(bin, "hs"), "serve", "--apps=" + name}
		if errors.Is(err, os.ErrNotExist) {
			b, err = os.ReadFile(filepath.Join(dir, "main.go"))
			commands[name] = []string{filepath.Join(bin, name)}
			args = append(args, "homeserver/apps/"+name)
		}
		if err != nil {
			t.Fatal(err)
		}
		// Si una app nueva cifra, tiene que estar aquí.
		if _, listed := sealedApps[name]; listed != strings.Contains(string(b), "app.Keys{") {
			t.Errorf("%s: en sealedApps %v, y su código dice otra cosa", name, listed)
		}
	}
	if out, err := exec.Command("go", args...).CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	for name, contexts := range sealedApps {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			testApp(t, dsn, commands[name], name, contexts)
		})
	}
}

func testApp(t *testing.T, dsn string, args []string, name string, contexts map[string]string) {
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := conn.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	list := func(sql string, args ...any) []string {
		t.Helper()
		rows, _ := conn.Query(ctx, sql, args...)
		out, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
		return out
	}
	migrateBefore(t, name, exec)
	// Las filas del test llevan cualquier cosa: solo importa lo cifrado.
	for _, drop := range list(`SELECT format('ALTER TABLE %s DROP CONSTRAINT %I', conrelid::regclass, conname) FROM pg_constraint
		WHERE connamespace = $1::regnamespace AND contype IN ('c', 'f')`, name) {
		exec(drop)
	}

	dir := t.TempDir()
	keys := map[string][]byte{seal.KeyFile: newKey()}
	if name == "agenda" {
		keys["clave-correo"] = newKey()
	}
	putKeys := func(keys map[string][]byte) {
		t.Helper()
		for file, key := range keys {
			if err := os.WriteFile(filepath.Join(dir, file), key, 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	// run arranca la app y devuelve lo que dice antes de terminar.
	run := func() string {
		t.Helper()
		ctx, cancel := context.WithTimeout(ctx, time.Minute)
		defer cancel()
		cmd := command(ctx, args)
		cmd.Env = append(os.Environ(), "DATABASE_URL="+dsn, "DATA_DIR="+dir, "ADDR=127.0.0.1:0", "HS_DEV=1", "HS_PROXY_KEY_FILE=")
		out, err := cmd.CombinedOutput()
		if err == nil || ctx.Err() != nil {
			t.Fatalf("no ha terminado con un error: %v\n%s", err, out)
		}
		return string(out)
	}
	checks := func() []string {
		return list("SELECT key FROM platform_meta WHERE key LIKE 'clave/%' ORDER BY key")
	}
	starts := func(what string) {
		t.Helper()
		if out := run(); !strings.Contains(out, `err="migración `) {
			t.Errorf("%s: la clave es la suya y no la acepta:\n%s", what, out)
		}
		if got := checks(); len(got) != len(keys) {
			t.Errorf("%s: valores de comprobación %v, quiero %d", what, got, len(keys))
		}
	}
	refuses := func(what, why, file string) {
		t.Helper()
		if out := run(); !strings.Contains(out, "claves de datos: ") || !strings.Contains(out, why) || !strings.Contains(out, file) {
			t.Errorf("%s: quería que no arrancara (%s):\n%s", what, why, out)
		}
	}
	forget := func() { exec("DROP TABLE IF EXISTS platform_meta") }

	// Instalada y sin usar.
	putKeys(keys)
	starts("sin filas")
	forget()

	// Con una sola fila de una sola columna, para que cada contexto se pruebe solo.
	cols := list(`SELECT table_name || '.' || column_name FROM information_schema.columns
		WHERE table_schema = $1 AND data_type = 'bytea' ORDER BY 1`, name)
	if len(cols) == 0 {
		t.Fatal("no hay columnas cifradas")
	}
	for col := range contexts {
		if !slices.Contains(cols, col) {
			t.Errorf("%s no existe", col)
		}
	}
	for _, col := range cols {
		file := seal.KeyFile
		what, special := contexts[col]
		if !special {
			table, _, _ := strings.Cut(col, ".")
			what = name + "/" + table
		}
		var sealed []byte
		if what == mailSecret {
			file = "clave-correo"
			sealed = sealMail(t, keys[file])
		} else {
			box, err := seal.New(keys[file])
			if err != nil {
				t.Fatal(err)
			}
			sealed = box.SealString(what, "{}")
		}
		insertRow(t, name, col, sealed, list, exec)
		starts(col)

		// Con otra clave: con el valor guardado, y en el primer arranque.
		putKeys(map[string][]byte{file: newKey()})
		refuses(col+", otra clave", "no es la clave", file)
		forget()
		if slices.Contains(unchecked, name+" "+col) {
			starts(col + ", que no se puede comprobar")
			forget()
		} else {
			refuses(col+", otra clave en el primer arranque", "no es la clave", file)
			if got := checks(); slices.Contains(got, "clave/"+file) {
				t.Errorf("%s: guarda el valor de una clave que no es", col)
			}
		}
		os.Remove(filepath.Join(dir, file))
		refuses(col+", sin clave", "falta", file)
		if _, err := os.Stat(filepath.Join(dir, file)); err == nil {
			t.Errorf("%s: ha creado una clave nueva", col)
		}
		putKeys(keys)
		forget()
		table, _, _ := strings.Cut(col, ".")
		exec("TRUNCATE " + pgx.Identifier{table}.Sanitize())
	}
}

// migrateBefore deja el schema como lo dejaba la versión anterior: sus tablas y
// schema_migrations, sin platform_meta. La última migración no consta.
func migrateBefore(t *testing.T, name string, exec func(string, ...any)) {
	t.Helper()
	exec("CREATE SCHEMA " + name)
	exec("SET search_path = " + name)
	exec(`CREATE TABLE schema_migrations (version integer PRIMARY KEY, name text NOT NULL, applied_at timestamptz NOT NULL DEFAULT now())`)
	files, _ := filepath.Glob("../../apps/" + name + "/migrations/*.sql")
	if len(files) == 0 {
		t.Fatal("no hay migraciones")
	}
	for i, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		exec(string(b))
		if i < len(files)-1 {
			exec("INSERT INTO schema_migrations (version, name) VALUES ($1, $2)", i+1, filepath.Base(f))
		}
	}
}

// insertRow mete una fila con sealed en col y, en las demás columnas
// obligatorias, cualquier valor.
func insertRow(t *testing.T, schema, col string, sealed []byte, list func(string, ...any) []string, exec func(string, ...any)) {
	t.Helper()
	table, column, _ := strings.Cut(col, ".")
	names, values := []string{pgx.Identifier{column}.Sanitize()}, []string{"$1"}
	for _, c := range list(`SELECT column_name || ' ' || data_type FROM information_schema.columns
		WHERE table_schema = $1 AND table_name = $2 AND column_name <> $3
			AND is_nullable = 'NO' AND column_default IS NULL AND is_identity = 'NO' AND is_generated = 'NEVER'`, schema, table, column) {
		n, typ, _ := strings.Cut(c, " ")
		v, ok := map[string]string{"text": "'x'", "bigint": "1", "integer": "1", "smallint": "1", "numeric": "1", "double precision": "1", "real": "1",
			"boolean": "false", "date": "now()", "timestamp with time zone": "now()", "bytea": `'\x00'`, "jsonb": "'{}'", "ARRAY": "'{}'"}[typ]
		if !ok {
			t.Fatalf("%s.%s: el test no sabe rellenar un %s", table, n, typ)
		}
		names, values = append(names, pgx.Identifier{n}.Sanitize()), append(values, v)
	}
	exec(fmt.Sprintf("INSERT INTO %s (%s) VALUES (%s)", pgx.Identifier{table}.Sanitize(), strings.Join(names, ", "), strings.Join(values, ", ")), sealed)
}

func newKey() []byte {
	k := make([]byte, 32)
	rand.Read(k)
	return k
}

// sealMail cifra como apps/agenda/crypt.go: AES-GCM con la clave tal cual y el
// nonce delante.
func sealMail(t *testing.T, key []byte) []byte {
	block, err := aes.NewCipher(key)
	if err != nil {
		t.Fatal(err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatal(err)
	}
	nonce := make([]byte, aead.NonceSize())
	rand.Read(nonce)
	return aead.Seal(nonce, nonce, []byte("secreto"), nil)
}

func command(ctx context.Context, args []string) *exec.Cmd {
	bin := args[0]
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	return exec.CommandContext(ctx, bin, args[1:]...)
}
