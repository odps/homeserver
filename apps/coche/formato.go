package coche

import (
	"math"
	"strconv"
	"strings"
	"time"

	"homeserver/platform/fmtes"
	"homeserver/platform/hora"
)

// Números a la española: punto para los miles y coma para los decimales
// («152.300 km», «1,439 €/l», «6,2 l/100 km»).

var madrid = hora.Madrid

const dayUnit = 24 * time.Hour

// kmStr es una distancia: «152.300 km».
func kmStr(v int) string { return fmtes.Num(float64(v), 0) + " km" }

// perLiter es un precio por litro con tres decimales, como en las
// gasolineras: «1,439 €/l».
func perLiter(v float64, unit string) string { return fmtes.Num(v, 3) + " €/" + unit }

// eurPerKm es un coste por km: «0,094 €/km».
func eurPerKm(v float64) string { return fmtes.Num(v, 3) + " €/km" }

// parseKm lee unos km, donde el punto siempre es de miles («152.300»).
func parseKm(s string) (int, error) {
	t := strings.NewReplacer(" ", "", " ", "", ".", "", "km", "", "KM", "").Replace(strings.TrimSpace(s))
	if t == "" {
		return 0, fmtes.ErrNumber
	}
	v, err := strconv.ParseFloat(strings.Replace(t, ",", ".", 1), 64)
	if err != nil || v < 0 || v > 1e8 {
		return 0, fmtes.ErrNumber
	}
	return int(math.Round(v)), nil
}

// parseOptKm es parseKm para un campo que puede ir vacío (0).
func parseOptKm(s string) (int, error) {
	if strings.TrimSpace(s) == "" {
		return 0, nil
	}
	return parseKm(s)
}

// monthLabel es «nov 2026».
func monthLabel(d time.Time) string { return fmtes.MonthShort(d) + " " + strconv.Itoa(d.Year()) }
