package asistente

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

// Reconocer datos personales dentro de un texto (seudonimos.go los cambia por
// etiquetas) y recortar textos sin partir ninguno.

var (
	// %40 es la @ dentro de un enlace (los de darse de baja la llevan así).
	reEmail = lazyRe(`[\p{L}\p{N}._%+\-]+(?:@|%40)[\p{L}\p{N}.\-]+\.\p{L}{2,}`)
	reMaps  = lazyRe(`https?://(?:www\.)?(?:google\.[a-z.]+/maps|maps\.google\.[a-z.]+|maps\.app\.goo\.gl)[^\s"<>»]*`)
	reIBAN  = lazyRe(`(?i)\b[A-Z]{2}\d{2}(?:[ -]?[A-Z0-9]){11,30}\b`)
	reDNI   = lazyRe(`(?i)\b(?:\d{2}\.?\d{3}\.?\d{3}|[XYZ]-?\d{7})[ -]?[A-HJ-NP-TV-Z]\b`)
	rePlate = lazyRe(`\b\d{4}[ -]?[BCDFGHJKLMNPRSTVWXYZ]{3}\b`)

	// reDigits son cifras seguidas o separadas como en un teléfono o una
	// tarjeta. Puede juntar varios números («5 612 345 678»): digitSpans busca
	// los datos dentro.
	reDigits = lazyRe(`[+(]*\d(?:[ \x{a0}\x{202f}.()-]{0,2}\d)*`)
	reNumber = lazyRe(`\d+`)
	reISIN   = lazyRe(`(?i)\b[A-Z]{2}[A-Z0-9]{9}\d\b`)

	// reUUID es un texto que es un UUID, y nada más.
	reUUID = lazyRe(`^[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}$`)

	// reHidden es una etiqueta como las que pone tag(): la pista solo lleva
	// letras. Lo que no sea exactamente así no se da por oculto: un correo
	// puede traer escrito «TEL_1:612…».
	reHidden = lazyRe(`«(?:TEL|DIR|EMAIL|IBAN|TARJETA|DNI|MATRICULA|CUMPLE|ENLACE|DOC)_\d+(?::[\p{L} .'’·/()-]{1,30})?»`)
	// reLabel es una etiqueta tal como la escribe el modelo: con pista o sin
	// ella, y a veces sin las comillas.
	reLabel = lazyRe(`«((?:TEL|DIR|EMAIL|IBAN|TARJETA|DNI|MATRICULA|CUMPLE|ENLACE|DOC)_\d+)(?::[^»\n]*)?»|\b((?:TEL|DIR|EMAIL|IBAN|TARJETA|DNI|MATRICULA|CUMPLE|ENLACE|DOC)_\d+)\b`)
)

// lazyRe es una expresión regular que se compila al usarla: son muchas, y este paquete
// va en un binario del que casi todos los procesos ejecutan otra app.
func lazyRe(expr string) func() *regexp.Regexp {
	return sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(expr) })
}

// Cómo se agrupan las cifras de un número de teléfono de España y de una
// tarjeta. Dentro de una tira más larga solo se buscan estas formas: con
// cualquiera, un ISBN o una fecha tendría un «teléfono» dentro.
var (
	phoneShapes = [][]int{{9}, {3, 3, 3}, {3, 2, 2, 2}, {2, 3, 2, 2}, {2, 7}, {3, 6}}
	cardShapes  = [][]int{{16}, {4, 4, 4, 4}, {15}, {4, 6, 5}}
)

// shape dice cuántos grupos de runs forman, desde el primero, una de las formas.
func shape(runs [][]int, shapes [][]int) int {
	for _, sh := range shapes {
		if len(runs) < len(sh) {
			continue
		}
		ok := true
		for i, n := range sh {
			if runs[i][1]-runs[i][0] != n {
				ok = false
				break
			}
		}
		if ok {
			return len(sh)
		}
	}
	return 0
}

// phoneAt dice cuántos grupos de cifras de m, desde el primero de runs, son
// un teléfono (0: ninguno).
func phoneAt(m string, runs [][]int) int {
	first := m[runs[0][0]:runs[0][1]]
	if prefixed(m, runs) {
		// Con prefijo: el de España tiene 9 cifras detrás; de los demás, lo que
		// quepa en un número internacional.
		best, total := 0, 0
		for i, r := range runs {
			if total += r[1] - r[0]; total > 15 {
				break
			}
			d := strings.TrimPrefix(digits(m[runs[0][0]:r[1]]), "00")
			if strings.HasPrefix(d, "34") && len(d) == 11 {
				return i + 1
			}
			if total >= 9 {
				best = i + 1
			}
		}
		return best
	}
	skip := 0
	if first == "34" && len(runs) > 1 {
		skip = 1
	} else if len(first) == 11 && phoneLike(first) {
		return 1
	}
	if m[runs[skip][0]] < '6' {
		return 0
	}
	if n := shape(runs[skip:], phoneShapes); n > 0 {
		return skip + n
	}
	return 0
}

// prefixed dice si las cifras que empiezan en el primero de runs llevan prefijo: + o 00.
func prefixed(m string, runs [][]int) bool {
	first := m[runs[0][0]:runs[0][1]]
	return strings.HasSuffix(strings.TrimRight(m[:runs[0][0]], "("), "+") || (strings.HasPrefix(first, "00") && len(first) > 2)
}

// phonePrefixedAt es phoneAt solo para los que llevan prefijo.
func phonePrefixedAt(m string, runs [][]int) int {
	if !prefixed(m, runs) {
		return 0
	}
	return phoneAt(m, runs)
}

// cardAt es phoneAt para tarjetas.
func cardAt(m string, runs [][]int) int {
	if n := shape(runs, cardShapes); n > 0 && luhn(m[runs[0][0]:runs[n-1][1]]) {
		return n
	}
	return 0
}

// digitSpans busca en una tira de cifras los trozos que son un dato: la tira
// entera si lo es, o los grupos que lo formen.
func digitSpans(m string, whole func(string) bool, at func(string, [][]int) int) [][2]int {
	if whole(m) {
		return [][2]int{{0, len(m)}}
	}
	var out [][2]int
	runs := reNumber().FindAllStringIndex(m, -1)
	for i := 0; i < len(runs); {
		n := at(m, runs[i:])
		if n == 0 {
			i++
			continue
		}
		start := runs[i][0]
		for start > 0 && (m[start-1] == '+' || m[start-1] == '(') {
			start--
		}
		out = append(out, [2]int{start, runs[i+n-1][1]})
		i += n
	}
	return out
}

// replaceDigits cambia por tag los datos de las tiras de cifras de s.
func replaceDigits(s string, whole func(string) bool, at func(string, [][]int) int, tag func(string) string) string {
	return reDigits().ReplaceAllStringFunc(s, func(m string) string {
		if len(digits(m)) < 9 {
			return m
		}
		var b strings.Builder
		last := 0
		for _, sp := range digitSpans(m, whole, at) {
			b.WriteString(m[last:sp[0]])
			b.WriteString(tag(m[sp[0]:sp[1]]))
			last = sp[1]
		}
		b.WriteString(m[last:])
		return b.String()
	})
}

// outsideISIN aplica f a lo que no son ISIN (el código de una acción o un
// fondo): las cifras de «DE0007164600» parecen un teléfono con prefijo 00.
func outsideISIN(s string, f func(string) string) string {
	var b strings.Builder
	last := 0
	for _, m := range reISIN().FindAllStringIndex(s, -1) {
		if !validISIN(s[m[0]:m[1]]) {
			continue
		}
		b.WriteString(f(s[last:m[0]]))
		b.WriteString(s[m[0]:m[1]])
		last = m[1]
	}
	b.WriteString(f(s[last:]))
	return b.String()
}

// validISIN comprueba la cifra de control: Luhn con las letras pasadas a
// números (A = 10… Z = 35).
func validISIN(m string) bool {
	var d []byte
	for _, r := range strings.ToUpper(m) {
		if r >= 'A' {
			d = strconv.AppendInt(d, int64(r-'A'+10), 10)
		} else {
			d = append(d, byte(r))
		}
	}
	return luhnSum(string(d))%10 == 0
}

// replaceIBAN cambia por tag los IBAN de s. La expresión se lleva también las
// palabras que haya detrás («… 1332 BBVA»): se prueba quitándolas de una en una.
func replaceIBAN(s string, tag func(string) string) string {
	var b strings.Builder
	for s != "" {
		loc := reIBAN().FindStringIndex(s)
		if loc == nil {
			break
		}
		start, end := loc[0], loc[1]
		for end > start && !validIBAN(s[start:end]) {
			end = start + max(strings.LastIndexAny(s[start:end], " -"), 0)
		}
		if end == start {
			// No lo es: se sigue por la palabra siguiente, que podría serlo.
			end = loc[1]
			if i := strings.IndexAny(s[start:loc[1]], " -"); i >= 0 {
				end = start + i + 1
			}
			b.WriteString(s[:end])
		} else {
			b.WriteString(s[:start])
			b.WriteString(tag(s[start:end]))
		}
		s = s[end:]
	}
	b.WriteString(s)
	return b.String()
}

// knownValue es un dato que ya tiene etiqueta en esta conversación.
type knownValue struct{ kind, value string }

// recognizable dice si un dato ya conocido se puede buscar tal cual en
// cualquier texto: tiene que ser largo y no una palabra o una fecha corriente.
func (k knownValue) recognizable() bool {
	if utf8.RuneCountInString(k.value) < 6 {
		return false
	}
	switch k.kind {
	case "ENLACE":
		return true
	case "CUMPLE":
		// Una fecha de hace poco sale en cualquier lista de gastos o de citas.
		return len(k.value) == 10 && k.value[:4] < time.Now().AddDate(-10, 0, 0).Format("2006")
	}
	return strings.ContainsAny(k.value, "0123456789@")
}

// replaceKnown cambia por tag los datos conocidos que aparezcan enteros en s.
// known va de más largo a más corto.
func replaceKnown(s string, known []knownValue, tag func(knownValue) string) string {
	for _, k := range known {
		if !strings.Contains(s, k.value) {
			continue
		}
		s = outsideTags(s, func(s string) string {
			var b strings.Builder
			last := 0
			for from := 0; ; {
				i := strings.Index(s[from:], k.value)
				if i < 0 {
					break
				}
				start, end := from+i, from+i+len(k.value)
				before, _ := utf8.DecodeLastRuneInString(s[:start])
				after, _ := utf8.DecodeRuneInString(s[end:])
				if wordRune(before) || wordRune(after) {
					_, n := utf8.DecodeRuneInString(s[start:])
					from = start + n
					continue
				}
				b.WriteString(s[last:start])
				b.WriteString(tag(k))
				last, from = end, end
			}
			b.WriteString(s[last:])
			return b.String()
		})
	}
	return s
}

func wordRune(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }

func sortKnown(known []knownValue) {
	slices.SortFunc(known, func(a, b knownValue) int {
		if d := len(b.value) - len(a.value); d != 0 {
			return d
		}
		return strings.Compare(a.kind+a.value, b.kind+b.value)
	})
}

// outsideTags aplica f a lo que no son etiquetas: lo ya oculto no se vuelve a
// tocar.
func outsideTags(s string, f func(string) string) string {
	tags := reHidden().FindAllStringIndex(s, -1)
	if tags == nil {
		return f(s)
	}
	var b strings.Builder
	last := 0
	for _, t := range tags {
		b.WriteString(f(s[last:t[0]]))
		b.WriteString(s[t[0]:t[1]])
		last = t[1]
	}
	b.WriteString(f(s[last:]))
	return b.String()
}

// Lo que un recorte no puede dejar a medias; tampoco una palabra, que cortada
// puede parecer una etiqueta.
var wholeSpans = []func() *regexp.Regexp{lazyRe(`[\p{L}\p{N}_]+`), reHidden, reLabel, reMaps, reEmail, reIBAN, reDNI, rePlate, reDigits}

// cutClean deja como mucho limit letras sin partir una etiqueta ni un dato: a
// medias, «TEL_12» sería el teléfono de otra persona y medio teléfono ya no se
// reconocería para ocultarlo.
func cutClean(s string, limit int) string {
	cut, n := len(s), 0
	for i := range s {
		if n == limit {
			cut = i
			break
		}
		n++
	}
	if cut == len(s) {
		return s
	}
	const around = 256 // de sobra: lo más largo son 34 letras y un correo
	lo, hi := max(cut-around, 0), min(cut+around, len(s))
	for lo > 0 && !utf8.RuneStart(s[lo]) {
		lo--
	}
	for hi < len(s) && !utf8.RuneStart(s[hi]) {
		hi++
	}
	for moved := true; moved; {
		moved = false
		for _, re := range wholeSpans {
			for _, m := range re().FindAllStringIndex(s[lo:hi], -1) {
				if lo+m[0] < cut && cut < lo+m[1] {
					cut, moved = lo+m[0], true
				}
			}
		}
	}
	return s[:cut]
}

// cutMarked es cutClean avisando de que falta texto.
func cutMarked(s string, limit int) string {
	if c := cutClean(s, limit); len(c) < len(s) {
		return c + "…(recortado)"
	}
	return s
}
