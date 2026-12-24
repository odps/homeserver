// Package db aplica las migraciones SQL de cada app dentro de su schema.
package db

import (
	"context"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type migration struct {
	version int
	name    string
	sql     string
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
// constan en <schema>.schema_migrations. Cada migración va en su transacción.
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
	conn, err := pool.Acquire(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()

	// Una migración tarda lo que tarde (cifrar una tabla entera, VACUUM FULL) y
	// espera a lo que haga falta: los límites del pool (platform/app) son para
	// las consultas de cada día. Al acabar, la conexión vuelve a tenerlos.
	if _, err := conn.Exec(ctx, "SET statement_timeout = 0; SET lock_timeout = 0"); err != nil {
		return err
	}
	defer conn.Exec(context.Background(), "RESET statement_timeout; RESET lock_timeout")

	// Evita que dos instancias migren a la vez.
	if _, err := conn.Exec(ctx, "SELECT pg_advisory_lock(hashtext($1))", schema); err != nil {
		return err
	}
	defer conn.Exec(context.Background(), "SELECT pg_advisory_unlock(hashtext($1))", schema)

	table := pgx.Identifier{schema, "schema_migrations"}.Sanitize()
	if _, err := conn.Exec(ctx, `CREATE TABLE IF NOT EXISTS `+table+` (
		version    integer PRIMARY KEY,
		name       text NOT NULL,
		applied_at timestamptz NOT NULL DEFAULT now())`); err != nil {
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

	var vacuum []string
	for _, m := range migs {
		if applied[m.version] {
			continue
		}
		err := pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, m.sql); err != nil {
				return err
			}
			if st, ok := steps[m.version]; ok && st.Run != nil {
				if err := st.Run(ctx, tx); err != nil {
					return err
				}
			}
			_, err := tx.Exec(ctx, "INSERT INTO "+table+" (version, name) VALUES ($1, $2)", m.version, m.name)
			return err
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
	for _, t := range vacuum {
		if _, err := conn.Exec(ctx, "VACUUM FULL "+pgx.Identifier{schema, t}.Sanitize()); err != nil {
			return fmt.Errorf("compactar %s: %w", t, err)
		}
	}
	return nil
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
		migs = append(migs, migration{version: v, name: name, sql: string(body)})
	}
	sort.Slice(migs, func(i, j int) bool { return migs[i].version < migs[j].version })
	return migs, nil
}
