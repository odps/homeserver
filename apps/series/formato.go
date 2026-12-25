package series

import (
	"fmt"
	"strconv"
	"time"

	"homeserver/platform/fmtes"
	"homeserver/platform/hora"
)

// Fechas y horas siempre en Madrid: «hoy, 21:00», «vie 14 nov», «3x04».

var madrid = hora.Madrid

const dayUnit = 24 * time.Hour

// dayName es «hoy», «mañana», «ayer», «jueves 12 nov» (esta semana) o
// «12 nov 2027».
func dayName(d, today time.Time) string {
	switch n := int(d.Sub(today) / dayUnit); {
	case n == 0:
		return "hoy"
	case n == 1:
		return "mañana"
	case n == -1:
		return "ayer"
	case n > 1 && n < 7:
		return fmtes.Weekday(d) + " " + fmtes.ShortDate(d, today)
	}
	return fmtes.ShortDate(d, today)
}

// longDay es «jueves 12 de noviembre», sin el año aunque sea otro.
func longDay(d time.Time) string { return fmtes.LongDate(d, d) }

// epCode es «3x04».
func epCode(e episode) string { return fmt.Sprintf("%dx%02d", e.Season, e.Number) }

// whenText dice cuándo sale un capítulo, en Madrid: «hoy, 21:00»,
// «vie 14 nov», «sin fecha».
func whenText(e episode, today time.Time) string {
	d := e.day()
	if d.IsZero() {
		return "sin fecha"
	}
	s := dayName(d, today)
	if n := int(d.Sub(today) / dayUnit); n > 1 && n < 7 {
		s = fmtes.WeekdayShort(d) + " " + fmtes.ShortDate(d, today)
	}
	if e.hasTime() {
		s += ", " + e.At.In(madrid).Format("15:04")
	}
	return s
}

func idStr(id int64) string { return strconv.FormatInt(id, 10) }
