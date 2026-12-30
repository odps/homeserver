package habitos

import (
	"context"
	"errors"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"homeserver/platform/app"
	"homeserver/platform/fmtes"
	"homeserver/platform/seal"
)

const (
	errFull      = app.Bad("has llegado al máximo")
	errDuplicate = app.Bad("ya hay uno con ese nombre")
)

const (
	maxHabits  = 100
	keepNotice = 7 * 24 * time.Hour
	// freshNotice: un recordatorio que no se ha podido entregar en este
	// tiempo ya no se manda (sería para otro momento del día).
	freshNotice = 3 * time.Hour
)

// store guarda lo de cada persona cifrado (platform/seal). Todas las
// consultas filtran por el dueño, salvo las de la tarea de los avisos
// (allHabits, allSettings), que recorren los de todos para saber a quién
// avisar.
type store struct {
	db interface { // el pool o, dentro de change o de una operación, su transacción
		Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
		Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
		QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	}
	box *seal.Box
	// write abre una transacción con el cerrojo de la persona (ops.Registry.Write); nil si
	// ya se está dentro de una.
	write func(ctx context.Context, owner string, do func(ctx context.Context, tx pgx.Tx) error) error
}

// change hace do en una transacción con el cerrojo de la persona. Todo lo que escribe en los
// hábitos, las marcas y el diario pasa por aquí: es el mismo cerrojo que toman el motor y los
// disparadores, y cogerlo antes que ninguna fila evita que se esperen unos a otros. do puede
// ejecutarse dos veces.
func (s store) change(ctx context.Context, owner string, do func(s store) error) error {
	if s.write == nil {
		return do(s)
	}
	return s.write(ctx, owner, func(_ context.Context, tx pgx.Tx) error { return do(store{db: tx, box: s.box}) })
}

// Contextos de cifrado: lo de una tabla no se descifra como otra.
const (
	sealHabit   = "habitos/habits"
	sealCheckin = "habitos/checkins"
	sealEntry   = "habitos/journal"
	sealSetting = "habitos/settings"
	sealNotice  = "habitos/notices"
)

// ---- Hábitos ----

// nameToken es la huella del nombre (sin tildes, mayúsculas ni signos):
// «Beber agua» y «beber  AGUA» son el mismo hábito.
func (s store) nameToken(name string) int64 {
	return s.box.Token("habito", strings.Join(seal.Words(name), " "))
}

const habitCols = `id, uid::text, rev, owner, archived, created_at, reminded_on, sealed`

type ownedHabit struct {
	Owner string
	habit
}

func (s store) scanHabits(rows pgx.Rows) ([]ownedHabit, error) {
	list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (ownedHabit, error) {
		var h ownedHabit
		var reminded *time.Time
		var sealed []byte
		if err := r.Scan(&h.ID, &h.UID, &h.Rev, &h.Owner, &h.Archived, &h.Created, &reminded, &sealed); err != nil {
			return h, err
		}
		if reminded != nil {
			h.RemindedOn = *reminded
		}
		return h, s.box.OpenJSON(sealHabit, sealed, &h.habitData)
	})
	sort.SliceStable(list, func(i, j int) bool { return list[i].ID < list[j].ID })
	return list, err
}

func plain(list []ownedHabit) []habit {
	out := make([]habit, 0, len(list))
	for _, h := range list {
		out = append(out, h.habit)
	}
	return out
}

// habits son los hábitos de una persona, en el orden en que los creó.
func (s store) habits(ctx context.Context, owner string) ([]habit, error) {
	rows, _ := s.db.Query(ctx, `SELECT `+habitCols+` FROM habits WHERE owner = $1`, owner)
	list, err := s.scanHabits(rows)
	return plain(list), err
}

func (s store) habit(ctx context.Context, owner string, id int64) (habit, error) {
	rows, _ := s.db.Query(ctx, `SELECT `+habitCols+` FROM habits WHERE owner = $1 AND id = $2`, owner, id)
	list, err := s.scanHabits(rows)
	if err != nil {
		return habit{}, err
	}
	if len(list) == 0 {
		return habit{}, app.ErrNotFound
	}
	return list[0].habit, nil
}

// habitByUID es el de la API. Se busca aquí y no en la base: lo que manda un programa puede
// no tener forma de uid, y son cien como mucho.
func (s store) habitByUID(ctx context.Context, owner, uid string) (habit, error) {
	list, err := s.habits(ctx, owner)
	if err != nil {
		return habit{}, err
	}
	for _, h := range list {
		if h.UID == uid {
			return h, nil
		}
	}
	return habit{}, app.ErrNotFound
}

// allHabits son los activos de todos: solo para la tarea de los avisos.
func (s store) allHabits(ctx context.Context) ([]ownedHabit, error) {
	rows, _ := s.db.Query(ctx, `SELECT `+habitCols+` FROM habits WHERE NOT archived`)
	return s.scanHabits(rows)
}

func isUnique(err error) bool {
	var pe *pgconn.PgError
	return errors.As(err, &pe) && pe.Code == "23505"
}

// addHabit crea un hábito. No puede haber dos con el mismo nombre.
func (s store) addHabit(ctx context.Context, owner string, d habitData, now time.Time) (habit, error) {
	sealed, err := s.box.SealJSON(sealHabit, d)
	if err != nil {
		return habit{}, err
	}
	h := habit{habitData: d, Created: now}
	err = s.change(ctx, owner, func(s store) error {
		var n int
		if err := s.db.QueryRow(ctx, `SELECT count(*) FROM habits WHERE owner = $1`, owner).Scan(&n); err != nil {
			return err
		}
		if n >= maxHabits {
			return errFull
		}
		return s.db.QueryRow(ctx, `INSERT INTO habits (owner, name_token, created_at, sealed) VALUES ($1, $2, $3, $4) RETURNING id, uid::text, rev`,
			owner, s.nameToken(d.Name), now, sealed).Scan(&h.ID, &h.UID, &h.Rev)
	})
	if isUnique(err) {
		return habit{}, errDuplicate
	}
	return h, err
}

// updateHabit guarda lo editable (nombre, tipo, objetivo, frecuencia…).
func (s store) updateHabit(ctx context.Context, owner string, h habit) error {
	sealed, err := s.box.SealJSON(sealHabit, h.habitData)
	if err != nil {
		return err
	}
	err = s.one(ctx, owner, `UPDATE habits SET name_token = $3, sealed = $4 WHERE owner = $1 AND id = $2`, h.ID, s.nameToken(h.Name), sealed)
	if isUnique(err) {
		return errDuplicate
	}
	return err
}

// one escribe en un hábito, que va en $1 (el dueño) y $2. app.ErrNotFound si no está.
func (s store) one(ctx context.Context, owner, sql string, args ...any) error {
	return s.change(ctx, owner, func(s store) error {
		tag, err := s.db.Exec(ctx, sql, append([]any{owner}, args...)...)
		if err == nil && tag.RowsAffected() == 0 {
			return app.ErrNotFound
		}
		return err
	})
}

func (s store) setArchived(ctx context.Context, owner string, id int64, on bool) error {
	return s.one(ctx, owner, `UPDATE habits SET archived = $3 WHERE owner = $1 AND id = $2`, id, on)
}

// deleteHabit borra el hábito con todo lo apuntado.
func (s store) deleteHabit(ctx context.Context, owner string, id int64) error {
	return s.one(ctx, owner, `DELETE FROM habits WHERE owner = $1 AND id = $2`, id)
}

// claimReminder apunta que hoy ya se ha avisado de ese hábito; false si
// ya estaba (así un aviso no sale dos veces). No es un cambio del hábito: ni le toca el rev
// ni necesita el cerrojo.
func (s store) claimReminder(ctx context.Context, owner string, id int64, day time.Time) (bool, error) {
	tag, err := s.db.Exec(ctx, `UPDATE habits SET reminded_on = $3 WHERE owner = $1 AND id = $2 AND reminded_on IS DISTINCT FROM $3::date`,
		owner, id, fmtes.ISODay(day))
	return err == nil && tag.RowsAffected() > 0, err
}

// ---- Marcas de cada día ----

type checkinData struct {
	Amount float64 `json:"cantidad"`
	Origin string  `json:"origen,omitempty"` // web o asistente
}

// marks es todo lo apuntado de los hábitos de una persona, por hábito.
func (s store) marks(ctx context.Context, owner string) (map[int64]marks, error) {
	rows, _ := s.db.Query(ctx, `SELECT habit_id, day, sealed FROM checkins WHERE owner = $1`, owner)
	return s.collectMarks(rows)
}

// habitMarks es lo apuntado de un hábito.
func (s store) habitMarks(ctx context.Context, owner string, id int64) (marks, error) {
	rows, _ := s.db.Query(ctx, `SELECT habit_id, day, sealed FROM checkins WHERE owner = $1 AND habit_id = $2`, owner, id)
	all, err := s.collectMarks(rows)
	if err != nil {
		return nil, err
	}
	if m := all[id]; m != nil {
		return m, nil
	}
	return marks{}, nil
}

func (s store) collectMarks(rows pgx.Rows) (map[int64]marks, error) {
	out := map[int64]marks{}
	var id int64
	var day time.Time
	var sealed []byte
	_, err := pgx.ForEachRow(rows, []any{&id, &day, &sealed}, func() error {
		var c checkinData
		if err := s.box.OpenJSON(sealCheckin, sealed, &c); err != nil {
			return err
		}
		if out[id] == nil {
			out[id] = marks{}
		}
		out[id][fmtes.ISODay(day)] = c.Amount
		return nil
	})
	return out, err
}

// markedAt es cuándo se cambió la marca de un día; cero, si no hay.
func (s store) markedAt(ctx context.Context, owner string, habitID int64, day time.Time) (at time.Time, err error) {
	err = s.db.QueryRow(ctx, `SELECT updated_at FROM checkins WHERE owner = $1 AND habit_id = $2 AND day = $3`, owner, habitID, fmtes.ISODay(day)).Scan(&at)
	if errors.Is(err, pgx.ErrNoRows) {
		return at, nil
	}
	return at, err
}

// changeMark cambia la cantidad de un día según la que haya (0 si no hay
// nada; dejarla en 0 la quita). El hábito tiene que ser de la misma persona. La
// cantidad va cifrada, así que no se puede sumar en un UPDATE: se lee y se
// guarda sin soltar el cerrojo de la persona.
func (s store) changeMark(ctx context.Context, owner string, habitID int64, day time.Time, origin string, at time.Time, change func(cur float64) (float64, error)) error {
	return s.change(ctx, owner, func(s store) error {
		var one int
		err := s.db.QueryRow(ctx, `SELECT 1 FROM habits WHERE owner = $1 AND id = $2`, owner, habitID).Scan(&one)
		if errors.Is(err, pgx.ErrNoRows) {
			return app.ErrNotFound
		} else if err != nil {
			return err
		}
		var cur checkinData
		var sealed []byte
		err = s.db.QueryRow(ctx, `SELECT sealed FROM checkins WHERE owner = $1 AND habit_id = $2 AND day = $3`, owner, habitID, fmtes.ISODay(day)).Scan(&sealed)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
		case err != nil:
			return err
		default:
			if err := s.box.OpenJSON(sealCheckin, sealed, &cur); err != nil {
				return err
			}
		}
		amount, err := change(cur.Amount)
		if err != nil {
			return err
		}
		if amount <= eps {
			_, err := s.db.Exec(ctx, `DELETE FROM checkins WHERE owner = $1 AND habit_id = $2 AND day = $3`, owner, habitID, fmtes.ISODay(day))
			return err
		}
		if sealed, err = s.box.SealJSON(sealCheckin, checkinData{Amount: amount, Origin: origin}); err != nil {
			return err
		}
		_, err = s.db.Exec(ctx, `INSERT INTO checkins (habit_id, owner, day, updated_at, sealed) VALUES ($1, $2, $3, $4, $5)
			ON CONFLICT (habit_id, day) DO UPDATE SET updated_at = excluded.updated_at, sealed = excluded.sealed`,
			habitID, owner, fmtes.ISODay(day), at, sealed)
		return err
	})
}

// ---- Diario ----

const entryCols = `day, updated_at, sealed`

func (s store) scanEntries(rows pgx.Rows) ([]entry, error) {
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (entry, error) {
		var e entry
		var sealed []byte
		if err := r.Scan(&e.Day, &e.Updated, &sealed); err != nil {
			return e, err
		}
		return e, s.box.OpenJSON(sealEntry, sealed, &e.entryData)
	})
}

// entries son las entradas del diario entre dos días (incluidos), en orden.
func (s store) entries(ctx context.Context, owner string, from, to time.Time) ([]entry, error) {
	rows, _ := s.db.Query(ctx, `SELECT `+entryCols+` FROM journal WHERE owner = $1 AND day BETWEEN $2 AND $3 ORDER BY day`,
		owner, fmtes.ISODay(from), fmtes.ISODay(to))
	return s.scanEntries(rows)
}

// entry es la entrada de un día; false si no hay.
func (s store) entry(ctx context.Context, owner string, day time.Time) (entry, bool, error) {
	list, err := s.entries(ctx, owner, day, day)
	if err != nil || len(list) == 0 {
		return entry{Day: day}, false, err
	}
	return list[0], true, nil
}

// saveEntry guarda la entrada de un día; si queda vacía, la borra.
func (s store) saveEntry(ctx context.Context, owner string, day time.Time, d entryData, now time.Time) error {
	if d.empty() {
		return s.deleteEntry(ctx, owner, day)
	}
	sealed, err := s.box.SealJSON(sealEntry, d)
	if err != nil {
		return err
	}
	return s.change(ctx, owner, func(s store) error {
		_, err := s.db.Exec(ctx, `INSERT INTO journal (owner, day, updated_at, sealed) VALUES ($1, $2, $3, $4)
			ON CONFLICT (owner, day) DO UPDATE SET updated_at = excluded.updated_at, sealed = excluded.sealed`,
			owner, fmtes.ISODay(day), now, sealed)
		return err
	})
}

func (s store) deleteEntry(ctx context.Context, owner string, day time.Time) error {
	return s.change(ctx, owner, func(s store) error {
		_, err := s.db.Exec(ctx, `DELETE FROM journal WHERE owner = $1 AND day = $2`, owner, fmtes.ISODay(day))
		return err
	})
}

// hasEntry dice si hay algo escrito ese día (sin descifrarlo).
func (s store) hasEntry(ctx context.Context, owner string, day time.Time) (bool, error) {
	var ok bool
	err := s.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM journal WHERE owner = $1 AND day = $2)`, owner, fmtes.ISODay(day)).Scan(&ok)
	return ok, err
}

// ---- Preferencias ----

// settingsData: el aviso de la tarde para escribir el diario (apagado si no
// se enciende).
type settingsData struct {
	Nudge     bool   `json:"aviso_diario,omitempty"`
	NudgeTime string `json:"hora_aviso_diario,omitempty"` // HH:MM
}

const defaultNudge = "21:30"

func (d settingsData) nudgeTime() string {
	if d.NudgeTime == "" {
		return defaultNudge
	}
	return d.NudgeTime
}

func (s store) settings(ctx context.Context, owner string) (settingsData, error) {
	var sealed []byte
	err := s.db.QueryRow(ctx, `SELECT sealed FROM settings WHERE owner = $1`, owner).Scan(&sealed)
	if errors.Is(err, pgx.ErrNoRows) {
		return settingsData{}, nil
	}
	var d settingsData
	if err != nil {
		return d, err
	}
	return d, s.box.OpenJSON(sealSetting, sealed, &d)
}

func (s store) saveSettings(ctx context.Context, owner string, d settingsData) error {
	sealed, err := s.box.SealJSON(sealSetting, d)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(ctx, `INSERT INTO settings (owner, sealed) VALUES ($1, $2)
		ON CONFLICT (owner) DO UPDATE SET sealed = excluded.sealed`, owner, sealed)
	return err
}

type ownedSettings struct {
	Owner    string
	NudgedOn time.Time
	settingsData
}

// allSettings son las preferencias de todos: solo para la tarea de los
// avisos.
func (s store) allSettings(ctx context.Context) ([]ownedSettings, error) {
	rows, _ := s.db.Query(ctx, `SELECT owner, nudged_on, sealed FROM settings`)
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (ownedSettings, error) {
		var o ownedSettings
		var on *time.Time
		var sealed []byte
		if err := r.Scan(&o.Owner, &on, &sealed); err != nil {
			return o, err
		}
		if on != nil {
			o.NudgedOn = *on
		}
		return o, s.box.OpenJSON(sealSetting, sealed, &o.settingsData)
	})
}

// claimNudge apunta que hoy ya se ha avisado de escribir el diario; false
// si ya estaba.
func (s store) claimNudge(ctx context.Context, owner string, day time.Time) (bool, error) {
	tag, err := s.db.Exec(ctx, `UPDATE settings SET nudged_on = $2 WHERE owner = $1 AND nudged_on IS DISTINCT FROM $2::date`, owner, fmtes.ISODay(day))
	return err == nil && tag.RowsAffected() > 0, err
}

// ---- Avisos para Telegram ----

// addNotice deja un aviso para la pasarela. ref, si no está vacía, es con lo que se da por
// hecho (markDone).
func (s store) addNotice(ctx context.Context, owner, text, ref string, at time.Time) error {
	_, err := s.db.Exec(ctx, `INSERT INTO notices (owner, created_at, sealed, done_ref) VALUES ($1, $2, $3, NULLIF($4, ''))`,
		owner, at, s.box.SealString(sealNotice, text), ref)
	return err
}

type notice struct {
	Kind string `json:"tipo"`
	Text string `json:"texto"`
	Done string `json:"hecho,omitempty"`    // la referencia para darlo por hecho
	Can  bool   `json:"posponer,omitempty"` // se puede posponer
}

// takeNotices entrega los avisos pendientes de una persona (los de hace más
// de 3 horas ya no se mandan: eran para otro momento) y los marca como
// entregados. De paso borra los de más de 7 días.
func (s store) takeNotices(ctx context.Context, owner string, now time.Time) ([]notice, error) {
	rows, _ := s.db.Query(ctx, `UPDATE notices SET delivered_at = $2
		WHERE owner = $1 AND delivered_at IS NULL AND created_at > $3
		RETURNING id, sealed, COALESCE(done_ref, '')`, owner, now, now.Add(-freshNotice))
	type row struct {
		id        int64
		text, ref string
	}
	list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (row, error) {
		var x row
		var sealed []byte
		if err := r.Scan(&x.id, &sealed, &x.ref); err != nil {
			return x, err
		}
		var err error
		x.text, err = s.box.OpenString(sealNotice, sealed)
		return x, err
	})
	if err != nil {
		return nil, err
	}
	if err := s.purgeNotices(ctx, now); err != nil {
		return nil, err
	}
	sort.Slice(list, func(i, j int) bool { return list[i].id < list[j].id })
	out := []notice{}
	for _, x := range list {
		out = append(out, notice{Kind: "habitos", Text: x.text, Done: x.ref, Can: true})
	}
	return out, nil
}

// purgeNotices borra los avisos de más de 7 días.
func (s store) purgeNotices(ctx context.Context, now time.Time) error {
	_, err := s.db.Exec(ctx, `DELETE FROM notices WHERE created_at < $1`, now.Add(-keepNotice))
	return err
}
