package asistente

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"homeserver/platform/ops"
)

// Herramientas que el modelo puede usar. Lista cerrada: nada ejecuta órdenes
// en el sistema ni toca ficheros. Las de las apps llegan por MCP.

type tool struct {
	def toolDef
	app string // app de la que viene; vacía: propia del asistente
	run func(ctx context.Context, args json.RawMessage) (string, error)

	// reveal: recibe los datos reales en vez de las etiquetas. Solo para lo que
	// se queda en el servidor; sin ponerlo, no los recibe (salida.go).
	reveal bool
	// public: lo que devuelve no es de la persona, y sus campos no se ocultan
	// por el nombre (el «numero» de una parada no es el de un documento).
	public bool
	traits trait      // qué puede hacer: politica.go
	op     ops.OpMeta // la operación que hay detrás, si su app las tiene (confirmar.go)
}

// own marca una herramienta que trabaja en el servidor con datos de la persona.
func (t tool) own() tool { t.reveal = true; return t }

// open marca una herramienta que devuelve datos públicos.
func (t tool) open() tool { t.public = true; return t }

func newTool(name, description string, params map[string]any, run func(context.Context, json.RawMessage) (string, error)) tool {
	var t tool
	t.def.Type = "function"
	t.def.Function.Name = name
	t.def.Function.Description = description
	t.def.Function.Parameters = params
	t.run = run
	t.traits = traitsOf(name, description, nil)
	return t
}

// object construye un JSON Schema de objeto con propiedades de texto o número.
func object(required []string, props map[string]map[string]any) map[string]any {
	if required == nil {
		required = []string{}
	}
	return map[string]any{"type": "object", "properties": props, "required": required}
}

func str(desc string) map[string]any { return map[string]any{"type": "string", "description": desc} }
func integer(desc string) map[string]any {
	return map[string]any{"type": "integer", "description": desc}
}

func toJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func (a *agent) builtinTools() []tool {
	tools := append(a.baseTools(), a.memoriaTools()...)
	tools = append(tools, a.hiloTools()...)
	tools = append(tools, a.geoTools()...)
	tools = append(tools, a.transitTools()...)
	if a.cfg().BraveKey != "" {
		tools = append(tools, a.searchTool())
	}
	for i := range tools { // como con las de las apps: la que borra pero pregunta antes, se ofrece
		if asksFirst(tools[i].def.Function.Name, tools[i].op) {
			tools[i].traits |= asks
		}
	}
	return tools
}

// searchTool busca en internet; solo se ofrece si hay clave de Brave.
func (a *agent) searchTool() tool {
	return newTool("web_buscar", "Busca en internet. Úsala para noticias, datos actuales o cosas que no sabes con seguridad. Devuelve títulos, enlaces y extractos.",
		object([]string{"consulta"}, map[string]map[string]any{"consulta": str("Lo que hay que buscar, como en un buscador.")}),
		func(ctx context.Context, raw json.RawMessage) (string, error) {
			var in struct{ Consulta string }
			if err := json.Unmarshal(raw, &in); err != nil || strings.TrimSpace(in.Consulta) == "" {
				return "", fmt.Errorf("falta la consulta")
			}
			cfg := a.cfg()
			res, err := a.web.search(ctx, strings.TrimSpace(in.Consulta), cfg.BraveKey)
			return toJSON(map[string]any{"resultados": res}), err
		})
}

func (a *agent) baseTools() []tool {
	return []tool{
		newTool("notas_guardar", "Guarda una nota para recordarla más tarde (ideas, listas, datos que la persona pide apuntar o recordar).",
			object([]string{"texto"}, map[string]map[string]any{"texto": str("El texto de la nota, completo y claro.")}),
			func(ctx context.Context, raw json.RawMessage) (string, error) {
				var in struct{ Texto string }
				if err := json.Unmarshal(raw, &in); err != nil || strings.TrimSpace(in.Texto) == "" {
					return "", fmt.Errorf("falta el texto de la nota")
				}
				t := strings.TrimSpace(in.Texto)
				n, err := a.store.addNote(ctx, cutClean(t, 4000))
				return toJSON(map[string]any{"guardada": n}), err
			}).own(),
		newTool("notas_buscar", "Busca en las notas guardadas. Sin texto devuelve las más recientes.",
			object(nil, map[string]map[string]any{"texto": str("Palabras a buscar (opcional).")}),
			func(ctx context.Context, raw json.RawMessage) (string, error) {
				var in struct{ Texto string }
				json.Unmarshal(raw, &in)
				ns, err := a.store.notes(ctx, strings.TrimSpace(in.Texto), 20)
				return toJSON(map[string]any{"notas": ns}), err
			}).own(),
		newTool("notas_borrar", "Borra una nota por su id (búscala antes para saber el id).",
			object([]string{"id"}, map[string]map[string]any{"id": integer("Id de la nota.")}),
			func(ctx context.Context, raw json.RawMessage) (string, error) {
				var in struct{ ID int64 }
				if err := json.Unmarshal(raw, &in); err != nil || in.ID <= 0 {
					return "", fmt.Errorf("falta el id de la nota")
				}
				if err := a.store.deleteNote(ctx, in.ID); err != nil {
					return "", err
				}
				return `{"borrada":true}`, nil
			}).own(),
		newTool("web_leer", "Lee el texto de una página web (para resumirla o sacar datos). Solo abre enlaces https que haya escrito la persona o que hayan salido de web_buscar o de las noticias, tal cual.",
			object([]string{"url"}, map[string]map[string]any{"url": str("Dirección completa, con https://.")}),
			func(ctx context.Context, raw json.RawMessage) (string, error) {
				var in struct{ URL string }
				if err := json.Unmarshal(raw, &in); err != nil || in.URL == "" {
					return "", fmt.Errorf("falta la dirección")
				}
				title, text, err := a.web.read(ctx, in.URL)
				return toJSON(map[string]any{"titulo": title, "texto": text}), err
			}),
	}
}

// noSeSabe dice si de una llamada fallida no se sabe si llegó a hacerse.
func noSeSabe(err error) bool {
	var gone sinRespuesta
	return errors.As(err, &gone) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled)
}

// runToolErr ejecuta una herramienta con un plazo y devuelve el resultado como
// texto (también los errores: así puede corregirse) y, además, el error. Es el resultado
// entero y con los datos reales: al modelo se lo pasa llama.
func (a *agent) runToolErr(ctx context.Context, tools map[string]tool, call toolCall) (string, error) {
	fail := func(msg string) (string, error) { return toJSON(map[string]string{"error": msg}), errors.New(msg) }
	t, ok := tools[call.Function.Name]
	if !ok {
		return fail("herramienta desconocida: " + call.Function.Name)
	}
	args := json.RawMessage(call.Function.Arguments)
	if len(strings.TrimSpace(call.Function.Arguments)) == 0 {
		args = json.RawMessage("{}")
	}
	if !json.Valid(args) {
		return fail("argumentos no válidos (JSON mal formado)")
	}
	ctx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	out, err := t.run(ctx, args)
	if err != nil {
		a.log.Warn("herramienta", "nombre", call.Function.Name, "err", toolErr(err))
		if noSeSabe(err) && !soloLee[call.Function.Name] {
			return toJSON(map[string]string{"error": "La app no ha contestado: no se sabe si se ha hecho. No lo repitas: compruébalo con una consulta y díselo a la persona."}), err
		}
		return toJSON(map[string]string{"error": err.Error()}), err
	}
	return out, nil
}
