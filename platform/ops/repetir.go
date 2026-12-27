package ops

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"math/rand/v2"
	"time"

	"github.com/jackc/pgx/v5"
)

// Repetir sin duplicar: la respuesta de cada escritura de la API se guarda, cifrada, con
// su Idempotency-Key, en la misma transacción. Quien no recibió la respuesta manda lo
// mismo otra vez y recibe los mismos bytes.

const (
	minKey, maxKey = 16, 64
	keepKeys       = 30 * 24 * time.Hour
	maxKeys        = 20_000 // de una persona
	trimEvery      = 500
)

var (
	errKey    = &Error{Code: codeInvalid, Message: "Falta la cabecera Idempotency-Key: de 16 a 64 letras sin tilde, números, - o _."}
	errReused = &Error{Code: codeKeyReused, Message: "Esa Idempotency-Key ya se usó con otra cosa."}
)

func validKey(s string) bool { return len(s) >= minKey && len(s) <= maxKey && isKey(s) }

// canonical escribe un cuerpo siempre igual: sin espacios, con los campos en orden y cada
// letra escrita de una sola forma. Se compara lo recibido y no la entrada vuelta a
// escribir: si una versión nueva le añade un campo, el reintento de algo mandado antes de
// actualizar parecería otra cosa.
func canonical(body []byte) ([]byte, error) {
	v := jsontext.Value(bytes.Clone(body))
	// Los enteros, tal cual: por defecto pasan por un float64 y dos ids largos se confunden.
	if err := v.Canonicalize(jsontext.CanonicalizeRawInts(false)); err != nil {
		return nil, readError(err, false)
	}
	return v, nil
}

func (r *Registry) sealKeys() string { return r.env.Name + "/idempotency" }

func (r *Registry) requestToken(q *request) int64 {
	return r.env.Box.Token(r.sealKeys(), q.op.id+"\n"+string(q.raw))
}

// replay da la respuesta guardada, o nil si esa clave es nueva. Va con el cerrojo del
// dueño: la segunda de dos iguales a la vez espera aquí y encuentra la de la primera.
func (r *Registry) replay(ctx context.Context, tx pgx.Tx, q *request) ([]byte, error) {
	var op string
	var token int64
	var sealed []byte
	err := tx.QueryRow(ctx, `SELECT op, req_token, sealed FROM idempotency WHERE owner = $1 AND key = $2`, q.who.User, q.key).Scan(&op, &token, &sealed)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if op != q.op.id || token != r.requestToken(q) {
		return nil, errReused
	}
	saved, err := r.env.Box.Open(r.sealKeys(), sealed)
	if err != nil {
		return nil, err
	}
	// «200\n» y la respuesta: el estado va por si un día se guarda otro.
	_, body, ok := bytes.Cut(saved, []byte("\n"))
	if !ok {
		return nil, fmt.Errorf("una respuesta guardada no se entiende")
	}
	return body, nil
}

func (r *Registry) remember(ctx context.Context, tx pgx.Tx, q *request, now time.Time, body []byte) error {
	sealed := r.env.Box.Seal(r.sealKeys(), append([]byte("200\n"), body...))
	_, err := tx.Exec(ctx, `INSERT INTO idempotency (owner, key, op, req_token, created_at, sealed) VALUES ($1, $2, $3, $4, $5, $6)`,
		q.who.User, q.key, q.op.id, r.requestToken(q), now, sealed)
	if err != nil || rand.N(trimEvery) != 0 {
		return err
	}
	// Purge es una vez al día, y en un día caben muchas más de maxKeys. Contarlas en cada
	// escritura costaría más que la escritura.
	return trimKeys(ctx, tx, q.who.User)
}

// trimKeys deja solo las maxKeys más nuevas de una persona.
func trimKeys(ctx context.Context, tx pgx.Tx, owner string) error {
	_, err := tx.Exec(ctx, `DELETE FROM idempotency WHERE owner = $1 AND key IN (
		SELECT key FROM idempotency WHERE owner = $1 ORDER BY created_at DESC, key OFFSET $2)`, owner, maxKeys)
	return err
}
