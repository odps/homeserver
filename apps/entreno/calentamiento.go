package entreno

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"

	"homeserver/platform/app"
	"homeserver/platform/textx"
)

// Calentamiento de una rutina, sin IA: unos minutos suaves, movimientos para los músculos de
// ese día y, en los ejercicios con carga, series de aproximación. No se apunta ni cuenta para
// nada: lo que se marca se queda en el navegador o en el móvil.

const (
	maxWarmLines  = 8
	maxWarmName   = 60
	maxWarmAmount = 30
)

// warmMove es un movimiento conocido.
type warmMove struct {
	ID, Name, Amount, How string
	For                   []string // los músculos a los que prepara (muscleGroups)
}

// warmEasy va siempre primero.
var warmEasy = warmMove{ID: "easy_cardio", Name: "Bici, remo o cinta", Amount: "5 min", How: "Suave: tienes que poder hablar sin parar."}

// warmMoves va en el orden en que se hacen: primero movilidad, luego activación. El id no
// cambia nunca; si es también un ejercicio del catálogo, es su clave.
var warmMoves = []warmMove{
	{"ankle_rocks", "Balanceo de tobillo", "10 por lado", "Con un pie delante, lleva la rodilla más allá de la punta sin levantar el talón.", []string{"cuadriceps", "gemelo", "tibial"}},
	{"leg_swings", "Balanceo de pierna", "10 por lado", "Agarrado a algo, lleva la pierna adelante y atrás, cada vez un poco más alto.", []string{"isquios", "gluteo"}},
	{"hip_flexor", "Flexor de cadera", "30 s por lado", "Con una rodilla en el suelo, aprieta el glúteo de ese lado y lleva la cadera adelante.", []string{"cuadriceps"}},
	{"hip_90_90", "Cadera 90/90", "8 por lado", "Sentado con las dos rodillas dobladas en ángulo recto, pásalas de un lado al otro.", []string{"gluteo", "aductores"}},
	{"adductor_rocks", "Balanceo de aductores", "8 por lado", "A cuatro patas con una pierna estirada hacia el lado, lleva la cadera atrás y vuelve.", []string{"aductores"}},
	{"deep_squat_hold", "Aguantar abajo en sentadilla", "30 s", "Baja del todo, agarrado a algo si te hace falta, y abre las rodillas con los codos.", []string{"aductores", "cuadriceps"}},
	{"lunge_twist", "Zancada con giro", "5 por lado", "En una zancada larga, apoya una mano junto al pie y abre el otro brazo hacia el techo.", []string{"gluteo", "isquios", "aductores", "cuerpo entero"}},
	{"inchworm", "Oruga", "6 veces", "Agáchate, camina con las manos hasta la plancha y vuelve con los pies hacia ellas.", []string{"isquios", "abdomen", "cuerpo entero"}},
	{"cat_cow", "Gato y camello", "8 veces", "A cuatro patas, redondea la espalda y luego arquéala, al ritmo de la respiración.", []string{"lumbar", "abdomen", "espalda"}},
	{"open_book", "Libro abierto", "8 por lado", "Tumbado de lado con las rodillas dobladas, abre el brazo de arriba hasta el otro lado.", []string{"pecho", "espalda"}},
	{"thoracic_extension", "Extensión dorsal en banco", "8 veces", "De rodillas y con los codos en un banco, baja el pecho hacia el suelo y vuelve.", []string{"hombro", "espalda"}},
	{"lat_stretch", "Dorsal en un poste", "30 s por lado", "Agárrate con una mano y echa la cadera atrás hasta notar el costado.", []string{"espalda"}},
	{"arm_circles", "Círculos de brazos", "10 por sentido", "Con los brazos estirados, de pequeños a grandes, hacia delante y hacia atrás.", []string{"hombro", "pecho", "biceps", "triceps", "cuerpo entero"}},
	{"shoulder_rolls", "Círculos de hombros", "10 veces", "Súbelos hacia las orejas, llévalos atrás y bájalos del todo.", []string{"trapecio"}},
	{"wrist_rocks", "Muñecas en el suelo", "10 por lado", "A cuatro patas con las manos apoyadas, lleva el peso adelante, atrás y a los lados.", []string{"antebrazo"}},
	{"elbow_pumps", "Doblar y estirar codos", "15 veces", "Con los brazos junto al cuerpo, dobla y estira del todo, apretando arriba y abajo.", []string{"biceps", "triceps", "antebrazo"}},

	{"dead_hang", "Colgarse de la barra", "20 s", "Con los brazos estirados y los hombros sueltos; si cuesta, apoya los pies.", []string{"espalda", "antebrazo"}},
	{"scapular_pull", "Escápulas, colgado", "8 veces", "Sin doblar los codos, baja los hombros y suéltalos; si cuesta, apoya los pies.", []string{"espalda", "trapecio", "biceps"}},
	{"wall_slides", "Brazos por la pared", "10 veces", "Con la espalda en la pared, sube y baja los brazos sin despegarlos.", []string{"hombro", "trapecio"}},
	{"band_pull_apart", "Abrir la banda", "15 veces", "Con los brazos estirados, ábrela hasta el pecho. Sin banda, junta las escápulas igual.", []string{"espalda", "hombro", "trapecio"}},
	{"band_external_rotation", "Rotación externa con banda", "12 por lado", "Con el codo pegado al cuerpo, gira la mano hacia fuera. Sin banda, tumbado de lado.", []string{"hombro"}},
	{"prone_ytw", "Y, T y W boca abajo", "5 de cada una", "Tumbado, dibuja cada letra con los brazos levantándolos del suelo.", []string{"espalda", "trapecio"}},
	{"scapular_push_up", "Flexión de escápulas", "10 veces", "En plancha y sin doblar los codos, junta las escápulas y sepáralas.", []string{"pecho"}},
	{"incline_push_up", "Flexiones en un banco", "8 veces", "Con las manos en el banco, baja despacio y sube. Que te sobren muchas.", []string{"pecho", "triceps"}},
	{"glute_bridge", "Puente de glúteo", "12 veces", "Boca arriba con las rodillas dobladas, sube la cadera y aguanta un segundo apretando.", []string{"gluteo", "isquios", "lumbar"}},
	{"clamshell", "Almeja", "12 por lado", "De lado con las rodillas dobladas, abre la de arriba sin mover la cadera.", []string{"gluteo"}},
	{"band_lateral_walk", "Pasos laterales con banda", "10 por lado", "Con la banda sobre las rodillas y algo agachado. Sin banda, igual y un poco más abajo.", []string{"gluteo"}},
	{"bodyweight_squat", "Sentadilla sin peso", "10 veces", "Baja en tres segundos y sube, con todo el pie apoyado.", []string{"cuadriceps", "gluteo", "cuerpo entero"}},
	{"good_morning", "Buenos días sin peso", "10 veces", "Con las manos en la cadera y las rodillas algo dobladas, lleva la cadera atrás y vuelve.", []string{"isquios", "lumbar"}},
	{"calf_raise", "Subir talones", "15 veces", "De pie, sube despacio, aguanta un segundo arriba y baja del todo.", []string{"gemelo", "tibial"}},
	{"dead_bug", "Dead bug", "6 por lado", "Boca arriba, baja un brazo y la pierna contraria sin despegar la lumbar.", []string{"abdomen", "lumbar"}},
	{"bird_dog", "Bird dog", "6 por lado", "A cuatro patas, estira un brazo y la pierna contraria, y aguanta dos segundos.", []string{"lumbar", "abdomen", "gluteo"}},
}

// warmLine es un paso de los que escribe la persona. Si es uno conocido se guarda igual, con
// su nombre; sin cantidad, lleva la suya.
type warmLine struct {
	Name   string `json:"nombre"`
	Amount string `json:"cantidad,omitempty"`
}

// bad dice qué le pasa («» si vale).
func (l warmLine) bad() string {
	switch {
	case l.Name == "":
		return "A un paso le falta el nombre."
	case utf8.RuneCountInString(l.Name) > maxWarmName || utf8.RuneCountInString(l.Amount) > maxWarmAmount:
		return fmt.Sprintf("El paso «%s» es demasiado largo: %d letras el nombre y %d la cantidad.", textx.Line(l.Name, 40), maxWarmName, maxWarmAmount)
	}
	return ""
}

// checkWarmup deja limpios los pasos escritos por la persona.
func (r *routine) checkWarmup() error {
	if r.Warmup == nil {
		return nil
	}
	lines, err := checkLines(*r.Warmup, "El calentamiento")
	if err == nil {
		r.Warmup = &lines
	}
	return err
}

// checkLines limpia unos pasos y quita los vacíos; de es de qué son.
func checkLines(list []warmLine, de string) ([]warmLine, error) {
	lines := []warmLine{}
	for _, l := range list {
		l.Name, l.Amount = textx.Line(l.Name, 200), textx.Line(l.Amount, 200)
		if l == (warmLine{}) {
			continue
		}
		if msg := l.bad(); msg != "" {
			return nil, app.Bad(msg)
		}
		lines = append(lines, l)
	}
	if len(lines) > maxWarmLines {
		return nil, app.Bad(fmt.Sprintf("%s tiene %d pasos como mucho.", de, maxWarmLines))
	}
	return lines, nil
}

// warmStep es un paso tal como se enseña.
type warmStep struct {
	ID     string `json:"id" jsonschema:"no cambia: con él se recuerda lo marcado, que no se manda"`
	Name   string `json:"name"`
	Amount string `json:"amount" jsonschema:"«10 por lado», «30 s»; vacío si la persona no lo ha puesto"`
	How    string `json:"how,omitempty" jsonschema:"cómo se hace, en una frase; falta en lo escrito por la persona"`
}

func (m warmMove) step() warmStep { return warmStep{m.ID, m.Name, m.Amount, m.How} }

func (s warmStep) text() string {
	if s.Amount == "" {
		return s.Name
	}
	return s.Name + ", " + s.Amount
}

// rampSet es una serie de aproximación.
type rampSet struct {
	Reps int     `json:"reps"`
	Kg   float64 `json:"kg"`
}

// Text es como el de una serie: «10 × 20 kg».
func (s rampSet) Text() string { return doneText(setLog{Reps: s.Reps, Kg: s.Kg}) }

// warmup son los pasos de la rutina, y pone en su plan las series de aproximación.
func (r routine) warmup(plan []planItem) []warmStep {
	if r.Warmup == nil {
		addRamps(plan)
		return autoWarmup(r.Items)
	}
	if len(*r.Warmup) == 0 {
		return nil
	}
	addRamps(plan)
	return ownWarmup(*r.Warmup)
}

// warmAlways son los que no faltan un día de esos músculos: lo que preparan trabaja siempre ahí
// y casi ninguna rutina lleva un ejercicio suyo.
var warmAlways = []struct {
	id  string
	day []string
}{
	{"adductor_rocks", []string{"cuadriceps", "isquios", "gluteo", "aductores"}},
	{"band_external_rotation", []string{"pecho", "espalda", "hombro"}},
}

// warmTwins dice qué movimiento es cada ejercicio del catálogo que también sirve para calentar,
// por su clave o por cualquiera de sus nombres.
var warmTwins = sync.OnceValue(func() map[string]string {
	ids := map[string]string{}
	for _, m := range warmMoves {
		ids[fold(m.Name)], ids[fold(strings.ReplaceAll(m.ID, "_", " "))] = m.ID, m.ID
	}
	twins := map[string]string{}
	for _, e := range allExercises() {
		for _, n := range append([]string{e.Name, strings.ReplaceAll(e.Key, "_", " ")}, e.Aliases...) {
			if id := ids[fold(n)]; id != "" {
				twins[e.Key] = id
			}
		}
	}
	return twins
})

// autoWarmup es lo suave, los de warmAlways y los movimientos que más series de hoy preparan:
// tres, y hasta cinco si queda algún músculo sin el suyo. Lo ya preparado pesa menos en el
// siguiente, y lo que hoy es un ejercicio de la rutina no se propone.
func autoWarmup(items []routineItem) []warmStep {
	need, pending, today := map[string]float64{}, map[string]bool{}, map[string]bool{}
	for _, it := range items {
		today[warmTwins()[it.Key]] = true
		e, _ := lookup(it.Key)
		for _, m := range e.Muscles {
			need[m] += float64(it.Sets)
			pending[m] = true
		}
	}
	var picks []int
	pick := func(i int) {
		for _, g := range warmMoves[i].For {
			need[g] /= 4
			delete(pending, g)
		}
		picks = append(picks, i)
	}
	for _, a := range warmAlways {
		if slices.ContainsFunc(a.day, func(g string) bool { return need[g] > 0 }) && !today[a.id] {
			pick(slices.IndexFunc(warmMoves, func(m warmMove) bool { return m.ID == a.id }))
		}
	}
	for len(picks) < 3 || (len(picks) < 5 && len(pending) > 0) {
		best, most := -1, 0.0
		for i, m := range warmMoves {
			if today[m.ID] || slices.Contains(picks, i) {
				continue
			}
			if len(picks) >= 3 && !slices.ContainsFunc(m.For, func(g string) bool { return pending[g] }) {
				continue
			}
			sum := 0.0
			for _, g := range m.For {
				sum += need[g]
			}
			if sum > most {
				best, most = i, sum
			}
		}
		if best < 0 && len(picks) >= 3 { // lo que falta es de la persona, o ya se hace hoy
			break
		}
		if best < 0 { // nada más para lo de hoy, o músculos que no se conocen: lo general
			need["cuerpo entero"] = 1
			continue
		}
		pick(best)
	}
	slices.Sort(picks)
	out := []warmStep{warmEasy.step()}
	for _, i := range picks {
		out = append(out, warmMoves[i].step())
	}
	return out
}

// mobility son los pasos de después. Llevan otro id: uno puede estar también al principio, y lo
// marcado entonces no es esto.
func (r routine) mobility() []warmStep {
	out := ownWarmup(r.Mobility)
	for i := range out {
		out[i].ID = "m_" + out[i].ID
	}
	return out
}

// ownWarmup son los pasos de la persona: los conocidos, con su id y su explicación.
func ownWarmup(lines []warmLine) []warmStep {
	var out []warmStep
	seen := map[string]bool{}
	for _, l := range lines {
		s := warmStep{ID: warmID(l.Name + "\n" + l.Amount), Name: l.Name, Amount: l.Amount}
		for _, m := range knownWarmups() {
			if fold(m.Name) == fold(l.Name) {
				if s = m.step(); l.Amount != "" {
					s.Amount = l.Amount
				}
			}
		}
		for seen[s.ID] { // dos veces el mismo
			s.ID = warmID(s.ID)
		}
		seen[s.ID] = true
		out = append(out, s)
	}
	return out
}

func warmID(s string) string {
	sum := sha256.Sum256([]byte(s))
	return "t" + hex.EncodeToString(sum[:6])
}

func knownWarmups() []warmMove { return append([]warmMove{warmEasy}, warmMoves...) }

// addRamps pone las series de aproximación: las del primer ejercicio con carga, y una en los
// siguientes si hasta ellos no se ha trabajado ninguno de sus músculos.
func addRamps(plan []planItem) {
	worked := map[string]bool{}
	first := true
	for i := range plan {
		p := &plan[i]
		e, _ := lookup(p.Key)
		fresh := len(e.Muscles) > 0 && !slices.ContainsFunc(e.Muscles, func(m string) bool { return worked[m] })
		if p.Kind == "reps" && p.Target.Kg > 0 {
			if first || fresh {
				p.Ramp = ramp(e, p.Target.Kg, !first)
			}
			first = first && len(p.Ramp) == 0 // uno muy ligero, o asistido, no calienta para el que venga
		}
		for _, m := range e.Muscles {
			worked[m] = true
		}
	}
}

// ramp son las series hasta kg, con lo que se puede poner. Con poca carga, menos o ninguna; con
// el propio peso ya levantado (fondos con lastre), solo una.
func ramp(e exercise, kg float64, one bool) []rampSet {
	if kg < 10 || e.Key == "assisted_pull_up" { // ahí los kg ayudan: con menos, cuesta más
		return nil
	}
	parts := []float64{1. / 3, .58, .83}
	switch {
	case one || e.Bodyweight || kg < 20:
		parts = []float64{.6}
	case kg < 40:
		parts = []float64{.45, .75}
	}
	step, empty := e.Step, 0.0
	if step == 0 {
		step = 2.5
	}
	if e.Equipment == "barra" || e.Key == "trap_bar_deadlift" {
		empty = 20
	}
	var out []rampSet
	last, gap := 0.0, max(step, kg*.12)
	for _, part := range parts {
		v := max(empty, roundTo(kg*part, step))
		if v-last < gap || kg-v < gap {
			continue
		}
		reps := 3
		if v <= kg*.5 {
			reps = 10
		} else if v <= kg*.7 {
			reps = 6
		}
		out = append(out, rampSet{reps, v})
		last = v
	}
	return out
}

// warmupText es el calentamiento de una rutina, en una línea para el asistente.
func (r routine) warmupText() string {
	var out []string
	for _, s := range r.warmup(nil) {
		out = append(out, s.text())
	}
	switch text := strings.Join(out, "; "); {
	case text == "":
		return "sin calentamiento"
	case r.Warmup == nil:
		return "automático: " + text
	default:
		return text
	}
}
