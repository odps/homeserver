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
//
// En tiempo y distancia se progresa en segundos o metros (+5).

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
	pasts, err := s.store.pastFor(ctx, owner, keys, today)
	if err != nil {
		return nil, err
	}
	var out []planItem
	for _, it := range r.Items {
		p := planItem{Item: it, Key: it.Key, Name: exerciseName(it.Key, "", custom), Kind: "reps", Sets: it.Sets, RestSec: it.RestSec}
		e, ok := lookup(it.Key)
		if ok {
			p.Kind = e.Kind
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
		p.Target, p.Advice, p.Stalled = progress(it, e, past)
		if len(past) > 0 {
			p.Last = &past[0]
			p.LastText = past[0].Day.Format("2006-01-02") + ": " + summarize(past[0].Entry)
		}
		if p.Stalled {
			// Descarga: una serie menos.
			p.Sets = max(1, it.Sets-1)
		}
		p.Goal = setText(p.Sets, p.Target, e.PerSide)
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
	rir := it.RIR
	target := setLog{RIR: &rir}
	setAmount := func(st *setLog, v int) {
		switch e.Kind {
		case "time":
			st.Seconds = v
		case "distance":
			st.Meters = float64(v)
		default:
			st.Reps = v
		}
	}
	if len(past) == 0 {
		setAmount(&target, it.Min)
		return target, "Primera vez: elige una carga con la que llegues a " + rangeText(it, e) + " dejando " + fmt.Sprint(it.RIR) + " en reserva.", false
	}
	last := working(past[0].Entry)
	if len(last) == 0 {
		setAmount(&target, it.Min)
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
			if *st.RIR < it.RIR {
				harder = true
			}
		}
		if a < it.Min {
			harder = true
		}
	}
	step := e.Step
	if step == 0 {
		step = 2.5
	}

	// Estancado: tres veces sin mejorar, ya en el RIR objetivo o por debajo.
	if stalled(past, it) {
		target.Kg = roundTo(kg*0.9, step)
		setAmount(&target, it.Min)
		return target, fmt.Sprintf("Llevas %d sesiones sin progresar con %s y costándote. Toca una semana de descarga (−10 %%, una serie menos) o cambiar de variante; luego vuelve a intentarlo.", stallRun(past, it), loadText(kg)), true
	}
	switch {
	case allTop && !harder:
		setAmount(&target, it.Min)
		if e.Kind == "time" || e.Kind == "distance" || kg == 0 {
			setAmount(&target, minAmt+5)
			if e.Kind == "reps" || e.Kind == "" {
				setAmount(&target, minAmt+1)
			}
			target.Kg = kg
			return target, "Llegaste arriba del rango: hoy un poco más.", false
		}
		target.Kg = kg + step
		msg := fmt.Sprintf("Llegaste a %d con RIR %d o más en todas las series: sube a %s y vuelve a %d.", it.Max, it.RIR, loadText(target.Kg), it.Min)
		if !anyRIR {
			msg = fmt.Sprintf("Llegaste a %d en todas las series: sube a %s y vuelve a %d (apunta el RIR para afinar).", it.Max, loadText(target.Kg), it.Min)
		}
		return target, msg, false
	case harder:
		setAmount(&target, max(it.Min, minAmt))
		return target, "La última vez fue más duro de la cuenta: mantén la carga y busca el RIR objetivo.", false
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
		if (st.RIR != nil && *st.RIR < it.RIR) || amount(st) < it.Min {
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

func rangeText(it routineItem, e exercise) string {
	unit := " repeticiones"
	switch e.Kind {
	case "time":
		unit = " s"
	case "distance":
		unit = " m"
	}
	return fmt.Sprintf("%d–%d%s", it.Min, it.Max, unit)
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
