package ui

import (
	"fmt"
	"math"
	"strconv"
)

// Gráfica de barras en SVG hecha en el servidor: la plantilla «bars» solo pinta lo que
// sale de aquí. Las cifras van también en una tabla, para quien no ve la gráfica o
// quiere el número exacto.

// Bars son los valores (desde cero) de una o varias series por grupos, que suelen ser
// meses.
type Bars struct {
	Label  string // qué enseña: «Gastos e ingresos de los últimos meses, en euros»
	Note   string // algo más para la leyenda; puede ir vacío
	Series []Series
	Groups []BarGroup
	Tick   func(float64) string // un valor del eje, corto: «1.500»
	Value  func(float64) string // un valor entero: «1.483,20 €»
}

// Series es una de las cosas que se comparan. Class es su color: accent, out o in. Las
// dos últimas, de rojo y verde, se distinguen también en que «in» va en hueco.
type Series struct{ Name, Class string }

// BarGroup son las barras de un mes, una por serie.
type BarGroup struct {
	Label  string // debajo de las barras: «nov»
	Title  string // entero: «noviembre de 2026»
	Now    bool   // el que se está viendo
	Values []float64
}

// BarChart es la gráfica ya calculada, para {{template "bars" .Chart}}.
type BarChart struct {
	Label, Note       string
	Series            []Series
	Groups            []barGroup
	Ticks             []barTick
	W, H, Left, TickX int
	Top, High, Bottom int
	LabelY            int
}

type barTick struct{ Y, Label string }

type barGroup struct {
	Label, Title, Tip string
	Now               bool
	X, W, Mid         string
	Bars              []bar
	Values            []string
}

type bar struct{ Class, Path string }

func fx(v float64) string { return strconv.FormatFloat(math.Round(v*10)/10, 'f', -1, 64) }

// niceStep es el paso redondo (1, 2, 2,5 o 5 por una potencia de 10) desde raw.
func niceStep(raw float64) float64 {
	p := math.Pow(10, math.Floor(math.Log10(raw)))
	for _, m := range []float64{1, 2, 2.5, 5} {
		if m*p >= raw {
			return m * p
		}
	}
	return 10 * p
}

// Chart calcula la gráfica. Si no hay nada que enseñar, nil.
func (b Bars) Chart() *BarChart {
	hi := 0.0
	for _, g := range b.Groups {
		for _, v := range g.Values {
			hi = max(hi, v)
		}
	}
	if hi <= 0 || math.IsInf(hi, 0) || len(b.Series) == 0 {
		return nil
	}
	const w, h, left, top, bottom = 480, 208, 50, 10, 178
	c := &BarChart{Label: b.Label, Note: b.Note, Series: b.Series, W: w, H: h, Left: left, TickX: left - 8, Top: top, High: bottom - top + 26, Bottom: bottom, LabelY: h - 9}
	step := niceStep(hi / 4)
	ceil := math.Ceil(hi/step) * step
	y := func(v float64) float64 { return bottom - v/ceil*(bottom-top-6) }
	for v := 0.0; v < ceil+step/2; v += step {
		c.Ticks = append(c.Ticks, barTick{fx(y(v)), b.Tick(v)})
	}
	slot := float64(w-left) / float64(len(b.Groups))
	bw := min(slot*0.68/float64(len(b.Series)), 24)
	for i, g := range b.Groups {
		x := left + slot*float64(i)
		out := barGroup{Label: g.Label, Title: g.Title, Tip: g.Title, Now: g.Now, X: fx(x + 1), W: fx(slot - 2), Mid: fx(x + slot/2)}
		first := x + slot/2 - (bw*float64(len(b.Series))+2*float64(len(b.Series)-1))/2
		for j, s := range b.Series {
			v := 0.0
			if j < len(g.Values) {
				v = max(g.Values[j], 0)
			}
			out.Values = append(out.Values, b.Value(v))
			out.Tip += "\n" + s.Name + ": " + b.Value(v)
			if v > 0 {
				out.Bars = append(out.Bars, bar{s.Class, barPath(first+float64(j)*(bw+2), min(y(v), bottom-1.5), bw, bottom)})
			}
		}
		c.Groups = append(c.Groups, out)
	}
	return c
}

// barPath es una barra redondeada solo por arriba: abajo se apoya en el eje.
func barPath(x, top, w, bottom float64) string {
	r := min(4, w/2, bottom-top)
	return fmt.Sprintf("M%s %sV%sq0 -%s %s -%sh%sq%s 0 %s %sV%sz", fx(x), fx(bottom), fx(top+r), fx(r), fx(r), fx(r), fx(w-2*r), fx(r), fx(r), fx(r), fx(bottom))
}
