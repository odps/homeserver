package plantilla

import (
	"embed"
	"html/template"
	"net/http"
	"strconv"
	"time"

	"homeserver/platform/app"
	"homeserver/platform/fmtes"
	"homeserver/platform/httpx"
	"homeserver/platform/ui"
)

// Las páginas se hacen en el servidor y funcionan sin JavaScript. En las direcciones
// nunca va lo que escribe la persona.

//go:embed web
var webFS embed.FS

type web struct {
	*httpx.Site
	store *store
	ops   *operations
}

func addWeb(env *app.Env, s *store, o *operations) error {
	site, err := httpx.New(env, ui.App{
		Title:   "Plantilla",
		Accent:  ui.Accent{Light: "#5b4b8a", Dark: "#c3b6f0"},
		Foot:    "Tus apuntes, cifrados en tu servidor.",
		Web:     webFS,
		Funcs:   template.FuncMap{"plural": fmtes.Plural, "ago": func(t time.Time) string { return fmtes.Ago(t, s.now()) }},
		Flashes: map[string]string{"guardado": "Guardado.", "borrado": "Borrado."},
		JS:      true,
	})
	if err != nil {
		return err
	}
	w := &web{site, s, o}
	w.Get("/{$}", w.listPage)
	w.Post("/nuevo", w.create)
	w.Get("/apunte/{id}", w.itemPage)
	w.Post("/apunte/{id}", w.save)
	w.Delete("/apunte/{id}", w.remove)
	return nil
}

// listData es lo que recibe lista.html. Form es lo escrito, si no se ha podido guardar.
type listData struct {
	ui.Page
	Items []item
	Form  itemData
}

func (w *web) listPage(rw http.ResponseWriter, r *http.Request, who app.Identity) error {
	return w.renderList(rw, r, who, itemData{}, nil)
}

func (w *web) renderList(rw http.ResponseWriter, r *http.Request, who app.Identity, f itemData, bad error) error {
	items, err := w.store.list(r.Context(), who.User)
	if err != nil {
		return err
	}
	return w.Render(rw, r, "lista.html", &listData{ui.Page{Error: bad}, items, f})
}

func readItem(r *http.Request) itemData {
	return itemData{Title: r.PostForm.Get("titulo"), Note: r.PostForm.Get("nota")}
}

func (w *web) create(rw http.ResponseWriter, r *http.Request, who app.Identity) error {
	f := readItem(r)
	if _, err := w.ops.create.Do(r.Context(), who, createIn{Title: f.Title, Note: f.Note}); err != nil {
		return w.renderList(rw, r, who, f, err)
	}
	return httpx.Back(rw, r, "/", "guardado")
}

// itemPageData es lo que recibe apunte.html.
type itemPageData struct {
	ui.Page
	Item item
	Form itemData
}

func (w *web) itemPage(rw http.ResponseWriter, r *http.Request, who app.Identity) error {
	return w.renderItem(rw, r, who, nil, nil)
}

func (w *web) renderItem(rw http.ResponseWriter, r *http.Request, who app.Identity, f *itemData, bad error) error {
	it, err := w.store.get(r.Context(), who.User, httpx.ID(r))
	if err != nil {
		return err
	}
	if f == nil {
		f = &it.itemData
	}
	return w.Render(rw, r, "apunte.html", &itemPageData{ui.Page{Title: it.Title, Error: bad}, it, *f})
}

// save no es una operación, porque solo se cambia desde aquí. Aun así sale en «changes»: lo
// apunta la base, escriba quien escriba.
func (w *web) save(rw http.ResponseWriter, r *http.Request, who app.Identity) error {
	f, id := readItem(r), httpx.ID(r)
	if err := w.store.update(r.Context(), who.User, id, f); err != nil {
		return w.renderItem(rw, r, who, &f, err)
	}
	return httpx.Back(rw, r, "/apunte/"+strconv.FormatInt(id, 10), "guardado")
}

func (w *web) remove(rw http.ResponseWriter, r *http.Request, who app.Identity) error {
	it, err := w.store.get(r.Context(), who.User, httpx.ID(r))
	if err != nil {
		return err
	}
	if _, err := w.ops.delete.Do(r.Context(), who, deleteIn{ID: it.UID}); err != nil {
		return err
	}
	return httpx.Back(rw, r, "/", "borrado")
}
