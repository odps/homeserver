package casa

import (
	"fmt"
	"time"

	"homeserver/platform/fmtes"
	"homeserver/platform/hora"
)

// Números a la española: punto para los miles y coma para los decimales
// («1.234,5 kWh», «0,172 €/kWh»).

var madrid = hora.Madrid

const dayUnit = 24 * time.Hour

// midnight es el instante en que empieza un día (de fmtes.Day) en Madrid.
func midnight(day time.Time) time.Time {
	return time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, madrid)
}

// kwh es un precio de la luz: «0,172 €/kWh».
func kwh(p float64) string { return price(p) + " €/kWh" }

// price es el mismo sin la unidad, donde ya se ha dicho.
func price(p float64) string { return fmtes.Num(p, 3) }

// longDate es «lunes, 9 de noviembre».
func longDate(d time.Time) string {
	return fmt.Sprintf("%s, %d de %s", fmtes.Weekday(d), d.Day(), fmtes.Month(d))
}

// relDay dice un día respecto a hoy: «hoy», «mañana», «ayer», «el 3 nov».
func relDay(d, today time.Time) string {
	switch fmtes.DaysBetween(today, d) {
	case 0:
		return "hoy"
	case 1:
		return "mañana"
	case -1:
		return "ayer"
	}
	return "el " + fmtes.ShortDate(d, today)
}
