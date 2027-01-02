package entreno

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"homeserver/platform/app"
	"homeserver/platform/hora"
	"homeserver/platform/ops"
	"homeserver/platform/seal"
)

const errNotFound = app.Bad("no existe")

// store guarda lo de cada persona cifrado (platform/seal).
type store struct {
	db interface { // el pool o, dentro de una operación, su transacción
		Begin(ctx context.Context) (pgx.Tx, error)
		Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
		Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
		QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	}
	box *seal.Box
	// write abre una transacción con el cerrojo de la persona (ops.Registry.Write); nil si
	// ya se está dentro de una.
	write func(ctx context.Context, owner string, do func(ctx context.Context, tx pgx.Tx) error) error
}

// in es el store dentro de una operación. Usar allí el pool sería esperarse a sí misma: la
// app solo tiene dos conexiones.
func (s store) in(c *ops.Call) store {
	s.db, s.write = c.Tx, nil
	return s
}

// change hace do en una transacción con el cerrojo de la persona. Pasa por aquí todo lo que
// escribe en una tabla con disparadores: es el mismo cerrojo que toman ellos y el motor, y
// cogerlo antes que ninguna fila evita que se esperen unos a otros. do puede ejecutarse dos
// veces.
func (s store) change(ctx context.Context, owner string, do func(tx pgx.Tx) error) error {
	if s.write == nil {
		return pgx.BeginFunc(ctx, s.db, do)
	}
	return s.write(ctx, owner, func(_ context.Context, tx pgx.Tx) error { return do(tx) })
}

// Contextos de cifrado: lo de una columna no se descifra como otra.
const (
	sealSession = "entreno/sessions"
	sealEntry   = "entreno/entries"
	sealAlias   = "entreno/aliases"
	sealCustom  = "entreno/custom"
)

var madrid = hora.Madrid

// exToken es la huella de un ejercicio (para su historial sin guardar su
// nombre en claro).
func (s store) exToken(key string) int64 { return s.box.Token("ejercicio", key) }

// ---- Sesiones ----

type sessionData struct {
	Notes []string `json:"notes,omitempty"`
}

// session es una sesión con sus ejercicios.
type session struct {
	ID        int64         `json:"id"`
	Day       time.Time     `json:"-"`
	Started   time.Time     `json:"inicio"`
	Finished  *time.Time    `json:"-"` // nil: no se ha terminado en la app
	Source    string        `json:"origen"`
	Notes     []string      `json:"notas,omitempty"`
	Exercises []exerciseLog `json:"ejercicios"`
}

func dayOf(t time.Time) time.Time {
	t = t.In(madrid)
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, madrid)
}

// saveSession guarda una sesión (sin ejercicios sin reconocer).
func (s store) saveSession(ctx context.Context, owner string, start time.Time, source string, notes []string, exs []exerciseLog) (int64, error) {
	sealed, err := s.box.SealJSON(sealSession, sessionData{Notes: notes})
	if err != nil {
		return 0, err
	}
	var id int64
	err = s.change(ctx, owner, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `INSERT INTO sessions (owner, day, started_at, source, sealed) VALUES ($1, $2, $3, $4, $5) RETURNING id`,
			owner, dayOf(start).Format("2006-01-02"), start, source, sealed).Scan(&id); err != nil {
			return err
		}
		return s.insertEntries(ctx, tx, owner, id, 0, exs)
	})
	return id, err
}

func (s store) insertEntries(ctx context.Context, tx pgx.Tx, owner string, id int64, from int, exs []exerciseLog) error {
	for i, e := range exs {
		if e.Key == "" {
			continue
		}
		sealed, err := s.box.SealJSON(sealEntry, e)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO entries (session_id, owner, position, ex_token, sealed) VALUES ($1, $2, $3, $4, $5)`,
			id, owner, from+i, s.exToken(e.Key), sealed); err != nil {
			return err
		}
	}
	return nil
}

// addToSession añade ejercicios (y notas) a una sesión que ya existe.
func (s store) addToSession(ctx context.Context, owner string, id int64, notes []string, exs []exerciseLog) error {
	return s.change(ctx, owner, func(tx pgx.Tx) error {
		var sealed []byte
		if err := tx.QueryRow(ctx, `SELECT sealed FROM sessions WHERE owner = $1 AND id = $2 FOR UPDATE`, owner, id).Scan(&sealed); err != nil {
			return errNotFound
		}
		if len(notes) > 0 {
			var d sessionData
			if err := s.box.OpenJSON(sealSession, sealed, &d); err != nil {
				return err
			}
			d.Notes = append(d.Notes, notes...)
			b, err := s.box.SealJSON(sealSession, d)
			if err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `UPDATE sessions SET sealed = $3 WHERE owner = $1 AND id = $2`, owner, id, b); err != nil {
				return err
			}
		}
		var n int
		tx.QueryRow(ctx, `SELECT coalesce(max(position) + 1, 0) FROM entries WHERE session_id = $1`, id).Scan(&n)
		return s.insertEntries(ctx, tx, owner, id, n, exs)
	})
}

// sessionOn es la sesión de un día de una fuente (la primera), si la hay.
func (s store) sessionOn(ctx context.Context, owner string, day time.Time, source string) (int64, bool) {
	var id int64
	err := s.db.QueryRow(ctx, `SELECT id FROM sessions WHERE owner = $1 AND day = $2 AND ($3 = '' OR source = $3) ORDER BY id LIMIT 1`,
		owner, dayOf(day).Format("2006-01-02"), source).Scan(&id)
	return id, err == nil
}

func (s store) deleteSession(ctx context.Context, owner string, id int64) error {
	return s.one(ctx, owner, `DELETE FROM sessions WHERE owner = $1 AND id = $2`, id)
}

// one cambia o borra una fila de la persona; si no está, errNotFound.
func (s store) one(ctx context.Context, owner, sql string, id int64, args ...any) error {
	return s.change(ctx, owner, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, sql, append([]any{owner, id}, args...)...)
		if err == nil && tag.RowsAffected() == 0 {
			return errNotFound
		}
		return err
	})
}

// sessions devuelve las sesiones (con ejercicios) entre dos días, de la más
// reciente a la más antigua; limit 0 = todas.
func (s store) sessions(ctx context.Context, owner string, from, to time.Time, limit int) ([]session, error) {
	q := `SELECT id, day, started_at, finished_at, source, sealed FROM sessions WHERE owner = $1 AND day >= $2 AND day <= $3 ORDER BY started_at DESC`
	if limit > 0 {
		q += fmt.Sprintf(" LIMIT %d", limit)
	}
	rows, _ := s.db.Query(ctx, q, owner, from.Format("2006-01-02"), to.Format("2006-01-02"))
	list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (session, error) {
		var x session
		var sealed []byte
		if err := r.Scan(&x.ID, &x.Day, &x.Started, &x.Finished, &x.Source, &sealed); err != nil {
			return x, err
		}
		var d sessionData
		err := s.box.OpenJSON(sealSession, sealed, &d)
		x.Notes, x.Exercises = d.Notes, []exerciseLog{}
		return x, err
	})
	if err != nil || len(list) == 0 {
		return list, err
	}
	ids := make([]int64, len(list))
	byID := map[int64]int{}
	for i, x := range list {
		ids[i], byID[x.ID] = x.ID, i
	}
	rows, _ = s.db.Query(ctx, `SELECT session_id, id, sealed FROM entries WHERE owner = $1 AND session_id = ANY($2) ORDER BY session_id, position`, owner, ids)
	var sid, eid int64
	var sealed []byte
	_, err = pgx.ForEachRow(rows, []any{&sid, &eid, &sealed}, func() error {
		e := exerciseLog{row: eid}
		if err := s.box.OpenJSON(sealEntry, sealed, &e); err != nil {
			return err
		}
		i := byID[sid]
		list[i].Exercises = append(list[i].Exercises, e)
		return nil
	})
	return list, err
}

func (s store) session(ctx context.Context, owner string, id int64) (session, error) {
	var day time.Time
	if err := s.db.QueryRow(ctx, `SELECT day FROM sessions WHERE owner = $1 AND id = $2`, owner, id).Scan(&day); err != nil {
		return session{}, errNotFound
	}
	list, err := s.sessions(ctx, owner, day, day, 0)
	if err != nil {
		return session{}, err
	}
	for _, x := range list {
		if x.ID == id {
			return x, nil
		}
	}
	return session{}, errNotFound
}

// ---- Historial de un ejercicio ----

// done es una vez que se hizo un ejercicio.
type done struct {
	SessionID int64       `json:"sesion"`
	Day       time.Time   `json:"dia"`
	Entry     exerciseLog `json:"ejercicio"`

	other bool // en el plan que se sigue, pero en otra de sus sesiones (pastFor)
	min   int  // lo mínimo que pedía el plan entonces; 0, no se sabe (turn.progress)
}

// history son las veces que se hizo un ejercicio, de la más reciente a la
// más antigua (limit 0 = todas).
func (s store) history(ctx context.Context, owner, key string, limit int) ([]done, error) {
	q := `SELECT e.session_id, s.day, e.sealed FROM entries e JOIN sessions s ON s.id = e.session_id
		WHERE e.owner = $1 AND s.owner = $1 AND e.ex_token = $2 ORDER BY s.started_at DESC, e.position`
	if limit > 0 {
		q += fmt.Sprintf(" LIMIT %d", limit)
	}
	rows, _ := s.db.Query(ctx, q, owner, s.exToken(key))
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (done, error) {
		var d done
		var sealed []byte
		if err := r.Scan(&d.SessionID, &d.Day, &sealed); err != nil {
			return d, err
		}
		err := s.box.OpenJSON(sealEntry, sealed, &d.Entry)
		return d, err
	})
}

// pastTimes son las veces anteriores que mira la progresión.
const pastTimes = 6

// pastFor son, para cada ejercicio de una rutina, sus últimas veces antes de
// hoy (limit como mucho), de la más reciente a la más antigua. Un ejercicio
// que se hace en dos rutinas (jalón 3x10 el jueves y 3x8 el sábado) progresa con
// lo de la suya: si en los últimos seis meses hay sesiones que se parecen a esta
// rutina (overlap de 0,5 o más) y lo tienen, solo cuentan esas.
//
// from es cuándo empezó el plan de la rutina (hoy, si no es de ninguno). Lo de antes y lo de
// después se eligen por separado, hasta limit de cada, y lo del plan va delante. En él, una
// sesión también se parece si comparte más de la mitad de la más corta de las dos: de un tramo
// a otro cambian los ejercicios, y un día se puede hacer algo más. Los días de others
// (service.otherDays) son de otra sesión suya: no se parecen, compartan lo que compartan.
//
// El parecido sale de las huellas de los ejercicios, sin descifrar las sesiones:
// 2 × los comunes ≥ los de una más los de la otra menos los comunes.
func (s store) pastFor(ctx context.Context, owner string, keys []string, from, today time.Time, others []string, limit int) (map[string][]done, error) {
	byToken := map[int64]string{}
	tokens := []int64{}
	for _, k := range keys {
		t := s.exToken(k)
		if _, ok := byToken[t]; !ok {
			byToken[t] = k
			tokens = append(tokens, t)
		}
	}
	rows, _ := s.db.Query(ctx, `WITH mine AS (
			SELECT e.session_id FROM sessions s JOIN entries e ON e.session_id = s.id
			WHERE s.owner = $1 AND e.owner = $1 AND s.day >= $4 AND s.day < $3
			GROUP BY e.session_id, s.day
			HAVING s.day <> ALL(coalesce($7::date[], '{}')) AND (3 * count(DISTINCT e.ex_token) FILTER (WHERE e.ex_token = ANY($2)) >= cardinality($2::bigint[]) + count(DISTINCT e.ex_token)
				OR s.day >= $6 AND 2 * count(DISTINCT e.ex_token) FILTER (WHERE e.ex_token = ANY($2)) > least(cardinality($2::bigint[]), count(DISTINCT e.ex_token)))
		), past AS (
			SELECT e.ex_token, e.session_id, s.day, s.started_at, e.position, e.sealed, e.session_id IN (SELECT session_id FROM mine) AS own, s.day >= $6 AS in_plan
			FROM entries e JOIN sessions s ON s.id = e.session_id
			WHERE e.owner = $1 AND s.owner = $1 AND e.ex_token = ANY($2) AND s.day < $3
		), ranked AS (
			SELECT *, row_number() OVER (PARTITION BY ex_token, in_plan ORDER BY own DESC, started_at DESC, position) AS n,
				bool_or(own) OVER (PARTITION BY ex_token, in_plan) AS any_own
			FROM past
		)
		SELECT ex_token, session_id, day, sealed, in_plan AND NOT own FROM ranked WHERE n <= $5 AND own = any_own ORDER BY ex_token, in_plan DESC, n`,
		owner, tokens, today.Format("2006-01-02"), today.AddDate(0, -6, 0).Format("2006-01-02"), limit, from.Format("2006-01-02"), others)
	out := map[string][]done{}
	var tok int64
	var d done
	var sealed []byte
	_, err := pgx.ForEachRow(rows, []any{&tok, &d.SessionID, &d.Day, &sealed, &d.other}, func() error {
		d.Entry = exerciseLog{}
		if err := s.box.OpenJSON(sealEntry, sealed, &d.Entry); err != nil {
			return err
		}
		out[byToken[tok]] = append(out[byToken[tok]], d)
		return nil
	})
	return out, err
}

// exerciseStat resume un ejercicio de la persona.
type exerciseStat struct {
	Key   string    `json:"key"`
	Name  string    `json:"nombre"`
	Times int       `json:"veces"`
	Last  time.Time `json:"ultima"`
}

// exerciseStats son los ejercicios que ha hecho, de más a menos reciente.
func (s store) exerciseStats(ctx context.Context, owner string) ([]exerciseStat, error) {
	list, err := s.sessions(ctx, owner, time.Time{}, time.Now().AddDate(1, 0, 0), 0)
	if err != nil {
		return nil, err
	}
	custom, _ := s.customNames(ctx, owner)
	by := map[string]*exerciseStat{}
	var out []*exerciseStat
	for _, x := range list {
		for _, e := range x.Exercises {
			st, ok := by[e.Key]
			if !ok {
				st = &exerciseStat{Key: e.Key, Name: exerciseName(e.Key, e.Name, custom), Last: x.Day}
				by[e.Key] = st
				out = append(out, st)
			}
			st.Times++
		}
	}
	res := make([]exerciseStat, len(out))
	for i, st := range out {
		res[i] = *st
	}
	return res, nil
}

// ---- Alias y ejercicios propios ----

type aliasData struct {
	Alias string `json:"alias"`
	Key   string `json:"key"`
}

func (s store) aliases(ctx context.Context, owner string) (map[string]string, error) {
	rows, _ := s.db.Query(ctx, `SELECT sealed FROM aliases WHERE owner = $1`, owner)
	out := map[string]string{}
	var sealed []byte
	_, err := pgx.ForEachRow(rows, []any{&sealed}, func() error {
		var a aliasData
		if err := s.box.OpenJSON(sealAlias, sealed, &a); err != nil {
			return err
		}
		out[a.Alias] = a.Key
		return nil
	})
	return out, err
}

var errNoName = app.Bad("el nombre de un ejercicio tiene que llevar letras")

// setAlias recuerda que la persona llama así a ese ejercicio.
func (s store) setAlias(ctx context.Context, owner, alias, key string) error {
	if !named(alias) { // «10» se llevaría las series de cualquier otro
		return errNoName
	}
	sealed, err := s.box.SealJSON(sealAlias, aliasData{Alias: alias, Key: key})
	if err != nil {
		return err
	}
	_, err = s.db.Exec(ctx, `INSERT INTO aliases (owner, alias_token, sealed) VALUES ($1, $2, $3)
		ON CONFLICT (owner, alias_token) DO UPDATE SET sealed = excluded.sealed`, owner, s.box.Token("alias", fold(alias)), sealed)
	return err
}

type customData struct {
	Name string `json:"name"`
	Kind string `json:"kind"` // reps, time, distance
}

// addCustom crea un ejercicio propio y devuelve su clave («u12»).
func (s store) addCustom(ctx context.Context, owner, name, kind string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", app.Bad("falta el nombre del ejercicio")
	}
	if kind == "" {
		kind = "reps"
	}
	sealed, err := s.box.SealJSON(sealCustom, customData{Name: name, Kind: kind})
	if err != nil {
		return "", err
	}
	var id int64
	err = s.change(ctx, owner, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `INSERT INTO custom_exercises (owner, sealed) VALUES ($1, $2) RETURNING id`, owner, sealed).Scan(&id)
	})
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("u%d", id), nil
}

// customs son los ejercicios propios, por su clave.
func (s store) customs(ctx context.Context, owner string) (map[string]customData, error) {
	rows, _ := s.db.Query(ctx, `SELECT id, sealed FROM custom_exercises WHERE owner = $1 ORDER BY id`, owner)
	out := map[string]customData{}
	var id int64
	var sealed []byte
	_, err := pgx.ForEachRow(rows, []any{&id, &sealed}, func() error {
		var c customData
		if err := s.box.OpenJSON(sealCustom, sealed, &c); err != nil {
			return err
		}
		out[fmt.Sprintf("u%d", id)] = c
		return nil
	})
	return out, err
}

// customNames son sus nombres: clave → nombre.
func (s store) customNames(ctx context.Context, owner string) (map[string]string, error) {
	list, err := s.customs(ctx, owner)
	out := map[string]string{}
	for key, c := range list {
		out[key] = c.Name
	}
	return out, err
}

// matcherFor reconoce nombres con el catálogo, los alias de la persona y sus
// ejercicios propios.
func (s store) matcherFor(ctx context.Context, owner string) (*matcher, error) {
	al, err := s.aliases(ctx, owner)
	if err != nil {
		return nil, err
	}
	custom, err := s.customs(ctx, owner)
	if err != nil {
		return nil, err
	}
	for key, c := range custom {
		al[c.Name] = key
	}
	m := newMatcher(al)
	m.customs = custom
	return m, nil
}

// sortedKeys es un ayudante para listados estables.
func sortedKeys(m map[string]int) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Slice(out, func(i, j int) bool {
		if m[out[i]] != m[out[j]] {
			return m[out[i]] > m[out[j]]
		}
		return out[i] < out[j]
	})
	return out
}

// appendSet añade una serie al ejercicio en la sesión del día (crea la sesión
// o el ejercicio si no están). Si la serie trae id y ya estaba, no la repite.
func (s store) appendSet(ctx context.Context, owner string, at time.Time, key string, st setLog) (int64, error) {
	var sid int64
	err := s.change(ctx, owner, func(tx pgx.Tx) error {
		day := dayOf(at).Format("2006-01-02")
		err := tx.QueryRow(ctx, `SELECT id FROM sessions WHERE owner = $1 AND day = $2 ORDER BY id LIMIT 1`, owner, day).Scan(&sid)
		if errors.Is(err, pgx.ErrNoRows) {
			sealed, err := s.box.SealJSON(sealSession, sessionData{})
			if err != nil {
				return err
			}
			if err := tx.QueryRow(ctx, `INSERT INTO sessions (owner, day, started_at, source, sealed) VALUES ($1, $2, $3, 'web', $4) RETURNING id`,
				owner, day, at, sealed).Scan(&sid); err != nil {
				return err
			}
		} else if err != nil {
			return err
		}
		var eid int64
		var sealed []byte
		err = tx.QueryRow(ctx, `SELECT id, sealed FROM entries WHERE session_id = $1 AND owner = $2 AND ex_token = $3 ORDER BY position DESC LIMIT 1`,
			sid, owner, s.exToken(key)).Scan(&eid, &sealed)
		if errors.Is(err, pgx.ErrNoRows) {
			return s.insertEntriesAt(ctx, tx, owner, sid, []exerciseLog{{Key: key, Sets: []setLog{st}}})
		}
		if err != nil {
			return err
		}
		var e exerciseLog
		if err := s.box.OpenJSON(sealEntry, sealed, &e); err != nil {
			return err
		}
		if st.ID != "" {
			for _, x := range e.Sets {
				if x.ID == st.ID {
					return nil
				}
			}
		}
		e.Sets = append(e.Sets, st)
		b, err := s.box.SealJSON(sealEntry, e)
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE entries SET sealed = $3 WHERE id = $1 AND owner = $2`, eid, owner, b)
		return err
	})
	return sid, err
}

// insertEntriesAt añade ejercicios al final de una sesión.
func (s store) insertEntriesAt(ctx context.Context, tx pgx.Tx, owner string, sid int64, exs []exerciseLog) error {
	var n int
	if err := tx.QueryRow(ctx, `SELECT coalesce(max(position) + 1, 0) FROM entries WHERE session_id = $1`, sid).Scan(&n); err != nil {
		return err
	}
	return s.insertEntries(ctx, tx, owner, sid, n, exs)
}

// ---- Corregir y quitar una serie ----

// nameSets da un id a las series que se apuntaron sin él (con el asistente, al importar),
// hecho de su fila y su sitio. Vale siempre lo mismo: las series solo se añaden al final, y
// editSet, que puede quitar una, guarda los ids de las demás.
func (e *exerciseLog) nameSets() {
	for i := range e.Sets {
		if e.Sets[i].ID == "" {
			e.Sets[i].ID = fmt.Sprintf("%012x%04x", e.row, i)
		}
	}
}

// editDays es hasta cuándo se busca una serie por su id: lo que tarda como mucho en llegar
// (maxLate) y otro tanto para corregirla.
const editDays = 2 * maxLate

// errSetChanged: la serie ya no es la que vio quien la corrige; se cambió en otro sitio.
var errSetChanged = errors.New("la serie ha cambiado")

// seen es lo que se ve de una serie, para saber si sigue igual cuando llega la corrección.
func (st setLog) seen() string {
	rir := ""
	if st.RIR != nil {
		rir = strconv.Itoa(*st.RIR)
	}
	return strings.TrimSpace(fmt.Sprint(st.Reps, " ", st.Seconds, " ", st.Meters, " ", st.Kg, " ", rir, " ", st.Type))
}

// editSet busca la serie con ese id y la cambia por st, o la quita si es nil. found dice si
// estaba. Mira todos los ejercicios: el suyo puede haber cambiado de clave (moveExercise).
// Con sameType, en st queda el tipo que tenía. was es lo que se veía al corregirla («» si da
// igual): si ya no es eso, errSetChanged.
func (s store) editSet(ctx context.Context, owner, id, was string, st *setLog, now time.Time) (day time.Time, found bool, err error) {
	err = s.change(ctx, owner, func(tx pgx.Tx) error {
		type row struct {
			sid int64
			day time.Time
			e   exerciseLog
		}
		rows, _ := tx.Query(ctx, `SELECT e.id, e.session_id, s.day, e.sealed FROM entries e JOIN sessions s ON s.id = e.session_id
			WHERE e.owner = $1 AND s.owner = $1 AND s.day >= $2 ORDER BY s.day DESC, e.id DESC`, owner, dayOf(now).AddDate(0, 0, -editDays).Format("2006-01-02"))
		list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (x row, err error) {
			var sealed []byte
			if err := r.Scan(&x.e.row, &x.sid, &x.day, &sealed); err != nil {
				return x, err
			}
			err = s.box.OpenJSON(sealEntry, sealed, &x.e)
			x.e.nameSets()
			return x, err
		})
		if err != nil {
			return err
		}
		for _, x := range list {
			i := slices.IndexFunc(x.e.Sets, func(o setLog) bool { return o.ID == id })
			if i < 0 {
				continue
			}
			day, found = x.day, true
			if was != "" && was != x.e.Sets[i].seen() {
				return errSetChanged
			}
			if st != nil {
				if st.sameType {
					st.Type = x.e.Sets[i].Type
				}
				x.e.Sets[i] = *st
			} else if x.e.Sets = slices.Delete(x.e.Sets, i, i+1); len(x.e.Sets) == 0 && x.e.Note == "" {
				return s.dropEntry(ctx, tx, owner, x.e.row, x.sid)
			}
			sealed, err := s.box.SealJSON(sealEntry, x.e)
			if err != nil {
				return err
			}
			_, err = tx.Exec(ctx, `UPDATE entries SET sealed = $3 WHERE owner = $1 AND id = $2`, owner, x.e.row, sealed)
			return err
		}
		return nil
	})
	return day, found, err
}

// dropEntry quita un ejercicio que se ha quedado sin nada y, si era el último de una sesión
// sin notas, también la sesión: se creó al apuntar aquella serie.
func (s store) dropEntry(ctx context.Context, tx pgx.Tx, owner string, id, sid int64) error {
	if _, err := tx.Exec(ctx, `DELETE FROM entries WHERE owner = $1 AND id = $2`, owner, id); err != nil {
		return err
	}
	var sealed []byte
	err := tx.QueryRow(ctx, `SELECT sealed FROM sessions WHERE owner = $1 AND id = $2
		AND NOT EXISTS (SELECT FROM entries WHERE session_id = $2)`, owner, sid).Scan(&sealed)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	var d sessionData
	if err := s.box.OpenJSON(sealSession, sealed, &d); err != nil || len(d.Notes) > 0 {
		return err
	}
	_, err = tx.Exec(ctx, `DELETE FROM sessions WHERE owner = $1 AND id = $2`, owner, sid)
	return err
}

// finishDay pone la hora de fin de lo de ese día, nunca antes de su principio.
func (s store) finishDay(ctx context.Context, owner string, day, at time.Time) error {
	return s.change(ctx, owner, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE sessions SET finished_at = greatest($3, started_at) WHERE owner = $1 AND day = $2`,
			owner, day.Format("2006-01-02"), at)
		return err
	})
}
