package entreno

import (
	"cmp"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"homeserver/platform/textx"
)

// Intérprete del formato de las notas, sin IA:
//
//	Lat machine 3x10 50kg rir 2      3 series × 10 repeticiones, 50 kg, RIR 2
//	Farmer Carry 3x20m 22kg          por distancia
//	Hollow hold 3x45s / Squat hold 2min   por tiempo
//	Scapular push 3x15               sin carga
//	Bulgarian 3x8 12kg/ea            carga por lado
//	Seated calf 20x2 15kg            repeticiones × series (cuando el primero es grande)
//	Military 1x8 3x6 Max 10kg        varios grupos; «Max» = la carga más alta
//	Bench 3x8 50/55/60kg rpe 8       carga por serie; RPE 8 = RIR 2
//	Bench 8/8/7 60kg                 las repeticiones de cada serie, con los kilos al lado (findReps)
//	Bench 60kg x 10                  una serie de 10 (findReps)
//	3x8 8kg                          sin nombre: más series del ejercicio anterior
//	Rir 2 / Rir lat 2                el RIR en otra línea, para el anterior o el nombrado
//	Squat 1x8 40kg aprox, 3x5 70kg   las de «aprox» o «calentamiento» no cuentan (parseWarm)
//	4×6–10 · 20 kg por mano · RIR 2  un objetivo de la app: de un rango, lo de abajo
//
// Sin unidad, «2x30» de un ejercicio de distancia son metros, y de uno de tiempo, segundos.
//
// Lo que no es número ni marca queda como nota («partido», «dolor ingle»).

// setLog es una serie.
type setLog struct {
	Reps    int     `json:"reps,omitempty"`
	Seconds int     `json:"seg,omitempty"`
	Meters  float64 `json:"m,omitempty"`
	Kg      float64 `json:"kg,omitempty"`
	RIR     *int    `json:"rir,omitempty"`  // nil: no apuntado
	Type    string  `json:"tipo,omitempty"` // setWork o setRamp; vacío, sale de la carga (workingSets)
	ID      string  `json:"id,omitempty"`   // de la web en el gimnasio: evita duplicar al reenviar

	sameType bool // al corregirla sin decir el tipo: el que tuviera (editSet)
}

// Los tipos de serie que se pueden decir. Sin decirlo, cuentan las del 80 % de la carga o más.
const (
	setWork = "trabajo"
	setRamp = "aproximacion" // o calentamiento: no cuenta
)

// exerciseLog es un ejercicio de una sesión.
type exerciseLog struct {
	Key     string   `json:"key,omitempty"` // del catálogo o «u<id>» (propio); "" sin reconocer
	Name    string   `json:"name"`          // como se escribió
	Sets    []setLog `json:"sets,omitempty"`
	PerSide bool     `json:"lado,omitempty"` // carga por lado/mano, si se escribió (sided)
	Note    string   `json:"note,omitempty"`

	row   int64 // su fila de entries, si se ha leído de ahí
	plain bool  // recién leído, con cantidades sin unidad: las pone measure
}

// lineKind es lo que resulta de una línea.
type lineKind int

const (
	lineNone     lineKind = iota // nada útil («.», «A», vacía)
	lineExercise                 // un ejercicio (con o sin series)
	lineMore                     // series sin nombre: van al ejercicio anterior
	lineRIR                      // solo el RIR, para el anterior o el nombrado
	lineNote                     // texto: nota
)

type parsedLine struct {
	Kind lineKind
	Ex   exerciseLog
	RIR  *int   // lineRIR
	For  string // lineRIR: nombre del ejercicio al que va («Rir lat 2»)
	Text string // lineNote
}

// effortRe es el RIR o el RPE de una serie.
const effortRe = `r(?:[ií]r|pe)\s*\d+(?:[.,]5)?(?:[-–—]\d+(?:[.,]5)?)?`

// barRe es calentar sin kilos.
const barRe = `\b(?:s[oó]lo\s+)?(?:(?:con|de)\s+)?(?:la\s+)?(?:barra(?:\s+(?:sola|vac[ií]a|ol[ií]mpica(?:\s+(?:sola|vac[ií]a))?))?|sin\s+(?:peso|carga|lastre)|vac[ií]o)\b`

// gapSigns son los signos que puede haber entre unas repeticiones y sus kilos.
const gapSigns = `[\s,;:.·•|()–—-]*`

// lazyRe es una expresión regular que se compila al usarla: son muchas, y este paquete
// va en un binario del que casi todos los procesos ejecutan otra app.
func lazyRe(expr string) func() *regexp.Regexp {
	return sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(expr) })
}

var (
	reGroup   = lazyRe(`(?i)(\d+)\s*[x×]\s*(\d+(?:[.,]\d+)?)(?:[-–—](\d+))?(?:\s*(min|seg|s|m|reps?|repeticiones))?\b(?:\s+por\s+(?:lado|mano|brazo|pierna)\b)?`)
	reLoad    = lazyRe(`(?i)(\d+(?:[.,]\d+)?(?:\s*/\s*\d+(?:[.,]\d+)?)*)\s*kg(\s*/\s*ea|\s+ea|\s+c/u|\s+por\s+(?:lado|mano|brazo|pierna|mancuerna))?\b`)
	reRIR     = lazyRe(`(?i)\br[ií]r\s*(?:(n\s*/\s*a)|([a-zñ]+\s+)?(\d+)(?:[-–—]\d+)?)?`)
	reRPE     = lazyRe(`(?i)\brpe\s*(\d+(?:[.,]5)?)(?:[-–—]\d+(?:[.,]5)?)?`)
	reEffort  = lazyRe(`(?i)\b` + effortRe)
	reHold    = lazyRe(`(?i)\b(\d+(?:[.,]\d+)?)\s*(min|seg|s)\b`)
	reWords   = lazyRe(`(?i)\b(max|máx|progresivo|ea|kg)\b`)
	reNoRange = lazyRe(`(?i)^(?:[-–—.,]\d|(?:\s*/\s*\d+(?:[.,]\d+)?)*\s*(?:kg|kilos?)\b)`) // «3x10-20 kg»: eso son kilos
	// Una serie de aproximación o de calentamiento; «sin calentamiento» no lo es, y lo que dice
	// más o menos cuánto («rir 2 aprox», «unos 70kg aprox»), tampoco.
	reRamp   = lazyRe(`(?i)\b(?:series?\s+)?(?:de\s+)?(?:aprox(?:imaci[oó]n(?:es)?)?|calentamiento|warm[ -]?up)\b[.)]*`)
	reAbout  = lazyRe(`(?i)(?:\br(?:[ií]r|pe)\s*\d+(?:[-–—.,]\d+)*|\b(?:un[oa]s|a|con)\s+[\d.,/]+\s*kg)\s+\(?aprox[.)]*$`)
	reNoWarm = lazyRe(`(?i)\b(?:sin|tras|con|después del?|with|no|without|after|post|buen)\s+$`)
	// Lo que une unos kilos con su serie, el esfuerzo con la suya y los kilos sueltos con su marca.
	reGlue       = lazyRe(`(?i)^[\s·•|:–—-]*(?:(?:a|x|at|con|de|max|máx|@)\s*)?$`)
	reOwnEffort  = lazyRe(`(?i)^[\s·•|(]*` + effortRe)
	reNextEffort = lazyRe(`(?i)^[\s·•|(),;]*` + effortRe)
	reWarmTo     = lazyRe(`(?i)^[^\d,;+()]*(?:\d+\s*[x×]\s*)?$`)
	reWarmFrom   = lazyRe(`(?i)^(?:\s*[x×]\s*\d+)?(?:[\s,;]*` + effortRe + `)?[\s,+(:]*(?:\b(?:y|and|luego)\b\s*)?$`)
	reListed     = lazyRe(`(?i)(?:\b\d+\s*[x×]\s*|(?:\b\d+(?:[.,]\d+)?\s*(?:,|/|[-–—]|\by\b|\band\b)\s*)+)$`)
	reSoftGap    = lazyRe(`(?i)^[\s,;.·•|()]*(?:` + effortRe + `)?[\s,;.·•|()]*(?:(?:a|at|con|de|@)\s*)?$`)
	reOfMark     = lazyRe(`(?i)^\s*de\s+(?:aprox|calentamiento|warm)`)
	reLoneMark   = lazyRe(`(?i)^\s*(?:(?:aprox(?:imaci[oó]n(?:es)?)?|calentamiento|warm[ -]?up)|aprox\.?(?:\s+(?:a|con))?)\s*$`)
	reThen       = lazyRe(`(?i)^[\s,;.:]*(?:(?:y|e|and)\s+)?(?:(?:luego|después|then)\s+)?`)
	reWith       = lazyRe(`(?i)^\s*(?:con|with)\s*$`)
	reCount      = lazyRe(`(^|[^\dx×.,/\s])\s*\d+\s+$`)
	reEndEffort  = lazyRe(`(?i)\b` + effortRe + `\s*$`)
	reJoin       = lazyRe(`(?i)^(?:(?:y|e|and|luego|con|tras|with|after)\b\s*)*$`)
	reInMark     = lazyRe(`(?i)^\s*(?:calentamiento|warm)`)
	reToKg       = lazyRe(`(?i)^\s*(?:con|with|:)\s*$`)
	reApart      = lazyRe(`(?i)^\s*(?:[,;()]|(?:y\s+)?luego\b)`)
	reAdd        = lazyRe(`(?i)^[\s,]*(?:(?:y|and)\s+)?$`)
	reTimesN     = lazyRe(`^\s*[x×]\s*\d+\b`)
	reOfWarm     = lazyRe(`(?i)^(?:series?|de)\s`)
	reEasy       = lazyRe(`(?i)^\s+(?:f[aá]cil|suave|ligera?|ligero|r[aá]pida?|lenta?|light|easy)\b`)
	reRest       = lazyRe(`(?i)(?:descanso|pausa|rest|tempo|cadencia)[\s:]+(?:de\s+)?$`)
	// Lo que no es del nombre: la marca de la superserie («A1 Remo»), lo que lo une con los kilos
	// («press banca a 60kg») y cómo se hizo («squat calentamiento 1x10 20kg»).
	reLabel  = lazyRe(`^(?:[A-Za-z]{1,2}\d[).:-]*|[A-Za-z][).:]|[A-D]|\d[A-Za-z])\s+`)
	reBeside = lazyRe(`(?i)[\s,;:(]+(?:(?:a|x|por|at|con|unos)(?:\s+\d+)?$|\d+\s*[x×]$|(?:(?:con|sin|tras|de|en|un[oa]s|after|with)\s+|después de\s+)?(?:\d+\s+(?:min\s+)?(?:de\s+)?)?(?:` +
		`aprox(?:imaci[oó]n(?:es)?)?|calenta(?:miento|r|ndo)|warm[ -]?up|tempo|cadencia|descanso|rest|series?|sets?|top set|back[ -]?off|trabajo|working|work sets|` +
		`super ?serie|superset|drop ?set|amrap|1rm|pr|récord|test|objetivo|fuerza|hipertrofia|volumen|bien|hoy|día \d|otra vez|de nuevo|again|en casa)(?:[^\p{L}].*)?$|` +
		`(?:con|sin|with|no)\s+(?:cintur[oó]n|straps|belt)(?:[^\p{L}].*)?$|(?:por|cada)\s+(?:lado|mano|brazo|pierna)$)`)
	// Calentar con la barra sola o sin peso: la serie que lo dice al lado no toma los kilos de otra.
	reBarNext = lazyRe(`(?i)^\s*(?:\(` + barRe + `\)|` + barRe + `)`)
	reBarPrev = lazyRe(`(?i)` + barRe + `\s*$`)
	// Las repeticiones de cada serie (findReps). Se buscan con los kilos en blanco, \x00, y el esfuerzo, \x01.
	reReps = lazyRe(`(?i)(\d+(?:\s*/\s*\d+)+|\d+(?:[-–—]\d+)+|\d+(?:\s*,\s*\d+)*\s+y\s+\d+|\d+(?:\s*,\s*\d+)+|\d+)` +
		`(\s*(?:reps?|repeticiones)\b)?(?:\s+por\s+(?:lado|mano|brazo|pierna)\b)?`)
	// Ni detrás ni delante de esto son repeticiones: «descanso 60/90 s», «rir: 3, 2, 2», «60kg x 3 series».
	reNoRepsAfter  = lazyRe(`(?i)(?:[\p{L}\d.,/–—-]|\b(?:(?:r[ií]r|rpe)[\s:=(]+(?:\p{L}+\s+)?|(?:el|del|d[ií]a)\s+))$`)
	reNoRepsBefore = lazyRe(`(?i)^(?:[\p{L}\d°º%]|[.,]\d|[/–—-]\s*\d|\s+/\s*\d|[/–—-]\x00|\s*(?:cm|r[ií]r|rpe|series?|sets?|aproximaciones|mancuernas?|discos?|lados?|manos?|brazos?|piernas?)\b|\s*(?:de\s+)?(?:tempo|cadencia)\b)`)
	reEffortList   = lazyRe(`(?i)\x01\s*([,/]|y\b)\s*$`) // «rir 3, 2, 1»
	reKgNext       = lazyRe(`(?i)^(` + gapSigns + `(?:\x01+(?:\s*(?:[,/–—-]|y\s)\s*\d+)*` + gapSigns + `)?)(?:([x×]\s*)|(?:a|at|con|with|de|max|máx|@)\s*)?(\x00+)`)
	reKgPrev       = lazyRe(`(?i)(\x00+)(` + gapSigns + `(?:\x01+(?:\s*(?:[,/–—-]|y\s)\s*\d+)*` + gapSigns + `)?)((?:x|×|@|a|de|por)\s*)?$`)
	reTimesKg      = lazyRe(`(?i)\x00\s*[x×]\s*$`) // «60kg x 10»
	reRepsNext     = lazyRe(`(?i)^(?:\x00*` + gapSigns + `\x01+)?` + gapSigns + `(?:(?:x|×|@|a|de|por)\s*)?\d`)
	reAndMore      = lazyRe(`^\s*(?:,|y\s)\s*\d`)
	reMarkNext     = lazyRe(`(?i)^\s*\(?(?:de\s+)?(?:aprox|calentamiento|warm)`)
	reNextTimes    = lazyRe(`(?i)^\s*(?:[x×]\s*\d|\d+\s*rep)`)
	reInList       = lazyRe(`^(?:\s*/\s*|[-–—])\d`)
	reKgTimes      = lazyRe(`(?i)(\dkg|\d\s+kg)([x×]\s*\d)`) // «60kgx10»
	reMeters       = lazyRe(`(?i)\d\s*m(?:etros?|ts?)?(?:[^\p{L}]|$)`)
	// Los números que se entienden sin ser series: con su unidad, el tempo, el descanso, el día.
	reSaid = lazyRe(`(?i)\b(?:descanso|pausa|rest|tempo|cadencia|r[ií]r|rpe|el|del|d[ií]a)[\s:]+(?:de\s+)?\d+(?:[.,/–—-]\d+)*|\b\d+[/-]\d+[/-]\d{4}\b|\b\d+\s+(?:series?\s+)?(?:de\s+)?(?:aprox|calentamiento|warm)|` +
		`\d+(?:\s*[.,/–—-]\s*\d+)*\s*(?:[°º%]|(?:kg|kilos?|grados|min|minutos?|seg|segundos?|s|m|cm|h|d|discos?)\b)`)
	reCounts = lazyRe(`(?i)\b(?:x|y|a|con|de|reps?|repeticiones|series?|sets?)\b`)
	reDigits = lazyRe(`(?:^|[^\p{L}\d])[x×]?\s*(\d(?:.*\d)?)`)
	// Así no empieza un nombre: «con prisa», «agarre martillo».
	reHow = lazyRe(`(?i)^(?:con|sin|hasta|with|agarre)\s`)
	// «4x8x60kg» y «4 series de 8 con 60kg» son «4x8 60kg».
	reTimes  = lazyRe(`(?i)(\d\s*[x×]\s*\d+)\s*[x×]\s*(\d+(?:[.,]\d+)?\s*kg)`)
	reSolo   = lazyRe(`(?i)(\d\s*s)ó(lo\s+` + barRe + `)`) // «1x10 sólo barra» no son 10 segundos
	reSeries = lazyRe(`(?i)\b(\d+)\s*(?:series?|sets?)\s+(?:de|of|x)\s+(\d+)(?:\s*(?:reps|repeticiones))?(?:\s+(?:con|a|at|with))?(\s+\d+(?:[.,]\d+)?\s*kg)`)
)

// sensible para los números: «12,5» = 12.5
func num(s string) float64 {
	f, _ := strconv.ParseFloat(strings.ReplaceAll(strings.TrimSpace(s), ",", "."), 64)
	return f
}

// group es «AxB»: series y repeticiones (o segundos o metros).
type group struct {
	sets  int
	value float64
	unit  string // "", "s", "min", "m", "reps"
	at    int    // dónde empieza en la línea
	end   int
	kg    []float64
}

// findGroups busca los «AxB» de la línea.
func findGroups(line string) (out []group) {
	for _, m := range reGroup().FindAllStringSubmatchIndex(line, -1) {
		g := group{unit: strings.ToLower(subm(line, m, 4))}
		if to := subm(line, m, 3); to != "" && (num(to) < num(subm(line, m, 2)) || reNoRange().MatchString(line[m[7]:])) {
			// «3x10-8-6» o «3x10-12,5kg» no son un rango.
			m[1], g.unit = m[5], ""
		}
		switch {
		case g.unit == "seg":
			g.unit = "s"
		case strings.HasPrefix(g.unit, "rep"):
			g.unit = "reps"
		}
		g.sets, g.value = orient(num(subm(line, m, 1)), num(subm(line, m, 2)), g.unit)
		if g.sets > 0 && g.sets <= 20 && g.value > 0 {
			g.at, g.end = m[0], m[1]
			out = append(out, g)
		}
	}
	return out
}

// listBase es el número con el que se apunta la primera lista de findReps: nadie hace tantas.
const listBase = 9001

// findReps busca las repeticiones escritas serie a serie, con sus kilos al lado («8/8/7 60kg», «60kg 8, 8
// y 7»), y las de una sola («60kg x 10»), y las deja en la línea como un «AxB»: «3x9001 60kg», donde 9001
// es la primera lista. Lo que puede ser un rango, un tempo o una fecha se queda como está, y si no se sabe
// de qué kilos es alguna, todo. Solo para las líneas que dice parseLine.
func findReps(line string) (out string, lists []list) {
	line = reKgTimes().ReplaceAllString(line, "$1 $2")
	text := line // con los kilos y el esfuerzo en blanco, del mismo largo
	for with, re := range []*regexp.Regexp{reLoad(), reEffort()} {
		text = re.ReplaceAllStringFunc(text, func(s string) string { return strings.Repeat(string(rune(with)), len(s)) })
	}
	if !strings.Contains(text, "\x00") {
		return line, nil
	}
	var sb strings.Builder
	done, taken := 0, 0 // hasta dónde está copiada la línea, y hasta dónde tiene dueño
	for at := 0; ; {
		m := reReps().FindStringSubmatchIndex(text[at:])
		if m == nil {
			break
		}
		for i := range m {
			m[i] += at // el que no está se queda antes de m[0]
		}
		if last := strings.LastIndexAny(text[m[0]:m[3]], ",y"); last > 0 && reInList().MatchString(text[m[3]:]) {
			m[3] = m[0] + len(strings.TrimRight(text[m[0]:m[0]+last], " ")) // «x 10, 8/8/7»: el 8 es de la otra
			m[1] = m[3]
		}
		at = m[1]
		before, after := text[:m[0]], text[m[1]:]
		said, times := subm(text, m, 1), reTimesKg().MatchString(before)
		if !times && reNoRepsAfter().MatchString(before) || reNoRepsBefore().MatchString(after) || reRest().MatchString(before) {
			continue
		}
		if sep := reEffortList().FindStringSubmatch(before); sep != nil && (sep[1] != "," || strings.ContainsAny(said, ",y")) {
			continue
		}
		if strings.Contains(said, "y") && reAndMore().MatchString(after) {
			return line, nil // «x 10 y 8, 8 y 7»
		}
		prev, next := reKgPrev().FindStringSubmatchIndex(before), reKgNext().FindStringSubmatchIndex(after)
		if prev != nil && prev[2] < taken {
			prev = nil
		}
		if next != nil && reNextTimes().MatchString(after[next[7]:]) {
			next = nil // «12/10: 60kg x 10»
		}
		reps := []int{int(num(said))}
		if one := strings.Trim(said, "0123456789") == ""; one {
			if !times && m[5] <= m[3] || len(said) > 3 || reps[0] == 0 {
				continue
			}
			if times {
				next = nil
			}
		} else {
			tail := strings.ReplaceAll(after, " ", "")
			var ok bool
			if reps, ok = eachReps(said, strings.HasPrefix(tail, ",\x00") || strings.HasPrefix(tail, "y\x00")); !ok {
				continue
			}
		}
		if prev != nil && next != nil {
			// Entre dos kilos, los suyos son los que no separa una coma; a igualdad, los de delante si los
			// otros ya tienen sus repeticiones. Con los que llevan la marca se calentó.
			near := func(gap string) bool { return strings.Trim(gap, " \x01") == "" }
			switch a, b := near(subm(before, prev, 2)), near(subm(after, next, 1)); {
			case a && !b:
				next = nil
			case b && !a:
				prev = nil
			case reRepsNext().MatchString(after[next[7]:]), reMarkNext().MatchString(after[next[7]:]):
				next = nil
			case !times && reRamp().MatchString(line[taken:prev[2]]):
				prev = nil
			default:
				return line, nil // «20kg x 10, 8,8,7 60kg»
			}
		}
		if prev == nil && next == nil {
			continue
		}
		set := strconv.Itoa(len(reps)) + "x" + strconv.Itoa(listBase+len(lists)) + line[m[3]:m[1]]
		var load []int
		if prev != nil { // delante de sus kilos, como las demás
			sb.WriteString(line[done:prev[2]] + set + " " + line[prev[2]:prev[5]])
			done, taken, load = m[1], m[1], prev[2:4]
		} else {
			sb.WriteString(line[done:m[0]] + set)
			done, taken, load = m[1], m[1]+next[7], []int{m[1] + next[6], m[1] + next[7]}
			if next[4] >= 0 { // «8/8/7 x 60kg»
				sb.WriteString(line[m[1] : m[1]+next[4]])
				done = m[1] + next[5]
			}
		}
		at = taken
		lists = append(lists, list{said, reps, block{load: load}.kgs(line)})
	}
	if len(lists) == 0 {
		return line, nil
	}
	return strings.ReplaceAll(sb.String()+line[done:], "()", ""), lists
}

// list son las repeticiones de cada serie, cómo se escribieron y los kilos que tienen al lado.
type list struct {
	said string
	reps []int
	kg   []float64
}

// putReps pone en las series y en la nota lo que findReps apartó. Si alguna se ha quedado con los kilos
// de otra, no vale.
func (e *exerciseLog) putReps(lists []list) (ok bool) {
	n := make([]int, len(lists))
	ok = true
	take := func(v int, kg float64) int {
		i := v - listBase
		if i < 0 || i >= len(lists) || n[i] == len(lists[i].reps) {
			return v
		}
		n[i]++
		ok = ok && slices.Contains(lists[i].kg, kg)
		return lists[i].reps[n[i]-1]
	}
	for i := range e.Sets {
		s := &e.Sets[i]
		s.Reps, s.Seconds, s.Meters = take(s.Reps, s.Kg), take(s.Seconds, s.Kg), float64(take(int(s.Meters), s.Kg))
	}
	for i, l := range lists {
		e.Note = strings.ReplaceAll(e.Note, strconv.Itoa(len(l.reps))+"x"+strconv.Itoa(listBase+i), l.said)
		ok = ok && n[i] == len(l.reps)
	}
	return ok
}

// hasLoads dice si todos los kilos de la línea están en alguna serie o en la nota.
func (e *exerciseLog) hasLoads(line string) bool {
	for _, l := range reLoad().FindAllStringIndex(line, -1) {
		for _, kg := range (block{load: l}).kgs(line) {
			if !strings.Contains(e.Note, line[l[0]:l[1]]) && !slices.ContainsFunc(e.Sets, func(s setLog) bool { return s.Kg == kg }) {
				return false
			}
		}
	}
	return true
}

// eachReps lee una lista de repeticiones. comma: detrás van unos kilos con otra coma o una «y», y
// podrían ser los primeros de ellos («20, 40, 50kg»).
func eachReps(said string, comma bool) (reps []int, ok bool) {
	parts := strings.FieldsFunc(said, func(r rune) bool { return !unicode.IsDigit(r) })
	falls, same := true, true
	for i, s := range parts {
		if s[0] == '0' || len(s) > 3 { // «12/01»
			return nil, false
		}
		reps = append(reps, int(num(s)))
		falls = falls && (i == 0 || reps[i] <= reps[i-1])
		same = same && reps[i] == reps[0]
	}
	if len(reps) < 2 {
		return nil, false
	}
	a, b, last := reps[0], reps[1], reps[len(reps)-1]
	commas := strings.ContainsAny(said, ",y")
	switch {
	case len(reps) > 20, commas && a == 1, !commas && slices.Contains(reps, 1): // «3-1-1»
		return nil, false
	case len(reps) == 2 && (!falls || a > 2*b || strings.Contains(said, ",") && !strings.Contains(said, " ")): // «8-10», «12/1», «22,5»
		return nil, false
	case strings.ContainsAny(said, "-–—") && !same && slices.Max(reps) <= 4: // «3-2-2»
		return nil, false
	case len(reps) == 3 && !commas && a <= 31 && b <= 12 && last >= 20 && last > a: // «12/10/26»
		return nil, false
	}
	return reps, !comma || !commas || falls
}

// unread son los números de un texto que no se han entendido, y que podrían ser las repeticiones.
func unread(text string) string {
	if m := reDigits().FindStringSubmatch(reSaid().ReplaceAllString(text, " ")); m != nil {
		return m[1]
	}
	return ""
}

type weight struct {
	at int
	kg float64
}

// giveLoads da a cada grupo su carga, que va detrás («3x5 70kg, 1x12 30kg») o delante («70kg 3x5,
// 30kg 1x12»). Los que no la dicen comparten la del siguiente («1x8 3x6 10kg») o, si van delante,
// la del anterior. Los del final pueden quedarse sin ella.
func giveLoads(groups []group, loads []weight) {
	if len(groups) == 0 || len(loads) == 0 {
		return
	}
	before := loads[0].at < groups[0].at
	known := slices.ContainsFunc(groups, func(g group) bool { return len(g.kg) > 0 }) // ya repartidos
	for _, l := range loads {
		if known {
			break
		}
		i := 0
		for i < len(groups)-1 && (before && groups[i].at < l.at || !before && groups[i+1].at < l.at) {
			i++
		}
		groups[i].kg = append(groups[i].kg, l.kg)
	}
	share := func(g *group, from group) {
		if len(g.kg) == 0 && len(from.kg) > 0 {
			g.kg = from.kg[len(from.kg)-1:]
		}
	}
	for i := 1; i < len(groups); i++ {
		if before {
			share(&groups[i], groups[i-1])
		} else {
			share(&groups[len(groups)-1-i], groups[len(groups)-i])
		}
	}
}

// measure pone las cantidades escritas sin unidad en la medida del ejercicio.
func (e *exerciseLog) measure(kind string) {
	if !e.plain || kind == "" {
		return
	}
	for i := range e.Sets {
		switch st := &e.Sets[i]; kind {
		case "time":
			st.Seconds, st.Reps = st.Seconds+st.Reps, 0
		case "distance":
			st.Meters, st.Reps = st.Meters+float64(st.Reps), 0
		}
	}
	e.plain = false
}

// orient decide qué número son las series: lo normal es series×reps
// (3x10), pero «20x2» o «12x4» son reps×series. Con unidad (3x30s, 3x20m),
// siempre series×cantidad.
func orient(a, b float64, unit string) (sets int, value float64) {
	if unit != "" || a <= 6 || b > 6 {
		return int(a), b
	}
	return int(b), a
}

func parseRIR(s string) *int {
	s = strings.ToLower(strings.ReplaceAll(s, " ", ""))
	if s == "" || strings.HasPrefix(s, "n") {
		return nil
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < 0 || n > 10 {
		return nil
	}
	return &n
}

// names reconoce nombres de ejercicio: resolve con tolerancia (erratas,
// palabras de más al final) y exact solo si el nombre es tal cual uno
// conocido. kind es cómo se mide: reps, time, distance o "" si no se sabe. terms son cuántas
// palabras de un texto salen en nombres de ejercicios.
type names interface {
	resolve(name string) (key string, ok bool)
	exact(name string) (key string, ok bool)
	kind(key string) string
	terms(text string) int
	resembles(text string) bool // parece el nombre de uno que no se conoce: «press hombros»
}

type span struct{ a, b int }

// parseLine interpreta una línea.
//
// Un «AxB», unos segundos o unos metros ya dicen lo que se hizo: con ellos, la línea la lee readLine y
// nadie más, y una lista suelta es una nota («3x8 60kg 8/8/7» son tres series, y no seis). Las listas de
// repeticiones y «60kg x 10» (findReps), y las preguntas por los números que sobran, son solo para las
// líneas que sin eso se quedarían sin repeticiones. Así no hay que distinguir unas de otras: no añadir
// aquí casos de líneas con «AxB».
func parseLine(line string, nm names) parsedLine {
	if said := asGroups(line); reGroup().MatchString(said) || reHold().MatchString(said) || reMeters().MatchString(said) {
		return readLine(line, nm)
	}
	if text, lists := findReps(line); len(lists) > 0 {
		if p := readLine(text, nm); p.Ex.putReps(lists) && p.Ex.hasLoads(text) {
			return p
		}
	}
	p := readLine(line, nm)
	if p.Kind == lineExercise && len(p.Ex.Sets) > 0 {
		p.Ex.ask(nm)
	}
	return p
}

// ask deja por reconocer un ejercicio con kilos, sin repeticiones y con números sin leer («8 8 7 60kg»),
// para que se pregunte: los números van en el nombre y en la nota. Si ese nombre ya se conoce, es que
// está contestado.
func (e *exerciseLog) ask(nm names) {
	name, inName, inNote := e.Name, unread(e.Name), unread(e.Note)
	switch {
	case inName != "":
		e.Note = joinNote([]string{inName, e.Note})
	case inNote != "":
		name += " " + inNote
	default:
		return
	}
	e.Name = name
	e.Key, _ = nm.exact(name)
}

// asGroups escribe como «4x8 60kg» lo que se puede decir de otra forma: «4 series de 8 con 60kg».
func asGroups(line string) string {
	line = reSolo().ReplaceAllString(line, "${1}o$2")
	return reSeries().ReplaceAllString(reTimes().ReplaceAllString(line, "$1 $2"), "${1}x$2$3")
}

// readLine lee una línea con sus series escritas como «AxB».
func readLine(line string, nm names) parsedLine {
	line = strings.TrimSpace(strings.Trim(line, "*_ "))
	letters := strings.IndexFunc(line, unicode.IsLetter) >= 0
	if line == "" || (!letters && !strings.ContainsAny(line, "0123456789")) {
		return parsedLine{}
	}
	if len([]rune(line)) <= 2 && !strings.ContainsAny(line, "0123456789") {
		return parsedLine{} // «A», «B»: marca de rutina
	}
	line = asGroups(line)
	if p, ok := parseWarm(line, nm); ok {
		return p
	}

	// Dónde está cada cosa en la línea, para separar nombre, números y nota.
	var used []span
	mark := func(loc []int) { used = append(used, span{loc[0], loc[1]}) }

	var groups []group
	for _, g := range findGroups(line) {
		groups = append(groups, g)
		mark([]int{g.at, g.end})
	}
	var loads []weight
	perSide, isMax := false, false
	for _, m := range reLoad().FindAllStringSubmatchIndex(line, -1) {
		if overlaps(used, m[0], m[1]) {
			continue
		}
		for _, p := range strings.Split(subm(line, m, 1), "/") {
			loads = append(loads, weight{m[0], num(p)})
		}
		perSide = perSide || subm(line, m, 2) != ""
		mark(m)
	}
	var rir *int
	rirFor, hasRIR := "", false
	if m := reRIR().FindStringSubmatchIndex(line); m != nil {
		hasRIR = true
		rirFor = strings.TrimSpace(subm(line, m, 2))
		rir = parseRIR(subm(line, m, 3))
		mark(m)
	}
	if m := reRPE().FindStringSubmatchIndex(line); m != nil && rir == nil {
		hasRIR = true
		if r := 10 - int(math.Round(num(subm(line, m, 1)))); r >= 0 {
			rir = &r
		}
		mark(m)
	}
	seconds := 0
	if len(groups) == 0 {
		if m := reHold().FindStringSubmatchIndex(line); m != nil && !overlaps(used, m[0], m[1]) {
			v := num(subm(line, m, 1))
			if strings.EqualFold(subm(line, m, 2), "min") {
				v *= 60
			}
			seconds = int(v)
			mark(m)
		}
	}
	for _, m := range reWords().FindAllStringIndex(line, -1) {
		if !overlaps(used, m[0], m[1]) {
			if strings.EqualFold(line[m[0]:m[1]], "max") || strings.EqualFold(line[m[0]:m[1]], "máx") {
				isMax = true
			}
			if strings.EqualFold(line[m[0]:m[1]], "ea") {
				perSide = true
			}
			mark(m)
		}
	}
	_ = isMax // «Max 30kg»: se guarda como la carga de las series (la más alta)

	// Lo que no son números ni marcas: el nombre (al principio) y la nota.
	var rest strings.Builder
	first := -1
	for i, r := range line {
		if overlaps(used, i, i+1) {
			if first < 0 {
				first = i
			}
			rest.WriteRune('\x00')
			continue
		}
		rest.WriteRune(r)
	}
	parts := strings.Split(rest.String(), "\x00")
	var name, note string
	numbersFirst := first == 0 || (first > 0 && strings.TrimSpace(line[:first]) == "")
	if !numbersFirst {
		name = cleanName(parts[0])
		note = joinNote(parts[1:])
		if !named(name) { // «2. 3x8 60kg remo con barra»: el nombre va detrás
			if n, rem, ok := leadingName(note, nm); ok {
				name, note = n, joinNote([]string{name, rem})
			}
		}
	} else {
		// «3x6 14kg bench press rir 2», «4x15 15kg semitese»: el nombre va
		// detrás; se toma el trozo más largo que se reconozca.
		note = joinNote(parts)
		if n, rem, ok := leadingName(note, nm); ok {
			name, note = n, rem
		}
	}

	numbers := len(groups) > 0 || len(loads) > 0 || seconds > 0
	if name != "" && (numbers || hasRIR) {
		var beside string
		name, beside = bareName(name, nm)
		note = joinNote([]string{beside, note})
	}
	switch {
	case !numbers && hasRIR && name == "" && note == "":
		return parsedLine{Kind: lineRIR, RIR: rir, For: rirFor}
	case !numbers && hasRIR && name != "":
		// «Lumbar rir 4»: el RIR de un ejercicio ya apuntado (lo decide quien
		// junta la sesión); si no estaba, es un ejercicio sin series.
		return parsedLine{Kind: lineRIR, RIR: rir, For: name, Ex: exerciseLog{Name: name, Note: note}}
	case !numbers && name != "":
		// Sin números, solo si el nombre es tal cual un ejercicio («Leg
		// press averiada» es una nota, no un ejercicio).
		if key, ok := nm.exact(name); ok {
			return parsedLine{Kind: lineExercise, Ex: exerciseLog{Key: key, Name: name, Note: note}}
		}
		return parsedLine{Kind: lineNote, Text: strings.TrimSpace(line)}
	case !numbers:
		return parsedLine{Kind: lineNote, Text: strings.TrimSpace(line)}
	}

	if !named(name) { // «12 3x8 60kg»: más series del anterior
		name, note = "", joinNote([]string{name, note})
	}
	ex := exerciseLog{Name: name, Note: note, PerSide: perSide}
	if name != "" {
		ex.Key, _ = nm.resolve(name)
	}
	if marks := reRamp().FindAllStringIndex(line, -1); len(marks) > 0 && len(groups) > 0 && !tooLong(line, marks) {
		if own := ownLoads(line, groups, marks); len(own) > 0 {
			loads = own // los del calentamiento no son de ninguna serie
		}
	}
	giveLoads(groups, loads)
	ex.Sets = expand(groups, loads, seconds, rir)
	ex.plain = slices.ContainsFunc(groups, func(g group) bool { return g.unit == "" })
	ex.measure(nm.kind(ex.Key))
	if name == "" {
		return parsedLine{Kind: lineMore, Ex: ex}
	}
	return parsedLine{Kind: lineExercise, Ex: ex}
}

// block es una serie o grupo de series en la línea, con sus kilos y el esfuerzo que lleva pegado.
type block struct {
	a, b   int
	effort int // dónde acaba, con el RIR de detrás de una coma
	sets   int
	kg     float64
	load   []int // dónde están sus kilos; nil, no los dice
	bar    bool  // dice que es con la barra sola o sin peso
	far    bool  // no van pegados: «3x5 rir 2 70kg», «70kg, 3x5»
}

// kgs son sus kilos, uno o uno por serie.
func (g block) kgs(line string) (out []float64) {
	if g.load != nil {
		for kg := range strings.SplitSeq(reLoad().FindStringSubmatch(line[g.load[0]:g.load[1]])[1], "/") {
			out = append(out, num(kg))
		}
	}
	return out
}

// blocks separa las series de la línea, cada una con sus kilos. Los que no son de ninguna son loose.
func blocks(line string, marks [][]int) (out []block, loose [][]int) {
	for _, g := range findGroups(line) {
		out = append(out, block{a: g.at, b: g.end, sets: g.sets})
	}
	if len(out) == 0 {
		for _, m := range reHold().FindAllStringSubmatchIndex(line, -1) {
			if v := num(subm(line, m, 1)); v < 180 && !(strings.EqualFold(subm(line, m, 2), "min") && v >= 3) && !reRest().MatchString(line[:m[0]]) { // «10 min» es la bici
				out = append(out, block{a: m[0], b: m[1], sets: 1})
			}
		}
	}
	efforts := reEffort().FindAllStringIndex(line, -1)
	from := 0
	all := reLoad().FindAllStringIndex(line, -1)
	for i, l := range all {
		inside := slices.ContainsFunc(out, func(g block) bool { return l[0] < g.b && l[1] > g.a })
		for _, g := range out {
			if g.b <= l[0] {
				from = max(from, g.b)
			}
		}
		for _, e := range efforts {
			if e[1] <= l[0] {
				from = max(from, e[1])
			}
		}
		if inside {
			continue
		}
		if m := reListed().FindStringIndex(line[from:l[0]]); m != nil {
			l[0] = from + m[0] // «20, 40 y 50kg»
		}
		if m := reTimesN().FindStringIndex(line[l[1]:]); m != nil && (i+1 == len(all) || all[i+1][0] >= l[1]+m[1]) &&
			!slices.ContainsFunc(out, func(g block) bool { return g.a < l[1]+m[1] && g.b > l[1] }) {
			l[1] += m[1] // «20kg x 10»
		}
		loose = append(loose, l)
		from = l[1]
	}
	beside := make([]bool, len(out)) // lo dice pegado, y no detrás de la marca
	for i := range out {
		g := &out[i]
		beside[i] = reBarNext().MatchString(line[g.b:])
		g.bar = beside[i]
		prev := reBarPrev().FindStringIndex(line[:g.a]) // detrás de la marca: «remo con barra 1x10» es el nombre
		for _, m := range marks {
			g.bar = g.bar || prev != nil && prev[0] >= m[1] && closeness(line[m[1]:prev[0]]) > 1 ||
				m[0] >= g.b && closeness(line[g.b:m[0]]) > 0 && reBarNext().MatchString(line[m[1]:])
		}
		if g.bar && prev != nil && slices.ContainsFunc(marks, func(m []int) bool { return m[1] <= prev[0] }) {
			g.a = prev[0]
		}
	}
	own := assign(line, out, loose, marks)
	for i := range out {
		g := &out[i]
		if own[i] >= 0 {
			g.load = loose[own[i]]
			g.far = !glued(line, *g, g.load)
			for _, kg := range g.kgs(line) {
				g.kg = max(g.kg, kg)
			}
			g.a, g.b = min(g.a, g.load[0]), max(g.b, g.load[1])
		}
		if g.bar = g.bar && g.load == nil && (beside[i] || slices.ContainsFunc(own, func(l int) bool { return l >= 0 })); g.bar {
			if m := reBarNext().FindStringIndex(line[g.b:]); m != nil {
				g.b += m[1]
			}
		}
		if m := reOwnEffort().FindStringIndex(line[g.b:]); m != nil {
			g.b += m[1]
		}
		g.effort = g.b
		if m := reNextEffort().FindStringIndex(line[g.b:]); m != nil {
			g.effort += m[1]
		}
	}
	for i := range len(out) - 1 { // «rir 2 x 10»: ahí empieza otra serie
		g, next := &out[i], out[i+1].a
		g.b, g.effort = min(g.b, next), min(g.effort, next)
	}
	for i := len(loose) - 1; i >= 0; i-- {
		if slices.Contains(own, i) {
			loose = slices.Delete(loose, i, i+1)
		}
	}
	return out, loose
}

// ownLoads da a cada grupo sus kilos en una línea que habla de calentamiento, y los devuelve todos.
func ownLoads(line string, groups []group, marks [][]int) (own []weight) {
	all, loose := blocks(line, marks)
	loose = slices.DeleteFunc(loose, func(l []int) bool {
		return slices.ContainsFunc(marks, func(m []int) bool {
			a, b := warmLoads(line, m, all, loose)
			return a <= l[0] && l[1] <= b
		})
	})
	for i, g := range all {
		if g.load == nil {
			continue
		}
		kgs, end := g.kgs(line), g.load[1]
		for _, l := range loose { // «3x8 50kg 55kg 60kg»
			if l[0] >= end && reAdd().MatchString(line[end:l[0]]) {
				kgs, end = append(kgs, block{load: l}.kgs(line)...), l[1]
			}
		}
		groups[i].kg = kgs
		for _, kg := range kgs {
			own = append(own, weight{g.load[0], kg})
		}
	}
	return own
}

// gapText es lo que hay entre una serie y unos kilos.
func gapText(line string, g block, l []int) string {
	if l[0] >= g.b {
		return line[g.b:l[0]]
	}
	return line[l[1]:g.a]
}

func glued(line string, g block, l []int) bool { return reGlue().MatchString(gapText(line, g, l)) }

// assign reparte los kilos de la línea entre sus series: de quién son los de cada una, o -1. Una serie
// solo toma los que tiene al lado, sin otra en medio, y se elige el reparto en el que menos cuesta
// unirlos: que una serie se quede sin los suyos es lo peor, y que sobren unos que no son de un
// calentamiento, casi.
func assign(line string, sets []block, loads, marks [][]int) []int {
	const nothing, orphan, bare, never = 6, 3, 3, 100
	between := func(a, b int) bool { // hay una marca
		return slices.ContainsFunc(marks, func(m []int) bool { return m[0] >= a && m[1] <= b })
	}
	// far dice si los kilos están al otro lado de un calentamiento con los suyos: «3x8, calentamiento con
	// 40kg, 60kg».
	far := func(g block, l int) bool {
		at := loads[l]
		if at[0] >= g.b {
			return l > 0 && loads[l-1][0] >= g.b && between(g.b, loads[l-1][0]) && reApart().MatchString(line[loads[l-1][1]:at[0]])
		}
		return l+1 < len(loads) && loads[l+1][1] <= g.a && !between(loads[l+1][0], g.a) && slices.ContainsFunc(marks, func(m []int) bool {
			return m[0] >= at[1] && m[1] <= loads[l+1][0] && reApart().MatchString(line[at[1]:m[0]])
		})
	}
	// ofWarm dice si son de un calentamiento seguro, aunque la serie se quede sin kilos.
	ofWarm := func(g block, l int) bool {
		at := loads[l]
		if at[0] >= g.b {
			return reOfMark().MatchString(line[at[1]:]) || strings.Contains(line[g.b:at[0]], "(") && reInMark().MatchString(line[at[1]:])
		}
		return (len(loads) == 1 || strings.Contains(line[at[1]:g.a], ")")) && reApart().MatchString(line[at[1]:g.a]) && slices.ContainsFunc(marks, func(m []int) bool {
			return m[1] <= at[0] && line[m[1]-1] != '.' && !isAbout(line, m) && reToKg().MatchString(line[m[1]:at[0]])
		})
	}
	pair := func(g block, l int) float64 {
		at := loads[l]
		gap := gapText(line, g, at)
		cost := 0.0
		switch {
		case between(min(g.b, at[1]), max(g.a, at[0])):
			switch {
			case at[0] >= g.b && reLoneMark().MatchString(gap):
				cost = 4 // «3x8 aprox 60kg»
			case far(g, l):
				cost = 5
			default:
				return never
			}
		case reGlue().MatchString(gap):
			if at[0] >= g.b && strings.Contains(gap, ":") {
				cost = .5 // «1x8: 70kg 3x5»
			}
		case reSoftGap().MatchString(gap):
			cost = 1
		default:
			cost = 2
		}
		if (len(sets) == 1 || len(loads) == 1) && cost >= 1 && ofWarm(g, l) {
			cost += nothing // «3x8, 20kg de calentamiento»
		}
		if g.bar {
			cost += bare // «barra 1x8 70kg, 3x5»
		}
		if at[1] <= g.a {
			cost += .3
		}
		for _, o := range loads {
			if o[0] >= min(g.b, at[1]) && o[1] <= max(g.a, at[0]) {
				cost += .5
			}
		}
		return cost
	}
	// rest es lo que cuestan los kilos que hay entre dos series y no son de ninguna de ellas.
	rest := func(from, to, x, y int) (cost float64) {
		for l, at := range loads {
			if at[0] < from || at[1] > to || l == x || l == y {
				continue
			}
			a, b := from, to
			for _, o := range []int{x, y} {
				if o >= 0 && o < l {
					a = max(a, loads[o][1])
				} else if o > l {
					b = min(b, loads[o][0])
				}
			}
			if !between(a, b) {
				cost += orphan
			}
		}
		return cost
	}
	type state struct {
		cost float64
		own  []int
	}
	states := []state{{}}
	for i := range len(sets) + 1 {
		from, to := 0, len(line)
		if i > 0 {
			from = sets[i-1].b
		}
		if i < len(sets) {
			to = sets[i].a
		}
		var out []state
		options := []int{-1}
		if i < len(sets) {
			next := len(line)
			if i+1 < len(sets) {
				next = sets[i+1].a
			}
			for l, at := range loads {
				if at[0] >= from && at[1] <= next {
					options = append(options, l)
				}
			}
		}
		for _, o := range options {
			cost := 0.0
			if i < len(sets) {
				cost = nothing
				if o >= 0 {
					cost = pair(sets[i], o)
				}
			}
			best := state{cost: -1}
			for _, s := range states {
				last := -1
				if i > 0 {
					last = s.own[i-1]
				}
				if o >= 0 && last >= o {
					continue
				}
				if c := s.cost + cost + rest(from, to, last, o); best.cost < 0 || c < best.cost {
					best = state{c, append(slices.Clone(s.own), o)}
				}
			}
			if best.cost >= 0 {
				out = append(out, best)
			}
		}
		states = out
	}
	return slices.MinFunc(states, func(a, b state) int { return cmp.Compare(a.cost, b.cost) }).own[:len(sets)]
}

// parseWarm interpreta una línea que habla de aproximación o de calentamiento. La marca solo es de
// la serie que tiene pegada («1x8 40kg aprox, 3x5 70kg», «3x5 70kg, calentamiento 1x8 40kg»); los
// kilos sueltos («calentamiento con 40kg») y lo demás («calentamiento en cinta») son una nota. En la
// duda, las series cuentan.
func parseWarm(line string, nm names) (parsedLine, bool) {
	marks := reRamp().FindAllStringIndex(line, -1)
	if len(marks) == 0 || tooLong(line, marks) {
		return parsedLine{}, false
	}
	all, loose := blocks(line, marks)
	if len(all) > 0 && marks[0][0] < all[0].a {
		if _, ok := nm.exact(cleanName(line[:all[0].a])); ok {
			marks = marks[1:] // «Zancada 3D de calentamiento» se llama así
		}
	}
	total := 0
	for _, g := range all {
		total += g.sets
	}
	for _, m := range marks {
		a, b := warmLoads(line, m, all, loose)
		i, about := marked(line, m, all, nm), reAbout().MatchString(line[:m[1]])
		if slices.ContainsFunc(all, func(g block) bool { return g.a < m[0] && g.b > m[1] }) {
			continue // «3x8 aprox 60kg»
		}
		if i >= 0 && all[i].far && (all[i].load[0] == all[i].a) == (m[1] <= all[i].a) {
			about = true // «3x5, 70kg aprox» o «calentamiento 40kg, 3x8»: la marca está con los kilos
		}
		if about && b-a <= m[1]-m[0] && (i < 0 || all[i].kg >= heaviest(all, i)) {
			continue // «rir 2 aprox»: el RIR, más o menos
		}
		if a < b {
			a, b = closeParens(line, a, b)
			if line[b-1] != ')' {
				b = withEffort(line, a, b, false)
			}
			cut, said := asideOf(line, a, b, all, nm)
			p := readLine(without(cut, a, b), nm)
			if total > 0 && len(p.Ex.Sets) > total || slices.ContainsFunc(all, func(g block) bool { return g.b > a && g.a < b }) {
				continue // ni una serie de más, ni una sin sus kilos
			}
			p.Ex.Note = joinNote([]string{strings.Trim(line[a:b], "()"), said, p.Ex.Note})
			return p, true
		}
		if i < 0 {
			continue
		}
		if len(all) == 1 && len(loose) == 0 {
			p := readLine(strings.TrimLeft(line[:counted(line, m[0])]+" "+strings.TrimLeft(line[m[1]:], " "), separators), nm)
			p.Ex.ramp()
			return p, true
		}
		g := all[i]
		a, b = min(counted(line, m[0]), g.a), max(m[1], g.b)
		if g.bar && b == m[1] {
			b += len(reBarNext().FindString(line[b:])) // «1x10 calentamiento con barra»
		}
		if m[1] <= g.a && strings.HasSuffix(strings.TrimSpace(line[:a]), "(") { // «(aprox: 1x10 20kg, 2x8 40kg)»
			if end := strings.IndexByte(line[b:], ')'); end >= 0 {
				b += end
			}
		}
		a, b = closeParens(line, a, b)
		b = withEffort(line, a, b, line[b-1] != ')' && reOwnEffort().MatchString(line[b:]))
		rest := without(line, a, b)
		if g.load != nil && g.load[0] > g.a && i+1 < len(all) && all[i+1].load == nil && m[1] <= g.a && strings.TrimSpace(line[g.b:all[i+1].a]) == "" {
			rest = without(line, a, g.load[0]) // «aprox 1x8 70kg 3x5»
		}
		if g.load != nil && g.load[0] > g.a && i > 0 && all[i-1].load == nil && strings.TrimSpace(line[all[i-1].b:g.a]) == "" {
			rest = line[:a] + line[g.load[0]:g.load[1]] + " " + line[b:] // «3x8 1x5 40kg aprox»: los kilos son de las dos
		}
		said := ""
		if rest == without(line, a, b) {
			var cut string
			cut, said = asideOf(line, a, b, all, nm)
			rest = without(cut, a, b)
		}
		p, warm := readLine(rest, nm), readLine(line[a:counted(line, m[0])]+" "+line[m[1]:b], nm)
		if len(p.Ex.Sets) == 0 || len(warm.Ex.Sets) == 0 || len(p.Ex.Sets)+len(warm.Ex.Sets) > total {
			continue
		}
		warm.Ex.ramp()
		at := 0
		if i > 0 {
			at = min(len(readLine(reRamp().ReplaceAllString(line[:a], " "), nm).Ex.Sets), len(p.Ex.Sets))
		}
		p.Ex.Sets = slices.Insert(p.Ex.Sets, at, warm.Ex.Sets...)
		p.Ex.PerSide = p.Ex.PerSide || warm.Ex.PerSide
		p.Ex.plain = p.Ex.plain || warm.Ex.plain
		p.Ex.measure(nm.kind(p.Ex.Key))
		p.Ex.Note = joinNote([]string{p.Ex.Note, warm.Ex.Name, warm.Ex.Note, said})
		return p, true
	}
	return parsedLine{}, false
}

// tooLong: así no es una línea de series, y mirarla costaría.
func tooLong(line string, marks [][]int) bool { return len(marks) > 10 || len(line) > 1000 }

func (e *exerciseLog) ramp() {
	for i := range e.Sets {
		e.Sets[i].Type = setRamp
	}
}

// without quita line[a:b] de la línea, y lo que lo unía con lo de detrás («y luego»).
func without(line string, a, b int) string {
	return strings.TrimLeft(line[:a]+" "+line[b+len(reThen().FindString(line[b:])):], separators)
}

// asideOf quita de la línea lo que se comenta entre el calentamiento, line[a:b], y las series de
// detrás, si delante solo está el nombre: «squat calentamiento 1x8 40kg dolor ingle, 3x5 60kg».
func asideOf(line string, a, b int, all []block, nm names) (rest, said string) {
	i := slices.IndexFunc(all, func(g block) bool { return g.a >= b })
	if i < 0 || slices.ContainsFunc(all, func(g block) bool { return g.b <= a }) {
		return line, ""
	}
	between := line[b:all[i].a]
	said = strings.Trim(between, separators+"()")
	if _, ok := nm.resolve(cleanName(line[:a])); !ok || reLoad().MatchString(between) || reEffort().MatchString(between) || reRamp().MatchString(between) ||
		reThen().FindString(between) == between || strings.HasPrefix(" "+said, cmp.Or(reBeside().FindString(" "+said), "\x00")) {
		return line, ""
	}
	return line[:b] + " " + line[all[i].a:], said
}

// withEffort alarga line[a:b] con el RIR de detrás si es suyo: seguro, o porque las de trabajo van
// después o ya dicen el suyo.
func withEffort(line string, a, b int, own bool) int {
	if e := reNextEffort().FindStringIndex(line[b:]); e != nil && (own || reEffort().MatchString(line[:a]) || reGroup().MatchString(line[b+e[1]:])) {
		b += e[1]
	}
	return b
}

// closeParens alarga line[a:b] con los paréntesis que deja a medias.
func closeParens(line string, a, b int) (int, int) {
	head := strings.TrimRight(line[:a], " ")
	if strings.HasSuffix(head, "(") {
		if end := strings.IndexByte(line[b:], ')'); end >= 0 && !reGroup().MatchString(line[b:b+end]) {
			b += end + 1
		}
		if line[b-1] == ')' {
			a = len(head) - 1
		}
	} else if inParens(line[a:b]) {
		if end := strings.IndexByte(line[b:], ')'); end >= 0 {
			b += end + 1
		}
	}
	return a, b
}

// warmLoads busca los kilos sueltos de una marca: «calentamiento con 20kg y 40kg», «40kg de
// calentamiento». Si no hay otra cosa en la línea, no los da.
func warmLoads(line string, m []int, all []block, loose [][]int) (a, b int) {
	a, b = m[0], m[1]
	n := 0
	for _, l := range slices.Backward(loose) {
		apart := ",+" // de la marca; y de los otros kilos, un paréntesis
		if a < m[0] {
			apart = "("
		}
		if l[1] <= a && reWarmFrom().MatchString(line[l[1]:a]) && !strings.ContainsAny(line[l[1]:a], apart) {
			a, n = l[0], n+1
		}
	}
	if !strings.Contains(line[m[0]:m[1]], ")") {
		for _, l := range loose {
			re := reWarmFrom()
			if b == m[1] {
				re = reWarmTo()
			}
			if l[0] >= b && re.MatchString(line[b:l[0]]) {
				b, n = l[1], n+1
			}
		}
	}
	if n == 0 || n == len(loose) && len(all) == 0 {
		return 0, 0
	}
	if open := strings.LastIndexAny(line[:a], "(,;+·"); open >= 0 && !strings.ContainsAny(line[open:a], "0123456789") {
		a = open + 1 // «3x5 70kg, barra 20kg de calentamiento»
		for a < m[0] && !utf8.RuneStart(line[a]) {
			a++
		}
	}
	return a, b
}

func isAbout(line string, m []int) bool {
	return strings.Contains(strings.ToLower(line[m[0]:m[1]]), "aprox")
}

// closeness es cuánto une lo que hay entre una serie y su marca: 3, pegadas; 2, con un guion o un
// punto de los de la app; 1, con una coma; 0, hay otra cosa.
func closeness(gap string) int {
	for i, signs := range []string{" \t:(", " \t:(·•|–—-", " \t:(·•|–—-,;.)"} {
		if strings.Trim(gap, signs) == "" {
			return 3 - i
		}
	}
	return 0
}

// heaviest es la carga más alta de las series, sin la de i.
func heaviest(all []block, i int) (kg float64) {
	for j, g := range all {
		if j != i {
			kg = max(kg, g.kg)
		}
	}
	return kg
}

// marked dice de qué serie es una marca; -1, de ninguna. a y b son cuánto la unen (closeness) a la de
// detrás y a la de delante: gana la más pegada y, a igualdad, la que pesa menos. Si no está claro, no es
// de ninguna.
func marked(line string, m []int, all []block, nm names) int {
	after := slices.IndexFunc(all, func(g block) bool { return g.a >= m[1] })
	before := after - 1
	if after < 0 {
		before = len(all) - 1
	}
	if no := reNoWarm().FindString(line[:m[0]]); no != "" && (after <= 0 || !reJoin().MatchString(strings.TrimSpace(no))) {
		return -1 // «sin calentamiento»
	}
	a, b := 0, 0
	mark, text := line[m[0]:m[1]], strings.TrimLeft(line[m[1]:], " :-–—")
	// «1x10 calentamiento con barra»: la de delante.
	light := before >= 0 && all[before].bar && reBarNext().MatchString(text)
	unknown := func(i int) bool { return all[i].kg == 0 && !all[i].bar }
	if after >= 0 {
		gap := line[m[1]:all[after].a]
		if light {
			gap = gap[len(reBarNext().FindString(gap)):]
		}
		a = closeness(gap)
		switch {
		case len(all) > 1 && reWith().MatchString(gap):
			a = 3 // «calentamiento con 1x8 40kg»
		case a == 0 && reThen().FindString(gap) == gap:
			a = 1 // «1x8 40kg de calentamiento y luego 3x5»
		case a > 1 && all[after].kg >= workingShare*heaviest(all, after) && !strings.Contains(gap, ":") && counted(line, m[0]) < m[0]:
			a = 0 // «2 series de aproximación 3x8 60kg»: habla de otras
		}
		if strings.Contains(mark, ")") || strings.HasSuffix(mark, ".") && !isAbout(line, m) {
			a = min(a, 1)
		}
	}
	from := 0
	if before >= 0 {
		from = all[before].b
	}
	if a > 1 {
		// «10 min de calentamiento: 3x5»: eso es lo que se hizo para calentar.
		if name := cleanName(strings.TrimLeft(line[min(from, m[0]):m[0]], " )")); !reJoin().MatchString(name) && name != "" && (from > 0 || strings.ContainsAny(name, ",;+(·•|.0123456789") || strings.Contains(name, " - ")) {
			if _, ok := nm.resolve(name); !ok {
				a = 0
			}
		}
	}
	enclosed := strings.HasSuffix(strings.TrimSpace(line[:m[0]]), "(") && a > 1
	if before >= 0 && !enclosed && all[before].b <= m[0] {
		b = closeness(line[all[before].effort:max(m[0], all[before].effort)])
	}
	if r, _ := utf8.DecodeRuneInString(text); b > 0 && a == 0 && !light && !strings.Contains(mark, ")") && (unicode.IsLetter(r) || unicode.IsDigit(r)) && !reOwnEffort().MatchString(text) &&
		!(b == 3 && isAbout(line, m) && reEasy().MatchString(line[m[1]:])) {
		b = 0 // «calentamiento en cinta», «calentamiento 10 min»
	}
	dot := b > 0 && a > 1 && strings.HasSuffix(mark, ".") && !strings.HasPrefix(line[m[1]:], ":")
	if dot {
		a = b // «aprox. 3x5»: el punto no dice de cuál es
	}
	if b > 0 && reOfWarm().MatchString(mark) {
		a = min(a, b-1) // «1x8 40kg de calentamiento»
	}
	switch {
	case a == 0 && b == 0:
		return -1
	case a == b && (unknown(before) || unknown(after) || all[before].kg == all[after].kg):
		return -1
	case a > b && b > 0 && all[after].kg > all[before].kg:
		return -1 // «1x8 40kg, aprox 3x5 70kg»: no está claro
	case a > b || a == b && all[after].kg < all[before].kg:
		before, b = after, a
		if a == 1 && !dot {
			return -1
		}
	}
	if b == 1 && (!isAbout(line, m) || len(all) > 1 && all[before].kg >= workingShare*heaviest(all, before)) {
		return -1
	}
	return before
}

// counted es dónde empieza una marca, con las series que dice: «2 series de calentamiento».
func counted(line string, at int) int {
	if m := reCount().FindStringSubmatchIndex(line[:at]); m != nil && !reEndEffort().MatchString(line[:at]) {
		return m[3]
	}
	return at
}

// inParens dice si al final de s hay un paréntesis abierto.
func inParens(s string) bool { return strings.LastIndexByte(s, '(') > strings.LastIndexByte(s, ')') }

// expand convierte grupos y cargas en series.
func expand(groups []group, loads []weight, seconds int, rir *int) []setLog {
	// «4x6 4x6 50kg»: el mismo grupo repetido es una errata, salvo con otra carga.
	var gs []group
	for i, g := range groups {
		if i > 0 {
			was := groups[i-1]
			if g.sets == was.sets && g.value == was.value && g.unit == was.unit && (len(g.kg) == 0 || slices.Equal(g.kg, was.kg)) {
				continue
			}
		}
		gs = append(gs, g)
	}
	if len(gs) == 0 {
		gs = []group{{sets: 1}}
		if seconds > 0 {
			gs[0].value, gs[0].unit = float64(seconds), "s"
		}
	}
	var out []setLog
	for _, g := range gs {
		for i := 0; i < g.sets; i++ {
			s := setLog{}
			switch g.unit {
			case "s":
				s.Seconds = int(g.value)
			case "min":
				s.Seconds = int(g.value * 60)
			case "m":
				s.Meters = g.value
			default:
				s.Reps = int(g.value)
			}
			switch {
			case len(g.kg) == g.sets:
				s.Kg = g.kg[i]
			case len(g.kg) > 0:
				s.Kg = g.kg[len(g.kg)-1]
			case len(loads) > 0:
				s.Kg = loads[len(loads)-1].kg
			}
			out = append(out, s)
		}
	}
	for i := range out {
		if len(loads) == len(out) {
			out[i].Kg = loads[i].kg // «1x8 1x6 1x4 50/60/70kg»
		}
		if rir != nil {
			v := *rir
			out[i].RIR = &v
		}
	}
	return out
}

func subm(s string, m []int, i int) string {
	if m[2*i] < 0 {
		return ""
	}
	return s[m[2*i]:m[2*i+1]]
}

func overlaps(spans []span, a, b int) bool {
	for _, s := range spans {
		if a < s.b && b > s.a {
			return true
		}
	}
	return false
}

// separators son los signos que separan y no dicen nada en una punta, también los de lo que
// escribe la app («4×6–10 · 20 kg · RIR 2», «1×8 + 3×5», «Remo — 3×8»).
const separators = " \t.,;:|·•+/-–—"

// named dice si un texto puede ser el nombre de un ejercicio: «10», «x 10» o «8 reps», no.
func named(s string) bool {
	return strings.ContainsFunc(reCounts().ReplaceAllString(s, ""), unicode.IsLetter)
}

// cleanName quita al nombre la puntuación de las puntas.
func cleanName(s string) string { return strings.Trim(s, separators+"(") }

// bareName quita a un nombre que no se reconoce lo que no es suyo, si así se reconoce.
func bareName(name string, nm names) (bare, beside string) {
	if _, ok := nm.resolve(name); ok {
		return name, ""
	}
	bare = reLabel().ReplaceAllString(name, "")
	if loc := reBeside().FindStringIndex(bare); loc != nil {
		bare, beside = bare[:loc[0]], strings.Trim(bare[loc[0]:], separators+"()")
		switch strings.ToLower(beside) {
		case "a", "x", "por", "at", "con", "unos":
			beside = ""
		}
	}
	if _, ok := nm.resolve(bare); !ok {
		return name, ""
	}
	return cleanName(bare), beside
}

func joinNote(parts []string) string {
	var out []string
	for _, p := range parts {
		for x := range strings.FieldsFuncSeq(p, func(r rune) bool { return strings.ContainsRune(";|·•", r) }) {
			x = strings.TrimRight(strings.TrimLeft(x, separators+")"), separators+"(")
			if !strings.Contains(x, "(") { // el que cierra se fue con otra cosa: «(rir 2, lento)»
				x = strings.TrimRight(x, separators+")")
			}
			if !strings.Contains(x, ")") {
				x = strings.TrimLeft(x, separators+"(")
			}
			if x != "" && !slices.Contains([]string{"y", "e", "a", "con", "and", "with"}, x) {
				out = append(out, x)
			}
		}
	}
	return strings.Join(out, ", ")
}

// leadingName busca al principio del texto el nombre de un ejercicio (de más a menos palabras)
// y devuelve el resto como nota. Si hasta la coma sigue diciendo cosas de un ejercicio («puente
// de glúteo con pausa»), el nombre es todo: puede ser otro.
func leadingName(text string, nm names) (name, rest string, ok bool) {
	words := strings.Fields(strings.ReplaceAll(text, ",", " , "))
	join := func(from, to int) string {
		return strings.ReplaceAll(strings.Join(words[from:to], " "), " ,", ",")
	}
	clause := func(from int) int {
		if i := slices.Index(words[from:], ","); i >= 0 {
			return from + i
		}
		return len(words)
	}
	for n := min(len(words), maxNameWords); n >= 1; n-- {
		key, found := nm.exact(join(0, n))
		if !found || words[n-1] == "," {
			continue
		}
		if end := clause(n); end > n {
			if all, sure := nm.resolve(join(0, end)); sure && all != key || !sure && nm.terms(join(n, end)) > 0 {
				n = end
			}
		}
		return join(0, n), joinNote([]string{join(n, len(words))}), true
	}
	end := clause(0)
	if end == 0 || reHow().MatchString(text) {
		return "", text, false
	}
	if _, sure := nm.resolve(join(0, end)); sure || nm.resembles(join(0, end)) {
		return join(0, end), joinNote([]string{join(end, len(words))}), true
	}
	return "", text, false
}

// fold deja un nombre listo para comparar: minúsculas, sin tildes ni signos.
func fold(s string) string {
	return strings.Join(textx.Words(s), " ")
}
