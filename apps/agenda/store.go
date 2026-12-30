package agenda

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/emersion/go-ical"
	"github.com/emersion/go-vcard"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"homeserver/platform/avisos"
	sealpkg "homeserver/platform/seal"
)

var (
	errNotFound = userErr("no existe")
	errConflict = userErr("ha cambiado mientras tanto")
)

// store guarda los datos personales cifrados (platform/seal): el texto de
// eventos, contactos, correos, avisos y ajustes va en columnas "sealed" y, para
// buscar, quedan huellas de las palabras en "tokens".
type store struct {
	db  conn
	box *sealpkg.Box
}

// conn es el pool o la transacción de una operación.
type conn interface {
	Begin(ctx context.Context) (pgx.Tx, error)
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	SendBatch(ctx context.Context, b *pgx.Batch) pgx.BatchResults
}

// lockOwner toma el cerrojo del dueño de un calendario: el de las operaciones (platform/ops) y
// el de los disparadores de objects. Va antes de tocar la fila: al revés, una operación y el
// móvil que sincroniza se esperarían el uno al otro.
func lockOwner(ctx context.Context, tx pgx.Tx, collID int64) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended(current_schema() || '|' || owner, 0)) FROM collections WHERE id = $1`, collID)
	return err
}

// Contextos de cifrado: lo de una columna no se descifra como otra.
const (
	sealPrefs   = "agenda/prefs"
	sealObject  = "agenda/objects"
	sealCard    = "agenda/contacts"
	sealNotice  = "agenda/notices"
	sealMessage = "agenda/messages"
)

// prefs son los ajustes de cada cuenta.
type prefs struct {
	SummaryOn   bool   `json:"summary_on"`   // el aviso «Buenos días»
	SummaryAt   string `json:"summary_at"`   // HH:MM
	SummaryAI   bool   `json:"summary_ai"`   // con resumen del correo hecho por la IA
	RemindersOn bool   `json:"reminders_on"` // avisos de eventos y tareas
	DefaultMin  int    `json:"default_min"`  // aviso por defecto al crear un evento (0: sin aviso)
	Home        string `json:"home"`         // dirección de casa, origen de las rutas
	OutlookApp  string `json:"outlook_app"`  // ID de la app de Azure para Outlook
	// Remitentes (direcciones o dominios) que siempre son importantes o que
	// se ignoran (cuentan como comerciales: no van a la IA si no se pide).
	MailImportant []string `json:"mail_important,omitempty"`
	MailIgnore    []string `json:"mail_ignore,omitempty"`
	// Ciudad del tiempo en el resumen; vacía: la de la dirección de casa.
	WeatherCity string `json:"weather_city,omitempty"`
	// Sin la sección de Cartera en el resumen (al revés, para que salga por
	// defecto en las cuentas que ya existían).
	NoWallet bool `json:"no_wallet,omitempty"`
	// Apps cuya sección no sale en el resumen (extras.go).
	NoSections []string `json:"no_sections,omitempty"`
}

// weatherCity es la ciudad del tiempo: la elegida o la última parte de la
// dirección de casa sin números («Calle Mayor 3, 28013 Madrid» → «Madrid»).
// A Open-Meteo solo va este nombre, nunca la dirección: si en la elegida han
// escrito una, también se saca de ella la localidad.
func (p prefs) weatherCity() string {
	c := strings.TrimSpace(p.WeatherCity)
	if c != "" && onlyCity(c) {
		return c
	}
	if c = cityOf(c); c != "" {
		return c
	}
	return cityOf(p.Home)
}

// onlyCity dice si un texto puede ser el nombre de una localidad y no una
// dirección.
func onlyCity(s string) bool {
	return !strings.ContainsFunc(s, func(r rune) bool { return r == ',' || unicode.IsDigit(r) })
}

// cityOf saca la localidad de una dirección.
func cityOf(addr string) string {
	parts := strings.Split(addr, ",")
	// La primera parte es la calle, salvo que no haya ningún número («Madrid,
	// España»).
	first := 1
	if !strings.ContainsFunc(addr, unicode.IsDigit) && len(parts) > 1 {
		first = 0
	}
	// De atrás adelante: la primera parte que, sin números, sin «CP» y sin el
	// país, aún diga algo.
	for i := len(parts) - 1; i >= first; i-- {
		if c := cityPart(parts[i]); c != "" {
			return c
		}
	}
	return ""
}

// cityPart limpia una parte de la dirección: «CP 46001 Valencia» → «Valencia»;
// «Alboraya (Valencia)» → «Alboraya»; «CP», «46001» o «España» → «».
func cityPart(s string) string {
	if i := strings.Index(s, "("); i >= 0 {
		s = s[:i] // la provincia entre paréntesis confunde al buscador
	}
	var words []string
	for _, w := range strings.Fields(s) {
		w = strings.Trim(strings.Map(func(r rune) rune {
			if r >= '0' && r <= '9' {
				return -1
			}
			return r
		}, w), " .:-()")
		switch fold(strings.ReplaceAll(w, ".", "")) {
		case "", "cp", "cod", "codigo", "postal":
			continue
		}
		words = append(words, w)
	}
	c := strings.Join(words, " ")
	switch fold(c) {
	case "espana", "spain":
		return ""
	}
	return c
}

// defaultPrefs son los valores de lo que falte al leer unos ajustes ya
// guardados: si se cambia uno, cambia para quien ya usaba la app sin haberlo
// tocado. ensureUser los guarda enteros al dar de alta, pero los de antes del
// cifrado pueden no traer todas las claves.
func defaultPrefs() prefs {
	return prefs{SummaryOn: true, SummaryAt: "07:45", SummaryAI: true, RemindersOn: true, DefaultMin: 15}
}

// newUserPrefs son los ajustes con los que empieza una cuenta. La IA, apagada:
// el correo no sale del servidor hasta que la persona lo pide.
func newUserPrefs() prefs {
	p := defaultPrefs()
	p.SummaryAI = false
	return p
}

// fold pasa a minúsculas y quita las tildes, para buscar.
func fold(s string) string { return sealpkg.Fold(s) }

func etagOf(data string) string {
	h := sha256.Sum256([]byte(data))
	return hex.EncodeToString(h[:12])
}

// ensureUser da de alta la cuenta con su calendario y su libreta.
func (s store) ensureUser(ctx context.Context, user string) error {
	var created bool
	err := s.db.QueryRow(ctx, `INSERT INTO users (username, prefs_sealed) VALUES ($1, $2)
		ON CONFLICT (username) DO NOTHING RETURNING true`, user, s.box.Seal(sealPrefs, mustJSON(newUserPrefs()))).Scan(&created)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	_, err = s.db.Exec(ctx, `INSERT INTO collections (owner, kind, slug, name, color, components) VALUES
		($1, 'cal', 'personal', 'Personal', '#2f6f5e', '{VEVENT,VTODO}'),
		($1, 'card', 'contactos', 'Contactos', '', '{}')
		ON CONFLICT DO NOTHING`, user)
	return err
}

func mustJSON(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}

func (s store) users(ctx context.Context) ([]string, error) {
	rows, _ := s.db.Query(ctx, `SELECT username FROM users ORDER BY username`)
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

func (s store) prefs(ctx context.Context, user string) (prefs, error) {
	p := defaultPrefs()
	var raw []byte
	if err := s.db.QueryRow(ctx, `SELECT prefs_sealed FROM users WHERE username = $1`, user).Scan(&raw); err != nil {
		return p, err
	}
	err := s.box.OpenJSON(sealPrefs, raw, &p)
	return p, err
}

func (s store) savePrefs(ctx context.Context, user string, p prefs) error {
	_, err := s.db.Exec(ctx, `UPDATE users SET prefs_sealed = $2 WHERE username = $1`, user, s.box.Seal(sealPrefs, mustJSON(p)))
	return err
}

// ---- Colecciones ----

type collection struct {
	ID         int64
	Owner      string
	Kind       string
	Slug       string
	Name       string
	Color      string
	Components []string
}

func (s store) collections(ctx context.Context, owner, kind string) ([]collection, error) {
	rows, _ := s.db.Query(ctx, `SELECT id, owner, kind, slug, name, color, components FROM collections
		WHERE owner = $1 AND kind = $2 ORDER BY id`, owner, kind)
	return pgx.CollectRows(rows, pgx.RowToStructByPos[collection])
}

func (s store) collection(ctx context.Context, owner, kind, slug string) (collection, error) {
	rows, _ := s.db.Query(ctx, `SELECT id, owner, kind, slug, name, color, components FROM collections
		WHERE owner = $1 AND kind = $2 AND slug = $3`, owner, kind, slug)
	c, err := pgx.CollectExactlyOneRow(rows, pgx.RowToStructByPos[collection])
	if errors.Is(err, pgx.ErrNoRows) {
		return c, errNotFound
	}
	return c, err
}

func (s store) createCollection(ctx context.Context, c collection) error {
	_, err := s.db.Exec(ctx, `INSERT INTO collections (owner, kind, slug, name, color, components)
		VALUES ($1, $2, $3, $4, $5, $6)`, c.Owner, c.Kind, c.Slug, c.Name, c.Color, c.Components)
	if err != nil && strings.Contains(err.Error(), "duplicate key") {
		return errConflict
	}
	return err
}

func (s store) deleteCollection(ctx context.Context, owner, kind, slug string) error {
	tag, err := s.db.Exec(ctx, `DELETE FROM collections WHERE owner = $1 AND kind = $2 AND slug = $3`, owner, kind, slug)
	if err == nil && tag.RowsAffected() == 0 {
		return errNotFound
	}
	return err
}

// ---- Eventos y tareas ----

type object struct {
	ID       int64
	CollID   int64
	Calendar string // slug del calendario
	Name     string
	Data     string
	ETag     string
	Updated  time.Time
	APIID    string // el que sale por la API
	Rev      int64
}

const objectCols = `o.id, o.collection_id, c.slug, o.name, o.sealed, o.etag, o.updated_at, o.api_id::text, o.rev`

// scanObject lee objectCols (y dest, detrás) y descifra el iCalendar.
func (s store) scanObject(r pgx.CollectableRow, dest ...any) (object, error) {
	var o object
	var sealed []byte
	if err := r.Scan(append([]any{&o.ID, &o.CollID, &o.Calendar, &o.Name, &sealed, &o.ETag, &o.Updated, &o.APIID, &o.Rev}, dest...)...); err != nil {
		return o, err
	}
	var err error
	o.Data, err = s.box.OpenString(sealObject, sealed)
	return o, err
}

func (s store) objects(ctx context.Context, where string, args ...any) ([]object, error) {
	rows, _ := s.db.Query(ctx, `SELECT `+objectCols+` FROM objects o JOIN collections c ON c.id = o.collection_id WHERE `+where, args...)
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (object, error) { return s.scanObject(r) })
}

func (s store) object(ctx context.Context, where string, args ...any) (object, error) {
	list, err := s.objects(ctx, where+` LIMIT 1`, args...)
	if err != nil {
		return object{}, err
	}
	if len(list) == 0 {
		return object{}, errNotFound
	}
	return list[0], nil
}

func (s store) objectByName(ctx context.Context, collID int64, name string) (object, error) {
	return s.object(ctx, `o.collection_id = $1 AND o.name = $2`, collID, name)
}

func (s store) objectByID(ctx context.Context, owner string, id int64) (object, error) {
	return s.object(ctx, `c.owner = $1 AND o.id = $2`, owner, id)
}

// taskID es el id de aquí de una tarea que se nombra por el de la API.
func (s store) taskID(ctx context.Context, owner, apiID string) (id int64, err error) {
	err = s.db.QueryRow(ctx, `SELECT o.id FROM objects o JOIN collections c ON c.id = o.collection_id
		WHERE c.owner = $1 AND o.api_id = $2 AND o.comp = 'VTODO'`, owner, apiID).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		err = errNotFound
	}
	return id, err
}

func (s store) listObjects(ctx context.Context, collID int64) ([]object, error) {
	return s.objects(ctx, `o.collection_id = $1 ORDER BY o.id`, collID)
}

// objectsBetween son los eventos y tareas con alguna vez entre from y to
// (o sin fecha, si undated).
func (s store) objectsBetween(ctx context.Context, owner string, from, to time.Time) ([]object, error) {
	return s.objects(ctx, `c.owner = $1 AND c.kind = 'cal' AND o.starts_at < $3 AND (o.ends_at IS NULL OR o.ends_at >= $2)
		ORDER BY o.starts_at`, owner, from, to)
}

func (s store) openTasks(ctx context.Context, owner string) ([]object, error) {
	return s.objects(ctx, `c.owner = $1 AND o.comp = 'VTODO' AND NOT o.done ORDER BY o.starts_at NULLS LAST, o.id`, owner)
}

// searchObjects busca por huellas: cada palabra, entera o como comienzo de
// palabra (desde 3 letras), en el título, el lugar o la descripción.
func (s store) searchObjects(ctx context.Context, owner, q string, limit int) ([]object, error) {
	return s.objects(ctx, `c.owner = $1 AND c.kind = 'cal' AND o.tokens @> $2 ORDER BY o.starts_at DESC NULLS LAST LIMIT `+fmt.Sprint(limit),
		owner, s.box.Query("t", q))
}

// putObject guarda un evento o tarea. ifMatch (etag) evita pisar cambios
// ajenos; ifNoneMatch, crear encima de uno que ya existe.
func (s store) putObject(ctx context.Context, collID int64, name string, cal *ical.Calendar, ifMatch string, ifNoneMatch bool, now time.Time) (object, error) {
	return s.putObjectSince(ctx, collID, name, cal, ifMatch, ifNoneMatch, now, now)
}

// putObjectSince es putObject, y sus avisos cuentan desde since: uno que ya ha pasado sale en la
// vuelta siguiente.
func (s store) putObjectSince(ctx context.Context, collID int64, name string, cal *ical.Calendar, ifMatch string, ifNoneMatch bool, now, since time.Time) (object, error) {
	d, err := derive(cal)
	if err != nil {
		return object{}, err
	}
	data, err := encodeCal(cal)
	if err != nil {
		return object{}, userCause(err, "el evento no es un iCalendar válido")
	}
	if len(data) > 1<<20 {
		return object{}, userErr("el evento es demasiado grande")
	}
	etag := etagOf(data)
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return object{}, err
	}
	defer tx.Rollback(ctx)
	if err := lockOwner(ctx, tx, collID); err != nil {
		return object{}, err
	}
	var cur string
	var pending *time.Time
	err = tx.QueryRow(ctx, `SELECT etag, next_alarm_at FROM objects WHERE collection_id = $1 AND name = $2 FOR UPDATE`, collID, name).Scan(&cur, &pending)
	exists := err == nil
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return object{}, err
	}
	// Cambiarlo cuando su aviso ya tocaba y aún no ha salido no se lo salta.
	if pending != nil && !pending.After(since) {
		since = pending.Add(-time.Second)
	}
	var next *time.Time
	if t := nextAlarm(cal, since); !t.IsZero() {
		next = &t
	}
	if (ifNoneMatch && exists) || (ifMatch != "" && (!exists || cur != ifMatch)) {
		return object{}, errConflict
	}
	if !exists {
		var dup bool
		tx.QueryRow(ctx, `SELECT true FROM objects WHERE collection_id = $1 AND uid = $2`, collID, d.UID).Scan(&dup)
		if dup {
			return object{}, fmt.Errorf("%w: ya hay otro elemento con el UID %s", errConflict, d.UID)
		}
	}
	var o object
	err = tx.QueryRow(ctx, `INSERT INTO objects (collection_id, name, uid, comp, sealed, etag,
			starts_at, ends_at, all_day, recurring, done, next_alarm_at, tokens, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14)
		ON CONFLICT (collection_id, name) DO UPDATE SET uid = $3, comp = $4, sealed = $5, etag = $6,
			starts_at = $7, ends_at = $8, all_day = $9, recurring = $10, done = $11,
			next_alarm_at = $12, tokens = $13, updated_at = $14
		RETURNING id, updated_at`,
		collID, name, d.UID, d.Comp, s.box.SealString(sealObject, data), etag,
		d.Start, d.End, d.AllDay, d.Recurring, d.Done, next, objectTokens(s.box, d.Summary, d.Location, d.Description), now).Scan(&o.ID, &o.Updated)
	if err != nil {
		return object{}, err
	}
	o.CollID, o.Name, o.Data, o.ETag = collID, name, data, etag
	return o, tx.Commit(ctx)
}

func (s store) deleteObject(ctx context.Context, collID int64, name, ifMatch string) error {
	q, args := `DELETE FROM objects WHERE collection_id = $1 AND name = $2`, []any{collID, name}
	if ifMatch != "" {
		q, args = q+` AND etag = $3`, append(args, ifMatch)
	}
	var tag pgconn.CommandTag
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) (err error) {
		if err = lockOwner(ctx, tx, collID); err == nil {
			tag, err = tx.Exec(ctx, q, args...)
		}
		return err
	})
	if err == nil && tag.RowsAffected() == 0 {
		if ifMatch != "" {
			if _, err := s.objectByName(ctx, collID, name); err == nil {
				return errConflict
			}
		}
		return errNotFound
	}
	return err
}

// ---- Avisos de eventos ----

type dueAlarm struct {
	object
	Owner string
	Next  time.Time
}

func (s store) dueAlarms(ctx context.Context, now time.Time) ([]dueAlarm, error) {
	rows, _ := s.db.Query(ctx, `SELECT `+objectCols+`, c.owner, o.next_alarm_at FROM objects o JOIN collections c ON c.id = o.collection_id
		WHERE o.next_alarm_at <= $1 ORDER BY o.next_alarm_at`, now)
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (dueAlarm, error) {
		var a dueAlarm
		var err error
		if a.object, err = s.scanObject(r, &a.Owner, &a.Next); a.ID != 0 {
			err = nil // sin Data: que uno que no se descifra no deje a los demás sin aviso
		}
		return a, err
	})
}

// passAlarm deja los avisos de un evento y pasa al siguiente, todo a la vez. Si entretanto lo
// han cambiado no hace nada: su aviso sigue pendiente (putObject) y sale en la vuelta siguiente.
func (s store) passAlarm(ctx context.Context, a dueAlarm, texts []string, ref string, next, now time.Time) error {
	var v *time.Time
	if !next.IsZero() {
		v = &next
	}
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		if err := lockOwner(ctx, tx, a.CollID); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `UPDATE objects SET next_alarm_at = $3 WHERE id = $1 AND etag = $2 AND next_alarm_at = $4`, a.ID, a.ETag, v, a.Next)
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		for _, text := range texts {
			if err := (store{tx, s.box}).addNotice(ctx, a.Owner, "recordatorio", text, ref, now); err != nil {
				return err
			}
		}
		return nil
	})
}

// addSummary deja el «Buenos días» de un día y lo da por hecho, a la vez y una sola vez.
func (s store) addSummary(ctx context.Context, owner, day, text string, now time.Time) error {
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE users SET summary_day = $2 WHERE username = $1 AND summary_day <> $2`, owner, day)
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		return store{tx, s.box}.addNotice(ctx, owner, "resumen", text, "", now)
	})
}

// ---- Contactos ----

type cardRow struct {
	ID      int64
	CollID  int64
	Name    string
	Data    string
	ETag    string
	Updated time.Time
}

const cardCols = `k.id, k.collection_id, k.name, k.sealed, k.etag, k.updated_at`

func (s store) cards(ctx context.Context, where string, args ...any) ([]cardRow, error) {
	rows, _ := s.db.Query(ctx, `SELECT `+cardCols+` FROM contacts k JOIN collections c ON c.id = k.collection_id WHERE `+where, args...)
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (cardRow, error) {
		var c cardRow
		var sealed []byte
		if err := r.Scan(&c.ID, &c.CollID, &c.Name, &sealed, &c.ETag, &c.Updated); err != nil {
			return c, err
		}
		var err error
		c.Data, err = s.box.OpenString(sealCard, sealed)
		return c, err
	})
}

// byName ordena contactos por su nombre (va cifrado: se ordena aquí, no en
// SQL) y se queda con los limit primeros (0: todos).
func byName(list []cardRow, limit int) []cardRow {
	key := make(map[int64]string, len(list))
	for _, r := range list {
		if c, err := decodeCard(r.Data); err == nil {
			key[r.ID] = fold(viewContact(r.ID, c).Name)
		}
	}
	sort.SliceStable(list, func(i, j int) bool { return key[list[i].ID] < key[list[j].ID] })
	if limit > 0 && len(list) > limit {
		list = list[:limit]
	}
	return list
}

func (s store) card(ctx context.Context, where string, args ...any) (cardRow, error) {
	list, err := s.cards(ctx, where+` LIMIT 1`, args...)
	if err != nil {
		return cardRow{}, err
	}
	if len(list) == 0 {
		return cardRow{}, errNotFound
	}
	return list[0], nil
}

func (s store) cardByName(ctx context.Context, collID int64, name string) (cardRow, error) {
	return s.card(ctx, `k.collection_id = $1 AND k.name = $2`, collID, name)
}

func (s store) cardByID(ctx context.Context, owner string, id int64) (cardRow, error) {
	return s.card(ctx, `c.owner = $1 AND k.id = $2`, owner, id)
}

func (s store) listCards(ctx context.Context, collID int64) ([]cardRow, error) {
	return s.cards(ctx, `k.collection_id = $1 ORDER BY k.id`, collID)
}

// searchCards busca contactos que tengan todas las palabras (en el nombre,
// la empresa, correos, teléfonos, direcciones o notas). Sin palabras, todos.
func (s store) searchCards(ctx context.Context, owner, q string, limit int) ([]cardRow, error) {
	list, err := s.cards(ctx, `c.owner = $1 AND k.tokens @> $2`, owner, s.box.Query("t", q))
	return byName(list, limit), err
}

// birthdays son los contactos que cumplen años alguno de esos días (MM-DD).
func (s store) birthdays(ctx context.Context, owner string, mmdd ...string) ([]cardRow, error) {
	tokens := make([]int64, 0, len(mmdd))
	for _, d := range mmdd {
		tokens = append(tokens, s.box.Token("cumple", d))
	}
	list, err := s.cards(ctx, `c.owner = $1 AND k.birthday_token = ANY($2)`, owner, tokens)
	return byName(list, 0), err
}

// birthdayToken es la huella del día y mes ("MM-DD") de un cumpleaños.
func birthdayToken(box *sealpkg.Box, birthday string) *int64 {
	if len(birthday) < 5 {
		return nil
	}
	t := box.Token("cumple", birthday[len(birthday)-5:])
	return &t
}

func objectTokens(box *sealpkg.Box, summary, location, description string) []int64 {
	return box.Index(nil, "t", summary+" "+location+" "+description)
}

func (s store) putCard(ctx context.Context, collID int64, name string, c vcard.Card, ifMatch string, ifNoneMatch bool, now time.Time) (cardRow, error) {
	uid := c.Value(vcard.FieldUID)
	if uid == "" {
		uid = strings.TrimSuffix(name, ".vcf")
		c.SetValue(vcard.FieldUID, uid)
	}
	data, err := encodeCard(c)
	if err != nil {
		return cardRow{}, userCause(err, "el contacto no es un vCard válido")
	}
	if len(data) > 2<<20 {
		return cardRow{}, userErr("el contacto es demasiado grande")
	}
	v := viewContact(0, c)
	etag := etagOf(data)
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return cardRow{}, err
	}
	defer tx.Rollback(ctx)
	var cur string
	err = tx.QueryRow(ctx, `SELECT etag FROM contacts WHERE collection_id = $1 AND name = $2 FOR UPDATE`, collID, name).Scan(&cur)
	exists := err == nil
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return cardRow{}, err
	}
	if (ifNoneMatch && exists) || (ifMatch != "" && (!exists || cur != ifMatch)) {
		return cardRow{}, errConflict
	}
	r := cardRow{CollID: collID, Name: name, Data: data, ETag: etag}
	err = tx.QueryRow(ctx, `INSERT INTO contacts (collection_id, name, uid, sealed, etag, birthday_token, tokens, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		ON CONFLICT (collection_id, name) DO UPDATE SET uid = $3, sealed = $4, etag = $5, birthday_token = $6,
			tokens = $7, updated_at = $8
		RETURNING id, updated_at`, collID, name, uid, s.box.SealString(sealCard, data), etag, birthdayToken(s.box, v.Birthday),
		s.box.Index(nil, "t", contactSearch(v)), now).Scan(&r.ID, &r.Updated)
	if err != nil {
		return cardRow{}, err
	}
	return r, tx.Commit(ctx)
}

func (s store) deleteCard(ctx context.Context, collID int64, name, ifMatch string) error {
	q, args := `DELETE FROM contacts WHERE collection_id = $1 AND name = $2`, []any{collID, name}
	if ifMatch != "" {
		q, args = q+` AND etag = $3`, append(args, ifMatch)
	}
	tag, err := s.db.Exec(ctx, q, args...)
	if err == nil && tag.RowsAffected() == 0 {
		if ifMatch != "" {
			if _, err := s.cardByName(ctx, collID, name); err == nil {
				return errConflict
			}
		}
		return errNotFound
	}
	return err
}

// ---- Avisos ----

// addNotice deja un aviso para la pasarela. ref, si no está vacía, es con lo que se da por
// hecho (markDone).
func (s store) addNotice(ctx context.Context, owner, kind, text, ref string, at time.Time) error {
	_, err := s.db.Exec(ctx, `INSERT INTO notices (owner, kind, sealed, created_at, done_ref) VALUES ($1, $2, $3, $4, NULLIF($5, ''))`,
		owner, kind, s.box.SealString(sealNotice, text), at, ref)
	return err
}

type notice struct {
	Kind string `json:"tipo"`
	Text string `json:"texto"`
	Done string `json:"hecho,omitempty"`    // la referencia para darlo por hecho
	Can  bool   `json:"posponer,omitempty"` // se puede posponer
}

// takeNotices entrega los avisos pendientes de una cuenta (los de más de un
// día ya no se mandan) y los marca como entregados.
func (s store) takeNotices(ctx context.Context, owner string, now time.Time) ([]notice, error) {
	list, err := avisos.Caja{DB: s.db, Box: s.box, Use: sealNotice, Fresh: 24 * time.Hour, Cols: `kind, COALESCE(done_ref, '')`}.Take(ctx, owner, now)
	if err != nil {
		return nil, err
	}
	out := []notice{}
	for _, x := range list {
		out = append(out, notice{Kind: x.Kind, Text: x.Text, Done: x.Ref, Can: x.Kind == "recordatorio"})
	}
	return out, nil
}
