// Package textx deja un texto listo para comparar (Fold, Words) o para guardarlo tal
// como lo ha escrito alguien (Line, Clip).
package textx

import (
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// Fold pasa a minúsculas y quita las tildes (también la de la ñ), escritas de una pieza
// o como letra y acento sueltos.
//
// No puede cambiar: las huellas para buscar en lo cifrado (platform/seal) se calcularon
// con este mismo resultado, y con otro no se encontraría lo que ya está guardado.
func Fold(s string) string {
	var b strings.Builder
	for _, r := range norm.NFD.String(strings.ToLower(s)) {
		if !unicode.Is(unicode.Mn, r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// Words parte s en palabras (letras y números) ya plegadas. Tampoco puede cambiar.
func Words(s string) []string {
	return strings.FieldsFunc(Fold(s), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsNumber(r) })
}

// Line deja s en una línea de como mucho n caracteres: un nombre, un concepto, una
// etiqueta. Los espacios seguidos, tabuladores y saltos de línea pasan a ser uno.
func Line(s string, n int) string {
	return cut(strings.Join(strings.Fields(visible(s)), " "), n)
}

// Clip es para un texto de varias líneas, como una nota: quita los espacios de los
// lados y lo corta a n caracteres, y respeta lo de dentro.
func Clip(s string, n int) string { return cut(strings.TrimSpace(visible(s)), n) }

// visible quita lo que no se ve y estorba: los bytes que no son texto, los caracteres
// de control (un NUL no se puede guardar en PostgreSQL) y los de formato, que pueden
// hacer que un nombre se lea del revés o que dos iguales no lo sean. El que une los
// emojis de varias piezas se queda.
func visible(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r == '\n' || r == '\t' || r == '\u200d':
			return r
		case unicode.Is(unicode.Cc, r) || unicode.Is(unicode.Cf, r):
			return -1
		}
		return r
	}, strings.ToValidUTF8(s, ""))
}

func cut(s string, n int) string {
	for i := range s {
		if n == 0 {
			return strings.TrimSpace(s[:i])
		}
		n--
	}
	return s
}
