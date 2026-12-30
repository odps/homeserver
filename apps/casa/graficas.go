package casa

import (
	"math"
	"strconv"
	"strings"
	"time"

	"homeserver/platform/fmtes"
)

// Gráficas en SVG hechas en el servidor (como en Cartera y Entreno): la
// plantilla solo pinta coordenadas ya calculadas. Sin JavaScript ni
// librerías.

type chartTick struct {
	X, Y   string
	Label  string
	Anchor string
}

// chartBar es una barra: una hora del precio de la luz o un periodo entre
// dos lecturas.
type chartBar struct {
	X, Y, W, H string
	Class      string
	Title      string
}

type barChart struct {
	W, H   int
	Label  string
	Bars   []chartBar
	YTicks []chartTick
	XTicks []chartTick
	X0, X1 int
	Base   int // y de la línea de cero
}

func fx1(v float64) string { return strconv.FormatFloat(math.Round(v*10)/10, 'f', -1, 64) }

// niceStep es un paso redondo (1, 2, 2,5 o 5 por potencia de 10).
func niceStep(raw float64) float64 {
	if raw <= 0 {
		return 1
	}
	p := math.Pow(10, math.Floor(math.Log10(raw)))
	for _, m := range []float64{1, 2, 2.5, 5, 10} {
		if m*p >= raw {
			return m * p
		}
	}
	return 10 * p
}

const (
	chartW    = 480
	chartH    = 180
	padLeft   = 46
	padRight  = 8
	padTop    = 10
	padBottom = 26
)

// yScale da la escala de 0 a un máximo redondo con 4 o 5 marcas.
func yScale(hi float64, label func(float64) string) (top float64, ticks []chartTick, y func(float64) float64) {
	if hi <= 0 {
		hi = 1
	}
	step := niceStep(hi / 4)
	top = math.Ceil(hi/step-1e-9) * step
	h := float64(chartH - padTop - padBottom)
	y = func(v float64) float64 { return float64(chartH-padBottom) - v/top*h }
	for v := 0.0; v <= top+step/2; v += step {
		ticks = append(ticks, chartTick{X: strconv.Itoa(padLeft - 6), Y: fx1(y(v)), Label: label(v), Anchor: "end"})
	}
	return top, ticks, y
}

// strip es la tira de las horas de un día: la altura es el precio, y el color, su tramo. Detrás,
// la franja que se recomienda, con sus horas escritas.
type strip struct {
	W, H         int
	Label        string
	Bars         []chartBar
	Ticks        []chartTick
	TickY, BandH int
	Band         *stripBand
}

type stripBand struct{ X, W, TextX, Anchor, Label string }

const (
	stripW    = 480
	stripTop  = 26 // el hueco de las horas de la franja
	stripBase = 136
	stripH    = 158
)

func stripOf(l *luzDay) *strip {
	s := &strip{W: stripW, H: stripH, TickY: stripH - 3, BandH: stripBase,
		Label: "Precio de la luz por horas, " + longDate(l.Day) + ": de " + price(l.Lo) + " a " + kwh(l.Hi)}
	best, ok := l.Block3, l.Has3
	if l.HasNow {
		// Si ya no va a haber ninguna hora barata, no se señala nada: diría lo contrario que answer.
		best, ok = l.Rest3, l.HasRest3 && (l.Rest3.Start.After(l.Now.T) || l.hasCheap(l.Rest3))
	}
	slot := float64(stripW) / float64(len(l.Hours))
	x0, x1 := -1.0, 0.0
	for i, h := range l.Hours {
		x := float64(i) * slot
		high := math.Max(math.Max(h.P, 0)/math.Max(l.Hi, 0.01)*(stripBase-stripTop), 4)
		b := chartBar{X: fx1(x + 1), Y: fx1(stripBase - high), W: fx1(slot - 2), H: fx1(high), Class: level(h.P, l.CheapMax, l.DearMin)}
		b.Title = spanLabel(h.T, h.T.Add(time.Hour)) + ": " + kwh(h.P) + ", " + b.Class
		if l.HasNow && h.T.Equal(l.Now.T) {
			b.Class += " ahora"
			b.Title = "Ahora, " + b.Title
		}
		s.Bars = append(s.Bars, b)
		if hourOf(h.T)%3 == 0 && (i == 0 || hourOf(l.Hours[i-1].T) != hourOf(h.T)) {
			s.Ticks = append(s.Ticks, chartTick{X: fx1(x + slot/2), Label: strconv.Itoa(hourOf(h.T))})
		}
		if ok && !h.T.Before(best.Start) && h.T.Before(best.End) {
			if x0 < 0 {
				x0 = x
			}
			x1 = x + slot
		}
	}
	if ok && x0 >= 0 {
		s.Band = &stripBand{X: fx1(x0), W: fx1(x1 - x0), TextX: fx1((x0 + x1) / 2), Anchor: "middle", Label: strings.Replace(strings.TrimSuffix(best.label(), " h"), " a ", "–", 1)}
		// Pegada a un borde, sus horas no caben centradas.
		if x0 < slot {
			s.Band.TextX, s.Band.Anchor = "2", "start"
		} else if x1 > stripW-slot {
			s.Band.TextX, s.Band.Anchor = strconv.Itoa(stripW-2), "end"
		}
		s.Label += ". Lo mejor, de " + best.label()
	}
	return s
}

// usageChart son las barras de lo gastado al día entre lecturas del último
// año: cada barra ocupa el tiempo entre dos lecturas y su altura es la media
// diaria.
func usageChart(m meterView, today time.Time) *barChart {
	since := today.AddDate(-1, 0, 0)
	var ps []usage
	for _, p := range m.Periods {
		if !p.Reset && p.To.After(since) {
			ps = append(ps, p)
		}
	}
	if len(ps) == 0 {
		return nil
	}
	c := &barChart{W: chartW, H: chartH, X0: padLeft + 8, X1: chartW - padRight, Base: chartH - padBottom,
		Label: "Consumo medio al día de " + meterLabel(m.Meter) + " entre lecturas, en " + m.Unit}
	start, end := ps[0].From, ps[len(ps)-1].To
	if start.Before(since) {
		start = since
	}
	span := end.Sub(start).Hours()
	if span <= 0 {
		return nil
	}
	hi := 0.0
	for _, p := range ps {
		hi = math.Max(hi, p.PerDay)
	}
	dec := 1
	if hi < 1 {
		dec = 3
	} else if hi < 10 {
		dec = 2
	}
	_, ticks, y := yScale(hi, func(v float64) string { return fmtes.Trim(v, dec) })
	c.YTicks = ticks
	w := float64(c.X1 - c.X0)
	xOf := func(t time.Time) float64 {
		if t.Before(start) {
			t = start
		}
		return float64(c.X0) + t.Sub(start).Hours()/span*w
	}
	for _, p := range ps {
		x0, x1 := xOf(p.From), xOf(p.To)
		top := y(p.PerDay)
		c.Bars = append(c.Bars, chartBar{X: fx1(x0 + 0.6), Y: fx1(top), W: fx1(math.Max(x1-x0-1.2, 1.5)), H: fx1(math.Max(float64(c.Base)-top, 1)),
			Class: "use", Title: fmtes.ShortDate(p.From, today) + " – " + fmtes.ShortDate(p.To, today) + ": " + fmtes.Trim(p.PerDay, dec) + " " + m.Unit + " al día"})
	}
	// Marcas en el día 1 de cada mes, como mucho 6.
	var monthsIn []time.Time
	for d := time.Date(start.Year(), start.Month(), 1, 0, 0, 0, 0, time.UTC).AddDate(0, 1, 0); !d.After(end); d = d.AddDate(0, 1, 0) {
		monthsIn = append(monthsIn, d)
	}
	step := max(1, (len(monthsIn)+5)/6)
	for i := 0; i < len(monthsIn); i += step {
		d := monthsIn[i]
		c.XTicks = append(c.XTicks, chartTick{X: fx1(xOf(d)), Y: strconv.Itoa(chartH - 8), Label: fmtes.MonthShort(d), Anchor: "middle"})
	}
	if len(c.XTicks) == 0 {
		c.XTicks = []chartTick{{X: fx1(xOf(start)), Y: strconv.Itoa(chartH - 8), Label: fmtes.ShortDate(start, today), Anchor: "start"},
			{X: fx1(xOf(end)), Y: strconv.Itoa(chartH - 8), Label: fmtes.ShortDate(end, today), Anchor: "end"}}
	}
	return c
}
