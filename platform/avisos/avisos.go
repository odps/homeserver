// Package avisos entrega a la pasarela los que una app tiene guardados en su tabla notices.
package avisos

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"

	"homeserver/platform/seal"
)

// keep es lo que se guarda un aviso, entregado o no.
const keep = 7 * 24 * time.Hour

// Aviso es uno pendiente. Kind y Ref son lo que diga Caja.Cols.
type Aviso struct {
	ID              int64
	Kind, Ref, Text string
}

// Caja es la tabla notices de una app.
type Caja struct {
	DB interface {
		Begin(ctx context.Context) (pgx.Tx, error)
	}
	Box   *seal.Box
	Use   string        // con qué uso se cifró el texto
	Fresh time.Duration // uno más viejo ya no se entrega
	Cols  string        // SQL fijo: las dos columnas del tipo y la referencia; vacío, no las hay
}

// Take da los pendientes de owner, por orden, y los marca como entregados. Todo va junto: si
// algo falla, o la pasarela se ha cansado de esperar, siguen pendientes para la ronda siguiente.
// Uno que no se puede descifrar tampoco consta como entregado y no estorba a los demás: el
// error sale en cuanto no hay otra cosa que dar.
func (c Caja) Take(ctx context.Context, owner string, now time.Time) (out []Aviso, err error) {
	cols := c.Cols
	if cols == "" {
		cols = `'', ''`
	}
	err = pgx.BeginFunc(ctx, c.DB, func(tx pgx.Tx) error {
		rows, _ := tx.Query(ctx, `SELECT id, sealed, `+cols+` FROM notices
			WHERE owner = $1 AND delivered_at IS NULL AND created_at > $2 ORDER BY created_at, id FOR UPDATE`, owner, now.Add(-c.Fresh))
		var a Aviso
		var sealed []byte
		var ids []int64
		var bad error
		if _, err := pgx.ForEachRow(rows, []any{&a.ID, &sealed, &a.Kind, &a.Ref}, func() error {
			text, err := c.Box.OpenString(c.Use, sealed)
			if err != nil {
				bad = err
				return nil
			}
			a.Text = text
			out, ids = append(out, a), append(ids, a.ID)
			return nil
		}); err != nil {
			return err
		}
		if len(ids) == 0 && bad != nil {
			return bad
		}
		if len(ids) > 0 {
			if _, err := tx.Exec(ctx, `UPDATE notices SET delivered_at = $2 WHERE id = ANY($1)`, ids, now); err != nil {
				return err
			}
		}
		_, err := tx.Exec(ctx, `DELETE FROM notices WHERE created_at < $1`, now.Add(-keep))
		return err
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}
