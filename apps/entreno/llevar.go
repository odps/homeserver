package entreno

import (
	"bytes"
	"cmp"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"strconv"
	"strings"
	"time"

	"homeserver/platform/textx"
)

// Llevarse lo de uno en el formato de intercambio (formato.go): el historial, en JSON o en
// CSV, y un plan. Nada de aquí lleva de quién es ni identificadores de la app: las sesiones
// se numeran al salir y un ejercicio propio va por su nombre.

// outExercise es lo común a un ejercicio del plan y a uno hecho.
type outExercise struct {
	Key     *string `json:"clave"` // null: no está en el catálogo
	Name    string  `json:"nombre"`
	Type    string  `json:"tipo"`
	Measure string  `json:"medida,omitempty"`
	Load    string  `json:"carga,omitempty"` // qué dicen los kg; falta si no se sabe
}

var outMeasures = map[string]string{"reps": "repeticiones", "time": "tiempo", "distance": "distancia"}

// outExerciseOf es un ejercicio por su clave. weighted: lleva kilos; perSide: se apuntaron por
// lado aunque el catálogo no lo diga. ok: se conoce.
func outExerciseOf(key string, custom map[string]customData, weighted, perSide bool) (out outExercise, ok bool) {
	e, ok := lookup(key)
	out = outExercise{Key: &e.Key, Name: e.Name, Type: setWork}
	if !ok {
		var c customData
		if c, ok = custom[key]; !ok {
			return outExercise{Type: setWork}, false
		}
		e, out.Key, out.Name = exercise{Kind: c.Kind}, nil, c.Name
	}
	out.Measure = cmp.Or(outMeasures[e.Kind], outMeasures["reps"])
	switch {
	case !weighted && e.Bodyweight:
		out.Load = "sin_carga"
	case e.PerSide || perSide:
		out.Load = "por_mano"
	case !weighted && e.Step == 0:
	case e.Equipment == "barra":
		out.Load = "total_con_barra"
	default:
		out.Load = "total"
	}
	return out, true
}

// ---- Un plan ----

type outPlan struct {
	Format  string `json:"formato"`
	Version int    `json:"version"`
	Type    string `json:"tipo"`
	plan
	Sessions []outSession `json:"sesiones"`
}

type outSession struct {
	ID       string    `json:"id"`
	Name     string    `json:"nombre"`
	Days     []int     `json:"dias,omitempty"`
	Optional bool      `json:"opcional,omitempty"`
	Items    []outItem `json:"ejercicios"`
}

type outItem struct {
	outExercise
	EachSide bool   `json:"cantidad_por_lado,omitempty"`
	Group    string `json:"grupo,omitempty"`
	RestSec  int    `json:"descanso_s,omitempty"`
	Note     string `json:"nota,omitempty"`
	Goals    []goal `json:"objetivos,omitempty"`
}

// exportPlan es un plan con sus sesiones, que se puede volver a importar. Lo que es de la
// persona y no del plan (hora, agenda) no sale; el calentamiento, solo si lo ha escrito ella. Las
// sesiones que ya no son suyas, tampoco.
func exportPlan(p plan, sessions []routine, custom map[string]customData) ([]byte, error) {
	out := outPlan{Format: formatName, Version: formatVersion, Type: formatPlan, plan: p, Sessions: []outSession{}}
	all := [2]int{1, p.Weeks}
	for _, r := range sessions {
		if r.Left {
			continue
		}
		s := outSession{ID: r.Slot, Name: r.Name, Days: r.Days, Optional: r.Optional}
		if r.Warmup != nil {
			for _, l := range *r.Warmup {
				s.Items = append(s.Items, l.item("calentamiento", all))
			}
		}
		for _, it := range joined(r.Items, p.Weeks) {
			goals := it.Goals
			weighted := slices.ContainsFunc(goals, func(g goal) bool { return g.Kg != nil && *g.Kg > 0 })
			e, ok := outExerciseOf(it.Key, custom, weighted, false)
			if !ok {
				return nil, errors.New("el plan tiene un ejercicio que ya no existe")
			}
			if e.Load == "" && slices.ContainsFunc(goals, func(g goal) bool { return g.Kg != nil }) { // cero kilos, dicho
				e.Load = "sin_carga"
			}
			e.Load = cmp.Or(it.Hand, e.Load)
			s.Items = append(s.Items, outItem{e, it.EachSide, it.Group, it.RestSec, it.Note, goals})
		}
		for _, l := range r.Mobility {
			s.Items = append(s.Items, l.item("movilidad", all))
		}
		out.Sessions = append(out.Sessions, s)
	}
	return outJSON(out)
}

// goals son los objetivos de un ejercicio de un plan; si se añadió a mano, uno para todas las semanas.
func (it routineItem) goals(weeks int) []goal {
	if len(it.Goals) > 0 {
		return it.Goals
	}
	g := goal{Weeks: [2]int{1, weeks}, Sets: it.Sets, Min: it.Min, Max: it.Max}
	if !it.NoRIR {
		g.RIR = new(it.RIR)
	}
	return []goal{g}
}

// joined da a cada ejercicio sus objetivos y junta los repetidos, que no se pueden importar: la
// app cuenta lo hecho por ejercicio, y la misma serie valdría para los dos. Se suman las series;
// la carga, el RIR, el descanso y la pareja, los del primero.
func joined(items []routineItem, weeks int) (out []routineItem) {
	for _, it := range items {
		it.Goals = it.goals(weeks)
		n := slices.IndexFunc(out, func(o routineItem) bool { return o.Key == it.Key })
		if n < 0 {
			out = append(out, it)
			continue
		}
		was := &out[n]
		was.EachSide = was.EachSide || it.EachSide
		was.Note = textx.Line(strings.Trim(was.Note+"; "+it.Note, "; "), maxItemNote)
		var goals []goal
		for w := 1; w <= weeks; w++ {
			a, b := was.goalAt(w), it.goalAt(w)
			if a == nil {
				a, b = b, nil
			}
			if a == nil {
				continue
			}
			g := *a
			if b != nil {
				g.Sets, g.Min, g.Max = min(10, a.Sets+b.Sets), min(a.Min, b.Min), max(a.Max, b.Max)
				g.Kg, g.RIR, g.LoadPct = cmp.Or(a.Kg, b.Kg), cmp.Or(a.RIR, b.RIR), cmp.Or(a.LoadPct, b.LoadPct)
			}
			if n := len(goals); n > 0 && goals[n-1].Weeks[1] == w-1 { // lo mismo que la anterior
				if g.Weeks = goals[n-1].Weeks; g == goals[n-1] {
					goals[n-1].Weeks[1] = w
					continue
				}
			}
			g.Weeks = [2]int{w, w}
			goals = append(goals, g)
		}
		was.Goals = goals
	}
	return out
}

var reWarmAmount = lazyRe(`(?i)^(?:(\d+)\s*[x×]\s*)?(\d+)(?:\s*[-–]\s*(\d+))?\s*(s|seg|min|m|veces|reps?|repeticiones)?( por lado)?$`)

// item es un paso de calentamiento o de movilidad. Su cantidad es texto libre: va como objetivo si
// al importarlo queda escrita igual, y si no («5 min»), en la nota.
func (l warmLine) item(kind string, weeks [2]int) outItem {
	it := outItem{outExercise: outExercise{Name: l.Name, Type: kind}}
	m := reWarmAmount().FindStringSubmatch(l.Amount)
	if m == nil {
		it.Note = l.Amount
		return it
	}
	n := func(s string, missing int) int {
		if s == "" {
			return missing
		}
		v, _ := strconv.Atoi(s)
		return v
	}
	g := goal{Weeks: weeks, Sets: n(m[1], 1), Min: n(m[2], 0)}
	g.Max = n(m[3], g.Min)
	unit := "reps"
	switch strings.ToLower(m[4]) {
	case "s", "seg":
		unit = "time"
	case "min":
		unit, g.Min, g.Max = "time", g.Min*60, g.Max*60
	case "m":
		unit = "distance"
	}
	if g.fault() != "" || goalText(g, unit, m[5] != "", false) != l.Amount {
		it.Note = l.Amount
		return it
	}
	it.Measure, it.EachSide, it.Goals = outMeasures[unit], m[5] != "", []goal{g}
	return it
}

// ---- El historial ----

// Lo que se puede elegir. Las notas no son una parte: van, o no, con lo que se elija.
const (
	pickSessions = "sesiones"
	pickCardio   = "cardio"
	pickWeight   = "peso"
	pickMeasures = "medidas"
	pickFood     = "nutricion"
	pickNotes    = "notas"
)

// outHistory es lo hecho entre dos días, del más antiguo al más reciente. Una parte que no se
// ha elegido falta; elegida y sin nada, va vacía.
type outHistory struct {
	Format   string    `json:"formato"`
	Version  int       `json:"version"`
	Type     string    `json:"tipo"`
	From     string    `json:"desde"`
	To       string    `json:"hasta"`
	Sessions []outDay  `json:"sesiones,omitzero"`
	Cardio   []outRun  `json:"cardio,omitzero"`
	Body     []outBody `json:"cuerpo,omitzero"`
	Food     []outMeal `json:"nutricion,omitzero"`
}

type outDay struct {
	ID        string    `json:"id"` // s1, s2…: solo vale dentro del fichero
	Day       string    `json:"dia"`
	Plan      *string   `json:"plan"` // null: la app no apunta con qué plan se hizo
	Notes     []string  `json:"notas,omitempty"`
	Exercises []outDone `json:"ejercicios"`
}

type outDone struct {
	outExercise
	Note string   `json:"nota,omitempty"`
	Sets []outSet `json:"series"`
}

type outSet struct {
	Reps    int     `json:"reps,omitempty"`
	Seconds int     `json:"segundos,omitempty"`
	Meters  float64 `json:"metros,omitempty"`
	Kg      float64 `json:"kg,omitempty"` // falta: sin carga, o no se apuntó
	RIR     *int    `json:"rir,omitempty"`
	Type    string  `json:"tipo,omitempty"` // solo si se dijo
}

type outRun struct {
	Day     string  `json:"dia"`
	Type    string  `json:"tipo"`
	Seconds int     `json:"segundos"`
	Meters  float64 `json:"metros,omitempty"`
	HR      int     `json:"pulso,omitempty"`
	Kcal    int     `json:"kcal,omitempty"`
	RPE     int     `json:"esfuerzo,omitempty"`
	Note    string  `json:"nota,omitempty"`
}

type outBody struct {
	Day      string             `json:"dia"`
	Kg       *float64           `json:"kg,omitempty"`
	Fat      *float64           `json:"grasa_pct,omitempty"`
	Measures map[string]float64 `json:"medidas_cm,omitempty"`
	Note     string             `json:"nota,omitempty"`
}

type outMeal struct {
	Day    string  `json:"dia"`
	Meal   string  `json:"comida"`
	Name   string  `json:"nombre"`
	Amount float64 `json:"cantidad,omitempty"`
	Unit   string  `json:"unidad,omitempty"`
	macros
	Guess bool   `json:"estimado,omitempty"`
	Note  string `json:"nota,omitempty"`
}

func (h *outHistory) empty() bool {
	return len(h.Sessions)+len(h.Cardio)+len(h.Body)+len(h.Food) == 0
}

// takeHistory reúne lo elegido (pick…) entre dos días, los dos incluidos.
func (s store) takeHistory(ctx context.Context, owner string, from, to time.Time, pick map[string]bool) (*outHistory, error) {
	h := &outHistory{Format: formatName, Version: formatVersion, Type: formatHistory, From: isoDay(from), To: isoDay(to)}
	note := func(text string) string {
		if pick[pickNotes] {
			return text
		}
		return ""
	}
	if pick[pickSessions] {
		list, err := s.sessions(ctx, owner, from, to, 0)
		if err != nil {
			return nil, err
		}
		custom, err := s.customs(ctx, owner)
		if err != nil {
			return nil, err
		}
		h.Sessions = []outDay{}
		for _, x := range slices.Backward(list) {
			d := outDay{Day: isoDay(x.Day), Exercises: []outDone{}}
			if pick[pickNotes] {
				d.Notes = x.Notes
			}
			for _, e := range x.Exercises {
				done := outDone{Note: note(e.Note), Sets: []outSet{}}
				weighted := false
				for _, st := range e.Sets {
					weighted = weighted || st.Kg > 0
					done.Sets = append(done.Sets, outSet{st.Reps, st.Seconds, st.Meters, st.Kg, st.RIR, st.Type})
				}
				if len(done.Sets) == 0 && done.Note == "" {
					continue
				}
				var ok bool
				if done.outExercise, ok = outExerciseOf(e.Key, custom, weighted, e.PerSide); !ok {
					done.Name = cmp.Or(e.Name, "Ejercicio") // ya no está en el catálogo
				}
				d.Exercises = append(d.Exercises, done)
			}
			if len(d.Exercises)+len(d.Notes) == 0 {
				continue
			}
			d.ID = "s" + strconv.Itoa(len(h.Sessions)+1)
			h.Sessions = append(h.Sessions, d)
		}
	}
	if pick[pickCardio] {
		list, err := s.cardioList(ctx, owner, from, to, 0)
		if err != nil {
			return nil, err
		}
		h.Cardio = []outRun{}
		for _, c := range slices.Backward(list) {
			h.Cardio = append(h.Cardio, outRun{isoDay(c.Day), c.Type, c.Seconds, c.Meters, c.HR, c.Kcal, c.RPE, note(c.Note)})
		}
	}
	if pick[pickWeight] || pick[pickMeasures] {
		list, err := s.bodyLogs(ctx, owner, from, to)
		if err != nil {
			return nil, err
		}
		h.Body = []outBody{}
		for _, b := range slices.Backward(list) {
			b.Note = note(b.Note)
			if !pick[pickWeight] {
				b.Kg, b.Fat = nil, nil
			}
			if !pick[pickMeasures] {
				b.Measures = nil
			}
			if !b.empty() {
				h.Body = append(h.Body, outBody{isoDay(b.Day), b.Kg, b.Fat, b.Measures, b.Note})
			}
		}
	}
	if pick[pickFood] {
		list, err := s.meals(ctx, owner, from, to)
		if err != nil {
			return nil, err
		}
		h.Food = []outMeal{}
		for _, e := range list {
			h.Food = append(h.Food, outMeal{isoDay(e.Day), e.Meal, e.Name, e.Amount, e.Unit, e.macros, e.Guess, note(e.Note)})
		}
	}
	return h, nil
}

// firstDay es el primer día con algo apuntado; nil, no hay nada.
func (s store) firstDay(ctx context.Context, owner string) (*time.Time, error) {
	var day *time.Time
	err := s.db.QueryRow(ctx, `SELECT min(day) FROM (SELECT day FROM sessions WHERE owner = $1 UNION ALL SELECT day FROM cardio WHERE owner = $1
		UNION ALL SELECT day FROM body_logs WHERE owner = $1 UNION ALL SELECT day FROM food_logs WHERE owner = $1) d`, owner).Scan(&day)
	return day, err
}

func isoDay(t time.Time) string { return t.Format(time.DateOnly) }

// outLines pone en su línea cada sesión, cada ejercicio y cada día. Lo que busca no puede
// estar dentro de un texto: allí las comillas van con barra.
var outLines = strings.NewReplacer(`{"id":`, "\n{\"id\":", `{"clave":`, "\n{\"clave\":", `{"dia":`, "\n{\"dia\":")

// outJSON es v en JSON, corto pero que se puede leer.
func outJSON(v any) ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	err := enc.Encode(v)
	return []byte(outLines.Replace(b.String())), err
}

// csv son las sesiones, una fila por serie: separado por «;» y con coma decimal, como lo abre
// una hoja en español. Lo que solo tiene nota lleva su fila, sin serie.
func (h *outHistory) csv(w io.Writer) error {
	io.WriteString(w, "\ufeff") // para que la hoja lo abra como UTF-8
	cw := csv.NewWriter(w)
	cw.Comma = ';'
	cw.Write([]string{"sesion", "dia", "ejercicio", "clave", "carga", "serie", "tipo", "reps", "segundos", "metros", "kg", "rir", "nota", "notas_sesion"})
	num := func(v float64) string {
		if v == 0 {
			return ""
		}
		return strings.ReplaceAll(strconv.FormatFloat(v, 'f', -1, 64), ".", ",")
	}
	for _, d := range h.Sessions {
		notes := cellText(strings.Join(d.Notes, " · "))
		if len(d.Exercises) == 0 {
			d.Exercises = []outDone{{}}
		}
		for _, e := range d.Exercises {
			key := ""
			if e.Key != nil {
				key = *e.Key
			}
			row := func(n string, st outSet) {
				rir := ""
				if st.RIR != nil {
					rir = strconv.Itoa(*st.RIR)
				}
				cw.Write([]string{d.ID, d.Day, cellText(e.Name), key, e.Load, n, st.Type, num(float64(st.Reps)), num(float64(st.Seconds)), num(st.Meters), num(st.Kg), rir, cellText(e.Note), notes})
			}
			for i, st := range e.Sets {
				row(strconv.Itoa(i+1), st)
			}
			if len(e.Sets) == 0 {
				row("", outSet{})
			}
		}
	}
	cw.Flush()
	return cw.Error()
}

// cellText es un texto que una hoja de cálculo no toma por una fórmula.
func cellText(s string) string {
	if t := strings.TrimSpace(s); t != "" && strings.ContainsRune("=+-@＝＋－＠", []rune(t)[0]) {
		return "'" + s
	}
	return s
}
