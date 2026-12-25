package entreno

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"homeserver/platform/app"
	"homeserver/platform/fmtes"
)

// Análisis: el desglose de un periodo elegido (de un día a otro) por semanas
// o por meses, para revisar cómo ha ido y preparar los planes siguientes.
// Por ejercicio: sesiones, series de trabajo, repeticiones, volumen, la mejor
// marca y cómo ha cambiado el 1RM estimado de la primera a la última vez; por
// franja: lo mismo y las series por grupo muscular. Lo usan la página
// /analisis, su CSV y la tool entreno_analisis. Todo con las sesiones de la
// persona; nada sale del servidor salvo a ella (o a Talia, si lo pide).

const (
	byWeek          = "semana"
	byMonth         = "mes"
	analysisMaxDays = 5 * 366
	analysisMaxCols = 60 // franjas como mucho (con más, por meses)
)

// period es una franja: de lunes a domingo, o un mes, recortada al periodo.
type period struct {
	From, To time.Time // incluidos
	Label    string    // «3 nov», «nov 2026»
}

// cell es lo de un ejercicio (o del total) en una franja.
type cell struct {
	Sessions int
	Sets     int     // de trabajo (countedSets)
	Reps     int     // de las series de trabajo
	Volume   float64 // kg × repeticiones de las series de trabajo (por lado: ×2)
	TopKg    float64 // la carga más alta
	E1RM     float64 // el mejor 1RM estimado
	TopReps  int     // la mejor serie sin carga, en repeticiones
}

func (c *cell) add(e exerciseLog, ex exercise) {
	c.Sessions++
	for _, st := range workingSets(e, ex) {
		c.Sets++
		c.Reps += st.Reps
		v := st.Kg * float64(st.Reps)
		if e.PerSide {
			v *= 2
		}
		c.Volume += v
	}
	for _, st := range e.Sets {
		c.TopKg = math.Max(c.TopKg, st.Kg)
		c.E1RM = math.Max(c.E1RM, e1RM(st))
		if st.Kg == 0 {
			c.TopReps = max(c.TopReps, st.Reps)
		}
	}
}

// workingSets son las series que cuentan (las mismas que countedSets).
func workingSets(e exerciseLog, ex exercise) []setLog {
	top := 0.0
	for _, st := range e.Sets {
		top = math.Max(top, st.Kg)
	}
	if top == 0 || ex.Bodyweight {
		return e.Sets
	}
	var out []setLog
	for _, st := range e.Sets {
		if st.Kg >= top*workingShare {
			out = append(out, st)
		}
	}
	return out
}

// exerciseStats es un ejercicio en todo el periodo y en cada franja.
type exerciseStats struct {
	Key, Name string
	Muscles   []string
	Total     cell
	Spans     []cell
	// Progresión: el mejor 1RM estimado de la primera y la última sesión
	// del periodo que lo tienen (0: sin carga). Sin carga, las repeticiones.
	FirstDay, LastDay time.Time
	First, Last       float64
	FirstReps         int
	LastReps          int
}

// Change es el cambio de la primera a la última vez, en %; ok si hay dos
// sesiones con qué comparar.
func (s exerciseStats) Change() (float64, bool) {
	if s.FirstDay.Equal(s.LastDay) {
		return 0, false
	}
	if s.First > 0 && s.Last > 0 {
		return (s.Last/s.First - 1) * 100, true
	}
	if s.First == 0 && s.FirstReps > 0 && s.LastReps > 0 {
		return (float64(s.LastReps)/float64(s.FirstReps) - 1) * 100, true
	}
	return 0, false
}

type analysis struct {
	From, To time.Time
	By       string
	Spans    []period
	Total    cell   // Sessions: sesiones de gimnasio (no ejercicios)
	SpanSess []int  // sesiones por franja
	SpanTot  []cell // series, repeticiones y volumen por franja
	Weeks    float64
	// El periodo anterior igual de largo, para comparar.
	PrevFrom, PrevTo time.Time
	Prev             cell
	Exercises        []exerciseStats // por sesiones, de más a menos
	Muscles          []musclePeriod  // series de trabajo por grupo y franja
}

type musclePeriod struct {
	Key   string
	Total int
	Spans []int
}

// parseRange interpreta el periodo de la web o de Talia: «desde» y «hasta»
// (AAAA-MM-DD; vacíos, las últimas 12 semanas hasta hoy) y cómo agrupar
// («semana», «mes» o vacío: por semanas hasta 16, si no por meses).
func parseRange(today time.Time, from, to, by string) (time.Time, time.Time, string, error) {
	end := today
	if to != "" {
		t, err := time.ParseInLocation("2006-01-02", to, madrid)
		if err != nil {
			return time.Time{}, time.Time{}, "", app.Bad("«hasta» es una fecha AAAA-MM-DD")
		}
		end = t
	}
	start := mondayOf(end).AddDate(0, 0, -7*(progressWeeks-1))
	if from != "" {
		t, err := time.ParseInLocation("2006-01-02", from, madrid)
		if err != nil {
			return time.Time{}, time.Time{}, "", app.Bad("«desde» es una fecha AAAA-MM-DD")
		}
		start = t
	}
	if end.After(today) {
		end = today
	}
	if start.After(end) {
		return time.Time{}, time.Time{}, "", app.Bad("«desde» va después de «hasta»")
	}
	if end.Sub(start).Hours()/24 > analysisMaxDays {
		return time.Time{}, time.Time{}, "", app.Bad("el periodo puede ser de 5 años como mucho")
	}
	days := int(math.Round(end.Sub(start).Hours()/24)) + 1
	switch by {
	case byWeek, byMonth:
	case "":
		by = byWeek
		if days > 16*7 {
			by = byMonth
		}
	default:
		return time.Time{}, time.Time{}, "", app.Bad("agrupar por «semana» o por «mes»")
	}
	if by == byWeek && days/7 > analysisMaxCols {
		by = byMonth
	}
	return start, end, by, nil
}

// periodsOf parte el periodo en semanas (de lunes a domingo) o meses.
func periodsOf(from, to time.Time, by string) []period {
	var out []period
	for s := from; !s.After(to); {
		var e time.Time
		var label string
		if by == byMonth {
			e = time.Date(s.Year(), s.Month()+1, 1, 0, 0, 0, 0, madrid).AddDate(0, 0, -1)
			label = fmtes.MonthShort(s) + " " + s.Format("2006")
		} else {
			e = mondayOf(s).AddDate(0, 0, 6)
			label = weekLabel(mondayOf(s))
		}
		if e.After(to) {
			e = to
		}
		out = append(out, period{From: s, To: e, Label: label})
		s = e.AddDate(0, 0, 1)
	}
	return out
}

// analyze hace el desglose con todas las sesiones de la persona (las de
// fuera del periodo no cuentan, salvo las del anterior para comparar).
func analyze(list []session, from, to time.Time, by string, custom map[string]string) *analysis {
	a := &analysis{From: from, To: to, By: by, Spans: periodsOf(from, to, by)}
	days := int(math.Round(to.Sub(from).Hours()/24)) + 1
	a.Weeks = float64(days) / 7
	a.PrevTo = from.AddDate(0, 0, -1)
	a.PrevFrom = a.PrevTo.AddDate(0, 0, -(days - 1))
	a.SpanSess = make([]int, len(a.Spans))
	a.SpanTot = make([]cell, len(a.Spans))
	f, t, pf, pt := fmtes.ISODay(from), fmtes.ISODay(to), fmtes.ISODay(a.PrevFrom), fmtes.ISODay(a.PrevTo)
	spanOf := func(d string) int {
		for i, s := range a.Spans {
			if d >= fmtes.ISODay(s.From) && d <= fmtes.ISODay(s.To) {
				return i
			}
		}
		return -1
	}
	byKey := map[string]*exerciseStats{}
	muscles := map[string]*musclePeriod{}
	// De la más antigua a la más reciente, para la primera y la última vez.
	sorted := append([]session(nil), list...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].Day.Before(sorted[j].Day) })
	for _, x := range sorted {
		d := fmtes.ISODay(x.Day)
		if d >= pf && d <= pt {
			a.Prev.Sessions++
			for _, e := range x.Exercises {
				ex, _ := lookup(e.Key)
				var c cell
				c.add(e, ex)
				a.Prev.Sets += c.Sets
				a.Prev.Reps += c.Reps
				a.Prev.Volume += c.Volume
			}
			continue
		}
		if d < f || d > t {
			continue
		}
		i := spanOf(d)
		if i < 0 {
			continue
		}
		a.Total.Sessions++
		a.SpanSess[i]++
		for _, e := range x.Exercises {
			if len(e.Sets) == 0 {
				continue
			}
			ex, _ := lookup(e.Key)
			key := e.Key
			if key == "" {
				key = "?" + strings.ToLower(e.Name)
			}
			s := byKey[key]
			if s == nil {
				s = &exerciseStats{Key: e.Key, Name: exerciseName(e.Key, e.Name, custom), Muscles: ex.Muscles, Spans: make([]cell, len(a.Spans))}
				byKey[key] = s
			}
			var c cell
			c.add(e, ex)
			s.Total.merge(c)
			s.Spans[i].merge(c)
			a.Total.Sets += c.Sets
			a.Total.Reps += c.Reps
			a.Total.Volume += c.Volume
			a.SpanTot[i].Sets += c.Sets
			a.SpanTot[i].Reps += c.Reps
			a.SpanTot[i].Volume += c.Volume
			if c.E1RM > 0 || c.TopReps > 0 {
				if s.FirstDay.IsZero() {
					s.FirstDay, s.First, s.FirstReps = x.Day, c.E1RM, c.TopReps
				}
				s.LastDay, s.Last, s.LastReps = x.Day, c.E1RM, c.TopReps
			}
			// Series de trabajo por grupo (los principales, como en Progreso).
			seen := map[string]bool{}
			for _, m := range ex.Muscles {
				if !seen[m] {
					seen[m] = true
					addMuscle(muscles, m, i, len(a.Spans), c.Sets)
				}
			}
			if len(seen) == 0 {
				addMuscle(muscles, "", i, len(a.Spans), c.Sets)
			}
		}
	}
	for _, s := range byKey {
		a.Exercises = append(a.Exercises, *s)
	}
	sort.Slice(a.Exercises, func(i, j int) bool {
		x, y := a.Exercises[i], a.Exercises[j]
		if x.Total.Sessions != y.Total.Sessions {
			return x.Total.Sessions > y.Total.Sessions
		}
		return x.Name < y.Name
	})
	for _, m := range append(append([]string{}, muscleGroups...), "") {
		if ms := muscles[m]; ms != nil && ms.Total > 0 {
			a.Muscles = append(a.Muscles, *ms)
		}
	}
	return a
}

func addMuscle(m map[string]*musclePeriod, key string, i, n, sets int) {
	ms := m[key]
	if ms == nil {
		ms = &musclePeriod{Key: key, Spans: make([]int, n)}
		m[key] = ms
	}
	ms.Total += sets
	ms.Spans[i] += sets
}

func (c *cell) merge(o cell) {
	c.Sessions += o.Sessions
	c.Sets += o.Sets
	c.Reps += o.Reps
	c.Volume += o.Volume
	c.TopKg = math.Max(c.TopKg, o.TopKg)
	c.E1RM = math.Max(c.E1RM, o.E1RM)
	c.TopReps = max(c.TopReps, o.TopReps)
}

// pctChange es «+12 %» frente a antes; vacío sin nada con qué comparar.
func pctChange(now, before float64) string {
	if before <= 0 {
		return ""
	}
	v := (now/before - 1) * 100
	if math.Abs(v) < 0.5 {
		return "="
	}
	return signed(math.Round(v)) + " %"
}

// anKg es una carga o un 1RM: «82,5 kg»; vacío si es 0.
func anKg(v float64) string {
	if v <= 0 {
		return ""
	}
	return trimNum(round1(v)) + " kg"
}

// volumeText es el volumen en kg con separador de miles.
func volumeText(v float64) string {
	if v <= 0 {
		return "—"
	}
	return thousands(v) + " kg"
}

// bestText es la mejor marca de una celda: el 1RM estimado o, sin carga, las
// repeticiones.
func bestText(c cell) string {
	if c.E1RM > 0 {
		return anKg(c.E1RM)
	}
	if c.TopReps > 0 {
		return fmt.Sprintf("%d rep.", c.TopReps)
	}
	if c.TopKg > 0 {
		return anKg(c.TopKg)
	}
	return ""
}
