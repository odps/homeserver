package hilo

import (
	"context"
	"math"
	"slices"
	"strings"
	"time"

	"homeserver/apps/hilo/telar"
	"homeserver/platform/app"
	"homeserver/platform/ops"
)

// Lo que se puede hacer, definido una vez (platform/ops): lo usan los formularios de la web, la
// API y el asistente. Los nombres van en inglés: burrow es una madriguera, door una puerta y step
// un paso.
//
// Row, en lo que sale, es el id de las direcciones de la web; por la API no se ve.

type (
	settingsDTO struct {
		ID        string `json:"id"`
		Rev       int64  `json:"rev"`
		Started   bool   `json:"started" jsonschema:"si ha pulsado «Empezar»: antes no se escribe ni se gasta nada"`
		CapCents  int64  `json:"monthly_cap_cents" jsonschema:"lo más que se gasta al mes en escribir"`
		PrevCap   int64  `json:"previous_cap_cents" jsonschema:"el último tope que no era 0: el que se le propone para volver a escribir"`
		Refreshed string `json:"refreshed_on,omitempty" jsonschema:"el último día que pidió otras puertas, AAAA-MM-DD"`
	}
	budgetDTO struct {
		CapCents   int64 `json:"cap_cents"`
		SpentCents int64 `json:"spent_cents" jsonschema:"lo gastado este mes, redondeado hacia arriba"`
		Reached    bool  `json:"reached" jsonschema:"lo que queda no llega para otra lectura: no se empieza ninguna hasta el mes que viene o hasta que suba el tope"`
	}
	burrowDTO struct {
		ID       string `json:"id"`
		Row      int64  `json:"-"`
		Rev      int64  `json:"rev"`
		State    string `json:"state" jsonschema:"offered (se prepara sola y aún no la ha elegido), open, paused o done"`
		Path     string `json:"path" jsonschema:"cómo va su camino: none, queued, writing, ready o failed"`
		Name     string `json:"name,omitempty"`
		Question string `json:"question" jsonschema:"la pregunta de su puerta"`
		Big      string `json:"big_question" jsonschema:"la pregunta grande"`
		Why      string `json:"why"`
		Field    string `json:"field"`
		// Va aquí y no en otra struct que la lleve dentro: el esquema de una entidad no se puede
		// incrustar.
		Steps []stepDTO `json:"steps,omitempty" jsonschema:"su camino; solo en burrow.list y burrow.get"`
	}
	stepDTO struct {
		ID       string   `json:"id"`
		Row      int64    `json:"-"`
		Rev      int64    `json:"rev"`
		BurrowID string   `json:"burrow_id"`
		N        int      `json:"n"`
		State    string   `json:"state" jsonschema:"closed (necesita algo que no ha leído), open (se puede pedir), queued, writing, ready, failed o read"`
		Work     string   `json:"work" jsonschema:"cómo va escribirla, también si aún está closed: none, queued, writing, ready o failed"`
		Opened   bool     `json:"opened" jsonschema:"si ya la ha empezado"`
		Question string   `json:"question"`
		About    string   `json:"about"`
		Field    string   `json:"field"`
		Explains []string `json:"explains"`
		Title    string   `json:"title,omitempty"`
		Minutes  int      `json:"minutes,omitempty"`
		Opinion  string   `json:"opinion,omitempty" jsonschema:"liked, lost (se ha perdido) o known (ya lo sabía)"`
		ReadOn   string   `json:"read_on,omitempty" jsonschema:"AAAA-MM-DD"`
		After    []int    `json:"after,omitempty" jsonschema:"los números de los pasos que hay que leer antes; solo en burrow.list y burrow.get"`
	}
	doorDTO struct {
		ID       string `json:"id"`
		Row      int64  `json:"-"`
		Rev      int64  `json:"rev"`
		State    string `json:"state" jsonschema:"offered, chosen o gone"`
		Question string `json:"question"`
		Big      string `json:"big_question"`
		Why      string `json:"why"`
		Field    string `json:"field"`
		Kind     string `json:"kind" jsonschema:"world (algo que existe) o thought (una forma de mirar)"`
		Ready    bool   `json:"ready,omitzero" jsonschema:"su lectura ya está escrita; las demás se escriben al elegirlas. Solo en las listas de puertas"`
	}
	reviewDTO struct {
		ID       string `json:"id"`
		Row      int64  `json:"-"`
		Rev      int64  `json:"rev"`
		StepID   string `json:"step_id"`
		Stage    int    `json:"stage" jsonschema:"1, 2 o 3: a los 3, 10 y 30 días"`
		DueOn    string `json:"due_on" jsonschema:"AAAA-MM-DD"`
		Done     bool   `json:"done"`
		Question string `json:"question"`
		Answer   string `json:"answer"`
	}
)

// La lectura, como sale por la API. En qué se apoya cada párrafo son números de sources, desde 1.
type (
	paragraphDTO struct {
		Text    string `json:"text"`
		Sources []int  `json:"sources"`
	}
	sectionDTO struct {
		Title      string         `json:"title"`
		Paragraphs []paragraphDTO `json:"paragraphs"`
	}
	threadDTO struct {
		Question string `json:"question"`
		Why      string `json:"why"`
	}
	bridgeDTO struct {
		Question string `json:"question"`
		Why      string `json:"why"`
		DoorID   string `json:"door_id,omitempty" jsonschema:"la puerta a la que lleva, si aún se puede elegir"`
		BurrowID string `json:"burrow_id,omitempty" jsonschema:"la madriguera a la que lleva, si ya la ha abierto"`
		Row      int64  `json:"-"` // de la una o de la otra
	}
	guessDTO struct {
		Question string   `json:"question"`
		Options  []string `json:"options"`
		Correct  int      `json:"correct" jsonschema:"desde 0"`
		Why      string   `json:"why"`
	}
	wordDTO struct {
		Word    string `json:"word"`
		Meaning string `json:"meaning"`
	}
	sourceDTO struct {
		Title string `json:"title"`
		URL   string `json:"url"`
		Check bool   `json:"check" jsonschema:"se usó para contrastar, no para escribir"`
	}
	readingDTO struct {
		Title     string       `json:"title"`
		Lead      string       `json:"lead"`
		Guess     guessDTO     `json:"guess" jsonschema:"la pregunta de antes de leer"`
		Before    string       `json:"before,omitempty" jsonschema:"lo de la lectura anterior, en dos frases"`
		Sections  []sectionDTO `json:"sections"`
		Objection sectionDTO   `json:"objection"`
		TryIt     string       `json:"try_it" jsonschema:"algo que probar hoy"`
		Words     []wordDTO    `json:"words"`
		Deeper    threadDTO    `json:"deeper" jsonschema:"más adentro"`
		Against   threadDTO    `json:"against" jsonschema:"la contraria"`
		Bridge    bridgeDTO    `json:"bridge" jsonschema:"un puente a otra cosa; sin ids, no lleva a ninguna que siga ahí"`
		Sources   []sourceDTO  `json:"sources"`
		Checked   bool         `json:"checked" jsonschema:"si se ha contrastado fuera de Wikipedia"`
		Minutes   int          `json:"minutes"`
	}
)

func settingsOf(p profile) settingsDTO {
	return settingsDTO{p.UID, p.Rev, p.Started != nil, p.CapCents, p.PrevCap, isoDay(p.Refreshed)}
}

func budgetOf(p profile, micros int64) budgetDTO {
	return budgetDTO{p.CapCents, (micros + microsPerCent - 1) / microsPerCent, micros+measured[jobWrite].Cents*microsPerCent > p.CapCents*microsPerCent}
}

// left es lo que queda este mes, en céntimos.
func (b budgetDTO) left() int64 { return max(0, b.CapCents-b.SpentCents) }

// Why dice por qué no se empieza otra lectura.
func (b budgetDTO) Why() string {
	switch {
	case b.CapCents == 0:
		return "Tienes el tope a 0\u00a0€, así que no se escribe nada más."
	case b.left() == 0:
		return "Este mes ya no se escribe más: has llegado a los " + euros(b.CapCents) + "."
	}
	return "Lo que queda este mes, " + euros(b.left()) + ", no llega para otra lectura."
}

func burrowOf(b burrow) burrowDTO {
	return burrowDTO{ID: b.UID, Row: b.ID, Rev: b.Rev, State: b.State, Path: b.Path, Name: b.Name,
		Question: b.Door.Pregunta, Big: b.Door.PreguntaGrande, Why: b.Door.Porque, Field: b.Door.Campo}
}

func stepOf(s step) stepDTO {
	d := stepDTO{ID: s.UID, Row: s.ID, Rev: s.Rev, BurrowID: s.BurrowUID, N: s.N, State: s.State, Work: s.State, Opened: s.Opened != nil, Question: s.Pregunta,
		About: s.DeQueVa, Field: s.Campo, Explains: []string{}, Title: s.Title, Minutes: s.Minutes, Opinion: s.Opinion}
	for _, i := range s.Explica {
		d.Explains = append(d.Explains, i.Idea)
	}
	switch {
	case s.State == stateRead:
		if d.Work = workNone; s.Written != nil { // si no, la dio por sabida antes de que se escribiera
			d.Work = workReady
		}
		if s.Read != nil {
			day := dayOf(*s.Read)
			d.ReadOn = isoDay(&day)
		}
	case !s.Unlocked: // aunque ya se esté escribiendo
		d.State = stateClosed
	case s.State == workNone:
		d.State = stateOpen
	}
	return d
}

func dtos(path []step) (out []stepDTO) {
	for _, s := range path {
		out = append(out, stepOf(s))
	}
	return out
}

// pathOf es el camino de una madriguera, con lo que hay que leer antes de cada paso.
func pathOf(path []step, have map[string]bool) []stepDTO {
	out := dtos(path)
	for i, s := range path {
		if out[i].State != stateClosed {
			continue
		}
		for _, x := range needs(s, path, have) {
			if !slices.Contains(out[i].After, x.N) {
				out[i].After = append(out[i].After, x.N)
			}
		}
		slices.Sort(out[i].After)
	}
	return out
}

func doorOf(d door) doorDTO {
	kind := "world"
	if d.Semilla.Tipo == "pensar" {
		kind = "thought"
	}
	return doorDTO{ID: d.UID, Row: d.ID, Rev: d.Rev, State: d.State, Question: d.Pregunta, Big: d.PreguntaGrande, Why: d.Porque, Field: d.Campo, Kind: kind}
}

func reviewOf(r review) reviewDTO {
	return reviewDTO{r.UID, r.ID, r.Rev, r.StepUID, r.Stage, isoDay(&r.Due), r.Done != nil, r.Pregunta, r.Respuesta}
}

func isoDay(t *time.Time) string {
	if t == nil {
		return ""
	}
	return t.Format(time.DateOnly)
}

func sectionOf(a telar.Apartado) sectionDTO {
	out := sectionDTO{Title: a.Titulo, Paragraphs: []paragraphDTO{}}
	for _, p := range a.Parrafos {
		d := paragraphDTO{Text: p.Texto, Sources: []int{}}
		for _, x := range p.Apoyos {
			if !slices.Contains(d.Sources, x.F) {
				d.Sources = append(d.Sources, x.F)
			}
		}
		slices.Sort(d.Sources)
		out.Paragraphs = append(out.Paragraphs, d)
	}
	return out
}

func readingOf(l *telar.Lectura) *readingDTO {
	if l == nil {
		return nil
	}
	thread := func(h telar.Hilo) threadDTO { return threadDTO{h.Pregunta, h.PorQue} }
	out := &readingDTO{Title: l.Titulo, Lead: l.Entradilla, Before: l.Antes, Objection: sectionOf(l.Objecion), TryIt: l.EnTuVida.Texto,
		Guess:    guessDTO{l.Previa.Pregunta, append([]string{}, l.Previa.Opciones...), l.Previa.Correcta, l.Previa.PorQue},
		Sections: []sectionDTO{}, Words: []wordDTO{}, Sources: []sourceDTO{},
		Deeper: thread(l.Hilos.MasAdentro), Against: thread(l.Hilos.LaContraria), Bridge: bridgeDTO{Question: l.Hilos.Puente.Pregunta, Why: l.Hilos.Puente.PorQue},
		Checked: l.Contrastada, Minutes: l.Minutos}
	for _, a := range l.Apartados {
		out.Sections = append(out.Sections, sectionOf(a))
	}
	for _, w := range l.Palabras {
		out.Words = append(out.Words, wordDTO{w.Palabra, w.Es})
	}
	for _, f := range l.Fuentes {
		out.Sources = append(out.Sources, sourceDTO{f.Titulo, f.URL, f.Contraste})
	}
	return out
}

type (
	idIn struct {
		ID string `json:"id"`
	}
	startIn struct {
		CapCents int64 `json:"monthly_cap_cents" jsonschema:"lo más que se puede gastar al mes en escribir, de 2 a 100 €; con 0 no se escribe nada"`
	}
	settingsIn struct {
		ID string `json:"id" jsonschema:"el id de sus ajustes, de settings.get"`
		ops.IfRev
		CapCents int64 `json:"monthly_cap_cents" jsonschema:"de 2 a 100 €; con 0 no se escribe nada"`
	}
	settingsOut struct {
		Settings settingsDTO `json:"settings"`
		Budget   budgetDTO   `json:"budget"`
	}
	deleteIn struct {
		ID string `json:"id"`
		ops.IfRev
	}
	refreshIn struct {
		// Una petición que se repite al día siguiente no puede tirar las puertas de ese día.
		Day string `json:"day,omitempty" jsonschema:"el día en que se piden, AAAA-MM-DD; si ya no es hoy, no se hace nada"`
	}
	finishIn struct {
		ID      string `json:"id"`
		Opinion string `json:"opinion,omitempty" jsonschema:"liked (me ha gustado), lost (me he perdido) o known (ya lo sabía: vale también sin estar escrita)"`
	}
	answerIn struct {
		ID         string `json:"id"`
		Remembered bool   `json:"remembered" jsonschema:"si se acordaba"`
	}
	burrowOut struct {
		Burrow burrowDTO `json:"burrow"`
	}
	listIn struct {
		ops.PageIn
	}
	doorsOut struct {
		Items      []doorDTO `json:"items"`
		Search     string    `json:"search" jsonschema:"cómo va la búsqueda de otras: none, queued, writing o failed"`
		CanRefresh bool      `json:"can_refresh" jsonschema:"si puede pedir otras: hoy no lo ha hecho, y queda con qué escribir una"`
	}
	chooseOut struct {
		Door   doorDTO   `json:"door"`
		Burrow burrowDTO `json:"burrow"`
	}
	stepOut struct {
		Step stepDTO `json:"step"`
	}
	stepFullOut struct {
		Step    stepDTO     `json:"step"`
		Burrow  burrowDTO   `json:"burrow"`
		Missing []string    `json:"missing" jsonschema:"las ideas que le faltan por leer para entenderlo"`
		Next    *stepDTO    `json:"next,omitempty" jsonschema:"por dónde se sigue al acabarlo: el siguiente que se podrá entender y, si no hay, uno que quede; su work dice cómo va escribirlo"`
		Reading *readingDTO `json:"reading,omitempty" jsonschema:"solo si está escrita y ya se puede entender"`
	}
	reviewOut struct {
		Review reviewDTO `json:"review"`
	}
	todayStep struct {
		Step   stepDTO   `json:"step"`
		Burrow burrowDTO `json:"burrow"`
	}
	// talkDTO es de lo que se puede hablar hoy: solo lo ve el asistente.
	talkDTO struct {
		Question string `json:"question"`
		Read     bool   `json:"read" jsonschema:"si ya la ha leído o la está leyendo; si no, no le destripes nada"`
		Text     string `json:"text"`
	}
	todayOut struct {
		Day       string      `json:"day"`
		Started   bool        `json:"started" jsonschema:"si ha empezado a usar Hilo"`
		ReadToday bool        `json:"read_today"`
		Review    *reviewDTO  `json:"review,omitempty" jsonschema:"el repaso que toca"`
		Reading   *todayStep  `json:"reading,omitempty" jsonschema:"el paso que toca, esté escrito o no"`
		Others    []todayStep `json:"others" jsonschema:"lo que toca en sus otras madrigueras abiertas"`
		Preparing []burrowDTO `json:"preparing" jsonschema:"madrigueras abiertas que aún no tienen camino"`
		Doors     doorsOut    `json:"doors"`
		Budget    budgetDTO   `json:"budget"`
		Talk      *talkDTO    `json:"talk,omitempty" jsonschema:"el contenido de la lectura de hoy"`
	}
)

type operations struct {
	reg *ops.Registry
	svc *service

	start         *ops.Action[startIn, settingsOut]
	today         *ops.Action[ops.Empty, todayOut]
	burrowList    *ops.Action[listIn, ops.Page[burrowDTO]]
	burrowGet     *ops.Action[idIn, burrowOut]
	burrowPause   *ops.Action[idIn, burrowOut]
	burrowResume  *ops.Action[idIn, burrowOut]
	burrowDelete  *ops.Action[deleteIn, ops.Empty]
	doorList      *ops.Action[ops.Empty, doorsOut]
	doorChoose    *ops.Action[idIn, chooseOut]
	doorRefresh   *ops.Action[refreshIn, doorsOut]
	stepGet       *ops.Action[idIn, stepFullOut]
	stepOpen      *ops.Action[idIn, stepOut]
	stepFinish    *ops.Action[finishIn, stepOut]
	stepWrite     *ops.Action[idIn, stepOut]
	reviewAnswer  *ops.Action[answerIn, reviewOut]
	settingsGet   *ops.Action[ops.Empty, settingsOut]
	settingsPatch *ops.Action[settingsIn, settingsOut]
}

// describe da el OpenAPI, sin base de datos ni nada en marcha.
func describe() ([]byte, error) {
	env := &app.Env{Name: "hilo", Title: "Hilo"}
	return newOps(env, newService(env, nil, nil, time.Now), nil).reg.OpenAPI()
}

const exampleID = "019b5a60-3f1c-7d2a-8a51-0c9f6e2b7d14"

// newOps define las operaciones. ready da de alta a la persona (ops.New).
func newOps(env *app.Env, s *service, ready func(context.Context, string) error) *operations {
	r := ops.New(env, s.now, ready)
	s.reg = r
	o := &operations{reg: r, svc: s}
	id := idIn{exampleID}

	ops.AddEntity(r, "settings", func(ctx context.Context, c *ops.Call, ids []string) (map[string]settingsDTO, error) {
		who, err := o.in(c).profile(ctx)
		if err != nil || !slices.Contains(ids, who.UID) {
			return nil, err
		}
		return map[string]settingsDTO{who.UID: settingsOf(who)}, nil
	})
	ops.AddEntity(r, "burrow", func(ctx context.Context, c *ops.Call, ids []string) (map[string]burrowDTO, error) {
		rows, err := o.in(c).burrows(ctx, `b.uid = ANY($2::uuid[])`, ids)
		return byID(rows, burrowOf, func(d burrowDTO) string { return d.ID }), err
	})
	ops.AddEntity(r, "step", func(ctx context.Context, c *ops.Call, ids []string) (map[string]stepDTO, error) {
		rows, err := o.in(c).steps(ctx, `s.uid = ANY($2::uuid[])`, ids)
		return byID(rows, stepOf, func(d stepDTO) string { return d.ID }), err
	})
	ops.AddEntity(r, "door", func(ctx context.Context, c *ops.Call, ids []string) (map[string]doorDTO, error) {
		rows, err := o.in(c).doors(ctx, `d.uid = ANY($2::uuid[])`, ids)
		return byID(rows, doorOf, func(d doorDTO) string { return d.ID }), err
	})
	ops.AddEntity(r, "review", func(ctx context.Context, c *ops.Call, ids []string) (map[string]reviewDTO, error) {
		rows, err := o.in(c).reviews(ctx, `r.uid = ANY($2::uuid[])`, ids)
		return byID(rows, reviewOf, func(d reviewDTO) string { return d.ID }), err
	})

	o.start = ops.Add(r, ops.Op[startIn, settingsOut]{ID: "hilo.start", Title: "Empezar", Kind: ops.Command,
		Doc:     "Pone Hilo en marcha, con lo que puede gastar al mes. Hasta entonces no se escribe nada. Busca tres puertas y escribe la lectura de la primera",
		Example: startIn{40_00}, Handle: o.doStart})
	o.today = ops.Add(r, ops.Op[ops.Empty, todayOut]{ID: "today.get", Title: "Ver qué toca hoy", Kind: ops.Query, Tool: "hilo_hoy",
		Doc: "Lo que toca hoy en Hilo, la lectura diaria: el repaso, la lectura (con su texto en talk, para comentarla), las puertas y cómo va lo que se está escribiendo", Handle: o.getToday})

	o.burrowList = ops.Add(r, ops.Op[listIn, ops.Page[burrowDTO]]{ID: "burrow.list", Title: "Ver el mapa", Kind: ops.Query,
		Doc: "Las madrigueras elegidas, de la más nueva a la más antigua, cada una con sus pasos", Handle: o.listBurrows})
	o.burrowGet = ops.Add(r, ops.Op[idIn, burrowOut]{ID: "burrow.get", Title: "Ver una madriguera", Kind: ops.Query,
		Doc: "Una madriguera elegida, con sus pasos y cómo está cada uno", Example: id, Handle: o.getBurrow})
	o.burrowPause = ops.Add(r, ops.Op[idIn, burrowOut]{ID: "burrow.pause", Title: "Dejar una madriguera", Kind: ops.Command,
		Doc: "Deja una madriguera: no se escribe más de ella. Lo leído y lo escrito se quedan", Example: id, Handle: o.pauseBurrow})
	o.burrowResume = ops.Add(r, ops.Op[idIn, burrowOut]{ID: "burrow.resume", Title: "Volver a una madriguera", Kind: ops.Command,
		Doc: "Vuelve a una madriguera que se dejó, y prueba otra vez lo que no hubiera salido. Hay tres abiertas como mucho", Example: id, Handle: o.resumeBurrow})
	o.burrowDelete = ops.Add(r, ops.Op[deleteIn, ops.Empty]{ID: "burrow.delete", Title: "Borrar una madriguera", Kind: ops.Destructive,
		Doc: "Borra una madriguera con sus lecturas, sus repasos y lo que se aprendió en ella. No se puede deshacer", Example: deleteIn{ID: exampleID}, Handle: o.deleteBurrow})

	o.doorList = ops.Add(r, ops.Op[ops.Empty, doorsOut]{ID: "door.list", Title: "Ver las puertas", Kind: ops.Query,
		Doc: "Las puertas entre las que se puede elegir para abrir otra madriguera", Handle: o.listDoors})
	o.doorChoose = ops.Add(r, ops.Op[idIn, chooseOut]{ID: "door.choose", Title: "Elegir una puerta", Kind: ops.Command,
		Doc: "Abre la madriguera de una puerta. Si su lectura no estaba escrita, se escribe ahora", Example: id, Handle: o.chooseDoor})
	o.doorRefresh = ops.Add(r, ops.Op[refreshIn, doorsOut]{ID: "door.refresh", Title: "Pedir otras puertas", Kind: ops.Command,
		Doc: "Cambia las puertas por otras tres. Una vez al día; si la última búsqueda no salió, la repite", Example: refreshIn{"2026-11-09"}, Handle: o.refreshDoors})

	o.stepGet = ops.Add(r, ops.Op[idIn, stepFullOut]{ID: "step.get", Title: "Ver un paso", Kind: ops.Query,
		Doc: "Un paso, con su lectura si está escrita y ya se puede entender", Example: id, Handle: o.getStep})
	o.stepOpen = ops.Add(r, ops.Op[idIn, stepOut]{ID: "step.open", Title: "Empezar a leer", Kind: ops.Command,
		Doc: "Empieza una lectura, y con eso se escribe la siguiente de su madriguera. Si aún no está escrita, la pide, como step.write", Example: id, Handle: o.openStep})
	o.stepFinish = ops.Add(r, ops.Op[finishIn, stepOut]{ID: "step.finish", Title: "Acabar una lectura", Kind: ops.Command,
		Doc: "Da una lectura por leída, abre los pasos que dependían de ella y dice qué le ha parecido", Example: finishIn{exampleID, opinionKnown}, Handle: o.finishStep})
	o.stepWrite = ops.Add(r, ops.Op[idIn, stepOut]{ID: "step.write", Title: "Escribir una lectura ahora", Kind: ops.Command,
		Doc: "Pide que se escriba un paso abierto, o que se pruebe otra vez el que no salió. Tarda unos minutos: cómo va lo dice su state", Example: id, Handle: o.writeStep})

	o.reviewAnswer = ops.Add(r, ops.Op[answerIn, reviewOut]{ID: "review.answer", Title: "Contestar un repaso", Kind: ops.Command,
		Doc: "Apunta si se acordaba. Si no, se le pregunta otra vez en tres días", Example: answerIn{exampleID, true}, Handle: o.answerReview})

	o.settingsGet = ops.Add(r, ops.Op[ops.Empty, settingsOut]{ID: "settings.get", Title: "Ver los ajustes", Kind: ops.Query,
		Doc: "El tope de gasto y lo gastado este mes", Handle: o.getSettings})
	o.settingsPatch = ops.Add(r, ops.Op[settingsIn, settingsOut]{ID: "settings.update", Title: "Cambiar los ajustes", Kind: ops.Command,
		Doc: "Cambia lo que se puede gastar al mes en escribir", Example: settingsIn{ID: exampleID, CapCents: 25_00}, Handle: o.updateSettings})
	return o
}

func byID[R, D any](rows []R, to func(R) D, id func(D) string) map[string]D {
	out := make(map[string]D, len(rows))
	for _, r := range rows {
		d := to(r)
		out[id(d)] = d
	}
	return out
}

// in es lo de quien llama, dentro de la operación.
func (o *operations) in(c *ops.Call) person { return o.svc.person(c.Tx, c.Owner(), c.Now) }

// wake despierta a la cola cuando lo que se ha encolado ya esté guardado, y corta lo que ya no
// hace falta.
func (o *operations) wake(c *ops.Call, cut []int64) {
	c.After(func() {
		o.svc.queue.cut(cut)
		o.svc.queue.poke()
	})
}

func (o *operations) settings(ctx context.Context, p person) (out settingsOut, err error) {
	who, err := p.profile(ctx)
	if err != nil {
		return out, err
	}
	spent, err := p.spent(ctx)
	return settingsOut{settingsOf(who), budgetOf(who, spent)}, err
}

func (o *operations) doStart(ctx context.Context, c *ops.Call, in startIn) (out settingsOut, err error) {
	p := o.in(c)
	if err := p.start(ctx, in.CapCents); err != nil {
		return out, err
	}
	o.wake(c, nil)
	return o.settings(ctx, p)
}

func (o *operations) getSettings(ctx context.Context, c *ops.Call, _ ops.Empty) (settingsOut, error) {
	return o.settings(ctx, o.in(c))
}

func (o *operations) updateSettings(ctx context.Context, c *ops.Call, in settingsIn) (out settingsOut, err error) {
	p := o.in(c)
	who, err := p.profile(ctx)
	if err != nil {
		return out, err
	}
	now, err := o.settings(ctx, p)
	if err == nil && now.Settings.ID != in.ID {
		err = app.ErrNotFound
	}
	if err == nil {
		// El rev cambia también con cada gasto: eso no es que otra pantalla haya tocado el tope.
		if in.Rev > who.CapRev && in.Rev < now.Settings.Rev {
			in.Rev = now.Settings.Rev
		}
		err = in.Check(now.Settings.Rev, now.Settings)
	}
	if err == nil {
		err = p.setCap(ctx, in.CapCents)
	}
	if err != nil {
		return out, err
	}
	o.wake(c, nil) // con más dinero, lo que esperaba sigue
	return o.settings(ctx, p)
}

// ---- Madrigueras ----

func (o *operations) listBurrows(ctx context.Context, c *ops.Call, in listIn) (out ops.Page[burrowDTO], err error) {
	before := int64(math.MaxInt64)
	if err := c.OpenCursor(in.Cursor, "", &before); err != nil {
		return out, err
	}
	p := o.in(c)
	list, err := p.burrows(ctx, `b.state <> 'offered' AND b.id < $2 ORDER BY b.id DESC LIMIT $3`, before, in.Size()+1) // uno más, para saber si sigue
	if err != nil {
		return out, err
	}
	if len(list) > in.Size() {
		list = list[:in.Size()]
		if out.NextCursor, err = c.NextCursor("", list[len(list)-1].ID); err != nil {
			return out, err
		}
	}
	ids := make([]int64, len(list))
	for i, b := range list {
		ids[i] = b.ID
	}
	steps, err := p.steps(ctx, `s.burrow_id = ANY($2) ORDER BY s.n`, ids)
	if err != nil {
		return out, err
	}
	ideas, err := p.notebook(ctx)
	if err != nil {
		return out, err
	}
	have, of := known(ideas), map[int64][]step{}
	for _, s := range steps {
		of[s.BurrowID] = append(of[s.BurrowID], s)
	}
	out.Items = []burrowDTO{}
	for _, b := range list {
		d := burrowOf(b)
		d.Steps = pathOf(of[b.ID], have)
		out.Items = append(out.Items, d)
	}
	return out, nil
}

func (o *operations) getBurrow(ctx context.Context, c *ops.Call, in idIn) (out burrowOut, err error) {
	p := o.in(c)
	b, err := p.burrowByUID(ctx, in.ID)
	if err == nil && b.State == stateOffered { // no se ha elegido: para la persona aún no existe
		err = app.ErrNotFound
	}
	if err != nil {
		return out, err
	}
	path, err := p.stepsOf(ctx, b.ID)
	if err != nil {
		return out, err
	}
	ideas, err := p.notebook(ctx)
	out.Burrow = burrowOf(b)
	out.Burrow.Steps = pathOf(path, known(ideas))
	return out, err
}

// change hace algo con una madriguera y dice cómo queda.
func (o *operations) change(ctx context.Context, c *ops.Call, uid string, do func(person, burrow) error) (out burrowOut, err error) {
	p := o.in(c)
	b, err := p.burrowByUID(ctx, uid)
	if err == nil {
		err = do(p, b)
	}
	if err == nil {
		b, err = p.burrow(ctx, b.ID)
	}
	o.wake(c, nil)
	return burrowOut{burrowOf(b)}, err
}

func (o *operations) pauseBurrow(ctx context.Context, c *ops.Call, in idIn) (burrowOut, error) {
	return o.change(ctx, c, in.ID, func(p person, b burrow) error { return p.pause(ctx, b) })
}

func (o *operations) resumeBurrow(ctx context.Context, c *ops.Call, in idIn) (burrowOut, error) {
	return o.change(ctx, c, in.ID, func(p person, b burrow) error { return p.resume(ctx, b) })
}

func (o *operations) deleteBurrow(ctx context.Context, c *ops.Call, in deleteIn) (ops.Empty, error) {
	p := o.in(c)
	b, err := p.burrowByUID(ctx, in.ID)
	if err == nil {
		err = in.Check(b.Rev, burrowOf(b))
	}
	var cut []int64
	if err == nil {
		cut, err = p.remove(ctx, b)
	}
	o.wake(c, cut)
	return ops.Empty{}, err
}

// ---- Puertas ----

func (p person) doorsNow(ctx context.Context) (out doorsOut, err error) {
	if out.Search, err = p.mayRefresh(ctx); err != nil && !app.IsBad(err) {
		return out, err
	}
	out.CanRefresh = err == nil && !working(out.Search)
	doors, err := p.doors(ctx, `d.state = 'offered' ORDER BY d.id`)
	if err != nil {
		return out, err
	}
	ready, err := p.steps(ctx, `b.state = 'offered' AND s.state = 'ready'`)
	if err != nil {
		return out, err
	}
	out.Items = []doorDTO{}
	for _, d := range doors {
		item := doorOf(d)
		item.Ready = d.BurrowID != nil && slices.ContainsFunc(ready, func(s step) bool { return s.BurrowID == *d.BurrowID })
		out.Items = append(out.Items, item)
	}
	return out, nil
}

func (o *operations) listDoors(ctx context.Context, c *ops.Call, _ ops.Empty) (doorsOut, error) {
	return o.in(c).doorsNow(ctx)
}

func (o *operations) chooseDoor(ctx context.Context, c *ops.Call, in idIn) (out chooseOut, err error) {
	p := o.in(c)
	d, err := first(p.doors(ctx, `d.uid = $2`, in.ID))
	if err != nil {
		return out, err
	}
	id, err := p.choose(ctx, d)
	if err != nil {
		return out, err
	}
	if d, err = first(p.doors(ctx, `d.id = $2`, d.ID)); err != nil {
		return out, err
	}
	b, err := p.burrow(ctx, id)
	o.wake(c, nil)
	return chooseOut{doorOf(d), burrowOf(b)}, err
}

func (o *operations) refreshDoors(ctx context.Context, c *ops.Call, in refreshIn) (out doorsOut, err error) {
	p := o.in(c)
	if in.Day != "" {
		day, err := time.Parse(time.DateOnly, in.Day)
		if err != nil {
			return out, ops.Invalid("day", "La fecha va como AAAA-MM-DD.")
		}
		if !day.Equal(p.day()) {
			return out, ops.Conflict("Eso se pidió otro día, y no se ha cambiado nada. Si quieres otras puertas, vuelve a pedirlas.", nil)
		}
	}
	cut, err := p.refresh(ctx)
	if err != nil {
		return out, err
	}
	o.wake(c, cut)
	return p.doorsNow(ctx)
}

// ---- Pasos ----

func (o *operations) getStep(ctx context.Context, c *ops.Call, in idIn) (out stepFullOut, err error) {
	p := o.in(c)
	s, err := p.stepByUID(ctx, in.ID)
	if err != nil {
		return out, err
	}
	at, err := p.place(ctx, s)
	if err != nil {
		return out, err
	}
	out.Step, out.Burrow, out.Missing = stepOf(s), burrowOf(at.burrow), []string{}
	if next := at.onward(); next != nil {
		d := stepOf(*next)
		out.Next = &d
	}
	if !s.Unlocked {
		for _, i := range missing(s, at.path, at.have) {
			out.Missing = append(out.Missing, i.Idea)
		}
		return out, nil // aunque ya esté escrita: hoy no se entendería
	}
	l, err := p.reading(ctx, s.ID)
	if err != nil || l == nil {
		return out, err
	}
	out.Reading = readingOf(l)
	door, burrow, err := p.follow(ctx, s.Bridge)
	switch to := &out.Reading.Bridge; {
	case door != nil:
		to.DoorID, to.Row = door.UID, door.ID
	case burrow != nil:
		to.BurrowID, to.Row = burrow.UID, burrow.ID
	}
	return out, err
}

func (o *operations) onStep(ctx context.Context, c *ops.Call, uid string, do func(person, step) ([]int64, error)) (out stepOut, err error) {
	p := o.in(c)
	s, err := p.stepByUID(ctx, uid)
	if err != nil {
		return out, err
	}
	cut, err := do(p, s)
	if err != nil {
		return out, err
	}
	o.wake(c, cut)
	s, err = p.step(ctx, s.ID)
	return stepOut{stepOf(s)}, err
}

func (o *operations) openStep(ctx context.Context, c *ops.Call, in idIn) (stepOut, error) {
	return o.onStep(ctx, c, in.ID, func(p person, s step) ([]int64, error) { return nil, p.open(ctx, s) })
}

func (o *operations) finishStep(ctx context.Context, c *ops.Call, in finishIn) (stepOut, error) {
	return o.onStep(ctx, c, in.ID, func(p person, s step) ([]int64, error) { return p.end(ctx, s, in.Opinion) })
}

func (o *operations) writeStep(ctx context.Context, c *ops.Call, in idIn) (stepOut, error) {
	return o.onStep(ctx, c, in.ID, func(p person, s step) ([]int64, error) { return nil, p.ask(ctx, s) })
}

// ---- Repasos ----

func (o *operations) answerReview(ctx context.Context, c *ops.Call, in answerIn) (out reviewOut, err error) {
	p := o.in(c)
	r, err := first(p.reviews(ctx, `r.uid = $2`, in.ID))
	if err != nil {
		return out, err
	}
	if r.Done != nil || r.Due.After(p.day()) { // un botón pulsado dos veces no salta un repaso
		return out, ops.Conflict("Ese repaso ya está contestado.", nil)
	}
	if err := p.answer(ctx, r, in.Remembered); err != nil {
		return out, err
	}
	r, err = first(p.reviews(ctx, `r.id = $2`, r.ID))
	return reviewOut{reviewOf(r)}, err
}

// ---- Hoy ----

func (o *operations) getToday(ctx context.Context, c *ops.Call, _ ops.Empty) (todayOut, error) {
	p := o.in(c)
	out, err := p.today(ctx)
	if err == nil && c.Via == ops.Agent {
		out.Talk, err = p.talk(ctx, out)
	}
	return out, err
}

func (p person) today(ctx context.Context) (out todayOut, err error) {
	day := p.day()
	out = todayOut{Day: isoDay(&day), Others: []todayStep{}, Preparing: []burrowDTO{}}
	who, err := p.profile(ctx)
	if err != nil {
		return out, err
	}
	out.Started = who.Started != nil
	if out.Budget, err = p.budget(ctx); err != nil {
		return out, err
	}
	if out.Doors, err = p.doorsNow(ctx); err != nil {
		return out, err
	}
	r, err := p.dueReview(ctx)
	if err != nil {
		return out, err
	}
	if r != nil {
		d := reviewOf(*r)
		out.Review = &d
	}
	// La de hoy es de la madriguera que se tocó la última, salvo que lo suyo no esté escrito y lo
	// de otra sí.
	list, err := p.burrows(ctx, `b.state = 'open' ORDER BY b.touched_at DESC, b.id DESC`)
	if err != nil {
		return out, err
	}
	for _, b := range list {
		path, err := p.stepsOf(ctx, b.ID)
		if err != nil {
			return out, err
		}
		s := next(path)
		if s == nil {
			if b.Path != workReady {
				out.Preparing = append(out.Preparing, burrowOf(b))
			}
			continue
		}
		t := todayStep{stepOf(*s), burrowOf(b)}
		switch {
		case out.Reading == nil:
			out.Reading = &t
		case out.Reading.Step.State != workReady && s.State == workReady:
			out.Others = append(out.Others, *out.Reading)
			out.Reading = &t
		default:
			out.Others = append(out.Others, t)
		}
	}
	last, err := p.steps(ctx, `s.read_at IS NOT NULL AND s.written_at IS NOT NULL ORDER BY s.read_at DESC LIMIT 1`) // darla por sabida sin que se escriba no es leer
	if len(last) > 0 {
		out.ReadToday = isToday(last[0].Read, p.now)
	}
	return out, err
}

// talkLetters es lo que cabe en la respuesta de una tool (platform/ops) con lo demás.
const talkLetters = 6000

// talk es la lectura de la que se puede hablar: la última que se ha abierto, si es de hoy o de
// ayer, y si no, la que toca.
func (p person) talk(ctx context.Context, t todayOut) (*talkDTO, error) {
	list, err := p.steps(ctx, `s.reading IS NOT NULL AND s.opened_at >= $2 ORDER BY s.opened_at DESC LIMIT 1`, p.now.Add(-36*time.Hour))
	if err != nil {
		return nil, err
	}
	if len(list) == 0 && t.Reading != nil && t.Reading.Step.State == workReady {
		if list, err = p.steps(ctx, `s.uid = $2`, t.Reading.Step.ID); err != nil {
			return nil, err
		}
	}
	if len(list) == 0 {
		return nil, nil
	}
	s := list[0]
	l, err := p.reading(ctx, s.ID)
	if err != nil || l == nil {
		return nil, err
	}
	return &talkDTO{Question: s.Pregunta, Read: s.Opened != nil, Text: clip(plainText(*l), talkLetters)}, nil
}

// plainText es la lectura sin fuentes ni adornos.
func plainText(l telar.Lectura) string {
	parts := []string{l.Titulo, l.Entradilla}
	for _, a := range append(slices.Clone(l.Apartados), l.Objecion) {
		parts = append(parts, a.Titulo)
		for _, p := range a.Parrafos {
			parts = append(parts, p.Texto)
		}
	}
	parts = append(parts, l.EnTuVida.Texto)
	return strings.Join(slices.DeleteFunc(parts, func(s string) bool { return s == "" }), "\n\n")
}

// clip corta por los bytes, que es como cuenta la tool, y dice que ha cortado.
func clip(s string, bytes int) string {
	if len(s) <= bytes {
		return s
	}
	cut := 0
	for i := range s {
		if i > bytes {
			break
		}
		cut = i
	}
	return s[:cut] + "… (sigue)"
}
