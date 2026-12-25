package habitos

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"homeserver/platform/fmtes"
	"homeserver/platform/hora"
)

// Lo que no está en platform/fmtes: las horas, la semana y las cantidades.

var madrid = hora.Madrid

const dayUnit = 24 * time.Hour

// minuteOf son los minutos desde las 00:00 de t en Madrid.
func minuteOf(t time.Time) int {
	t = t.In(madrid)
	return t.Hour()*60 + t.Minute()
}

// weekStart es el lunes de la semana de d.
func weekStart(d time.Time) time.Time {
	return d.Add(-time.Duration((int(d.Weekday())+6)%7) * dayUnit)
}

var (
	weekdays   = []string{"domingo", "lunes", "martes", "miércoles", "jueves", "viernes", "sábado"}
	shortDays  = []string{"D", "L", "M", "X", "J", "V", "S"}
	weekOrder  = []int{1, 2, 3, 4, 5, 6, 0} // de lunes a domingo
	errHourFmt = errors.New("la hora va como HH:MM")
)

// relDay es «hoy», «ayer» o la fecha larga.
func relDay(d, today time.Time) string {
	switch today.Sub(d) / dayUnit {
	case 0:
		return "hoy"
	case 1:
		return "ayer"
	}
	return fmtes.LongDate(d, today)
}

// monthName es «noviembre de 2026».
func monthName(d time.Time) string { return fmtes.Month(d) + " de " + strconv.Itoa(d.Year()) }

// trimNum es una cantidad como se enseña y como se pone en los campos: «2,5», «10000». Sin
// puntos de miles, porque al volver del formulario «10.000» sería diez.
func trimNum(v float64, maxDec int) string {
	return strings.ReplaceAll(fmtes.Trim(v, maxDec), ".", "")
}

// parseHour lee «HH:MM» (o «H:MM», «HH») y da los minutos desde las 00:00.
func parseHour(s string) (int, error) {
	s = strings.TrimSpace(strings.ReplaceAll(s, ".", ":"))
	h, m, ok := strings.Cut(s, ":")
	if !ok {
		m = "0"
	}
	hh, err1 := strconv.Atoi(h)
	mm, err2 := strconv.Atoi(m)
	if err1 != nil || err2 != nil || hh < 0 || hh > 23 || mm < 0 || mm > 59 || len(m) > 2 {
		return 0, errHourFmt
	}
	return hh*60 + mm, nil
}

// hourText es «09:30».
func hourText(min int) string { return fmt.Sprintf("%02d:%02d", min/60, min%60) }
