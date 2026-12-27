package gastos

import (
	"context"
	"errors"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"homeserver/platform/app"
	"homeserver/platform/fmtes"
	"homeserver/platform/seal"
	"homeserver/platform/textx"
)

const errDuplicate = app.Bad("Ya tienes una categoría con ese nombre.")

const (
	maxCategories = 60
	maxRules      = 300
	maxMovements  = 50000
	maxSubs       = 100
	keepNotice    = 7 * 24 * time.Hour
	keepYears     = 5 // los movimientos de hace más se borran solos
)

// store guarda lo de cada persona cifrado (platform/seal). Todas las
// consultas filtran por el dueño, salvo owners, que da la lista de cuentas a
// la tarea de los avisos.
type store struct {
	db  conn
	box *seal.Box
}

// conn es el pool o, dentro de una operación (platform/ops), su transacción: ahí Begin es
// un punto al que volver.
type conn interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Begin(ctx context.Context) (pgx.Tx, error)
}

// Contextos de cifrado: lo de una tabla no se descifra como otra.
const (
	sealCat    = "gastos/categories"
	sealRule   = "gastos/rules"
	sealMov    = "gastos/movements"
	sealSub    = "gastos/subscriptions"
	sealNotice = "gastos/notices"
)

// nullID es NULL para el id 0 (sin categoría).
func nullID(id int64) *int64 {
	if id == 0 {
		return nil
	}
	return &id
}

// unique dice con errDuplicate que esa categoría ya está.
func unique(err error) error {
	var pe *pgconn.PgError
	if errors.As(err, &pe) && pe.Code == "23505" {
		return errDuplicate
	}
	return err
}

// Una fila tiene dos identificadores: el número, que va en las direcciones de la web y une
// las tablas, y el uid, que es el id de la API y del asistente. Con idOf y uidOf se pasa de
// uno a otro, y de paso se sabe que la fila es de la persona. table es siempre una constante.

func (s store) idOf(ctx context.Context, table, owner, uid string) (id int64, err error) {
	var u pgtype.UUID
	if u.Scan(uid) != nil {
		return 0, app.ErrNotFound // no lo ha dado la app: no es de ninguna fila
	}
	err = s.db.QueryRow(ctx, `SELECT id FROM `+table+` WHERE owner = $1 AND uid = $2`, owner, u).Scan(&id)
	return id, missing(err)
}

func (s store) uidOf(ctx context.Context, table, owner string, id int64) (uid string, err error) {
	err = s.db.QueryRow(ctx, `SELECT uid::text FROM `+table+` WHERE owner = $1 AND id = $2`, owner, id).Scan(&uid)
	return uid, missing(err)
}

func missing(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return app.ErrNotFound
	}
	return err
}

// one ejecuta algo que tiene que cambiar una fila de la persona.
func (s store) one(ctx context.Context, sql string, args ...any) error {
	tag, err := s.db.Exec(ctx, sql, args...)
	if err == nil && tag.RowsAffected() == 0 {
		return app.ErrNotFound
	}
	return err
}

// room da un error si la persona ya tiene limit filas en la tabla. what es cómo se llaman.
func room(ctx context.Context, tx pgx.Tx, table, owner string, limit int, what string) error {
	var n int
	err := tx.QueryRow(ctx, `SELECT count(*) FROM `+table+` WHERE owner = $1`, owner).Scan(&n)
	if err == nil && n >= limit {
		return app.Bad("Has llegado al máximo de " + what + ".")
	}
	return err
}

// ownCat es la condición «la categoría $3 es de $1 (o no hay)».
const ownCat = `($3::bigint IS NULL OR EXISTS (SELECT 1 FROM categories WHERE owner = $1 AND id = $3))`

// ---- Cuentas y lo de serie ----

// Las categorías de serie. «otros» recoge lo que no encaja en ninguna regla;
// «ingresos», los ingresos sin categoría.
const (
	keyOther  = "otros"
	keyIncome = "ingresos"
	keySubs   = "suscripciones"
)

var defaultCats = []struct{ Key, Name string }{
	{"vivienda", "Vivienda"}, {"comida", "Comida"}, {"transporte", "Transporte"}, {"ocio", "Ocio"}, {"salud", "Salud"},
	{keySubs, "Suscripciones"}, {"ropa", "Ropa"}, {"educacion", "Educación"}, {keyIncome, "Ingresos"}, {keyOther, "Otros"},
}

// defaultRules son reglas de serie con palabras y marcas comunes (datos
// públicos, no de nadie). Se pueden borrar o cambiar.
var defaultRules = map[string][]string{
	"vivienda":   {"alquiler", "hipoteca", "comunidad", "electricidad", "gas natural", "iberdrola", "endesa", "naturgy"},
	"comida":     {"supermercado", "mercadona", "carrefour", "lidl", "aldi", "eroski", "alcampo", "panaderia", "fruteria", "carniceria"},
	"transporte": {"gasolina", "gasoil", "repsol", "cepsa", "renfe", "autobus", "taxi", "uber", "cabify", "parking", "peaje", "itv"},
	"ocio":       {"restaurante", "cine", "teatro", "concierto", "cafeteria"},
	"salud":      {"farmacia", "dentista", "medico", "clinica", "optica", "fisio"},
	keySubs:      {"netflix", "spotify", "hbo", "disney", "prime video", "icloud", "youtube premium", "gimnasio"},
	"ropa":       {"zara", "primark", "zapateria"},
	"educacion":  {"libreria", "academia", "curso"},
	keyIncome:    {"nomina", "salario", "transferencia recibida"},
}

// ensure da de alta la cuenta la primera vez, con sus categorías y reglas de
// serie. Si la persona borra luego alguna, no vuelve.
func (s store) ensure(ctx context.Context, owner string) error {
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `INSERT INTO owners (owner) VALUES ($1) ON CONFLICT DO NOTHING`, owner)
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		ids := map[string]int64{}
		for _, c := range defaultCats {
			sealed, err := s.box.SealJSON(sealCat, catData{Name: c.Name, Key: c.Key})
			if err != nil {
				return err
			}
			var id int64
			if err := tx.QueryRow(ctx, `INSERT INTO categories (owner, name_token, sealed) VALUES ($1, $2, $3) RETURNING id`,
				owner, s.catToken(c.Name), sealed).Scan(&id); err != nil {
				return err
			}
			ids[c.Key] = id
		}
		for _, c := range defaultCats {
			for _, text := range defaultRules[c.Key] {
				sealed, err := s.box.SealJSON(sealRule, ruleData{Text: text})
				if err != nil {
					return err
				}
				if _, err := tx.Exec(ctx, `INSERT INTO rules (owner, category_id, sealed) VALUES ($1, $2, $3)`, owner, ids[c.Key], sealed); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

// owners son todas las cuentas: solo para la tarea de los avisos.
func (s store) owners(ctx context.Context) ([]string, error) {
	rows, _ := s.db.Query(ctx, `SELECT owner FROM owners ORDER BY owner`)
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

// ---- Categorías ----

type catData struct {
	Name   string `json:"nombre"`
	Key    string `json:"clave,omitempty"`   // la de serie (comida, otros…); vacía en las suyas
	Budget int64  `json:"-"`                 // al mes, en céntimos; 0 sin presupuesto (dinero.go)
	Warned string `json:"avisado,omitempty"` // AAAA-MM del último aviso de presupuesto superado
}

type category struct {
	ID  int64
	UID string
	Rev int64
	catData
}

func (s store) catToken(name string) int64 {
	return s.box.Token("categoria", strings.Join(textx.Words(name), " "))
}

func (c category) rank() int {
	switch c.Key {
	case keyIncome:
		return 1
	case keyOther:
		return 2
	}
	return 0
}

// sortCats las ordena por nombre, con Ingresos y Otros al final.
func sortCats(list []category) {
	sort.SliceStable(list, func(i, j int) bool {
		if ri, rj := list[i].rank(), list[j].rank(); ri != rj {
			return ri < rj
		}
		return textx.Fold(list[i].Name) < textx.Fold(list[j].Name)
	})
}

func (s store) categories(ctx context.Context, owner string) ([]category, error) {
	rows, _ := s.db.Query(ctx, `SELECT id, uid::text, rev, sealed FROM categories WHERE owner = $1`, owner)
	list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (category, error) {
		var c category
		var sealed []byte
		if err := r.Scan(&c.ID, &c.UID, &c.Rev, &sealed); err != nil {
			return c, err
		}
		return c, s.box.OpenJSON(sealCat, sealed, &c.catData)
	})
	sortCats(list)
	return list, err
}

func (s store) addCategory(ctx context.Context, owner string, d catData) (int64, error) {
	sealed, err := s.box.SealJSON(sealCat, d)
	if err != nil {
		return 0, err
	}
	var id int64
	err = pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		if err := room(ctx, tx, "categories", owner, maxCategories, "categorías"); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `INSERT INTO categories (owner, name_token, sealed) VALUES ($1, $2, $3) RETURNING id`,
			owner, s.catToken(d.Name), sealed).Scan(&id)
	})
	return id, unique(err)
}

func (s store) updateCategory(ctx context.Context, owner string, c category) error {
	sealed, err := s.box.SealJSON(sealCat, c.catData)
	if err != nil {
		return err
	}
	return unique(s.one(ctx, `UPDATE categories SET name_token = $3, sealed = $4 WHERE owner = $1 AND id = $2`,
		owner, c.ID, s.catToken(c.Name), sealed))
}

// deleteCategory la borra con sus reglas; sus movimientos y suscripciones
// quedan sin categoría.
func (s store) deleteCategory(ctx context.Context, owner string, id int64) error {
	return s.one(ctx, `DELETE FROM categories WHERE owner = $1 AND id = $2`, owner, id)
}

// ---- Reglas ----

type ruleData struct {
	Text string `json:"texto"`
}

type rule struct {
	ID    int64
	UID   string
	Rev   int64
	CatID int64
	ruleData
}

func (s store) rules(ctx context.Context, owner string) ([]rule, error) {
	rows, _ := s.db.Query(ctx, `SELECT id, uid::text, rev, category_id, sealed FROM rules WHERE owner = $1 ORDER BY id`, owner)
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (rule, error) {
		var x rule
		var sealed []byte
		if err := r.Scan(&x.ID, &x.UID, &x.Rev, &x.CatID, &sealed); err != nil {
			return x, err
		}
		return x, s.box.OpenJSON(sealRule, sealed, &x.ruleData)
	})
}

// addRule guarda una regla. La categoría tiene que ser de la misma persona.
func (s store) addRule(ctx context.Context, owner string, r rule) (int64, error) {
	sealed, err := s.box.SealJSON(sealRule, r.ruleData)
	if err != nil {
		return 0, err
	}
	var id int64
	err = pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		if err := room(ctx, tx, "rules", owner, maxRules, "reglas"); err != nil {
			return err
		}
		err := tx.QueryRow(ctx, `INSERT INTO rules (owner, category_id, sealed)
			SELECT $1, id, $3 FROM categories WHERE owner = $1 AND id = $2 RETURNING id`, owner, r.CatID, sealed).Scan(&id)
		if errors.Is(err, pgx.ErrNoRows) {
			return app.ErrNotFound
		}
		return err
	})
	return id, err
}

func (s store) deleteRule(ctx context.Context, owner string, id int64) error {
	return s.one(ctx, `DELETE FROM rules WHERE owner = $1 AND id = $2`, owner, id)
}

// ---- Movimientos ----

// Tipos de movimiento.
const (
	kindExpense = "gasto"
	kindIncome  = "ingreso"
)

// Origen de un movimiento.
const (
	originWeb       = "web"
	originAssistant = "asistente"
	originSub       = "suscripcion"
)

type movData struct {
	Kind    string `json:"tipo"`
	Cents   int64  `json:"-"` // siempre positivo (dinero.go)
	Concept string `json:"concepto"`
	Account string `json:"cuenta,omitempty"` // cuenta o medio de pago
	Note    string `json:"nota,omitempty"`
	Origin  string `json:"origen,omitempty"`
	// Si salió de registrar un cobro, la suscripción. El uid se guarda para que siga
	// diciendo lo mismo cuando ya no esté: borrarla no toca sus movimientos.
	SubID  int64  `json:"suscripcion,omitempty"`
	SubUID string `json:"suscripcion_uid,omitempty"`
}

type movement struct {
	ID    int64
	UID   string
	Rev   int64
	Day   time.Time
	CatID int64 // 0: sin categoría
	movData
}

// Signed es el importe con signo: los gastos en negativo.
func (m movement) Signed() int64 {
	if m.Kind == kindIncome {
		return m.Cents
	}
	return -m.Cents
}

const movCols = `id, uid::text, rev, day, category_id, sealed`

func (s store) scanMovs(rows pgx.Rows) ([]movement, error) {
	list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (movement, error) {
		var m movement
		var cat *int64
		var sealed []byte
		if err := r.Scan(&m.ID, &m.UID, &m.Rev, &m.Day, &cat, &sealed); err != nil {
			return m, err
		}
		if cat != nil {
			m.CatID = *cat
		}
		return m, s.box.OpenJSON(sealMov, sealed, &m.movData)
	})
	// Lo más reciente arriba.
	sort.SliceStable(list, func(i, j int) bool {
		if !list[i].Day.Equal(list[j].Day) {
			return list[i].Day.After(list[j].Day)
		}
		return list[i].ID > list[j].ID
	})
	return list, err
}

// movements son los de una persona con fecha en [from, to); to cero, sin
// límite.
func (s store) movements(ctx context.Context, owner string, from, to time.Time) ([]movement, error) {
	if to.IsZero() {
		to = time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC)
	}
	rows, _ := s.db.Query(ctx, `SELECT `+movCols+` FROM movements WHERE owner = $1 AND day >= $2 AND day < $3`, owner, from, to)
	return s.scanMovs(rows)
}

// movementsByUID son los de esos uid; los que no estén, faltan.
func (s store) movementsByUID(ctx context.Context, owner string, uids []string) ([]movement, error) {
	rows, _ := s.db.Query(ctx, `SELECT `+movCols+` FROM movements WHERE owner = $1 AND uid = ANY($2::text[]::uuid[])`, owner, uids)
	return s.scanMovs(rows)
}

func (s store) movement(ctx context.Context, owner string, id int64) (movement, error) {
	rows, _ := s.db.Query(ctx, `SELECT `+movCols+` FROM movements WHERE owner = $1 AND id = $2`, owner, id)
	list, err := s.scanMovs(rows)
	if err != nil {
		return movement{}, err
	}
	if len(list) == 0 {
		return movement{}, app.ErrNotFound
	}
	return list[0], nil
}

func insertMov(ctx context.Context, tx pgx.Tx, owner string, m movement, sealed []byte) (int64, error) {
	if err := room(ctx, tx, "movements", owner, maxMovements, "movimientos"); err != nil {
		return 0, err
	}
	var id int64
	err := tx.QueryRow(ctx, `INSERT INTO movements (owner, day, category_id, sealed)
		SELECT $1::text, $2::date, $3::bigint, $4::bytea WHERE `+ownCat+` RETURNING id`,
		owner, m.Day, nullID(m.CatID), sealed).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, app.ErrNotFound
	}
	return id, err
}

// addMovement apunta un movimiento. La categoría tiene que ser de la misma
// persona.
func (s store) addMovement(ctx context.Context, owner string, m movement) (int64, error) {
	sealed, err := s.box.SealJSON(sealMov, m.movData)
	if err != nil {
		return 0, err
	}
	var id int64
	err = pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		id, err = insertMov(ctx, tx, owner, m, sealed)
		return err
	})
	return id, err
}

func (s store) updateMovement(ctx context.Context, owner string, m movement) error {
	sealed, err := s.box.SealJSON(sealMov, m.movData)
	if err != nil {
		return err
	}
	return s.one(ctx, `UPDATE movements SET category_id = $3, day = $4, sealed = $5
		WHERE owner = $1 AND id = $2 AND `+ownCat, owner, m.ID, nullID(m.CatID), m.Day, sealed)
}

// setCategory cambia la categoría de varios movimientos (al aplicar una
// regla a lo ya apuntado).
func (s store) setCategory(ctx context.Context, owner string, ids []int64, cat int64) error {
	if len(ids) == 0 {
		return nil
	}
	_, err := s.db.Exec(ctx, `UPDATE movements SET category_id = $3 WHERE owner = $1 AND id = ANY($2) AND `+ownCat, owner, ids, nullID(cat))
	return err
}

func (s store) deleteMovement(ctx context.Context, owner string, id int64) error {
	return s.one(ctx, `DELETE FROM movements WHERE owner = $1 AND id = $2`, owner, id)
}

// ---- Suscripciones ----

// period es cada cuánto se cobra algo: cuántos meses (o días, la semanal) van de un
// cobro a otro.
type period struct {
	Key, Label   string
	Months, Days int
}

var periods = []period{
	{"semanal", "Semanal", 0, 7}, {"mensual", "Mensual", 1, 0}, {"bimestral", "Cada 2 meses", 2, 0},
	{"trimestral", "Trimestral", 3, 0}, {"semestral", "Semestral", 6, 0}, {"anual", "Anual", 12, 0},
}

func periodOf(k string) (p period, ok bool) {
	for _, p := range periods {
		if p.Key == k {
			return p, true
		}
	}
	return p, false
}

type subData struct {
	Name     string    `json:"nombre"`
	Cents    int64     `json:"-"` // de cada cobro (dinero.go)
	Period   string    `json:"periodicidad"`
	Next     time.Time `json:"proximo"`       // próximo cobro
	Anchor   int       `json:"dia,omitempty"` // día del mes en que cobra (si el mes no lo tiene, el último)
	Notice   int       `json:"aviso"`         // días de antelación del aviso; -1, sin aviso
	Account  string    `json:"cuenta,omitempty"`
	Note     string    `json:"nota,omitempty"`
	Notified time.Time `json:"avisado,omitzero"` // el cobro del que ya se avisó
}

type subscription struct {
	ID    int64
	UID   string
	Rev   int64
	CatID int64
	subData
}

// Monthly es lo que cuesta al mes, de media, en céntimos y partes de céntimo.
func (x subData) Monthly() float64 {
	p, ok := periodOf(x.Period)
	switch {
	case !ok:
		return 0
	case p.Days > 0:
		return float64(x.Cents) * 365.25 / 12 / float64(p.Days)
	}
	return float64(x.Cents) / float64(p.Months)
}

// after es el cobro siguiente a d.
func (x subData) after(d time.Time) time.Time {
	p, ok := periodOf(x.Period)
	switch {
	case !ok:
		return d.AddDate(0, 1, 0)
	case p.Days > 0:
		return d.AddDate(0, 0, p.Days)
	}
	return fmtes.AddMonths(d, p.Months, x.Anchor)
}

const subCols = `id, uid::text, rev, category_id, sealed`

func (s store) scanSubs(rows pgx.Rows) ([]subscription, error) {
	list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (subscription, error) {
		var x subscription
		var cat *int64
		var sealed []byte
		if err := r.Scan(&x.ID, &x.UID, &x.Rev, &cat, &sealed); err != nil {
			return x, err
		}
		if cat != nil {
			x.CatID = *cat
		}
		return x, s.box.OpenJSON(sealSub, sealed, &x.subData)
	})
	sort.SliceStable(list, func(i, j int) bool {
		if !list[i].Next.Equal(list[j].Next) {
			return list[i].Next.Before(list[j].Next)
		}
		return textx.Fold(list[i].Name) < textx.Fold(list[j].Name)
	})
	return list, err
}

// subscriptions son las de una persona, por fecha del próximo cobro.
func (s store) subscriptions(ctx context.Context, owner string) ([]subscription, error) {
	rows, _ := s.db.Query(ctx, `SELECT `+subCols+` FROM subscriptions WHERE owner = $1`, owner)
	return s.scanSubs(rows)
}

func (s store) subscription(ctx context.Context, owner string, id int64) (subscription, error) {
	rows, _ := s.db.Query(ctx, `SELECT `+subCols+` FROM subscriptions WHERE owner = $1 AND id = $2`, owner, id)
	list, err := s.scanSubs(rows)
	if err != nil {
		return subscription{}, err
	}
	if len(list) == 0 {
		return subscription{}, app.ErrNotFound
	}
	return list[0], nil
}

func (s store) addSub(ctx context.Context, owner string, x subscription) (int64, error) {
	sealed, err := s.box.SealJSON(sealSub, x.subData)
	if err != nil {
		return 0, err
	}
	var id int64
	err = pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		if err := room(ctx, tx, "subscriptions", owner, maxSubs, "suscripciones"); err != nil {
			return err
		}
		err := tx.QueryRow(ctx, `INSERT INTO subscriptions (owner, category_id, sealed) SELECT $1::text, $3::bigint, $2::bytea WHERE `+
			ownCat+` RETURNING id`, owner, sealed, nullID(x.CatID)).Scan(&id)
		if errors.Is(err, pgx.ErrNoRows) {
			return app.ErrNotFound
		}
		return err
	})
	return id, err
}

func (s store) updateSub(ctx context.Context, owner string, x subscription) error {
	sealed, err := s.box.SealJSON(sealSub, x.subData)
	if err != nil {
		return err
	}
	return s.one(ctx, `UPDATE subscriptions SET category_id = $3, sealed = $4 WHERE owner = $1 AND id = $2 AND `+ownCat,
		owner, x.ID, nullID(x.CatID), sealed)
}

func (s store) deleteSub(ctx context.Context, owner string, id int64) error {
	return s.one(ctx, `DELETE FROM subscriptions WHERE owner = $1 AND id = $2`, owner, id)
}

// charge registra un cobro: apunta el movimiento y guarda la suscripción con
// el siguiente cobro, todo a la vez.
func (s store) charge(ctx context.Context, owner string, x subscription, m movement) (int64, error) {
	ms, err := s.box.SealJSON(sealMov, m.movData)
	if err != nil {
		return 0, err
	}
	ss, err := s.box.SealJSON(sealSub, x.subData)
	if err != nil {
		return 0, err
	}
	var id int64
	err = pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE subscriptions SET sealed = $3 WHERE owner = $1 AND id = $2`, owner, x.ID, ss)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return app.ErrNotFound
		}
		id, err = insertMov(ctx, tx, owner, m, ms)
		return err
	})
	return id, err
}

// ---- Avisos para Telegram ----

func (s store) addNotice(ctx context.Context, owner, text string, at time.Time) error {
	_, err := s.db.Exec(ctx, `INSERT INTO notices (owner, created_at, sealed) VALUES ($1, $2, $3)`,
		owner, at, s.box.SealString(sealNotice, text))
	return err
}

type notice struct {
	Kind string `json:"tipo"`
	Text string `json:"texto"`
}

// takeNotices entrega los avisos pendientes de una persona (los de más de un
// día ya no se mandan) y los marca como entregados.
func (s store) takeNotices(ctx context.Context, owner string, now time.Time) ([]notice, error) {
	rows, _ := s.db.Query(ctx, `UPDATE notices SET delivered_at = $2
		WHERE owner = $1 AND delivered_at IS NULL AND created_at > $2::timestamptz - interval '1 day'
		RETURNING id, sealed`, owner, now)
	type row struct {
		id   int64
		text string
	}
	list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (row, error) {
		var x row
		var sealed []byte
		if err := r.Scan(&x.id, &sealed); err != nil {
			return x, err
		}
		var err error
		x.text, err = s.box.OpenString(sealNotice, sealed)
		return x, err
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(list, func(i, j int) bool { return list[i].id < list[j].id })
	out := []notice{}
	for _, x := range list {
		out = append(out, notice{Kind: "gastos", Text: x.text})
	}
	return out, nil
}

// purgeNotices borra los avisos de más de 7 días.
func (s store) purgeNotices(ctx context.Context, now time.Time) error {
	_, err := s.db.Exec(ctx, `DELETE FROM notices WHERE created_at < $1`, now.Add(-keepNotice))
	return err
}

// purgeMovements borra los movimientos de una persona de hace más de 5 años.
func (s store) purgeMovements(ctx context.Context, owner string, now time.Time) (int64, error) {
	tag, err := s.db.Exec(ctx, `DELETE FROM movements WHERE owner = $1 AND day < $2`, owner, fmtes.MonthOf(fmtes.Day(now)).AddDate(-keepYears, 0, 0))
	return tag.RowsAffected(), err
}
