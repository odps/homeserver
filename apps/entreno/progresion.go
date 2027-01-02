package entreno

import (
	"context"
	"fmt"
	"math"
	"strings"
	"time"

	"homeserver/platform/app"
)

// Progresión, sin IA: doble progresión con RIR.
//
//   - Si en la última sesión todas las series llegaron arriba del rango con
//     el RIR objetivo (o más), se sube la carga un escalón y se vuelve abajo
//     del rango.
//   - Si no, misma carga y una repetición más por serie, hasta arriba.
//   - Si fue más duro de la cuenta (RIR por debajo del objetivo o series por
//     debajo del rango), se mantiene.
//   - Estancado: tres sesiones seguidas sin mejorar el 1RM estimado (ni las
//     repeticiones) con el RIR ya en el objetivo o por debajo. Se propone una
//     semana de descarga (−10 % y una serie menos) o cambiar de variante.
//   - Con ayuda (dominadas asistidas), al revés: menos kilos es más duro.
//
// En tiempo y distancia se progresa en segundos o metros (+5). Siguiendo un plan, su objetivo de la
// semana manda sobre la carga cuando la dice (turn.progress).

// planItem es un ejercicio de la rutina de hoy, con lo que se propone.
type planItem struct {
	Item      routineItem `json:"-"`
	Key       string      `json:"key"`
	Name      string      `json:"ejercicio"`
	Kind      string      `json:"tipo"` // reps, time, distance
	Last      *done       `json:"-"`
	LastText  string      `json:"ultima_vez,omitempty"`
	Target    setLog      `json:"-"`
	Sets      int         `json:"series"`
	Goal      string      `json:"objetivo"` // «4×6 · 20 kg · RIR 2»
	Advice    string      `json:"consejo"`  // por qué
	Stalled   bool        `json:"estancado,omitempty"`
	DoneToday []setLog    `json:"-"`
	RestSec   int         `json:"descanso_s"`
	Ramp      []rampSet   `json:"aproximacion,omitempty" jsonschema:"series suaves antes de la primera; no cuentan"` // lo pone routine.warmup
	Group     string      `json:"pareja,omitempty" jsonschema:"los que tienen el mismo valor se hacen alternando, una serie de cada uno"`
}

// plan prepara la rutina para hoy: por ejercicio, lo de la última vez, lo
// propuesto y lo ya hecho hoy. Son siempre las mismas consultas, y solo se
// descifra lo que se usa: con el historial creciendo, el inicio no se frena.
func (s *service) plan(ctx context.Context, owner string, r routine, now time.Time) ([]planItem, error) {
	custom, err := s.store.customNames(ctx, owner)
	if err != nil {
		return nil, err
	}
	today := dayOf(now)
	list, err := s.store.sessions(ctx, owner, today, today, 1)
	if err != nil {
		return nil, err
	}
	keys := make([]string, len(r.Items))
	for i, it := range r.Items {
		keys[i] = it.Key
	}
	times, from := pastTimes, today
	var others []string
	if r.turn != nil {
		times *= 2 // las de una descarga no cuentan
		from = r.turn.start(1)
		if others, err = s.otherDays(ctx, owner, r, today); err != nil {
			return nil, err
		}
	}
	pasts, err := s.store.pastFor(ctx, owner, keys, from, today, others, times)
	if err != nil {
		return nil, err
	}
	var out []planItem
	for _, it := range r.Items {
		p := planItem{Item: it, Key: it.Key, Name: exerciseName(it.Key, "", custom), Kind: "reps", Sets: it.Sets, RestSec: it.RestSec, Group: it.Group}
		e, ok := lookup(it.Key)
		if ok {
			p.Kind = e.Kind
		} else if it.kind != "" {
			p.Kind, e.Kind = it.kind, it.kind
		}
		past := pasts[it.Key]
		for _, x := range list { // la de hoy, si la hay
			for _, e := range x.Exercises {
				if e.Key == it.Key {
					e.nameSets()
					p.DoneToday = append(p.DoneToday, e.Sets...)
				}
			}
		}
		if it.goal != nil {
			p.Target, p.Advice, p.Stalled = r.turn.progress(it, e, past)
		} else {
			p.Target, p.Advice, p.Stalled = progress(it, e, past[:min(len(past), pastTimes)])
		}
		if len(past) > 0 {
			p.Last = &past[0]
			p.LastText = past[0].Day.Format("2006-01-02") + ": " + summarize(past[0].Entry)
		}
		if p.Stalled {
			// Descarga: una serie menos.
			p.Sets = max(1, it.Sets-1)
		}
		p.Goal = setText(p.Sets, p.Target, e.PerSide)
		if it.EachSide {
			sets, rest, more := strings.Cut(p.Goal, " · ")
			if p.Goal = sets + " por lado"; more {
				p.Goal += " · " + rest
			}
		}
		out = append(out, p)
	}
	return out, nil
}

// working son las series de trabajo de una vez: las de la carga más alta
// (las de calentamiento o las bajadas no cuentan para decidir).
func working(e exerciseLog) []setLog {
	top := topKg(e)
	var out []setLog
	for _, st := range e.Sets {
		if st.Kg == top && st.Type != setRamp {
			out = append(out, st)
		}
	}
	return out
}

// progress decide la propuesta de hoy a partir de las últimas veces (de la
// más reciente a la más antigua).
func progress(it routineItem, e exercise, past []done) (setLog, string, bool) {
	return advance(it, e, past, past)
}

// target es una serie con esa cantidad y el RIR que se busca, aún sin carga.
func (it routineItem) target(e exercise, amount int) setLog {
	st := setLog{}
	if !it.NoRIR {
		st.RIR = new(it.RIR)
	}
	switch e.Kind {
	case "time":
		st.Seconds = amount
	case "distance":
		st.Meters = float64(amount)
	default:
		st.Reps = amount
	}
	return st
}

// reserve es « dejando 2 en reserva», si se busca algún RIR.
func (it routineItem) reserve() string {
	if it.NoRIR {
		return ""
	}
	return fmt.Sprintf(" dejando %d en reserva", it.RIR)
}

// progress es la propuesta con el objetivo de la semana. Con carga en el plan, la primera vez en
// esa sesión es justo esa, aunque antes levantara más: es una vuelta. Al cambiar de tramo, la mayor entre la
// del plan y la que toque (con ayuda, la menor). En una descarga, un tanto por ciento de la última
// (con ayuda, la misma), y lo hecho en ella no cuenta después.
func (t turn) progress(it routineItem, e exercise, past []done) (setLog, string, bool) {
	g := it.goal
	var before, within []done // antes del plan y en él, sin descargas
	for _, d := range past {
		if len(working(d.Entry)) == 0 {
			continue
		}
		if d.Day.Before(t.start(1)) {
			before = append(before, d)
			continue
		}
		week := t.plan.week(d.Day)
		was := it.goalAt(week)
		if was != nil && was.LoadPct == 0 || was == nil && !t.eased(it.Key, week) { // pudo ser en otra sesión
			within = append(within, d)
		}
	}
	hist := within
	if len(hist) == 0 {
		hist = before
	}
	target := it.target(e, it.Min)
	if g.Kg != nil {
		target.Kg = *g.Kg
	}
	switch {
	case g.LoadPct > 0:
		msg := "Esta semana, suave: no llegues cerca del límite."
		if len(hist) > 0 {
			if kg := working(hist[0].Entry)[0].Kg; kg > 0 && e.Assisted { // con menos ayuda sería más duro
				target.Kg = kg
				msg = fmt.Sprintf("Esta semana, suave: con la misma ayuda que la última vez (%s). Hoy no se baja.", loadText(kg))
			} else if kg > 0 {
				target.Kg = share(kg, g.LoadPct, e)
				msg = fmt.Sprintf("Esta semana, el %d %% de lo último (%s). Hoy no se sube.", g.LoadPct, loadText(kg))
			}
		}
		return target, msg, false
	case g.Kg != nil && (len(within) == 0 || within[0].other):
		return target, "El plan empieza " + withLoad(*g.Kg) + ": busca " + rangeText(it, e) + it.reserve() + ".", false
	}
	same := 0 // veces en este tramo, que son las primeras
	for same < len(within) && !within[same].Day.Before(t.start(g.Weeks[0])) {
		same++
	}
	hist = hist[:min(len(hist), pastTimes)]
	next, advice, stuck := advance(it, e, hist, within[:min(same, len(hist))])
	switch {
	case same > 0:
	case g.Kg != nil && (!e.Assisted && *g.Kg > next.Kg || e.Assisted && *g.Kg < next.Kg):
		return target, "Objetivo nuevo, " + withLoad(*g.Kg) + ": busca " + rangeText(it, e) + it.reserve() + ".", false
	case advice == it.harder(): // costó lo que se pedía entonces
		target.Kg = next.Kg
		return target, "Objetivo nuevo, con la misma carga: busca " + rangeText(it, e) + it.reserve() + ".", false
	case next.Kg == 0 && next.Reps > it.Max: // venía de un tramo de más repeticiones
		next.Reps = it.Max
		return next, "Objetivo nuevo: busca " + rangeText(it, e) + it.reserve() + ". Si te sobra, añade peso.", false
	}
	return next, advice, stuck
}

func withLoad(kg float64) string {
	if kg == 0 {
		return "sin carga"
	}
	return "con " + loadText(kg)
}

// share es un tanto por ciento de una carga, con lo que se puede poner.
func share(kg float64, pct int, e exercise) float64 {
	step := stepOf(e)
	return max(roundTo(kg*float64(pct)/100, step), min(kg, step))
}

func stepOf(e exercise) float64 {
	if e.Step == 0 {
		return 2.5
	}
	return e.Step
}

// harder es lo que se dice cuando la última vez costó más de lo que se busca.
func (it routineItem) harder() string {
	if it.NoRIR {
		return "La última vez fue más duro de la cuenta: mantén la carga."
	}
	return "La última vez fue más duro de la cuenta: mantén la carga y busca el RIR objetivo."
}

// advance es progress mirando si se ha estancado solo en same: al cambiar de objetivo se empieza
// a contar otra vez.
func advance(it routineItem, e exercise, past, same []done) (setLog, string, bool) {
	target := it.target(e, it.Min)
	setAmount := func(st *setLog, v int) {
		kg := st.Kg
		*st = it.target(e, v)
		st.Kg = kg
	}
	if len(past) == 0 {
		return target, "Primera vez: elige una carga con la que llegues a " + rangeText(it, e) + it.reserve() + ".", false
	}
	last := working(past[0].Entry)
	if len(last) == 0 {
		return target, "La última vez no tiene series apuntadas.", false
	}
	kg := last[0].Kg
	target.Kg = kg
	minAmt, allTop, harder, anyRIR := math.MaxInt, true, false, false
	for _, st := range last {
		a := amount(st)
		minAmt = min(minAmt, a)
		if a < it.Max {
			allTop = false
		}
		if st.RIR != nil {
			anyRIR = true
			if *st.RIR < it.RIR && !it.NoRIR {
				harder = true
			}
		}
		if a < it.Min {
			harder = true
		}
	}
	step := stepOf(e)

	// Estancado: tres veces sin mejorar, ya en el RIR objetivo o por debajo.
	if stalled(same, it) {
		less := "−10 %"
		if target.Kg = roundTo(kg*0.9, step); e.Assisted {
			target.Kg, less = kg+step, "más ayuda"
		}
		setAmount(&target, it.Min)
		return target, fmt.Sprintf("Llevas %d sesiones sin progresar con %s y costándote. Toca una semana de descarga (%s, una serie menos) o cambiar de variante; luego vuelve a intentarlo.", stallRun(same, it), loadText(kg), less), true
	}
	switch {
	case allTop && !harder:
		setAmount(&target, it.Min)
		if timed := e.Kind == "time" || e.Kind == "distance"; kg == 0 && timed {
			setAmount(&target, it.Max) // sumar sin fin no es progresar
			return target, "Ya llegas a lo más alto del rango: mantenlo con buena técnica. Para progresar, añade peso o cambia de variante.", false
		} else if kg == 0 {
			setAmount(&target, minAmt+1)
			return target, "Llegaste arriba del rango: hoy un poco más.", false
		}
		target.Kg = kg + step
		if e.Assisted {
			target.Kg = max(0, kg-step)
			less := "baja la ayuda a " + loadText(target.Kg)
			if target.Kg == 0 {
				less = "prueba sin ayuda"
			}
			return target, fmt.Sprintf("Llegaste a %d en todas las series: %s y vuelve a %d.", it.Max, less, it.Min), false
		}
		top, low := fmt.Sprint(it.Max)+unitSuffix(e.Kind), fmt.Sprint(it.Min)+unitSuffix(e.Kind)
		msg := fmt.Sprintf("Llegaste a %s con RIR %d o más en todas las series: sube a %s y vuelve a %s.", top, it.RIR, loadText(target.Kg), low)
		if it.NoRIR {
			msg = fmt.Sprintf("Llegaste a %s en todas las series: sube a %s y vuelve a %s.", top, loadText(target.Kg), low)
		} else if !anyRIR {
			msg = fmt.Sprintf("Llegaste a %s en todas las series: sube a %s y vuelve a %s (apunta el RIR para afinar).", top, loadText(target.Kg), low)
		}
		return target, msg, false
	case harder:
		setAmount(&target, max(it.Min, minAmt))
		return target, it.harder(), false
	default:
		setAmount(&target, min(it.Max, minAmt+1))
		if e.Kind == "time" || e.Kind == "distance" {
			setAmount(&target, min(it.Max, minAmt+5))
		}
		return target, "Misma carga y un poco más que la última vez.", false
	}
}

// stalled: las tres últimas veces sin mejorar el 1RM estimado (o lo hecho,
// sin carga) y con el RIR en el objetivo o por debajo.
func stalled(past []done, it routineItem) bool { return stallRun(past, it) >= 3 }

// hard: la vez costó de verdad (RIR por debajo del objetivo o series por
// debajo del rango). Repetir la misma carga cómodo no es estancarse: es no
// haber intentado subir.
func hard(e exerciseLog, it routineItem) bool {
	for _, st := range working(e) {
		if (st.RIR != nil && *st.RIR < it.RIR && !it.NoRIR) || amount(st) < it.Min {
			return true
		}
	}
	return false
}

func stallRun(past []done, it routineItem) int {
	if len(past) < 3 {
		return 0
	}
	score := func(d done) float64 { // sin el tope de e1RM: aquí solo se compara
		top := 0.0
		for _, st := range d.Entry.Sets {
			v := epley(st)
			if v == 0 {
				v = float64(amount(st)) + st.Kg
			}
			if st.Type != setRamp {
				top = max(top, v)
			}
		}
		return top
	}
	if !hard(past[0].Entry, it) {
		return 0
	}
	run := 1
	ref := score(past[0])
	for _, d := range past[1:] {
		if score(d) < ref*0.99 || !hard(d.Entry, it) {
			break // la vez anterior era peor (sí progresaba) o fue cómoda
		}
		run++
	}
	if run < 3 {
		return 0
	}
	return run
}

func roundTo(v, step float64) float64 { return math.Round(v/step) * step }

func loadText(kg float64) string {
	if kg == 0 {
		return "sin carga"
	}
	return trimNum(kg) + " kg"
}

// amountRange es «8–10», o «8» si no hay rango.
func amountRange(it routineItem) string {
	if it.Max > it.Min {
		return fmt.Sprintf("%d–%d", it.Min, it.Max)
	}
	return fmt.Sprint(it.Min)
}

func rangeText(it routineItem, e exercise) string {
	unit := " repeticiones"
	switch e.Kind {
	case "time":
		unit = " s"
	case "distance":
		unit = " m"
	}
	if it.EachSide {
		unit += " por lado"
	}
	return amountRange(it) + unit
}

// ---- Registro serie a serie (modo gimnasio) ----

// logSet apunta una serie en la sesión de hoy (la crea si no hay) y en el
// ejercicio que toca. id evita duplicarla si la web la reenvía (sin
// cobertura, al recuperar la conexión).
func (s *service) logSet(ctx context.Context, owner, key string, st setLog, at time.Time) (int64, error) {
	if _, ok := lookup(key); !ok {
		custom, err := s.store.customNames(ctx, owner)
		if err != nil {
			return 0, err
		}
		if _, ok := custom[key]; !ok {
			return 0, app.Bad(fmt.Sprintf("ejercicio desconocido: %s", key))
		}
	}
	if st.Reps < 0 || st.Reps > 1000 || st.Seconds < 0 || st.Seconds > 7200 || st.Meters < 0 || st.Meters > 100000 || st.Kg < 0 || st.Kg > 1000 {
		return 0, app.Bad("serie no válida")
	}
	if st.RIR != nil && (*st.RIR < 0 || *st.RIR > 10) {
		return 0, app.Bad("RIR no válido")
	}
	st.ID = strings.TrimSpace(st.ID)
	if len(st.ID) > 64 {
		return 0, app.Bad("id de serie no válido")
	}
	return s.store.appendSet(ctx, owner, at, key, st)
}
