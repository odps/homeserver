package db

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// MetaTable guarda en cada schema lo que la plataforma necesita saber de él: el
// valor de comprobación de sus claves (platform/app) y las sumas de las
// migraciones aplicadas. Nunca un secreto ni un dato de nadie. Una versión
// anterior de la app no la conoce y no la toca.
const MetaTable = "platform_meta"

// Querier es una conexión o una transacción.
type Querier interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

func metaTable(schema string) string { return pgx.Identifier{schema, MetaTable}.Sanitize() }

// EnsureMeta crea la tabla si falta. Se llama con el candado de WithLock.
func EnsureMeta(ctx context.Context, q Querier, schema string) error {
	_, err := q.Exec(ctx, `CREATE TABLE IF NOT EXISTS `+metaTable(schema)+` (key text PRIMARY KEY, value bytea NOT NULL)`)
	return err
}

// Meta lee un valor; nil si no está.
func Meta(ctx context.Context, q Querier, schema, key string) ([]byte, error) {
	var v []byte
	err := q.QueryRow(ctx, "SELECT value FROM "+metaTable(schema)+" WHERE key = $1", key).Scan(&v)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return v, err
}

// SetMeta guarda un valor.
func SetMeta(ctx context.Context, q Querier, schema, key string, value []byte) error {
	_, err := q.Exec(ctx, "INSERT INTO "+metaTable(schema)+" (key, value) VALUES ($1, $2) ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value", key, value)
	return err
}
