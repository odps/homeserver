package fmtes

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"homeserver/platform/hora"
)

// Un día es una fecha a las 00:00 UTC (Day, ParseDay): así los días se comparan y se
// restan sin líos de cambio de hora. Lo de aquí abajo que pide un día quiere uno de esos.

// Day es el día, en Madrid, de un instante.
func Day(t time.Time) time.Time {
	y, m, d := t.In(hora.Madrid).Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

// ISODay es «2026-11-03», como lo dan y lo piden los campos de fecha.
func ISODay(t time.Time) string { return t.Format(time.DateOnly) }

// ParseDay lee lo que escribe ISODay.
func ParseDay(s string) (time.Time, error) { return time.Parse(time.DateOnly, strings.TrimSpace(s)) }

// DaysBetween son los días que van de a a b: negativos si b es anterior. Redondea, para
// que un día de 23 horas (dos medianoches de Madrid) también sea uno.
func DaysBetween(a, b time.Time) int { return int(math.Round(b.Sub(a).Hours() / 24)) }

// MonthOf es el día 1 del mes de d.
func MonthOf(d time.Time) time.Time {
	return time.Date(d.Year(), d.Month(), 1, 0, 0, 0, 0, d.Location())
}

// AddMonths suma n meses (o los resta) y se queda en el día anchor, o en el último del
// mes si no llega: el 31 de enero más uno es el 28 de febrero y, con ancla en el 31, otro
// más es el 31 de marzo. Con anchor 0, el día de d.
func AddMonths(d time.Time, n, anchor int) time.Time {
	if anchor <= 0 {
		anchor = d.Day()
	}
	first := MonthOf(d).AddDate(0, n, 0)
	return first.AddDate(0, 0, min(anchor, first.AddDate(0, 1, -1).Day())-1)
}

var (
	weekdays = [...]string{"domingo", "lunes", "martes", "miércoles", "jueves", "viernes", "sábado"}
	months   = [...]string{"enero", "febrero", "marzo", "abril", "mayo", "junio", "julio", "agosto", "septiembre", "octubre", "noviembre", "diciembre"}
)

// Weekday es «miércoles».
func Weekday(t time.Time) string { return weekdays[t.Weekday()] }

// WeekdayShort es «mié».
func WeekdayShort(t time.Time) string { return string([]rune(Weekday(t))[:3]) }

// Month es «noviembre».
func Month(t time.Time) string { return months[t.Month()-1] }

// MonthShort es «nov».
func MonthShort(t time.Time) string { return Month(t)[:3] }

// ShortDate es «3 nov», con el año si no es el de today: «3 nov 2025».
func ShortDate(d, today time.Time) string {
	s := strconv.Itoa(d.Day()) + " " + MonthShort(d)
	if d.Year() != today.Year() {
		s += " " + strconv.Itoa(d.Year())
	}
	return s
}

// LongDate es «lunes 9 de noviembre», con el año si no es el de today: «… de 2025».
func LongDate(d, today time.Time) string {
	s := fmt.Sprintf("%s %d de %s", Weekday(d), d.Day(), Month(d))
	if d.Year() != today.Year() {
		s += " de " + strconv.Itoa(d.Year())
	}
	return s
}

// InDays dice cuánto falta, o cuánto hace, en días (DaysBetween(today, d)): «hoy»,
// «mañana», «ayer», «en 5 días», «hace 3 días».
func InDays(n int) string {
	switch {
	case n == 0:
		return "hoy"
	case n == 1:
		return "mañana"
	case n == -1:
		return "ayer"
	case n > 0:
		return fmt.Sprintf("en %d días", n)
	}
	return fmt.Sprintf("hace %d días", -n)
}

// Ago es cuánto hace de un instante: «ahora mismo», «hace 4 min», «hace 3 h», «el 3 nov
// a las 21:15»; el cero, «nunca».
func Ago(t, now time.Time) string {
	d := now.Sub(t)
	switch {
	case t.IsZero():
		return "nunca"
	case d < time.Minute:
		return "ahora mismo"
	case d < time.Hour:
		return fmt.Sprintf("hace %d min", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("hace %d h", int(d.Hours()))
	}
	return "el " + ShortDate(Day(t), Day(now)) + " a las " + t.In(hora.Madrid).Format("15:04")
}
