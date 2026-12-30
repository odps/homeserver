package compra

import (
	"embed"
	"errors"
	"fmt"
	"html/template"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"homeserver/platform/app"
	"homeserver/platform/fmtes"
	"homeserver/platform/httpx"
	"homeserver/platform/ui"
)

// Páginas servidas desde el servidor con formularios POST: la lista, editar
// una cosa y el orden de las secciones. La única con JavaScript es la lista
// (lista.js, para tachar sin recargar y sin cobertura), y funciona igual sin
// él.

//go:embed web
var webFS embed.FS

const maxForm = 16 << 10

// pageData es lo que reciben las plantillas. Cada página usa su parte.
type pageData struct {
	ui.Page

	// Lista
	Sections     []sectionView
	Total        int // cosas en la lista
	Done         int // tachadas
	Left         int // por comprar
	Text         string
	Running      []suggView // se te estará acabando
	Usual        []suggView // lo de siempre
	ConfirmClear bool

	// Editar una cosa
	Item    *itemForm
	Options []sectionOpt

	// Orden de las secciones
	Order []sectionOpt
}

type sectionView struct {
	Key, Label string
	Items      []itemView
	Left       int // sin tachar
}

type itemView struct {
	ID              int64
	Name, Qty, Note string
	Done            bool
	By              string // «Talia» si la añadió el asistente; en la fase 2, la receta
}

type suggView struct {
	Name, Meta string
}

// sugg es una sugerencia con lo que necesita su formulario.
type sugg struct {
	Base string
	suggView
}

type itemForm struct {
	ID                        int64
	Name, Qty, Note, Section  string
	Added, Source, SectionTxt string
	Done                      bool
}

type sectionOpt struct {
	Key, Label  string
	Selected    bool
	N           int
	First, Last bool
}

type web struct {
	*httpx.Site
	svc *service
}

func newWeb(env *app.Env, svc *service) (*web, error) {
	site, err := httpx.New(env, ui.App{
		Title:  "Compra",
		Accent: ui.Accent{Light: "#2f6b45", Dark: "#7fd39c"},
		Tabs: []ui.Tab{
			{Key: "lista", Label: "Lista", Path: "/", Icon: `<path d="M4 7h2.2l2 9.5h9.6L20 9.5H7.2"/><circle cx="9.5" cy="19.5" r="1.2"/><circle cx="16.5" cy="19.5" r="1.2"/>`},
			{Key: "secciones", Label: "Secciones", Path: "/secciones", Icon: `<path d="M9 6.5h11M9 12h11M9 17.5h11"/><path d="M4 8.5l1.5-2 1.5 2M4 15.5l1.5 2 1.5-2"/>`},
		},
		Foot: "Tu lista, cifrada en tu servidor.",
		Web:  webFS,
		Flashes: map[string]string{
			"guardado": "Guardado.", "borrada": "Quitado de la lista.", "vaciada": "Lista vaciada.",
			"orden": "Orden guardado.", "nada-tachado": "No hay nada tachado todavía.",
		},
		Funcs: template.FuncMap{"sug": func(d *pageData, s suggView) sugg { return sugg{d.Base, s} }},
	})
	if err != nil {
		return nil, err
	}
	w := &web{site, svc}
	w.HandleFunc("GET /{$}", w.User(w.listPage))
	w.HandleFunc("POST /anadir", w.User(w.addPost))
	w.HandleFunc("POST /marcar", w.User(w.markPost))
	w.HandleFunc("GET /cosa/{id}", w.User(w.itemPage))
	w.HandleFunc("POST /cosa/{id}", w.User(w.itemPost))
	w.HandleFunc("POST /cosa/{id}/borrar", w.User(w.itemDelete))
	w.HandleFunc("POST /terminar", w.User(w.finishPost))
	w.HandleFunc("POST /vaciar", w.User(w.clearPost))
	w.HandleFunc("GET /secciones", w.User(w.sectionsPage))
	w.HandleFunc("POST /secciones", w.User(w.sectionsPost))
	w.HandleFunc("POST /api/marcar", w.User(w.apiMark))
	return w, nil
}

func (w *web) now() time.Time { return w.svc.now().In(madrid) }

func (w *web) render(rw http.ResponseWriter, r *http.Request, name string, d pageData) {
	if err := w.Render(rw, r, name, &d); err != nil {
		w.Fail(rw, r, name, err)
	}
}

func pathID(r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	return id, err == nil && id > 0
}

// ---- Avisos ----

var errorsText = map[string]app.Bad{
	"vacio": "No he entendido nada que añadir.",
	"llena": "La lista está llena: termina o vacía lo que sobra.",
}

// flash es el aviso tras volver a la lista, si lleva cuentas (los demás los pone
// httpx). Solo se cuentan las cosas: los nombres no van en la URL.
func flash(r *http.Request) string {
	q := r.URL.Query()
	n := func(k string) int { v, _ := strconv.Atoi(q.Get(k)); return max(0, min(v, maxParts)) }
	switch q.Get("ok") {
	case "anadido":
		var parts []string
		if a := n("n"); a > 0 {
			parts = append(parts, "Añadido: "+fmtes.Plural(a, "cosa", "cosas")+".")
		}
		if j := n("j"); j > 0 {
			parts = append(parts, fmtes.Plural(j, "ya estaba", "ya estaban")+" y se ha juntado la cantidad.")
		}
		if d := n("d"); d > 0 {
			parts = append(parts, fmtes.Plural(d, "ya estaba", "ya estaban")+" en la lista.")
		}
		return strings.Join(parts, " ")
	case "terminado":
		return "Hecho: " + fmtes.Plural(n("n"), "cosa pasa", "cosas pasan") + " al historial."
	}
	return ""
}

// back vuelve a una página de la app (la pasarela pone el prefijo).
func back(rw http.ResponseWriter, r *http.Request, to string) {
	http.Redirect(rw, r, to, http.StatusSeeOther)
}

// ---- La lista ----

func (w *web) listPage(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	ctx := r.Context()
	list, err := w.svc.store.items(ctx, who.User)
	if err != nil {
		w.Fail(rw, r, "lista", err)
		return
	}
	order, err := w.svc.store.order(ctx, who.User)
	if err != nil {
		w.Fail(rw, r, "lista", err)
		return
	}
	running, usual, err := w.svc.suggestions(ctx, who.User, list)
	if err != nil {
		w.Fail(rw, r, "sugerencias", err)
		return
	}
	d := pageData{Page: ui.Page{Tab: "lista", Script: "lista.js", Flash: flash(r), Error: errorsText[r.URL.Query().Get("error")]},
		ConfirmClear: r.URL.Query().Get("vaciar") == "1"}
	if errorsText[r.URL.Query().Get("error")] != "" {
		d.Field = "texto"
	}
	d.Sections, d.Total, d.Done = groupItems(list, order)
	d.Left = d.Total - d.Done
	d.Running, d.Usual = suggViews(running, usual)
	w.render(rw, r, "lista.html", d)
}

// groupItems reparte la lista por secciones, en el orden de la persona; en
// cada una, lo tachado al final.
func groupItems(list []item, order []string) ([]sectionView, int, int) {
	by := map[string]*sectionView{}
	done := 0
	for _, it := range list {
		sv := by[it.Section]
		if sv == nil {
			sv = &sectionView{Key: it.Section, Label: sectionLabel(it.Section)}
			by[it.Section] = sv
		}
		sv.Items = append(sv.Items, itemView{ID: it.ID, Name: it.Name, Qty: it.Qty, Note: it.Note, Done: it.Done, By: it.by()})
		if it.Done {
			done++
		} else {
			sv.Left++
		}
	}
	var out []sectionView
	for _, k := range order {
		sv := by[k]
		if sv == nil {
			continue
		}
		var open, closed []itemView
		for _, v := range sv.Items {
			if v.Done {
				closed = append(closed, v)
			} else {
				open = append(open, v)
			}
		}
		sv.Items = append(open, closed...)
		out = append(out, *sv)
	}
	return out, len(list), done
}

func suggViews(running, usual []suggestion) ([]suggView, []suggView) {
	var r, u []suggView
	for _, s := range running {
		every := int(math.Round(s.AvgDays))
		r = append(r, suggView{Name: s.Name, Meta: "Cada " + fmtes.Plural(every, "día", "días") + ", y hace " + strconv.Itoa(s.Since)})
	}
	for _, s := range usual {
		u = append(u, suggView{Name: s.Name, Meta: fmtes.Plural(s.Times, "vez", "veces")})
	}
	return r, u
}

func (w *web) addPost(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	if !httpx.Form(rw, r, maxForm) {
		return
	}
	var res []addResult
	var err error
	if name := r.PostForm.Get("nombre"); name != "" {
		res, err = w.svc.addName(r.Context(), who.User, name, sourceWeb)
	} else {
		res, err = w.svc.addText(r.Context(), who.User, r.PostForm.Get("texto"), sourceWeb)
	}
	switch {
	case errors.Is(err, errNothing):
		back(rw, r, "/?error=vacio")
		return
	case errors.Is(err, errFull):
		back(rw, r, "/?error=llena")
		return
	case err != nil:
		w.Fail(rw, r, "añadir", err)
		return
	}
	count := map[string]int{}
	for _, x := range res {
		count[x.Result]++
	}
	to := fmt.Sprintf("/?ok=anadido&n=%d&j=%d&d=%d", count[addNew], count[addMerged], count[addDup])
	if r.PostForm.Get("nombre") != "" {
		to += "#sugerencias" // suelen tocarse varias seguidas
	}
	back(rw, r, to)
}

// markPost tacha o destacha sin JavaScript. hecho dice el estado final, así
// que repetirlo no cambia nada.
func (w *web) markPost(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	if !httpx.Form(rw, r, maxForm) {
		return
	}
	id, err := strconv.ParseInt(r.PostForm.Get("id"), 10, 64)
	if err != nil || id <= 0 {
		http.Error(rw, "Petición no válida.", http.StatusBadRequest)
		return
	}
	err = w.svc.store.setDone(r.Context(), who.User, id, r.PostForm.Get("hecho") == "1")
	switch {
	case errors.Is(err, app.ErrNotFound):
		w.NotFound(rw, r)
	case err != nil:
		w.Fail(rw, r, "tachar", err)
	default:
		back(rw, r, "/#i-"+strconv.FormatInt(id, 10))
	}
}

func (w *web) finishPost(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	n, err := w.svc.store.finish(r.Context(), who.User, w.now())
	if err != nil {
		w.Fail(rw, r, "terminar", err)
		return
	}
	if n == 0 {
		back(rw, r, "/?ok=nada-tachado")
		return
	}
	back(rw, r, "/?ok=terminado&n="+strconv.Itoa(n))
}

// clearPost vacía la lista; sin «confirmar» primero lo pregunta.
func (w *web) clearPost(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	if !httpx.Form(rw, r, maxForm) {
		return
	}
	if r.PostForm.Get("confirmar") != "1" {
		back(rw, r, "/?vaciar=1#vaciar")
		return
	}
	if _, err := w.svc.store.clear(r.Context(), who.User); err != nil {
		w.Fail(rw, r, "vaciar", err)
		return
	}
	back(rw, r, "/?ok=vaciada")
}

// ---- Editar una cosa ----

func (w *web) sectionOptions(sel string) []sectionOpt {
	out := make([]sectionOpt, len(sections))
	for i, s := range sections {
		out[i] = sectionOpt{Key: s.Key, Label: s.Label, Selected: s.Key == sel}
	}
	return out
}

func (w *web) itemPage(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	id, ok := pathID(r)
	if !ok {
		w.NotFound(rw, r)
		return
	}
	it, err := w.svc.store.item(r.Context(), who.User, id)
	if errors.Is(err, app.ErrNotFound) {
		w.NotFound(rw, r)
		return
	} else if err != nil {
		w.Fail(rw, r, "cosa", err)
		return
	}
	w.renderItem(rw, r, w.itemFormOf(it), "")
}

func (w *web) itemFormOf(it item) *itemForm {
	f := &itemForm{ID: it.ID, Name: it.Name, Qty: it.Qty, Note: it.Note, Section: it.Section, Done: it.Done}
	if !it.Added.IsZero() {
		f.Added = fmtes.LongDate(fmtes.Day(it.Added), fmtes.Day(w.now()))
	}
	switch it.Source {
	case sourceAssistant:
		f.Source = "Talia"
	case sourceRecipe:
		f.Source = "la receta"
		if it.Recipe != "" {
			f.Source += " «" + it.Recipe + "»"
		}
	}
	return f
}

func (w *web) renderItem(rw http.ResponseWriter, r *http.Request, f *itemForm, msg string) {
	f.SectionTxt = sectionLabel(f.Section)
	d := pageData{Page: ui.Page{Tab: "lista", Title: "Editar", Error: app.Bad(msg)}, Item: f, Options: w.sectionOptions(f.Section)}
	if msg != "" {
		d.Field = "nombre"
	}
	w.render(rw, r, "cosa.html", d)
}

func (w *web) itemPost(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	id, ok := pathID(r)
	if !ok {
		w.NotFound(rw, r)
		return
	}
	if !httpx.Form(rw, r, maxForm) {
		return
	}
	f := r.PostForm
	in, err := cleanItem(f.Get("nombre"), f.Get("cantidad"), f.Get("nota"), f.Get("seccion"))
	if errors.Is(err, errSection) {
		http.Error(rw, string(errSection), http.StatusBadRequest)
		return
	} else if err != nil {
		w.renderItem(rw, r, &itemForm{ID: id, Name: in.Name, Qty: in.Qty, Note: in.Note, Section: in.Section}, err.Error())
		return
	}
	err = w.svc.store.update(r.Context(), who.User, id, in.Name, in.Qty, in.Note, in.Section, w.now())
	switch {
	case errors.Is(err, app.ErrNotFound):
		w.NotFound(rw, r)
	case err != nil:
		w.Fail(rw, r, "editar", err)
	default:
		back(rw, r, "/?ok=guardado#i-"+strconv.FormatInt(id, 10))
	}
}

func (w *web) itemDelete(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	id, ok := pathID(r)
	if !ok {
		w.NotFound(rw, r)
		return
	}
	if !httpx.Form(rw, r, maxForm) {
		return
	}
	if r.PostForm.Get("confirmar") != "1" { // sin confirmar, primero lo pregunta
		back(rw, r, "/cosa/"+strconv.FormatInt(id, 10)+"?borrar=1#borrar")
		return
	}
	err := w.svc.store.remove(r.Context(), who.User, id)
	switch {
	case errors.Is(err, app.ErrNotFound):
		w.NotFound(rw, r)
	case err != nil:
		w.Fail(rw, r, "borrar", err)
	default:
		back(rw, r, "/?ok=borrada")
	}
}

// ---- Orden de las secciones ----

func orderOptions(order []string) []sectionOpt {
	out := make([]sectionOpt, len(order))
	for i, k := range order {
		out[i] = sectionOpt{Key: k, Label: sectionLabel(k), N: i + 1, First: i == 0, Last: i == len(order)-1}
	}
	return out
}

func (w *web) sectionsPage(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	order, err := w.svc.store.order(r.Context(), who.User)
	if err != nil {
		w.Fail(rw, r, "secciones", err)
		return
	}
	w.render(rw, r, "secciones.html", pageData{Page: ui.Page{Tab: "secciones", Title: "Secciones"}, Order: orderOptions(order)})
}

func (w *web) sectionsPost(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	if !httpx.Form(rw, r, maxForm) {
		return
	}
	order, err := w.svc.store.order(r.Context(), who.User)
	if err != nil {
		w.Fail(rw, r, "secciones", err)
		return
	}
	f := r.PostForm
	key := ""
	switch {
	case f.Get("restablecer") != "":
		order = defaultOrder()
	case validSection(f.Get("subir")):
		key = f.Get("subir")
		order = move(order, key, -1)
	case validSection(f.Get("bajar")):
		key = f.Get("bajar")
		order = move(order, key, 1)
	default:
		http.Error(rw, "Petición no válida.", http.StatusBadRequest)
		return
	}
	if err := w.svc.store.setOrder(r.Context(), who.User, order); err != nil {
		w.Fail(rw, r, "secciones", err)
		return
	}
	to := "/secciones?ok=orden"
	if key != "" {
		to += "#sec-" + key
	}
	back(rw, r, to)
}

// move sube (-1) o baja (+1) una sección un puesto.
func move(order []string, key string, delta int) []string {
	out := append([]string(nil), order...)
	for i, k := range out {
		if k != key {
			continue
		}
		j := i + delta
		if j >= 0 && j < len(out) {
			out[i], out[j] = out[j], out[i]
		}
		break
	}
	return out
}
