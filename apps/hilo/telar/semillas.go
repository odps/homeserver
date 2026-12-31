package telar

import (
	_ "embed"
	"math/rand/v2"
	"slices"
	"strings"
	"sync"
)

// semillasCSV son títulos de artículos de la Wikipedia en inglés, con su campo. Los de mundo
// salen casi todos de sus listas de artículos esenciales (Wikipedia:Vital articles, niveles 3
// y 4). Son de fiar como estaban el 31-12-2026: un artículo se puede mover después.
//
//go:embed semillas.csv
var semillasCSV string

const (
	tipoMundo  = "mundo"
	tipoPensar = "pensar"
)

var semillas = sync.OnceValue(func() []Semilla {
	var all []Semilla
	_, rows, _ := strings.Cut(semillasCSV, "\n") // sin la cabecera
	for line := range strings.Lines(rows) {
		if f := strings.Split(strings.TrimSpace(line), ";"); len(f) == 3 {
			all = append(all, Semilla{Campo: f[0], Tipo: f[1], Titulo: f[2]})
		}
	}
	return all
})

// familias junta los campos que se parecen: tres puertas de cuerpo, animales y plantas son de
// tres campos, pero no están lejos.
var familias = map[string]string{
	"cuerpo humano":          "vida",
	"animales":               "vida",
	"plantas y hongos":       "vida",
	"Tierra y clima":         "naturaleza",
	"universo":               "naturaleza",
	"física cotidiana":       "naturaleza",
	"matemáticas":            "ingenio",
	"técnica e inventos":     "ingenio",
	"materiales":             "ingenio",
	"comida":                 "día a día",
	"ciudades y vida diaria": "día a día",
	"dinero y trabajo":       "sociedad",
	"sociedad y leyes":       "sociedad",
	"historia":               "sociedad",
	"lenguaje":               "cultura",
	"arte y música":          "cultura",
	"creencias":              "cultura",
	"mente":                  "cultura",
}

// Elige da n semillas para otras tantas puertas, sin repetir ninguna de vistas y con el mismo
// resultado para el mismo rnd. Una de cada tres es de pensar, contando desde la primera que se
// vio: de tres en tres sale siempre una, y de una en una, una de cada tres veces.
//
// Los campos se reparten: ninguno dos veces en la misma tanda; de los que no estén en
// ultimosCampos (del más antiguo al más reciente) mientras quede alguno, y si no, del que haga
// más que no sale; y a ser posible, de familias distintas.
//
// Si de un tipo no queda ninguna, se coge del otro. Da menos de n solo cuando se han visto
// todas.
func Elige(n int, vistas []Semilla, ultimosCampos []string, rnd *rand.Rand) []Semilla {
	// Por el título y no por la semilla entera: su campo puede cambiar de una versión a otra.
	seen := make(map[string]bool, len(vistas))
	for _, s := range vistas {
		seen[s.Titulo] = true
	}
	var chosen []Semilla
	for i := range n {
		kind, other := tipoMundo, tipoPensar
		if (len(vistas)+i)%3 == 2 {
			kind, other = other, kind
		}
		s, ok := pick(kind, seen, chosen, ultimosCampos, rnd)
		if !ok {
			s, ok = pick(other, seen, chosen, ultimosCampos, rnd)
		}
		if !ok {
			break
		}
		seen[s.Titulo] = true
		chosen = append(chosen, s)
	}
	// La primera puerta se escribe sola: sin barajar, la de pensar no lo sería nunca.
	rnd.Shuffle(len(chosen), func(i, j int) { chosen[i], chosen[j] = chosen[j], chosen[i] })
	return chosen
}

// pick saca una semilla de un tipo: primero el campo, entre los que estén más lejos, y luego
// una de él. Así un campo con más semillas no sale más.
func pick(kind string, seen map[string]bool, chosen []Semilla, recent []string, rnd *rand.Rand) (Semilla, bool) {
	left := map[string][]Semilla{}
	var fields []string // en el orden del fichero: el de un map cambia cada vez
	for _, s := range semillas() {
		if s.Tipo != kind || seen[s.Titulo] {
			continue
		}
		if left[s.Campo] == nil {
			fields = append(fields, s.Campo)
		}
		left[s.Campo] = append(left[s.Campo], s)
	}
	if len(fields) == 0 {
		return Semilla{}, false
	}
	// Lo que importa primero va delante: repetir campo en la tanda, lo reciente que es, y
	// repetir familia.
	nearness := func(field string) [3]int {
		var d [3]int
		for i, f := range recent {
			if f == field {
				d[1] = i + 1
			}
		}
		for _, c := range chosen {
			if c.Campo == field {
				d[0]++
			}
			if familias[c.Campo] == familias[field] {
				d[2]++
			}
		}
		return d
	}
	var far []string
	var best [3]int
	for _, f := range fields {
		d := nearness(f)
		c := slices.Compare(d[:], best[:])
		if len(far) == 0 || c < 0 {
			far, best = far[:0], d
		} else if c > 0 {
			continue
		}
		far = append(far, f)
	}
	from := left[far[rnd.IntN(len(far))]]
	return from[rnd.IntN(len(from))], true
}
