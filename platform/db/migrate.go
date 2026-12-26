// Package db aplica las migraciones SQL de cada app dentro de su schema.
package db

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"path"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

type migration struct {
	version int
	name    string
	sql     string
	class   Class
	sum     []byte
}

// Step es una migración en Go que acompaña al fichero NNN del mismo número:
// corre en su misma transacción, después del SQL (por ejemplo, para cifrar lo
// que ya hay guardado). Vacuum son las tablas que, al terminar, se reescriben
// con VACUUM FULL para que no queden en disco las versiones antiguas de las
// filas.
type Step struct {
	Run    func(ctx context.Context, tx pgx.Tx) error
	Vacuum []string
}

// Migrate aplica en orden los ficheros "NNN_descripcion.sql" de dir que aún no
// constan en <schema>.schema_migrations. Cada migración va en su transacción. Una ya
// aplicada no se puede cambiar (ErrChanged), salvo la línea de su clase.
// El schema debe existir: lo crea el aprovisionamiento con el rol de la app.
func Migrate(ctx context.Context, pool *pgxpool.Pool, schema string, files fs.FS, dir string) error {
	return MigrateSteps(ctx, pool, schema, files, dir, nil)
}

// MigrateSteps es Migrate con pasos en Go (ver Step).
func MigrateSteps(ctx context.Context, pool *pgxpool.Pool, schema string, files fs.FS, dir string, steps map[int]Step) error {
	migs, err := load(files, dir)
	if err != nil {
		return err
	}
	for v := range steps {
		if !slices.ContainsFunc(migs, func(m migration) bool { return m.version == v }) {
			return fmt.Errorf("el paso %03d no tiene su fichero de migración", v)
		}
	}
	return WithLock(ctx, pool, schema, func(conn *pgxpool.Conn) error {
		return migrate(ctx, conn, schema, migs, steps)
	})
}

// WithLock hace fn con el candado de arranque del schema: evita que dos
// instancias migren, o miren su clave (platform/app), a la vez.
//
// La conexión va sin los límites del pool (platform/app), que son para las
// consultas de cada día: una migración tarda lo que tarde (cifrar una tabla
// entera, VACUUM FULL), y al candado se espera lo que haga falta. Al acabar, la
// conexión vuelve a tenerlos.
func WithLock(ctx context.Context, pool *pgxpool.Pool, schema string, fn func(*pgxpool.Conn) error) error {
	conn, err := pool.Acquire(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	if _, err := conn.Exec(ctx, "SET statement_timeout = 0; SET lock_timeout = 0"); err != nil {
		return err
	}
	defer conn.Exec(context.Background(), "RESET statement_timeout; RESET lock_timeout")

	if _, err := conn.Exec(ctx, "SELECT pg_advisory_lock(hashtext($1))", schema); err != nil {
		return err
	}
	defer conn.Exec(context.Background(), "SELECT pg_advisory_unlock(hashtext($1))", schema)
	return fn(conn)
}

func migrate(ctx context.Context, conn *pgxpool.Conn, schema string, migs []migration, steps map[int]Step) error {
	table := pgx.Identifier{schema, "schema_migrations"}.Sanitize()
	if _, err := conn.Exec(ctx, `CREATE TABLE IF NOT EXISTS `+table+` (
		version    integer PRIMARY KEY,
		name       text NOT NULL,
		applied_at timestamptz NOT NULL DEFAULT now())`); err != nil {
		return err
	}
	if err := EnsureMeta(ctx, conn, schema); err != nil {
		return err
	}
	applied := map[int]bool{}
	rows, err := conn.Query(ctx, "SELECT version FROM "+table)
	if err != nil {
		return err
	}
	for rows.Next() {
		var v int
		if err := rows.Scan(&v); err != nil {
			return err
		}
		applied[v] = true
	}
	if err := rows.Err(); err != nil {
		return err
	}

	// Todas antes de aplicar ninguna: si algo no cuadra, la base se queda como estaba.
	for _, m := range migs {
		if applied[m.version] {
			if err := checkApplied(ctx, conn, schema, m); err != nil {
				return err
			}
		}
	}

	var vacuum []string
	for _, m := range migs {
		if applied[m.version] {
			continue
		}
		err := retryLocked(ctx, schema, m.name, func() error {
			return pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
				if _, err := tx.Exec(ctx, "SELECT set_config('lock_timeout', $1, true)", strconv.FormatInt(lockTimeout.Milliseconds(), 10)); err != nil {
					return err
				}
				if _, err := tx.Exec(ctx, m.sql); err != nil {
					return err
				}
				if st, ok := steps[m.version]; ok && st.Run != nil {
					if err := st.Run(ctx, tx); err != nil {
						return err
					}
				}
				if _, err := tx.Exec(ctx, "INSERT INTO "+table+" (version, name) VALUES ($1, $2)", m.version, m.name); err != nil {
					return err
				}
				return SetMeta(ctx, tx, schema, m.sumKey(), m.sum)
			})
		})
		if err != nil {
			return fmt.Errorf("migración %s: %w", m.name, err)
		}
		for _, t := range steps[m.version].Vacuum {
			if !slices.Contains(vacuum, t) {
				vacuum = append(vacuum, t)
			}
		}
	}
	// Aquí sin límite de espera: la migración ya consta como aplicada y un VACUUM
	// que se rindiera no se repetiría, y dejaría en disco lo que había en claro.
	for _, t := range vacuum {
		if _, err := conn.Exec(ctx, "VACUUM FULL "+pgx.Identifier{schema, t}.Sanitize()); err != nil {
			return fmt.Errorf("compactar %s: %w", t, err)
		}
	}
	return nil
}

// Una migración que espera por una tabla ocupada (una copia, una transacción
// olvidada) hace esperar detrás de ella a todas las consultas de esa tabla. Por
// eso se rinde pronto y lo vuelve a intentar: entre intentos pasan las demás. En
// total no llega a los 45 s que da el updater a una app para arrancar.
var (
	lockTimeout = 5 * time.Second
	lockPause   = time.Second
)

const lockTries = 5

// retryLocked repite fn, que es una transacción entera, si no consigue un bloqueo.
func retryLocked(ctx context.Context, schema, name string, fn func() error) error {
	for try := 1; ; try++ {
		err := fn()
		var pg *pgconn.PgError
		if !errors.As(err, &pg) || pg.Code != "55P03" || try == lockTries { // lock_not_available
			return err
		}
		slog.Warn("migración a la espera: la tabla está ocupada", "app", schema, "migracion", name, "intento", try)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(lockPause):
		}
	}
}

// sumKey es dónde se guarda la suma de la migración en platform_meta.
func (m migration) sumKey() string { return fmt.Sprintf("migracion/%03d", m.version) }

// ErrChanged es que el fichero de una migración ya aplicada no es el que se aplicó.
var ErrChanged = errors.New("ya se aplicó con otro contenido")

// checkApplied da ErrChanged si el fichero de una migración ya aplicada no es el que
// se aplicó, y con eso la app no arranca: lo que se le haya cambiado no está en esta
// base de datos, y la app contaría con ello. La suma guardada no se toca: basta con
// volver a poner el fichero como estaba. Las que aplicó una versión que aún no guardaba
// la suma se dan por buenas como están.
func checkApplied(ctx context.Context, conn *pgxpool.Conn, schema string, m migration) error {
	sum, err := Meta(ctx, conn, schema, m.sumKey())
	if err != nil {
		return err
	}
	if sum == nil {
		return SetMeta(ctx, conn, schema, m.sumKey(), m.sum)
	}
	if !bytes.Equal(sum, m.sum) {
		return fmt.Errorf("la migración %s de %s %w: hay que dejar el fichero como estaba y poner el cambio en una migración nueva", m.name, schema, ErrChanged)
	}
	return nil
}

// Info describe un fichero de migración.
type Info struct {
	Version int
	Name    string
	Class   Class
}

// List devuelve las migraciones de dir, en orden, sin tocar la base de datos.
func List(files fs.FS, dir string) ([]Info, error) {
	migs, err := load(files, dir)
	if err != nil {
		return nil, err
	}
	out := make([]Info, len(migs))
	for i, m := range migs {
		out[i] = Info{m.version, m.name, m.class}
	}
	return out, nil
}

// Class es la clase de una migración. Se declara, si se quiere, en la primera
// línea del fichero: «-- clase: expand». De momento solo informa (List).
type Class string

const (
	NoClass  Class = ""         // sin declarar
	Expand   Class = "expand"   // añade: la versión anterior sigue funcionando
	Data     Class = "data"     // rellena o reescribe datos
	Contract Class = "contract" // borra o restringe: no se puede volver a la anterior
)

// splitClass separa la clase de la primera línea y el resto del fichero.
func splitClass(sql string) (Class, string, error) {
	first, rest, _ := strings.Cut(sql, "\n")
	comment, ok := strings.CutPrefix(strings.TrimSpace(first), "--")
	if !ok {
		return NoClass, sql, nil
	}
	val, ok := strings.CutPrefix(strings.TrimSpace(comment), "clase:")
	if !ok {
		return NoClass, sql, nil
	}
	switch c := Class(strings.TrimSpace(val)); c {
	case Expand, Data, Contract:
		return c, rest, nil
	}
	return NoClass, sql, fmt.Errorf("clase %q desconocida (expand, data o contract)", strings.TrimSpace(val))
}

func load(files fs.FS, dir string) ([]migration, error) {
	names, err := fs.Glob(files, path.Join(dir, "*.sql"))
	if err != nil {
		return nil, err
	}
	var migs []migration
	seen := map[int]string{}
	for _, p := range names {
		name := path.Base(p)
		num, _, ok := strings.Cut(name, "_")
		v, err := strconv.Atoi(num)
		if !ok || err != nil {
			return nil, fmt.Errorf("migración %s: el nombre debe empezar por NNN_", name)
		}
		if other, dup := seen[v]; dup {
			return nil, fmt.Errorf("migraciones %s y %s con el mismo número", other, name)
		}
		seen[v] = name
		body, err := fs.ReadFile(files, p)
		if err != nil {
			return nil, err
		}
		class, rest, err := splitClass(string(body))
		if err != nil {
			return nil, fmt.Errorf("migración %s: %w", name, err)
		}
		// La suma no cuenta la línea de la clase (se puede poner en una ya aplicada:
		// no cambia lo que hizo) ni los finales de línea de Windows.
		sum := sha256.Sum256([]byte(strings.ReplaceAll(rest, "\r\n", "\n")))
		migs = append(migs, migration{version: v, name: name, sql: string(body), class: class, sum: sum[:]})
	}
	sort.Slice(migs, func(i, j int) bool { return migs[i].version < migs[j].version })
	return migs, nil
}
