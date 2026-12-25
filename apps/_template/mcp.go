package plantilla

import (
	"context"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"homeserver/platform/app"
)

// Lo que ve el asistente. Las descripciones son para él: dicen cuándo usar cada tool.

type itemOut struct {
	ID     int64  `json:"id"`
	Titulo string `json:"titulo"`
	Nota   string `json:"nota,omitempty"`
	Creado string `json:"creado" jsonschema:"cuándo se apuntó"`
}

func outOf(it item) itemOut {
	return itemOut{it.ID, it.Title, it.Note, it.Created.Format(time.RFC3339)}
}

type listIn struct{}

type listOut struct {
	Apuntes []itemOut `json:"apuntes"`
}

type addIn struct {
	Titulo string `json:"titulo" jsonschema:"de qué es, en una línea"`
	Nota   string `json:"nota,omitempty" jsonschema:"lo demás, si hay algo más"`
}

type deleteIn struct {
	ID int64 `json:"id" jsonschema:"el id del apunte, de plantilla_lista"`
}

type deleteOut struct {
	Borrado bool `json:"borrado"`
}

func addTools(env *app.Env, s *store) {
	app.AddTool(env, &mcp.Tool{Name: "plantilla_lista", Description: "Los apuntes de la persona, del más nuevo al más antiguo.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true}},
		func(ctx context.Context, who app.Identity, _ listIn) (listOut, error) {
			items, err := s.list(ctx, who.User)
			out := listOut{Apuntes: []itemOut{}}
			for _, it := range items {
				out.Apuntes = append(out.Apuntes, outOf(it))
			}
			return out, err
		})
	app.AddTool(env, &mcp.Tool{Name: "plantilla_apuntar", Description: "Guarda un apunte nuevo."},
		func(ctx context.Context, who app.Identity, in addIn) (itemOut, error) {
			it, err := s.add(ctx, who.User, itemData{Title: in.Titulo, Note: in.Nota})
			return outOf(it), err
		})
	app.AddTool(env, &mcp.Tool{Name: "plantilla_borrar", Description: "Borra un apunte. No se puede deshacer: solo si la persona lo pide."},
		func(ctx context.Context, who app.Identity, in deleteIn) (deleteOut, error) {
			err := s.delete(ctx, who.User, in.ID)
			return deleteOut{err == nil}, err
		})
}
