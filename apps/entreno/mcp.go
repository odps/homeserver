package main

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

func identity(req *mcp.CallToolRequest) (app.Identity, error) {
	if req.Extra != nil {
		if who := app.UserFrom(req.Extra.Header); who.IsUser() {
			return who, nil
		}
	}
	return app.Identity{}, userErr("este token no está asociado a ninguna persona: créalo «en nombre de» un usuario en el panel")
}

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
	Ejercicio string `json:"ejercicio" jsonschema:"clave del catálogo (de entreno_catalogo) o «nuevo» para crear un ejercicio propio con ese nombre"`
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

func (s *service) views(ctx context.Context, owner string, x session) sessionView {
	custom, _ := s.store.customNames(ctx, owner)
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

func addTools(server *mcp.Server, svc *service) {
	addAnalysisTool(server, svc)
	addTool(server, svc, &mcp.Tool{Name: "entreno_registrar", Description: "Apunta ejercicios del gimnasio en la sesión de hoy (o de la fecha), en el formato de las notas de la persona. Lo interpreta el programa, no tú: pasa el texto tal cual lo dice o lo dicta. Devuelve lo apuntado y los nombres que no reconoce (pregúntale a cuál corresponden y usa entreno_alias)"},
		func(ctx context.Context, req *mcp.CallToolRequest, in recordIn) (*mcp.CallToolResult, recordOut, error) {
			who, err := identity(req)
			if err != nil {
				return nil, recordOut{}, err
			}
			if utf8.RuneCountInString(in.Texto) > maxText {
				return nil, recordOut{}, errLongText
			}
			at, err := svc.doneAt(in.Fecha)
			if err != nil {
				return nil, recordOut{}, err
			}
			res, err := svc.record(ctx, who.User, in.Texto, at, "asistente")
			out := recordOut{Sesion: res.SessionID, SinReconocer: res.Unknown, Apuntados: []exerciseView{}}
			custom, _ := svc.store.customNames(ctx, who.User)
			for _, e := range res.Saved {
				out.Apuntados = append(out.Apuntados, exView(e, custom))
			}
			return nil, out, err
		})
	addTool(server, svc, &mcp.Tool{Name: "entreno_ultimas", Description: "Las últimas sesiones de gimnasio, con cada ejercicio, sus series y el 1RM estimado"},
		func(ctx context.Context, req *mcp.CallToolRequest, in lastIn) (*mcp.CallToolResult, sessionsOut, error) {
			who, err := identity(req)
			if err != nil {
				return nil, sessionsOut{}, err
			}
			n := in.Sesiones
			if n <= 0 || n > 30 {
				n = 5
			}
			list, err := svc.store.sessions(ctx, who.User, time.Time{}, svc.clock().AddDate(0, 0, 1), n)
			out := sessionsOut{Sesiones: []sessionView{}}
			for _, x := range list {
				out.Sesiones = append(out.Sesiones, svc.views(ctx, who.User, x))
			}
			return nil, out, err
		})
	addTool(server, svc, &mcp.Tool{Name: "entreno_historial", Description: "Cómo ha ido un ejercicio en el tiempo: cada vez que se hizo, con series, carga, RIR y 1RM estimado, y el récord"},
		func(ctx context.Context, req *mcp.CallToolRequest, in historyIn) (*mcp.CallToolResult, historyOut, error) {
			who, err := identity(req)
			if err != nil {
				return nil, historyOut{}, err
			}
			if utf8.RuneCountInString(in.Ejercicio) > maxExName {
				return nil, historyOut{}, errLongName
			}
			nm, err := svc.store.matcherFor(ctx, who.User)
			if err != nil {
				return nil, historyOut{}, err
			}
			key, ok := nm.resolve(in.Ejercicio)
			if !ok {
				return nil, historyOut{}, userErrf("no reconozco «%s»: búscalo con entreno_catalogo", in.Ejercicio)
			}
			n := in.Veces
			if n <= 0 || n > 60 {
				n = 10
			}
			list, err := svc.store.history(ctx, who.User, key, 0)
			if err != nil {
				return nil, historyOut{}, err
			}
			custom, _ := svc.store.customNames(ctx, who.User)
			out := historyOut{Ejercicio: exerciseName(key, in.Ejercicio, custom), Veces: []historyRow{}}
			record := 0.0
			for i, d := range list {
				_, v := best(d.Entry)
				record = max(record, v)
				if i < n {
					row := historyRow{Dia: d.Day.Format("2006-01-02"), Series: summarize(d.Entry), Nota: d.Entry.Note}
					if v > 0 {
						row.E1RM = trimNum(v) + " kg"
					}
					out.Veces = append(out.Veces, row)
				}
			}
			if record > 0 {
				out.Record = trimNum(record) + " kg"
			}
			return nil, out, nil
		})
	addTool(server, svc, &mcp.Tool{Name: "entreno_hoy", Description: "Qué toca hoy en el gimnasio: la rutina del día (o la indicada) y, por ejercicio, lo de la última vez, lo propuesto para hoy (doble progresión con RIR, calculada por el programa) y si está estancado"},
		func(ctx context.Context, req *mcp.CallToolRequest, in todayIn) (*mcp.CallToolResult, todayOut, error) {
			who, err := identity(req)
			if err != nil {
				return nil, todayOut{}, err
			}
			if utf8.RuneCountInString(in.Rutina) > maxExName {
				return nil, todayOut{}, userErr("el nombre de la rutina es demasiado largo")
			}
			now := svc.clock()
			var r routine
			if in.Rutina != "" {
				list, err := svc.store.routines(ctx, who.User)
				if err != nil {
					return nil, todayOut{}, err
				}
				for _, x := range list {
					if strings.EqualFold(fold(x.Name), fold(in.Rutina)) || strings.Contains(fold(x.Name), fold(in.Rutina)) {
						r = x
						break
					}
				}
				if r.ID == 0 {
					return nil, todayOut{}, userErrf("no hay ninguna rutina «%s»", in.Rutina)
				}
			} else {
				var ok bool
				if r, ok, err = svc.todayRoutine(ctx, who.User, now); err != nil {
					return nil, todayOut{}, err
				} else if !ok {
					return nil, todayOut{}, userErr("aún no hay rutinas: créalas en Entreno → Rutinas (pueden detectarse del historial)")
				}
			}
			items, err := svc.plan(ctx, who.User, r, now)
			out := todayOut{Rutina: r.Name, Ejercicios: items}
			for _, it := range items {
				out.HechasHoy += len(it.DoneToday)
			}
			return nil, out, err
		})
	addTool(server, svc, &mcp.Tool{Name: "entreno_rutinas", Description: "Las rutinas de la persona, con sus días y ejercicios (series, rango, RIR objetivo y descanso)"},
		func(ctx context.Context, req *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, map[string]any, error) {
			who, err := identity(req)
			if err != nil {
				return nil, nil, err
			}
			list, err := svc.store.routines(ctx, who.User)
			if err != nil {
				return nil, nil, err
			}
			custom, _ := svc.store.customNames(ctx, who.User)
			days := []string{"domingo", "lunes", "martes", "miércoles", "jueves", "viernes", "sábado"}
			var out []map[string]any
			for _, r := range list {
				var ds, exs []string
				for _, d := range r.Days {
					ds = append(ds, days[d])
				}
				for _, it := range r.Items {
					exs = append(exs, fmt.Sprintf("%s: %d × %d–%d · RIR %d · %d s de descanso", exerciseName(it.Key, "", custom), it.Sets, it.Min, it.Max, it.RIR, it.RestSec))
				}
				x := map[string]any{"id": r.ID, "nombre": r.Name, "dias": ds, "ejercicios": exs}
				if r.Hour != "" && len(r.Days) > 0 {
					x["hora"] = fmt.Sprintf("%s (%d min)", r.Hour, r.Minutes)
				}
				out = append(out, x)
			}
			if out == nil {
				out = []map[string]any{}
			}
			return nil, map[string]any{"rutinas": out}, nil
		})
	addTool(server, svc, &mcp.Tool{Name: "entreno_ficha", Description: "Cómo se hace un ejercicio: explicación (de wger o free-exercise-db), músculos y material. Cita la fuente si la usas"},
		func(ctx context.Context, req *mcp.CallToolRequest, in historyIn) (*mcp.CallToolResult, map[string]any, error) {
			who, err := identity(req)
			if err != nil {
				return nil, nil, err
			}
			if utf8.RuneCountInString(in.Ejercicio) > maxExName {
				return nil, nil, errLongName
			}
			nm, err := svc.store.matcherFor(ctx, who.User)
			if err != nil {
				return nil, nil, err
			}
			key, ok := nm.resolve(in.Ejercicio)
			e, found := lookup(key)
			if !ok || !found {
				return nil, nil, userErrf("no tengo ficha de «%s»", in.Ejercicio)
			}
			d := details(e)
			desc := d.Desc
			if r := []rune(desc); len(r) > 1500 {
				desc = string(r[:1500]) + "…"
			}
			return nil, map[string]any{"ejercicio": d.Name, "en_ingles": d.English, "como_se_hace": desc, "idioma": d.DescLang,
				"musculos": d.Muscles, "material": d.Equipment, "fuente": d.Sources}, nil
		})
	addTool(server, svc, &mcp.Tool{Name: "entreno_catalogo", Description: "Busca ejercicios en el catálogo (para saber la clave al asignar un nombre que no se reconoce)"},
		func(ctx context.Context, req *mcp.CallToolRequest, in catalogIn) (*mcp.CallToolResult, map[string][]catalogRow, error) {
			if _, err := identity(req); err != nil {
				return nil, nil, err
			}
			return nil, map[string][]catalogRow{"ejercicios": searchCatalog(cutQuery(in.Texto), 15)}, nil
		})
	addTool(server, svc, &mcp.Tool{Name: "entreno_cambiar_ejercicio", Description: "Pasa lo apuntado como un ejercicio a otro, cuando se reconoció mal («el press banca era con mancuernas, no con barra»): las veces apuntadas y su historial, y lo que se apunte después con esos nombres. Claves con entreno_catalogo o entreno_ultimas. Confirma antes con la persona qué se pasa y a cuál"},
		func(ctx context.Context, req *mcp.CallToolRequest, in moveIn) (*mcp.CallToolResult, moveResult, error) {
			who, err := identity(req)
			if err != nil {
				return nil, moveResult{}, err
			}
			// Como el formulario: las claves con su forma y, en total, lo que
			// cabe en él.
			size := 0
			for _, n := range in.Nombres {
				size += len(n)
			}
			if !reKey.MatchString(in.Desde) || !reKey.MatchString(in.A) || size > maxMoveForm {
				return nil, moveResult{}, userErr("claves o nombres no válidos: míralos con entreno_catalogo o entreno_ultimas")
			}
			res, err := svc.moveExercise(ctx, who.User, in.Desde, in.A, in.Nombres)
			if err == nil && res.Moved == 0 {
				err = userErr("no había nada apuntado así en ese ejercicio")
			}
			return nil, res, err
		})
	addTool(server, svc, &mcp.Tool{Name: "entreno_alias", Description: "Recuerda que la persona llama así a un ejercicio («Pressa» = prensa de piernas), o crea un ejercicio propio con ese nombre («nuevo»). Después, entreno_registrar ya lo reconoce"},
		func(ctx context.Context, req *mcp.CallToolRequest, in aliasIn) (*mcp.CallToolResult, map[string]string, error) {
			who, err := identity(req)
			if err != nil {
				return nil, nil, err
			}
			in.Nombre = strings.TrimSpace(in.Nombre)
			switch {
			case in.Nombre == "":
				return nil, nil, userErr("falta el nombre del ejercicio")
			case utf8.RuneCountInString(in.Nombre) > maxExName:
				return nil, nil, errLongName
			}
			key := in.Ejercicio
			if key == "nuevo" {
				if key, err = svc.store.addCustom(ctx, who.User, in.Nombre, "reps"); err != nil {
					return nil, nil, err
				}
			} else if _, ok := lookup(key); !ok {
				return nil, nil, userErrf("«%s» no es una clave del catálogo: búscala con entreno_catalogo", key)
			}
			if err := svc.store.setAlias(ctx, who.User, in.Nombre, key); err != nil {
				return nil, nil, err
			}
			custom, _ := svc.store.customNames(ctx, who.User)
			return nil, map[string]string{"nombre": in.Nombre, "ejercicio": exerciseName(key, in.Nombre, custom)}, nil
		})
	addTool(server, svc, &mcp.Tool{Name: "entreno_borrar_sesion", Description: "Borra una sesión de gimnasio entera por su id. Confirma antes con la persona"},
		func(ctx context.Context, req *mcp.CallToolRequest, in idIn) (*mcp.CallToolResult, map[string]bool, error) {
			who, err := identity(req)
			if err != nil {
				return nil, nil, err
			}
			return nil, map[string]bool{"borrada": true}, svc.store.deleteSession(ctx, who.User, in.ID)
		})
	addBodyTools(server, svc)
	addNutritionTools(server, svc)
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
	Rutina     string     `json:"rutina"`
	Ejercicios []planItem `json:"ejercicios"`
	HechasHoy  int        `json:"series_hechas_hoy"`
}
