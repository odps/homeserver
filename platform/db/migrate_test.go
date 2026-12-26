package db_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"homeserver/platform/db"
	"homeserver/platform/dbtest"
)

func TestMigrateAppliesOnceInOrder(t *testing.T) {
	ctx := context.Background()
	schema, pool := dbtest.Schema(t)
	files := fstest.MapFS{
		"m/002_insert.sql": {Data: []byte("INSERT INTO t VALUES (1)")},
		"m/001_create.sql": {Data: []byte("CREATE TABLE t (n int)")},
	}
	for range 2 {
		if err := db.Migrate(ctx, pool, schema, files, "m"); err != nil {
			t.Fatal(err)
		}
	}
	var n int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM t").Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("filas en t = %d, quiero 1", n)
	}
}

func TestMigrateRollsBackFailedMigration(t *testing.T) {
	ctx := context.Background()
	schema, pool := dbtest.Schema(t)
	files := fstest.MapFS{
		"m/001_ok.sql":  {Data: []byte("CREATE TABLE a (n int)")},
		"m/002_bad.sql": {Data: []byte("CREATE TABLE b (n int); SELECT no_existe()")},
	}
	if err := db.Migrate(ctx, pool, schema, files, "m"); err == nil {
		t.Fatal("quería un error")
	}
	var b *string
	pool.QueryRow(ctx, "SELECT to_regclass('b')::text").Scan(&b)
	if b != nil {
		t.Fatal("la tabla b no debería existir tras el fallo")
	}
	var v int
	pool.QueryRow(ctx, "SELECT max(version) FROM schema_migrations").Scan(&v)
	if v != 1 {
		t.Fatalf("última migración = %d, quiero 1", v)
	}
}

func TestMigrateRejectsBadNames(t *testing.T) {
	_, pool := dbtest.Schema(t)
	files := fstest.MapFS{"m/sin_numero.sql": {Data: []byte("SELECT 1")}}
	if err := db.Migrate(context.Background(), pool, "x", files, "m"); err == nil {
		t.Fatal("quería un error por el nombre")
	}
}

func TestMigrateSteps(t *testing.T) {
	ctx := context.Background()
	schema, pool := dbtest.Schema(t)
	files := fstest.MapFS{
		"m/001_create.sql": {Data: []byte("CREATE TABLE t (n int); INSERT INTO t VALUES (1), (2)")},
		"m/002_double.sql": {Data: []byte("ALTER TABLE t ADD COLUMN d int")},
	}
	runs := 0
	steps := map[int]db.Step{2: {Run: func(ctx context.Context, tx pgx.Tx) error {
		runs++
		_, err := tx.Exec(ctx, "UPDATE t SET d = n * 2")
		return err
	}, Vacuum: []string{"t"}}}
	for range 2 {
		if err := db.MigrateSteps(ctx, pool, schema, files, "m", steps); err != nil {
			t.Fatal(err)
		}
	}
	var sum int
	pool.QueryRow(ctx, "SELECT sum(d) FROM t").Scan(&sum)
	if runs != 1 || sum != 6 {
		t.Fatalf("pasos = %d, suma = %d", runs, sum)
	}

	// Si el paso falla, tampoco queda el SQL de su migración.
	_, pool2 := dbtest.Schema(t)
	bad := map[int]db.Step{2: {Run: func(context.Context, pgx.Tx) error { return errors.New("no") }}}
	if err := db.MigrateSteps(ctx, pool2, "x", files, "m", bad); err == nil {
		t.Fatal("quería un error")
	}
	var col *string
	pool2.QueryRow(ctx, "SELECT column_name::text FROM information_schema.columns WHERE table_name = 't' AND column_name = 'd' AND table_schema = current_schema()").Scan(&col)
	if col != nil {
		t.Fatal("la columna d no debería existir tras el fallo del paso")
	}
	if err := db.MigrateSteps(ctx, pool2, "x", files, "m", map[int]db.Step{7: {}}); err == nil {
		t.Fatal("quería un error por un paso sin fichero")
	}
}

// El límite de cada consulta (platform/app) no vale para una migración, que puede
// cifrar una tabla entera, pero a un bloqueo no espera para siempre. Los del pool
// vuelven al terminar.
func TestMigrateTimeouts(t *testing.T) {
	ctx := context.Background()
	schema, pool := dbtest.Schema(t)
	const q = "SELECT current_setting('statement_timeout') || ' ' || current_setting('lock_timeout')"
	files := fstest.MapFS{"m/001_t.sql": {Data: []byte("CREATE TABLE t AS " + q + " AS limits")}}
	var during, inSQL string
	steps := map[int]db.Step{1: {Run: func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, q).Scan(&during)
	}}}
	if err := db.MigrateSteps(ctx, pool, schema, files, "m", steps); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, "SELECT limits FROM t").Scan(&inSQL); err != nil {
		t.Fatal(err)
	}
	if during != "0 5s" || inSQL != "0 5s" {
		t.Errorf("límites durante la migración: %q en el SQL, %q en el paso", inSQL, during)
	}
	if n := pool.Stat().TotalConns(); n != 1 {
		t.Fatalf("%d conexiones: la que se mira no es la de la migración", n)
	}
	var after string
	if err := pool.QueryRow(ctx, q).Scan(&after); err != nil || after != "30s 5s" {
		t.Errorf("límites después: %q (%v)", after, err)
	}
}

// sums da lo guardado de cada migración en platform_meta.
func sums(t *testing.T, pool *pgxpool.Pool) map[string]string {
	t.Helper()
	rows, _ := pool.Query(context.Background(), "SELECT key, encode(value, 'hex') FROM platform_meta")
	out := map[string]string{}
	var k, v string
	if _, err := pgx.ForEachRow(rows, []any{&k, &v}, func() error { out[k] = v; return nil }); err != nil {
		t.Fatal(err)
	}
	return out
}

// Con un fichero ya aplicado y cambiado no se arranca, ni se aplica nada de lo nuevo.
// Poner la clase o guardarlo con finales de línea de Windows no es cambiarlo.
func TestMigrateChecksums(t *testing.T) {
	ctx := context.Background()
	schema, pool := dbtest.Schema(t)
	const one, two = "CREATE TABLE a (n int);\nCREATE TABLE b (n int);\n", "CREATE TABLE c (n int)"
	migrate := func(one, two string, more ...string) error {
		files := fstest.MapFS{"m/001_a.sql": {Data: []byte(one)}, "m/002_c.sql": {Data: []byte(two)}}
		for _, sql := range more {
			files["m/003_d.sql"] = &fstest.MapFile{Data: []byte(sql)}
		}
		return db.Migrate(ctx, pool, schema, files, "m")
	}
	if err := migrate(one, two); err != nil {
		t.Fatal(err)
	}
	first := sums(t, pool)
	if len(first) != 2 || first["migracion/001"] == first["migracion/002"] {
		t.Fatalf("sumas: %v", first)
	}
	for name, same := range map[string]string{"igual": one, "con clase": "-- clase: expand\n" + one, "de Windows": strings.ReplaceAll(one, "\n", "\r\n"),
		"con clase y de Windows": "-- clase: expand\r\n" + strings.ReplaceAll(one, "\n", "\r\n")} {
		if err := migrate(same, two); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	for range 2 { // en cada arranque: fallar una vez no da por bueno el cambio
		if err := migrate(one, two+";", "CREATE TABLE d (n int)"); !errors.Is(err, db.ErrChanged) || !strings.Contains(err.Error(), "002_c.sql") {
			t.Errorf("con el fichero cambiado: %v", err)
		}
	}
	var d *string
	if pool.QueryRow(ctx, "SELECT to_regclass('d')::text").Scan(&d); d != nil {
		t.Error("ha aplicado la nueva")
	}
	if now := sums(t, pool); !maps.Equal(now, first) {
		t.Errorf("las sumas han cambiado: %v, eran %v", now, first)
	}
	if err := migrate(one, two); err != nil { // al dejarlo como estaba
		t.Error(err)
	}

	// Lo que aplicó una versión que no guardaba sumas ni tenía la tabla.
	if _, err := pool.Exec(ctx, "DROP TABLE platform_meta"); err != nil {
		t.Fatal(err)
	}
	if err := migrate(one, two); err != nil || !maps.Equal(sums(t, pool), first) {
		t.Errorf("sumas de lo ya aplicado: %v, %v", sums(t, pool), err)
	}
}

func TestMigrationClass(t *testing.T) {
	files := fstest.MapFS{
		"m/001_a.sql": {Data: []byte("-- clase: expand\nSELECT 1")},
		"m/002_b.sql": {Data: []byte("--clase:contract\r\nSELECT 1")},
		"m/003_c.sql": {Data: []byte("-- Lo que sea.\n-- clase: data\nSELECT 1")},
		"m/004_d.sql": {Data: []byte("-- clase: data")},
	}
	list, err := db.List(files, "m")
	if err != nil {
		t.Fatal(err)
	}
	want := []db.Info{{Version: 1, Name: "001_a.sql", Class: db.Expand}, {Version: 2, Name: "002_b.sql", Class: db.Contract},
		{Version: 3, Name: "003_c.sql", Class: db.NoClass}, {Version: 4, Name: "004_d.sql", Class: db.Data}}
	if !slices.Equal(list, want) {
		t.Fatalf("clases: %+v", list)
	}
	files["m/005_e.sql"] = &fstest.MapFile{Data: []byte("-- clase: expandir\nSELECT 1")}
	if _, err := db.List(files, "m"); err == nil || !strings.Contains(err.Error(), "005_e.sql") {
		t.Fatalf("acepta una clase que no existe: %v", err)
	}
}

// Una tabla ocupada no deja la migración, ni a quien espera detrás, colgada para
// siempre: se rinde, y si se libera entre medias, acaba bien.
func TestMigrateLockedTable(t *testing.T) {
	db.SetLockTimes(t, 50*time.Millisecond, 10*time.Millisecond)
	ctx := context.Background()
	schema, pool := dbtest.Schema(t)
	files := fstest.MapFS{"m/001_a.sql": {Data: []byte("CREATE TABLE a (n int)")}}
	if err := db.Migrate(ctx, pool, schema, files, "m"); err != nil {
		t.Fatal(err)
	}
	files["m/002_b.sql"] = &fstest.MapFile{Data: []byte("ALTER TABLE a ADD COLUMN m int")}
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, "SELECT * FROM a"); err != nil {
		t.Fatal(err)
	}
	limited, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var pg *pgconn.PgError
	var log bytes.Buffer
	before := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, nil)))
	err = db.Migrate(limited, pool, schema, files, "m")
	slog.SetDefault(before)
	if !errors.As(err, &pg) || pg.Code != "55P03" {
		t.Fatalf("con la tabla ocupada: %v", err)
	}
	if !strings.Contains(log.String(), "app="+schema) { // en el proceso hay varias apps
		t.Errorf("no dice de qué app es: %s", &log)
	}

	runs := 0
	steps := map[int]db.Step{1: {}, 2: {Run: func(context.Context, pgx.Tx) error { runs++; return nil }}}
	db.SetLockTimes(t, 200*time.Millisecond, 10*time.Millisecond)
	done := make(chan struct{})
	time.AfterFunc(300*time.Millisecond, func() { tx.Rollback(ctx); close(done) })
	defer func() { <-done }()
	if err := db.MigrateSteps(limited, pool, schema, files, "m", steps); err != nil || runs != 1 {
		t.Fatalf("al liberarse la tabla: %v, %d pasos", err, runs)
	}
}
