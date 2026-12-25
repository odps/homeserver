package cartera

import (
	"math"
	"strings"

	"homeserver/platform/fmtes"
	"homeserver/platform/hora"
)

// Números a la española: punto para los miles y coma para los decimales
// («70.250,12 €», «+3,1 %»).

var madrid = hora.Madrid

// signed pone el signo delante también a lo positivo.
func signed(s string, v float64) string {
	if v > 0 && s != "0" && strings.Trim(s, "0,.") != "" {
		return "+" + s
	}
	return s
}

// curSymbol es el símbolo de una moneda para mostrarla.
func curSymbol(c string) string {
	switch c {
	case "EUR":
		return "€"
	case "USD":
		return "$"
	case "GBP":
		return "£"
	}
	return c
}

// priceDecimals: los precios grandes sin decimales, los normales con dos y
// los de céntimos (muchas criptos) con cuatro cifras significativas.
func priceDecimals(v float64) int {
	a := math.Abs(v)
	switch {
	case a >= 1000:
		return 0
	case a >= 1 || a == 0:
		return 2
	}
	d := 2 - int(math.Floor(math.Log10(a))) + 1
	return min(d, 10)
}

// price es un precio en su moneda: «70.250 €», «0,1234 $».
func price(v float64, cur string) string {
	return fmtes.Num(v, priceDecimals(v)) + " " + curSymbol(cur)
}

// pct es un porcentaje con signo y un decimal: «+3,1 %».
func pct(v float64) string {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return "—"
	}
	return fmtes.Signed(v, 1) + " %"
}

// qty es una cantidad de unidades, sin ceros sobrantes: «0,0125».
func qty(v float64) string { return fmtes.Trim(v, 8) }

// Las cantidades llevan muchos decimales: «1.500» BTC es uno y medio. En importes,
// precios y umbrales son mil quinientos. El símbolo se puede poner o no.
func parseNum(s string) (float64, error)   { return fmtes.ParseNum(symbols.Replace(s)) }
func parseMoney(s string) (float64, error) { return fmtes.ParseMoney(symbols.Replace(s)) }

var symbols = strings.NewReplacer("$", "", "%", "")

// parseOpt es parseNum (o parseMoney) para un campo que puede ir vacío (0).
func parseOpt(s string, money bool) (float64, error) {
	if money {
		return fmtes.Optional(s, parseMoney)
	}
	return fmtes.Optional(s, parseNum)
}
