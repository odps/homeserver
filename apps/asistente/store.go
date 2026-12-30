package asistente

import (
	"context"
	"errors"
	"log/slog"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"homeserver/platform/app"
	"homeserver/platform/fmtes"
	"homeserver/platform/seal"
)

// store guarda conversaciones y notas cifradas (platform/seal); de las notas
// quedan además huellas de sus palabras para buscar.
type store struct {
	db  *pgxpool.Pool
	box *seal.Box
}

// keepTurns es lo que se conserva de las conversaciones: el asistente solo
// usa los últimos turnos y no hace falta guardar más.
const keepTurns = 30 * 24 * time.Hour

type turn struct {
	Role    string
	Content string
}

// deEstaCuenta limita una consulta a lo que es de la cuenta: $1 es la conversación y $2, la
// cuenta. x es la tabla que se lee (c, la fila de chats).
const deEstaCuenta = `c.chat_id = $1 AND coalesce(c.owner, $2) = $2 AND x.chat_id = c.chat_id AND x.created_at >= coalesce(c.owner_since, '-infinity')`

// maxTurn son los caracteres que se guardan de un turno.
const maxTurn = 20000

// addTurns añade a la conversación algo que no es un turno: lo que se pulsa en una pregunta de
// una app. Lleva said_at para distinguirlo de lo que guardó la versión anterior (marcaFuera).
func (s store) addTurns(ctx context.Context, chat int64, turns ...turn) error {
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		for _, t := range turns {
			c := cutClean(t.Content, maxTurn)
			if _, err := tx.Exec(ctx, `INSERT INTO messages (chat_id, role, sealed, said_at, created_at) VALUES ($1, $2, $3, now(), `+trasElCorte+`)`, chat, t.Role, s.box.SealString(sealTurn, c)); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, `DELETE FROM messages WHERE created_at < $1`, time.Now().Add(-keepTurns)); err != nil {
			return err
		}
		if err := s.prunePseudonyms(ctx, tx); err != nil {
			return err
		}
		if err := pruneLocations(ctx, tx); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO chats (chat_id, reset_at, last_at) VALUES ($1, '-infinity', now())
			ON CONFLICT (chat_id) DO UPDATE SET last_at = now()`, chat)
		return err
	})
}

// limpia borra lo caducado. Corre al arrancar y cada hora, sin el modelo, y siempre con la
// hora de la base, que es la que llevan las filas.
func (s store) limpia(ctx context.Context, log *slog.Logger) {
	for _, q := range []string{
		`DELETE FROM events WHERE created_at < now() - interval '48 hours'`,
		`DELETE FROM tool_results WHERE created_at < now() - interval '7 days'`,
		`DELETE FROM summaries WHERE last_at < now() - interval '30 days'`,
		`DELETE FROM asks WHERE created_at < now() - interval '30 days'`,
		`DELETE FROM memories WHERE expires_at < now()`,
		`DELETE FROM messages WHERE created_at < now() - interval '30 days'`,
		`DELETE FROM turns WHERE created_at < now() - interval '30 days' AND state NOT IN ('espera', 'en_curso')`,
		`DELETE FROM pseudonyms WHERE used_at < now() - interval '30 days'`,
		`DELETE FROM locations WHERE until < now()`,
	} {
		if _, err := s.db.Exec(ctx, q); err != nil && ctx.Err() == nil {
			log.Warn("borrar lo caducado", "err", app.Cause(err))
		}
	}
	if err := s.caducaResumenes(ctx); err != nil && ctx.Err() == nil {
		log.Warn("borrar lo caducado de los resúmenes", "err", app.Cause(err))
	}
}

func (s store) lastChat(ctx context.Context) time.Time {
	var t *time.Time
	s.db.QueryRow(ctx, `SELECT max(last_at) FROM chats`).Scan(&t)
	if t == nil {
		return time.Time{}
	}
	return *t
}

// --- Notas ---

type note struct {
	ID        int64     `json:"id"`
	Text      string    `json:"texto"`
	CreatedAt time.Time `json:"fecha"`
}

func (s store) addNote(ctx context.Context, text string) (note, error) {
	if l := len([]rune(text)); l < 1 || l > 4000 {
		return note{}, errors.New("la nota debe tener entre 1 y 4000 caracteres")
	}
	n := note{Text: text}
	err := s.db.QueryRow(ctx, `INSERT INTO notes (sealed, tokens) VALUES ($1, $2) RETURNING id, created_at`,
		s.box.SealString(sealNote, text), s.box.Index(nil, "t", text)).Scan(&n.ID, &n.CreatedAt)
	return n, err
}

// notes busca en las notas por palabras, enteras o por su comienzo (sin
// texto: las más recientes).
func (s store) notes(ctx context.Context, q string, limit int) ([]note, error) {
	rows, err := s.db.Query(ctx, `SELECT id, sealed, created_at FROM notes
		WHERE tokens @> $1 ORDER BY id DESC LIMIT $2`, s.box.Query("t", q), limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (note, error) {
		var n note
		var sealed []byte
		if err := r.Scan(&n.ID, &sealed, &n.CreatedAt); err != nil {
			return n, err
		}
		var err error
		n.Text, err = s.box.OpenString(sealNote, sealed)
		return n, err
	})
}

func (s store) deleteNote(ctx context.Context, id int64) error {
	tag, err := s.db.Exec(ctx, `DELETE FROM notes WHERE id = $1`, id)
	if err == nil && tag.RowsAffected() == 0 {
		return errors.New("no existe esa nota")
	}
	return err
}

// --- Uso del modelo ---

// hoyMadrid es el día de la persona. El de la base puede ser otro: con su zona, el tope del
// mes volvería a la una o a las dos de la madrugada.
func hoyMadrid() string { return time.Now().In(madrid).Format(time.DateOnly) }

// apuntaUso suma una petición al día. micros es lo que ha costado, en millonésimas de euro.
func (s store) apuntaUso(ctx context.Context, u llmUsage, micros int64) error {
	_, err := s.db.Exec(ctx, `INSERT INTO usage (day, requests, prompt_tokens, completion_tokens, cached_tokens, reasoning_tokens, cost_micros)
			VALUES ($6::date, 1, $1, $2, $3, $4, $5)
		ON CONFLICT (day) DO UPDATE SET requests = usage.requests + 1, prompt_tokens = usage.prompt_tokens + excluded.prompt_tokens,
			completion_tokens = usage.completion_tokens + excluded.completion_tokens, cached_tokens = usage.cached_tokens + excluded.cached_tokens,
			reasoning_tokens = usage.reasoning_tokens + excluded.reasoning_tokens, cost_micros = usage.cost_micros + excluded.cost_micros`,
		u.PromptTokens, u.CompletionTokens, u.PromptDetails.Cached, u.CompletionDetails.Reasoning, micros, hoyMadrid())
	return err
}

type usageDay struct {
	Requests         int
	PromptTokens     int64
	CompletionTokens int64
}

func (u usageDay) tokens() int64 { return u.PromptTokens + u.CompletionTokens }

func (s store) usageToday(ctx context.Context) (usageDay, error) {
	var u usageDay
	err := s.db.QueryRow(ctx, `SELECT requests, prompt_tokens, completion_tokens FROM usage WHERE day = $1::date`, hoyMadrid()).Scan(&u.Requests, &u.PromptTokens, &u.CompletionTokens)
	if errors.Is(err, pgx.ErrNoRows) {
		return u, nil
	}
	return u, err
}

// usoMes es lo gastado en lo que va de mes.
type usoMes struct{ Tokens, Micros int64 }

// euros escribe millonésimas de euro: 3,25 €.
func euros(micros int64) string {
	return fmtes.Euros(float64(micros) / 1e6)
}

func (s store) usageMonth(ctx context.Context) (u usoMes, err error) {
	err = s.db.QueryRow(ctx, `SELECT coalesce(sum(prompt_tokens + completion_tokens), 0)::bigint, coalesce(sum(cost_micros), 0)::bigint FROM usage
		WHERE day >= date_trunc('month', $1::date)`, hoyMadrid()).Scan(&u.Tokens, &u.Micros)
	return u, err
}

// avisoTope es el mes («2026-12») en que ya se avisó de que el tope está cerca.
func (s store) avisoTope(ctx context.Context) (mes string) {
	s.db.QueryRow(ctx, `SELECT value FROM kv WHERE key = 'aviso_tope'`).Scan(&mes)
	return mes
}

func (s store) ponAvisoTope(ctx context.Context, mes string) error {
	_, err := s.db.Exec(ctx, `INSERT INTO kv (key, value) VALUES ('aviso_tope', $1)
		ON CONFLICT (key) DO UPDATE SET value = excluded.value`, mes)
	return err
}

// --- Valores sueltos ---

func (s store) offset(ctx context.Context) int64 {
	var v string
	s.db.QueryRow(ctx, `SELECT value FROM kv WHERE key = 'telegram_offset'`).Scan(&v)
	n, _ := strconv.ParseInt(v, 10, 64)
	return n
}

func (s store) setOffset(ctx context.Context, n int64) error {
	_, err := s.db.Exec(ctx, `INSERT INTO kv (key, value) VALUES ('telegram_offset', $1)
		ON CONFLICT (key) DO UPDATE SET value = excluded.value`, strconv.FormatInt(n, 10))
	return err
}
