package entreno

import (
	"encoding/csv"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"homeserver/platform/app"
	"homeserver/platform/fmtes"
	"homeserver/platform/httpx"
	"homeserver/platform/ui"
)

// Página /analisis: el desglose del periodo que elija la persona (atajos o
// fechas) por semanas o meses, y /analisis.csv con lo mismo para una hoja de
// cálculo. Sin JavaScript: un formulario GET.

const analysisMatrixRows = 15 // ejercicios en la tabla por franjas

type analysisPage struct {
	Desde, Hasta, By string
	Presets          []presetLink
	Range            string
	Err              string
	Empty            bool
	Cards            []statCard
	Cols             []string
	Totals           []totalCol
	Rows             []anRow
	More             int // ejercicios que no caben en la tabla por franjas
	Muscles          []anMuscleRow
	CSV              string
}

type presetLink struct {
	Label, URL string
	On         bool
}

type statCard struct {
	Label, Value, Delta, Note string
	Down                      bool
}

type totalCol struct{ Sessions, Sets, Volume string }

type anRow struct {
	Key, Name             string
	Sessions, Sets, Reps  int
	Volume, Best          string
	First, Last, FirstDay string
	LastDay               string
	Change                string
	Up, Down              bool
	Cells                 []string // la mejor marca de cada franja
	InMatrix              bool
}

type anMuscleRow struct {
	Name, PerWeek string
	Total         int
	Cells         []string
}

func (w *web) analysisQuery(desde, hasta, by string) string {
	v := url.Values{}
	if desde != "" {
		v.Set("desde", desde)
	}
	if hasta != "" {
		v.Set("hasta", hasta)
	}
	if by != "" {
		v.Set("agrupar", by)
	}
	return v.Encode()
}

// analysisPresets son los atajos: hasta hoy, desde hace un tiempo.
func (w *web) analysisPresets(base string, today, first time.Time, desde, hasta string) []presetLink {
	t := fmtes.ISODay(today)
	items := []struct {
		label string
		from  time.Time
	}{
		{"4 semanas", mondayOf(today).AddDate(0, 0, -21)},
		{"12 semanas", mondayOf(today).AddDate(0, 0, -7*(progressWeeks-1))},
		{"6 meses", time.Date(today.Year(), today.Month()-5, 1, 0, 0, 0, 0, madrid)},
		{"12 meses", time.Date(today.Year(), today.Month()-11, 1, 0, 0, 0, 0, madrid)},
		{"Este año", time.Date(today.Year(), 1, 1, 0, 0, 0, 0, madrid)},
	}
	if !first.IsZero() {
		items = append(items, struct {
			label string
			from  time.Time
		}{"Todo", first})
	}
	var out []presetLink
	for _, it := range items {
		f := fmtes.ISODay(it.from)
		out = append(out, presetLink{Label: it.label, URL: base + "/analisis?" + w.analysisQuery(f, t, ""), On: desde == f && (hasta == t || hasta == "")})
	}
	return out
}

// analysisOf prepara la página a partir del desglose.
func (w *web) analysisOf(a *analysis) *analysisPage {
	p := &analysisPage{Desde: fmtes.ISODay(a.From), Hasta: fmtes.ISODay(a.To), By: a.By}
	by := "por semanas"
	if a.By == byMonth {
		by = "por meses"
	}
	p.Range = fmt.Sprintf("Del %s al %s · %s", w.longDay(a.From), w.longDay(a.To), by)
	if a.Total.Sessions == 0 {
		p.Empty = true
		return p
	}
	weeks := math.Max(a.Weeks, 1)
	p.Cards = []statCard{
		{Label: "Sesiones", Value: strconv.Itoa(a.Total.Sessions), Note: perWeek(float64(a.Total.Sessions)/weeks) + " por semana"},
		{Label: "Series de trabajo", Value: thousands(float64(a.Total.Sets)), Note: perWeek(float64(a.Total.Sets)/weeks) + " por semana"},
		{Label: "Volumen", Value: volumeText(a.Total.Volume), Note: "kg × repeticiones"},
		{Label: "Ejercicios distintos", Value: strconv.Itoa(len(a.Exercises))},
	}
	prev := []float64{float64(a.Prev.Sessions), float64(a.Prev.Sets), a.Prev.Volume}
	now := []float64{float64(a.Total.Sessions), float64(a.Total.Sets), a.Total.Volume}
	for i := range prev {
		if d := pctChange(now[i], prev[i]); d != "" {
			p.Cards[i].Delta = d + " frente al periodo anterior"
			p.Cards[i].Down = now[i] < prev[i]
		}
	}
	for i, s := range a.Spans {
		p.Cols = append(p.Cols, s.Label)
		t := a.SpanTot[i]
		p.Totals = append(p.Totals, totalCol{Sessions: strconv.Itoa(a.SpanSess[i]), Sets: strconv.Itoa(t.Sets), Volume: thousands(t.Volume)})
	}
	for i, s := range a.Exercises {
		r := anRow{Key: s.Key, Name: s.Name, Sessions: s.Total.Sessions, Sets: s.Total.Sets, Reps: s.Total.Reps,
			Volume: volumeText(s.Total.Volume), Best: bestText(s.Total), InMatrix: i < analysisMatrixRows}
		if strings.HasPrefix(r.Key, "?") || r.Key == "" {
			r.Key = ""
		}
		if !s.FirstDay.IsZero() {
			r.FirstDay, r.LastDay = w.dayMonth(s.FirstDay), w.dayMonth(s.LastDay)
			r.First, r.Last = markText(s.First, s.FirstReps), markText(s.Last, s.LastReps)
		}
		if v, ok := s.Change(); ok {
			r.Change = signed(math.Round(v)) + " %"
			r.Up, r.Down = v >= 0.5, v <= -0.5
			if !r.Up && !r.Down {
				r.Change = "="
			}
		}
		if r.InMatrix {
			for _, c := range s.Spans {
				r.Cells = append(r.Cells, bestText(c))
			}
		} else {
			p.More++
		}
		p.Rows = append(p.Rows, r)
	}
	for _, m := range a.Muscles {
		row := anMuscleRow{Name: muscleLabel(m.Key), Total: m.Total, PerWeek: perWeek(float64(m.Total) / weeks)}
		for _, n := range m.Spans {
			c := ""
			if n > 0 {
				c = strconv.Itoa(n)
			}
			row.Cells = append(row.Cells, c)
		}
		p.Muscles = append(p.Muscles, row)
	}
	return p
}

func markText(kg float64, reps int) string {
	if kg > 0 {
		return anKg(kg)
	}
	if reps > 0 {
		return fmt.Sprintf("%d rep.", reps)
	}
	return ""
}

// longDay es «18 ago 2026».
func (w *web) longDay(t time.Time) string {
	return fmt.Sprintf("%d %s %d", t.Day(), fmtes.MonthShort(t), t.Year())
}

// loadAnalysis lee las sesiones y hace el desglose del periodo pedido.
func (w *web) loadAnalysis(r *http.Request, who app.Identity) (*analysis, time.Time, string, error) {
	q := r.URL.Query()
	today := dayOf(w.now())
	list, err := w.svc.store.sessions(r.Context(), who.User, time.Time{}, today.AddDate(0, 0, 1), 0)
	if err != nil {
		return nil, time.Time{}, "", err
	}
	var first time.Time
	for _, x := range list {
		if first.IsZero() || x.Day.Before(first) {
			first = x.Day
		}
	}
	if !first.IsZero() {
		first = time.Date(first.Year(), first.Month(), first.Day(), 0, 0, 0, 0, madrid)
		if today.Sub(first).Hours()/24 > analysisMaxDays-1 {
			first = today.AddDate(0, 0, -(analysisMaxDays - 1))
		}
	}
	from, to, by, err := parseRange(today, q.Get("desde"), q.Get("hasta"), q.Get("agrupar"))
	if msg, ok := publicMsg(err); ok {
		return nil, first, msg, nil
	} else if err != nil {
		return nil, first, "", err
	}
	custom, err := w.svc.store.customNames(r.Context(), who.User)
	if err != nil {
		return nil, first, "", err
	}
	return analyze(list, from, to, by, custom), first, "", nil
}

func (w *web) analysisPage(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	a, first, msg, err := w.loadAnalysis(r, who)
	if err != nil {
		w.fail(rw, r, "analisis", err)
		return
	}
	q := r.URL.Query()
	var p *analysisPage
	if a == nil {
		p = &analysisPage{Desde: q.Get("desde"), Hasta: q.Get("hasta"), By: q.Get("agrupar"), Err: msg}
	} else {
		p = w.analysisOf(a)
		p.CSV = httpx.Base(r) + "/analisis.csv?" + w.analysisQuery(p.Desde, p.Hasta, p.By)
	}
	p.Presets = w.analysisPresets(httpx.Base(r), dayOf(w.now()), first, p.Desde, p.Hasta)
	w.render(rw, r, "analisis.html", pageData{Page: ui.Page{Tab: "inicio", Title: "Análisis"}, Analysis: p})
}

// analysisCSV es el desglose para una hoja de cálculo: una fila por ejercicio
// y franja con algo, y otra por ejercicio con todo el periodo. Separado por
// «;» y con coma decimal, como lo abre una hoja en español.
func (w *web) analysisCSV(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	a, _, msg, err := w.loadAnalysis(r, who)
	if err != nil {
		w.fail(rw, r, "analisis", err)
		return
	}
	if a == nil {
		http.Error(rw, msg, http.StatusBadRequest)
		return
	}
	rw.Header().Set("Content-Type", "text/csv; charset=utf-8")
	rw.Header().Set("Cache-Control", "no-store")
	rw.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="entreno-%s_%s.csv"`, fmtes.ISODay(a.From), fmtes.ISODay(a.To)))
	rw.Write([]byte{0xEF, 0xBB, 0xBF}) // BOM, para que la hoja lo abra como UTF-8
	cw := csv.NewWriter(rw)
	cw.Comma = ';'
	cw.Write([]string{"desde", "hasta", "franja", "ejercicio", "grupos", "sesiones", "series_trabajo", "repeticiones", "volumen_kg", "carga_max_kg", "e1rm_kg", "mejores_reps_sin_carga"})
	row := func(from, to time.Time, label string, s exerciseStats, c cell) {
		var groups []string
		for _, m := range s.Muscles {
			groups = append(groups, muscleLabel(m))
		}
		cw.Write([]string{fmtes.ISODay(from), fmtes.ISODay(to), label, s.Name, strings.Join(groups, ", "), strconv.Itoa(c.Sessions), strconv.Itoa(c.Sets),
			strconv.Itoa(c.Reps), decComma(c.Volume), decComma(c.TopKg), decComma(c.E1RM), strconv.Itoa(c.TopReps)})
	}
	for _, s := range a.Exercises {
		for i, c := range s.Spans {
			if c.Sessions > 0 {
				row(a.Spans[i].From, a.Spans[i].To, a.Spans[i].Label, s, c)
			}
		}
		row(a.From, a.To, "todo el periodo", s, s.Total)
	}
	cw.Flush()
}

func decComma(v float64) string {
	return strings.ReplaceAll(strconv.FormatFloat(math.Round(v*10)/10, 'f', -1, 64), ".", ",")
}
