package leer

import (
	"context"

	"homeserver/platform/app"
	"homeserver/platform/ops"
)

// Lo que usa la app del móvil (platform/ops): guardar un enlace y saber cuáles están ya. Sin
// tools: el asistente tiene las suyas (mcp.go).

type (
	newItemIn struct {
		URL   string `json:"url" jsonschema:"https://…"`
		Title string `json:"title,omitempty" jsonschema:"el título que ya se sabe; luego manda el de la página"`
	}
	newItemOut struct {
		State string `json:"state" jsonschema:"saved (guardado) o already (ya estaba; si estaba archivado, vuelve a pendientes)"`
	}
	savedIn struct {
		URLs []string `json:"urls" jsonschema:"300 como mucho, y 64 KB en total"`
	}
	savedOut struct {
		Saved []string `json:"saved" jsonschema:"los que tiene en pendientes, escritos como se han mandado; los archivados, no"`
	}
)

type operations struct{ svc *service }

// describe da el OpenAPI, sin base de datos ni nada en marcha.
func describe() ([]byte, error) {
	return newOps(&app.Env{Name: "leer", Title: "Leer después"}, &service{}).OpenAPI()
}

func newOps(env *app.Env, svc *service) *ops.Registry {
	r := ops.New(env, svc.now, nil)
	o := &operations{svc}
	ops.Add(r, ops.Op[newItemIn, newItemOut]{ID: "item.save", Title: "Guardar un enlace", Kind: ops.Command,
		Doc:     "Guarda un enlace para leerlo después. La página se descarga luego: no hay que esperar",
		Example: newItemIn{"https://medio.example/noticia", "Una noticia de ejemplo"}, Handle: o.save})
	ops.Add(r, ops.Op[savedIn, savedOut]{ID: "item.saved", Title: "Ver cuáles están guardados", Kind: ops.Query, Live: true,
		Doc: "Cuáles de esos enlaces están ya en sus pendientes", Example: savedIn{[]string{"https://medio.example/noticia"}}, Handle: o.saved})
	return r
}

// save, a diferencia de lo que manda otra app (saveLater), da de alta a quien nunca ha
// entrado: aquí ha entrado con su cuenta.
func (o *operations) save(ctx context.Context, c *ops.Call, in newItemIn) (newItemOut, error) {
	st := o.svc.store
	st.db = c.Tx
	if err := st.enter(ctx, c.Owner()); err != nil {
		return newItemOut{}, err
	}
	existed, err := o.svc.queue(ctx, st, c.Owner(), in.URL, in.Title, "app")
	if err != nil {
		return newItemOut{}, err
	}
	if existed {
		return newItemOut{"already"}, nil
	}
	c.After(func() { o.svc.retries.Soon(0) })
	return newItemOut{"saved"}, nil
}

func (o *operations) saved(ctx context.Context, c *ops.Call, in savedIn) (savedOut, error) {
	if len(in.URLs) > maxSavedURLs {
		return savedOut{}, ops.Invalid("urls", "Son demasiados enlaces: 300 como mucho.")
	}
	st := o.svc.store
	st.db = c.Tx
	list, err := o.svc.pending(ctx, st, c.Owner(), in.URLs)
	return savedOut{list}, err
}
