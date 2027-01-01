package hilo

import (
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"homeserver/apps/hilo/telar"
	"homeserver/platform/apptest"
)

type browser struct {
	*testing.T
	base, user string
}

func (b browser) get(path string) string {
	b.Helper()
	code, _, page := apptest.Do(b, "GET", b.base+path, b.user, nil)
	if code != http.StatusOK {
		b.Fatalf("GET %s de %s: %d", path, b.user, code)
	}
	return page
}

// post manda un formulario y da a dónde lleva; si no se puede, la página que lo dice.
func (b browser) post(path string, form ...string) (to, page string) {
	b.Helper()
	v := url.Values{"x": {""}}
	for i := 0; i+1 < len(form); i += 2 {
		v.Set(form[i], form[i+1])
	}
	code, h, page := apptest.Do(b, "POST", b.base+path, b.user, v)
	if code >= 500 {
		b.Fatalf("POST %s de %s: %d", path, b.user, code)
	}
	return h.Get("Location"), page
}

func (b browser) goes(want, path string, form ...string) {
	b.Helper()
	if to, page := b.post(path, form...); to != want {
		b.Errorf("POST %s %q lleva a %q, no a %q\n%.300s", path, form, to, want, page)
	}
}

func (b browser) has(page string, want ...string) {
	b.Helper()
	for _, s := range want {
		if !strings.Contains(page, s) {
			b.Errorf("no sale %q", s)
		}
	}
}

func (b browser) hasNot(page string, not ...string) {
	b.Helper()
	for _, s := range not {
		if strings.Contains(page, s) {
			b.Errorf("sale %q", s)
		}
	}
}

func open(t *testing.T) (*testApp, func(user string) browser) {
	e := newTestApp(t)
	base := apptest.Serve(t, e.env)
	return e, func(user string) browser { return browser{t, base, user} }
}

var (
	inline  = regexp.MustCompile(`(?i)<style|\sstyle=|\son[a-z]+=|javascript:|<script(?:>| [^>]*>[^<])`)
	filled  = regexp.MustCompile(`class="btn (acento|primary)"`)
	heading = regexp.MustCompile(`<h1[ >]`)
	mainTag = regexp.MustCompile(`(?s)<main.*</main>`)
	refresh = `http-equiv="refresh"`
)

// TestEveryState pasa por todos los estados que enseña TestSee: que salgan, sin nada en línea, con
// un titular y como mucho un botón relleno.
func TestEveryState(t *testing.T) {
	e, as := open(t)
	waits := map[string]bool{"escribiendo": true, "cola": true, "camino": true, "buscando": true}
	idle := map[string]bool{"/": true, "/puertas": true}
	for _, x := range scenes(e) {
		b := as(x[0])
		page := b.get(x[1])
		body := mainTag.FindString(page)
		if m := inline.FindString(body); m != "" {
			t.Errorf("%s%s lleva %q", x[0], x[1], m)
		}
		if n := len(heading.FindAllString(body, -1)); n != 1 && !strings.Contains(body, `class="empty"`) {
			t.Errorf("%s%s tiene %d titulares", x[0], x[1], n)
		}
		if n := len(filled.FindAllString(body, -1)); n > 1 {
			t.Errorf("%s%s tiene %d botones rellenos", x[0], x[1], n)
		}
		idle := idle[x[1]] || strings.HasPrefix(x[1], "/paso") || x[0] == "camino" // un mapa con pasos no se recarga solo
		if got := strings.Contains(page, refresh); got != (waits[x[0]] && idle) {
			t.Errorf("%s%s se actualiza sola: %v", x[0], x[1], got)
		}
	}
	for user, says := range map[string]string{
		"nueva": "Una lectura al día", "escribiendo": "Se está escribiendo. Se pidió a las 11:52", "cola": "No salió a la primera. Se vuelve a intentar a las 12:30.", "tope": "has llegado a los 40\u00a0€",
		"fallo": "No ha salido", "pedir": "Escribirla ahora", "camino": "Se está trazando el camino", "sincamino": "El camino no ha salido",
		"puerta": "Una puerta: no hace falta saber nada", "elegir": "Elige por dónde entrar", "buscando": "Se están buscando tres puertas",
		"sinpuertas": "No ha salido ninguna puerta", "nada": "No queda nada a medias", "dejadas": "Dejaste 2 madrigueras", "ana": "¿Te acuerdas?",
	} {
		as(user).has(as(user).get("/"), says)
	}
	if n := strings.Count(as("puerta").get("/"), "¿Qué lee un perro cuando huele una farola?"); n != 1 {
		t.Errorf("la puerta que manda sale %d veces", n)
	}
	b := as("doce")
	page := b.get("/mapa")
	if n := strings.Count(page, `class="de-pie"`); n != 2 {
		t.Errorf("abiertas: %d", n)
	}
	if n := strings.Count(page, `<svg class="hilo tumbado`); n != 10 {
		t.Errorf("dejadas y enteras: %d", n)
	}
	b.has(as("ultima").get("/paso/"+lastPart(t, e, "ultima")), "Aquí acaba este hilo", "Ver otras puertas")
}

func lastPart(t *testing.T, e *testApp, user string) string {
	return strings.TrimPrefix(at("", e.scan(`SELECT max(id) FROM steps WHERE owner = $1`, user)), "//")
}

func TestWelcome(t *testing.T) {
	e, as := open(t)
	b := as("ana")
	page := b.get("/")
	b.has(page, "Por qué una hora tiene 60\u00a0minutos", "nunca quién eres", "de 1,50 a 2,20\u00a0€", `name="tope"`, `value="40"`, "Empezar")
	for _, path := range []string{"/puertas", "/ajustes"} { // todavía no hay nada que ver
		if code, h, _ := apptest.Do(t, "GET", b.base+path, "ana", nil); code != http.StatusSeeOther || h.Get("Location") != "/" {
			t.Errorf("%s: %d %q", path, code, h.Get("Location"))
		}
	}
	b.has(b.get("/mapa"), "Aquí se irá dibujando lo que leas")
	for _, bad := range []string{"", "mucho", "-1", "101", "1e99", "NaN", `"><script>`} {
		to, page := b.post("/empezar", "tope", bad)
		if to != "" || !strings.Contains(page, `aria-invalid="true"`) {
			t.Errorf("tope %q: lleva a %q", bad, to)
		}
		b.hasNot(page, "<script>")
	}
	if n := e.scan(`SELECT count(*) FROM jobs`); n != 0 {
		t.Fatalf("sin empezar hay %d trabajos", n)
	}
	b.goes("/", "/empezar", "tope", "25,50")
	if got := e.today("ana").Budget.CapCents; got != 2550 {
		t.Errorf("tope: %d", got)
	}
	b.has(b.get("/"), "Se están buscando tres puertas", refresh)
}

// TestReadingDay es un día entero con formularios: puerta, lectura, opinión, seguir y repaso.
func TestReadingDay(t *testing.T) {
	e, as := open(t)
	b := as("ana")
	e.begin("ana")
	door := e.scan(`SELECT d.id FROM doors d JOIN burrows b ON b.id = d.burrow_id WHERE d.owner = 'ana' AND b.state = 'offered'`)
	b.goes("/paso/1", at("puerta", door)) // ya estaba escrita: se abre
	page := b.get("/paso/1")
	b.has(page, "Lectura secreta 1", "Un reloj en la pared", "La mejor objeción", "Pruébalo hoy", "Palabras nuevas", "Por hoy, ya está", "Ver cómo va", "Los datos se han contrastado fuera de Wikipedia",
		`href="https://en.wikipedia.org/w/index.php?title=Clock&amp;oldid=1"`, "CC BY-SA 4.0", "ejemplo.com")
	b.hasNot(page, "<details open", refresh, `aria-current="page"`)
	if a, z := strings.Index(page, "Un reloj en la pared"), strings.Index(page, "Porque se reparte bien."); z < 0 || z > a {
		t.Error("la pregunta previa va antes del texto")
	}
	if n := strings.Count(page, `<details name="previa"`); n != 3 {
		t.Errorf("opciones: %d", n)
	}
	e.work()
	b.has(b.get("/paso/1"), "Ya está escrita: 5 minutos")

	b.goes("/paso/1?dicho=tarde#fin", "/paso/1/acabar", "opinion", "lost") // la 2 ya está escrita: esa no cambia
	b.has(b.get("/paso/1?dicho=tarde"), "La siguiente ya está en marcha")
	b.goes("/paso/1?dicho=apuntado#fin", "/paso/1/acabar", "opinion", "liked")
	b.has(b.get("/paso/1"), `value="liked" aria-pressed="true"`)
	if to, page := b.post("/paso/1/acabar", "opinion", "regular"); to != "" || !strings.Contains(page, "Lectura secreta 1") {
		t.Errorf("opinión inventada: %q", to)
	}
	b.goes("/?ok=leida", "/paso/1/acabar")
	b.goes("/paso/2", "/paso/1/seguir")
	b.has(b.get("/paso/2"), "Lectura secreta 2")
	b.has(b.get("/paso/4"), "Antes, esto", "Lo cuenta el paso 3")
	if to, page := b.post("/paso/4/leer"); to != "" || strings.Contains(page, "Lectura secreta") {
		t.Errorf("un paso cerrado se abre: %q", to)
	}
	b.goes("/paso/3", "/paso/2/seguir")
	b.has(b.get("/paso/3"), "Está en la cola", refresh)

	if _, err := e.env.DB.Exec(t.Context(), `UPDATE reviews SET due_on = '2026-11-09'`); err != nil {
		t.Fatal(err)
	}
	page = b.get("/")
	b.has(page, "¿Por qué era cómodo repartir en sesenta?", "<summary>Ver la respuesta</summary>")
	b.hasNot(page, refresh) // no se cierra lo que se está mirando
	id := e.scan(`SELECT id FROM reviews ORDER BY due_on, id LIMIT 1`)
	b.goes("/?ok=olvidado", at("repaso", id), "me_acordaba", "0")

	b.goes("/puertas", "/puertas/otras", "dia", "2026-11-09")
	e.work()
	page = b.get("/puertas")
	b.has(page, "Hoy ya has pedido otras puertas")
	b.hasNot(page, "/puertas/otras")
}

func TestBurrowForms(t *testing.T) {
	e, as := open(t)
	b := as("ana")
	e.begin("ana")
	id := e.choose("ana", 0).Row
	b.goes(at("madriguera", id)+"?ok=dejada", at("madriguera", id)+"/dejar")
	b.has(b.get(at("madriguera", id)), "La dejaste aquí", "Volver a ella")
	b.has(b.get("/mapa"), "Las dejaste aquí")
	b.goes(at("madriguera", id)+"?ok=vuelta", at("madriguera", id)+"/volver")

	b.post(at("madriguera", id) + "/borrar") // sin confirmar, no
	if n := e.scan(`SELECT count(*) FROM burrows WHERE id = $1`, id); n != 1 {
		t.Fatal("se ha borrado sin confirmar")
	}
	b.goes("/mapa?ok=borrada", at("madriguera", id)+"/borrar", "confirmar", "1")
	if n := e.scan(`SELECT count(*) FROM burrows WHERE id = $1`, id); n != 0 {
		t.Error("no se ha borrado")
	}
}

func TestSettingsPage(t *testing.T) {
	e, as := open(t)
	b := as("ana")
	e.begin("ana")
	b.has(b.get("/ajustes"), "Este mes llevas", `value="40"`)
	to, page := b.post("/ajustes", "tope", "500")
	if to != "" {
		t.Errorf("tope de 500: %q", to)
	}
	b.has(page, `value="500"`, `aria-invalid="true"`)
	b.goes("/ajustes?ok=tope", "/ajustes", "tope", "12,5")
	b.has(b.get("/ajustes"), `value="12,5"`)
	b.goes("/ajustes?ok=parado", "/ajustes/parar")
	b.has(b.get("/ajustes"), "Volver a escribir", `value="12,5"`) // el que tenía
	b.goes("/ajustes?ok=parado", "/ajustes", "tope", "0")         // no dice que haya cambiado
	b.has(b.get("/ajustes"), `value="12,5"`)
	if got := e.today("ana").Budget; got.CapCents != 0 || !got.Reached {
		t.Errorf("parado: %+v", got)
	}
}

// TestOthersAreNotThere: lo de otra persona no está, ni para verlo ni para tocarlo.
func TestOthersAreNotThere(t *testing.T) {
	e, as := open(t)
	scenes(e)
	e.begin("eva")
	id := func(table string) int64 { return e.scan(`SELECT max(id) FROM ` + table + ` WHERE owner = 'ana'`) }
	step, burrow, door, review := id("steps"), id("burrows"), id("doors"), id("reviews")
	offered := e.scan(`SELECT max(s.id) FROM steps s JOIN burrows b ON b.id = s.burrow_id WHERE s.owner = 'ana' AND b.state = 'offered'`)
	base, before := as("eva").base, e.scan(`SELECT sum(seq) FROM changes WHERE owner = 'ana'`)
	for _, x := range []struct{ method, path string }{
		{"GET", at("paso", step)}, {"POST", at("paso", step) + "/leer"}, {"POST", at("paso", step) + "/escribir"}, {"POST", at("paso", step) + "/acabar"}, {"POST", at("paso", step) + "/seguir"},
		{"GET", at("madriguera", burrow)}, {"POST", at("madriguera", burrow) + "/dejar"}, {"POST", at("madriguera", burrow) + "/volver"}, {"POST", at("madriguera", burrow) + "/borrar"},
		{"POST", at("puerta", door)}, {"POST", at("repaso", review)}, {"GET", "/paso/x"}, {"GET", "/paso/0"},
	} {
		form := url.Values{"confirmar": {"1"}, "opinion": {"liked"}, "me_acordaba": {"1"}}
		if x.method == "GET" {
			form = nil
		}
		if code, _, page := apptest.Do(t, x.method, base+x.path, "eva", form); code != http.StatusNotFound || strings.Contains(page, "minutos?") {
			t.Errorf("%s %s: %d", x.method, x.path, code)
		}
		if code, _, _ := apptest.Do(t, x.method, base+x.path, "", form); code != http.StatusUnauthorized {
			t.Errorf("%s %s sin cuenta: %d", x.method, x.path, code)
		}
	}
	// Lo ofrecido y sin elegir tampoco existe para quien es.
	if code, _, _ := apptest.Do(t, "GET", base+at("paso", offered), "ana", nil); offered == 0 || code != http.StatusNotFound {
		t.Errorf("una lectura sin elegir: %d", code)
	}
	if after := e.scan(`SELECT sum(seq) FROM changes WHERE owner = 'ana'`); after != before {
		t.Error("ha cambiado algo de otra persona")
	}
}

// TestModelTextIsEscaped: todo lo que escribe el modelo es texto de fuera, y a una dirección que no
// sea https no se enlaza.
func TestModelTextIsEscaped(t *testing.T) {
	e, as := open(t)
	const evil = `<script>alert(1)</script><b onclick="x">`
	door := telar.Puerta{Pregunta: "Puerta " + evil, PreguntaGrande: "Grande " + evil, Porque: "Porque " + evil, Campo: evil}
	path := testPath(door)
	path.Madriguera = "Nombre " + evil
	for i := range path.Pasos {
		path.Pasos[i].Pregunta, path.Pasos[i].DeQueVa = "Paso "+evil, "Va de "+evil
		path.Pasos[i].Explica[0].Idea = "Idea " + evil
	}
	l := testReading(1)
	for _, s := range []*string{&l.Titulo, &l.Entradilla, &l.Antes, &l.Previa.Pregunta, &l.Previa.PorQue, &l.Previa.Opciones[0], &l.Apartados[0].Titulo, &l.Apartados[0].Parrafos[0].Texto,
		&l.Objecion.Titulo, &l.Objecion.Parrafos[0].Texto, &l.EnTuVida.Texto, &l.Palabras[0].Es, &l.Repaso.Pregunta, &l.Repaso.Respuesta,
		&l.Hilos.MasAdentro.Pregunta, &l.Hilos.LaContraria.Pregunta, &l.Hilos.Puente.PorQue, &l.Fuentes[0].Titulo} {
		*s += " algo " + evil
	}
	l.Palabras = append(l.Palabras, telar.Palabra{Palabra: "<script>alert", Es: evil}, telar.Palabra{Palabra: "algo", Es: evil})
	l.Fuentes = append(l.Fuentes, telar.Fuente{Titulo: "Mala", URL: "javascript:alert(1)"}, telar.Fuente{Titulo: "Sin cifrar", URL: "http://ejemplo.com/a"},
		telar.Fuente{Titulo: "Con clave", URL: "https://yo:clave@ejemplo.com/"}, telar.Fuente{Titulo: "Datos", URL: "data:text/html,x", Contraste: true})
	l.Contrastada = false
	s := e.scene("ana")
	id, steps := s.burrow(path, 0, l, l)
	s.sql(`UPDATE steps SET opened_at = now() WHERE owner = $1 AND id = $2`, steps[0].ID)
	e.finish("ana", steps[0].UID, opinionLiked)
	s.sql(`UPDATE reviews SET due_on = '2026-11-01' WHERE owner = $1`)
	e.tx("ana", func(p person) error { return p.doorsDone(t.Context(), []telar.Puerta{door, door, door}) })

	b := as("ana")
	for _, path := range []string{"/", at("paso", steps[0].ID), at("paso", steps[1].ID), at("paso", steps[2].ID), "/mapa", at("madriguera", id), "/puertas"} {
		page := b.get(path)
		if m := inline.FindString(strings.ReplaceAll(mainTag.FindString(page), "&lt;b onclick=", "")); m != "" {
			t.Errorf("%s: sale %q sin escapar", path, m)
		}
		b.hasNot(page, "<b onclick", "<script>alert")
		b.has(page, "&lt;script&gt;alert(1)")
	}
	page := b.get(at("paso", steps[0].ID))
	b.has(page, "Mala", "Sin cifrar", "Con clave", "No se ha contrastado fuera de Wikipedia", `popovertarget="p3"`)
	b.hasNot(page, `href="javascript`, `href="http://`, "yo:clave", `href="data`)
	if strings.Contains(e.logs.String(), "alert") {
		t.Error("el registro lleva lo leído")
	}
}

func TestFindWord(t *testing.T) {
	for _, c := range []struct{ text, word, want string }{
		{"El sistema sexagesimal.", "sexagesimal", "sexagesimal"},
		{"Las Olas van", "ola", "Olas"},
		{"En los relojes", "reloj", "relojes"},
		{"consola", "sol", ""}, {"solar", "sol", ""}, {"nada", "", ""}, {"", "sol", ""},
		{"¿Qué es Umwelt?", "umwelt", "Umwelt"},
		{"İ y después área", "área", "área"},
	} {
		got := ""
		if from, to := findWord(c.text, c.word); from >= 0 {
			got = c.text[from:to]
		}
		if got != c.want {
			t.Errorf("%q en %q: %q", c.word, c.text, got)
		}
	}
}

// TestProse: el texto sale entero, y cada palabra se marca una sola vez, donde aparece primero.
func TestProse(t *testing.T) {
	text := []sectionDTO{{Title: "Uno", Paragraphs: []paragraphDTO{{Text: "Un reloj y otro reloj, de base 60."}, {Text: "Otro reloj."}}}}
	out, words := proseOf(text, []wordDTO{{Word: "reloj"}, {Word: "base 60"}, {Word: "cuarzo"}})
	var marked []string
	for i, p := range out[0].Paragraphs {
		all := ""
		for _, x := range p {
			all += x.Text
			if x.Word != 0 {
				marked = append(marked, x.Text)
			}
		}
		if strings.ReplaceAll(all, "\u00a0", " ") != text[0].Paragraphs[i].Text {
			t.Errorf("se ha perdido texto: %q", all)
		}
	}
	if !slices.Equal(marked, []string{"reloj", "base\u00a060"}) || !words[0].InText || words[2].InText {
		t.Errorf("marcadas: %q, %+v", marked, words)
	}
	for in, want := range map[string]string{
		"Uno —dos— y 300 a. C.":                "Uno —\u2060dos\u2060— y 300\u00a0a.\u00a0C.",
		"De 5 a 7 minutos, en base 60.":        "De 5\u00a0a 7\u00a0minutos, en base\u00a060.",
		"En el siglo XVI eran 3.600 segundos":  "En el siglo\u00a0XVI eran 3.600\u00a0segundos",
		"Son 24 extraordinariamente largas y…": "Son 24 extraordinariamente largas y…",
	} {
		if got := tidy(in); got != want {
			t.Errorf("tidy de %q: %q", in, got)
		}
	}
}

func TestSources(t *testing.T) {
	const wiki = "https://en.wikipedia.org/w/index.php?title=Clock&oldid=1"
	v := sourcesOf([]sourceDTO{{Title: "Clock", URL: wiki}, {Title: "Clock", URL: wiki}, {Title: "Clock", URL: wiki, Check: true}, {URL: "https://www.ejemplo.com/a", Check: true}, {URL: "ftp://x"}}, true)
	if len(v.Wiki) != 1 || v.Wiki[0] != (link{"Clock", wiki, "en inglés"}) {
		t.Errorf("Wikipedia: %+v", v.Wiki)
	}
	if len(v.Others) != 1 || v.Others[0].Title != "ejemplo.com" {
		t.Errorf("las demás: %+v", v.Others)
	}
}

// TestThread: el hilo cabe en su dibujo y es el mismo cada vez.
func TestThread(t *testing.T) {
	number := regexp.MustCompile(`-?\d+(\.\d+)?`)
	for seed := range int64(40) {
		for n := 1; n <= 9; n++ {
			var steps []stepDTO
			for i := range n {
				steps = append(steps, stepDTO{ID: string(rune('a' + i)), N: i + 1, State: []string{stateRead, workReady, "closed"}[min(2, i*3/n)]})
			}
			a, b := lay(seed, steps, "a", false), lay(seed, steps, "a", false)
			if a.Solid != b.Solid || a.Dots != b.Dots || len(a.Knots) != n {
				t.Fatalf("hilo %d de %d: no sale igual", seed, n)
			}
			if strings.Contains(a.Solid+a.Dots, "NaN") || len(number.FindAllString(a.Solid+a.Dots, -1))%2 != 0 {
				t.Fatalf("hilo %d de %d: %q %q", seed, n, a.Solid, a.Dots)
			}
		}
	}
	if v := lay(1, nil, "", false); v != nil && len(v.Knots) > 0 {
		t.Errorf("sin pasos: %+v", v)
	}
}

func TestMoney(t *testing.T) {
	m := moneyOf(budgetDTO{CapCents: 4000, SpentCents: 1240}, apptest.Day("2026-12-31"))
	if m.Cap() != "40\u00a0€" || m.Left() != 14 || m.Fill() != 31 || m.Back != "1 de enero" {
		t.Errorf("%s, %d, %d, %s", m.Cap(), m.Left(), m.Fill(), m.Back)
	}
	if m := (money{budgetDTO: budgetDTO{CapCents: 100, SpentCents: 900}}); m.Left() != 0 || m.Fill() != 100 {
		t.Errorf("pasado del tope: %d, %d", m.Left(), m.Fill())
	}
}

// TestThreadIsHonest: lo continuo es lo leído. Lo abierto y sin leer no es camino hecho, aunque haya
// varios seguidos.
func TestThreadIsHonest(t *testing.T) {
	at := func(d string) int { return strings.Count(d, "M") }
	for _, c := range []struct {
		states      []string
		solid, dots int
	}{
		{[]string{workReady, "open", "open", "open", "closed"}, 0, 4},
		{[]string{stateRead, workReady, "open", "closed"}, 1, 2},
		{[]string{stateRead, stateRead, stateRead}, 2, 0},
		{[]string{stateRead, "closed", stateRead, workWriting}, 1, 2},
	} {
		steps := sampleSteps(c.states...)
		d := lay(7, steps, "", false)
		if at(d.Solid) != c.solid || at(d.Dots) != c.dots {
			t.Errorf("%v: %d andados y %d por andar", c.states, at(d.Solid), at(d.Dots))
		}
		if d.Done != (c.dots == 0) {
			t.Errorf("%v: entera, %v", c.states, d.Done)
		}
		var path []step
		for i, s := range steps {
			x := step{ID: int64(i + 1), State: s.State, Unlocked: s.State != "closed"}
			if s.State == "open" || s.State == "closed" {
				x.State = workNone
			}
			path = append(path, x)
		}
		solid := 0
		for _, n := range viewBurrow(burrowDTO{Row: 7, Steps: dtos(path)}).Nodes {
			if n.Out != nil && !n.Out.Dots {
				solid++
			}
		}
		if solid != c.solid {
			t.Errorf("%v, de pie: %d andados", c.states, solid)
		}
	}
	if got := alt(sampleSteps(stateRead, "open", "closed", "closed")); got != "Un hilo de 4 pasos: 1 leído, 1 abierto y 2 que todavía no." {
		t.Error(got)
	}
}

// TestCapKeepsDoors: con el tope alcanzado no se tira la puerta que ya está pagada.
func TestCapKeepsDoors(t *testing.T) {
	e, as := open(t)
	scenes(e)
	b := as("caro")
	page := b.get("/puertas")
	b.has(page, "no se pueden cambiar", "Se escribirá el 1 de diciembre, o si subes el tope", "Ya está escrita", "has llegado a los 40\u00a0€")
	b.hasNot(page, "/puertas/otras", "Lista en")
	b.hasNot(b.get("/"), "/puertas/otras", "Lista en")
	to, page := b.post("/puertas/otras", "dia", "2026-11-09") // de una página vieja
	if to != "" {
		t.Errorf("lleva a %q", to)
	}
	b.has(page, "has llegado a los 40 €. Ahora no se pueden buscar otras puertas.", "Ya está escrita")
	if n := e.scan(`SELECT count(*) FROM doors WHERE owner = 'caro' AND state = 'offered'`); n != 3 {
		t.Errorf("quedan %d puertas", n)
	}
}

// TestFirstReadingIsAnnounced: la primera se escribe sola, y se dice cuál y para cuándo.
func TestFirstReadingIsAnnounced(t *testing.T) {
	e, as := open(t)
	s := e.scene("elegir")
	s.doors(realPath(t, "animales"), nil)
	s.doing("running", e.scan(`SELECT id FROM burrows`), 0, 3*time.Minute)
	b := as("elegir")
	for _, path := range []string{"/", "/puertas"} {
		page := b.get(path)
		b.has(page, "Se está escribiendo: estará hacia las 12:25", "Mirar si ya está")
		if n := strings.Count(page, "Lista en unos 30 minutos"); n != 2 {
			t.Errorf("%s: %d por escribir", path, n)
		}
	}
	b.has(b.get("/"), "Una ya se está escribiendo; si prefieres otra, elígela.")
}

// TestRefresh: la página se recarga sola solo si no hay otra cosa que hacer en ella, se puede parar,
// y no lo hace tras un formulario.
func TestRefresh(t *testing.T) {
	e, as := open(t)
	scenes(e)
	b := as("buscando")
	b.has(b.get("/"), refresh, `href="/?quieta=1"`)
	page := b.get("/?quieta=1")
	b.has(page, "Mirar si ya está")
	b.hasNot(page, refresh)
	b.hasNot(b.get("/puertas?ok=apuntado"), refresh)

	gone := e.scan(`SELECT min(id) FROM doors WHERE owner = 'ana'`)
	if _, err := e.env.DB.Exec(t.Context(), `UPDATE doors SET owner = 'buscando', state = 'gone', burrow_id = NULL WHERE id = $1`, gone); err != nil {
		t.Fatal(err)
	}
	to, page := b.post(at("puerta", gone))
	if to != "" {
		t.Errorf("lleva a %q", to)
	}
	b.has(page, "Esa puerta ya no está.")
	b.hasNot(page, refresh, "Elige otra")
}

// TestKnownGoesOn: «Esto ya lo sabía», sin leerla, lleva al paso que sigue.
func TestKnownGoesOn(t *testing.T) {
	e, as := open(t)
	scenes(e)
	b := as("pedir")
	id := e.scan(`SELECT id FROM steps WHERE owner = 'pedir' AND n = 2`)
	b.goes(at("paso", id+1)+"?ok=sabida", at("paso", id)+"/acabar", "opinion", "known")
	b.has(b.get(at("paso", id)), "La diste por sabida", "Ir al paso 3")
}

// TestOnward: el final dice por dónde se sigue de verdad.
func TestOnward(t *testing.T) {
	e, as := open(t)
	scenes(e)
	b := as("ana")
	id := e.scan(`SELECT id FROM steps s WHERE owner = 'ana' AND n = 1 AND state = 'read'`)
	b.has(b.get(at("paso", id)), "Más adentro", "Seguir</button>")
	if _, err := e.env.DB.Exec(t.Context(), `UPDATE steps SET state = 'read', read_at = now() WHERE id = $1`, id+1); err != nil {
		t.Fatal(err)
	}
	b.has(b.get(at("paso", id)), "Sigues en el paso 3")

	b = as("dejadas") // en una madriguera dejada no se escribe nada
	id = e.scan(`SELECT id FROM steps s WHERE owner = 'dejadas' AND n = 2 ORDER BY id LIMIT 1`)
	page := b.get(at("paso", id))
	b.has(page, "Dejaste aquí esta madriguera", "Volver a ella")
	b.hasNot(page, "Suele tardar")
	b.has(b.get("/"), "Ahora no tienes nada abierto", "Volver a ella")
}

func TestWait(t *testing.T) {
	now := apptest.Day("2026-11-09").Add(11 * time.Hour) // las 12:00 en Madrid
	for _, c := range []struct {
		state      string
		asked, due time.Duration // desde ahora
		left       time.Duration
		poor       bool
		want       waitView
	}{
		{state: "running", asked: -8 * time.Minute, left: 7 * time.Minute, want: waitView{Writing: true, Since: "11:52", Ready: "12:10"}},
		{state: "queued", left: 15 * time.Minute, want: waitView{Since: "12:00", Ready: "12:15"}},
		{state: "running", asked: -time.Hour, left: -5 * time.Minute, want: waitView{Writing: true, Since: "11:00", Late: true}},
		{state: "running", asked: -30 * time.Hour, left: -time.Hour, want: waitView{Writing: true, Late: true}},
		{state: "queued", due: 5 * time.Minute, left: time.Minute, want: waitView{Retry: "12:05"}},
		{state: "queued", poor: true, want: waitView{Capped: true}},
		{state: "running", poor: true, left: 5 * time.Minute, want: waitView{Writing: true, Since: "12:00", Ready: "12:05"}}, // ya no se para
	} {
		j := waiting{State: c.state, Asked: now.Add(c.asked), Due: now.Add(c.due), Affordable: !c.poor}
		if got := waitOf(j, now, c.left); got != c.want {
			t.Errorf("%+v: %+v", c, got)
		}
	}
}

// TestWritingWithoutJob: lo que se está escribiendo lo dice su fila, aunque su trabajo ya no esté.
func TestWritingWithoutJob(t *testing.T) {
	e, as := open(t)
	scenes(e)
	if _, err := e.env.DB.Exec(t.Context(), `DELETE FROM jobs WHERE owner = 'escribiendo'`); err != nil {
		t.Fatal(err)
	}
	b := as("escribiendo")
	b.has(b.get("/"), "Se está escribiendo")
}

// TestWhen: la hora sale de cuándo empezó de verdad y, en la cola, de lo que tiene delante, también si
// es de otra persona.
func TestWhen(t *testing.T) {
	e, as := open(t)
	clock, first := realPath(t, "tiempo"), realReading(t, "tiempo-1")
	s := e.scene("ana")
	b, st := s.burrow(clock, 1, first)
	s.set(st[1], workWriting)
	s.doing("running", b, st[1].ID, 8*time.Minute)
	s.sql(`UPDATE jobs SET created_at = created_at - interval '40 minutes' WHERE owner = $1`) // esperó lo suyo
	as("ana").has(as("ana").get("/"), "Se está escribiendo. Se pidió a las 11:12 y estará hacia las 12:10.")

	s = e.scene("luis")
	b, st = s.burrow(clock, 1, first)
	s.set(st[1], workQueued)
	s.doing("queued", b, st[1].ID, 5*time.Minute)
	page := as("luis").get("/") // 10 minutos que le quedan a la otra, y 18
	as("luis").has(page, "Está en la cola para escribirse. Se pidió a las 11:55 y estará hacia las 12:30.")

	s = e.scene("eva")
	b = s.plain(clock)
	s.sql(`UPDATE burrows SET path = 'queued' WHERE owner = $1`)
	s.doing("queued", b, 0, time.Minute)
	// 10 y 6; después la lectura de luis, que estaba antes que la suya, y la suya: 18 y 18.
	as("eva").has(as("eva").get("/"), "está en la cola para trazarse", "Estará hacia las 12:55.")
	as("luis").has(as("luis").get("/"), "estará hacia las 12:35.") // y el camino pasa delante
}

// TestNotEnoughLeft: si lo que queda no llega para otra lectura se dice cuánto es.
func TestNotEnoughLeft(t *testing.T) {
	e, as := open(t)
	const says = "Lo que queda este mes, 0,90\u00a0€, no llega para otra lectura."
	clock, first := realPath(t, "tiempo"), realReading(t, "tiempo-1")
	s := e.scene("ana")
	b, st := s.burrow(clock, 0, first)
	s.sql(`UPDATE steps SET opened_at = now() WHERE owner = $1 AND n = 1`)
	s.set(st[1], workQueued)
	s.doors(realPath(t, "animales"), nil)
	s.doing("queued", b, st[1].ID, 0)
	s.spent(39_10)
	p := as("ana")
	page := p.get(at("paso", st[0].ID))
	p.has(page, says, "Ver el paso 2")
	p.hasNot(page, "En la cola", "has llegado")
	e.finish("ana", st[0].UID, "")
	for _, path := range []string{"/", at("paso", st[1].ID), "/puertas", "/ajustes"} {
		page := p.get(path)
		p.has(page, says)
		p.hasNot(page, "has llegado", "Lista en", "/puertas/otras", refresh)
	}

	// Un camino sí se traza, y se dice que ahí se para.
	s = e.scene("luis")
	b = s.plain(clock)
	s.sql(`UPDATE burrows SET path = 'writing' WHERE owner = $1`)
	s.doing("running", b, 0, time.Minute)
	s.spent(39_10)
	page = as("luis").get("/")
	p.has(page, "Para escribir su primera lectura no llega lo que queda este mes", says)
	p.hasNot(page, "Estará hacia")
}

// TestStoppedPage: Ajustes dice que lo que está en marcha se acaba, antes y después de parar.
func TestStoppedPage(t *testing.T) {
	e, as := open(t)
	b := as("ana")
	e.begin("ana")
	burrow := e.choose("ana", 0)
	e.open("ana", burrow.Steps[0].ID)
	b.has(b.get("/ajustes"), "Lo que se esté escribiendo en ese momento se acaba")
	e.loom.hold = func(phase string) {
		if phase == "guion 2" {
			b.goes("/ajustes?ok=parado", "/ajustes/parar")
			b.has(b.get("/ajustes"), "Lo que se está escribiendo ahora se acaba", `value="40"`)
		}
	}
	same(t, "la que está en marcha", e.work(), "guion 2", "escribe 2")
	b.hasNot(b.get("/ajustes"), "Lo que se está escribiendo ahora se acaba")
}

// TestBridgeLinks: el puente se toca si lleva a algún sitio: a elegir la puerta o a su madriguera.
func TestBridgeLinks(t *testing.T) {
	e, as := open(t)
	b := as("ana")
	e.begin("ana")
	first := e.choose("ana", 0)
	e.open("ana", first.Steps[0].ID)
	door := e.today("ana").Doors.Items[0]
	page := b.get(at("paso", first.Steps[0].Row))
	b.has(page, "¿Y en la música?", `action="`+at("puerta", door.Row)+`"><button class="btn linea">Abrir esa puerta`)
	to, _ := b.post(at("puerta", door.Row))
	page = b.get(at("paso", first.Steps[0].Row))
	b.has(page, `href="`+to+`">Ir a su madriguera`)
	b.hasNot(page, "Abrir esa puerta")
	b.goes("/mapa?ok=borrada", to+"/borrar", "confirmar", "1")
	page = b.get(at("paso", first.Steps[0].Row))
	b.has(page, "¿Y en la música?")
	b.hasNot(page, "Ir a su madriguera", "Abrir esa puerta")
}

// TestNewBurrowsAreListed: la que se acaba de elegir sale en Hoy aunque mande otra, y dice cómo va.
func TestNewBurrowsAreListed(t *testing.T) {
	e, as := open(t)
	clock, animals := realPath(t, "tiempo"), realPath(t, "animales")
	s := e.scene("ana")
	s.burrow(clock, 0, realReading(t, "tiempo-1"))
	id := s.plain(animals)
	b := as("ana")
	for _, c := range []struct {
		path, job string
		cents     int64
		says      string
	}{{workWriting, "running", 0, "Se está trazando el camino"}, {workQueued, "queued", 39_99, "Parado por el tope"}, {workFailed, "failed", 0, "El camino no ha salido"}} {
		s.sql(`UPDATE burrows SET path = $2 WHERE owner = $1 AND id = $3`, c.path, id)
		s.sql(`DELETE FROM jobs WHERE owner = $1`)
		s.sql(`DELETE FROM spending WHERE owner = $1`)
		s.doing(c.job, id, 0, time.Minute)
		s.spent(c.cents)
		page := b.get("/")
		b.has(page, "También tienes abierto", `href="`+at("madriguera", id)+`"`, "¿Qué lee un perro", c.says)
	}
	// Sin nada escrito, la primera ya es la que manda: solo se lista la otra.
	s = e.scene("luis")
	first, second := s.plain(clock), s.plain(animals)
	s.sql(`UPDATE burrows SET path = 'writing' WHERE owner = $1`)
	s.doing("running", second, 0, time.Minute)
	page := as("luis").get("/")
	b.has(page, "Una madriguera nueva", `href="`+at("madriguera", first)+`"`)
	b.hasNot(page, `href="`+at("madriguera", second)+`"`)
}

// TestDoorsAreCounted: no se dice que hay tres puertas cuando quedan dos o una.
func TestDoorsAreCounted(t *testing.T) {
	e, as := open(t)
	s := e.scene("ana")
	s.doors(realPath(t, "animales"), nil)
	s.sql(`DELETE FROM burrows WHERE owner = $1`)
	b := as("ana")
	for _, says := range []string{"Tres preguntas que no exigen", "Dos preguntas que no exigen", "Una pregunta que no exige"} {
		page, doors := b.get("/"), b.get("/puertas")
		b.has(page, says)
		b.hasNot(page+doors, "Las tres puertas", "Se cambian las tres")
		if one := strings.HasPrefix(says, "Una"); one {
			b.has(page, "Queda una puerta")
			b.has(doors, "Queda una puerta", "Se cambia por otras tres")
		} else {
			b.has(page, "Elige por dónde entrar")
			b.has(doors, "Elige una y tira", "Se cambian por otras tres")
		}
		s.sql(`UPDATE doors SET state = 'gone' WHERE owner = $1 AND id = (SELECT max(id) FROM doors WHERE owner = $1 AND state = 'offered')`)
	}
}

// TestWelcomeSaysWhatGoesOut: lo que se consiente cuenta también lo que sale con su nombre, y la cuenta
// de lecturas es la del tope que se propone, escriba lo que escriba.
func TestWelcomeSaysWhatGoesOut(t *testing.T) {
	_, as := open(t)
	b := as("ana")
	page := b.get("/")
	b.has(page, "Para escribir y comprobar salen los temas, y nunca quién eres", "«Buenos días» de la Agenda", "Telegram", "Talia", "40\u00a0€ son unas 21 lecturas")
	for _, wrote := range []string{"200", "mucho", ""} {
		_, page := b.post("/empezar", "tope", wrote)
		b.has(page, "40\u00a0€ son unas 21 lecturas")
	}
	_, page = b.post("/empezar", "tope", "1,5")
	b.has(page, "Con menos de 3\u00a0€ al mes no sale ninguna lectura", `value="1,5"`, `aria-invalid="true"`)
}

// TestCappedIsSaid: el mapa y la madriguera dicen que lo que espera está parado por el tope.
func TestCappedIsSaid(t *testing.T) {
	e, as := open(t)
	clock := realPath(t, "tiempo")
	s := e.scene("eva")
	id := s.plain(clock)
	s.sql(`UPDATE burrows SET path = 'queued' WHERE owner = $1`)
	s.doing("queued", id, 0, time.Minute)
	s.spent(39_99)
	b := as("eva")
	page := b.get("/mapa")
	b.has(page, "El camino está parado por el tope.")
	b.hasNot(page, "Se está trazando")
	b.has(b.get(at("madriguera", id)), "Se sigue el 1 de diciembre")

	b = as("tope")
	scenes(e)
	id = e.scan(`SELECT id FROM burrows WHERE owner = 'tope'`)
	for _, path := range []string{"/mapa", at("madriguera", id)} {
		page := b.get(path)
		b.has(page, "Parado por el tope")
		b.hasNot(page, "En la cola")
	}
	b.has(b.get(at("madriguera", id)), "has llegado a los 40\u00a0€", "Cambiar el tope")
	b.has(as("cola").get("/mapa"), "En la cola")
}

// TestFailedAndCapped: lo que no ha salido lo dice igual en Hoy y en su página, y solo se ofrece probar
// otra vez si queda para lo que le falta.
func TestFailedAndCapped(t *testing.T) {
	e, as := open(t)
	clock := realPath(t, "tiempo")
	s := e.scene("ana")
	id, st := s.burrow(clock, 0, realReading(t, "tiempo-1"))
	s.sql(`UPDATE steps SET opened_at = now() WHERE owner = $1 AND n = 1`)
	s.set(st[1], workFailed)
	s.doing("failed", id, st[1].ID, time.Hour)
	s.spent(39_00)
	b := as("ana")
	see := func(retry bool, paths ...string) {
		t.Helper()
		for _, path := range paths {
			page := b.get(path)
			b.has(page, "o ha salido")
			if retry {
				b.has(page, "Probar otra vez</button>")
				b.hasNot(page, "Podrás probar otra vez")
			} else {
				b.has(page, "no llega para otra lectura")
				b.hasNot(page, "Probar otra vez</button>")
			}
		}
	}
	see(false, at("paso", st[0].ID))
	e.finish("ana", st[0].UID, "")
	see(false, "/", at("paso", st[1].ID))
	s.sql(`INSERT INTO drafts (job_id, phase, micros, sealed) SELECT id, 'guion', 1000000, 'x' FROM jobs WHERE owner = $1`)
	see(true, "/", at("paso", st[0].ID), at("paso", st[1].ID)) // faltan 90 céntimos, y queda 1 €

	s = e.scene("luis")
	id = s.plain(clock)
	s.sql(`UPDATE burrows SET path = 'failed' WHERE owner = $1`)
	s.doing("failed", id, 0, time.Hour)
	s.spent(39_99)
	b = as("luis")
	see(false, "/", at("madriguera", id))
	s.sql(`UPDATE spending SET micros = 0 WHERE owner = $1`)
	see(true, "/", at("madriguera", id))
}

// TestFullDoesNotSearch: con tres abiertas y sin puertas no se ofrece buscarlas.
func TestFullDoesNotSearch(t *testing.T) {
	e, as := open(t)
	s := e.scene("ana")
	for range 3 {
		s.plain(realPath(t, "tiempo"))
	}
	b := as("ana")
	page := b.get("/puertas")
	b.has(page, "Tienes tres madrigueras abiertas", "se buscan otras")
	b.hasNot(page, "/puertas/otras")
	s.job(jobDoors, "failed")
	page = b.get("/puertas")
	b.has(page, "Tienes tres madrigueras abiertas")
	b.hasNot(page, "/puertas/otras", "No ha salido ninguna")
}

// TestPausedWhileWriting: lo que ya se estaba escribiendo se acaba aunque se deje la madriguera, y se dice.
func TestPausedWhileWriting(t *testing.T) {
	e, as := open(t)
	scenes(e)
	s := scene{e, "leyendo"}
	s.sql(`UPDATE burrows SET state = 'paused' WHERE owner = $1`)
	id := e.scan(`SELECT id FROM steps WHERE owner = 'leyendo' AND n = 1 AND opened_at IS NOT NULL`)
	b := as("leyendo")
	page := b.get(at("paso", id))
	b.has(page, "Ver cómo va", "Se está escribiendo")
	b.hasNot(page, "vuelve a ella")
}

// TestKnownIsNotReading: dar algo por sabido sin leerlo no es haber leído hoy.
func TestKnownIsNotReading(t *testing.T) {
	e := newTestApp(t)
	e.begin("ana")
	b := e.choose("ana", 1)
	e.setCap("ana", 0)
	e.open("ana", b.Steps[0].ID)
	e.finish("ana", b.Steps[0].ID, "")
	e.c.Add(24 * time.Hour)
	e.finish("ana", b.Steps[1].ID, opinionKnown)
	if e.today("ana").ReadToday {
		t.Error("dice que hoy ya ha leído")
	}
}

// TestMapHeading: las ideas son las de todas las madrigueras, no las de la página que se ve.
func TestMapHeading(t *testing.T) {
	e, as := open(t)
	clock, first := realPath(t, "tiempo"), realReading(t, "tiempo-1")
	b, s := as("ana"), e.scene("ana")
	s.plain(clock)
	b.has(b.get("/mapa"), "Tu primer hilo")
	s.plain(clock)
	page := b.get("/mapa")
	b.has(page, "Tus hilos")
	b.hasNot(page, "Tu primer hilo")
	s.sql(`DELETE FROM burrows WHERE owner = $1`)
	for range 61 {
		id, _ := s.burrow(clock, 1, first)
		s.sql(`UPDATE burrows SET state = 'paused' WHERE owner = $1 AND id = $2`, id)
	}
	says := strconv.Itoa(61*len(clock.Pasos[0].Explica)) + " ideas que no traías"
	page = b.get("/mapa")
	b.has(page, says)
	next := regexp.MustCompile(`/mapa\?desde=[^"]+`).FindString(page)
	b.has(b.get(next), says)
}

// TestTopCap: con el tope en lo más alto no se propone subirlo.
func TestTopCap(t *testing.T) {
	e, as := open(t)
	scenes(e)
	for _, user := range []string{"tope", "caro"} {
		s := scene{e, user}
		s.sql(`UPDATE people SET cap_cents = 10000 WHERE owner = $1`)
		s.sql(`UPDATE spending SET micros = 100000000 WHERE owner = $1`)
	}
	step := at("paso", e.scan(`SELECT id FROM steps WHERE owner = 'tope' AND n = 2`))
	for _, x := range [][2]string{{"tope", "/"}, {"tope", step}, {"tope", "/ajustes"}, {"caro", "/"}, {"caro", "/puertas"}} {
		b := as(x[0])
		page := b.get(x[1])
		b.has(page, "el 1 de diciembre")
		b.hasNot(page, "si subes el tope")
		if x[1] != "/ajustes" {
			b.hasNot(page, "Cambiar el tope")
		}
	}
}
