package entreno

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"homeserver/platform/app"
)

type moveIn struct {
	Desde   string   `json:"desde" jsonschema:"clave del ejercicio con el que se apuntó (p. ej. bench_press)"`
	A       string   `json:"a" jsonschema:"clave del ejercicio bueno (p. ej. dumbbell_bench_press)"`
	Nombres []string `json:"nombres,omitempty" jsonschema:"solo lo escrito de estas maneras; vacío: todo (y también cambian las rutinas)"`
}

type recordIn struct {
	Texto string `json:"texto" jsonschema:"lo hecho, una línea por ejercicio y en el formato de siempre: «Lat machine 3x10 50kg rir 2», «Farmer carry 3x20m 22kg», «Hollow hold 3x45s», «Rir 2» suelto para el anterior"`
	Fecha string `json:"fecha,omitempty" jsonschema:"AAAA-MM-DD si no es hoy"`
}

// exerciseView es un ejercicio de una sesión, legible.
type exerciseView struct {
	Ejercicio string `json:"ejercicio"`
	Series    string `json:"series"`
	Mejor1RM  string `json:"mejor_1rm_estimado,omitempty"`
	Nota      string `json:"nota,omitempty"`
}

type sessionView struct {
	ID         int64          `json:"id"`
	Dia        string         `json:"dia"`
	Ejercicios []exerciseView `json:"ejercicios"`
	Notas      []string       `json:"notas,omitempty"`
}

type recordOut struct {
	Sesion       int64          `json:"sesion"`
	Apuntados    []exerciseView `json:"apuntados"`
	SinReconocer []string       `json:"sin_reconocer,omitempty"`
	Parecidos    []likeness     `json:"parecidos,omitempty"`
}

type lastIn struct {
	Sesiones int `json:"sesiones,omitempty" jsonschema:"cuántas (por defecto 5, como mucho 30)"`
}

type sessionsOut struct {
	Sesiones []sessionView `json:"sesiones"`
}

type historyIn struct {
	Ejercicio string `json:"ejercicio" jsonschema:"nombre del ejercicio, como lo diga la persona"`
	Veces     int    `json:"veces,omitempty" jsonschema:"cuántas veces (por defecto 10)"`
}

type historyOut struct {
	Ejercicio string       `json:"ejercicio"`
	Veces     []historyRow `json:"veces"`
	Record    string       `json:"record_1rm_estimado,omitempty"`
}

type historyRow struct {
	Dia    string `json:"dia"`
	Series string `json:"series"`
	E1RM   string `json:"1rm_estimado,omitempty"`
	Nota   string `json:"nota,omitempty"`
}

type aliasIn struct {
	Nombre    string `json:"nombre" jsonschema:"como lo escribe la persona («Pressa»)"`
	Ejercicio string `json:"ejercicio" jsonschema:"clave del catálogo (de entreno_catalogo), la que viene en parecidos o «nuevo» para crear un ejercicio propio con ese nombre"`
}

type catalogIn struct {
	Texto string `json:"texto" jsonschema:"palabras del nombre"`
}

type catalogRow struct {
	Clave   string   `json:"clave"`
	Nombre  string   `json:"nombre"`
	Musculo []string `json:"musculos"`
}

type idIn struct {
	ID int64 `json:"id"`
}

func viewOf(x session, custom map[string]string) sessionView {
	v := sessionView{ID: x.ID, Dia: x.Day.Format("2006-01-02"), Notas: x.Notes, Ejercicios: []exerciseView{}}
	for _, e := range x.Exercises {
		v.Ejercicios = append(v.Ejercicios, exView(e, custom))
	}
	return v
}

func exView(e exerciseLog, custom map[string]string) exerciseView {
	ev := exerciseView{Ejercicio: exerciseName(e.Key, e.Name, custom), Series: summarize(e), Nota: e.Note}
	if _, v := best(e); v > 0 {
		ev.Mejor1RM = trimNum(v) + " kg"
	}
	return ev
}

func addTools(env *app.Env, svc *service) {
	addAnalysisTool(env, svc)
	app.AddTool(env, &mcp.Tool{Name: "entreno_registrar", Description: "Apunta ejercicios del gimnasio en la sesión de hoy (o de la fecha), en el formato de las notas de la persona. Lo interpreta el programa, no tú: pasa el texto tal cual lo dice o lo dicta. Devuelve lo apuntado y los nombres que no reconoce, que no se apuntan: pregúntale a cuál corresponden (si están en parecidos, si es ese), usa entreno_alias y apunta solo lo que faltaba"},
		func(ctx context.Context, who app.Identity, in recordIn) (recordOut, error) {
			if utf8.RuneCountInString(in.Texto) > maxText {
				return recordOut{}, errLongText
			}
			at, err := svc.doneAt(in.Fecha)
			if err != nil {
				return recordOut{}, err
			}
			res, err := svc.record(ctx, who.User, in.Texto, at, "asistente")
			out := recordOut{Sesion: res.SessionID, SinReconocer: res.Unknown, Parecidos: res.Likely, Apuntados: []exerciseView{}}
			custom, _ := svc.store.customNames(ctx, who.User)
			for _, e := range res.Saved {
				out.Apuntados = append(out.Apuntados, exView(e, custom))
			}
			return out, err
		})
	app.AddTool(env, &mcp.Tool{Name: "entreno_ultimas", Description: "Las últimas sesiones de gimnasio, con cada ejercicio, sus series y el 1RM estimado"},
		func(ctx context.Context, who app.Identity, in lastIn) (sessionsOut, error) {
			n := in.Sesiones
			if n <= 0 || n > 30 {
				n = 5
			}
			list, err := svc.store.sessions(ctx, who.User, time.Time{}, svc.clock().AddDate(0, 0, 1), n)
			out := sessionsOut{Sesiones: []sessionView{}}
			custom, _ := svc.store.customNames(ctx, who.User)
			for _, x := range list {
				out.Sesiones = append(out.Sesiones, viewOf(x, custom))
			}
			return out, err
		})
	app.AddTool(env, &mcp.Tool{Name: "entreno_historial", Description: "Cómo ha ido un ejercicio en el tiempo: cada vez que se hizo, con series, carga, RIR y 1RM estimado, y el récord"},
		func(ctx context.Context, who app.Identity, in historyIn) (historyOut, error) {
			if utf8.RuneCountInString(in.Ejercicio) > maxExName {
				return historyOut{}, errLongName
			}
			nm, err := svc.store.matcherFor(ctx, who.User)
			if err != nil {
				return historyOut{}, err
			}
			key, err := nm.ask(in.Ejercicio)
			if err != nil {
				return historyOut{}, err
			}
			n := in.Veces
			if n <= 0 || n > 60 {
				n = 10
			}
			list, err := svc.store.history(ctx, who.User, key, 0)
			if err != nil {
				return historyOut{}, err
			}
			custom, _ := svc.store.customNames(ctx, who.User)
			out := historyOut{Ejercicio: exerciseName(key, in.Ejercicio, custom), Veces: []historyRow{}}
			record := 0.0
			for i, d := range list {
				e := d.Entry.inKind(nm.kind(key))
				_, v := best(e)
				record = max(record, v)
				if i < n {
					row := historyRow{Dia: d.Day.Format("2006-01-02"), Series: summarize(e), Nota: e.Note}
					if v > 0 {
						row.E1RM = trimNum(v) + " kg"
					}
					out.Veces = append(out.Veces, row)
				}
			}
			if record > 0 {
				out.Record = trimNum(record) + " kg"
			}
			return out, nil
		})
	app.AddTool(env, &mcp.Tool{Name: "entreno_hoy", Description: "Qué toca hoy en el gimnasio: la rutina del día (o la indicada) y, por ejercicio, lo de la última vez, lo propuesto para hoy (doble progresión con RIR, calculada por el programa) y si está estancado. Si sigue un plan, en qué semana va y la sesión que toca, con lo de esa semana"},
		func(ctx context.Context, who app.Identity, in todayIn) (todayOut, error) {
			if utf8.RuneCountInString(in.Rutina) > maxExName {
				return todayOut{}, app.Bad("el nombre de la rutina es demasiado largo")
			}
			now := svc.clock()
			pr, err := svc.program(ctx, who.User, now)
			if err != nil {
				return todayOut{}, err
			}
			var out todayOut
			if pr.turn != nil {
				out.Plan = pr.turn.Name + ": " + pr.turn.text(now)
			}
			var r routine
			if in.Rutina != "" {
				for _, x := range pr.all() {
					if x.gone() {
						continue
					}
					if strings.EqualFold(fold(x.Name), fold(in.Rutina)) || strings.Contains(fold(x.Name), fold(in.Rutina)) {
						r = x
						break
					}
				}
				if r.ID == 0 {
					return todayOut{}, app.Bad(fmt.Sprintf("no hay ninguna rutina «%s»", in.Rutina))
				}
			} else {
				x, d, err := svc.today(ctx, who.User, pr, now)
				switch {
				case err != nil:
					return todayOut{}, err
				case x != nil:
					r = *x
				case len(pr.mine)+len(pr.rest) == 0:
					return todayOut{}, app.Bad("aún no hay rutinas: créalas en Entreno → Rutinas (pueden detectarse del historial)")
				default:
					out.Aviso, out.Ejercicios = "Hoy no toca nada.", []planItem{}
					if next := d.next(now); next != "" {
						out.Aviso += " Lo siguiente: " + next + "."
					}
					return out, nil
				}
				if d.free && pr.turn.state == planRunning {
					out.Aviso = "Hoy no es día de ir según el plan: esto es lo siguiente."
				}
			}
			if len(r.Items) == 0 {
				return todayOut{}, app.Bad(fmt.Sprintf("esta semana «%s» no toca", r.Name))
			}
			items, err := svc.plan(ctx, who.User, r, now)
			out.Rutina, out.Calentamiento, out.Ejercicios, out.Movilidad = r.Name, r.warmup(items), items, r.mobility()
			for _, it := range items {
				out.HechasHoy += countWork(it.DoneToday)
			}
			return out, err
		})
	app.AddTool(env, &mcp.Tool{Name: "entreno_rutinas", Description: "Las rutinas de la persona, con sus días y ejercicios (series, rango, RIR objetivo y descanso). Si sigue un plan, sus sesiones van primero, en orden y con lo de esta semana"},
		func(ctx context.Context, who app.Identity, _ struct{}) (map[string]any, error) {
			now := svc.clock()
			pr, err := svc.program(ctx, who.User, now)
			if err != nil {
				return nil, err
			}
			custom, _ := svc.store.customNames(ctx, who.User)
			var out []map[string]any
			for _, r := range pr.all() {
				if r.gone() {
					continue
				}
				var ds, exs []string
				for _, d := range r.Days {
					ds = append(ds, weekdays[d])
				}
				for _, it := range r.Items {
					exs = append(exs, exerciseName(it.Key, "", custom)+": "+itemText(it))
				}
				x := map[string]any{"id": r.ID, "nombre": r.Name, "dias": ds, "ejercicios": exs, "calentamiento": r.warmupText()}
				if r.Hour != "" && len(r.Days) > 0 {
					x["hora"] = fmt.Sprintf("%s (%d min)", r.Hour, r.Minutes)
				}
				if pr.inPlan(r) {
					x["del_plan"] = true
					if r.Optional {
						x["opcional"] = true
					}
				}
				out = append(out, x)
			}
			if out == nil {
				out = []map[string]any{}
			}
			res := map[string]any{"rutinas": out}
			if pr.turn != nil {
				res["plan"] = pr.turn.Name + ": " + pr.turn.text(now)
			}
			return res, nil
		})
	app.AddTool(env, &mcp.Tool{Name: "entreno_ficha", Description: "Cómo se hace un ejercicio: explicación (de wger o free-exercise-db), músculos y material. Cita la fuente si la usas"},
		func(ctx context.Context, who app.Identity, in historyIn) (map[string]any, error) {
			if utf8.RuneCountInString(in.Ejercicio) > maxExName {
				return nil, errLongName
			}
			nm, err := svc.store.matcherFor(ctx, who.User)
			if err != nil {
				return nil, err
			}
			key, err := nm.ask(in.Ejercicio)
			if err != nil {
				return nil, err
			}
			e, ok := lookup(key)
			if !ok {
				return nil, app.Bad(fmt.Sprintf("no tengo ficha de «%s»", in.Ejercicio))
			}
			d := details(e)
			desc := d.Desc
			if r := []rune(desc); len(r) > 1500 {
				desc = string(r[:1500]) + "…"
			}
			return map[string]any{"ejercicio": d.Name, "en_ingles": d.English, "como_se_hace": desc, "idioma": d.DescLang,
				"musculos": d.Muscles, "material": d.Equipment, "fuente": d.Sources}, nil
		})
	app.AddTool(env, &mcp.Tool{Name: "entreno_catalogo", Description: "Busca ejercicios en el catálogo (para saber la clave al asignar un nombre que no se reconoce)"},
		func(ctx context.Context, _ app.Identity, in catalogIn) (map[string][]catalogRow, error) {
			return map[string][]catalogRow{"ejercicios": searchCatalog(cutQuery(in.Texto), 15)}, nil
		})
	app.AddTool(env, &mcp.Tool{Name: "entreno_cambiar_ejercicio", Description: "Pasa lo apuntado como un ejercicio a otro, cuando se reconoció mal («el press banca era con mancuernas, no con barra»): las veces apuntadas y su historial, y lo que se apunte después con esos nombres. Claves con entreno_catalogo o entreno_ultimas. Confirma antes con la persona qué se pasa y a cuál"},
		func(ctx context.Context, who app.Identity, in moveIn) (moveResult, error) {
			// Como el formulario: las claves con su forma y, en total, lo que
			// cabe en él.
			size := 0
			for _, n := range in.Nombres {
				size += len(n)
			}
			if !reKey().MatchString(in.Desde) || !reKey().MatchString(in.A) || size > maxMoveForm {
				return moveResult{}, app.Bad("claves o nombres no válidos: míralos con entreno_catalogo o entreno_ultimas")
			}
			res, err := svc.moveExercise(ctx, who.User, in.Desde, in.A, in.Nombres)
			if err == nil && res.Moved == 0 {
				err = app.Bad("no había nada apuntado así en ese ejercicio")
			}
			return res, err
		})
	app.AddTool(env, &mcp.Tool{Name: "entreno_alias", Description: "Recuerda que la persona llama así a un ejercicio («Pressa» = prensa de piernas), o crea un ejercicio propio con ese nombre («nuevo»). Después, entreno_registrar ya lo reconoce"},
		func(ctx context.Context, who app.Identity, in aliasIn) (map[string]string, error) {
			in.Nombre = strings.TrimSpace(in.Nombre)
			switch {
			case in.Nombre == "":
				return nil, app.Bad("falta el nombre del ejercicio")
			case utf8.RuneCountInString(in.Nombre) > maxExName:
				return nil, errLongName
			case !named(in.Nombre): // antes de crear nada
				return nil, errNoName
			}
			key := in.Ejercicio
			if key == "nuevo" {
				var err error
				if key, err = svc.store.addCustom(ctx, who.User, in.Nombre, "reps"); err != nil {
					return nil, err
				}
			} else if ok, err := svc.validExercise(ctx, who.User, key); err != nil {
				return nil, err
			} else if !ok {
				return nil, app.Bad(fmt.Sprintf("«%s» no es una clave del catálogo: búscala con entreno_catalogo", key))
			}
			if err := svc.store.setAlias(ctx, who.User, in.Nombre, key); err != nil {
				return nil, err
			}
			custom, _ := svc.store.customNames(ctx, who.User)
			return map[string]string{"nombre": in.Nombre, "ejercicio": exerciseName(key, in.Nombre, custom)}, nil
		})
	app.AddTool(env, &mcp.Tool{Name: "entreno_borrar_sesion", Description: "Borra una sesión de gimnasio entera por su id. Confirma antes con la persona"},
		func(ctx context.Context, who app.Identity, in idIn) (map[string]bool, error) {
			return map[string]bool{"borrada": true}, svc.store.deleteSession(ctx, who.User, in.ID)
		})
	addPainTool(env, svc)
	addBodyTools(env, svc)
	addNutritionTools(env, svc)
}

// searchCatalog busca en el catálogo por palabras del nombre o los alias.
func searchCatalog(q string, limit int) []catalogRow {
	words := strings.Fields(fold(q))
	type scored struct {
		e     exercise
		score int
	}
	var hits []scored
	for _, e := range allExercises() {
		hay := " " + fold(e.Name+" "+strings.Join(e.Aliases, " ")+" "+strings.Join(e.Muscles, " ")) + " "
		score := 0
		for _, w := range words {
			if strings.Contains(hay, " "+w) {
				score++
			}
		}
		if score == len(words) && score > 0 {
			hits = append(hits, scored{e, score})
		}
	}
	sort.SliceStable(hits, func(i, j int) bool { return hits[i].e.Name < hits[j].e.Name })
	out := []catalogRow{}
	for i, h := range hits {
		if i == limit {
			break
		}
		out = append(out, catalogRow{Clave: h.e.Key, Nombre: h.e.Name, Musculo: h.e.Muscles})
	}
	return out
}

type todayIn struct {
	Rutina string `json:"rutina,omitempty" jsonschema:"nombre de la rutina si no es la de hoy"`
}

type todayOut struct {
	Plan          string     `json:"plan,omitempty"`
	Aviso         string     `json:"aviso,omitempty"`
	Rutina        string     `json:"rutina,omitempty"`
	Calentamiento []warmStep `json:"calentamiento,omitempty"`
	Ejercicios    []planItem `json:"ejercicios"`
	Movilidad     []warmStep `json:"movilidad,omitempty" jsonschema:"al acabar"`
	HechasHoy     int        `json:"series_hechas_hoy"`
}
