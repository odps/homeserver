package entreno

import (
	"cmp"
	"fmt"
	"math"
	"slices"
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
	Sets     int     // de trabajo (workingSets)
	Reps     int     // de las series de trabajo
	Volume   float64 // kg × repeticiones de las series de trabajo (por lado: ×2)
	TopKg    float64 // la carga más alta
	E1RM     float64 // el mejor 1RM estimado
	TopReps  int     // la mejor serie sin carga, en repeticiones
}

func (c *cell) add(e exerciseLog, ex exercise) {
	e = e.inKind(ex.Kind)
	c.Sessions++
	for _, st := range workingSets(e, ex) {
		c.Sets++
		c.Reps += st.Reps
		v := st.Kg * float64(st.Reps)
		if ex.PerSide || e.PerSide {
			v *= 2
		}
		c.Volume += v
	}
	for _, st := range e.Sets {
		if st.Type == setRamp {
			continue
		}
		c.TopKg = math.Max(c.TopKg, st.Kg)
		c.E1RM = math.Max(c.E1RM, e1RM(st))
		if st.Kg == 0 {
			c.TopReps = max(c.TopReps, st.Reps)
		}
	}
}

// inKind es lo apuntado, para echar cuentas y enseñarlo, en la medida del ejercicio: las planchas
// y los paseos de antes se guardaron como repeticiones. Lo guardado no cambia, así que no vale
// para corregirlo.
func (e exerciseLog) inKind(kind string) exerciseLog {
	if kind != "time" && kind != "distance" {
		return e
	}
	e.Sets = slices.Clone(e.Sets)
	for i := range e.Sets {
		st := &e.Sets[i]
		switch {
		case st.Seconds > 0 || st.Meters > 0:
		case kind == "time":
			st.Seconds, st.Reps = st.Reps, 0
		default:
			st.Meters, st.Reps = float64(st.Reps), 0
		}
	}
	return e
}

// exerciseFor es el ejercicio de una clave; de los propios se sabe cómo se miden.
func exerciseFor(key string, custom map[string]customData) exercise {
	if e, ok := lookup(key); ok {
		return e
	}
	return exercise{Kind: custom[key].Kind}
}

// workingSets son las series de una vez que cuentan para el volumen.
//
// Decisión: ni todas ni solo working(). Todas inflarían el volumen con el
// calentamiento (tres o cuatro series ligeras antes del press cuentan como
// pecho); working() se queda solo con las de la carga más alta y dejaría
// fuera las pirámides y las series de bajada, que también son series duras.
// Manda lo que se haya dicho de cada serie. De las demás, cuentan las que llevan
// al menos el 80 % de la carga más alta de ese ejercicio ese día. Sin carga (peso
// corporal, por tiempo o por distancia) o en ejercicios de peso corporal (con
// lastre en alguna serie), todas.
func workingSets(e exerciseLog, ex exercise) []setLog {
	top := topKg(e)
	var out []setLog
	for _, st := range e.Sets {
		if st.Type == setWork || st.Type == "" && (ex.Bodyweight || st.Kg >= top*workingShare) {
			out = append(out, st)
		}
	}
	return out
}

// topKg es la carga más alta de una vez, sin las series que no cuentan.
func topKg(e exerciseLog) float64 {
	top := 0.0
	for _, st := range e.Sets {
		if st.Type != setRamp {
			top = math.Max(top, st.Kg)
		}
	}
	return top
}

// exerciseStats es un ejercicio en todo el periodo y en cada franja.
type exerciseStats struct {
	Key, Name string
	Muscles   []string
	Total     cell
	Spans     []cell
	firstLast
	by [3]firstLast // en cada marca; la buena (pick) es la de arriba
}

// firstLast es la primera y la última sesión del periodo en una marca.
type firstLast struct {
	Unit              markUnit
	FirstDay, LastDay time.Time
	First, Last       float64
	days              int
}

// markUnit es en qué se mide lo bien que fue un ejercicio, de lo mejor a lo que queda cuando
// falta: el 1RM estimado, la carga o, sin carga, las repeticiones.
type markUnit int

const (
	mark1RM markUnit = iota
	markKg
	markReps
)

func (c cell) marks() [3]float64 { return [3]float64{c.E1RM, c.TopKg, float64(c.TopReps)} }

func (u markUnit) text(v float64) string {
	switch {
	case v <= 0:
		return ""
	case u == markKg:
		return anKg(v) + " de carga"
	case u == markReps:
		return fmt.Sprintf("%.0f rep.", v)
	}
	return anKg(v)
}

// pick elige la marca: la primera que tenga dos sesiones que comparar o, si no, una.
func (s *exerciseStats) pick() {
	for _, want := range []int{2, 1} {
		for _, p := range s.by {
			if p.days >= want {
				s.firstLast = p
				return
			}
		}
	}
}

// Change es el cambio de la primera a la última vez, en %; ok si hay dos
// sesiones con qué comparar.
func (s exerciseStats) Change() (float64, bool) {
	if s.First == 0 || s.FirstDay.Equal(s.LastDay) {
		return 0, false
	}
	return (s.Last/s.First - 1) * 100, true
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
func analyze(list []session, from, to time.Time, by string, custom map[string]customData) *analysis {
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
				ex := exerciseFor(e.Key, custom)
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
			ex := exerciseFor(e.Key, custom)
			key := e.Key
			if key == "" {
				key = "?" + strings.ToLower(e.Name)
			}
			s := byKey[key]
			if s == nil {
				s = &exerciseStats{Key: e.Key, Name: exerciseName(e.Key, cmp.Or(custom[e.Key].Name, e.Name), nil), Muscles: ex.Muscles, Spans: make([]cell, len(a.Spans))}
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
			for u, v := range c.marks() {
				p := &s.by[u]
				if v == 0 {
					continue
				}
				if p.days == 0 {
					p.Unit, p.FirstDay, p.First = markUnit(u), x.Day, v
				}
				if p.LastDay != x.Day {
					p.days++
				}
				p.LastDay, p.Last = x.Day, v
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
		s.pick()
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

// bestText es la mejor marca de una celda: el 1RM estimado, la carga si no lo hay o, sin
// carga, las repeticiones.
func bestText(c cell) string {
	for u, v := range c.marks() {
		if v > 0 {
			return markUnit(u).text(v)
		}
	}
	return ""
}
