package ops

import (
	"context"
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"homeserver/platform/hora"
)

// Sincronizar: «changes» dice qué ha cambiado desde la última vez. La tabla changes la
// llenan los disparadores de cada tabla (docs/CONVENTIONS.md), también cuando escribe una
// versión que no la conoce, y tiene una línea por fila: la que vive o su lápida.

const (
	changesID      = "changes"
	defaultChanges = 100
	maxChanges     = 500
	changeUpsert   = "upsert"
	changeDelete   = "delete"
	keepTombstones = "90 days"
)

type changesIn struct {
	Since string `json:"since,omitempty" jsonschema:"el next de la última respuesta, tal cual; sin él, todo lo que hay"`
	Limit int    `json:"limit,omitzero" jsonschema:"cuántos como mucho, de 1 a 500; por defecto 100"`
}

type change struct {
	Seq    int64  `json:"seq"`
	Entity string `json:"entity"`
	ID     string `json:"id"`
	Op     string `json:"op"`
	Data   any    `json:"data,omitempty"`
}

type changesOut struct {
	Changes []change `json:"changes"`
	Next    string   `json:"next" jsonschema:"para el siguiente since; vacío si hay que empezar de cero"`
	More    bool     `json:"more" jsonschema:"quedan más: pedir otra vez con next"`
	Reset   bool     `json:"reset" jsonschema:"lo que se tiene no sirve: tirarlo, con sus ETag, y pedir sin since"`
}

// position es hasta dónde llega lo de una persona.
type position struct {
	epoch string // qué base es: otra, si se ha restaurado una copia
	last  int64  // el mayor seq
	floor int64  // el mayor de las lápidas que ya se han tirado
}

// position lo lee de la base. La época no se guarda en ningún sitio, y por eso una copia
// restaurada no la trae: sale de cuál es este PostgreSQL y de cuál es esta tabla.
//
// last cuenta también el suelo: al tirar la última lápida, max(seq) baja.
func (r *Registry) position(ctx context.Context, tx pgx.Tx, owner string) (p position, err error) {
	var base string
	err = tx.QueryRow(ctx, `SELECT (SELECT system_identifier FROM pg_control_system())::text || '|' || 'changes'::regclass::oid,
		coalesce((SELECT max(seq) FROM changes WHERE owner = $1), 0), coalesce((SELECT seq FROM sync_floor WHERE owner = $1), 0)`,
		owner).Scan(&base, &p.last, &p.floor)
	p.last = max(p.last, p.floor)
	p.epoch = r.hash("epoch", base)
	return p, err
}

func (r *Registry) hash(field, value string) string {
	return fmt.Sprintf("%016x", uint64(r.env.Box.Token(r.env.Name+"/"+field, value)))
}

// etag es la huella de todo lo que puede cambiar la respuesta: quién, qué, lo suyo, el día
// (los resúmenes hablan de hoy) y la versión del programa, que puede contestar de otra
// forma con los mismos datos. Mira todo lo de la persona: a veces recalcula de más, y
// nunca enseña algo viejo.
func (r *Registry) etag(q *request, now time.Time, at position) string {
	return `W/"` + r.hash("etag", strings.Join([]string{q.who.User, q.op.id, string(q.raw), r.version, at.epoch,
		now.In(hora.Madrid).Format(time.DateOnly), strconv.FormatInt(at.last, 10)}, "\n")) + `"`
}

// etagMatches busca tag en un If-None-Match. «*» no cuenta: diría que no hay nada nuevo a
// quien no tiene nada.
func etagMatches(header, tag string) bool {
	want := strings.TrimPrefix(tag, "W/")
	for rest := header; ; {
		rest = strings.TrimPrefix(strings.TrimLeft(rest, " \t,"), "W/")
		if !strings.HasPrefix(rest, `"`) {
			return false // se ha acabado, o no se entiende
		}
		end := strings.IndexByte(rest[1:], '"')
		if end < 0 {
			return false
		}
		if rest[:end+2] == want {
			return true
		}
		rest = rest[end+2:]
	}
}

// since es «<época>.<seq>.<suelo que había al empezar>».
type since struct {
	epoch      string
	seq, floor int64
}

func (s since) String() string { return fmt.Sprintf("%s.%d.%d", s.epoch, s.seq, s.floor) }

func parseSince(text string) (s since, err error) {
	bad := Invalid("since", "Ese «since» no vale: empieza otra vez sin él.")
	parts := strings.Split(text, ".")
	if len(parts) != 3 || len(parts[0]) != 16 {
		return s, bad
	}
	s.epoch = parts[0]
	for i, to := range []*int64{&s.seq, &s.floor} {
		n, err := strconv.ParseInt(parts[i+1], 10, 64)
		if err != nil || n < 0 {
			return s, bad
		}
		*to = n
	}
	if s.String() != text { // «+1», «007»
		return s, bad
	}
	return s, nil
}

func (r *Registry) addChanges() {
	r.add(&operation{id: changesID, title: "Lo que ha cambiado", kind: Query,
		doc: "Para tener una copia al día: lo que ha cambiado desde `since`, una vez cada fila y como está ahora. Sin `since`, todo. " +
			"Con `more`, pedir otra vez con `next`. Con `reset`, tirar la copia y empezar sin `since`.",
		in: reflect.TypeFor[changesIn](), out: reflect.TypeFor[changesOut](), newIn: func() any { return new(changesIn) },
		handle: func(ctx context.Context, c *Call, in any) (any, error) { return r.changes(ctx, c, *in.(*changesIn)) }}, changesIn{})
}

func (r *Registry) changes(ctx context.Context, c *Call, in changesIn) (out changesOut, err error) {
	out.Changes = []change{}
	limit := in.Limit
	if limit == 0 {
		limit = defaultChanges
	}
	if limit < 0 || limit > maxChanges {
		return out, Invalid("limit", "«limit» va de 1 a 500.")
	}
	at, err := r.position(ctx, c.Tx, c.Owner())
	if err != nil {
		return out, err
	}
	from := since{epoch: at.epoch, floor: at.floor}
	if in.Since != "" {
		if from, err = parseSince(in.Since); err != nil {
			return out, err
		}
		// El suelo del principio evita que una primera vez de varias páginas, que empieza
		// por debajo, dé vueltas para siempre.
		if from.epoch != at.epoch || from.seq < at.floor && from.floor < at.floor || from.seq > at.last {
			out.Reset = true
			return out, nil
		}
	}
	rows, _ := c.Tx.Query(ctx, `SELECT seq, entity, entity_id::text, deleted FROM changes WHERE owner = $1 AND seq > $2 ORDER BY seq LIMIT $3`,
		c.Owner(), from.seq, limit+1)
	lines, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (l change, err error) {
		var deleted bool
		err = row.Scan(&l.Seq, &l.Entity, &l.ID, &deleted)
		if l.Op = changeUpsert; deleted {
			l.Op = changeDelete
		}
		return l, err
	})
	if err != nil {
		return out, err
	}
	next := since{at.epoch, at.last, at.floor}
	if out.More = len(lines) > limit; out.More {
		lines = lines[:limit]
		next = since{at.epoch, lines[limit-1].Seq, from.floor}
	}
	out.Next = next.String()
	for _, e := range r.entities {
		var ids []string
		for _, l := range lines {
			if l.Entity == e.name && l.Op == changeUpsert {
				ids = append(ids, l.ID)
			}
		}
		if len(ids) == 0 {
			continue
		}
		found, err := e.load(ctx, c, ids)
		if err != nil {
			return out, err
		}
		for i := range lines {
			if l := &lines[i]; l.Entity == e.name && l.Op == changeUpsert {
				if l.Data = found[l.ID]; l.Data == nil {
					l.Op = changeDelete // la línea dice que vive y la fila no está
				}
			}
		}
	}
	for _, l := range lines {
		// Una entidad que esta versión no conoce la ha escrito otra más nueva.
		if l.Op == changeDelete || l.Data != nil {
			out.Changes = append(out.Changes, l)
		}
	}
	return out, nil
}

// Purge borra lo caducado: respuestas guardadas, confirmaciones y lápidas. Una vez al día.
func (r *Registry) Purge(ctx context.Context) error {
	now := r.now()
	if _, err := r.env.DB.Exec(ctx, `DELETE FROM confirmations WHERE created_at < $1`, now.Add(-keepConfirmations)); err != nil {
		return err
	}
	if _, err := r.env.DB.Exec(ctx, `DELETE FROM idempotency WHERE created_at < $1`, now.Add(-keepKeys)); err != nil {
		return err
	}
	many, err := r.owners(ctx, `SELECT owner FROM idempotency GROUP BY owner HAVING count(*) > `+strconv.Itoa(maxKeys))
	if err != nil {
		return err
	}
	for _, owner := range many {
		if err := r.Write(ctx, owner, func(ctx context.Context, tx pgx.Tx) error { return trimKeys(ctx, tx, owner) }); err != nil {
			return err
		}
	}
	// at lo pone la base, y con su reloj se compara.
	old, err := r.owners(ctx, `SELECT DISTINCT owner FROM changes WHERE deleted AND at < now() - interval '`+keepTombstones+`'`)
	if err != nil {
		return err
	}
	for _, owner := range old {
		err := r.Write(ctx, owner, func(ctx context.Context, tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `WITH gone AS (
				DELETE FROM changes WHERE owner = $1 AND deleted AND at < now() - interval '`+keepTombstones+`' RETURNING seq)
				INSERT INTO sync_floor (owner, seq) SELECT $1, max(seq) FROM gone HAVING count(*) > 0
				ON CONFLICT (owner) DO UPDATE SET seq = greatest(sync_floor.seq, excluded.seq)`, owner)
			return err
		})
		if err != nil {
			return err
		}
	}
	return nil
}

func (r *Registry) owners(ctx context.Context, sql string) ([]string, error) {
	rows, _ := r.env.DB.Query(ctx, sql)
	return pgx.CollectRows(rows, pgx.RowTo[string])
}
