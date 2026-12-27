package plantilla

import (
	"context"
	"errors"
	"math"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"homeserver/platform/app"
	"homeserver/platform/ops"
	"homeserver/platform/seal"
	"homeserver/platform/textx"
)

const (
	maxItems = 2000 // de una persona
	maxTitle = 120
	maxNote  = 2000
)

// sealItem es el contexto de cifrado: lo de una tabla no se descifra como otra.
const sealItem = "plantilla/items"

type item struct {
	ID      int64  // el de las direcciones de la web
	UID     string // y el de las operaciones, que vale fuera de esta base
	Rev     int64  // cambia con cada cambio; lo pone la base
	Created time.Time
	itemData
}

// itemData es lo que va cifrado.
type itemData struct {
	Title string `json:"titulo"`
	Note  string `json:"nota,omitempty"`
}

// clean deja lo escrito como se guarda, o dice qué le falta.
func (d itemData) clean() (itemData, error) {
	d.Title, d.Note = textx.Line(d.Title, maxTitle), textx.Clip(d.Note, maxNote)
	if d.Title == "" {
		return d, ops.Invalid("title", "Falta el título.")
	}
	return d, nil
}

// store guarda lo de cada persona. Todas las consultas filtran por el dueño.
type store struct {
	db interface { // el pool o, en una operación, su transacción
		Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
		Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	}
	box *seal.Box
	now func() time.Time
}

// in es el store dentro de una operación. Usar allí el pool sería esperarse a sí misma: la
// app solo tiene dos conexiones.
func (s *store) in(c *ops.Call) *store {
	return &store{db: c.Tx, box: s.box, now: func() time.Time { return c.Now }}
}

func (s *store) scan(row pgx.CollectableRow) (item, error) {
	var it item
	var sealed []byte
	if err := row.Scan(&it.ID, &it.UID, &it.Rev, &it.Created, &sealed); err != nil {
		return it, err
	}
	return it, s.box.OpenJSON(sealItem, sealed, &it.itemData)
}

const columns = `id, uid::text, rev, created_at, sealed`

// list son los de una persona, del más nuevo al más antiguo.
func (s *store) list(ctx context.Context, owner string) ([]item, error) {
	return s.page(ctx, owner, math.MaxInt64, maxItems)
}

// page son los n que van detrás de before, un id.
func (s *store) page(ctx context.Context, owner string, before int64, n int) ([]item, error) {
	rows, _ := s.db.Query(ctx, `SELECT `+columns+` FROM items WHERE owner = $1 AND id < $2 ORDER BY id DESC LIMIT $3`, owner, before, n)
	return pgx.CollectRows(rows, s.scan)
}

func (s *store) byUID(ctx context.Context, owner string, uids []string) ([]item, error) {
	rows, _ := s.db.Query(ctx, `SELECT `+columns+` FROM items WHERE owner = $1 AND uid = ANY($2::uuid[])`, owner, uids)
	return pgx.CollectRows(rows, s.scan)
}

func (s *store) get(ctx context.Context, owner string, id int64) (item, error) {
	rows, _ := s.db.Query(ctx, `SELECT `+columns+` FROM items WHERE owner = $1 AND id = $2`, owner, id)
	it, err := pgx.CollectExactlyOneRow(rows, s.scan)
	if errors.Is(err, pgx.ErrNoRows) {
		err = app.ErrNotFound
	}
	return it, err
}

func (s *store) add(ctx context.Context, owner string, d itemData) (item, error) {
	d, err := d.clean()
	if err != nil {
		return item{}, err
	}
	sealed, err := s.box.SealJSON(sealItem, d)
	if err != nil {
		return item{}, err
	}
	rows, _ := s.db.Query(ctx, `INSERT INTO items (owner, created_at, sealed)
		SELECT $1, $2, $3 WHERE (SELECT count(*) FROM items WHERE owner = $1) < $4 RETURNING `+columns, owner, s.now(), sealed, maxItems)
	it, err := pgx.CollectExactlyOneRow(rows, s.scan)
	if errors.Is(err, pgx.ErrNoRows) {
		err = app.Bad("Has llegado al máximo de apuntes. Borra alguno.")
	}
	return it, err
}

func (s *store) update(ctx context.Context, owner string, id int64, d itemData) error {
	d, err := d.clean()
	if err != nil {
		return err
	}
	sealed, err := s.box.SealJSON(sealItem, d)
	if err != nil {
		return err
	}
	return s.one(ctx, `UPDATE items SET sealed = $3 WHERE owner = $1 AND id = $2`, owner, id, sealed)
}

func (s *store) delete(ctx context.Context, owner string, id int64) error {
	return s.one(ctx, `DELETE FROM items WHERE owner = $1 AND id = $2`, owner, id)
}

// one ejecuta algo que tiene que cambiar una fila de la persona.
func (s *store) one(ctx context.Context, sql string, args ...any) error {
	tag, err := s.db.Exec(ctx, sql, args...)
	if err == nil && tag.RowsAffected() == 0 {
		return app.ErrNotFound
	}
	return err
}
