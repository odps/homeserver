// Package fmtes escribe números, dinero y fechas en español, y lee los números que
// escribe la gente.
package fmtes

import (
	"errors"
	"math"
	"strconv"
	"strings"
)

// Num escribe v con dec decimales: punto para los miles, coma para los decimales y el
// signo menos de verdad («−1.234,50»). Lo que no es un número, «—».
func Num(v float64, dec int) string {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return "—"
	}
	s := strconv.FormatFloat(math.Abs(v), 'f', dec, 64)
	whole, frac, _ := strings.Cut(s, ".")
	var b strings.Builder
	if v < 0 && strings.Trim(s, "0.") != "" { // nada de «−0,00»
		b.WriteString("−")
	}
	for i, r := range whole {
		if i > 0 && (len(whole)-i)%3 == 0 {
			b.WriteByte('.')
		}
		b.WriteRune(r)
	}
	if frac != "" {
		b.WriteString("," + frac)
	}
	return b.String()
}

// Trim es Num con dec decimales como mucho, sin los ceros del final: «2,5», «8».
func Trim(v float64, dec int) string {
	s := Num(v, dec)
	if strings.Contains(s, ",") {
		s = strings.TrimRight(strings.TrimRight(s, "0"), ",")
	}
	return s
}

// Signed es Num con el signo delante también a lo positivo: «+3,1», «−3,1», «0,0».
func Signed(v float64, dec int) string {
	s := Num(v, dec)
	if v > 0 && strings.Trim(s, "0,") != "" && s != "—" {
		return "+" + s
	}
	return s
}

// Euros es un importe con céntimos: «1.234,56 €».
func Euros(v float64) string { return Num(v, 2) + " €" }

// EurosRound es un importe sin céntimos si es grande: «12.346 €», «999,50 €».
func EurosRound(v float64) string {
	if math.Abs(v) >= 1000 {
		return Num(v, 0) + " €"
	}
	return Euros(v)
}

// Pct es un porcentaje sin decimales, y la mitad sube: «84 %», y 62,5 es «63 %».
func Pct(v float64) string { return Num(math.Round(v), 0) + " %" }

// SignedPct es Pct con el signo delante también a lo positivo: «+12 %».
func SignedPct(v float64) string { return Signed(math.Round(v), 0) + " %" }

// Input es v para un campo de formulario, con dec decimales como mucho y sin puntos de
// miles: «1234,5». El cero es el campo vacío.
func Input(v float64, dec int) string {
	if v == 0 {
		return ""
	}
	return strings.ReplaceAll(Trim(v, dec), ".", "")
}

// Plural es «1 día», «3 días».
func Plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return strconv.Itoa(n) + " " + many
}

// ErrNumber es lo que dan ParseNum y ParseMoney si no es un número.
var ErrNumber = errors.New("número no válido")

// ParseNum lee una cantidad como la escribiría una persona: «1.234,56», «1234.56»,
// «0,00012», «70 000». Con punto y coma a la vez, el último es el decimal; con uno solo,
// es el decimal: «1.500» es uno y medio.
//
// Los miles, si se marcan, tienen que estar bien puestos: «12 50», «1.23.45» o «12€50»
// no son un número, y entenderlos como 1250 o 12345 apuntaría algo que nadie ha dicho.
func ParseNum(s string) (float64, error) { return parse(s, false) }

// ParseMoney es ParseNum para importes, precios y contadores, donde «1.200» son mil
// doscientos: un único punto con tres cifras detrás, y de una a tres delante que no sean
// todo ceros, es de miles. «0.125» y «1234.567» siguen llevando decimales.
func ParseMoney(s string) (float64, error) { return parse(s, true) }

// Optional lee con parse un campo que puede ir vacío (0).
func Optional(s string, parse func(string) (float64, error)) (float64, error) {
	if strings.TrimSpace(s) == "" {
		return 0, nil
	}
	return parse(s)
}

// Los espacios que ponen los teclados y las webs entre los miles o antes del €, y el
// signo menos de Num.
var typed = strings.NewReplacer("\u00a0", " ", "\u202f", " ", "\u2009", " ", "−", "-")

func parse(s string, money bool) (float64, error) {
	s = strings.TrimSpace(typed.Replace(s))
	if t, ok := strings.CutSuffix(s, "€"); ok {
		s = strings.TrimSpace(t)
	} else {
		s = strings.TrimSpace(strings.TrimPrefix(s, "€"))
	}
	sign := ""
	if t, ok := strings.CutPrefix(s, "-"); ok {
		s, sign = strings.TrimSpace(t), "-"
	} else {
		s = strings.TrimSpace(strings.TrimPrefix(s, "+"))
	}

	// Cuál es el decimal; el otro, si está, separa los miles.
	whole, frac, group := s, "", "."
	dot, comma := strings.LastIndex(s, "."), strings.LastIndex(s, ",")
	switch {
	case comma > dot:
		whole, frac = s[:comma], s[comma+1:]
	case dot > comma && comma >= 0:
		whole, frac, group = s[:dot], s[dot+1:], ","
	case dot >= 0 && strings.Count(s, ".") == 1 && !(money && thousands(s[:dot], s[dot+1:])):
		whole, frac = s[:dot], s[dot+1:]
	}
	if strings.Contains(whole, " ") {
		group = " "
	}
	parts := strings.Split(whole, group)
	for i, p := range parts {
		if !digits(p) || (len(parts) > 1 && (i == 0 && (len(p) > 3 || strings.Trim(p, "0") == "") || i > 0 && len(p) != 3)) {
			return 0, ErrNumber
		}
	}
	whole = strings.Join(parts, "")
	if !digits(frac) || whole+frac == "" {
		return 0, ErrNumber
	}
	v, err := strconv.ParseFloat(sign+"0"+whole+"."+frac, 64)
	if err != nil { // más grande que cualquier número
		return 0, ErrNumber
	}
	return v + 0, nil // «-0» es 0
}

// thousands dice si un punto entre whole y frac es de miles.
func thousands(whole, frac string) bool {
	return len(frac) == 3 && len(whole) <= 3 && strings.Trim(whole, "0") != ""
}

func digits(s string) bool { return strings.Trim(s, "0123456789") == "" }
