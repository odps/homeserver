package hilo

import (
	"fmt"
	"math"
	"strings"

	"homeserver/platform/fmtes"
)

// El hilo es el objeto de la app: un trazo que no se corta, con un nudo por paso. Relleno, leído;
// aro, abierto; de puntos, todavía no. Se dibuja aquí, en SVG, y cada madriguera tiene siempre su
// mismo garabato, que sale de su número. Los colores los pone app.css.

// knot es un nudo. X e Y son del dibujo tumbado; en el de pie, X va de 0 a strandW.
type knot struct {
	X, Y    float64
	Class   string // leido, abierto o cerrado
	Now     bool   // el que toca
	Writing bool   // se está escribiendo: medio lleno
}

func (k knot) R() float64 {
	if k.Now {
		return 8.5
	}
	return 7
}

// Half es la mitad de abajo de un nudo que se está escribiendo.
func (k knot) Half() string {
	r := k.R()
	return fmt.Sprintf("M%.1f %.1fa%.1f %.1f 0 0 0 %.1f 0z", k.X-r, k.Y, r, r, 2*r)
}

func knotOf(s stepDTO, now string, x, y float64) knot {
	return knot{x, y, knotClass(s.State), s.ID == now, s.State == workWriting}
}

// thread es una madriguera tumbada: cabe entera a lo ancho de un móvil. Es un dibujo y no se toca:
// a cada paso se va por el hilo de pie, donde el dedo cabe y se lee cuál es. Solid es lo andado;
// Dots, lo que falta.
type thread struct {
	W, H        int
	Solid, Dots string
	Knots       []knot
	Alt         string
	Done        bool
}

const (
	threadW, threadH = 336, 76
	threadPad        = 15 // para que quepa el halo en los extremos
	strandW, strandY = 88, 22
)

// sway es un número entre -1 y 1, siempre el mismo para la misma madriguera y el mismo nudo.
func sway(seed int64, i int) float64 {
	x := uint64(seed)*0x9e3779b97f4a7c15 + uint64(i)*0xbf58476d1ce4e5b9
	x ^= x >> 31
	x *= 0x94d049bb133111eb
	x ^= x >> 29
	return float64(x%2001)/1000 - 1
}

// loopAt dice si el hilo se enreda entre el nudo i y el siguiente. Solo lo hace en lo andado: de
// puntos, una lazada parece otro nudo.
func loopAt(seed int64, i int, done bool) bool {
	return done && ((int64(i)+seed)%3 == 0 || (int64(i)+seed)%3 == 1 && sway(seed, 50+i) > .4)
}

func knotClass(state string) string {
	switch state {
	case stateRead:
		return "leido"
	case stateClosed:
		return "cerrado"
	}
	return "abierto"
}

// walked dice si el trozo que sale de from está andado: solo si ese paso se ha leído y el que viene
// ya se puede abrir. Lo abierto y sin leer aún no es camino hecho.
func walked(from, to stepDTO) bool {
	return from.State == stateRead && to.State != stateClosed
}

// lay tumba el hilo de una madriguera. now es el paso que toca, o "". tail añade el hilo que viene
// de antes, desde fuera de la página.
func lay(seed int64, steps []stepDTO, now string, tail bool) *thread {
	n := len(steps)
	if n == 0 {
		return nil
	}
	t := &thread{W: threadW, H: threadH, Alt: alt(steps), Done: true}
	gap := float64(threadW-2*threadPad) / float64(max(n-1, 1))
	var solid, dots strings.Builder
	for i, s := range steps {
		k := knotOf(s, now, threadPad+gap*float64(i), 44+9*sway(seed, i))
		if n == 1 {
			k.X = threadW / 2
		}
		if i > 0 {
			p, line, ok := t.Knots[i-1], &dots, walked(steps[i-1], s)
			if ok {
				line = &solid
			}
			line.WriteString(across(p.X, p.Y, k.X, k.Y, loopAt(seed, i-1, ok)))
		} else if tail {
			fmt.Fprintf(&solid, "M-640 %.1fC-420 %.1f %.1f %.1f %.1f %.1f", k.Y+12, k.Y-34, k.X-90, k.Y, k.X, k.Y)
		}
		t.Done = t.Done && s.State == stateRead
		t.Knots = append(t.Knots, k)
	}
	t.Solid, t.Dots = solid.String(), dots.String()
	return t
}

// mouth es el cabo de una puerta, en un dibujo de 240 por 44: un nudo y un hilo por andar, de
// puntos, distinto en cada una.
func mouth(seed int64) (out string) {
	x, y := mouthX, mouthY
	for i := range 3 {
		x1, y1 := x+74, 22+7+8*math.Abs(sway(seed, i))
		if (int64(i)+seed)%2 != 0 {
			y1 = 44 - y1
		}
		out += across(x, y, x1, y1, false)
		x, y = x1, y1
	}
	return out
}

const mouthX, mouthY = 14.0, 26.0

// across va de un nudo al siguiente, de izquierda a derecha. Sale y llega en horizontal, así que
// los trozos casan.
func across(x0, y0, x1, y1 float64, loop bool) string {
	d := (x1 - x0) * .45
	if !loop {
		return fmt.Sprintf("M%.1f %.1fC%.1f %.1f %.1f %.1f %.1f %.1f", x0, y0, x0+d, y0, x1-d, y1, x1, y1)
	}
	r := math.Min((x1-x0)/46, 1.25)
	mx, my := (x0+x1)/2, (y0+y1)/2+4
	return fmt.Sprintf("M%.1f %.1fC%.1f %.1f %.1f %.1f %.1f %.1fC%.1f %.1f %.1f %.1f %.1f %.1fC%.1f %.1f %.1f %.1f %.1f %.1f",
		x0, y0, x0+8*r, y0, mx-14*r, my+8*r, mx-3*r, my,
		mx+36*r, my-28*r, mx-36*r, my-28*r, mx+3*r, my,
		mx+14*r, my+8*r, x1-8*r, y1, x1, y1)
}

// strand es el trozo que baja de un nudo al siguiente en el hilo de pie. Se estira hasta donde
// llegue el texto de al lado: por eso es un dibujo aparte y sale y llega en vertical.
type strand struct {
	Path string
	Dots bool
}

func strandX(seed int64, i int) float64 {
	x := 27 + 11*sway(seed, i)
	if (int64(i)+seed)%2 != 0 {
		x = strandW - x
	}
	return x
}

func down(x0, x1 float64, loop bool) string {
	if !loop {
		return fmt.Sprintf("M%.1f 0C%.1f 46 %.1f 54 %.1f 100", x0, x0, x1, x1)
	}
	mx := strandW / 2.0
	s := 14.0 // hacia dónde se abre la lazada: hacia el lado del que viene
	if x0 < x1 {
		s = -s
	}
	return fmt.Sprintf("M%.1f 0C%.1f 22 %.1f 39 %.1f 47C%.1f 74 %.1f 24 %.1f 53C%.1f 61 %.1f 78 %.1f 100",
		x0, x0, mx+s*.7, mx, mx-s*2.4, mx-s*2.4, mx, mx+s*.7, x1, x1)
}

// alt es el dibujo dicho con palabras, para quien no lo ve.
func alt(steps []stepDTO) string {
	count := map[string]int{}
	for _, s := range steps {
		count[knotClass(s.State)]++
	}
	return fmt.Sprintf("Un hilo de %s: %s, %s y %d que todavía no.", fmtes.Plural(len(steps), "paso", "pasos"),
		fmtes.Plural(count["leido"], "leído", "leídos"), fmtes.Plural(count["abierto"], "abierto", "abiertos"), count["cerrado"])
}
