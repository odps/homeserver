package plantilla

import (
	"context"
	"math"
	"strings"
	"time"

	"homeserver/platform/app"
	"homeserver/platform/ops"
)

// Lo que se puede hacer, definido una vez (platform/ops): lo usan los formularios de la web,
// la API y el asistente. Los campos van en inglés. Doc es para el modelo: dice cuándo usarla.

type itemDTO struct {
	ID        string `json:"id"`
	Rev       int64  `json:"rev"`
	Title     string `json:"title"`
	Note      string `json:"note,omitempty"`
	CreatedAt string `json:"created_at" jsonschema:"cuándo se apuntó"`
}

func dtoOf(it item) itemDTO {
	return itemDTO{it.UID, it.Rev, it.Title, it.Note, it.Created.UTC().Format(time.RFC3339)}
}

type (
	createIn struct {
		Title string `json:"title" jsonschema:"de qué es, en una línea"`
		Note  string `json:"note,omitempty" jsonschema:"lo demás, si hay algo más"`
	}
	deleteIn struct {
		ID string `json:"id" jsonschema:"el id del apunte, de plantilla_lista"`
		ops.IfRev
	}
	listIn struct {
		ops.PageIn
	}
	itemOut struct {
		Item itemDTO `json:"item"`
	}
)

type operations struct {
	reg    *ops.Registry
	store  *store
	create *ops.Action[createIn, itemOut]
	delete *ops.Action[deleteIn, ops.Empty]
}

// describe da el OpenAPI, sin base de datos ni nada en marcha.
func describe() ([]byte, error) {
	return newOps(&app.Env{Name: "plantilla", Title: "Plantilla"}, &store{}).reg.OpenAPI()
}

func newOps(env *app.Env, s *store) *operations {
	r := ops.New(env, s.now, nil)
	o := &operations{reg: r, store: s}
	ops.AddEntity(r, "item", func(ctx context.Context, c *ops.Call, ids []string) (map[string]itemDTO, error) {
		items, err := s.in(c).byUID(ctx, c.Owner(), ids)
		out := map[string]itemDTO{}
		for _, it := range items {
			out[it.UID] = dtoOf(it)
		}
		return out, err
	})
	ops.Add(r, ops.Op[listIn, ops.Page[itemDTO]]{ID: "item.list", Title: "Ver los apuntes", Kind: ops.Query, Tool: "plantilla_lista",
		Doc: "Los apuntes de la persona, del más nuevo al más antiguo", Handle: o.list})
	o.create = ops.Add(r, ops.Op[createIn, itemOut]{ID: "item.create", Title: "Guardar un apunte", Kind: ops.Command, Tool: "plantilla_apuntar",
		Doc:     "Guarda un apunte nuevo",
		Example: createIn{"Llamar al taller", "Preguntar por la rueda"}, Ask: o.askCreate, Handle: o.add})
	o.delete = ops.Add(r, ops.Op[deleteIn, ops.Empty]{ID: "item.delete", Title: "Borrar un apunte", Kind: ops.Destructive, Tool: "plantilla_borrar",
		Doc:     "Borra un apunte por su id. No se puede deshacer: solo si la persona lo pide",
		Example: deleteIn{ID: "019b5a60-3f1c-7d2a-8a51-0c9f6e2b7d14"}, Ask: o.askDelete, Handle: o.remove})
	return o
}

func (o *operations) list(ctx context.Context, c *ops.Call, in listIn) (out ops.Page[itemDTO], err error) {
	before := int64(math.MaxInt64)
	if err := c.OpenCursor(in.Cursor, "", &before); err != nil {
		return out, err
	}
	items, err := o.store.in(c).page(ctx, c.Owner(), before, in.Size()+1) // uno más, para saber si sigue
	if err != nil {
		return out, err
	}
	if len(items) > in.Size() {
		items = items[:in.Size()]
		if out.NextCursor, err = c.NextCursor("", items[len(items)-1].ID); err != nil {
			return out, err
		}
	}
	for _, it := range items {
		out.Items = append(out.Items, dtoOf(it))
	}
	return out, nil
}

// text es un apunte entero: a la persona se le enseña todo lo que se va a escribir o a borrar.
func (d itemData) text() string {
	if d.Note == "" {
		return quoted(d.Title)
	}
	return quoted(d.Title) + " · nota " + quoted(d.Note)
}

// quoted pone entre comillas lo que ha escrito alguien. Las suyas se cambian, para que no
// parezca que acaba antes y que lo que sigue es otro campo.
func quoted(s string) string {
	return "«" + strings.NewReplacer("«", `"`, "»", `"`).Replace(s) + "»"
}

func (o *operations) askCreate(_ context.Context, _ *ops.Call, in createIn) (ops.Ask, error) {
	d, err := itemData{in.Title, in.Note}.clean()
	return ops.Ask{Text: d.text()}, err
}

func (o *operations) add(ctx context.Context, c *ops.Call, in createIn) (itemOut, error) {
	it, err := o.store.in(c).add(ctx, c.Owner(), itemData{in.Title, in.Note})
	return itemOut{dtoOf(it)}, err
}

func (o *operations) one(ctx context.Context, c *ops.Call, uid string) (item, error) {
	items, err := o.store.in(c).byUID(ctx, c.Owner(), []string{uid})
	if err == nil && len(items) == 0 {
		err = app.ErrNotFound
	}
	if err != nil {
		return item{}, err
	}
	return items[0], nil
}

func (o *operations) askDelete(ctx context.Context, c *ops.Call, in deleteIn) (ops.Ask, error) {
	it, err := o.one(ctx, c, in.ID)
	return ops.Ask{Text: it.text(), Rev: it.Rev}, err
}

func (o *operations) remove(ctx context.Context, c *ops.Call, in deleteIn) (ops.Empty, error) {
	it, err := o.one(ctx, c, in.ID)
	if err == nil {
		err = in.Check(it.Rev, dtoOf(it))
	}
	if err == nil {
		err = o.store.in(c).delete(ctx, c.Owner(), it.ID)
	}
	return ops.Empty{}, err
}
