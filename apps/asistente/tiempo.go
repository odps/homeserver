package asistente

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"homeserver/platform/textx"
)

// Fechas dichas con palabras, pasadas a días de verdad con código: el modelo se equivoca al
// contar. Los días se suman con time.Date en Europe/Madrid, nunca de 24 en 24 horas.

// fecha es una expresión reconocida en un texto. Un día suelto tiene Desde == Hasta.
type fecha struct {
	Frase        string    // tal cual: «el segundo martes después de Reyes»
	Desde, Hasta time.Time // en Europe/Madrid; sin hora, a las 00:00
	ConHora      bool
	Otra         time.Time // la otra lectura posible, si es ambigua
	Nota         string    // por qué lo es, o qué se ha ajustado; para el modelo
}

// maxFechas son las que se dan de un mensaje.
const maxFechas = 10

// fechasEn busca en un texto las fechas relativas, contadas desde ref.
func fechasEn(texto string, ref time.Time) []fecha {
	ref = ref.In(madrid)
	l := lector{ws: palabrasDe(texto), ref: ref, hoy: medianoche(ref), madrugada: ref.Hour() < 5}
	var out []fecha
	for i := 0; i < len(l.ws) && len(out) < maxFechas; {
		f, n := l.lee(i)
		if n == 0 {
			i++
			continue
		}
		if m := l.sigue(i+n, "por la manana", "por la tarde", "por la noche", "a mediodia", "al mediodia"); m > 0 && !f.ConHora {
			n += m
		}
		if f.Hasta.IsZero() {
			f.Hasta = f.Desde
		}
		n += l.cambioDeHora(&f, i+n)
		f.Frase = texto[l.ws[i].ini:l.ws[i+n-1].fin]
		if !slices.ContainsFunc(out, func(o fecha) bool { return o.Frase == f.Frase }) {
			out = append(out, f)
		}
		i += n
	}
	return out
}

// palabra es un trozo del texto, sin tildes ni mayúsculas en f.
type palabra struct {
	f, cruda string
	ini, fin int
	corte    bool // hay puntuación entre la anterior y esta
	pegada   bool // es un número con algo detrás: «2x03», «5%», «20 €»
}

var rePalabra = lazyRe(`\d+(?:[/.:\-]\d+)*|\p{L}+`)

// erratas corrientes, de quien escribe deprisa en el móvil.
var erratas = map[string]string{"mnn": "manana", "mnna": "manana", "mna": "manana", "mana": "manana", "mannana": "manana", "manyana": "manana", "mañn": "manana",
	"pasao": "pasado", "pasdo": "pasado", "lune": "lunes", "marte": "martes", "miercole": "miercoles", "miercols": "miercoles", "mierc": "miercoles",
	"juebes": "jueves", "juevs": "jueves", "jueve": "jueves", "biernes": "viernes", "vierne": "viernes", "viernse": "viernes", "savado": "sabado", "sabdo": "sabado",
	"dgo": "domingo", "domigo": "domingo", "findes": "finde", "q": "que", "k": "que", "prox": "proximo", "semna": "semana", "smana": "semana", "bieen": "viene", "vien": "viene",
	"primera": "primer", "primero": "primer", "tercera": "tercer", "tercero": "tercer", "segunda": "segundo", "cuarta": "cuarto", "ultima": "ultimo", "proxima": "proximo", "setiembre": "septiembre", "sept": "septiembre", "asta": "hasta"}

func palabrasDe(texto string) []palabra {
	var out []palabra
	last := 0
	for _, m := range rePalabra().FindAllStringIndex(texto, 2000) {
		w := palabra{cruda: strings.ToLower(texto[m[0]:m[1]]), ini: m[0], fin: m[1], corte: strings.ContainsAny(texto[last:m[0]], ".,;:!?()\n")}
		w.f = textx.Fold(w.cruda)
		if r, ok := erratas[w.f]; ok {
			w.f = r
		}
		if w.f[0] >= '0' && w.f[0] <= '9' {
			rest := texto[m[1]:]
			w.pegada = strings.HasPrefix(rest, "%") || strings.HasPrefix(strings.TrimLeft(rest, " "), "€") || rest != "" && (rest[0] >= 'a' && rest[0] <= 'z' || rest[0] >= 'A' && rest[0] <= 'Z') || strings.HasPrefix(rest, "º") || strings.HasPrefix(rest, "ª")
		}
		out, last = append(out, w), m[1]
	}
	return out
}

func medianoche(t time.Time) time.Time {
	t = t.In(madrid)
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, madrid)
}

func masDias(t time.Time, n int) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day()+n, 0, 0, 0, 0, madrid)
}

// masMeses cae en el último día si ese mes no llega: 31 de enero y un mes, 28 de febrero.
func masMeses(t time.Time, n int) (d time.Time, ajustado bool) {
	first := time.Date(t.Year(), t.Month()+time.Month(n), 1, 0, 0, 0, 0, madrid)
	last := finDeMes(first).Day()
	return masDias(first, min(t.Day(), last)-1), t.Day() > last
}

func finDeMes(t time.Time) time.Time { return time.Date(t.Year(), t.Month()+1, 0, 0, 0, 0, 0, madrid) }

// lunesDe es el lunes de la semana de t.
func lunesDe(t time.Time) time.Time { return masDias(t, -(int(t.Weekday())+6)%7) }

type lector struct {
	ws        []palabra
	ref, hoy  time.Time
	madrugada bool // antes de las 5: «mañana» puede ser el día que empieza al despertar
}

// w es la palabra i, o vacía.
func (l lector) w(i int) string {
	if i < 0 || i >= len(l.ws) {
		return ""
	}
	return l.ws[i].f
}

// es dice cuántas palabras ocupa en i la frase que encaje (0, ninguna). La primera puede
// venir tras una coma; las demás, no.
func (l lector) es(i int, frases ...string) int {
	for _, f := range frases {
		parts := strings.Fields(f)
		ok := true
		for k, p := range parts {
			if l.w(i+k) != p || (k > 0 && l.ws[i+k].corte) {
				ok = false
				break
			}
		}
		if ok {
			return len(parts)
		}
	}
	return 0
}

// sigue es es para lo que continúa una frase: tampoco vale tras una coma.
func (l lector) sigue(i int, frases ...string) int {
	if i >= len(l.ws) || i > 0 && l.ws[i].corte {
		return 0
	}
	return l.es(i, frases...)
}

var diasSemana = map[string]time.Weekday{"domingo": 0, "lunes": 1, "martes": 2, "miercoles": 3, "jueves": 4, "viernes": 5, "sabado": 6}

var mesesNombre = map[string]time.Month{"enero": 1, "febrero": 2, "marzo": 3, "abril": 4, "mayo": 5, "junio": 6, "julio": 7, "agosto": 8, "septiembre": 9, "octubre": 10, "noviembre": 11, "diciembre": 12}

var numeros = map[string]int{"un": 1, "una": 1, "uno": 1, "dos": 2, "tres": 3, "cuatro": 4, "cinco": 5, "seis": 6, "siete": 7, "ocho": 8, "nueve": 9, "diez": 10, "once": 11, "doce": 12, "quince": 15, "veinte": 20, "treinta": 30, "cuarenta": 40, "cincuenta": 50}

var ordinales = map[string]int{"primer": 1, "segundo": 2, "tercer": 3, "cuarto": 4, "quinto": 5, "ultimo": -1}

var unidades = map[string]string{"dia": "dia", "dias": "dia", "semana": "semana", "semanas": "semana", "mes": "mes", "meses": "mes", "ano": "ano", "anos": "ano",
	"quincena": "quincena", "hora": "hora", "horas": "hora", "h": "hora", "minuto": "minuto", "minutos": "minuto", "min": "minuto", "finde": "finde"}

// numero lee «3», «tres», «un par de» o «media» (0,5) en i.
func (l lector) numero(i int) (float64, int) {
	switch w := l.w(i); {
	case l.es(i, "un par de") > 0:
		return 2, 3
	case w == "media" || w == "medio":
		return 0.5, 1
	case w == "":
		return 0, 0
	default:
		if n, ok := numeros[w]; ok {
			return float64(n), 1
		}
		if n, err := strconv.Atoi(w); err == nil && n > 0 && n < 1000 && !l.ws[i].pegada {
			return float64(n), 1
		}
	}
	return 0, 0
}

// cantidad lee «tres semanas» en i.
func (l lector) cantidad(i int) (n float64, unit string, used int) {
	n, k := l.numero(i)
	if k == 0 {
		if l.w(i) == "quincena" { // «en quincena» no se dice, pero «una quincena» ya lleva número
			return 0, "", 0
		}
		return 0, "", 0
	}
	if m := l.sigue(i+k, "fines de semana", "fin de semana"); m > 0 {
		return n, "finde", k + m
	}
	u, ok := unidades[l.w(i+k)]
	if !ok || l.ws[i+k].corte || (n == 0.5 && u != "hora") {
		return 0, "", 0
	}
	used = k + 1
	if m := l.sigue(i+used, "y media"); m > 0 && u == "hora" {
		n, used = n+0.5, used+m
	}
	return n, u, used
}

// suma cuenta n unidades desde t (hacia atrás, con n negativo).
func (l lector) suma(t time.Time, n float64, unit string) fecha {
	k := int(n)
	switch unit {
	case "semana":
		return fecha{Desde: masDias(t, 7*k)}
	case "quincena":
		return fecha{Desde: masDias(t, 14*k)}
	case "mes", "ano":
		if unit == "ano" {
			k *= 12
		}
		d, fixed := masMeses(t, k)
		f := fecha{Desde: d}
		if fixed {
			f.Nota = "ese mes no tiene ese día: es el último"
		}
		return f
	case "finde":
		sab := masDias(lunesDe(t), 5+7*k)
		if k > 0 && t.Weekday() >= 1 && t.Weekday() <= 5 {
			sab = masDias(sab, -7)
		}
		return fecha{Desde: sab, Hasta: masDias(sab, 1)}
	case "hora", "minuto":
		d := time.Duration(n * float64(time.Hour))
		if unit == "minuto" {
			d /= 60
		}
		return fecha{Desde: l.ref.Add(d), ConHora: true} // duración de verdad, también al cambiar la hora
	}
	if k == 15 || k == -15 {
		return fecha{Desde: masDias(t, k/15*14), Nota: "«quince días» son dos semanas"}
	}
	return fecha{Desde: masDias(t, k)}
}

// Verbos en pasado: con ellos, «el jueves» es el que ya pasó. Los que sin tilde se confunden
// con otra forma («pague») no cuentan tras «que».
var pasados = []string{"fui", "fue", "fuimos", "estuve", "estuvo", "estuvimos", "hice", "hizo", "hicimos", "tuve", "tuvo", "tuvimos", "dije", "dijo", "puse", "puso", "vine", "vino", "vimos",
	"vi", "vio", "di", "dio", "comi", "comimos", "sali", "corri", "dormi", "gaste", "pague", "compre", "entrene", "desayune", "cene", "gastamos", "hacia", "era", "estaba", "costo", "gano", "ganaron", "habia", "pese", "nade", "hicieron", "dijeron"}

func (l lector) enPasado(i, n int, conHe bool) bool {
	is := func(k int) bool {
		w := l.ws[k]
		if conHe && (w.f == "he" || w.f == "ha" || w.f == "hemos" || w.f == "han") {
			return true
		}
		if slices.Contains(pasados, w.f) && (w.f != w.cruda || l.w(k-1) != "que") {
			return true
		}
		future := strings.HasSuffix(w.cruda, "aré") || strings.HasSuffix(w.cruda, "eré") || strings.HasSuffix(w.cruda, "iré")
		return len(w.cruda) > 4 && w.f != "quede" && (strings.HasSuffix(w.cruda, "é") && !future || strings.HasSuffix(w.cruda, "ó") || strings.HasSuffix(w.f, "aron") || strings.HasSuffix(w.f, "ieron") || strings.HasSuffix(w.f, "aste"))
	}
	for k := i - 1; k >= 0 && k >= i-6; k-- {
		if is(k) {
			return true
		}
		if l.ws[k].corte {
			break
		}
	}
	for k := i + n; k < len(l.ws) && k < i+n+6 && !l.ws[k].corte; k++ {
		if is(k) {
			return true
		}
	}
	return false
}

const (
	notaMadrugada = "es de madrugada: puede ser el día que empieza al despertar o el siguiente"
	notaOtroDia   = "el día de la semana no coincide con la fecha: pregunta cuál es"
)

// lee reconoce la expresión que empiece en i y dice cuántas palabras ocupa; 0, ninguna.
func (l lector) lee(i int) (fecha, int) {
	for _, f := range []func(int) (fecha, int){l.numerica, l.cercana, l.haceDentro, l.trasFiesta, l.finde, l.conOrdinal, l.fiestaSola, l.tramoDeMes, l.semanaMes, l.semanaDia, l.diaDelMes} {
		if d, n := f(i); n > 0 {
			return d, n
		}
	}
	return fecha{}, 0
}

// numerica: 2026-11-06, 6/11, 6/11/2026.
func (l lector) numerica(i int) (fecha, int) {
	w := l.w(i)
	if len(w) == 10 && w[4] == '-' {
		if t, err := time.ParseInLocation("2006-01-02", w, madrid); err == nil {
			return fecha{Desde: t}, 1
		}
	}
	p := strings.Split(w, "/")
	if len(p) < 2 || len(p) > 3 || l.ws[i].pegada {
		return fecha{}, 0
	}
	d, _ := strconv.Atoi(p[0])
	m, _ := strconv.Atoi(p[1])
	y := 0
	if len(p) == 3 {
		if y, _ = strconv.Atoi(p[2]); y < 100 {
			y += 2000
		}
	}
	if d < 1 || d > 31 || m < 1 || m > 12 || len(p) == 2 && len(p[1]) == 1 && (l.w(i+1) == "de" || d < 5) { // «1/2 de leche»
		return fecha{}, 0
	}
	f, ok := l.diaDe(d, time.Month(m), y, l.enPasado(i, 1, false))
	if !ok {
		return fecha{}, 0
	}
	return f, 1
}

// cercana: hoy, ayer, anoche, mañana, pasado mañana, esta tarde.
func (l lector) cercana(i int) (fecha, int) {
	day, n := 0, 0
	switch {
	case l.es(i, "pasado manana") > 0:
		day, n = 2, 2
	case l.w(i) == "pasado" && l.w(i-1) == "o" && l.w(i-2) == "manana":
		day, n = 2, 1
	case l.es(i, "antes de ayer") > 0:
		day, n = -2, 3
	case l.es(i, "anteayer", "antier", "antesdeayer") > 0:
		day, n = -2, 1
	case l.es(i, "ayer noche") > 0:
		return fecha{Desde: masDias(l.hoy, -1)}, 2
	case l.w(i) == "anoche":
		return fecha{Desde: masDias(l.hoy, -1), Nota: "la noche pasada"}, 1
	case l.w(i) == "ayer":
		day, n = -1, 1
	case l.es(i, "esta noche") > 0:
		f := fecha{Desde: l.hoy}
		if l.madrugada {
			f.Nota = "la noche que está en curso"
		}
		return f, 2
	case l.es(i, "esta manana", "esta tarde", "este mediodia") > 0:
		return fecha{Desde: l.hoy}, 2
	case l.w(i) == "hoy":
		day, n = 0, 1
	case l.w(i) == "manana" && l.w(i-1) != "la" && l.w(i-1) != "una" && l.w(i-1) != "cada" && l.w(i-1) != "toda":
		day, n = 1, 1
	default:
		return fecha{}, 0
	}
	f := fecha{Desde: masDias(l.hoy, day)}
	if l.madrugada {
		switch {
		case day > 0:
			f.Desde, f.Otra, f.Nota = masDias(l.hoy, day-1), f.Desde, notaMadrugada
		case day == 0 && l.enPasado(i, n, true):
			f.Desde, f.Nota = masDias(l.hoy, -1), "es de madrugada y habla del día que acaba: al apuntarlo pasa esta fecha, y di qué día es"
		case day < 0:
			f.Otra, f.Nota = masDias(f.Desde, -1), "es de madrugada: puede ser un día antes"
		}
	}
	// «mañana jueves»: el día de la semana quita la duda, o avisa de un despiste.
	if wd, ok := diasSemana[l.w(i+n)]; ok && !l.ws[i+n].corte {
		n++
		switch {
		case f.Desde.Weekday() == wd:
			f.Otra, f.Nota = time.Time{}, ""
		case !f.Otra.IsZero() && f.Otra.Weekday() == wd:
			f.Desde, f.Otra, f.Nota = f.Otra, time.Time{}, ""
		default:
			f.Nota = notaOtroDia
		}
	}
	return f, n
}

// haceDentro: hace tres días, hace dos jueves, dentro de un mes, en media hora, dos semanas después.
func (l lector) haceDentro(i int) (fecha, int) {
	if l.w(i) == "hace" {
		n, k := l.numero(i + 1)
		if k == 0 || l.ws[i+1].corte {
			return fecha{}, 0
		}
		if wd, ok := diasSemana[l.w(i+1+k)]; ok && n >= 1 {
			back := (int(l.hoy.Weekday())-int(wd)+7)%7 + 7*(int(n)-1)
			if l.hoy.Weekday() == wd {
				back += 7 // el de hoy no cuenta
			}
			return fecha{Desde: masDias(l.hoy, -back)}, k + 2
		}
		if n, u, used := l.cantidad(i + 1); used > 0 {
			return l.suma(l.hoy, -n, u), used + 1
		}
		return fecha{}, 0
	}
	if m := l.es(i, "dentro de", "de aqui a", "de aqui en", "en"); m > 0 {
		n, u, used := l.cantidad(i + m)
		// «5 km en 28 minutos», «he tardado… en dos horas»: cuánto, no cuándo.
		if used == 0 || l.w(i) == "en" && (l.w(i-1) == "km" || l.w(i-1) == "kilometros" || l.enPasado(i, m+used, true)) {
			return fecha{}, 0
		}
		return l.suma(l.hoy, n, u), m + used
	}
	if n, u, used := l.cantidad(i); used > 0 {
		if m := l.sigue(i+used, "despues", "mas tarde"); m > 0 && l.w(i+used+m) != "de" && l.w(i+used+m) != "del" {
			return l.suma(l.hoy, n, u), used + m
		}
	}
	return fecha{}, 0
}

// trasFiesta: dos días antes de Navidad, el día después de Reyes, la semana después de Reyes.
func (l lector) trasFiesta(i int) (fecha, int) {
	start := i
	if a := l.w(i); a == "el" || a == "la" {
		i++
	}
	n, u, used := l.cantidad(i)
	if used == 0 {
		if n, u, used = 1, unidades[l.w(i)], 1; u != "dia" && u != "semana" {
			return fecha{}, 0
		}
	}
	i += used
	sign := 1.0
	switch {
	case l.sigue(i, "antes de", "antes del", "anterior a") > 0:
		sign = -1
	case l.sigue(i, "despues de", "despues del", "siguiente a") > 0:
	default:
		return fecha{}, 0
	}
	i += 2
	anchor, k := l.ancla(i)
	if k == 0 {
		return fecha{}, 0
	}
	from := anchor.Desde
	if sign > 0 {
		from = anchor.Hasta
	}
	if u == "hora" || u == "minuto" {
		return fecha{}, 0
	}
	f := l.suma(from, sign*n, u)
	if u == "semana" && used == 1 && start != i { // «la semana después de Reyes»: entera
		f.Desde = lunesDe(f.Desde)
		f.Hasta = masDias(f.Desde, 6)
	}
	return f, i + k - start
}

// ancla es una fiesta o un día con su mes, con Hasta puesto.
func (l lector) ancla(i int) (fecha, int) {
	f, k := l.fiestaSola(i)
	if k == 0 {
		if f, k = l.diaDelMes(i); k > 0 && f.Nota == notaDiaDelMes {
			k = 0
		}
		if n, ok := numeros[l.w(i)]; k == 0 && (ok || l.w(i) != "") { // «después del 5 de marzo»: el «del» ya se ha leído
			if !ok {
				n, _ = strconv.Atoi(l.w(i))
			}
			if m, isMonth := mesesNombre[l.w(i+2)]; isMonth && l.sigue(i+1, "de") > 0 && n > 0 {
				if d, ok := l.diaDe(n, m, 0, false); ok {
					f, k = d, 3
				}
			}
		}
	}
	if f.Hasta.IsZero() {
		f.Hasta = f.Desde
	}
	return f, k
}

func (l lector) finde(i int) (fecha, int) {
	n, next, last, this := 0, false, false, false
	switch l.w(i) {
	case "el", "este", "al", "del", "proximo", "ese":
		n, this, next = 1, l.w(i) == "este", l.w(i) == "proximo"
		if l.w(i+1) == "proximo" {
			n, next = 2, true
		} else if l.w(i+1) == "pasado" {
			n, last = 2, true
		}
	}
	k := l.es(i+n, "finde", "fin de semana")
	if k == 0 || l.w(i) == "cada" || l.w(i-1) == "cada" || l.w(i-1) == "los" {
		return fecha{}, 0
	}
	n += k
	if m := l.sigue(i+n, "que viene", "proximo", "siguiente"); m > 0 {
		n, next = n+m, true
	} else if m := l.sigue(i+n, "pasado"); m > 0 {
		n, last = n+m, true
	}
	sab := masDias(lunesDe(l.hoy), 5) // el de esta semana, que es el actual si ya es sábado o domingo
	weekend := l.hoy.Weekday() == 0 || l.hoy.Weekday() == 6
	f := fecha{Desde: sab}
	switch {
	case last || !next && !this && !weekend && l.enPasado(i, n, false):
		f.Desde = masDias(sab, -7)
	case next && weekend:
		f.Desde = masDias(sab, 7)
	case next && l.hoy.Weekday() == 5:
		f.Otra, f.Nota = masDias(sab, 7), "dicho en viernes, puede ser este fin de semana o el siguiente"
	}
	f.Hasta = masDias(f.Desde, 1)
	return f, n
}

// conOrdinal: el segundo martes de enero, el último viernes de mes, el martes después de Reyes.
func (l lector) conOrdinal(i int) (fecha, int) {
	n := 0
	if a := l.w(i); a == "el" || a == "al" || a == "del" {
		n = 1
	}
	ord, said := ordinales[l.w(i+n)]
	if said {
		n++
	} else {
		ord = 1
	}
	wd, ok := diasSemana[l.w(i+n)]
	if !ok || l.w(i-1) == "cada" {
		return fecha{}, 0
	}
	n++
	if m := l.sigue(i+n, "despues de", "despues del", "antes de", "antes del", "tras"); m > 0 {
		before := l.w(i+n) == "antes"
		a, k := l.ancla(i + n + m)
		if k == 0 {
			return fecha{}, 0
		}
		if before {
			back := (int(a.Desde.Weekday()) - int(wd) + 7) % 7
			if back == 0 {
				back = 7
			}
			return fecha{Desde: masDias(a.Desde, -back-7*(max(ord, 1)-1))}, n + m + k
		}
		ahead := (int(wd) - int(a.Hasta.Weekday()) + 7) % 7
		if ahead == 0 {
			ahead = 7
		}
		return fecha{Desde: masDias(a.Hasta, ahead+7*(max(ord, 1)-1))}, n + m + k
	}
	if !said {
		return fecha{}, 0
	}
	in := func(first time.Time) (time.Time, bool) {
		if ord < 0 {
			last := finDeMes(first)
			return masDias(last, -((int(last.Weekday()) - int(wd) + 7) % 7)), true
		}
		d := masDias(first, (int(wd)-int(first.Weekday())+7)%7+7*(ord-1))
		return d, d.Month() == first.Month()
	}
	thisMonth := time.Date(l.hoy.Year(), l.hoy.Month(), 1, 0, 0, 0, 0, madrid)
	if m := l.sigue(i+n, "del mes que viene", "del proximo mes"); m > 0 {
		d, ok := in(masDias(finDeMes(l.hoy), 1))
		if !ok {
			return fecha{}, 0
		}
		return fecha{Desde: d}, n + m
	}
	past := l.enPasado(i, n, false)
	if m := l.sigue(i+n, "de este mes", "del mes", "de mes"); m > 0 {
		d, ok := in(thisMonth)
		if (!ok || d.Before(l.hoy)) && !past && l.w(i+n+1) != "este" {
			d, ok = in(masDias(finDeMes(l.hoy), 1))
		}
		if !ok {
			return fecha{}, 0
		}
		return fecha{Desde: d}, n + m
	}
	month, ok := mesesNombre[l.w(i+n+1)]
	if !ok || l.sigue(i+n, "de") == 0 {
		return fecha{}, 0
	}
	n += 2
	year, k := l.ano(i + n)
	years := []int{year}
	if k == 0 {
		y := l.hoy.Year()
		if years = []int{y, y + 1}; past {
			years = []int{y, y - 1}
		}
	}
	for _, y := range years {
		d, ok := in(time.Date(y, month, 1, 0, 0, 0, 0, madrid))
		if ok && (k > 0 || past && d.Before(l.hoy) || !past && !d.Before(l.hoy)) {
			return fecha{Desde: d}, n + k
		}
	}
	return fecha{}, 0
}

// ano: «de 2027», «del 2027», «del año que viene».
func (l lector) ano(i int) (int, int) {
	if m := l.sigue(i, "del ano que viene", "del proximo ano"); m > 0 {
		return l.hoy.Year() + 1, m
	}
	if m := l.sigue(i, "de este ano"); m > 0 {
		return l.hoy.Year(), m
	}
	if l.sigue(i, "de", "del") > 0 {
		if y, err := strconv.Atoi(l.w(i + 1)); err == nil && y >= 1900 && y < 2200 {
			return y, 2
		}
	}
	return 0, 0
}

func fija(m time.Month, d int) func(int) (time.Time, time.Time) {
	return func(y int) (time.Time, time.Time) {
		t := time.Date(y, m, d, 0, 0, 0, 0, madrid)
		return t, t
	}
}

func desdePascua(from, to int) func(int) (time.Time, time.Time) {
	return func(y int) (time.Time, time.Time) { p := pascua(y); return masDias(p, from), masDias(p, to) }
}

// pascua es el domingo de Pascua (Meeus, Jones y Butcher).
func pascua(y int) time.Time {
	a, b, c := y%19, y/100, y%100
	d, e := b/4, b%4
	g := (8*b + 13) / 25
	h := (19*a + b - d - g + 15) % 30
	i, k := c/4, c%4
	r := (32 + 2*e + 2*i - h - k) % 7
	m := (a + 11*h + 19*r) / 433
	month := (h + r - 7*m + 90) / 25
	return time.Date(y, time.Month(month), (h+r-7*m+33*month+19)%32, 0, 0, 0, 0, madrid)
}

var fiestas = []struct {
	names []string
	in    func(year int) (time.Time, time.Time)
}{
	{[]string{"noche de reyes"}, fija(1, 5)},
	{[]string{"reyes", "dia de reyes", "los reyes"}, fija(1, 6)},
	{[]string{"san valentin"}, fija(2, 14)},
	{[]string{"fallas"}, func(y int) (time.Time, time.Time) {
		return time.Date(y, 3, 15, 0, 0, 0, 0, madrid), time.Date(y, 3, 19, 0, 0, 0, 0, madrid)
	}},
	{[]string{"san jose", "dia del padre"}, fija(3, 19)},
	{[]string{"semana santa"}, desdePascua(-7, 0)},
	{[]string{"jueves santo"}, desdePascua(-3, -3)},
	{[]string{"viernes santo"}, desdePascua(-2, -2)},
	{[]string{"domingo de pascua", "domingo de resurreccion"}, desdePascua(0, 0)},
	{[]string{"lunes de pascua"}, desdePascua(1, 1)},
	{[]string{"dia del trabajo", "dia del trabajador", "primero de mayo", "primer de mayo"}, fija(5, 1)},
	{[]string{"dia de la madre"}, func(y int) (time.Time, time.Time) {
		t := time.Date(y, 5, 1, 0, 0, 0, 0, madrid)
		t = masDias(t, (7-int(t.Weekday()))%7)
		return t, t
	}},
	{[]string{"noche de san juan"}, fija(6, 23)},
	{[]string{"san juan"}, fija(6, 24)},
	{[]string{"dia de la hispanidad", "la hispanidad", "el pilar"}, fija(10, 12)},
	{[]string{"halloween"}, fija(10, 31)},
	{[]string{"todos los santos"}, fija(11, 1)},
	{[]string{"black friday"}, func(y int) (time.Time, time.Time) { // el viernes tras el cuarto jueves
		t := time.Date(y, 11, 1, 0, 0, 0, 0, madrid)
		t = masDias(t, (4-int(t.Weekday())+7)%7+22)
		return t, t
	}},
	{[]string{"dia de la constitucion", "la constitucion"}, fija(12, 6)},
	{[]string{"la inmaculada"}, fija(12, 8)},
	{[]string{"nochebuena"}, fija(12, 24)},
	{[]string{"dia de navidad", "navidad"}, fija(12, 25)},
	{[]string{"nochevieja", "fin de ano"}, fija(12, 31)},
	{[]string{"ano nuevo"}, fija(1, 1)},
}

func (l lector) fiestaSola(i int) (fecha, int) {
	n := 0
	if a := l.w(i); a == "el" || a == "la" || a == "en" || a == "del" || a == "al" || a == "esta" {
		n = 1
	}
	for _, h := range fiestas {
		at, k := n, l.es(i+n, h.names...)
		if k == 0 && n == 1 { // «la Constitución», «el Pilar»
			at, k = 0, l.es(i, h.names...)
		}
		if k == 0 {
			continue
		}
		k += at
		y := l.hoy.Year()
		if year, m := l.ano(i + k); m > 0 {
			from, to := h.in(year)
			return fecha{Desde: from, Hasta: to}, k + m
		}
		last := l.sigue(i+k, "pasada", "pasado")
		from, to := h.in(y)
		if last > 0 || l.enPasado(i, k, false) {
			if from.After(l.hoy) {
				from, to = h.in(y - 1)
			}
		} else if to.Before(l.hoy) {
			from, to = h.in(y + 1)
		}
		return fecha{Desde: from, Hasta: to}, k + last
	}
	return fecha{}, 0
}

// tramoDeMes: a primeros de mes, a mediados de marzo, a finales del mes que viene.
func (l lector) tramoDeMes(i int) (fecha, int) {
	n := 0
	if a := l.w(i); a == "a" || a == "para" {
		n = 1
	}
	part := l.w(i + n)
	switch part {
	case "primeros", "principios":
		part = "primeros"
	case "mediados":
	case "finales", "final", "fines", "fin", "ultimos":
		part = "finales"
	default:
		return fecha{}, 0
	}
	n++
	first := time.Date(l.hoy.Year(), l.hoy.Month(), 1, 0, 0, 0, 0, madrid)
	in := func(first time.Time) fecha {
		switch part {
		case "primeros":
			return fecha{Desde: first, Hasta: masDias(first, 4)}
		case "mediados":
			return fecha{Desde: masDias(first, 12), Hasta: masDias(first, 16)}
		}
		end := finDeMes(first)
		return fecha{Desde: masDias(end, -4), Hasta: end}
	}
	past := l.enPasado(i, n, false)
	if m := l.sigue(i+n, "del mes que viene", "de mes que viene", "del proximo mes"); m > 0 {
		return in(masDias(finDeMes(l.hoy), 1)), n + m
	}
	if m := l.sigue(i+n, "de este mes"); m > 0 {
		return in(first), n + m
	}
	if m := l.sigue(i+n, "de mes", "del mes"); m > 0 {
		f := in(first)
		if f.Hasta.Before(l.hoy) && !past {
			f = in(masDias(finDeMes(l.hoy), 1))
		} else if f.Desde.After(l.hoy) && past {
			f = in(masDias(first, -1).AddDate(0, 0, 1-masDias(first, -1).Day()))
		}
		return f, n + m
	}
	month, ok := mesesNombre[l.w(i+n+1)]
	if !ok || l.sigue(i+n, "de") == 0 {
		return fecha{}, 0
	}
	f := in(time.Date(l.hoy.Year(), month, 1, 0, 0, 0, 0, madrid))
	if f.Hasta.Before(l.hoy) && !past {
		f = in(time.Date(l.hoy.Year()+1, month, 1, 0, 0, 0, 0, madrid))
	} else if f.Desde.After(l.hoy) && past {
		f = in(time.Date(l.hoy.Year()-1, month, 1, 0, 0, 0, 0, madrid))
	}
	return f, n + 2
}

// semanaMes: esta semana, la semana que viene, el mes pasado, en marzo.
func (l lector) semanaMes(i int) (fecha, int) {
	week := func(k int) fecha { m := masDias(lunesDe(l.hoy), 7*k); return fecha{Desde: m, Hasta: masDias(m, 6)} }
	month := func(k int) fecha {
		m := time.Date(l.hoy.Year(), l.hoy.Month()+time.Month(k), 1, 0, 0, 0, 0, madrid)
		return fecha{Desde: m, Hasta: finDeMes(m)}
	}
	year := func(k int) fecha {
		return fecha{Desde: time.Date(l.hoy.Year()+k, 1, 1, 0, 0, 0, 0, madrid), Hasta: time.Date(l.hoy.Year()+k, 12, 31, 0, 0, 0, 0, madrid)}
	}
	for _, x := range []struct {
		unit   string
		in     func(int) fecha
		art, e string
	}{{"semana", week, "la", "esta"}, {"mes", month, "el", "este"}, {"ano", year, "el", "este"}} {
		if m := l.es(i, x.e+" "+x.unit); m > 0 {
			return x.in(0), m
		}
		if m := l.es(i, x.art+" "+x.unit+" que viene", x.art+" proximo "+x.unit, x.art+" "+x.unit+" proximo", x.unit+" que viene", "proximo "+x.unit); m > 0 {
			return x.in(1), m
		}
		if m := l.es(i, x.art+" "+x.unit+" pasada", x.art+" "+x.unit+" pasado", x.art+" pasada "+x.unit, x.art+" pasado "+x.unit); m > 0 {
			return x.in(-1), m
		}
	}
	if m, ok := mesesNombre[l.w(i+1)]; ok && (l.w(i) == "en" || l.w(i) == "para" || l.w(i) == "este") && !l.ws[i+1].corte {
		first := time.Date(l.hoy.Year(), m, 1, 0, 0, 0, 0, madrid)
		y, k := l.ano(i + 2)
		switch {
		case k > 0:
			first = time.Date(y, m, 1, 0, 0, 0, 0, madrid)
		case l.enPasado(i, 2, false):
			if first.After(l.hoy) {
				first = time.Date(l.hoy.Year()-1, m, 1, 0, 0, 0, 0, madrid)
			}
		case finDeMes(first).Before(l.hoy):
			first = time.Date(l.hoy.Year()+1, m, 1, 0, 0, 0, 0, madrid)
		}
		return fecha{Desde: first, Hasta: finDeMes(first)}, 2 + k
	}
	return fecha{}, 0
}

// semanaDia: el jueves, este viernes, el lunes que viene, el martes de la semana que viene.
func (l lector) semanaDia(i int) (fecha, int) {
	n, this, last := 0, false, false
	switch l.w(i) {
	case "los", "cada", "todos":
		return fecha{}, 0 // costumbre, no un día
	case "el", "al", "del", "este", "ese", "proximo", "pasado":
		n, this, last = 1, l.w(i) == "este", l.w(i) == "pasado"
		if w := l.w(i + 1); w == "proximo" || w == "pasado" {
			n, last = 2, w == "pasado"
		}
	}
	wd, ok := diasSemana[l.w(i+n)]
	if !ok || n > 0 && l.ws[i+n].corte || n == 0 && slices.Contains([]string{"los", "cada", "todos"}, l.w(i-1)) {
		return fecha{}, 0
	}
	n++
	idx := (int(wd) + 6) % 7
	monday := lunesDe(l.hoy)
	for k, frases := range map[int][]string{1: {"de la semana que viene", "de la proximo semana", "de la semana proximo"}, 0: {"de esta semana"}, -1: {"de la semana pasada"}} {
		if m := l.sigue(i+n, frases...); m > 0 {
			return fecha{Desde: masDias(monday, idx+7*k)}, n + m
		}
	}
	// «jueves 5», «jueves 5 de noviembre».
	at := i + n
	if l.sigue(at, "dia") > 0 {
		at++
	}
	if d, err := strconv.Atoi(l.w(at)); err == nil && d >= 1 && d <= 31 && !l.ws[at].corte && !l.ws[at].pegada {
		m, withMonth := mesesNombre[l.w(at+2)]
		withMonth = withMonth && l.sigue(at+1, "de") > 0
		if withMonth {
			y, k := l.ano(at + 3)
			if f, ok := l.diaDe(d, m, y, l.enPasado(i, at+3+k-i, false)); ok {
				if f.Desde.Weekday() != wd {
					f.Nota = notaOtroDia
				}
				return f, at + 3 + k - i
			}
		} else if f, ok := l.diaSuelto(d, l.enPasado(i, at+1-i, false)); ok && f.Desde.Weekday() == wd {
			f.Otra, f.Nota = time.Time{}, ""
			return f, at + 1 - i
		}
	}
	if m := l.sigue(i+n, "pasado"); m > 0 && l.w(i+n+1) != "manana" {
		n, last = n+m, true
	}
	ahead := (int(wd) - int(l.hoy.Weekday()) + 7) % 7
	next := l.sigue(i+n, "que viene", "proximo", "siguiente")
	n += next
	if last || next == 0 && !this && l.enPasado(i, n, false) {
		if ahead == 0 {
			ahead = 7
		}
		if ahead -= 7; ahead == 0 {
			ahead = -7
		}
		return fecha{Desde: masDias(l.hoy, ahead)}, n
	}
	if ahead == 0 {
		if next == 0 && (this || l.madrugada) {
			return fecha{Desde: l.hoy, Otra: masDias(l.hoy, 7), Nota: "hoy es ese día de la semana: puede ser hoy o el siguiente"}, n
		}
		ahead = 7
	}
	return fecha{Desde: masDias(l.hoy, ahead)}, n
}

const notaDiaDelMes = "si se refiere a un día del mes"

// diaDelMes: el 5 de marzo, el día 5, el 31, del 3 al 7 de marzo.
func (l lector) diaDelMes(i int) (fecha, int) {
	n, day := 0, false
	if a := l.w(i); a == "el" || a == "al" || a == "del" {
		n = 1
	}
	if l.w(i+n) == "dia" {
		n, day = n+1, true
	}
	d, k := l.numero(i + n)
	if k != 1 || d != float64(int(d)) || d > 31 || n > 0 && l.ws[i+n].corte {
		return fecha{}, 0
	}
	digits := l.w(i + n)[0] <= '9'
	n++
	to := 0
	if l.w(i) == "del" && l.sigue(i+n, "al") > 0 {
		if t, kk := l.numero(i + n + 1); kk == 1 && t <= 31 && t > d {
			to, n = int(t), n+2
		}
	}
	past := l.enPasado(i, n, false)
	month, ok := mesesNombre[l.w(i+n+1)]
	var f fecha
	switch m := l.sigue(i+n, "del mes que viene", "del proximo mes"); {
	case ok && l.sigue(i+n, "de") > 0:
		y, k := l.ano(i + n + 2)
		if f, ok = l.diaDe(int(d), month, y, past); !ok {
			return fecha{}, 0
		}
		n += 2 + k
	case n == 1 || !digits || !day && (l.w(i+n) == "de" || l.w(i+n) == "del" || unidades[l.w(i+n)] != ""):
		return fecha{}, 0 // «el 3 de la lista», «el dos»
	case m > 0:
		first := masDias(finDeMes(l.hoy), 1)
		if f = (fecha{Desde: masDias(first, int(d)-1)}); f.Desde.Month() != first.Month() {
			return fecha{}, 0
		}
		n += m
	default:
		if f, ok = l.diaSuelto(int(d), past); !ok {
			return fecha{}, 0
		}
		if !day && to == 0 && f.Nota == "" {
			f.Nota = notaDiaDelMes
		}
	}
	if to > 0 {
		f.Hasta = masDias(f.Desde, to-int(d))
	}
	return f, n
}

// diaDe es el próximo d de ese mes que exista (en pasado, el anterior); con año, ese.
func (l lector) diaDe(d int, m time.Month, year int, past bool) (fecha, bool) {
	if d < 1 {
		return fecha{}, false
	}
	step := 1
	if past {
		step = -1
	}
	for k := range 9 { // el 29 de febrero puede tardar ocho años
		y := year
		if year == 0 {
			y = l.hoy.Year() + step*k
		}
		t := time.Date(y, m, d, 0, 0, 0, 0, madrid)
		if exists := t.Day() == d; exists && (year != 0 || past && !t.After(l.hoy) || !past && !t.Before(l.hoy)) {
			return fecha{Desde: t}, true
		}
		if year != 0 {
			break
		}
	}
	return fecha{}, false
}

// diaSuelto es el próximo día d de un mes que lo tenga (en pasado, el anterior).
func (l lector) diaSuelto(d int, past bool) (fecha, bool) {
	step := 1
	if past {
		step = -1
	}
	skipped := false
	for k := range 4 {
		t := time.Date(l.hoy.Year(), l.hoy.Month()+time.Month(step*k), d, 0, 0, 0, 0, madrid)
		if d < 1 || t.Day() != d {
			skipped = true
			continue
		}
		if past && t.After(l.hoy) || !past && t.Before(l.hoy) {
			continue
		}
		f := fecha{Desde: t}
		switch {
		case t.Equal(l.hoy) && !past:
			if next := time.Date(t.Year(), t.Month()+1, d, 0, 0, 0, 0, madrid); next.Day() == d {
				f.Otra, f.Nota = next, "hoy es ese día: puede ser hoy o el mes que viene"
			}
		case skipped:
			f.Nota = "el primer mes que tiene ese día"
		}
		return f, true
	}
	return fecha{}, false
}

var reHora2 = lazyRe(`^0?2(?::([0-5]\d))?$`)

// cambioDeHora mira si detrás dice «a las 2:30» en un día en el que esa hora no existe o
// pasa dos veces. Las demás horas las entiende el modelo.
func (l lector) cambioDeHora(f *fecha, i int) int {
	if f.ConHora || !f.Hasta.Equal(f.Desde) {
		return 0
	}
	k := l.sigue(i, "a las", "sobre las")
	m := reHora2().FindStringSubmatch(l.w(i + k))
	if k == 0 || m == nil {
		return 0
	}
	at := func(h int) time.Time {
		return time.Date(f.Desde.Year(), f.Desde.Month(), f.Desde.Day(), h, 0, 0, 0, madrid)
	}
	_, before := at(0).Zone()
	_, after := at(12).Zone()
	min, _ := strconv.Atoi(m[1])
	switch {
	case after > before:
		f.Desde, f.Nota = at(3).Add(time.Duration(min)*time.Minute), "esa noche se adelanta la hora y las 2 no existen: son las 3"
	case after < before:
		f.Desde, f.Nota = at(1).Add(time.Hour+time.Duration(min)*time.Minute), "esa noche se atrasa la hora y las 2 pasan dos veces: es la primera"
	default:
		return 0
	}
	f.Hasta, f.ConHora = f.Desde, true
	return k + 1
}

// ---- Cómo se le dan al modelo ----

var nombresDia = []string{"domingo", "lunes", "martes", "miércoles", "jueves", "viernes", "sábado"}

func conDia(t time.Time) string {
	t = t.In(madrid)
	return nombresDia[t.Weekday()] + " " + t.Format("2006-01-02")
}

func (f fecha) texto() string {
	s := conDia(f.Desde)
	if f.ConHora {
		s += f.Desde.In(madrid).Format(" 15:04")
	}
	if !f.Hasta.Equal(f.Desde) {
		s += " a " + conDia(f.Hasta)
	}
	if !f.Otra.IsZero() {
		s += ", o " + conDia(f.Otra)
	}
	if f.Nota != "" {
		s += " (" + f.Nota + ")"
	}
	return s
}

// notaDosLecturas va con las fechas que se pueden entender de dos formas.
const notaDosLecturas = "Si una fecha tiene dos lecturas: para consultar usa la primera y di qué día has mirado; para apuntar, cambiar o borrar, pregunta antes cuál es, con dos botones que lleven el día y la fecha."

// tablaDias son los días de alrededor, de una semana antes a dos después.
func tablaDias(ref time.Time) string {
	today := medianoche(ref)
	out := make([]string, 0, 22)
	for i := -7; i <= 14; i++ {
		s := conDia(masDias(today, i))
		if i == 0 {
			s = "hoy " + s
		}
		out = append(out, s)
	}
	return strings.Join(out, ", ")
}

// lateAfter es cuánto puede tardar en contestarse un mensaje sin decirle al modelo que es de antes.
const lateAfter = 10 * time.Minute

// presenteTiempo es lo que se le dice de la fecha: cuándo se escribió, qué hora es ahora y
// qué días son los que nombra.
func presenteTiempo(texto string, dicho, ahora time.Time) string {
	var b strings.Builder
	if ahora.Sub(dicho) > lateAfter {
		fmt.Fprintf(&b, "Lo escribió el %s; ahora son las %s del %s (hora de España). «Hoy», «mañana» y «ahora» cuentan desde cuando lo escribió. Si lo que pide ya ha pasado, dilo y no lo apuntes.",
			nowText(dicho), ahora.In(madrid).Format("15:04"), conDia(ahora))
	} else {
		b.WriteString("Ahora es " + nowText(dicho) + " (hora de España). El mensaje se acaba de escribir.")
	}
	if fs := fechasEn(texto, dicho); len(fs) > 0 {
		b.WriteString("\nEn el mensaje, ya calculado:")
		twice := false
		for _, f := range fs {
			b.WriteString(" «" + f.Frase + "» = " + f.texto() + ".")
			twice = twice || !f.Otra.IsZero()
		}
		if twice {
			b.WriteString(" " + notaDosLecturas)
		}
	}
	b.WriteString("\nDías: " + tablaDias(dicho) + ".")
	return b.String()
}

// nowText es la fecha y la hora en palabras: «martes 3 de noviembre de 2026, 09:14».
func nowText(now time.Time) string {
	t := now.In(madrid)
	months := []string{"enero", "febrero", "marzo", "abril", "mayo", "junio", "julio", "agosto", "septiembre", "octubre", "noviembre", "diciembre"}
	return fmt.Sprintf("%s %d de %s de %d, %s", nombresDia[t.Weekday()], t.Day(), months[t.Month()-1], t.Year(), t.Format("15:04"))
}

// fechasTool calcula una fecha que no estaba en el mensaje, o desde otro día.
func (a *agent) fechasTool() tool {
	return newTool("fechas_calcular", "Calcula qué día es una expresión en español («el segundo martes después de Reyes», «dentro de tres semanas», «hace dos jueves», «el último viernes de mes»). No cuentes días de cabeza: lo que nombra el mensaje ya viene calculado; para lo demás, usa esto.",
		object([]string{"expresion"}, map[string]map[string]any{
			"expresion": str("La expresión, con palabras."),
			"desde":     str("Día desde el que se cuenta, AAAA-MM-DD (opcional; por defecto, cuando se escribió el mensaje)."),
		}),
		func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct{ Expresion, Desde string }
			if err := json.Unmarshal(raw, &in); err != nil || strings.TrimSpace(in.Expresion) == "" {
				return "", said("falta la expresión")
			}
			ref := turnoDe(ctx).Dicho
			if ref.IsZero() {
				ref = a.ahora()
			}
			if in.Desde != "" {
				d, err := time.ParseInLocation("2006-01-02", strings.TrimSpace(in.Desde), madrid)
				if err != nil {
					return "", said("«desde» tiene que ser AAAA-MM-DD")
				}
				ref = d.Add(12 * time.Hour)
			}
			today := medianoche(ref)
			var out []map[string]any
			for _, f := range fechasEn(cutClean(in.Expresion, 300), ref) {
				m := map[string]any{"frase": f.Frase, "es": f.texto(), "desde": f.Desde.Format("2006-01-02"), "hasta": f.Hasta.Format("2006-01-02"),
					"dias_desde_entonces": int(medianoche(f.Desde).Sub(today).Round(24*time.Hour) / (24 * time.Hour))}
				if f.ConHora {
					m["hora"] = f.Desde.Format("15:04")
				}
				if !f.Otra.IsZero() {
					m["o_bien"], m["norma"] = f.Otra.Format("2006-01-02"), notaDosLecturas
				}
				out = append(out, m)
			}
			if len(out) == 0 {
				return "", said("no entiendo esa expresión: dila de otra forma, usa la lista de días o pregunta la fecha")
			}
			return toJSON(map[string]any{"fechas": out}), nil
		})
}
