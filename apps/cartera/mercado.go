package cartera

import (
	"strings"
	"time"

	"homeserver/platform/fmtes"
)

// Cuándo merece la pena pedir a Yahoo el precio de un activo: con su bolsa
// cerrada no cambia. Las criptos no pasan por aquí: cotizan siempre.

// exchange es el horario habitual de una bolsa, en minutos desde medianoche
// de su zona, de lunes a viernes. Los festivos no están: esos días se pide de
// más, pero no se guarda nada (el precio no cambia).
type exchange struct {
	zone        string
	open, close int
}

func hm(h, m int) int { return h*60 + m }

// exchanges son las bolsas por el final de su símbolo en Yahoo («SAN.MC»). Sin
// final, las de Estados Unidos. Las que no estén se piden a cualquier hora.
var exchanges = map[string]exchange{
	"":   {"America/New_York", hm(9, 30), hm(16, 0)},
	"MC": {"Europe/Madrid", hm(9, 0), hm(17, 40)},
	"PA": {"Europe/Paris", hm(9, 0), hm(17, 40)},
	"AS": {"Europe/Amsterdam", hm(9, 0), hm(17, 40)},
	"BR": {"Europe/Brussels", hm(9, 0), hm(17, 40)},
	"LS": {"Europe/Lisbon", hm(8, 0), hm(16, 40)},
	"IR": {"Europe/Dublin", hm(8, 0), hm(16, 40)},
	"MI": {"Europe/Rome", hm(9, 0), hm(17, 40)},
	"DE": {"Europe/Berlin", hm(9, 0), hm(17, 40)},
	"F":  {"Europe/Berlin", hm(8, 0), hm(22, 0)},
	"SG": {"Europe/Berlin", hm(8, 0), hm(22, 0)},
	"MU": {"Europe/Berlin", hm(8, 0), hm(22, 0)},
	"DU": {"Europe/Berlin", hm(8, 0), hm(22, 0)},
	"BE": {"Europe/Berlin", hm(8, 0), hm(22, 0)},
	"HM": {"Europe/Berlin", hm(8, 0), hm(22, 0)},
	"HA": {"Europe/Berlin", hm(8, 0), hm(22, 0)},
	"VI": {"Europe/Vienna", hm(9, 0), hm(17, 40)},
	"SW": {"Europe/Zurich", hm(9, 0), hm(17, 40)},
	"L":  {"Europe/London", hm(8, 0), hm(16, 40)},
	"IL": {"Europe/London", hm(8, 0), hm(16, 40)},
	"ST": {"Europe/Stockholm", hm(9, 0), hm(17, 30)},
	"CO": {"Europe/Copenhagen", hm(9, 0), hm(17, 0)},
	"HE": {"Europe/Helsinki", hm(10, 0), hm(18, 30)},
	"OL": {"Europe/Oslo", hm(9, 0), hm(16, 30)},
	"TO": {"America/Toronto", hm(9, 30), hm(16, 0)},
	"V":  {"America/Toronto", hm(9, 30), hm(16, 0)},
	"HK": {"Asia/Hong_Kong", hm(9, 30), hm(16, 10)},
	"T":  {"Asia/Tokyo", hm(9, 0), hm(15, 30)},
}

const (
	openMargin  = 15 * time.Minute
	closeMargin = time.Hour // Yahoo va con retraso y la subasta de cierre tarda
	fundEvery   = time.Hour // un fondo publica un solo precio al día, sin hora fija
)

// quoteDue dice si hay que pedir ahora a Yahoo el precio de un activo que se
// pidió por última vez en asked (cero: nunca). Con la bolsa cerrada solo si
// falta el cierre: activo nuevo, app recién arrancada o Yahoo caído a esa hora.
func quoteDue(a asset, now, asked time.Time) bool {
	switch a.Kind {
	case "accion", "etf":
	case "fondo":
		if now.In(madrid).Weekday() == time.Sunday {
			return asked.IsZero()
		}
		return now.Sub(asked) >= fundEvery
	default:
		return true // divisas, criptos por Yahoo…: no se sabe su horario
	}
	if strings.ContainsAny(a.SourceID, "=^") {
		return true
	}
	suffix := ""
	if i := strings.LastIndexByte(a.SourceID, '.'); i >= 0 {
		suffix = strings.ToUpper(a.SourceID[i+1:])
	}
	x, ok := exchanges[suffix]
	if !ok {
		return true
	}
	loc, err := time.LoadLocation(x.zone)
	if err != nil {
		return true
	}
	local := now.In(loc)
	// La última sesión que ya ha empezado.
	for back := range 7 {
		day := time.Date(local.Year(), local.Month(), local.Day()-back, 0, 0, 0, 0, loc)
		if wd := day.Weekday(); wd == time.Saturday || wd == time.Sunday {
			continue
		}
		at := func(min int) time.Time {
			return time.Date(day.Year(), day.Month(), day.Day(), 0, min, 0, 0, loc)
		}
		if now.Before(at(x.open).Add(-openMargin)) {
			continue
		}
		end := at(x.close).Add(closeMargin)
		return now.Before(end) || asked.Before(end)
	}
	return true
}

// ---- Cuándo escribir ----

// quoteHeartbeat es cada cuánto se guarda una cotización aunque no cambie,
// para que «hace 5 min» no se quede atrás.
const quoteHeartbeat = 30 * time.Minute

// worthSaving dice si la cotización nueva aporta algo a la guardada: otro
// precio, otro día (de él depende la variación de hoy) o media hora más.
func (old quote) worthSaving(q quote) bool {
	return q.Price != old.Price || q.Prev != old.Prev || q.Currency != old.Currency ||
		!fmtes.Day(q.At).Equal(fmtes.Day(old.At)) || q.At.Sub(old.At) >= quoteHeartbeat
}
