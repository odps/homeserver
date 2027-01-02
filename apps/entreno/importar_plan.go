package entreno

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"strings"
	"unicode/utf8"

	"homeserver/platform/app"
	"homeserver/platform/textx"
)

// Leer un plan escrito fuera de la app (formato.go): el JSON, aquí; la versión en texto, en
// importar_plan_texto.go; lo que se hace con él, en importar_plan_web.go. Lo que trae son datos:
// se recorta y se enseña, y nada de ello se obedece. Lo que no se entiende no se adivina: es un
// error que dice dónde.

const (
	maxPlanText  = 256 << 10
	maxPlanItems = 20 // ejercicios por sesión, los de routine.check
)

// planFile es un plan tal como viene. Lo que no dice va a cero.
type planFile struct {
	plan     plan
	short    bool // la versión en texto: no lleva días, descansos ni parejas
	sessions []fileSession
	skipped  []string // lo que no se importa, y por qué
}

// fileSession es una sesión. De la rutina faltan los ejercicios, que aún no se sabe cuáles son.
type fileSession struct {
	routine
	items []fileItem
}

// fileItem es un ejercicio. Le falta la clave de verdad: la del fichero puede no existir.
type fileItem struct {
	routineItem
	key, name string
	own       bool   // dice que no está en el catálogo
	kind      string // reps, time o distance; vacío si no lo dice
	hand      string // «carga»; vacío si no lo dice
}

var reJSONStart = lazyRe(`\{\s*["“”']`)

// readPlan lee un plan en JSON o en texto, también con vallas de código o charla alrededor del JSON.
func readPlan(text string) (planFile, error) {
	text = strings.ReplaceAll(strings.TrimPrefix(text, "\ufeff"), "\r\n", "\n")
	switch {
	case len(text) > maxPlanText:
		return planFile{}, app.Bad("El plan pasa de 256 KB.")
	case !utf8.ValidString(text):
		return planFile{}, app.Bad("El fichero no es texto: guárdalo en UTF-8.")
	case strings.TrimSpace(text) == "":
		return planFile{}, app.Bad("Pega el plan o elige el fichero.")
	}
	at := reJSONStart().FindStringIndex(text)
	if at == nil {
		return readPlanText(text)
	}
	var raw json.RawMessage
	err := json.NewDecoder(strings.NewReader(text[at[0]:])).Decode(&raw)
	var bad *json.SyntaxError
	switch {
	case errors.As(err, &bad):
		line := 1 + strings.Count(text[:min(len(text), at[0]+int(bad.Offset))], "\n")
		return planFile{}, app.Bad(fmt.Sprintf("Línea %d: el JSON no está bien escrito. Mira si falta o sobra una coma, una llave o unas comillas.", line))
	case err == io.ErrUnexpectedEOF:
		return planFile{}, app.Bad("El JSON está cortado: falta el final.")
	case err != nil:
		return planFile{}, err
	}
	return readPlanJSON(raw)
}

// strict lee raw en v. Un campo que no es del formato es un error: pasarlo por alto sería
// guardar otro plan. at dice dónde.
func strict(raw []byte, at string, v any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	err := dec.Decode(v)
	if err == nil {
		return nil
	}
	var typ *json.UnmarshalTypeError
	if errors.As(err, &typ) {
		want := map[reflect.Kind]string{reflect.Int: "un número entero", reflect.Float64: "un número", reflect.String: "un texto entre comillas",
			reflect.Bool: "true o false", reflect.Slice: "una lista", reflect.Struct: "un objeto"}[typ.Type.Kind()]
		field := typ.Field[strings.LastIndex(typ.Field, ".")+1:]
		if field == "" {
			return app.Bad(fmt.Sprintf("%s: aquí va %s.", at, want))
		}
		return app.Bad(fmt.Sprintf("%s: en «%s» va %s.", at, field, want))
	}
	if name, ok := strings.CutPrefix(err.Error(), "json: unknown field "); ok {
		return app.Bad(fmt.Sprintf("%s: el formato no tiene el campo «%s».", at, textx.Line(strings.Trim(name, `"`), 40)))
	}
	return app.Bad(at + ": no se entiende.")
}

type (
	jsonPlan struct {
		Format   string            `json:"formato"`
		Version  int               `json:"version"`
		Type     string            `json:"tipo"`
		ID       string            `json:"id"`
		Name     string            `json:"nombre"`
		From     string            `json:"desde"`
		Weeks    *int              `json:"semanas"`
		Order    string            `json:"orden"`
		Phases   []json.RawMessage `json:"fases"`
		Sessions []json.RawMessage `json:"sesiones"`
	}
	jsonPhase struct {
		Name  string `json:"nombre"`
		Weeks []int  `json:"semanas"`
	}
	jsonSession struct {
		ID       string            `json:"id"`
		Name     string            `json:"nombre"`
		Days     []int             `json:"dias"`
		Optional bool              `json:"opcional"`
		Items    []json.RawMessage `json:"ejercicios"`
	}
	jsonItem struct {
		Key      string            `json:"clave"`
		Name     string            `json:"nombre"`
		Type     string            `json:"tipo"`
		Kind     string            `json:"medida"`
		Load     string            `json:"carga"`
		EachSide bool              `json:"cantidad_por_lado"`
		Group    string            `json:"grupo"`
		Rest     *int              `json:"descanso_s"`
		Note     string            `json:"nota"`
		Goals    []json.RawMessage `json:"objetivos"`
	}
	jsonGoal struct {
		Weeks   []int    `json:"semanas"`
		Sets    int      `json:"series"`
		Min     int      `json:"min"`
		Max     int      `json:"max"`
		Kg      *float64 `json:"kg"`
		RIR     *int     `json:"rir"`
		LoadPct *int     `json:"carga_pct"`
	}
)

var (
	fileKinds = map[string]string{"": "", "repeticiones": "reps", "tiempo": "time", "distancia": "distance"}
	fileHands = map[string]bool{"": true, loadHand: true, "total": true, "total_con_barra": true, "sin_carga": true}
)

const loadHand = "por_mano"

func readPlanJSON(raw []byte) (planFile, error) {
	var f planFile
	// Qué es, antes que nada: lo de otra versión puede tener otros campos.
	var head struct {
		Format  any `json:"formato"`
		Version any `json:"version"`
		Type    any `json:"tipo"`
	}
	if json.Unmarshal(raw, &head); head.Format != formatName {
		return f, app.Bad("Esto no es un plan de Entreno: tiene que empezar con \"formato\": \"entreno\".")
	}
	switch {
	case head.Version == nil:
		return f, app.Bad("El plan no dice su versión: falta \"version\": 1.")
	case fmt.Sprint(head.Version) != fmt.Sprint(formatVersion):
		return f, app.Bad(fmt.Sprintf("El plan es de la versión %s del formato, y aquí solo se entiende la %d.", textx.Line(fmt.Sprint(head.Version), 20), formatVersion))
	case head.Type == formatHistory:
		return f, app.Bad("Esto es un historial, no un plan. Aquí solo se importan planes: nunca apuntan series hechas.")
	case head.Type != formatPlan:
		return f, app.Bad("El fichero no dice que es un plan: falta \"tipo\": \"plan\".")
	}
	var j jsonPlan
	if err := strict(raw, "El plan", &j); err != nil {
		return f, err
	}
	f.plan = plan{ID: textx.Line(j.ID, 200), Name: textx.Line(j.Name, 80), From: strings.TrimSpace(j.From), Order: j.Order}
	if f.plan.Order == "" {
		f.plan.Order = orderSequence
	}
	if j.Weeks != nil {
		if f.plan.Weeks = *j.Weeks; *j.Weeks < 1 || *j.Weeks > maxPlanWeeks {
			return f, app.Bad(fmt.Sprintf("El plan: «semanas» va de 1 a %d.", maxPlanWeeks))
		}
	}
	for i, raw := range j.Phases {
		at := fmt.Sprintf("Fase %d", i+1)
		var p jsonPhase
		if err := strict(raw, at, &p); err != nil {
			return f, err
		}
		if p.Name = textx.Line(p.Name, 60); p.Name == "" {
			return f, app.Bad(at + ": le falta el nombre.")
		}
		weeks, err := f.plan.fileWeeks(p.Weeks, at)
		if err != nil {
			return f, err
		}
		f.plan.Phases = append(f.plan.Phases, planPhase{p.Name, weeks})
	}
	if len(j.Sessions) == 0 || len(j.Sessions) > maxPlanSessions {
		return f, app.Bad(fmt.Sprintf("El plan: «sesiones» lleva de 1 a %d.", maxPlanSessions))
	}
	for i, raw := range j.Sessions {
		if err := f.addJSON(raw, fmt.Sprintf("Sesión %d", i+1)); err != nil {
			return f, err
		}
	}
	return f, nil
}

// fileWeeks son las semanas de una fase o de un objetivo: dos números, del primero al último.
func (p plan) fileWeeks(w []int, at string) ([2]int, error) {
	last := p.Weeks
	if last == 0 {
		last = maxPlanWeeks
	}
	if len(w) != 2 || badWeeks([2]int(w), last) {
		return [2]int{}, app.Bad(fmt.Sprintf("%s: «semanas» son dos números, la primera y la última, de 1 a %d.", at, last))
	}
	return [2]int(w), nil
}

func (f *planFile) addJSON(raw []byte, at string) error {
	var j jsonSession
	if err := strict(raw, at, &j); err != nil {
		return err
	}
	s := fileSession{routine: routine{Slot: textx.Line(j.ID, 80), Name: textx.Line(j.Name, 60), Days: j.Days, Optional: j.Optional}}
	if s.Name == "" {
		return app.Bad(at + ": le falta el nombre.")
	}
	at = fmt.Sprintf("%s («%s»)", at, s.Name)
	for _, d := range j.Days {
		if d < 0 || d > 6 {
			return app.Bad(at + ": los días van de 0 (domingo) a 6 (sábado).")
		}
	}
	for i, raw := range j.Items {
		at := fmt.Sprintf("%s, ejercicio %d", at, i+1)
		var e jsonItem
		if err := strict(raw, at, &e); err != nil {
			return err
		}
		it := fileItem{key: textx.Line(e.Key, 80), name: textx.Line(e.Name, maxExName), own: e.Key == "", kind: fileKinds[e.Kind], hand: e.Load}
		if it.key == "" && it.name == "" {
			return app.Bad(at + ": le falta la clave o el nombre.")
		}
		label := it.name
		if label == "" {
			label = it.key
		}
		at = fmt.Sprintf("%s («%s»)", at, label)
		if _, ok := fileKinds[e.Kind]; !ok {
			return app.Bad(at + ": «medida» es repeticiones, tiempo o distancia.")
		}
		if !fileHands[e.Load] {
			return app.Bad(at + ": «carga» es por_mano, total, total_con_barra o sin_carga.")
		}
		it.Note, it.Group, it.EachSide = textx.Line(e.Note, maxItemNote), textx.Line(e.Group, 20), e.EachSide
		if e.Rest != nil {
			it.RestSec = clamp(*e.Rest, 15, 600) // como en el formulario; 0 sería «no lo dice»
		}
		for n, raw := range e.Goals {
			at := fmt.Sprintf("%s, objetivo %d", at, n+1)
			var g jsonGoal
			if err := strict(raw, at, &g); err != nil {
				return err
			}
			out := goal{Sets: g.Sets, Min: g.Min, Max: g.Max, Kg: g.Kg, RIR: g.RIR}
			if g.LoadPct != nil {
				if out.LoadPct = *g.LoadPct; out.LoadPct == 0 {
					return app.Bad(at + ": «carga_pct» va de 30 a 120.")
				}
			}
			out.Weeks = [2]int{1, 0} // sin semanas, todo el plan
			if g.Weeks != nil {
				var err error
				if out.Weeks, err = f.plan.fileWeeks(g.Weeks, at); err != nil {
					return err
				}
			}
			if msg := out.fault(); msg != "" {
				return app.Bad(at + ": " + msg)
			}
			it.Goals = append(it.Goals, out)
		}
		switch e.Type {
		case "", "trabajo":
			if len(it.Goals) == 0 {
				return app.Bad(at + ": le faltan los objetivos.")
			}
			s.items = append(s.items, it)
		case "calentamiento":
			if s.Warmup == nil {
				s.Warmup = &[]warmLine{}
			}
			*s.Warmup = append(*s.Warmup, f.step(it, s.Name))
		case "movilidad":
			s.Mobility = append(s.Mobility, f.step(it, s.Name))
		case "aproximacion":
			f.skipped = append(f.skipped, fmt.Sprintf("«%s», en «%s»: las series de aproximación las pone la app.", label, s.Name))
		default:
			return app.Bad(at + ": «tipo» es trabajo, calentamiento, aproximacion o movilidad.")
		}
	}
	f.sessions = append(f.sessions, s)
	return s.fault(at)
}

// step es un ejercicio de calentamiento o de movilidad como un paso de la rutina, que no tiene
// nota ni semanas.
func (f *planFile) step(it fileItem, session string) warmLine {
	l := warmLine{Name: it.name}
	e, ok := lookup(it.key)
	if l.Name == "" {
		if l.Name = it.key; ok {
			l.Name = e.Name
		}
	}
	if len(it.Goals) > 0 {
		g := it.Goals[0]
		g.RIR, g.LoadPct = nil, 0
		kind := it.kind
		if kind == "" {
			kind = e.Kind
		}
		l.Amount = goalText(g, kind, it.EachSide, false)
	}
	if len(it.Goals) == 0 && utf8.RuneCountInString(it.Note) <= maxWarmAmount { // «5 de cada una»
		l.Amount = it.Note
	} else if it.Note != "" || len(it.Goals) > 1 {
		f.skipped = append(f.skipped, fmt.Sprintf("De «%s», en «%s», la nota o los cambios por semanas: un paso solo lleva nombre y cantidad.", l.Name, session))
	}
	return l
}

// fault dice qué le pasa a una sesión.
func (s fileSession) fault(at string) error {
	if n := len(s.items); n == 0 || n > maxPlanItems {
		return app.Bad(fmt.Sprintf("%s: lleva de 1 a %d ejercicios.", at, maxPlanItems))
	}
	return nil
}

// fault dice qué le pasa a un objetivo («» si vale); los límites, los de checkGoals.
func (g goal) fault() string {
	switch {
	case g.Sets < 1 || g.Sets > 10:
		return "las series van de 1 a 10."
	case g.Min < 1 || g.Max < g.Min || g.Max > 600:
		return "el mínimo y el máximo van de 1 a 600, y el máximo no puede ser menor."
	case g.Kg != nil && (*g.Kg < 0 || *g.Kg > 1000):
		return "los kilos van de 0 a 1000."
	case g.RIR != nil && (*g.RIR < 0 || *g.RIR > 5):
		return "el RIR va de 0 a 5."
	case g.LoadPct != 0 && (g.LoadPct < 30 || g.LoadPct > 120):
		return "el porcentaje de la carga va de 30 a 120."
	}
	return ""
}

// goalText es un objetivo como se escribe en el formato: «3×6–10 · 20 kg por mano · RIR 3».
func goalText(g goal, kind string, eachSide, hand bool) string {
	s := fmt.Sprintf("%d×%d", g.Sets, g.Min)
	if g.Max > g.Min {
		s += fmt.Sprintf("–%d", g.Max)
	}
	s += unitSuffix(kind)
	if eachSide {
		s += " por lado"
	}
	if g.Kg != nil && *g.Kg > 0 {
		s += " · " + trimNum(*g.Kg) + " kg"
		if hand {
			s += " por mano"
		}
	}
	if g.LoadPct > 0 {
		s += fmt.Sprintf(" · al %d %%", g.LoadPct)
	}
	if g.RIR != nil {
		s += fmt.Sprintf(" · RIR %d", *g.RIR)
	}
	return s
}

// lastWeek es la última semana de la que habla; open dice si algo sigue hasta el final, sea cual sea.
func (f planFile) lastWeek() (last int, open bool) {
	last = 1
	see := func(w [2]int) { last, open = max(last, w[0], w[1]), open || w[1] == 0 }
	for _, p := range f.plan.Phases {
		see(p.Weeks)
	}
	for _, s := range f.sessions {
		for _, it := range s.items {
			for _, g := range it.Goals {
				see(g.Weeks)
			}
		}
	}
	return last, open
}

// firstWeek es la primera semana de la que hablan sus ejercicios.
func (f planFile) firstWeek() int {
	first := maxPlanWeeks
	for _, s := range f.sessions {
		for _, it := range s.items {
			for _, g := range it.Goals {
				first = min(first, g.Weeks[0])
			}
		}
	}
	return first
}
