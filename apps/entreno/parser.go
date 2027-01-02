package entreno

import (
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode"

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
//	3x8 8kg                          sin nombre: más series del ejercicio anterior
//	Rir 2 / Rir lat 2                el RIR en otra línea, para el anterior o el nombrado
//	Squat 1x8 40kg aprox, 3x5 70kg   las de «aprox» o «calentamiento» no cuentan (parseRamp)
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

	last group // el último grupo de series, con su carga si la dice
}

// lazyRe es una expresión regular que se compila al usarla: son muchas, y este paquete
// va en un binario del que casi todos los procesos ejecutan otra app.
func lazyRe(expr string) func() *regexp.Regexp {
	return sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(expr) })
}

var (
	reGroup   = lazyRe(`(?i)(\d+)\s*[x×]\s*(\d+(?:[.,]\d+)?)(?:[-–—](\d+))?(?:\s*(min|seg|s|m|reps?|repeticiones))?\b(?:\s+por\s+(?:lado|mano|brazo|pierna)\b)?`)
	reLoad    = lazyRe(`(?i)(\d+(?:[.,]\d+)?(?:\s*/\s*\d+(?:[.,]\d+)?)*)\s*kg(\s*/\s*ea|\s+ea|\s+c/u|\s+por\s+(?:lado|mano|brazo|pierna|mancuerna))?\b`)
	reRIR     = lazyRe(`(?i)\br[ií]r\s*(?:(n\s*/\s*a)|([a-zñ]+\s+)?(\d+)(?:[-–—]\d+)?)?`)
	reRPE     = lazyRe(`(?i)\brpe\s*(\d+(?:[.,]5)?)`)
	reHold    = lazyRe(`(?i)\b(\d+(?:[.,]\d+)?)\s*(min|seg|s)\b`)
	reWords   = lazyRe(`(?i)\b(max|máx|progresivo|ea|kg)\b`)
	reNoRange = lazyRe(`(?i)^(?:[-–—.,]\d|(?:\s*/\s*\d+(?:[.,]\d+)?)*\s*(?:kg|kilos?)\b)`) // «3x10-20 kg»: eso son kilos
	// La marca de aproximación va justo detrás de la serie: «sin calentamiento» es una nota.
	reRamp  = lazyRe(`(?i)\b(?:series?\s+)?(?:de\s+)?(?:aprox(?:imaci[oó]n(?:es)?)?|calentamiento|warm[ -]?up)\b[.)]*`)
	reAbout = lazyRe(`(?i)\br[ií]r\s*\d+\s+aprox\.?$`)
	// Un número suelto no acaba una serie: «3x5 70kg, 2 series de calentamiento».
	reSetEnd = lazyRe(`(?i)(?:(?:[x×]\s*|[-–—]|\br[ií]r\s*|\brpe\s*[\d.,]*)\d+|\d(?:kg|s|seg|min|m)|\b(?:kg|ea|c/u|s|seg|min|m|reps?|repeticiones|lado|mano|brazo|pierna|mancuerna|max))[\s.,;:·(+–—-]*$`)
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
	kg    []float64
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
	for _, l := range loads {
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
	resembles(text string) bool // se parece a uno y empieza como un ejercicio: «press hombros»
}

type span struct{ a, b int }

// parseLine interpreta una línea.
func parseLine(line string, nm names) parsedLine {
	line = strings.TrimSpace(strings.Trim(line, "*_ "))
	letters := strings.IndexFunc(line, unicode.IsLetter) >= 0
	if line == "" || (!letters && !strings.ContainsAny(line, "0123456789")) {
		return parsedLine{}
	}
	if len([]rune(line)) <= 2 && !strings.ContainsAny(line, "0123456789") {
		return parsedLine{} // «A», «B»: marca de rutina
	}
	if p, ok := parseRamp(line, nm); ok {
		return p
	}

	// Dónde está cada cosa en la línea, para separar nombre, números y nota.
	var used []span
	mark := func(loc []int) { used = append(used, span{loc[0], loc[1]}) }

	var groups []group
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
		if g.sets <= 0 || g.sets > 20 || g.value <= 0 {
			continue
		}
		g.at = m[0]
		groups = append(groups, g)
		mark(m)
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
	} else {
		// «3x6 14kg bench press rir 2», «4x15 15kg semitese»: el nombre va
		// detrás; se toma el trozo más largo que se reconozca.
		note = joinNote(parts)
		if n, rem, ok := leadingName(note, nm); ok {
			name, note = n, rem
		}
	}

	numbers := len(groups) > 0 || len(loads) > 0 || seconds > 0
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

	ex := exerciseLog{Name: name, Note: note, PerSide: perSide}
	if name != "" {
		ex.Key, _ = nm.resolve(name)
	}
	giveLoads(groups, loads)
	ex.Sets = expand(groups, loads, seconds, rir)
	var last group
	if len(groups) > 0 {
		last = groups[len(groups)-1]
	}
	ex.plain = slices.ContainsFunc(groups, func(g group) bool { return g.unit == "" })
	ex.measure(nm.kind(ex.Key))
	if name == "" {
		return parsedLine{Kind: lineMore, Ex: ex, last: last}
	}
	return parsedLine{Kind: lineExercise, Ex: ex, last: last}
}

// parseRamp interpreta una línea con series de aproximación o de calentamiento. La marca es de las
// de antes si va pegada a ellas («1x8 40kg aprox, 3x5 70kg») y de las de después si la separa algo
// («3x5 70kg, calentamiento 1x8 40kg»). Si solo cuenta cómo se calentó («3x5 70kg, calentamiento
// en cinta»), es una nota.
func parseRamp(line string, nm names) (parsedLine, bool) {
	loc := reRamp().FindStringIndex(line)
	if loc == nil {
		return parsedLine{}, false
	}
	head, mark, after := line[:loc[0]], strings.ToLower(line[loc[0]:loc[1]]), strings.TrimSpace(line[loc[1]:])
	if !reGroup().MatchString(head) && !reHold().MatchString(head) || !reSetEnd().MatchString(head) {
		return parsedLine{}, false
	}
	if reAbout().MatchString(line[:loc[1]]) { // «rir 2 aprox»: el RIR, más o menos
		return parsedLine{}, false
	}
	tail := strings.TrimLeft(after, " .,;:·|+-–—)")
	more := reGroup().MatchString(tail)
	p, rest := parseLine(head, nm), parseLine(tail, nm)
	if !more && reLoad().MatchString(tail) {
		if !reLoad().MatchString(head) { // «3x10 aprox 50kg»: unos 50
			return parsedLine{}, false
		}
		p.Ex.Note = joinNote([]string{p.Ex.Note, line[loc[0]:]}) // «3x5 70kg, calentamiento con 40kg»
		return p, true
	}
	if len(p.Ex.Sets) == 0 || more && rest.Kind != lineMore {
		return parsedLine{}, false
	}

	prev := strings.TrimSpace(head)
	prev = prev[len(prev)-1:]
	plus, apart := prev == "+", strings.Contains("+,.;(", prev)
	closed := after == "" || strings.HasSuffix(mark, ")") || strings.IndexAny(after, ",;+|)·-–—") == 0 || rest.Kind == lineRIR && rest.For == ""
	behind := plus || apart && !closed
	if more {
		// Si no está claro, la aproximación es la que pesa menos.
		if a, b := topKg(p.Ex), topKg(rest.Ex); (!closed || apart && prev != "(") && a > 0 && b > 0 && a != b {
			behind = a > b
		}
		if behind && prev == "(" {
			if _, out, _ := strings.Cut(tail, ")"); reGroup().MatchString(out) {
				return parsedLine{}, false
			}
		}
	} else {
		text := rest.Kind == lineExercise || rest.Kind == lineNote || rest.For != "" ||
			rest.Kind == lineMore && p.Ex.Sets[len(p.Ex.Sets)-1].Seconds == 0 // «calentamiento 10 min»
		warm := !strings.Contains(mark, "aprox")
		if plus || text && (behind || warm && (apart || !closed)) {
			return parsedLine{}, false
		}
		switch {
		case rest.For != "": // «aprox fácil rir 5»
			rest.Text = rest.For
		case text:
			rest = parsedLine{Kind: lineNote, Text: tail}
		}
	}
	if behind {
		for i := range rest.Ex.Sets {
			rest.Ex.Sets[i].Type = setRamp
		}
	} else {
		p.markRamp(rest)
	}
	p.Ex.Sets = append(p.Ex.Sets, rest.Ex.Sets...)
	p.Ex.PerSide = p.Ex.PerSide || rest.Ex.PerSide
	p.Ex.plain = p.Ex.plain || rest.Ex.plain
	p.Ex.measure(nm.kind(p.Ex.Key))
	p.Ex.Note = joinNote([]string{p.Ex.Note, rest.Text, rest.Ex.Note})
	return p, true
}

// markRamp marca el último grupo y, de los de antes, los que no pesan más: «3x5 70kg, 1x12 30kg
// calentamiento». El RIR de detrás de la marca es suyo.
func (p *parsedLine) markRamp(rest parsedLine) {
	kg, first := 0.0, 0
	if p.last.sets > 0 {
		first = len(p.Ex.Sets) - p.last.sets
	}
	for _, v := range p.last.kg {
		kg = max(kg, v)
	}
	heavier := false
	for i := range p.Ex.Sets {
		st := &p.Ex.Sets[i]
		if i < first && st.Kg > kg {
			heavier = true
			continue
		}
		if st.Type = setRamp; heavier && kg == 0 {
			st.Kg = 0 // no dijo con cuánto: no es la de las otras
		}
		if st.RIR == nil && rest.Kind == lineRIR {
			st.RIR = rest.RIR
		}
	}
}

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

// cleanName quita al nombre la puntuación de las puntas.
func cleanName(s string) string { return strings.Trim(s, separators+"(") }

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
			if x != "" {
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
	if end == 0 {
		return "", text, false
	}
	if _, sure := nm.resolve(join(0, end)); sure || nm.terms(join(0, end)) >= 3 || nm.resembles(join(0, end)) {
		return join(0, end), joinNote([]string{join(end, len(words))}), true
	}
	return "", text, false
}

// fold deja un nombre listo para comparar: minúsculas, sin tildes ni signos.
func fold(s string) string {
	return strings.Join(textx.Words(s), " ")
}
