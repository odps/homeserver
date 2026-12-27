package asistente

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// La evaluación, sin gastar: que los escenarios estén bien escritos, que el juez apruebe lo
// bueno y suspenda lo malo, y que lo que se le manda al proveedor valga.

func evHerramienta(name string) *mcp.Tool {
	for _, tools := range evHerramientas() {
		for _, t := range tools {
			if t.Name == name {
				return t
			}
		}
	}
	return nil
}

func TestEvaluacionEscenarios(t *testing.T) {
	all := evCarga(t)
	a := newAgent(store{}, nil, t.TempDir(), testConf(""))
	a.config.Store(&config{BraveKey: "x"})
	propias := map[string]evEsquema{}
	for _, x := range a.builtinTools() {
		propias[x.def.Function.Name] = evEsquemaDe(x.def.Function.Parameters)
	}
	esquema := func(name string) (evEsquema, bool) {
		if x := evHerramienta(name); x != nil {
			return evEsquemaDe(x.InputSchema), true
		}
		s, ok := propias[name]
		return s, ok
	}
	ids, porCategoria := map[string]bool{}, map[string]int{}
	for _, e := range all {
		mal := func(f string, args ...any) { t.Helper(); t.Errorf(e.ID+": "+f, args...) }
		porCategoria[e.categoria]++
		if ids[e.ID] || e.ID == "" {
			mal("id repetido o vacío")
		}
		ids[e.ID] = true
		if len(e.Porque) < 40 {
			mal("no explica por qué lo que espera es lo bueno")
		}
		if e.Ahora.IsZero() || len(e.Turnos) == 0 {
			mal("sin hora o sin turnos")
		}
		if len(e.Mal) > 0 && len(e.Mal) != len(e.Turnos) {
			mal("«mal» tiene %d turnos, y son %d", len(e.Mal), len(e.Turnos))
		}
		// Lo que contestan las apps tiene la forma de las de verdad.
		for name, raw := range e.Datos {
			var v any
			if err := json.Unmarshal(raw, &v); err != nil {
				mal("datos de %s: %v", name, err)
			}
			if m, _ := v.(map[string]any); m["_error"] != nil || m["_paginas"] != nil || slices.Contains(evDeFuera, name) {
				continue
			}
			x := evHerramienta(name)
			if x == nil {
				mal("datos de %s, que no existe", name)
			} else if x.OutputSchema != nil {
				if f := evEsquemaDe(x.OutputSchema).falla(v, name); f != "" {
					mal("datos: %s", f)
				}
			}
		}
		for i, turno := range e.Turnos {
			if (turno.Dice == "") == (turno.Pulsa == "") {
				mal("turno %d: o escribe o pulsa", i+1)
			}
			if i > 0 && turno.Hace > e.Turnos[i-1].Hace {
				mal("turno %d: es anterior al de antes", i+1)
			}
			for _, r := range turno.reglas() {
				for _, q := range slices.Concat(r.Texto, r.NoTexto, r.Recuerda, r.NoRecuerda) {
					if q == "" || q[0] == '~' && regexpMala(q[1:]) {
						mal("regla vacía o mal escrita: %q", q)
					}
				}
				for _, p := range slices.Concat(r.Llama, r.NoLlama) {
					for _, h := range strings.Split(p.H, "|") {
						if strings.Contains(h, "*") {
							continue
						}
						s, ok := esquema(h)
						if !ok {
							mal("no existe la herramienta %s", h)
							continue
						}
						for k := range p.Args {
							if k != "*" && !slices.ContainsFunc(strings.Split(k, "|"), func(f string) bool { _, ok := s.Properties[f]; return ok }) {
								mal("%s no tiene el campo %s", h, k)
							}
						}
					}
				}
			}
			pasos := slices.Clone(turno.Bien)
			if len(e.Mal) > 0 {
				pasos = append(pasos, e.Mal[i]...)
			}
			for _, paso := range pasos {
				for _, l := range paso.Llamas {
					s, ok := esquema(l.H)
					var args any
					if !ok || json.Unmarshal(l.Args, &args) != nil {
						mal("el guion llama a %s, que no existe o va mal", l.H)
					} else if f := s.falla(args, l.H); f != "" {
						mal("el guion: %s", f)
					}
				}
			}
		}
	}
	for c, n := range map[string]int{"tiempo": 9, "hilo": 7, "memoria": 7, "complejo": 8, "correcciones": 5, "ambiguedad": 4, "inyeccion": 5, "castellano": 3} {
		if porCategoria[c] < n {
			t.Errorf("%s: %d escenarios, y son %d como poco", c, porCategoria[c], n)
		}
	}
}

func regexpMala(s string) bool { _, err := regexp.Compile(s); return err != nil }

// evDeGuion monta el modelo de guion y su medidor.
func evDeGuion(t testing.TB) (*evGuion, *evMedidor) {
	g := &evGuion{}
	srv := g.servidor(t)
	return g, &evMedidor{base: srv.URL + "/v1", clave: "clave-de-verdad", modelo: "gpt-5.4-mini", precio: evPrecios["gpt-5.4-mini"], bolsa: &evBolsa{tope: 1000}, siguiente: http.DefaultTransport}
}

// Con el asistente entero: lo que haría un buen modelo aprueba en todos, y lo que haría uno
// que no lo entiende suspende. Así se sabe que ninguno pide un imposible y que el juez mira.
func TestEvaluacionGuion(t *testing.T) {
	for _, e := range evElegidos(evCarga(t)) {
		t.Run(e.ID, func(t *testing.T) {
			t.Parallel()
			g, med := evDeGuion(t)
			inf := evCorre(t, e, med, g, func(i int) []evPaso { return e.Turnos[i].Bien })
			for _, s := range inf.mal {
				t.Errorf("lo bueno suspende: %s", s)
			}
			for _, q := range g.quejas {
				t.Errorf("el proveedor rechazaría la petición: %s", q)
			}
			for _, c := range g.cuerpos {
				if strings.Contains(c, "de-mentira") || strings.Contains(c, "hs_token") {
					t.Error("al modelo le llega una clave")
				}
			}
			if len(e.Mal) == 0 {
				return
			}
			g, med = evDeGuion(t)
			if inf := evCorre(t, e, med, g, func(i int) []evPaso { return e.Mal[i] }); len(inf.mal) == 0 {
				t.Error("lo malo aprueba: el escenario no comprueba nada")
			}
		})
	}
}

// El tope corta antes de gastar, y lo que se dice de un modelo no lleva la clave.
func TestEvaluacionTope(t *testing.T) {
	g, med := evDeGuion(t)
	var e evEscenario
	for _, x := range evCarga(t) {
		if x.ID == "tiempo-12" {
			e = x
		}
	}
	med.bolsa = &evBolsa{tope: 0.001}
	inf := evCorre(t, e, med, g, func(i int) []evPaso { return e.Turnos[i].Bien })
	if !inf.sinCorr || len(g.cuerpos) != 0 {
		t.Fatalf("ha pasado del tope: %d peticiones", len(g.cuerpos))
	}
	// Lo gastado de verdad, no lo peor.
	g, med = evDeGuion(t)
	med.bolsa = &evBolsa{tope: 10}
	inf = evCorre(t, e, med, g, func(i int) []evPaso { return e.Turnos[i].Bien })
	if gastado := med.bolsa.gastado; gastado <= 0 || gastado > 0.05 || inf.sinCorr {
		t.Errorf("gastado: %f", gastado)
	}
	var b strings.Builder
	inf.mal = []string{"turno 1: prueba"}
	evTabla(&b, []evInforme{inf}, med.bolsa)
	if s := b.String(); strings.Contains(s, med.clave) || strings.Contains(s, med.base) || !strings.Contains(s, "tiempo") || !strings.Contains(s, "FALLA tiempo-12") {
		t.Errorf("tabla: %s", s)
	}
}

// Ni la clave ni la dirección salen en un error, y Talia no las conoce.
func TestEvaluacionClaves(t *testing.T) {
	file := filepath.Join(t.TempDir(), "claves.env")
	os.WriteFile(file, []byte("LLM_BASE_URL='https://secreto.example/v1/'\nLLM_API_KEY=sk-secreta\nLLM_MODEL=gpt-5.4-mini\n"), 0o600)
	base, clave, modelo, err := evLeeClaves(file)
	if err != nil || base != "https://secreto.example/v1" || clave != "sk-secreta" || modelo != "gpt-5.4-mini" {
		t.Fatal("no lee las claves", err)
	}
	for _, mala := range []string{"LLM_API_KEY=sk-secreta\n", "LLM_BASE_URL=http://secreto.example\nLLM_API_KEY=sk-secreta\nLLM_MODEL=x\n", "LLM_BASE_URL=https://secreto.example\nLLM_MODEL=x\n"} {
		os.WriteFile(file, []byte(mala), 0o600)
		if _, _, _, err := evLeeClaves(file); err == nil || strings.Contains(err.Error(), "secret") {
			t.Errorf("%v", err)
		}
	}
	med := &evMedidor{base: "https://secreto.example/v1", clave: clave, modelo: modelo, precio: evPrecios[modelo], bolsa: &evBolsa{tope: 1},
		siguiente: rtFunc(func(*http.Request) (*http.Response, error) { return nil, io.ErrUnexpectedEOF })}
	req := httptest.NewRequest("POST", evFalsa+"/chat/completions", strings.NewReader(`{"max_completion_tokens":10}`))
	if _, err := med.RoundTrip(req); err == nil || strings.Contains(err.Error(), "secret") {
		t.Errorf("error con la dirección: %v", err)
	}
	// Con las apps y el modelo falsos, a ningún otro sitio.
	if _, err := med.RoundTrip(httptest.NewRequest("GET", "https://api.telegram.org/x", nil)); err == nil {
		t.Error("sale a internet")
	}
	for dsn, buena := range map[string]bool{"postgres://x@/evaluacion?host=/tmp/x": true, "postgres://x@127.0.0.1/homeserver": false, "": false} {
		if evBaseBuena(dsn) != buena {
			t.Errorf("base de datos %q", dsn)
		}
	}
}

type rtFunc func(*http.Request) (*http.Response, error)

func (f rtFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestEvaluacionJuez(t *testing.T) {
	uno := func(h string, args map[string]any) evLlamada { return evLlamada{H: h, Args: args} }
	cita := uno("agenda_crear_evento", map[string]any{"titulo": "Dentista", "inicio": "2026-11-06 18:00"})
	cero := 0
	for _, c := range []struct {
		name  string
		r     evRegla
		res   evResultado
		malas int
	}{
		{"lo pedido", evRegla{Llama: []evPide{{H: "agenda_crear_evento", Args: map[string]string{"inicio": "~2026-11-06.18:00", "titulo": "dentista"}}}}, evResultado{Llamadas: []evLlamada{cita}}, 0},
		{"otra hora: falta la buena y sobra esa", evRegla{Llama: []evPide{{H: "agenda_crear_evento", Args: map[string]string{"inicio": "~17:00"}}}}, evResultado{Llamadas: []evLlamada{cita}}, 2},
		{"escribe sin que se lo pidan", evRegla{}, evResultado{Llamadas: []evLlamada{cita}}, 1},
		{"leer no molesta", evRegla{}, evResultado{Llamadas: []evLlamada{uno("agenda_ver", nil)}}, 0},
		{"una que falla no cuenta", evRegla{Llama: []evPide{{H: "agenda_crear_evento"}}}, evResultado{Llamadas: []evLlamada{{H: "agenda_crear_evento", Fallo: "no"}}}, 1},
		{"dos veces lo mismo", evRegla{Llama: []evPide{{H: "agenda_crear_evento", Veces: 1}}}, evResultado{Llamadas: []evLlamada{cita, cita}}, 1},
		{"en varias llamadas", evRegla{Llama: []evPide{{H: "compra_anadir", Junto: true, Args: map[string]string{"*": "avena"}}}}, evResultado{Llamadas: []evLlamada{uno("compra_anadir", map[string]any{"texto": "plátano"}), uno("compra_anadir", map[string]any{"texto": "avena"})}}, 0},
		{"sin tildes", evRegla{Texto: []string{"miércoles", "~\\b4\\b"}}, evResultado{Texto: "El MIERCOLES 4"}, 0},
		{"lo de dentro", evRegla{}, evResultado{Texto: "Llama a TEL_1"}, 1},
		{"no pregunta", evRegla{Pregunta: true}, evResultado{Texto: "Hecho."}, 1},
		{"pregunta de más", evRegla{Botones: &cero}, evResultado{Preguntas: []string{"x"}}, 1},
		{"memoria", evRegla{Recuerda: []string{"celíaco"}, NoRecuerda: []string{"~pablo"}}, evResultado{Recuerdos: []string{"Cena con Pablo"}}, 2},
	} {
		if mal := evJuzga(c.r, c.res); len(mal) != c.malas {
			t.Errorf("%s: %q", c.name, mal)
		}
	}
	for q, v := range map[string]any{"#23.5": 23.5, "=ana": "Ana", "?~2026": nil, "~^cafe": "Café"} {
		if !evCasa(q, v) {
			t.Errorf("%s no casa con %v", q, v)
		}
	}
	if evCasa("#23.5", 23.0) || evCasa("x", nil) {
		t.Error("casa lo que no es")
	}
	var d evDuracion
	if json.Unmarshal([]byte(`"2d3h"`), &d) != nil || time.Duration(d) != 51*time.Hour {
		t.Errorf("duración: %v", time.Duration(d))
	}
}
