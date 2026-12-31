package hilo

import (
	"fmt"
	"math"
	"time"
)

// measured es lo que tarda y lo que cuesta cada trabajo, de media, medido con el modelo de verdad.
// De aquí, y de ningún otro sitio, salen las horas que se dicen, lo que se deja para acabar una
// lectura antes de empezarla y para cuántas da el tope.
var measured = map[string]struct {
	Takes time.Duration
	Cents int64
}{
	jobDoors: {30 * time.Second, 5},   // unos céntimos: para buscarlas basta con que quede algo
	jobPath:  {6 * time.Minute, 25},   // de 3 a 9 minutos
	jobWrite: {18 * time.Minute, 190}, // de 16 a 21; de 1,50 a 2,20 €
}

const microsPerCent = 10_000

// newDoorCents es lo que cuesta empezar de cero: buscar puertas, trazar un camino y escribir su lectura.
func newDoorCents() int64 {
	return measured[jobDoors].Cents + measured[jobPath].Cents + measured[jobWrite].Cents
}

// leastCap es el tope más bajo con el que sale alguna lectura, en euros enteros.
func leastCap() int64 { return (newDoorCents() + 99) / 100 * 100 }

// upToFive redondea hacia arriba, de cinco en cinco minutos: nadie espera «17 minutos y medio».
func upToFive(d time.Duration) time.Duration {
	const five = 5 * time.Minute
	return (d + five - 1).Truncate(five)
}

// about es lo que tardan unos trabajos, uno detrás de otro, dicho en una frase: «unos 20 minutos».
func about(kinds ...string) string {
	var d time.Duration
	for _, k := range kinds {
		d += measured[k].Takes
	}
	return aboutFor(d)
}

func aboutFor(d time.Duration) string {
	switch {
	case d <= time.Minute:
		return "medio minuto"
	case d > time.Hour:
		return "más de una hora"
	}
	return fmt.Sprintf("unos %d minutos", int(math.Round(upToFive(d).Minutes())))
}
