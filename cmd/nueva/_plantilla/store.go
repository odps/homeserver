package plantilla

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"homeserver/platform/app"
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
	ID      int64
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
		return d, app.Bad("Falta el título.")
	}
	return d, nil
}

// store guarda lo de cada persona. Todas las consultas filtran por el dueño.
type store struct {
	db  *pgxpool.Pool
	box *seal.Box
	now func() time.Time
}

func (s *store) scan(row pgx.CollectableRow) (item, error) {
	var it item
	var sealed []byte
	if err := row.Scan(&it.ID, &it.Created, &sealed); err != nil {
		return it, err
	}
	return it, s.box.OpenJSON(sealItem, sealed, &it.itemData)
}

// list son los de una persona, del más nuevo al más antiguo.
func (s *store) list(ctx context.Context, owner string) ([]item, error) {
	rows, _ := s.db.Query(ctx, `SELECT id, created_at, sealed FROM items WHERE owner = $1 ORDER BY id DESC`, owner)
	return pgx.CollectRows(rows, s.scan)
}

func (s *store) get(ctx context.Context, owner string, id int64) (item, error) {
	rows, _ := s.db.Query(ctx, `SELECT id, created_at, sealed FROM items WHERE owner = $1 AND id = $2`, owner, id)
	it, err := pgx.CollectExactlyOneRow(rows, s.scan)
	if errors.Is(err, pgx.ErrNoRows) {
		err = app.ErrNotFound
	}
	return it, err
}

func (s *store) add(ctx context.Context, owner string, d itemData) (item, error) {
	it := item{Created: s.now()}
	var err error
	if it.itemData, err = d.clean(); err != nil {
		return it, err
	}
	sealed, err := s.box.SealJSON(sealItem, it.itemData)
	if err != nil {
		return it, err
	}
	err = s.db.QueryRow(ctx, `INSERT INTO items (owner, created_at, sealed)
		SELECT $1, $2, $3 WHERE (SELECT count(*) FROM items WHERE owner = $1) < $4 RETURNING id`, owner, it.Created, sealed, maxItems).Scan(&it.ID)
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
