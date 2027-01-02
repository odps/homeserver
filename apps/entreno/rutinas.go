package entreno

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"homeserver/platform/app"
	"homeserver/platform/textx"

	"github.com/jackc/pgx/v5"
)

// Rutinas: los días fijos de la persona (empuje, tirón, pierna…). Cada
// ejercicio lleva sus series, el rango de repeticiones (o de segundos o
// metros), el RIR objetivo y el descanso. Se pueden crear a mano o a partir
// del historial (detectRoutines).

const sealRoutine = "entreno/routines"

// routineItem es un ejercicio de una rutina.
type routineItem struct {
	Key     string `json:"key"`
	Sets    int    `json:"sets"`
	Min     int    `json:"min"`  // repeticiones (o segundos, o metros) mínimas del rango
	Max     int    `json:"max"`  // y máximas: al llegar arriba con el RIR objetivo, se sube carga
	RIR     int    `json:"rir"`  // RIR objetivo
	RestSec int    `json:"rest"` // descanso entre series
	Note    string `json:"note,omitempty"`

	// De un plan (planes.go). Con Goals, mandan ellos sobre lo de arriba en su semana.
	Goals    []goal `json:"objetivos,omitempty"`
	NoRIR    bool   `json:"sin_rir,omitempty"`   // no se busca ningún RIR
	EachSide bool   `json:"cada_lado,omitempty"` // las repeticiones son de cada lado
	Group    string `json:"pareja,omitempty"`    // los que comparten valor se hacen alternando
	Hand     string `json:"carga,omitempty"`     // qué dice el fichero que son los kg; solo para volver a sacarlo

	goal *goal  // el de la semana, si se está siguiendo (routine.on)
	kind string // cómo se mide, si es uno propio (store.routines)
}

// routine es una rutina.
type routine struct {
	ID       int64         `json:"id"`
	UID      string        `json:"-"` // el de las operaciones, que vale fuera de esta base
	Name     string        `json:"nombre"`
	Days     []int         `json:"dias,omitempty"`       // días de la semana (0 domingo … 6 sábado)
	Hour     string        `json:"hora,omitempty"`       // HH:MM para la agenda; vacío: todo el día
	Minutes  int           `json:"minutos,omitempty"`    // duración, si hay hora
	NoAgenda bool          `json:"sin_agenda,omitempty"` // no ponerla en el calendario
	Items    []routineItem `json:"ejercicios"`
	Warmup   *[]warmLine   `json:"calentamiento,omitempty"` // nil, automático; vacío, ninguno
	Position int           `json:"-"`

	Plan     string     `json:"plan,omitempty"`      // uid del suyo (planes.go)
	Slot     string     `json:"sesion,omitempty"`    // cuál es dentro de él
	Optional bool       `json:"opcional,omitempty"`  // no retrasa a las demás si no se hace
	Mobility []warmLine `json:"movilidad,omitempty"` // al acabar
	Left     bool       `json:"fuera,omitempty"`     // ya no está en el plan: sigue solo en las semanas que le quedaban

	turn *turn // en qué semana se está viendo (routine.on)
}

// gone dice si, vista en su semana (routine.on), ya no está: la quitó una revisión del plan. Solo
// cuenta para saber qué tocaba antes.
func (r routine) gone() bool { return r.Left && len(r.Items) == 0 }

const errRoutine = app.Bad("la rutina necesita un nombre y al menos un ejercicio")

// check valida y corrige lo que viene de un formulario o del asistente.
func (r *routine) check() error {
	var err error
	r.Name = strings.TrimSpace(r.Name)
	if r.Name == "" || len(r.Items) == 0 || len(r.Items) > 20 {
		return errRoutine
	}
	if len([]rune(r.Name)) > 60 {
		return app.Bad("el nombre de la rutina es demasiado largo")
	}
	days := r.Days[:0]
	for _, d := range r.Days {
		if d >= 0 && d <= 6 && !containsInt(days, d) {
			days = append(days, d)
		}
	}
	sort.Ints(days)
	r.Days = days
	r.Hour = strings.TrimSpace(r.Hour)
	if r.Hour == "" {
		r.Minutes = 0
	} else {
		t, err := time.Parse("15:04", r.Hour)
		if err != nil {
			return app.Bad("la hora va en formato HH:MM")
		}
		r.Hour = t.Format("15:04")
		if r.Minutes == 0 {
			r.Minutes = 75
		}
		if r.Minutes < 15 || r.Minutes > 300 {
			return app.Bad("la duración va de 15 a 300 minutos")
		}
	}
	for i := range r.Items {
		it := &r.Items[i]
		if _, ok := lookup(it.Key); !ok && !strings.HasPrefix(it.Key, "u") {
			return app.Bad(fmt.Sprintf("ejercicio desconocido: %s", it.Key))
		}
		it.Sets = clamp(it.Sets, 1, 10)
		it.Min = clamp(it.Min, 1, 600)
		it.Max = clamp(it.Max, it.Min, 600)
		it.RIR = clamp(it.RIR, 0, 5)
		if it.RestSec == 0 {
			it.RestSec = 90
		}
		it.RestSec = clamp(it.RestSec, 15, 600)
		it.Note, it.Group = strings.TrimSpace(it.Note), textx.Line(it.Group, 20)
		if err := it.checkGoals(); err != nil {
			return err
		}
	}
	if r.Mobility, err = checkLines(r.Mobility, "La movilidad"); err != nil {
		return err
	}
	return r.checkWarmup()
}

func clamp(v, lo, hi int) int { return max(lo, min(v, hi)) }

func containsInt(l []int, v int) bool {
	for _, x := range l {
		if x == v {
			return true
		}
	}
	return false
}

// routineOwners son quienes tienen rutinas, o las han borrado hace poco: la Agenda también tiene
// que saber que ya no hay ninguna.
func (s store) routineOwners(ctx context.Context) ([]string, error) {
	rows, _ := s.db.Query(ctx, `SELECT owner FROM routines UNION SELECT owner FROM changes WHERE entity = 'routine' ORDER BY 1`)
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

func (s store) routines(ctx context.Context, owner string) ([]routine, error) {
	rows, _ := s.db.Query(ctx, `SELECT id, uid::text, position, sealed FROM routines WHERE owner = $1 ORDER BY position, id`, owner)
	list, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (routine, error) {
		var r routine
		var id int64
		var uid string
		var pos int
		var sealed []byte
		if err := row.Scan(&id, &uid, &pos, &sealed); err != nil {
			return r, err
		}
		err := s.box.OpenJSON(sealRoutine, sealed, &r)
		r.ID, r.UID, r.Position = id, uid, pos
		return r, err
	})
	if err != nil {
		return nil, err
	}
	var custom map[string]customData // solo se leen si hay alguno propio
	for _, r := range list {
		for i, it := range r.Items {
			if _, ok := lookup(it.Key); ok {
				continue
			}
			if custom == nil {
				if custom, err = s.customs(ctx, owner); err != nil {
					return nil, err
				}
			}
			r.Items[i].kind = custom[it.Key].Kind
		}
	}
	return list, nil
}

func (s store) routine(ctx context.Context, owner string, id int64) (routine, error) {
	list, err := s.routines(ctx, owner)
	if err != nil {
		return routine{}, err
	}
	for _, r := range list {
		if r.ID == id {
			return r, nil
		}
	}
	return routine{}, errNotFound
}

// saveRoutine crea (ID 0) o cambia una rutina.
func (s store) saveRoutine(ctx context.Context, owner string, r routine) (int64, error) {
	if err := r.check(); err != nil {
		return 0, err
	}
	custom, err := s.customNames(ctx, owner)
	if err != nil {
		return 0, err
	}
	for _, it := range r.Items {
		if _, ok := lookup(it.Key); !ok && custom[it.Key] == "" {
			return 0, app.Bad(fmt.Sprintf("ejercicio desconocido: %s", it.Key))
		}
	}
	sealed, err := s.box.SealJSON(sealRoutine, r)
	if err != nil {
		return 0, err
	}
	if r.ID == 0 {
		var id int64
		err := s.change(ctx, owner, func(tx pgx.Tx) error {
			return tx.QueryRow(ctx, `INSERT INTO routines (owner, position, sealed)
				VALUES ($1, (SELECT coalesce(max(position) + 1, 0) FROM routines WHERE owner = $1), $2) RETURNING id`, owner, sealed).Scan(&id)
		})
		return id, err
	}
	if err := s.one(ctx, owner, `UPDATE routines SET sealed = $3, updated_at = now() WHERE owner = $1 AND id = $2`, r.ID, sealed); err != nil {
		return 0, err
	}
	return r.ID, nil
}

func (s store) deleteRoutine(ctx context.Context, owner string, id int64) error {
	return s.one(ctx, owner, `DELETE FROM routines WHERE owner = $1 AND id = $2`, id)
}

// ---- Qué toca hoy ----

// todayRoutine es la rutina de hoy: con un plan en marcha, la sesión que toca; si no, la del día
// de la semana y, si no hay, la siguiente a la última que se hizo (rotación).
func (s *service) todayRoutine(ctx context.Context, owner string, now time.Time) (routine, bool, error) {
	pr, err := s.program(ctx, owner, now)
	if err != nil {
		return routine{}, false, err
	}
	r, _, err := s.today(ctx, owner, pr, now)
	if r == nil {
		return routine{}, false, err
	}
	return *r, true, err
}

// today es todayRoutine con las rutinas ya leídas, y lo que viene si hay un plan. nil, hoy no
// toca nada.
func (s *service) today(ctx context.Context, owner string, pr program, now time.Time) (*routine, due, error) {
	if pr.turn != nil {
		d, err := s.planDue(ctx, owner, pr, now)
		return d.days[0], d, err
	}
	r, ok, err := s.pickToday(ctx, owner, pr.mine, now)
	if !ok {
		return nil, due{}, err
	}
	return &r, due{}, err
}

// pickToday es la de hoy sin plan. No cambia a media sesión: la rotación
// mira hasta la víspera (la serie recién apuntada pasaría a la siguiente), y si lo hecho hoy
// se parece más a otra rutina, la de hoy es esa, que es la que se empezó.
func (s *service) pickToday(ctx context.Context, owner string, list []routine, now time.Time) (routine, bool, error) {
	pick, ok, err := s.pickOn(ctx, owner, list, now, now.AddDate(0, 0, -1))
	if err != nil || !ok {
		return pick, ok, err
	}
	done, err := s.store.sessions(ctx, owner, now, now, 0)
	if err != nil {
		return pick, true, err
	}
	keys := map[string]bool{}
	for _, x := range done {
		for _, e := range x.Exercises {
			keys[e.Key] = len(e.Sets) > 0 || keys[e.Key]
		}
	}
	shared := func(r routine) (n int) {
		for _, it := range r.Items {
			if keys[it.Key] {
				n++
			}
		}
		return n
	}
	most := shared(pick)
	for _, r := range list {
		if n := shared(r); n > most {
			pick, most = r, n
		}
	}
	return pick, true, nil
}

// pickOn es la rutina de un día; la rotación mira las sesiones hasta el día until, incluido.
func (s *service) pickOn(ctx context.Context, owner string, list []routine, now, until time.Time) (routine, bool, error) {
	if len(list) == 0 {
		return routine{}, false, nil
	}
	wd := int(now.In(madrid).Weekday())
	for _, r := range list {
		if containsInt(r.Days, wd) {
			return r, true, nil
		}
	}
	// Rotación: la que más se parece a la última sesión, y la siguiente.
	last, err := s.store.sessions(ctx, owner, time.Time{}, until, 1)
	if err != nil || len(last) == 0 {
		return list[0], true, err
	}
	best, bestScore := -1, 0.0
	for i, r := range list {
		if sc := overlap(r, last[0]); sc > bestScore {
			best, bestScore = i, sc
		}
	}
	if best < 0 || bestScore < 0.5 {
		return list[0], true, nil
	}
	return list[(best+1)%len(list)], true, nil
}

// overlap mide cuánto se parece una sesión a una rutina (0 a 1, Jaccard).
func overlap(r routine, s session) float64 {
	a, b := map[string]bool{}, map[string]bool{}
	for _, it := range r.Items {
		a[it.Key] = true
	}
	for _, e := range s.Exercises {
		b[e.Key] = true
	}
	return jaccard(a, b)
}

func jaccard(a, b map[string]bool) float64 {
	if len(a) == 0 || len(b) == 0 {
		return 0
	}
	inter := 0
	for k := range a {
		if b[k] {
			inter++
		}
	}
	return float64(inter) / float64(len(a)+len(b)-inter)
}

// ---- Detectar rutinas en el historial ----

// detectRoutines busca en las sesiones de los últimos 4 meses los grupos que
// se repiten (los mismos ejercicios al menos 3 veces) y propone una rutina por
// grupo: series y repeticiones las más habituales, el rango hasta +2, el RIR
// más habitual, el día de la semana en que más se hace y el nombre por los
// músculos que trabaja. No guarda nada.
func (s *service) detectRoutines(ctx context.Context, owner string, now time.Time) ([]routine, error) {
	list, err := s.store.sessions(ctx, owner, now.AddDate(0, -4, 0), now, 0)
	if err != nil {
		return nil, err
	}
	type cluster struct {
		keys     map[string]bool
		sessions []session
	}
	var clusters []*cluster
	for _, x := range list {
		keys := map[string]bool{}
		for _, e := range x.Exercises {
			if len(e.Sets) > 0 {
				keys[e.Key] = true
			}
		}
		if len(keys) < 2 {
			continue
		}
		var into *cluster
		bestScore := 0.0
		for _, c := range clusters {
			if sc := jaccard(c.keys, keys); sc >= 0.5 && sc > bestScore {
				into, bestScore = c, sc
			}
		}
		if into == nil {
			into = &cluster{keys: keys}
			clusters = append(clusters, into)
		}
		into.sessions = append(into.sessions, x)
	}
	var out []routine
	for _, c := range clusters {
		if len(c.sessions) < 3 {
			continue
		}
		out = append(out, routineFrom(c.sessions))
	}
	// Dos con el mismo nombre (dos días de pierna): se distinguen por el día.
	names := map[string]int{}
	for _, r := range out {
		names[r.Name]++
	}
	for i := range out {
		if names[out[i].Name] > 1 && len(out[i].Days) > 0 {
			out[i].Name += " · " + weekdays[out[i].Days[0]]
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if len(out[i].Days) == 0 || len(out[j].Days) == 0 {
			return len(out[i].Days) > len(out[j].Days)
		}
		return weekOrder(out[i].Days[0]) < weekOrder(out[j].Days[0])
	})
	return out, nil
}

// weekOrder pone el lunes primero.
func weekOrder(d int) int { return (d + 6) % 7 }

func routineFrom(sessions []session) routine {
	// Ejercicios que salen en al menos la mitad de las sesiones, en su orden
	// habitual.
	count, pos := map[string]int{}, map[string]float64{}
	for _, x := range sessions {
		for i, e := range x.Exercises {
			if countWork(e.Sets) > 0 {
				count[e.Key]++
				pos[e.Key] += float64(i)
			}
		}
	}
	var keys []string
	for k, n := range count {
		if n*2 >= len(sessions) {
			keys = append(keys, k)
		}
	}
	sort.Slice(keys, func(i, j int) bool {
		return pos[keys[i]]/float64(count[keys[i]]) < pos[keys[j]]/float64(count[keys[j]])
	})
	r := routine{}
	days := map[int]int{}
	for _, x := range sessions {
		days[int(x.Day.Weekday())]++
	}
	if d, n := mode(days); n*2 >= len(sessions) {
		r.Days = []int{d}
	}
	muscles := map[string]int{}
	for _, k := range keys {
		var sets, reps, rirs = map[int]int{}, map[int]int{}, map[int]int{}
		for _, x := range sessions {
			for _, e := range x.Exercises {
				n := countWork(e.Sets)
				if e.Key != k || n == 0 {
					continue
				}
				sets[n]++
				for _, st := range e.Sets {
					if st.Type == setRamp {
						continue
					}
					reps[amount(st)]++
					if st.RIR != nil {
						rirs[*st.RIR]++
					}
				}
			}
		}
		it := routineItem{Key: k, RestSec: 90}
		it.Sets, _ = mode(sets)
		it.Min, _ = mode(reps)
		it.Max = it.Min + 2
		if e, ok := lookup(k); ok {
			switch e.Kind {
			case "time":
				it.Max = it.Min + 15
				it.RestSec = 60
			case "distance":
				it.Max = it.Min + 10
			}
			for _, m := range e.Muscles {
				muscles[m]++
			}
			if e.Step >= 2.5 && it.Min <= 6 {
				it.RestSec = 150 // básicos pesados
			}
		}
		// El objetivo es RIR 2 (lo habitual para progresar sin fallar); el
		// apuntado no se copia: si siempre se llega a RIR 0, eso es lo que hay
		// que corregir. Se cambia al editar la rutina.
		it.RIR = 2
		r.Items = append(r.Items, it)
	}
	r.Name = routineName(muscles)
	return r
}

// amount es lo que mide la serie: repeticiones, segundos o metros.
func amount(st setLog) int {
	switch {
	case st.Seconds > 0:
		return st.Seconds
	case st.Meters > 0:
		return int(st.Meters)
	}
	return st.Reps
}

func mode(m map[int]int) (int, int) {
	best, bestN := 0, 0
	for v, n := range m {
		if n > bestN || (n == bestN && v < best) {
			best, bestN = v, n
		}
	}
	return best, bestN
}

// routineName pone nombre por los músculos que más trabaja.
func routineName(muscles map[string]int) string {
	sum := func(groups ...string) int {
		n := 0
		for _, g := range groups {
			n += muscles[g]
		}
		return n
	}
	legs := sum("cuadriceps", "isquios", "gluteo", "gemelo", "aductores", "tibial")
	push := sum("pecho", "hombro", "triceps")
	pull := sum("espalda", "biceps", "trapecio", "antebrazo")
	switch {
	case legs > push+pull:
		if muscles["cuadriceps"] >= muscles["isquios"]+muscles["gluteo"] {
			return "Pierna (cuádriceps)"
		}
		return "Pierna (cadena posterior)"
	case push > 2*pull && push > legs:
		return "Empuje"
	case pull > 2*push && pull > legs:
		return "Tirón"
	case legs > 0:
		return "Cuerpo completo"
	}
	return "Torso"
}
