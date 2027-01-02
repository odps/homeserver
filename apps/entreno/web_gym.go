package entreno

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"math"
	"mime"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"homeserver/platform/app"
	"homeserver/platform/httpx"
	"homeserver/platform/ui"
)

// Modo gimnasio: la rutina de hoy con lo propuesto para cada ejercicio y una
// fila por serie. Sin JavaScript cada serie es un formulario normal; con
// gimnasio.js se apunta sin recargar (POST /api/serie), cuenta el descanso y
// guarda las series en el móvil si no hay conexión.

const maxSetBody = 4 << 10

// todayCard es «Hoy toca», en el inicio.
type todayCard struct {
	ID          int64
	Name        string
	Count       int
	Done, Total int // series
	Minutes     int // lo que suele llevar, a ojo
	Stalled     []string
	None        bool   // aún no hay rutinas
	Plan        string // «Semana 3 de 12 · Acumulación», si se sigue uno
	Label       string // si no es «Hoy toca»
	Waiting     bool   // el plan no ha empezado: se ve, sin prisa
	Rest        bool   // hoy no toca nada
	Next        string // y lo que viene: «Torso B, el jueves»
}

type gymView struct {
	Empty       bool // no hay rutinas
	RoutineID   int64
	Name        string
	Days        string
	Chosen      bool          // elegida a mano, no la de hoy
	Label       string        // si no es «Hoy toca esta»
	Plan        string        // «Semana 3 de 12 · Acumulación», si es de uno
	Rest        bool          // hoy no toca nada: se elige
	Next        string        // y lo que viene
	Off         bool          // es de un plan y esta semana no toca
	Done, Total int           // series
	Others      []routineLink // las que deciden lo que toca: con un plan, sus sesiones
	Free        []routineLink // las demás
	Warm        []warmStep
	WarmOpen    bool   // hoy no se ha hecho nada aún: se empieza por ahí, y no hay ejercicio abierto
	First       string // el ejercicio que abre «Empezar»
	Items       []gymItem
	After       []warmStep // la movilidad del final
	AfterOpen   bool       // ya están todas las series: se sigue por ahí
}

type routineLink struct {
	ID      int64
	Name    string
	Current bool
}

type gymItem struct {
	Key, Name    string
	Last         string // «mar 27 oct: 3×10 · 50 kg · RIR 2»
	Goal, Advice string
	Stalled      bool
	RestSec      int
	Rest         string
	Done, Total  int
	Open         bool // el que toca: uno, como mucho
	Ramp         []rampSet
	Pain         string // la molestia apuntada hace poco en lo que carga
	Sets         []gymSet
	Group        string // los que tienen el mismo se alternan
	Partners     string // «Curl martillo», los otros de su pareja
	EachSide     bool
}

// gymSet es una serie: pendiente (con lo propuesto) o hecha, que se corrige o se quita.
type gymSet struct {
	N               int
	Done            bool
	Ramp            bool   // de aproximación: no cuenta ni lleva número
	Work            bool   // la persona ha dicho que cuenta
	Text            string // «8 × 80 kg · RIR 2»
	Field, Unit     string // reps, seg o m, y su etiqueta
	Amount, Kg, RIR string
	ID, Key         string
	Seen            string // cómo estaba, por si cambia en otro sitio (setLog.seen)
	Open            bool   // corrigiéndose
	Fixed           bool   // es de hace demasiado para tocarla
	Bad             string // el campo que está mal
	Routine         int64  // adónde se vuelve: al gimnasio…
	Session         int64  // …o a la sesión
}

// setCtx es una serie y la página en la que sale, para sus plantillas.
type setCtx struct {
	S gymSet
	P *pageData
}

func (c setCtx) Invalid(field string) template.HTMLAttr {
	if c.S.Bad != field {
		return ""
	}
	return c.P.Invalid(field)
}

// badSet es una serie que no vale, para volver a enseñarla como se escribió.
type badSet struct {
	setInput
	Field           string
	Err             error
	Amount, Kg, RIR string
	Edit            bool   // era una corrección
	Seen            string // lo que se veía entonces, no lo que hay ahora
}

// paint pone en la serie lo que se escribió y dónde está el error.
func (b *badSet) paint(s *gymSet) {
	s.Amount, s.Kg, s.RIR, s.Bad, s.Open = b.Amount, b.Kg, b.RIR, b.Field, true
	s.Ramp = b.Type == setRamp
	if b.Seen != "" {
		s.Seen = b.Seen
	}
}

// newSetID es el id aleatorio de una fila: si la web reenvía la serie, el
// servidor no la apunta dos veces.
func newSetID() string {
	b := make([]byte, 8)
	rand.Read(b)
	return hex.EncodeToString(b)
}

var reSetID = lazyRe(`^[0-9a-f]{8,32}$`)

// todayCard prepara la tarjeta del inicio (nil si falla: el inicio sigue).
func (w *web) todayCard(ctx context.Context, owner string) (*todayCard, error) {
	pr, err := w.svc.program(ctx, owner, w.now())
	if err != nil {
		return nil, err
	}
	r, d, err := w.svc.today(ctx, owner, pr, w.now())
	if err != nil {
		return nil, err
	}
	c := &todayCard{}
	if t := pr.turn; t != nil {
		c.Plan, c.Waiting, c.Next = t.text(w.now()), t.state == planWaiting, d.next(w.now())
		c.Label = t.label(d)
	}
	if r == nil {
		c.Rest = len(pr.mine)+len(pr.rest) > 0
		c.None = !c.Rest
		return c, nil
	}
	plan, err := w.svc.plan(ctx, owner, *r, w.now())
	if err != nil {
		return nil, err
	}
	c.ID, c.Name, c.Count, c.Minutes = r.ID, r.Name, len(r.Items), r.Minutes
	secs := 0
	for _, p := range plan {
		c.Total += p.Sets
		c.Done += min(countSets(p.DoneToday), p.Sets)
		secs += p.Sets * (setSecs + p.RestSec)
		if p.Stalled {
			c.Stalled = append(c.Stalled, p.Name)
		}
	}
	if c.Minutes == 0 {
		c.Minutes = max(5, (secs+150)/300*5)
	}
	return c, nil
}

// countSets son las series hechas, sin las de aproximación.
func countSets(sets []setLog) (n int) {
	for _, st := range sets {
		if st.Type != setRamp {
			n++
		}
	}
	return n
}

// setSecs es lo que se tarda en hacer una serie, para calcular lo que lleva una rutina.
const setSecs = 40

// ---- Página ----

func (w *web) gymPage(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	w.renderGym(rw, r, who, r.URL.Query().Get("rutina"), nil)
}

// renderGym es la página de la rutina q («»: la de hoy); bad, la serie que no ha valido.
func (w *web) renderGym(rw http.ResponseWriter, r *http.Request, who app.Identity, q string, bad *badSet) {
	ctx := r.Context()
	d := pageData{Page: ui.Page{Tab: "gimnasio", Script: "gimnasio.js"}, User: who.User, Gym: &gymView{}}
	pr, err := w.svc.program(ctx, who.User, w.now())
	if err != nil {
		w.fail(rw, r, "gimnasio", err)
		return
	}
	list := pr.all()
	if len(list) == 0 && q == "" {
		d.Gym.Empty = true
		w.render(rw, r, "gimnasio.html", d)
		return
	}
	g := d.Gym
	links := func(cur int64) {
		for i, x := range list {
			if len(x.Items) == 0 && x.ID != cur { // esta semana no toca
				continue
			}
			to := &g.Others
			if i >= len(pr.mine) {
				to = &g.Free
			}
			*to = append(*to, routineLink{ID: x.ID, Name: x.Name, Current: x.ID == cur})
		}
	}
	var cur routine
	if q != "" { // una de la persona; si no, no existe
		id, _ := strconv.ParseInt(q, 10, 64)
		found := false
		for _, x := range list {
			if x.ID == id {
				cur, found = x, true
			}
		}
		if !found {
			w.NotFound(rw, r)
			return
		}
		g.Chosen = true
	} else {
		x, due, err := w.svc.today(ctx, who.User, pr, w.now())
		if err != nil {
			w.fail(rw, r, "gimnasio", err)
			return
		}
		if x == nil {
			links(0)
			if g.Rest, g.Next = true, due.next(w.now()); pr.turn != nil {
				g.Plan = pr.turn.text(w.now())
			}
			w.render(rw, r, "gimnasio.html", d)
			return
		}
		if cur = *x; pr.turn != nil {
			g.Label = pr.turn.label(due)
		}
	}
	plan, err := w.svc.plan(ctx, who.User, cur, w.now())
	if err != nil {
		w.fail(rw, r, "gimnasio", err)
		return
	}
	links(cur.ID)
	g.RoutineID, g.Name, g.Days, g.After = cur.ID, cur.Name, daysText(cur.Days), cur.mobility()
	if t := cur.turn; t != nil {
		if g.Plan = t.text(w.now()); t.Order == orderSequence { // puede tocar otro día
			g.Days = ""
		}
	}
	if g.Off = len(cur.Items) == 0; g.Off {
		g.After = nil
		w.render(rw, r, "gimnasio.html", d)
		return
	}
	g.Warm = cur.warmup(plan)
	hurt, err := w.svc.recentPains(ctx, who.User, w.now())
	if err != nil { // sin el recuerdo se entrena igual
		w.svc.logErr("molestias", err)
	}
	for _, p := range plan {
		it := w.gymItemOf(p)
		it.Pain = painNote(hurt, p.Key, p.Name, w.now())
		g.Done, g.Total = g.Done+min(it.Done, it.Total), g.Total+it.Total
		for i := range it.Sets {
			it.Sets[i].Routine = cur.ID
			it.Sets[i].Open = it.Sets[i].Done && it.Sets[i].ID == r.URL.Query().Get("serie")
		}
		g.Items = append(g.Items, it)
	}
	if i := g.pending(0); i >= 0 {
		g.First = g.Items[i].Key
	}
	g.pair()
	if bad != nil {
		d.Error, d.Field = bad.Err, bad.Field
		for _, it := range g.Items {
			for i := range it.Sets {
				if s := &it.Sets[i]; s.Key == bad.Key && s.Done == bad.Edit && (!s.Done || s.ID == bad.ID) {
					bad.paint(s)
					break
				}
			}
		}
		g.open(bad.Key, true)
	} else if ver := r.URL.Query().Get("ver"); ver != "" {
		g.open(ver, true)
	} else if en := r.URL.Query().Get("en"); en != "" || len(g.Warm) == 0 {
		g.open(en, false)
	} else if done, err := w.svc.store.sessions(ctx, who.User, w.now(), w.now(), 1); err != nil {
		w.fail(rw, r, "gimnasio", err)
		return
	} else if g.WarmOpen = len(done) == 0; !g.WarmOpen {
		g.open("", false)
	}
	g.AfterOpen = g.Done >= g.Total && len(g.After) > 0 && !slices.ContainsFunc(g.Items, func(it gymItem) bool { return it.Open })
	w.render(rw, r, "gimnasio.html", d)
}

// pair pone en cada ejercicio con quién se alterna.
func (g *gymView) pair() {
	for i := range g.Items {
		var names []string
		for j, o := range g.Items {
			if j != i && o.Group != "" && o.Group == g.Items[i].Group {
				names = append(names, o.Name)
			}
		}
		g.Items[i].Partners = listText(names)
	}
}

// pending es el ejercicio que toca desde at, incluido: el primero sin acabar y, si va en pareja,
// el de ella que menos series lleve. -1, ninguno.
func (g *gymView) pending(at int) int {
	for i := range g.Items {
		i = (at + i) % len(g.Items)
		it := g.Items[i]
		if it.Done >= it.Total {
			continue
		}
		for j, o := range g.Items {
			if least := g.Items[i].Done; it.Group != "" && o.Group == it.Group && o.Done < o.Total && (o.Done < least || o.Done == least && j < i) {
				i = j
			}
		}
		return i
	}
	return -1
}

// open abre un ejercicio y deja los demás cerrados: key si le quedan series (o si se pide ese
// justo) y, si no, el siguiente sin acabar. En una pareja, el que toque de ella. Sin key, el que
// se dejó a medias.
func (g *gymView) open(key string, just bool) {
	at := slices.IndexFunc(g.Items, func(it gymItem) bool { return it.Key == key })
	if at < 0 {
		just = false
		at = max(0, slices.IndexFunc(g.Items, func(it gymItem) bool { return it.Done > 0 && it.Done < it.Total }))
	}
	if !just {
		at = g.pending(at)
	}
	if at >= 0 {
		g.Items[at].Open = true
	}
}

func (w *web) gymItemOf(p planItem) gymItem {
	it := gymItem{Key: p.Key, Name: p.Name, Goal: p.Goal, Advice: p.Advice, Stalled: p.Stalled, RestSec: p.RestSec, Rest: restText(p.RestSec), Total: p.Sets, Ramp: p.Ramp, Group: p.Group, EachSide: p.Item.EachSide}
	if p.Last != nil {
		it.Last = w.shortDate(p.Last.Day) + ": " + summarize(p.Last.Entry)
	} else {
		it.Last = p.LastText
	}
	for i, st := range p.DoneToday {
		it.Sets = append(it.Sets, doneSet(p.Key, countSets(p.DoneToday[:i+1]), st))
	}
	it.Done = countSets(p.DoneToday)
	for n := it.Done; n < p.Sets; n++ {
		s := setOf(p.Key, p.Kind, n+1, p.Target)
		s.ID = newSetID()
		it.Sets = append(it.Sets, s)
	}
	return it
}

// setOf es una serie con sus campos llenos.
func setOf(key, kind string, n int, st setLog) gymSet {
	s := gymSet{N: n, Key: key, Text: doneText(st), Field: "reps", Unit: "Reps", Amount: posInt(st.Reps), Kg: posNum(st.Kg)}
	switch kind {
	case "time":
		s.Field, s.Unit, s.Amount = "seg", "Segundos", posInt(st.Seconds)
	case "distance":
		s.Field, s.Unit, s.Amount = "m", "Metros", posNum(st.Meters)
	}
	if st.RIR != nil {
		s.RIR = strconv.Itoa(*st.RIR)
	}
	return s
}

// doneSet es una serie ya apuntada, con su id.
func doneSet(key string, n int, st setLog) gymSet {
	kind := "reps"
	if st.Seconds > 0 {
		kind = "time"
	} else if st.Meters > 0 {
		kind = "distance"
	}
	s := setOf(key, kind, n, st)
	s.Done, s.ID, s.Seen = true, st.ID, st.seen()
	s.Ramp, s.Work = st.Type == setRamp, st.Type == setWork
	return s
}

func posInt(v int) string {
	if v <= 0 {
		return ""
	}
	return strconv.Itoa(v)
}

func posNum(v float64) string {
	if v <= 0 {
		return ""
	}
	return trimNum(v)
}

// doneText es una serie: «10 × 50 kg · RIR 2», «8 reps», «45 s · 10 kg», «20 m».
func doneText(st setLog) string {
	var parts []string
	switch {
	case st.Seconds > 0:
		parts = append(parts, fmt.Sprintf("%d s", st.Seconds))
	case st.Meters > 0:
		parts = append(parts, trimNum(st.Meters)+" m")
	case st.Reps > 0 && st.Kg > 0:
		parts = append(parts, fmt.Sprintf("%d × %s kg", st.Reps, trimNum(st.Kg)))
	case st.Reps > 0:
		parts = append(parts, fmt.Sprintf("%d reps", st.Reps))
	}
	if st.Kg > 0 && (st.Seconds > 0 || st.Meters > 0 || st.Reps == 0) {
		parts = append(parts, trimNum(st.Kg)+" kg")
	}
	if st.RIR != nil {
		parts = append(parts, fmt.Sprintf("RIR %d", *st.RIR))
	}
	if len(parts) == 0 {
		return "Hecha"
	}
	return strings.Join(parts, " · ")
}

// ---- Apuntar una serie ----

// setInput es una serie tal como llega (formulario o JSON).
type setInput struct {
	Key  string   `json:"key"`
	Reps *int     `json:"reps"`
	Seg  *int     `json:"seg"`
	M    *float64 `json:"m"`
	Kg   *float64 `json:"kg"`
	RIR  *int     `json:"rir"`
	ID   string   `json:"id"`
	T    int64    `json:"t"` // cuándo se hizo (ms), para las que esperaban sin conexión
	Type string   `json:"tipo"`
}

// setErr es un error de la serie que se enseña a la persona.
type setErr string

func (e setErr) Error() string { return string(e) }

const (
	errSet        = setErr("Serie no válida: revisa los números.")
	errNoExercise = setErr("Ese ejercicio no existe.")
)

// field es el campo que no vale de una serie que no ha pasado checkSet.
func (in setInput) field() string {
	switch {
	case in.RIR != nil && (*in.RIR < 0 || *in.RIR > 10):
		return "rir"
	case in.Kg != nil && badNum(*in.Kg, 1000):
		return "kg"
	case in.Seg != nil:
		return "seg"
	case in.M != nil:
		return "m"
	}
	return "reps"
}

// checkSet valida la serie y comprueba que el ejercicio es del catálogo o de
// la persona. El error es para enseñarlo.
func (s *service) checkSet(ctx context.Context, owner string, in setInput) (setLog, error) {
	if !reKey().MatchString(in.Key) {
		return setLog{}, errNoExercise
	}
	if _, ok := lookup(in.Key); !ok {
		custom, err := s.store.customNames(ctx, owner)
		if err != nil {
			return setLog{}, err
		}
		if custom[in.Key] == "" {
			return setLog{}, errNoExercise
		}
	}
	return in.set()
}

// set valida los números.
func (in setInput) set() (setLog, error) {
	if in.ID != "" && !reSetID().MatchString(in.ID) {
		return setLog{}, errSet
	}
	if in.Type != "" && in.Type != setWork && in.Type != setRamp {
		return setLog{}, errSet
	}
	st := setLog{ID: in.ID, Type: in.Type}
	val := func(p *int) int {
		if p == nil {
			return 0
		}
		return *p
	}
	st.Reps, st.Seconds = val(in.Reps), val(in.Seg)
	if in.M != nil {
		st.Meters = *in.M
	}
	if in.Kg != nil {
		st.Kg = *in.Kg
	}
	if in.RIR != nil {
		r := *in.RIR
		st.RIR = &r
	}
	switch {
	case st.Reps < 0 || st.Reps > 1000 || st.Seconds < 0 || st.Seconds > 7200,
		badNum(st.Meters, 100000) || badNum(st.Kg, 1000),
		st.RIR != nil && (*st.RIR < 0 || *st.RIR > 10):
		return setLog{}, errSet
	case st.Reps == 0 && st.Seconds == 0 && st.Meters == 0:
		return setLog{}, setErr("Pon cuántas has hecho.")
	}
	st.Kg = math.Round(st.Kg*100) / 100
	st.Meters = math.Round(st.Meters*10) / 10
	return st, nil
}

func badNum(v, hi float64) bool { return math.IsNaN(v) || math.IsInf(v, 0) || v < 0 || v > hi }

// formSet lee la serie de un formulario; field es el campo que no es un número.
func formSet(r *http.Request) (in setInput, field string) {
	f := r.PostForm
	in = setInput{Key: f.Get("key"), ID: f.Get("id"), Type: f.Get("tipo")}
	intP := func(name string) *int {
		s := strings.TrimSpace(f.Get(name))
		if s == "" {
			return nil
		}
		v, err := strconv.Atoi(s)
		if err != nil {
			field = name
		}
		return &v
	}
	numP := func(name string) *float64 {
		s := strings.TrimSpace(strings.ReplaceAll(f.Get(name), ",", "."))
		if s == "" {
			return nil
		}
		v, err := strconv.ParseFloat(s, 64)
		if err != nil {
			field = name
		}
		return &v
	}
	in.RIR, in.Kg, in.Reps, in.Seg, in.M = intP("rir"), numP("kg"), intP("reps"), intP("seg"), numP("m")
	return in, field
}

// setMsgs dice qué va en cada campo.
var setMsgs = map[string]string{"rir": "El RIR va de 0 a 10.", "kg": "Los kg, de 0 a 1.000.", "reps": "Pon cuántas has hecho, en número.",
	"seg": "Pon los segundos, en número.", "m": "Pon los metros, en número."}

// badForm prepara la serie que no vale para volver a enseñarla.
func badForm(r *http.Request, in setInput, field string) *badSet {
	b := &badSet{setInput: in, Field: field, Kg: formGet(r, "kg"), RIR: formGet(r, "rir")}
	for _, n := range []string{"reps", "seg", "m"} {
		if r.PostForm.Has(n) {
			b.Amount = formGet(r, n)
			if field == "" {
				in.Reps, in.Seg, in.M = nil, nil, nil
				if b.Field = in.field(); b.Field == "reps" {
					b.Field = n
				}
			}
		}
	}
	b.Err = app.Bad(setMsgs[b.Field])
	return b
}

// gymPath es el gimnasio con la rutina del formulario.
func gymPath(r *http.Request) (path, routine string) {
	id, err := strconv.ParseInt(r.PostForm.Get("rutina"), 10, 64)
	if err != nil || id <= 0 {
		return "/gimnasio?", ""
	}
	routine = strconv.FormatInt(id, 10)
	return "/gimnasio?rutina=" + routine + "&", routine
}

// gymSetPost es la serie desde el formulario (sin JavaScript).
func (w *web) gymSetPost(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	if !httpx.Form(rw, r, maxSetBody) {
		return
	}
	to, routine := gymPath(r)
	in, field := formSet(r)
	st, err := w.svc.checkSet(r.Context(), who.User, in)
	var se setErr
	switch {
	case reKey().MatchString(in.Key) && (field != "" || errors.As(err, &se) && se != errNoExercise):
		w.renderGym(rw, r, who, routine, badForm(r, in, field))
		return
	case errors.As(err, &se):
		http.Error(rw, se.Error(), http.StatusBadRequest)
		return
	case err != nil:
		w.fail(rw, r, "serie", err)
		return
	}
	if _, err := w.svc.logSet(r.Context(), who.User, in.Key, st, w.now()); err != nil {
		w.fail(rw, r, "serie", err)
		return
	}
	http.Redirect(rw, r, to+"en="+in.Key+"#toca", http.StatusSeeOther)
}

// setPost corrige o quita una serie ya apuntada, desde el gimnasio o desde su sesión, y
// vuelve a donde estaba.
func (w *web) setPost(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	if !httpx.Form(rw, r, maxSetBody) {
		return
	}
	ctx := r.Context()
	in, field := formSet(r)
	in.ID = r.PathValue("serie")
	if !reSetID().MatchString(in.ID) || (in.Key != "" && !reKey().MatchString(in.Key)) {
		w.NotFound(rw, r)
		return
	}
	session, _ := strconv.ParseInt(r.PostForm.Get("sesion"), 10, 64)
	to, routine := gymPath(r)
	to += "ver=" + in.Key
	if session > 0 {
		to = fmt.Sprintf("/sesion/%d", session)
	}
	var st *setLog
	flash := "serie-quitada"
	if r.PostForm.Get("accion") != "quitar" {
		v, err := in.set()
		if field != "" || err != nil {
			bad := badForm(r, in, field)
			bad.Edit, bad.Seen = true, r.PostForm.Get("antes")
			if session > 0 {
				w.renderSession(rw, r, who, session, bad)
			} else {
				w.renderGym(rw, r, who, routine, bad)
			}
			return
		}
		st, flash = &v, "serie-corregida"
	}
	_, found, err := w.svc.store.editSet(ctx, who.User, in.ID, r.PostForm.Get("antes"), st, w.now())
	switch {
	case errors.Is(err, errSetChanged): // sin ancla: el aviso sale arriba
		httpx.Back(rw, r, to, "serie-cambiada")
		return
	case err != nil:
		w.fail(rw, r, "serie corregir", err)
		return
	case !found:
		flash = "serie-no"
	}
	if session > 0 && (st == nil || !found) { // al quitar la última, la sesión se va con ella
		if _, err := w.svc.store.session(ctx, who.User, session); errors.Is(err, errNotFound) {
			httpx.Back(rw, r, "/", flash)
			return
		}
	}
	if found && in.Key != "" {
		to += "#ex-" + in.Key
	}
	httpx.Back(rw, r, to, flash)
}

// apiSet es la serie desde gimnasio.js. Solo JSON del mismo origen.
func (w *web) apiSet(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	reply := func(code int, v any) {
		rw.Header().Set("Content-Type", "application/json; charset=utf-8")
		rw.Header().Set("Cache-Control", "no-store")
		rw.WriteHeader(code)
		json.NewEncoder(rw).Encode(v)
	}
	fail := func(code int, msg string) { reply(code, map[string]any{"ok": false, "error": msg}) }
	if s := r.Header.Get("Sec-Fetch-Site"); s != "" && s != "same-origin" {
		fail(http.StatusForbidden, "Petición de otro sitio.")
		return
	}
	if mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mt != "application/json" {
		fail(http.StatusUnsupportedMediaType, "Hace falta JSON.")
		return
	}
	var in setInput
	dec := json.NewDecoder(http.MaxBytesReader(rw, r.Body, maxSetBody))
	if err := dec.Decode(&in); err != nil {
		fail(http.StatusBadRequest, "Serie no válida.")
		return
	}
	st, err := w.svc.checkSet(r.Context(), who.User, in)
	if err != nil {
		var se setErr
		if errors.As(err, &se) {
			fail(http.StatusBadRequest, se.Error())
			return
		}
		w.svc.logErr("api serie", err)
		fail(http.StatusInternalServerError, "Algo ha fallado.")
		return
	}
	// Las que esperaban sin conexión van al día en que se hicieron (hasta
	// 36 horas atrás).
	now, at := w.now(), w.now()
	if in.T > 0 {
		if t := time.UnixMilli(in.T).In(madrid); t.After(now.Add(-36*time.Hour)) && t.Before(now.Add(time.Minute)) {
			at = t
		}
	}
	sid, err := w.svc.logSet(r.Context(), who.User, in.Key, st, at)
	if err != nil {
		w.svc.logErr("api serie", err)
		fail(http.StatusInternalServerError, "Algo ha fallado.")
		return
	}
	reply(http.StatusOK, map[string]any{"ok": true, "sesion": sid})
}
