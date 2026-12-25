package app

import (
	"context"
	"crypto/hmac"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"homeserver/platform/db"
	"homeserver/platform/seal"
)

// Keys son las claves con las que una app cifra lo que guarda en su schema.
type Keys struct {
	// Dir es la carpeta de las claves. En el Spec de una app va vacía: es su
	// DATA_DIR, y la pone Serve. Vacía en OpenKeys (tests), la clave solo dura lo que
	// el proceso.
	Dir string
	// Contexts dice con qué contexto (seal.Box.Seal) se cifra cada columna bytea,
	// «tabla.columna», si no es el de casi todas: «<app>/<tabla>». Con "" la columna
	// no se comprueba, porque su contexto cambia de una fila a otra.
	Contexts map[string]string
	// Extra son las claves que no son la de siempre (seal.KeyFile).
	Extra []ExtraKey
}

// ExtraKey es otra clave de la app, en su propio fichero de 32 bytes.
type ExtraKey struct {
	File    string
	Columns []string // las columnas, «tabla.columna», que cifra
	// Open dice si la clave, que es lo que hay en el fichero, descifra un valor.
	Open func(key, sealed []byte) error
}

// verifyRows son los valores que se intentan abrir de cada columna, empezando
// por los últimos, antes de decir que la clave no es la suya.
const verifyRows = 50

// OpenKeys abre las claves de la app y comprueba que son las de su schema. Una
// app que arranca con otra clave (DATA_DIR equivocado, una copia restaurada a
// medias) no solo no lee lo suyo: mezcla datos cifrados con dos claves. Por eso
// solo crea una clave si el schema no puede tener nada cifrado, y ante la duda
// devuelve un error y la app no arranca.
//
// La prueba es el valor de comprobación (seal.CheckValue) que queda en
// platform_meta. En un schema que aún no lo tiene, porque viene de una versión
// anterior, se prueba a abrir algo de lo que haya cifrado antes de guardarlo.
//
// Va antes de las migraciones: las hay que cifran (App.Steps).
func OpenKeys(ctx context.Context, pool *pgxpool.Pool, schema string, k Keys, log *slog.Logger) (*seal.Box, error) {
	if k.Dir == "" {
		return seal.Load("")
	}
	var box *seal.Box
	err := db.WithLock(ctx, pool, schema, func(conn *pgxpool.Conn) error {
		if err := db.EnsureMeta(ctx, conn, schema); err != nil {
			return err
		}
		cols, err := sealedColumns(ctx, conn, schema)
		if err != nil {
			return err
		}
		o := keyOpener{conn: conn, schema: schema, dir: k.Dir, log: log}

		own := slices.DeleteFunc(slices.Clone(cols), func(c string) bool {
			return slices.ContainsFunc(k.Extra, func(x ExtraKey) bool { return slices.Contains(x.Columns, c) })
		})
		err = o.open(ctx, keyUse{
			file:    seal.KeyFile,
			columns: own,
			// Con columnas cifradas, la app ya ha arrancado antes con una clave, aunque
			// aún no tenga filas. Sin ellas no hay nada que perder: es nueva, o de antes
			// de cifrar.
			started: func() (bool, error) { return len(own) > 0, nil },
			loaded:  func(key []byte) (err error) { box, err = seal.New(key); return err },
			try: func(col string, sealed []byte) (known, ok bool) {
				what, declared := k.Contexts[col]
				if !declared {
					table, _, _ := strings.Cut(col, ".")
					what = schema + "/" + table
				}
				if what == "" {
					return false, false
				}
				_, err := box.Open(what, sealed)
				return true, err == nil
			},
		})
		if err != nil {
			return err
		}
		for _, x := range k.Extra {
			used := slices.DeleteFunc(slices.Clone(x.Columns), func(c string) bool { return !slices.Contains(cols, c) })
			var key []byte
			if err := o.open(ctx, keyUse{
				file:    x.File,
				columns: used,
				started: func() (bool, error) { return o.hasRows(ctx, used) },
				loaded:  func(k []byte) error { key = k; return nil },
				try:     func(_ string, sealed []byte) (known, ok bool) { return true, x.Open(key, sealed) == nil },
			}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("claves de datos: %w", err)
	}
	return box, nil
}

type keyOpener struct {
	conn   *pgxpool.Conn
	schema string
	dir    string
	log    *slog.Logger
}

// keyUse es una clave y lo que cifra.
type keyUse struct {
	file    string
	columns []string
	started func() (bool, error)                             // sin fichero ni valor de comprobación: ¿ha tenido que haber clave?
	loaded  func(key []byte) error                           // la clave ya leída, antes de try
	try     func(col string, sealed []byte) (known, ok bool) // known: se sabe cómo abrir esa columna
}

func (o keyOpener) open(ctx context.Context, u keyUse) error {
	path := filepath.Join(o.dir, u.file)
	metaKey := "clave/" + u.file
	check, err := db.Meta(ctx, o.conn, o.schema, metaKey)
	if err != nil {
		return err
	}
	key, err := seal.ReadKey(path)
	missing := errors.Is(err, os.ErrNotExist)
	if missing {
		started := check != nil
		if !started {
			if started, err = u.started(); err != nil {
				return err
			}
		}
		if started {
			return fmt.Errorf("falta %s y el schema %s ya tiene datos: no se crea otra clave, que no podría leerlos. Restaura el fichero de una copia o corrige DATA_DIR", path, o.schema)
		}
		// Primero el fichero y luego el valor: si se corta entre los dos, el
		// siguiente arranque encuentra la clave y nada cifrado.
		o.log.Info("clave de datos nueva", "fichero", u.file)
		key, err = seal.CreateKey(path)
	}
	if err != nil {
		return err
	}
	if err := u.loaded(key); err != nil {
		return err
	}
	want := seal.CheckValue(key, u.file)
	if check != nil {
		if !hmac.Equal(check, want) {
			return o.wrongKey(path)
		}
		return nil
	}
	if !missing {
		if err := o.verify(ctx, path, u); err != nil {
			return err
		}
	}
	return db.SetMeta(ctx, o.conn, o.schema, metaKey, want)
}

func (o keyOpener) wrongKey(path string) error {
	return fmt.Errorf("%s no es la clave que cifró los datos del schema %s: no se arranca, para no mezclar datos de dos claves. Restaura el fichero de una copia o corrige DATA_DIR", path, o.schema)
}

// verify prueba la clave con lo que ya hay cifrado. Basta con que abra algo: si
// en alguna columna no abre nada, se avisa, pero la app ya funcionaba así.
func (o keyOpener) verify(ctx context.Context, path string, u keyUse) error {
	var opened, failed []string
	for _, col := range u.columns {
		known, ok, err := o.tryColumn(ctx, col, u.try)
		switch {
		case err != nil:
			return err
		case ok:
			opened = append(opened, col)
		case known:
			failed = append(failed, col)
		}
	}
	if len(failed) > 0 {
		if len(opened) == 0 {
			return o.wrongKey(path)
		}
		o.log.Warn("hay datos cifrados que la clave no abre", "fichero", u.file, "columnas", strings.Join(failed, " "))
	}
	o.log.Info("clave de datos comprobada por primera vez", "fichero", u.file, "columnas", len(opened))
	return nil
}

// tryColumn dice si algún valor de la columna se abre, y si había alguno que
// se supiera cómo abrir. Un error es solo de la base de datos.
func (o keyOpener) tryColumn(ctx context.Context, col string, try func(string, []byte) (bool, bool)) (known, ok bool, err error) {
	table, column := o.idents(col)
	// ctid es el sitio de la fila en la tabla: del final, casi siempre lo último.
	rows, err := o.conn.Query(ctx, "SELECT "+column+" FROM "+table+" WHERE "+column+" IS NOT NULL ORDER BY ctid DESC LIMIT $1", verifyRows)
	if err != nil {
		return false, false, err
	}
	defer rows.Close()
	for rows.Next() {
		var sealed []byte
		if err := rows.Scan(&sealed); err != nil {
			return false, false, err
		}
		k, opened := try(col, sealed)
		if opened {
			return true, true, nil
		}
		known = known || k
	}
	return known, false, rows.Err()
}

func (o keyOpener) hasRows(ctx context.Context, cols []string) (bool, error) {
	for _, col := range cols {
		table, column := o.idents(col)
		var any bool
		if err := o.conn.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM "+table+" WHERE "+column+" IS NOT NULL)").Scan(&any); err != nil || any {
			return any, err
		}
	}
	return false, nil
}

func (o keyOpener) idents(col string) (table, column string) {
	t, c, _ := strings.Cut(col, ".")
	return pgx.Identifier{o.schema, t}.Sanitize(), pgx.Identifier{c}.Sanitize()
}

// sealedColumns son las columnas bytea del schema, «tabla.columna»: las apps no
// guardan en bytea nada que no esté cifrado.
func sealedColumns(ctx context.Context, conn *pgxpool.Conn, schema string) ([]string, error) {
	rows, err := conn.Query(ctx, `SELECT c.relname::text || '.' || a.attname::text
		FROM pg_attribute a JOIN pg_class c ON c.oid = a.attrelid JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = $1 AND c.relkind = 'r' AND a.atttypid = 'bytea'::regtype
			AND a.attnum > 0 AND NOT a.attisdropped AND c.relname <> $2
		ORDER BY 1`, schema, db.MetaTable)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}
