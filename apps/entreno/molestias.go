package entreno

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"homeserver/platform/app"
	"homeserver/platform/fmtes"

	"github.com/jackc/pgx/v5"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Molestias: qué zona, cuánto (de 0 a 10) y, si se quiere, el lado y una nota. La app no dice
// qué pasa ni qué hacer: si es de 4 o más, la recuerda una semana en los ejercicios que cargan
// esa zona. Cuenta lo último de cada zona: apuntar un 1 quita el recuerdo de un 6.

const (
	painLevel = 4 // desde aquí se recuerda
	painDays  = 7
)

// painZone es una zona. La cargan los ejercicios que trabajan uno de sus músculos, los de Keys
// y los que la nombran («Curl de muñeca», o uno propio: «Flexión de cuello»).
type painZone struct {
	Key, Label string
	In         string // «el aductor», en la frase
	Muscles    []string
	Keys       []string
}

var painZones = []painZone{
	{"cuello", "Cuello", "el cuello", []string{"trapecio"}, nil},
	{"hombro", "Hombro", "el hombro", []string{"hombro", "pecho"}, nil},
	{"codo", "Codo", "el codo", []string{"biceps", "triceps", "antebrazo"}, nil},
	{"muneca", "Muñeca", "la muñeca", []string{"antebrazo", "pecho"}, nil},
	{"espalda alta", "Espalda alta", "la espalda alta", []string{"espalda", "trapecio"}, nil},
	{"lumbar", "Lumbar", "la zona lumbar", []string{"lumbar"}, nil},
	{"cadera", "Cadera", "la cadera", []string{"gluteo", "aductores"}, nil},
	{"aductor", "Aductor", "el aductor", []string{"aductores"}, nil},
	{"rodilla", "Rodilla", "la rodilla", []string{"cuadriceps"}, []string{"lying_leg_curl", "seated_leg_curl", "nordic_curl", "glute_ham_raise"}},
	{"tobillo", "Tobillo", "el tobillo", []string{"gemelo", "tibial"}, nil},
	{Key: "otra", Label: "Otra"},
}

// zoneOf es la zona de una clave o de como la diga la persona («Muñeca», «aductores»).
func zoneOf(s string) (painZone, bool) {
	s = fold(s)
	i := slices.IndexFunc(painZones, func(z painZone) bool { return s == z.Key || s == z.Key+"s" || s == z.Key+"es" })
	if i < 0 {
		return painZone{}, false
	}
	return painZones[i], true
}

// loads dice si un ejercicio carga la zona.
func (z painZone) loads(key, name string) bool {
	if z.In == "" {
		return false
	}
	e, _ := lookup(key)
	if slices.Contains(e.Muscles, "cuerpo entero") || slices.Contains(z.Keys, key) {
		return true
	}
	for _, m := range z.Muscles {
		if slices.Contains(e.Muscles, m) || slices.Contains(e.Secondary, m) {
			return true
		}
	}
	return strings.Contains(fold(name), z.Key)
}

// pain es una molestia apuntada.
type pain struct {
	UID   string    `json:"-"`
	Day   time.Time `json:"-"`
	Zone  string    `json:"zona"`
	Side  string    `json:"lado,omitempty"` // izquierdo, derecho
	Level int       `json:"nivel"`          // 0, nada; 10, lo peor
	Note  string    `json:"nota,omitempty"`
}

// check valida una molestia, venga de la web o de Talia; field es el campo que está mal.
func (p *pain) check() (field string, err error) {
	z, ok := zoneOf(p.Zone)
	p.Zone, p.Side, p.Note = z.Key, fold(p.Side), strings.TrimSpace(p.Note)
	if side := strings.TrimSuffix(p.Side, "a") + "o"; side == "izquierdo" || side == "derecho" { // «izquierda»
		p.Side = side
	}
	switch {
	case !ok:
		var keys []string
		for _, z := range painZones {
			keys = append(keys, strings.ToLower(z.Label))
		}
		return "zona", app.Bad("la zona es una de estas: " + strings.Join(keys, ", "))
	case p.Side != "" && p.Side != "izquierdo" && p.Side != "derecho":
		return "lado", app.Bad("el lado es izquierdo o derecho, o ninguno")
	case p.Level < 0 || p.Level > 10:
		return "nivel", app.Bad("la molestia va de 0 a 10")
	case utf8.RuneCountInString(p.Note) > 300:
		return "nota", app.Bad("la nota pasa de 300 caracteres")
	}
	return "", nil
}

// where es «el aductor izquierdo»; vacío, en otra zona.
func (p pain) where() string {
	z, _ := zoneOf(p.Zone)
	return strings.TrimSpace(z.In + " " + p.sideText())
}

// sideText es el lado con el género de la zona.
func (p pain) sideText() string {
	z, _ := zoneOf(p.Zone)
	if p.Side != "" && strings.HasPrefix(z.In, "la ") {
		return strings.TrimSuffix(p.Side, "o") + "a"
	}
	return p.Side
}

// text es «Apuntaste molestia en el aductor: 5 de 10, el martes.»
func (p pain) text(now time.Time) string {
	day := "el " + fmtes.Weekday(p.Day)
	switch fmtes.DaysBetween(p.Day, fmtes.Day(now)) {
	case 0:
		day = "hoy"
	case 1:
		day = "ayer"
	}
	return fmt.Sprintf("Apuntaste molestia en %s: %d de 10, %s.", p.where(), p.Level, day)
}

// hurting son las que se recuerdan: de los últimos days días, lo último de cada zona (y lado,
// si se dijo) que sea de painLevel o más. list va de la más reciente a la más antigua.
func hurting(list []pain, now time.Time, days int) (out []pain) {
	for i, p := range list {
		newer := slices.ContainsFunc(list[:i], func(q pain) bool {
			return q.Zone == p.Zone && (q.Side == p.Side || q.Side == "" || p.Side == "")
		})
		if !newer && p.Level >= painLevel && fmtes.DaysBetween(p.Day, fmtes.Day(now)) < days {
			out = append(out, p)
		}
	}
	return out
}

// painNote es lo que se recuerda en un ejercicio; vacío, nada. hurt sale de hurting.
func painNote(hurt []pain, key, name string, now time.Time) string {
	var out []string
	for _, p := range hurt {
		if z, _ := zoneOf(p.Zone); z.loads(key, name) {
			out = append(out, p.text(now))
		}
	}
	return strings.Join(out, " ")
}

// recentPains es hurting con lo guardado.
func (s *service) recentPains(ctx context.Context, owner string, now time.Time) ([]pain, error) {
	list, err := s.store.pains(ctx, owner, dayOf(now).AddDate(0, 0, 1-painDays), 0)
	return hurting(list, now, painDays), err
}

// pains son las apuntadas desde un día, de la más reciente a la más antigua (limit 0 = todas).
func (s store) pains(ctx context.Context, owner string, from time.Time, limit int) ([]pain, error) {
	q := `SELECT uid::text, day, sealed FROM pains WHERE owner = $1 AND day >= $2 ORDER BY day DESC, created_at DESC, uid DESC`
	if limit > 0 {
		q += fmt.Sprintf(" LIMIT %d", limit)
	}
	rows, _ := s.db.Query(ctx, q, owner, from.Format("2006-01-02"))
	return pgx.CollectRows(rows, s.openPain)
}

// pain es una de las suyas, o errNotFound.
func (s store) pain(ctx context.Context, owner, uid string) (pain, error) {
	rows, _ := s.db.Query(ctx, `SELECT uid::text, day, sealed FROM pains WHERE owner = $1 AND uid::text = $2`, owner, uid)
	p, err := pgx.CollectExactlyOneRow(rows, s.openPain)
	if errors.Is(err, pgx.ErrNoRows) {
		return p, errNotFound
	}
	return p, err
}

func (s store) openPain(row pgx.CollectableRow) (p pain, err error) {
	var uid string
	var day time.Time
	var sealed []byte
	if err := row.Scan(&uid, &day, &sealed); err != nil {
		return p, err
	}
	err = s.box.OpenJSON(sealPain, sealed, &p)
	p.UID, p.Day = uid, day
	return p, err
}

// addPain apunta una molestia que ya ha pasado por check.
func (s store) addPain(ctx context.Context, owner string, p pain) error {
	sealed, err := s.box.SealJSON(sealPain, p)
	if err != nil {
		return err
	}
	return s.change(ctx, owner, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO pains (owner, day, sealed) VALUES ($1, $2, $3)`, owner, p.Day.Format("2006-01-02"), sealed)
		return err
	})
}

func (s store) deletePain(ctx context.Context, owner, uid string) error {
	return s.change(ctx, owner, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `DELETE FROM pains WHERE owner = $1 AND uid::text = $2`, owner, uid)
		if err == nil && tag.RowsAffected() == 0 {
			return errNotFound
		}
		return err
	})
}

// ---- Talia ----

type painIn struct {
	Zona  string `json:"zona" jsonschema:"cuello, hombro, codo, muñeca, espalda alta, lumbar, cadera, aductor, rodilla, tobillo u otra (y entonces di cuál en la nota)"`
	Lado  string `json:"lado,omitempty" jsonschema:"izquierdo o derecho, si lo dice"`
	Nivel int    `json:"nivel" jsonschema:"de 0 (nada) a 10 (lo peor). Si no lo dice, pregúntaselo: no lo inventes"`
	Nota  string `json:"nota,omitempty" jsonschema:"lo que cuente de ella, en pocas palabras"`
	Fecha string `json:"fecha,omitempty" jsonschema:"AAAA-MM-DD si no es hoy"`
}

type painOut struct {
	Dia   string `json:"dia"`
	Zona  string `json:"zona"`
	Lado  string `json:"lado,omitempty"`
	Nivel int    `json:"nivel"`
}

// addPainTool: solo apunta. Lo apuntado no se le da al modelo, que no lo necesita para nada.
func addPainTool(env *app.Env, svc *service) {
	app.AddTool(env, &mcp.Tool{Name: "entreno_molestia", Description: "Apunta una molestia física que cuente la persona (zona y de 0 a 10), para que el programa se la recuerde al entrenar. Solo apunta: no diagnostiques ni des consejos médicos"},
		func(ctx context.Context, who app.Identity, in painIn) (painOut, error) {
			at, err := svc.doneAt(in.Fecha)
			if err != nil {
				return painOut{}, err
			}
			p := pain{Day: at, Zone: in.Zona, Side: in.Lado, Level: in.Nivel, Note: in.Nota}
			if _, err := p.check(); err != nil {
				return painOut{}, err
			}
			z, _ := zoneOf(p.Zone)
			return painOut{at.Format("2006-01-02"), strings.ToLower(z.Label), p.Side, p.Level}, svc.store.addPain(ctx, who.User, p)
		})
}
