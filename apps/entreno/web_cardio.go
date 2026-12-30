package entreno

import (
	"errors"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"homeserver/platform/app"
	"homeserver/platform/fmtes"
	"homeserver/platform/httpx"
	"homeserver/platform/ui"
)

// Cardio en la web: lo de esta semana, los minutos de las últimas 8 semanas
// (barras en SVG, con la altura en atributos: la CSP no deja estilos en
// línea), el formulario y las últimas sesiones.

const (
	cardioWeeksShown = 8
	cardioRecent     = 40
)

type cardioPage struct {
	Week    weekTotals
	Chart   *barChart
	Form    cardioForm
	Types   []option
	Efforts []int
	Recent  []cardioRow
	Confirm *cardioRow // pide confirmar el borrado
}

type weekTotals struct {
	Count    int
	Time, Km string
}

// cardioForm es el formulario, tal como se escribió.
type cardioForm struct {
	Type, Date, Time, Dur, Km, HR, Kcal, RPE, Note string
}

type cardioRow struct {
	ID               int64
	Date, Time, Text string
	Note             string
}

// barChart son barras verticales, una por semana.
type barChart struct {
	W, H    int
	Label   string
	Bars    []bar
	YTicks  []chartTick
	X0, X1  int
	YBottom int
}

type bar struct {
	X, Y, W, H string
	Title      string
	Value      string // minutos, encima de la barra
	VX, VY     string
	Label      string // semana del…
	LY         string
	Alt        bool // etiqueta que se esconde en el móvil (una sí, otra no)
	Now        bool // esta semana
}

var efforts = []int{1, 2, 3, 4, 5, 6, 7, 8, 9, 10}

func cardioOptions() []option {
	out := make([]option, len(cardioTypes))
	for i, t := range cardioTypes {
		out[i] = option{Key: t.Key, Name: t.Name}
	}
	return out
}

// weekLabel es «27 oct» (sin año: son las últimas semanas).
func weekLabel(t time.Time) string { return fmt.Sprintf("%d %s", t.Day(), fmtes.MonthShort(t)) }

// weekBarOpts ajusta weekBars a cada gráfica.
type weekBarOpts struct {
	H, PadL int
	Min     float64              // la escala llega al menos hasta aquí
	Empty   float64              // escala si todo es cero
	Goal    float64              // línea de referencia (0: sin ella)
	Whole   bool                 // pasos enteros en el eje (para contar cosas)
	Tick    func(float64) string // etiquetas del eje
	Value   func(float64) string // cifra encima de cada barra (no sale si es 0)
}

// weekBars dibuja un valor por semana, de la más antigua a la actual (que
// se marca), con una línea de referencia opcional. El título de cada barra y
// la descripción de la gráfica los pone quien la llama.
func weekBars(mondays []time.Time, vals []float64, o weekBarOpts) *kcalChart {
	const W, padR, padT, padB = 480, 8, 22, 30
	H, padL := o.H, o.PadL
	c := &kcalChart{barChart: barChart{W: W, H: H, X0: padL, X1: W - padR, YBottom: H - padB}}
	top := math.Max(o.Goal, o.Min)
	for _, v := range vals {
		top = math.Max(top, v)
	}
	if top == 0 {
		top = o.Empty
	}
	step := niceStep(top / 3)
	if o.Whole {
		step = math.Ceil(step)
	}
	hi := math.Ceil(top/step) * step
	plotH := float64(H - padT - padB)
	y := func(v float64) float64 { return padT + (hi-v)/hi*plotH }
	for v := 0.0; v <= hi+step/2; v += step {
		c.YTicks = append(c.YTicks, chartTick{X: strconv.Itoa(padL - 8), Y: f1(y(v)), Label: o.Tick(v), Anchor: "end"})
	}
	slot := float64(W-padL-padR) / float64(len(vals))
	bw := slot * 0.62
	for i, v := range vals {
		h := v / hi * plotH
		if v > 0 && h < 2 {
			h = 2
		}
		x := float64(padL) + slot*float64(i) + (slot-bw)/2
		b := bar{X: f1(x), Y: f1(float64(H-padB) - h), W: f1(bw), H: f1(h), VX: f1(x + bw/2), VY: f1(float64(H-padB) - h - 6),
			Label: weekLabel(mondays[i]), LY: strconv.Itoa(H - 8), Alt: (len(vals)-1-i)%2 == 1, Now: i == len(vals)-1}
		if v > 0 {
			b.Value = o.Value(v)
		}
		c.Bars = append(c.Bars, b)
	}
	if o.Goal > 0 {
		c.GoalY = f1(y(o.Goal))
	}
	return c
}

// cardioBars dibuja los minutos de cada semana (de la más antigua a la actual).
func cardioBars(weeks []cardioWeek) *barChart {
	mondays := make([]time.Time, len(weeks))
	vals := make([]float64, len(weeks))
	mins := make([]string, len(weeks))
	round := func(v float64) string { return strconv.Itoa(int(math.Round(v))) }
	for i, wk := range weeks {
		mondays[i], vals[i] = wk.Monday, float64(wk.Seconds)/60
		mins[i] = round(vals[i])
	}
	c := weekBars(mondays, vals, weekBarOpts{H: 220, PadL: 44, Empty: 60, Tick: trimNum, Value: round})
	for i, wk := range weeks {
		sesiones := "sesiones"
		if wk.Count == 1 {
			sesiones = "sesión"
		}
		c.Bars[i].Title = fmt.Sprintf("Semana del %s: %d %s, %s min", weekLabel(wk.Monday), wk.Count, sesiones, mins[i])
	}
	c.Label = fmt.Sprintf("Minutos de cardio por semana, de la semana del %s a esta: %s", weekLabel(weeks[0].Monday), strings.Join(mins, ", "))
	return &c.barChart
}

func (w *web) cardioRowOf(c cardioLog) cardioRow {
	return cardioRow{ID: c.ID, Date: w.shortDate(c.Day), Time: c.Start.In(madrid).Format("15:04"), Text: cardioText(c), Note: c.Note}
}

// cardioPageOf prepara la página: weekList es el cardio de las últimas
// semanas y recent, las últimas sesiones.
func (w *web) cardioPageOf(weekList, recent []cardioLog, today time.Time, f cardioForm) *cardioPage {
	weeks := cardioWeeks(weekList, today, cardioWeeksShown)
	cur := weeks[len(weeks)-1]
	p := &cardioPage{Week: weekTotals{Count: cur.Count, Time: durText(cur.Seconds), Km: trimNum(math.Round(cur.Meters/100) / 10)},
		Chart: cardioBars(weeks), Form: f, Types: cardioOptions(), Efforts: efforts}
	for _, c := range recent {
		p.Recent = append(p.Recent, w.cardioRowOf(c))
	}
	return p
}

func (w *web) cardioPage(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	d := pageData{}
	var confirm *cardioRow
	if q := r.URL.Query().Get("borrar"); q != "" {
		id, _ := strconv.ParseInt(q, 10, 64)
		c, err := w.svc.store.cardioOne(r.Context(), who.User, id)
		if errors.Is(err, errNotFound) || id <= 0 {
			w.NotFound(rw, r)
			return
		}
		if err != nil {
			w.fail(rw, r, "cardio", err)
			return
		}
		row := w.cardioRowOf(c)
		confirm = &row
	}
	w.renderCardio(rw, r, who, d, cardioForm{Type: "correr", Date: w.now().Format("2006-01-02")}, confirm)
}

func (w *web) renderCardio(rw http.ResponseWriter, r *http.Request, who app.Identity, d pageData, f cardioForm, confirm *cardioRow) {
	ctx := r.Context()
	today := w.now()
	to := dayOf(today).AddDate(0, 0, 1)
	weekList, err := w.svc.store.cardioList(ctx, who.User, mondayOf(today).AddDate(0, 0, -7*(cardioWeeksShown-1)), to, 0)
	if err != nil {
		w.fail(rw, r, "cardio", err)
		return
	}
	recent, err := w.svc.store.cardioList(ctx, who.User, time.Time{}, to, cardioRecent)
	if err != nil {
		w.fail(rw, r, "cardio", err)
		return
	}
	d.Tab, d.Title = "inicio", "Cardio"
	d.Cardio = w.cardioPageOf(weekList, recent, today, f)
	d.Cardio.Confirm = confirm
	w.render(rw, r, "cardio.html", d)
}

func intField(s string) (int, bool) {
	if s == "" {
		return 0, true
	}
	n, err := strconv.Atoi(s)
	return n, err == nil
}

// cardioFrom valida el formulario. Si algo no vale, devuelve el campo y el
// mensaje para la persona.
func (w *web) cardioFrom(f cardioForm) (c cardioLog, field, msg string) {
	t, ok := cardioTypeOf(f.Type)
	if !ok {
		return c, "tipo", "Elige el tipo de cardio."
	}
	day, err := w.dayFor(f.Date)
	if err != nil {
		return c, "fecha", sentence(err)
	}
	now := w.now()
	start := day
	switch {
	case f.Time != "":
		hm, err := time.Parse("15:04", f.Time)
		if err != nil {
			if hm, err = time.Parse("15:04:05", f.Time); err != nil {
				return c, "hora", "La hora no es válida."
			}
		}
		start = time.Date(day.Year(), day.Month(), day.Day(), hm.Hour(), hm.Minute(), 0, 0, madrid)
	case day.Format("2006-01-02") == now.Format("2006-01-02"):
		start = now
	}
	sec, err := parseDuration(f.Dur)
	if err != nil {
		return c, "duracion", sentence(err)
	}
	km, err := parseNumber(f.Km)
	if err != nil || km < 0 || km > 500 {
		return c, "distancia", "La distancia no es válida: en km, por ejemplo 5,2."
	}
	hr, ok1 := intField(f.HR)
	kcal, ok2 := intField(f.Kcal)
	rpe, ok3 := intField(f.RPE)
	switch {
	case !ok1:
		return c, "pulso", "El pulso medio va en pulsaciones por minuto, por ejemplo 145."
	case !ok2:
		return c, "kcal", "Las kcal van sin decimales, por ejemplo 320."
	case !ok3:
		return c, "esfuerzo", "El esfuerzo va del 1 al 10."
	}
	c = cardioLog{Start: start, Source: "web", Type: t.Key, Seconds: sec, Meters: math.Round(km * 1000), HR: hr, Kcal: kcal, RPE: rpe, Note: f.Note}
	if err := c.check(); err != nil {
		one := func(x cardioLog) error { // los demás, con valores que valen
			x.Type, x.Seconds = t.Key, max(x.Seconds, 60)
			return x.check()
		}
		return c, badField(try{"distancia", one(cardioLog{Meters: c.Meters})}, try{"pulso", one(cardioLog{HR: hr})}, try{"kcal", one(cardioLog{Kcal: kcal})},
			try{"esfuerzo", one(cardioLog{RPE: rpe})}, try{"nota", one(cardioLog{Note: f.Note})}, try{"duracion", err}), sentence(err)
	}
	return c, "", ""
}

func (w *web) cardioPost(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	if !httpx.Form(rw, r, 8<<10) {
		return
	}
	get := func(k string) string { return strings.TrimSpace(r.PostForm.Get(k)) }
	f := cardioForm{Type: get("tipo"), Date: get("fecha"), Time: get("hora"), Dur: get("duracion"), Km: get("distancia"),
		HR: get("pulso"), Kcal: get("kcal"), RPE: get("esfuerzo"), Note: get("nota")}
	c, field, msg := w.cardioFrom(f)
	if msg != "" {
		w.renderCardio(rw, r, who, pageData{Page: ui.Page{Error: app.Bad(msg), Field: field}}, f, nil)
		return
	}
	if _, err := w.svc.store.addCardio(r.Context(), who.User, c); err != nil {
		w.fail(rw, r, "cardio", err)
		return
	}
	httpx.Back(rw, r, "/cardio", "cardio")
}

func (w *web) cardioDelete(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	id := pathID(r)
	if id <= 0 {
		w.NotFound(rw, r)
		return
	}
	err := w.svc.store.deleteCardio(r.Context(), who.User, id)
	if errors.Is(err, errNotFound) {
		w.NotFound(rw, r)
		return
	}
	if err != nil {
		w.fail(rw, r, "cardio borrar", err)
		return
	}
	httpx.Back(rw, r, "/cardio", "cardio-borrado")
}
