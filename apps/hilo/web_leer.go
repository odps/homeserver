package hilo

import (
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"unicode"

	"homeserver/platform/app"
	"homeserver/platform/httpx"
	"homeserver/platform/ops"
	"homeserver/platform/ui"
)

// place es un paso en su madriguera: lo que step.get no dice, como dónde se lee cada idea que le
// falta. De una puerta que no se ha elegido no hay nada: para la persona aún no existe.
func (w *web) place(r *http.Request, who app.Identity, id int64) (out place, err error) {
	err = w.ops.svc.read(r.Context(), who.User, func(p person) error {
		s, err := p.step(r.Context(), id)
		if err == nil {
			out, err = p.place(r.Context(), s)
		}
		if err == nil && out.burrow.State == stateOffered {
			err = app.ErrNotFound
		}
		return err
	})
	return out, err
}

// lastRead es lo último que ha leído de la madriguera, para releer mientras espera.
func lastRead(path []step) *stepDTO {
	var out *step
	for i := range path {
		s := &path[i]
		if s.State == stateRead && s.Title != "" && s.Read != nil && (out == nil || s.Read.After(*out.Read)) {
			out = s
		}
	}
	if out == nil {
		return nil
	}
	d := stepOf(*out)
	return &d
}

// ---- El texto ----

// piece es un trozo de párrafo. Con Word, es la primera vez que sale una palabra del glosario, y
// se toca para ver qué es.
type piece struct {
	Text string
	Word int
}

type prose struct {
	Title      string
	Paragraphs [][]piece
}

type wordView struct {
	N             int
	Word, Meaning string
	InText        bool
}

// proseOf reparte el glosario por el texto: cada palabra, solo donde sale primero.
func proseOf(sections []sectionDTO, words []wordDTO) ([]prose, []wordView) {
	out := make([]prose, len(sections))
	for i, s := range sections {
		out[i].Title = s.Title
		for _, p := range s.Paragraphs {
			out[i].Paragraphs = append(out[i].Paragraphs, []piece{{Text: p.Text}})
		}
	}
	list := make([]wordView, len(words))
	for i, w := range words {
		list[i] = wordView{i + 1, w.Word, w.Meaning, mark(out, w.Word, i+1)}
	}
	for _, s := range out {
		for _, p := range s.Paragraphs {
			for i := range p {
				p[i].Text = tidy(p[i].Text)
			}
		}
	}
	return out, list
}

// tidy pega lo que no se debe separar al acabar la línea: la raya, a la palabra que abre o cierra
// («—el día—»); una cifra, a lo que cuenta («60 minutos»), y «a. C.», «base 60» o «siglo XVI».
func tidy(s string) string {
	const joiner = "\u2060"
	r := []rune(s)
	var b strings.Builder
	for i, c := range r {
		if c == '—' && i > 0 && !unicode.IsSpace(r[i-1]) {
			b.WriteString(joiner)
		}
		b.WriteRune(c)
		if c == '—' && i+1 < len(r) && !unicode.IsSpace(r[i+1]) && (i == 0 || unicode.IsSpace(r[i-1])) {
			b.WriteString(joiner)
		}
	}
	s = reNamed().ReplaceAllString(centuries.Replace(b.String()), "$1\u00a0$2")
	return reCounted().ReplaceAllString(s, "$1\u00a0$2")
}

var (
	centuries = strings.NewReplacer("a. C.", "a.\u00a0C.", "d. C.", "d.\u00a0C.")
	reNamed   = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`\b((?i:base|siglos?)) (\d|[IVX]+\b)`) })
	// Una palabra larga no se pega: en un móvil dejaría la línea a medias.
	reCounted = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`(\d) ((?:\p{L}{1,9}(?:\P{L}|$))|[%€])`) })
)

func mark(sections []prose, word string, n int) bool {
	for _, s := range sections {
		for pi, pieces := range s.Paragraphs {
			for i, x := range pieces {
				if x.Word != 0 {
					continue
				}
				from, to := findWord(x.Text, word)
				if from < 0 {
					continue
				}
				cut := []piece{{Text: x.Text[:from]}, {x.Text[from:to], n}, {Text: x.Text[to:]}}
				s.Paragraphs[pi] = slices.Concat(pieces[:i], cut, pieces[i+1:])
				return true
			}
		}
	}
	return false
}

// findWord busca una palabra entera, sin mirar las mayúsculas y también en plural.
func findWord(text, word string) (from, to int) {
	t, w := []rune(text), []rune(strings.TrimSpace(word))
	if len(w) == 0 {
		return -1, -1
	}
	for i := 0; i+len(w) <= len(t); i++ {
		if i > 0 && unicode.IsLetter(t[i-1]) || !slices.EqualFunc(t[i:i+len(w)], w, func(a, b rune) bool { return unicode.ToLower(a) == unicode.ToLower(b) }) {
			continue
		}
		end := i + len(w)
		for end < len(t) && unicode.IsLetter(t[end]) {
			end++
		}
		if tail := string(t[i+len(w) : end]); tail != "" && tail != "s" && tail != "es" {
			continue
		}
		return len(string(t[:i])), len(string(t[:end]))
	}
	return -1, -1
}

// ---- Las fuentes ----

// link es una fuente. URL va vacía si no es https: la dirección la escribió el modelo o vino de
// un buscador, y a otra cosa no se enlaza.
type link struct{ Title, URL, Note string }

type sourcesView struct {
	Wiki, Others []link
	Checked      bool
}

func sourcesOf(list []sourceDTO, checked bool) sourcesView {
	out := sourcesView{Checked: checked}
	seen := map[string]bool{}
	for _, s := range list {
		l := link{Title: s.Title}
		u, err := url.Parse(s.URL)
		if err == nil && u.Scheme == "https" && u.Host != "" && u.User == nil {
			l.URL = u.String()
		}
		if seen[s.URL] || l.Title == "" && l.URL == "" {
			continue
		}
		seen[s.URL] = true
		host := ""
		if l.URL != "" {
			host = strings.TrimPrefix(u.Hostname(), "www.")
		}
		lang, isWiki := strings.CutSuffix(host, ".wikipedia.org")
		switch {
		case isWiki && !s.Check:
			l.Note = map[string]string{"en": "en inglés", "es": "en español"}[lang]
			out.Wiki = append(out.Wiki, l)
			continue
		case l.Title == "":
			l.Title = host
		case l.Title != host:
			l.Note = host
		}
		out.Others = append(out.Others, l)
	}
	return out
}

// ---- La página de un paso ----

type optionView struct {
	Text  string
	Right bool
}

type readingView struct {
	*readingDTO
	Options  []optionView
	Answer   string // la que era
	Text     []prose
	Reply    prose // la objeción
	Glossary []wordView
	From     sourcesView
}

func viewReading(l *readingDTO) *readingView {
	if l == nil {
		return nil
	}
	text, words := proseOf(append(slices.Clone(l.Sections), l.Objection), l.Words)
	tidied := *l
	for _, s := range []*string{&tidied.Title, &tidied.Lead, &tidied.Before, &tidied.TryIt, &tidied.Guess.Question, &tidied.Guess.Why} {
		*s = tidy(*s)
	}
	l = &tidied
	v := &readingView{readingDTO: l, Text: text[:len(text)-1], Reply: text[len(text)-1], Glossary: words, From: sourcesOf(l.Sources, l.Checked)}
	if l.Guess.Correct >= 0 && l.Guess.Correct < len(l.Guess.Options) {
		v.Answer = l.Guess.Options[l.Guess.Correct]
		for i, o := range l.Guess.Options {
			v.Options = append(v.Options, optionView{o, i == l.Guess.Correct})
		}
	}
	return v
}

type stepPageData struct {
	ui.Page
	Step    stepDTO
	Burrow  burrowDTO
	Of      int
	Thread  *thread
	Reading *readingView // para leer: solo si ya se ha abierto
	Lead    string
	Needs   []need
	Money   money
	Next    *nextView
	Said    string    // lo que se contesta a su opinión, al lado de donde la ha dado
	Wait    *waitView // esta, si se está escribiendo
	Capped  bool      // no ha salido, y no queda para probar otra vez
	Last    *stepDTO  // qué releer mientras
	Watch   *watch
}

// Stop dice si lo que manda al final es dejarlo por hoy: la siguiente aún no se puede leer.
func (d *stepPageData) Stop() bool { return d.Next != nil && d.Next.Work != workReady }

// nextView es lo que hay al final: por dónde se sigue y cómo va, que se escribe mientras se lee
// este.
type nextView struct {
	N             int
	Row           int64
	Question, Why string
	Skips         bool   // no es el paso siguiente: los de en medio ya están leídos
	Work          string // none, queued, writing, ready o failed
	Minutes       int
	Paused        bool // la madriguera está dejada: no se escribe, salvo lo que ya estaba en marcha
	Capped        bool // lo que queda del tope no llega para escribirla
	Wait          *waitView
}

// viewNext es lo que dice step.get del siguiente, y para cuándo estará si se está escribiendo.
func (w *web) viewNext(r *http.Request, who app.Identity, full stepFullOut, budget budgetDTO) (*nextView, error) {
	s := full.Next
	if s == nil {
		return nil, nil
	}
	v := &nextView{N: s.N, Row: s.Row, Question: s.Question, Why: s.About, Skips: s.N != full.Step.N+1, Work: s.Work, Minutes: s.Minutes,
		Paused: full.Burrow.State == statePaused && s.Work != workWriting, Capped: budget.Reached && s.Work != workReady && s.Work != workWriting}
	if deeper := full.Reading.Deeper; !v.Skips && deeper.Question != "" {
		v.Question, v.Why = deeper.Question, deeper.Why
	}
	if !working(s.Work) && s.Work != workFailed {
		return v, nil
	}
	return v, w.ops.svc.read(r.Context(), who.User, func(p person) error {
		if s.Work == workFailed {
			ok, err := p.canRetry(r.Context(), jobWrite, s.Row)
			v.Capped = !ok
			return err
		}
		wait, err := p.waitFor(r.Context(), jobWrite, s.Row, s.Work)
		v.Wait = &wait
		if s.Work == workQueued {
			v.Capped = wait.Capped
		}
		return err
	})
}

// said es lo que se contesta a una opinión (?dicho=). Va en la página y no en el aviso de siempre,
// que taparía el botón de seguir.
var said = map[string]string{
	"apuntado": "Apuntado.",
	"perdido":  "Apuntado. Las próximas irán más despacio.",
	"tarde":    "Apuntado. La siguiente ya está en marcha; las de después irán más despacio.",
}

func (w *web) stepPage(rw http.ResponseWriter, r *http.Request, who app.Identity) error {
	return w.renderStep(rw, r, who, nil)
}

func (w *web) renderStep(rw http.ResponseWriter, r *http.Request, who app.Identity, bad error) error {
	l, err := w.place(r, who, httpx.ID(r))
	if err != nil {
		return err
	}
	full, err := w.ops.stepGet.Do(r.Context(), who, idIn{l.step.UID})
	if err != nil {
		return err
	}
	set, err := w.ops.settingsGet.Do(r.Context(), who, ops.Empty{})
	if err != nil {
		return err
	}
	d := &stepPageData{Page: ui.Page{Title: full.Step.Question, Tab: "mapa", Error: bad}, Step: full.Step, Burrow: full.Burrow, Of: len(l.path),
		Needs: needs(l.step, l.path, l.have), Money: moneyOf(set.Budget, dayOf(w.ops.svc.now()))}
	if full.Reading == nil || !full.Step.Opened && full.Step.State != stateRead {
		return w.renderCover(rw, r, who, d, l, full)
	}
	d.Reading, d.Title = viewReading(full.Reading), full.Reading.Title
	d.Tabs, d.Class = []ui.Tab{}, "leyendo" // a leer, sin nada alrededor
	d.Said = said[r.URL.Query().Get("dicho")]
	if d.Next, err = w.viewNext(r, who, full, set.Budget); err != nil {
		return err
	}
	now := ""
	if full.Next != nil {
		now = full.Next.ID
	}
	d.Thread = lay(l.burrow.ID, dtos(l.path), now, true)
	return w.Render(rw, r, "lectura.html", d)
}

// renderCover es la portada de un paso que no se está leyendo: con qué empieza, o por qué no se
// puede leer.
func (w *web) renderCover(rw http.ResponseWriter, r *http.Request, who app.Identity, d *stepPageData, l place, full stepFullOut) error {
	now := ""
	if s := next(l.path); s != nil {
		now = s.UID
	}
	d.Thread = lay(l.burrow.ID, dtos(l.path), now, true)
	if full.Reading != nil {
		d.Lead = full.Reading.Lead
	}
	switch s := d.Step.State; {
	case s == stateRead:
		if n := full.Next; n != nil {
			d.Next = &nextView{N: n.N, Row: n.Row}
		}
	case s == workFailed:
		if err := w.ops.svc.read(r.Context(), who.User, func(p person) error {
			ok, err := p.canRetry(r.Context(), jobWrite, l.step.ID)
			d.Capped = !ok
			return err
		}); err != nil {
			return err
		}
	case s == workWriting || s == workQueued && l.burrow.State == stateOpen:
		var wait waitView
		if err := w.ops.svc.read(r.Context(), who.User, func(p person) (err error) {
			wait, err = p.waitFor(r.Context(), jobWrite, l.step.ID, s)
			return err
		}); err != nil {
			return err
		}
		if wait.Capped {
			break
		}
		d.Wait = &wait
		d.Last = lastRead(l.path)
		d.Watch = w.watch(r, &d.Page, at("paso", l.step.ID), refreshWrite, true)
	}
	return w.Render(rw, r, "paso.html", d)
}

// onStep hace algo con el paso de la dirección y va a to. Si no se puede, lo dice su página.
func (w *web) onStep(rw http.ResponseWriter, r *http.Request, who app.Identity, to, ok string, do func(id string) error) error {
	id, err := w.uid(r, who, stepUID)
	if err == nil {
		err = do(id)
	}
	if err != nil {
		return again(err, func(bad error) error { return w.renderStep(rw, r, who, bad) })
	}
	return httpx.Back(rw, r, to, ok)
}

func (w *web) openStep(rw http.ResponseWriter, r *http.Request, who app.Identity) error {
	return w.onStep(rw, r, who, at("paso", httpx.ID(r)), "", func(id string) error {
		_, err := w.ops.stepOpen.Do(r.Context(), who, idIn{id})
		return err
	})
}

func (w *web) writeStep(rw http.ResponseWriter, r *http.Request, who app.Identity) error {
	return w.onStep(rw, r, who, at("paso", httpx.ID(r)), "", func(id string) error {
		_, err := w.ops.stepWrite.Do(r.Context(), who, idIn{id})
		return err
	})
}

// step es el paso de la dirección, como lo da step.get.
func (w *web) step(r *http.Request, who app.Identity) (out stepFullOut, err error) {
	id, err := w.uid(r, who, stepUID)
	if err == nil {
		out, err = w.ops.stepGet.Do(r.Context(), who, idIn{id})
	}
	return out, err
}

// finishStep apunta la opinión y se queda donde estaba, que debajo está por dónde seguir. Sin
// opinión es «por hoy, ya». La que ya sabía y no estaba escrita no deja nada que mirar: se pasa al
// paso siguiente.
func (w *web) finishStep(rw http.ResponseWriter, r *http.Request, who app.Identity) error {
	before, err := w.step(r, who)
	if err != nil {
		return err
	}
	opinion := r.PostForm.Get("opinion")
	if _, err := w.ops.stepFinish.Do(r.Context(), who, finishIn{before.Step.ID, opinion}); err != nil {
		return again(err, func(bad error) error { return w.renderStep(rw, r, who, bad) })
	}
	if opinion == "" {
		return httpx.Back(rw, r, "/", "leida")
	}
	after, err := w.step(r, who)
	if err != nil {
		return err
	}
	s := after.Next
	if before.Step.State != workReady && before.Step.State != stateRead {
		if s == nil {
			return httpx.Back(rw, r, at("madriguera", after.Burrow.Row), "sabida")
		}
		return httpx.Back(rw, r, at("paso", s.Row), "sabida")
	}
	word := "apuntado"
	if opinion == opinionLost {
		if word = "perdido"; s != nil && (s.Work == workReady || s.Work == workWriting) {
			word = "tarde" // se empezó a escribir antes de saberlo
		}
	}
	return httpx.Back(rw, r, at("paso", after.Step.Row)+"?dicho="+word+"#fin", "")
}

// follow es el botón de seguir: da esta por leída y abre la que toca, la pide o prueba otra vez la
// que no salió.
func (w *web) follow(rw http.ResponseWriter, r *http.Request, who app.Identity) error {
	id, err := w.uid(r, who, stepUID)
	if err == nil {
		_, err = w.ops.stepFinish.Do(r.Context(), who, finishIn{ID: id})
	}
	if err != nil {
		return again(err, func(bad error) error { return w.renderStep(rw, r, who, bad) })
	}
	full, err := w.step(r, who)
	if err != nil {
		return err
	}
	s := full.Next
	if s == nil {
		return httpx.Back(rw, r, "/puertas", "")
	}
	do := w.ops.stepOpen
	if s.Work == workFailed {
		do = w.ops.stepWrite
	}
	if _, err := do.Do(r.Context(), who, idIn{s.ID}); err != nil && !app.IsBad(err) { // si no se puede, lo cuenta su página
		return err
	}
	return httpx.Back(rw, r, at("paso", s.Row), "")
}
