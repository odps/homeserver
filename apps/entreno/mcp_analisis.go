package entreno

import (
	"context"
	"math"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// entreno_analisis: el desglose de /analisis para Talia, para revisar un
// periodo y preparar el plan siguiente. Solo datos calculados por el
// programa.

const analysisToolMax = 25 // ejercicios como mucho (sin filtro)

type analysisIn struct {
	Desde     string `json:"desde,omitempty" jsonschema:"AAAA-MM-DD; vacío: hace 12 semanas"`
	Hasta     string `json:"hasta,omitempty" jsonschema:"AAAA-MM-DD; vacío: hoy"`
	Agrupar   string `json:"agrupar,omitempty" jsonschema:"semana o mes; vacío: por semanas hasta 16, si no por meses"`
	Ejercicio string `json:"ejercicio,omitempty" jsonschema:"solo este ejercicio, como lo diga la persona"`
}

type analysisOut struct {
	Desde      string            `json:"desde"`
	Hasta      string            `json:"hasta"`
	Agrupado   string            `json:"agrupado_por"`
	Franjas    []string          `json:"franjas"`
	Sesiones   int               `json:"sesiones"`
	PorSemana  float64           `json:"sesiones_por_semana"`
	Series     int               `json:"series_trabajo"`
	VolumenKg  float64           `json:"volumen_kg"`
	Anterior   analysisPrevOut   `json:"periodo_anterior"`
	Ejercicios []analysisExOut   `json:"ejercicios"`
	Omitidos   int               `json:"ejercicios_omitidos,omitempty"`
	Musculos   []analysisMuscOut `json:"series_por_grupo"`
	Nota       string            `json:"nota"`
}

type analysisPrevOut struct {
	Desde     string  `json:"desde"`
	Hasta     string  `json:"hasta"`
	Sesiones  int     `json:"sesiones"`
	Series    int     `json:"series_trabajo"`
	VolumenKg float64 `json:"volumen_kg"`
}

type analysisExOut struct {
	Ejercicio  string            `json:"ejercicio"`
	Grupos     []string          `json:"grupos,omitempty"`
	Sesiones   int               `json:"sesiones"`
	Series     int               `json:"series_trabajo"`
	Reps       int               `json:"repeticiones"`
	VolumenKg  float64           `json:"volumen_kg"`
	MejorE1RM  float64           `json:"mejor_e1rm_kg,omitempty"`
	MejorReps  int               `json:"mejores_reps_sin_carga,omitempty"`
	Primera    string            `json:"primera_vez,omitempty"`
	Ultima     string            `json:"ultima_vez,omitempty"`
	CambioPct  *float64          `json:"cambio_pct,omitempty"`
	PorFranjas []analysisCellOut `json:"por_franja"`
}

type analysisCellOut struct {
	Franja    string  `json:"franja"`
	Sesiones  int     `json:"sesiones"`
	Series    int     `json:"series_trabajo"`
	VolumenKg float64 `json:"volumen_kg"`
	E1RM      float64 `json:"e1rm_kg,omitempty"`
	Reps      int     `json:"mejores_reps_sin_carga,omitempty"`
}

type analysisMuscOut struct {
	Grupo     string  `json:"grupo"`
	Series    int     `json:"series"`
	PorSemana float64 `json:"por_semana"`
	PorFranja []int   `json:"por_franja"`
}

func addAnalysisTool(server *mcp.Server, svc *service) {
	addTool(server, svc, &mcp.Tool{Name: "entreno_analisis", Description: "Desglose del gimnasio en un periodo (por semanas o meses): sesiones, series de trabajo, volumen y, por ejercicio, su mejor 1RM estimado y cómo ha cambiado de la primera a la última vez, más las series por grupo muscular y la comparación con el periodo anterior. Para revisar cómo ha ido y preparar planes; da las cifras del programa sin recalcularlas"},
		func(ctx context.Context, req *mcp.CallToolRequest, in analysisIn) (*mcp.CallToolResult, analysisOut, error) {
			who, err := identity(req)
			if err != nil {
				return nil, analysisOut{}, err
			}
			today := dayOf(svc.clock())
			from, to, by, err := parseRange(today, strings.TrimSpace(in.Desde), strings.TrimSpace(in.Hasta), strings.TrimSpace(in.Agrupar))
			if err != nil {
				return nil, analysisOut{}, err
			}
			list, err := svc.store.sessions(ctx, who.User, time.Time{}, today.AddDate(0, 0, 1), 0)
			if err != nil {
				return nil, analysisOut{}, err
			}
			custom, _ := svc.store.customNames(ctx, who.User)
			a := analyze(list, from, to, by, custom)
			var only string
			if e := strings.TrimSpace(in.Ejercicio); e != "" {
				if utf8.RuneCountInString(e) > maxExName {
					return nil, analysisOut{}, errLongName
				}
				nm, err := svc.store.matcherFor(ctx, who.User)
				if err != nil {
					return nil, analysisOut{}, err
				}
				key, ok := nm.resolve(e)
				if !ok {
					return nil, analysisOut{}, userErrf("no reconozco «%s»: búscalo con entreno_catalogo", e)
				}
				only = key
			}
			return nil, analysisToOut(a, only), nil
		})
}

func analysisToOut(a *analysis, only string) analysisOut {
	out := analysisOut{Desde: isoDay(a.From), Hasta: isoDay(a.To), Agrupado: a.By, Franjas: []string{},
		Sesiones: a.Total.Sessions, PorSemana: round1(float64(a.Total.Sessions) / math.Max(a.Weeks, 1)),
		Series: a.Total.Sets, VolumenKg: math.Round(a.Total.Volume),
		Anterior:   analysisPrevOut{Desde: isoDay(a.PrevFrom), Hasta: isoDay(a.PrevTo), Sesiones: a.Prev.Sessions, Series: a.Prev.Sets, VolumenKg: math.Round(a.Prev.Volume)},
		Ejercicios: []analysisExOut{}, Musculos: []analysisMuscOut{},
		Nota: "Series de trabajo: las de al menos el 80 % de la carga más alta del ejercicio ese día. e1RM: 1RM estimado (Epley con RIR). cambio_pct: de la primera a la última sesión del periodo."}
	for _, s := range a.Spans {
		out.Franjas = append(out.Franjas, s.Label)
	}
	for _, s := range a.Exercises {
		if only != "" && s.Key != only {
			continue
		}
		if only == "" && len(out.Ejercicios) == analysisToolMax {
			out.Omitidos++
			continue
		}
		e := analysisExOut{Ejercicio: s.Name, Sesiones: s.Total.Sessions, Series: s.Total.Sets, Reps: s.Total.Reps,
			VolumenKg: math.Round(s.Total.Volume), MejorE1RM: round1(s.Total.E1RM), MejorReps: s.Total.TopReps, PorFranjas: []analysisCellOut{}}
		for _, m := range s.Muscles {
			e.Grupos = append(e.Grupos, muscleLabel(m))
		}
		if !s.FirstDay.IsZero() {
			e.Primera = isoDay(s.FirstDay) + " " + markText(s.First, s.FirstReps)
			e.Ultima = isoDay(s.LastDay) + " " + markText(s.Last, s.LastReps)
		}
		if v, ok := s.Change(); ok {
			v = round1(v)
			e.CambioPct = &v
		}
		for i, c := range s.Spans {
			if c.Sessions > 0 {
				e.PorFranjas = append(e.PorFranjas, analysisCellOut{Franja: a.Spans[i].Label, Sesiones: c.Sessions, Series: c.Sets,
					VolumenKg: math.Round(c.Volume), E1RM: round1(c.E1RM), Reps: c.TopReps})
			}
		}
		out.Ejercicios = append(out.Ejercicios, e)
	}
	for _, m := range a.Muscles {
		out.Musculos = append(out.Musculos, analysisMuscOut{Grupo: muscleLabel(m.Key), Series: m.Total,
			PorSemana: round1(float64(m.Total) / math.Max(a.Weeks, 1)), PorFranja: m.Spans})
	}
	return out
}
