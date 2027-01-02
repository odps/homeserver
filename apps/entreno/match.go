package entreno

import (
	"cmp"
	"fmt"
	"math/bits"
	"slices"
	"strings"
	"sync"
	"unicode"

	"homeserver/platform/app"
)

// matcher reconoce el ejercicio de un nombre escrito a mano, por los nombres del catálogo y
// los de la persona («Pressa» → prensa), que mandan.
type matcher struct {
	user    map[string]string     // los de la persona. Nombre plegado → clave
	catalog map[string]string     // los del catálogo, iguales para todos: no se tocan
	mine    []alias               // los de la persona, en palabras
	customs map[string]customData // sus ejercicios propios: clave → nombre y cómo se mide
	seen    map[string]word       // palabras ya miradas: una importación repite las mismas
}

// matchKind es cuánto se parece un nombre al ejercicio que se le ha encontrado.
type matchKind int

const (
	matchNone   matchKind = iota
	matchLikely           // puede ser otro: se pregunta antes de guardarlo
	matchSure             // es ese: una falta de letras, o palabras que no lo cambian
	matchExact            // se llama así
)

// alias es un nombre en palabras comparables (canon), sin repetir.
type alias struct {
	folded, key string
	words       []string
	from        int // fromUser, fromOwn o fromExtra
}

const (
	fromUser = iota
	fromOwn
	fromExtra // de wger: cede ante los del catálogo propio
)

func newAlias(folded, key string, from int) alias {
	a := alias{folded: folded, key: key, from: from}
	for w := range strings.FieldsSeq(folded) {
		if w = canon(root(w)); w != "" && !slices.Contains(a.words, w) {
			a.words = append(a.words, w)
		}
	}
	return a
}

// catalogNames son los nombres de los dos catálogos. No cambian con el programa en marcha: se
// montan una vez.
var catalogNames = sync.OnceValue(func() (n struct {
	keys  map[string]string
	list  []alias
	words map[string]string // palabra (root) → canon
	glued map[string]string // nombre sin espacios → clave
}) {
	n.keys, n.words, n.glued = map[string]string{}, map[string]string{}, map[string]string{}
	// Primero los de wger que no están en el catálogo propio: los del propio
	// mandan si coinciden.
	loadExternal()
	from := map[string]int{}
	for i, l := range [][]exercise{ext.extra, catalog} {
		for _, e := range l {
			for _, a := range append([]string{e.Name}, e.Aliases...) {
				if a = fold(a); a != "" {
					n.keys[a], from[a] = e.Key, fromExtra-i
					n.glued[strings.ReplaceAll(a, " ", "")] = e.Key
				}
			}
		}
	}
	for a, key := range n.keys {
		n.list = append(n.list, newAlias(a, key, from[a]))
		for w := range strings.FieldsSeq(a) {
			n.words[root(w)] = canon(root(w))
		}
	}
	return n
})

func newMatcher(user map[string]string) *matcher {
	m := &matcher{user: make(map[string]string, len(user)), catalog: catalogNames().keys, seen: map[string]word{}}
	for a, key := range user {
		if a = fold(a); a != "" {
			m.user[a] = key
		}
	}
	for a, key := range m.user {
		m.mine = append(m.mine, newAlias(a, key, fromUser))
	}
	return m
}

func (m *matcher) exact(name string) (string, bool) { return m.lookup(fold(name)) }

// lookup busca un nombre ya plegado.
func (m *matcher) lookup(folded string) (string, bool) {
	if key, ok := m.user[folded]; ok {
		return key, true
	}
	key, ok := m.catalog[folded]
	return key, ok
}

// glued busca un nombre ya plegado sin mirar los espacios: «hipthrust», «leg-press».
func (m *matcher) glued(folded string) (string, bool) {
	folded = strings.ReplaceAll(folded, " ", "")
	for _, a := range m.mine {
		if strings.ReplaceAll(a.folded, " ", "") == folded {
			return a.key, true
		}
	}
	key, ok := catalogNames().glued[folded]
	return key, ok
}

// kind es cómo se mide un ejercicio, también los propios; "", no se sabe.
func (m *matcher) kind(key string) string {
	if e, ok := lookup(key); ok {
		return e.Kind
	}
	return m.customs[key].Kind
}

func (m *matcher) terms(text string) (n int) {
	words := strings.Fields(fold(text))
	for _, w := range words {
		if catalogNames().words[root(w)] != "" {
			n++
		}
	}
	if 2*n < len(words) {
		return 0
	}
	return n
}

// resembles dice si un texto es el nombre de un ejercicio que habría que preguntar. Muchas notas
// también se parecen a uno («agarre ancho», «dolor lumbar»): tiene que empezar como un ejercicio o,
// con tres palabras del catálogo, decir un movimiento («single leg hip thrust», no «a una mano»). O
// empezar por un músculo y decir el aparato («glúteo en polea baja», no «gemelo cargado»).
func (m *matcher) resembles(text string) bool {
	words := strings.Fields(fold(text))
	if m.terms(text) >= 3 && slices.ContainsFunc(words, func(w string) bool {
		return slices.Contains(moveWords, root(w)) || slices.Contains(lateMoves, root(w))
	}) {
		return true
	}
	if len(words) > 1 && (muscleWords[root(words[0])] != "" || root(words[0]) == "femoral") && slices.ContainsFunc(words[1:], func(w string) bool {
		return slices.Contains(gearNames, root(w))
	}) && !slices.ContainsFunc(words, func(w string) bool { return slices.Contains(soreWords, root(w)) }) {
		return true
	}
	if len(words) < 2 || !slices.Contains(moveWords, root(words[0])) && (words[0] != "peso" || root(words[1]) != "muerto") {
		return false
	}
	_, how := m.match(text)
	return how == matchLikely
}

// moveWords son las palabras (root) con las que empieza el nombre de un ejercicio.
var moveWords = strings.Fields("pres remo row curl sentadila squat jalon puldown elevacion raise extension flexion zancada lunge deadlift " +
	"fondo dip dominada plancha plank apertura fly maquina machine prensa crunch encogimiento shrug patada kickback puente bridge cruce rotacion aducion abducion")

// lateMoves son las que dicen un movimiento detrás de otras.
var lateMoves = strings.Fields("muerto pul push thrust cary swing")

// gearNames es con qué se hace un ejercicio que se nombra por el músculo, y soreWords, lo que se dice
// de un músculo que duele.
var (
	gearNames = strings.Fields("polea maquina cuerda mancuerna bara sentado sentada cable machine dumbel seated")
	soreWords = strings.Fields("cargado cargada molesto molesta tocado tocada dolor duele dolorido dolorida tenso tensa fatigado fatigada recto recta")
)

func (m *matcher) name(key string) string { return exerciseName(key, m.customs[key].Name, nil) }

// resolve es match para guardar sin preguntar: lo que solo se parece no vale.
func (m *matcher) resolve(name string) (string, bool) {
	if key, how := m.match(name); how >= matchSure {
		return key, true
	}
	return "", false
}

// ask es para consultar: también entiende la clave, y de lo que solo se parece da un error que
// lo sugiere.
func (m *matcher) ask(name string) (string, error) {
	if _, ok := lookup(strings.TrimSpace(name)); ok {
		return strings.TrimSpace(name), nil
	}
	key, how := m.match(name)
	switch how {
	case matchNone:
		return "", app.Bad(fmt.Sprintf("no reconozco «%s»: búscalo con entreno_catalogo", name))
	case matchLikely:
		return "", app.Bad(fmt.Sprintf("no reconozco «%s». Se parece a «%s» (%s): pregunta si es ese", name, m.name(key), key))
	}
	return key, nil
}

var (
	// «Flexiones en rodillas» son de pecho; «flexión de rodilla», un curl femoral. Sin el plural no
	// se distinguen (root).
	rePushUp = lazyRe(`(?i)\bflexiones\b(.*\brodillas\b)`)
	rePlace  = lazyRe(`(?i)(?:^|\s+)(?:(?:del|al|el) fondo|de al lado)\b`) // «máquina del fondo»
)

// maxNameWords: un nombre con más palabras es una frase.
const maxNameWords = 12

// match busca el ejercicio de un nombre y dice cuánto se fía. Compara palabras, en cualquier
// orden. Es seguro si están todas las de un nombre conocido, con una letra mal como mucho en
// cada una, y las que sobran no cambian el ejercicio (neutral). Con otra que sobre, con una que
// falte o con dos ejercicios igual de buenos, solo se parece. Lo que va entre paréntesis y no
// dice nada de un ejercicio, no cuenta.
func (m *matcher) match(name string) (string, matchKind) {
	folded := fold(name)
	if key, ok := m.lookup(folded); ok {
		return key, matchExact
	}
	if key, ok := m.glued(folded); ok {
		return key, matchSure
	}
	h, how := m.similar(name)
	plain := rePlace().ReplaceAllString(rePushUp().ReplaceAllString(name, "push up$1"), "")
	if plain != name && (how < matchSure || h.from != fromUser) {
		h, how = m.similar(plain)
	}
	return h.key, how
}

// similar es match sin los nombres tal cual.
func (m *matcher) similar(name string) (hit, matchKind) {
	main, aside, _ := strings.Cut(name, "(")
	words := m.read(main, aside)
	if len(words) == 0 || len(words) > maxNameWords {
		return hit{}, matchNone
	}
	var sure, likely hit
	two := false // dos ejercicios igual de seguros
	for _, list := range [][]alias{m.mine, catalogNames().list} {
		for _, a := range list {
			if _, own := m.user[a.folded]; own && a.from != fromUser {
				continue // la persona llama así a otro
			}
			h, ok := a.in(words)
			if !ok {
				continue
			}
			if h.sure {
				if sure.key != "" && sure.from == fromUser && h.from != fromUser && h.matched > sure.matched && h.key != sure.key {
					two = true // su nombre es más corto que el de otro: «press» y «press banca»
				}
				switch c := h.surer(sure); {
				case sure.key == "" || c < 0:
					sure, two = h, false
				case c == 0 && h.key != sure.key:
					sure.key, two = min(h.key, sure.key), true
				}
			}
			if likely.key == "" || h.liker(likely) {
				likely = h
			}
		}
	}
	switch {
	case two:
		return sure, matchLikely
	case sure.key != "":
		return sure, matchSure
	case likely.key != "" && likely.score >= .4:
		return likely, matchLikely
	}
	return hit{}, matchNone
}

// word es una palabra escrita y las del catálogo que pueden ser.
type word struct {
	text  string   // canon
	typo  []string // con una letra mal; ninguna si text ya es una palabra conocida
	far   []string // con dos, o de una conocida: «interna» y «externa»
	known bool
}

func (m *matcher) read(main, aside string) []word {
	var out []word
	all := strings.Fields(fold(main))
	n := len(all)
	for i, f := range append(all, strings.Fields(fold(aside))...) {
		w, ok := m.seen[f]
		if !ok {
			w = m.look(root(f))
			m.seen[f] = w
		}
		if i >= n && (f == "estabilidad" || !w.known && len(w.typo) == 0 && !slices.ContainsFunc(w.far, func(o string) bool { return o[0] == f[0] })) {
			continue // «(partido)» no es «martillo», ni «(estabilidad)» una bola
		}
		if w.text == "" || slices.ContainsFunc(out, func(o word) bool { return o.text == w.text }) {
			continue
		}
		if out = append(out, w); len(out) > maxNameWords {
			break
		}
	}
	return out
}

func (m *matcher) look(r string) word {
	w := word{text: canon(r)}
	if w.text == "" {
		return w
	}
	vocabulary := catalogNames().words
	_, w.known = vocabulary[r]
	near := func(o, c string) {
		if short := min(len(r), len(o)); short < 4 || abs(len(r)-len(o)) > 2 || c == "" || c == w.text {
			return
		} else if d := typos(r, o); d == 1 && !w.known {
			w.typo = append(w.typo, c)
		} else if d == 1 || d == 2 && short >= 6 {
			w.far = append(w.far, c)
		}
	}
	for o, c := range vocabulary {
		near(o, c)
	}
	for _, a := range m.mine {
		for _, o := range a.words {
			near(o, o)
		}
	}
	return w
}

// hit es un nombre conocido que se parece a lo escrito.
type hit struct {
	key     string
	from    int
	sure    bool
	matched int
	typos   int
	size    int // palabras del nombre
	score   float64
}

// in compara el nombre con lo escrito. ok si están todas sus palabras o si están en él todas
// las escritas.
func (a alias) in(words []word) (h hit, ok bool) {
	h = hit{key: a.key, from: a.from, size: len(a.words)}
	var used uint
	far, points := false, 0.0
	for _, known := range a.words {
		at, cost := -1, 3
		for i, w := range words {
			if used&(1<<i) != 0 {
				continue
			}
			c := 3
			switch {
			case w.text == known:
				c = 0
			case slices.Contains(w.typo, known):
				c = 1
			case slices.Contains(w.far, known):
				c = 2
			}
			if c < cost {
				at, cost = i, c
			}
		}
		if at < 0 {
			continue
		}
		used |= 1 << at
		h.matched++
		switch {
		case cost == 0:
			points++
		case cost == 1:
			points += .9
			h.typos++
		case words[at].known: // otra palabra
			points += .25
			far = true
		default:
			points += .7
			far = true
		}
	}
	missing, extra := len(a.words)-h.matched, len(words)-bits.OnesCount(used)
	if h.matched == 0 || missing > 0 && (extra > 0 || len(words) < 2) {
		return h, false
	}
	h.score = 2 * points / float64(len(a.words)+len(words))
	h.sure = missing == 0 && !far
	if h.sure && extra > 0 {
		e, _ := lookup(a.key)
		for i, w := range words {
			h.sure = h.sure && (used&(1<<i) != 0 || neutral(e, w.text, words))
		}
	}
	return h, true
}

// surer es negativo si h va antes: los nombres de la persona, los del catálogo propio y los de
// wger; entre los suyos, el que explica más palabras.
func (h hit) surer(o hit) int {
	return cmp.Or(h.from-o.from, o.matched-h.matched, h.typos-o.typos)
}

func (h hit) liker(o hit) bool {
	return cmp.Or(cmp.Compare(o.score, h.score), h.from-o.from, o.size-h.size, strings.Compare(h.key, o.key)) < 0
}

// root deja igual lo que se escribe de varias formas: «mancuernas» y «mancuerna», «dumbbell» y
// «dumbell», «elevaciones» y «elevacion».
func root(w string) string {
	var out []rune
	for _, r := range w {
		if n := len(out); n > 0 && out[n-1] == r && unicode.IsLetter(r) {
			continue
		}
		out = append(out, r)
	}
	s := string(out)
	if len(s) < 4 || !strings.HasSuffix(s, "s") || strings.HasSuffix(w, "ss") || s == "pres" {
		return s
	}
	if s = s[:len(s)-1]; len(s) > 5 && strings.HasSuffix(s, "e") && strings.ContainsRune("lnr", rune(s[len(s)-2])) {
		s = s[:len(s)-1]
	}
	return s
}

// canon cambia una palabra (root) por la que usa el catálogo para lo mismo; "", si no dice nada.
func canon(w string) string {
	if c, ok := sameWord[w]; ok {
		return c
	}
	return w
}

var sameWord = map[string]string{
	"de": "", "del": "", "la": "", "el": "", "los": "", "las": "", "con": "", "en": "", "al": "", "the": "", "with": "", "on": "", "of": "", "for": "",
	"dumbel": "mancuerna", "dunbel": "mancuerna", "db": "mancuerna", "manubri": "mancuerna", "manubrio": "mancuerna",
	"barbel": "bara", "bar": "bara", "bb": "bara", "bilanciere": "bara",
	"machine": "maquina", "machin": "maquina", "machina": "maquina", "cable": "polea", "cavo": "polea", "cavi": "polea",
	"smith": "multipower", "multipres": "multipower", "kb": "ketlebel", "bench": "banca", "panca": "banca",
}

// gearWords es cómo se dice, además de su nombre, el material de un ejercicio.
var gearWords = map[string]string{"barra": "bara olimpica", "mancuerna": "mancuerna", "maquina": "maquina", "polea": "polea cuerda rope", "kettlebell": "ketlebel",
	"multipower": "multipower maquina", "banda": "banda goma band"}

// muscleWords son las palabras (root) que dicen un músculo.
var muscleWords = map[string]string{"pecho": "pecho", "pectoral": "pecho", "chest": "pecho", "espalda": "espalda", "dorsal": "espalda", "back": "espalda",
	"hombro": "hombro", "shoulder": "hombro", "bicep": "biceps", "tricep": "triceps", "cuadricep": "cuadriceps", "quad": "cuadriceps",
	"isquio": "isquios", "isquiotibial": "isquios", "hamstring": "isquios", "gluteo": "gluteo", "glute": "gluteo", "gemelo": "gemelo",
	"abdominal": "abdomen", "abdomen": "abdomen", "lumbar": "lumbar", "aductor": "aductores", "trapecio": "trapecio", "antebrazo": "antebrazo"}

// neutral dice si una palabra que sobra deja el ejercicio como estaba: su material, su músculo,
// el banco plano, el agarre ancho, los grados o cómo de fuerte se hizo. Ante la duda, no.
func neutral(e exercise, w string, all []word) bool {
	has := func(list string, w string) bool { return slices.Contains(strings.Fields(list), w) }
	switch {
	case strings.Trim(strings.TrimRight(w, "ºo"), "0123456789") == "" && w != "o":
		return true
	case has("pesado heavy ligero light suave lento slow controlado despacio tecnica estricto strict normal ejercicio exercise", w):
		return true
	case has("agare grip presa", w):
		return true
	case has("ancho ancha wide", w):
		return slices.ContainsFunc(all, func(o word) bool { return has("agare grip presa", o.text) })
	case e.Bodyweight && has("lastre lastrado lastrada weighted peso disco", w):
		return true
	case has(gearWords[e.Equipment], w), slices.Contains(e.Muscles, muscleWords[w]):
		return true
	case has("plano plana flat piana banco banca", w):
		// «Press banca inclinado», sin decir mancuernas, suele ser con barra.
		flat := !strings.Contains(e.Key, "cline") || w == "banco" ||
			w == "banca" && (e.Equipment != "mancuerna" || slices.ContainsFunc(all, func(o word) bool { return o.text == "mancuerna" }))
		return flat && strings.Contains(e.Key, "press") && slices.Contains(e.Muscles, "pecho")
	}
	return false
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

// typos son las letras que sobran, faltan, están mal o van cambiadas de sitio con la de al lado.
func typos(a, b string) int {
	ra, rb := []rune(a), []rune(b)
	last := make([]int, len(rb)+1)
	prev := make([]int, len(rb)+1)
	cur := make([]int, len(rb)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(ra); i++ {
		cur[0] = i
		for j := 1; j <= len(rb); j++ {
			cost := 1
			if ra[i-1] == rb[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
			if i > 1 && j > 1 && ra[i-1] == rb[j-2] && ra[i-2] == rb[j-1] {
				cur[j] = min(cur[j], last[j-2]+1)
			}
		}
		last, prev, cur = prev, cur, last
	}
	return prev[len(rb)]
}

// exerciseName es el nombre para enseñar de una clave (o el escrito).
func exerciseName(key, written string, custom map[string]string) string {
	if e, ok := lookup(key); ok {
		return e.Name
	}
	if n, ok := custom[key]; ok {
		return n
	}
	if written != "" {
		return written
	}
	return key
}
