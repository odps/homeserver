package entreno

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"homeserver/platform/app"

	"github.com/jackc/pgx/v5"
)

// Planes: varias semanas con sus fases. Un plan es nombre, comienzo y orden; sus sesiones son
// rutinas con Plan puesto, y cada ejercicio lleva un objetivo por tramo de semanas (goal). Con
// un plan en marcha, lo que toca sale de sus sesiones; las demás rutinas siguen ahí, sin tocar.

const (
	sealPlan = "entreno/plans"
	sealPain = "entreno/pains"

	maxPlanWeeks    = 52
	maxPlanSessions = 14
	maxGoals        = 12 // tramos por ejercicio

	orderSequence = "secuencia" // toca la siguiente pendiente
	orderDays     = "dias"      // manda el día de la semana
)

// plan es un plan de la persona.
type plan struct {
	UID    string      `json:"-"`
	Active bool        `json:"-"`
	ID     string      `json:"id,omitempty"` // el del fichero: importarlo otra vez lo cambia, no lo repite
	Name   string      `json:"nombre"`
	From   string      `json:"desde"` // AAAA-MM-DD, el primer día de la semana 1
	Weeks  int         `json:"semanas"`
	Order  string      `json:"orden"`
	Phases []planPhase `json:"fases,omitempty"`

	sessions []routine // las suyas, enteras, si se está siguiendo (service.program)
}

// planPhase son unas semanas seguidas, las dos incluidas.
type planPhase struct {
	Name  string `json:"nombre"`
	Weeks [2]int `json:"semanas"`
}

// goal es lo que se busca en un ejercicio de la semana Weeks[0] a la Weeks[1].
type goal struct {
	Weeks   [2]int   `json:"semanas"`
	Sets    int      `json:"series"`
	Min     int      `json:"min"`
	Max     int      `json:"max"`
	Kg      *float64 `json:"kg,omitempty"`        // nil: la decide la progresión
	RIR     *int     `json:"rir,omitempty"`       // nil: no se busca ninguno
	LoadPct int      `json:"carga_pct,omitempty"` // % de la última carga de trabajo (descargas)
}

// week es la semana del plan en un día: 1 la primera; 0 o menos, aún no ha empezado; más de
// Weeks, se ha acabado.
func (p plan) week(day time.Time) int {
	from, err := time.ParseInLocation("2006-01-02", p.From, madrid)
	if err != nil {
		return 0
	}
	days := int(dayOf(day).Sub(from).Hours()/24 + .5) // con el cambio de hora no son 24 justas
	if dayOf(day).Before(from) {
		return 0
	}
	return days/7 + 1
}

// phase es el nombre de la fase de una semana, o vacío.
func (p plan) phase(week int) string {
	for _, f := range p.Phases {
		if week >= f.Weeks[0] && week <= f.Weeks[1] {
			return f.Name
		}
	}
	return ""
}

// goalAt es el objetivo de una semana; nil, esa semana no toca.
func (it routineItem) goalAt(week int) *goal {
	for i := range it.Goals {
		if g := &it.Goals[i]; week >= g.Weeks[0] && week <= g.Weeks[1] {
			return g
		}
	}
	return nil
}

func badWeeks(w [2]int, weeks int) bool { return w[0] < 1 || w[1] < w[0] || w[1] > weeks }

// check valida un plan. Lo que escribe la persona o viene en un fichero sale de aquí limpio.
func (p *plan) check() error {
	p.Name, p.ID = strings.TrimSpace(p.Name), strings.TrimSpace(p.ID)
	switch {
	case p.Name == "" || utf8.RuneCountInString(p.Name) > 80:
		return app.Bad("el plan necesita un nombre, de 80 letras como mucho")
	case len(p.ID) > 80:
		return app.Bad("el identificador del plan es demasiado largo")
	case p.Weeks < 1 || p.Weeks > maxPlanWeeks:
		return app.Bad(fmt.Sprintf("un plan va de 1 a %d semanas", maxPlanWeeks))
	case p.Order != orderSequence && p.Order != orderDays:
		return app.Bad("el orden del plan es «secuencia» o «dias»")
	case len(p.Phases) > maxPlanWeeks:
		return app.Bad("el plan tiene demasiadas fases")
	}
	if t, err := time.Parse("2006-01-02", p.From); err != nil || t.Year() < 2000 || t.Year() > 2100 {
		return app.Bad("el comienzo del plan va como AAAA-MM-DD")
	}
	for i := range p.Phases {
		f := &p.Phases[i]
		if f.Name = strings.TrimSpace(f.Name); f.Name == "" || utf8.RuneCountInString(f.Name) > 60 || badWeeks(f.Weeks, p.Weeks) {
			return app.Bad(fmt.Sprintf("la fase %d no tiene nombre o sus semanas no caben en el plan", i+1))
		}
	}
	return nil
}

// checkGoals valida los tramos de un ejercicio y los deja en orden; dos no pueden pisarse.
func (it *routineItem) checkGoals() error {
	if len(it.Goals) > maxGoals {
		return app.Bad("un ejercicio tiene demasiados tramos")
	}
	slices.SortFunc(it.Goals, func(a, b goal) int { return a.Weeks[0] - b.Weeks[0] })
	last := 0
	for i := range it.Goals {
		g := &it.Goals[i]
		if badWeeks(g.Weeks, maxPlanWeeks) || g.Weeks[0] <= last {
			return app.Bad("las semanas de un ejercicio se pisan o están al revés")
		}
		last = g.Weeks[1]
		if g.Sets < 1 || g.Sets > 10 || g.Min < 1 || g.Max < g.Min || g.Max > 600 ||
			g.Kg != nil && (*g.Kg < 0 || *g.Kg > 1000) || g.RIR != nil && (*g.RIR < 0 || *g.RIR > 5) || g.LoadPct != 0 && (g.LoadPct < 30 || g.LoadPct > 120) {
			return app.Bad("un objetivo tiene series, repeticiones, kilos o RIR que no pueden ser")
		}
	}
	return nil
}

// plans son los de la persona, el último primero.
func (s store) plans(ctx context.Context, owner string) ([]plan, error) {
	rows, _ := s.db.Query(ctx, `SELECT uid::text, active, sealed FROM plans WHERE owner = $1 ORDER BY created_at DESC, uid DESC`, owner)
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (plan, error) {
		var p plan
		var uid string
		var active bool
		var sealed []byte
		if err := row.Scan(&uid, &active, &sealed); err != nil {
			return p, err
		}
		err := s.box.OpenJSON(sealPlan, sealed, &p)
		p.UID, p.Active = uid, active
		return p, err
	})
}

// activePlan es el que se sigue, o nil.
func (s store) activePlan(ctx context.Context, owner string) (*plan, error) {
	list, err := s.plans(ctx, owner)
	for i := range list {
		if list[i].Active {
			return &list[i], err
		}
	}
	return nil, err
}

// locked es change con el propio store dentro: lo que se lee ya no cambia hasta guardar.
func (s store) locked(ctx context.Context, owner string, do func(st store) error) error {
	return s.change(ctx, owner, func(tx pgx.Tx) error {
		st := s
		st.db, st.write = tx, nil
		return do(st)
	})
}

// savePlan guarda un plan y sus sesiones, y lo pone en marcha; el que hubiera se para. Con UID
// cambia ese: sus rutinas se emparejan por Slot y conservan lo que es de la persona y no del
// plan (calentamiento, hora, duración y si va a la agenda); las que ya no vienen se quitan. Lo
// entrenado no se toca nunca. Todo o nada.
func (s store) savePlan(ctx context.Context, owner string, p plan, sessions []routine) (uid string, err error) {
	err = s.locked(ctx, owner, func(st store) error {
		uid, err = st.putPlan(ctx, owner, p, sessions)
		return err
	})
	return uid, err
}

// putPlan es savePlan ya dentro de su transacción.
func (s store) putPlan(ctx context.Context, owner string, p plan, sessions []routine) (string, error) {
	if err := p.check(); err != nil {
		return "", err
	}
	if len(sessions) == 0 || len(sessions) > maxPlanSessions {
		return "", app.Bad(fmt.Sprintf("un plan lleva de 1 a %d sesiones", maxPlanSessions))
	}
	custom, err := s.customNames(ctx, owner)
	if err != nil {
		return "", err
	}
	old, err := s.routines(ctx, owner)
	if err != nil {
		return "", err
	}
	byslot, slots := map[string]routine{}, map[string]bool{}
	for _, r := range old {
		if p.UID != "" && r.Plan == p.UID {
			byslot[r.Slot] = r
		}
	}
	stays := map[int64]bool{}
	sessions = slices.Clone(sessions)
	for i := range sessions {
		r := &sessions[i]
		if r.Slot == "" || slots[r.Slot] {
			return "", app.Bad("dos sesiones del plan tienen el mismo identificador, o a una le falta")
		}
		slots[r.Slot] = true
		r.ID, r.Hour, r.Minutes, r.NoAgenda = 0, "", 0, false
		if was, ok := byslot[r.Slot]; ok {
			r.ID, r.Hour, r.Minutes, r.NoAgenda = was.ID, was.Hour, was.Minutes, was.NoAgenda
			stays[was.ID] = true
			if r.Warmup == nil {
				r.Warmup = was.Warmup
			}
		}
		if err := r.check(); err != nil {
			return "", err
		}
		for _, it := range r.Items {
			if _, ok := lookup(it.Key); !ok && custom[it.Key] == "" {
				return "", app.Bad(fmt.Sprintf("ejercicio desconocido: %s", it.Key))
			}
			if n := len(it.Goals); n > 0 && it.Goals[n-1].Weeks[1] > p.Weeks {
				return "", app.Bad("un ejercicio tiene semanas que no están en el plan")
			}
		}
	}
	sealed, err := s.box.SealJSON(sealPlan, p)
	if err != nil {
		return "", err
	}
	uid := p.UID
	if _, err := s.db.Exec(ctx, `UPDATE plans SET active = false, updated_at = now() WHERE owner = $1 AND active AND uid::text <> $2`, owner, uid); err != nil {
		return "", err
	}
	if uid == "" {
		if err := s.db.QueryRow(ctx, `INSERT INTO plans (owner, sealed) VALUES ($1, $2) RETURNING uid::text`, owner, sealed).Scan(&uid); err != nil {
			return "", err
		}
	} else if tag, err := s.db.Exec(ctx, `UPDATE plans SET active = true, sealed = $3, updated_at = now() WHERE owner = $1 AND uid::text = $2`, owner, uid, sealed); err != nil {
		return "", err
	} else if tag.RowsAffected() == 0 {
		return "", errNotFound
	}
	for _, r := range old {
		if r.Plan == uid && !stays[r.ID] { // también una que se repitiera
			if _, err := s.db.Exec(ctx, `DELETE FROM routines WHERE owner = $1 AND id = $2`, owner, r.ID); err != nil {
				return "", err
			}
		}
	}
	for i, r := range sessions {
		r.Plan = uid
		sealed, err := s.box.SealJSON(sealRoutine, r)
		if err != nil {
			return "", err
		}
		if r.ID != 0 {
			_, err = s.db.Exec(ctx, `UPDATE routines SET sealed = $3, position = $4, updated_at = now() WHERE owner = $1 AND id = $2`, owner, r.ID, sealed, i)
		} else {
			_, err = s.db.Exec(ctx, `INSERT INTO routines (owner, position, sealed) VALUES ($1, $2, $3)`, owner, i, sealed)
		}
		if err != nil {
			return "", err
		}
	}
	return uid, nil
}

// setPlanActive sigue un plan (y para el que hubiera) o lo deja.
func (s store) setPlanActive(ctx context.Context, owner, uid string, active bool) error {
	return s.change(ctx, owner, func(tx pgx.Tx) error {
		if active {
			if _, err := tx.Exec(ctx, `UPDATE plans SET active = false, updated_at = now() WHERE owner = $1 AND active`, owner); err != nil {
				return err
			}
		}
		tag, err := tx.Exec(ctx, `UPDATE plans SET active = $3, updated_at = now() WHERE owner = $1 AND uid::text = $2`, owner, uid, active)
		if err == nil && tag.RowsAffected() == 0 {
			return errNotFound
		}
		return err
	})
}

// deletePlan borra un plan con sus rutinas. Lo entrenado se queda.
func (s store) deletePlan(ctx context.Context, owner, uid string) error {
	return s.locked(ctx, owner, func(s store) error {
		list, err := s.routines(ctx, owner)
		if err != nil {
			return err
		}
		tag, err := s.db.Exec(ctx, `DELETE FROM plans WHERE owner = $1 AND uid::text = $2`, owner, uid)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return errNotFound
		}
		for _, r := range list {
			if r.Plan == uid {
				if _, err := s.db.Exec(ctx, `DELETE FROM routines WHERE owner = $1 AND id = $2`, owner, r.ID); err != nil {
					return err
				}
			}
		}
		return nil
	})
}
