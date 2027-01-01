package leer

import (
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"homeserver/platform/app"
	"homeserver/platform/fmtes"
	"homeserver/platform/httpx"
	"homeserver/platform/juntas"
	"homeserver/platform/ui"
)

// Páginas servidas desde el servidor con formularios POST y sin JavaScript:
// pendientes (con el formulario para guardar), favoritos, archivados, el lector
// y los ajustes. Las búsquedas y los filtros por etiqueta también van por
// POST: lo que busca la persona no queda en ninguna URL. El texto de los
// artículos son bloques de texto plano que las plantillas escapan: nunca se
// sirve HTML descargado, ni se cargan imágenes de fuera.

//go:embed web
var webFS embed.FS

const maxForm = 16 << 10

// pageData es lo que reciben las plantillas. Cada página usa su parte.
type pageData struct {
	ui.Page
	Size string // tamaño de letra del lector: s, m, l, xl

	// Listas
	List     string
	Heading  string
	Lead     string
	Rows     []row
	Total    int
	Counts   counts
	Tags     []tagChip
	Query    string
	Tag      string
	Searched bool
	FormURL  string
	FormTags string
	Reading  string // lo que se tarda en leer lo que queda: «1 h 5 min»; vacío, si no se sabe
	Max      int    // solo los que se leen en estos minutos; 0, todos

	// Lector
	Art   *artView
	Sizes []option

	// Ajustes
	Prefs prefs
}

type option struct {
	Key, Label string
	Selected   bool
}

// Spans son los ratos por los que se puede filtrar, en minutos.
func (pageData) Spans() []int { return []int{5, 15} }

type tagChip struct {
	Name string
	N    int
	On   bool
}

type row struct {
	ID                       int64
	Title, Site, Saved       string
	Excerpt                  string
	Minutes                  int
	Tags                     []string
	Read, Favorite, Archived bool
	Failed, Queued           bool
}

type artView struct {
	ID                       int64
	Title, Site, Author      string
	Date, Saved, URL         string
	Minutes                  int
	Tags                     []string
	TagsText                 string
	Read, Favorite, Archived bool
	Failed, Queued           bool
	Err                      string
	Blocks                   []block
	Truncated                bool
	Back, BackLabel          string
	Lang                     string // idioma del texto (para partir palabras)
}

type web struct {
	*httpx.Site
	svc *service
}

func newWeb(env *app.Env, svc *service) (*web, error) {
	site, err := httpx.New(env, ui.App{
		Title:  "Guardados",
		Accent: juntas.Noticias.Accent, Host: &juntas.Noticias,
		Tabs: []ui.Tab{
			{Key: "pendientes", Label: "Pendientes", Path: "/", Icon: `<path d="M6.5 4.5h11v15.5L12 16l-5.5 4z"/>`},
			{Key: "favoritos", Label: "Favoritos", Path: "/favoritos", Icon: `<path d="M12 4.5l2.3 4.8 5.2.7-3.8 3.6.9 5.2L12 16.3l-4.6 2.5.9-5.2-3.8-3.6 5.2-.7z"/>`},
			{Key: "archivo", Label: "Archivados", Path: "/archivo", Icon: `<path d="M4 5.5h16v4H4z"/><path d="M5.5 9.5v9h13v-9"/><path d="M10 13h4"/>`},
			{Key: "ajustes", Label: "Ajustes de lectura", Path: "/ajustes", Icon: `<path d="M4 7h9"/><path d="M17 7h3"/><circle cx="15" cy="7" r="2"/><path d="M4 17h3"/><path d="M11 17h9"/><circle cx="9" cy="17" r="2"/>`},
		},
		Foot: "Tus lecturas, cifradas en tu servidor. Solo se guarda el texto: sin anuncios, sin rastreadores.",
		Web:  webFS,
		Funcs: template.FuncMap{
			"join": strings.Join,
		},
		Flashes: map[string]string{
			"guardado":    "Guardado.",
			"ya-estaba":   "Ya lo tenías guardado: está arriba del todo en pendientes si lo habías archivado.",
			"sin-texto":   "Guardado, pero no se ha podido leer la página: lo tienes con su enlace y puedes reintentarlo.",
			"leido":       "Marcado como leído.",
			"no-leido":    "Marcado como no leído.",
			"favorito":    "En favoritos.",
			"no-favorito": "Quitado de favoritos.",
			"archivado":   "Archivado.",
			"devuelto":    "Ha vuelto a pendientes.",
			"etiquetas":   "Etiquetas guardadas.",
			"reintentado": "Descargado de nuevo.",
			"sigue-mal":   "Sigue sin poder leerse.",
			"borrado":     "Borrado.",
			"ajustes":     "Ajustes guardados.",
		},
	})
	if err != nil {
		return nil, err
	}
	w := &web{site, svc}
	w.HandleFunc("GET /{$}", w.User(w.listPage(listPending)))
	w.HandleFunc("GET /favoritos", w.User(w.listPage(listFavorite)))
	w.HandleFunc("GET /archivo", w.User(w.listPage(listArchive)))
	w.HandleFunc("POST /buscar", w.User(w.searchPost))
	w.HandleFunc("POST /guardar", w.User(w.savePost))
	w.HandleFunc("GET /articulo/{id}", w.User(w.articlePage))
	w.HandleFunc("POST /articulo/{id}/marcar", w.User(w.markPost))
	w.HandleFunc("POST /articulo/{id}/etiquetas", w.User(w.tagsPost))
	w.HandleFunc("POST /articulo/{id}/reintentar", w.User(w.retryPost))
	w.HandleFunc("POST /articulo/{id}/borrar", w.User(w.deletePost))
	w.HandleFunc("GET /ajustes", w.User(w.prefsPage))
	w.HandleFunc("POST /ajustes", w.User(w.prefsPost))
	w.HandleFunc("POST /tamano", w.User(w.sizePost))
	w.HandleFunc("POST /api/avisos", w.User(w.notices))
	w.HandleFunc("POST /interno/hoy", w.internalToday)
	w.HandleFunc("POST /interno/guardar", w.internalSave)
	w.HandleFunc("POST /interno/guardados", w.internalSaved)
	return w, nil
}

func (w *web) render(rw http.ResponseWriter, r *http.Request, name string, d pageData) {
	if d.Size == "" {
		d.Size = "m"
	}
	d.Class = "size-" + d.Size
	if d.Title == "" && slices.Contains(httpx.Juntas(r), juntas.Noticias.App) {
		d.Title = "Guardados" // la portada: dentro de otra, el nombre de la app es el de esa
	}
	if d.Art != nil { // al leer, sin pestañas
		d.Class, d.Tabs = d.Class+" leyendo", []ui.Tab{}
	}
	if err := w.Render(rw, r, name, &d); err != nil {
		w.Fail(rw, r, name, err)
	}
}

func badRequest(rw http.ResponseWriter) {
	http.Error(rw, "Petición no válida.", http.StatusBadRequest)
}

func pathID(r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	return id, err == nil && id > 0
}

// back vuelve a una página de la app (la pasarela pone el prefijo).
func back(rw http.ResponseWriter, r *http.Request, to string) {
	http.Redirect(rw, r, to, http.StatusSeeOther)
}

// backTo es adónde se vuelve tras un botón: solo páginas de la app, a la misma fila y con el
// filtro de tiempo que hubiera.
func backTo(volver, max string, id int64) string {
	row := "#a" + strconv.FormatInt(id, 10)
	switch volver {
	case "favoritos":
		return "/favoritos" + row
	case "archivo":
		return "/archivo" + row
	case "articulo":
		return "/articulo/" + strconv.FormatInt(id, 10) + "#hacer"
	}
	if n := span(max); n > 0 {
		return "/?hasta=" + strconv.Itoa(n) + row
	}
	return "/" + row
}

// span son los minutos de un filtro; 0 si no es ninguno de los que hay.
func span(v string) int {
	if n, _ := strconv.Atoi(v); slices.Contains(pageData{}.Spans(), n) {
		return n
	}
	return 0
}

// readingTime es «1 h 5 min», como en la app del móvil.
func readingTime(minutes int) string {
	h, m := minutes/60, minutes%60
	switch {
	case h == 0:
		return fmt.Sprintf("%d min", m)
	case m == 0:
		return fmt.Sprintf("%d h", h)
	}
	return fmt.Sprintf("%d h %d min", h, m)
}

// ---- Fechas ----

// savedES dice cuándo se guardó: hoy, ayer o la fecha.
func savedES(t, now time.Time) string {
	d, today := fmtes.Day(t), fmtes.Day(now)
	if n := fmtes.DaysBetween(today, d); n == 0 || n == -1 {
		return fmtes.InDays(n)
	}
	return fmtes.ShortDate(d, today)
}

// publishedES lleva siempre el año.
func publishedES(iso string) string {
	d, err := fmtes.ParseDay(iso)
	if err != nil {
		return ""
	}
	return fmtes.ShortDate(d, time.Time{})
}

// ---- Listas ----

func (w *web) rowOf(a article, now time.Time) row {
	return row{ID: a.ID, Title: a.title(), Site: a.site(), Saved: savedES(a.Created, now), Excerpt: oneLine(a.Excerpt, 180),
		Minutes: a.Minutes, Tags: a.Tags, Read: a.Read, Favorite: a.Favorite, Archived: a.Archived,
		Failed: a.State == stateError, Queued: a.State == stateQueued}
}

var headings = map[string]string{listPending: "Pendientes", listFavorite: "Favoritos", listArchive: "Archivados", listAll: "Resultados"}

const listLimit = 300

// listData prepara una lista (con búsqueda o etiqueta, si las hay).
func (w *web) listData(r *http.Request, who app.Identity, list, query, tag string) (pageData, error) {
	ctx := r.Context()
	if !validList(list) {
		list = listPending
	}
	tab := list
	if list == listAll {
		tab = ""
	}
	d := pageData{Page: ui.Page{Tab: tab}, List: list, Heading: headings[list], Query: query, Tag: tag,
		Searched: query != "" || tag != ""}
	if list != listPending {
		d.Title = d.Heading
	}
	var err error
	if d.Counts, err = w.svc.store.counts(ctx, who.User); err != nil {
		return d, err
	}
	arts, total, err := w.svc.store.list(ctx, who.User, filter{List: list, Query: query, Tag: tag, Limit: listLimit})
	if err != nil {
		return d, err
	}
	now := w.svc.clock()
	left := 0
	for _, a := range arts {
		if !a.Read && !a.Archived {
			left += a.Minutes
		}
		d.Rows = append(d.Rows, w.rowOf(a, now))
	}
	d.Total = total
	if left > 0 {
		if d.Reading = readingTime(left); total > len(arts) {
			d.Reading = "Más de " + d.Reading
		}
	}
	tags, err := w.svc.allTags(ctx, who.User)
	if err != nil {
		return d, err
	}
	for _, t := range tags {
		d.Tags = append(d.Tags, tagChip{Name: t.Name, N: t.N, On: tag != "" && strings.EqualFold(t.Name, tag)})
	}
	switch {
	case d.Searched:
		d.Lead = fmtes.Plural(total, "artículo encontrado", "artículos encontrados")
	case list == listPending:
		d.Lead = fmtes.Plural(d.Counts.Unread, "por leer", "por leer")
		if d.Counts.Unread == 0 && d.Counts.Pending > 0 {
			d.Lead = "Todo leído."
		}
	default:
		d.Lead = fmtes.Plural(total, "artículo", "artículos")
	}
	return d, nil
}

func (w *web) listPage(list string) func(http.ResponseWriter, *http.Request, app.Identity) {
	return func(rw http.ResponseWriter, r *http.Request, who app.Identity) {
		d, err := w.listData(r, who, list, "", "")
		if err == nil {
			err = w.svc.store.enter(r.Context(), who.User)
		}
		if d.Max = span(r.URL.Query().Get("hasta")); d.Max > 0 && list == listPending {
			d.Rows = slices.DeleteFunc(d.Rows, func(x row) bool { return x.Minutes == 0 || x.Minutes > d.Max })
		}
		if err != nil {
			w.Fail(rw, r, "lista", err)
			return
		}
		w.render(rw, r, "lista.html", d)
	}
}

// searchPost busca por palabras o filtra por una etiqueta dentro de una
// lista.
func (w *web) searchPost(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	if !httpx.Form(rw, r, maxForm) {
		return
	}
	q := oneLine(r.PostForm.Get("q"), 200)
	tag := oneLine(r.PostForm.Get("etiqueta"), maxTagLen)
	from := r.PostForm.Get("lista")
	if !validList(from) || from == listAll {
		from = listPending
	}
	// Se busca en todo (pendientes, favoritos y archivo).
	list := from
	if q != "" || tag != "" {
		list = listAll
	}
	d, err := w.listData(r, who, list, q, tag)
	if err != nil {
		w.Fail(rw, r, "buscar", err)
		return
	}
	d.Tab = from
	w.render(rw, r, "lista.html", d)
}

func (w *web) savePost(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	if !httpx.Form(rw, r, maxForm) {
		return
	}
	raw, tags := r.PostForm.Get("url"), r.PostForm.Get("etiquetas")
	a, existed, err := w.svc.save(r.Context(), who.User, raw, []string{tags}, "web")
	switch {
	case app.IsBad(err):
		d, lerr := w.listData(r, who, listPending, "", "")
		if lerr != nil {
			w.Fail(rw, r, "guardar", lerr)
			return
		}
		d.Error, d.Status, d.Field = err, http.StatusUnprocessableEntity, "url"
		if _, terr := cleanTags([]string{tags}); terr != nil && errors.Is(err, terr) {
			d.Field = "etiquetas"
		}
		d.FormURL, d.FormTags = oneLine(raw, maxURL), oneLine(tags, 400)
		w.render(rw, r, "lista.html", d)
	case err != nil:
		w.Fail(rw, r, "guardar", err)
	case existed:
		back(rw, r, "/?ok=ya-estaba")
	case a.State != stateOK:
		back(rw, r, "/?ok=sin-texto")
	default:
		back(rw, r, "/?ok=guardado")
	}
}

// ---- Lector ----

func (w *web) artViewOf(a article, blocks []block) *artView {
	v := &artView{ID: a.ID, Title: a.title(), Site: a.site(), Author: a.Author, Date: publishedES(a.Published),
		Saved: savedES(a.Created, w.svc.clock()), URL: a.original(), Minutes: a.Minutes, Tags: a.Tags, TagsText: strings.Join(a.Tags, ", "),
		Read: a.Read, Favorite: a.Favorite, Archived: a.Archived, Failed: a.State == stateError, Queued: a.State == stateQueued,
		Err: a.Err, Blocks: blocks, Truncated: a.Truncated, Back: "/", BackLabel: "Guardados", Lang: langTag(a.Lang)}
	if a.Archived {
		v.Back, v.BackLabel = "/archivo", "Archivados"
	}
	return v
}

var reLang = regexp.MustCompile(`^[a-zA-Z]{2,3}(-[a-zA-Z0-9]{2,8})?$`)

// langTag es el idioma que dice la página, si tiene forma de serlo; si no,
// español.
func langTag(l string) string {
	if reLang.MatchString(l) {
		return l
	}
	return "es"
}

func sizeOptions(sel string) []option {
	var out []option
	for _, s := range sizes {
		out = append(out, option{Key: s.Key, Label: s.Label, Selected: s.Key == sel})
	}
	return out
}

func (w *web) renderArticle(rw http.ResponseWriter, r *http.Request, who app.Identity, id int64, problem error, tagsText *string) {
	ctx := r.Context()
	a, err := w.svc.store.get(ctx, who.User, id)
	if errors.Is(err, errNotFound) {
		w.NotFound(rw, r)
		return
	}
	if err != nil {
		w.Fail(rw, r, "articulo", err)
		return
	}
	blocks, err := w.svc.store.body(ctx, who.User, id)
	if err != nil {
		w.Fail(rw, r, "articulo", err)
		return
	}
	p, err := w.svc.store.prefs(ctx, who.User)
	if err != nil {
		w.Fail(rw, r, "articulo", err)
		return
	}
	v := w.artViewOf(a, blocks)
	if tagsText != nil {
		v.TagsText = *tagsText
	}
	tab := listPending
	if a.Archived {
		tab = listArchive
	}
	d := pageData{Page: ui.Page{Tab: tab, Title: v.Title, Error: problem}, Art: v, Size: p.Size, Sizes: sizeOptions(p.Size)}
	if problem != nil {
		d.Status, d.Field = http.StatusUnprocessableEntity, "etiquetas"
	}
	w.render(rw, r, "articulo.html", d)
}

func (w *web) articlePage(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	id, ok := pathID(r)
	if !ok {
		w.NotFound(rw, r)
		return
	}
	w.renderArticle(rw, r, who, id, nil, nil)
}

func (w *web) markPost(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	id, ok := pathID(r)
	if !ok || !httpx.Form(rw, r, maxForm) {
		if !ok {
			w.NotFound(rw, r)
		}
		return
	}
	on := r.PostForm.Get("valor") == "1"
	var f flags
	var flash string
	switch r.PostForm.Get("campo") {
	case "leido":
		f.Read, flash = &on, map[bool]string{true: "leido", false: "no-leido"}[on]
	case "favorito":
		f.Favorite, flash = &on, map[bool]string{true: "favorito", false: "no-favorito"}[on]
	case "archivado":
		f.Archived, flash = &on, map[bool]string{true: "archivado", false: "devuelto"}[on]
	default:
		badRequest(rw)
		return
	}
	_, err := w.svc.mark(r.Context(), who.User, id, f)
	switch {
	case errors.Is(err, errNotFound):
		w.NotFound(rw, r)
	case err != nil:
		w.Fail(rw, r, "marcar", err)
	case r.PostForm.Get("q") != "" || r.PostForm.Get("etiqueta") != "":
		w.searchPost(rw, r, who) // lo buscado no va en la URL: se busca otra vez
	default:
		httpx.Back(rw, r, backTo(r.PostForm.Get("volver"), r.PostForm.Get("hasta"), id), flash)
	}
}

func (w *web) tagsPost(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	id, ok := pathID(r)
	if !ok || !httpx.Form(rw, r, maxForm) {
		if !ok {
			w.NotFound(rw, r)
		}
		return
	}
	raw := r.PostForm.Get("etiquetas")
	_, err := w.svc.setTags(r.Context(), who.User, id, []string{raw})
	switch {
	case errors.Is(err, errNotFound):
		w.NotFound(rw, r)
	case app.IsBad(err):
		text := oneLine(raw, 400)
		w.renderArticle(rw, r, who, id, err, &text)
	case err != nil:
		w.Fail(rw, r, "etiquetas", err)
	default:
		back(rw, r, "/articulo/"+strconv.FormatInt(id, 10)+"?ok=etiquetas")
	}
}

func (w *web) retryPost(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	id, ok := pathID(r)
	if !ok {
		w.NotFound(rw, r)
		return
	}
	a, err := w.svc.retry(r.Context(), who.User, id)
	switch {
	case errors.Is(err, errNotFound):
		w.NotFound(rw, r)
	case err != nil:
		w.Fail(rw, r, "reintentar", err)
	case a.State == stateOK:
		back(rw, r, "/articulo/"+strconv.FormatInt(id, 10)+"?ok=reintentado")
	default:
		back(rw, r, "/articulo/"+strconv.FormatInt(id, 10)+"?ok=sigue-mal")
	}
}

func (w *web) deletePost(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	id, ok := pathID(r)
	if !ok || !httpx.Form(rw, r, maxForm) {
		if !ok {
			w.NotFound(rw, r)
		}
		return
	}
	if r.PostForm.Get("confirmar") != "1" {
		back(rw, r, "/articulo/"+strconv.FormatInt(id, 10)+"?borrar=1#borrar")
		return
	}
	a, err := w.svc.store.get(r.Context(), who.User, id)
	if err == nil {
		err = w.svc.delete(r.Context(), who.User, id)
	}
	switch {
	case errors.Is(err, errNotFound):
		w.NotFound(rw, r)
	case err != nil:
		w.Fail(rw, r, "borrar", err)
	case a.Archived:
		back(rw, r, "/archivo?ok=borrado")
	default:
		back(rw, r, "/?ok=borrado")
	}
}

// ---- Ajustes ----

func (w *web) prefsPage(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	p, err := w.svc.store.prefs(r.Context(), who.User)
	if err != nil {
		w.Fail(rw, r, "ajustes", err)
		return
	}
	w.render(rw, r, "ajustes.html", pageData{Page: ui.Page{Tab: "ajustes", Title: "Ajustes de lectura"}, Prefs: p, Size: p.Size, Sizes: sizeOptions(p.Size)})
}

func (w *web) prefsPost(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	if !httpx.Form(rw, r, maxForm) {
		return
	}
	p := prefs{Size: r.PostForm.Get("tamano"), Summary: r.PostForm.Get("resumen") == "1", Weekly: r.PostForm.Get("semanal") == "1"}
	if !validSize(p.Size) {
		badRequest(rw)
		return
	}
	if err := w.svc.setPrefs(r.Context(), who.User, p); err != nil {
		w.Fail(rw, r, "ajustes", err)
		return
	}
	back(rw, r, "/ajustes?ok=ajustes")
}

// sizePost cambia solo el tamaño de letra, desde el propio lector.
func (w *web) sizePost(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	if !httpx.Form(rw, r, maxForm) {
		return
	}
	size := r.PostForm.Get("tamano")
	if !validSize(size) {
		badRequest(rw)
		return
	}
	p, err := w.svc.store.prefs(r.Context(), who.User)
	if err == nil {
		p.Size = size
		err = w.svc.setPrefs(r.Context(), who.User, p)
	}
	if err != nil {
		w.Fail(rw, r, "tamano", err)
		return
	}
	if id, err := strconv.ParseInt(r.PostForm.Get("id"), 10, 64); err == nil && id > 0 {
		back(rw, r, "/articulo/"+strconv.FormatInt(id, 10))
		return
	}
	back(rw, r, "/ajustes")
}

// ---- Para la pasarela y la Agenda ----

// notices es POST /api/avisos: entrega a la pasarela los avisos pendientes y
// los da por entregados. No es un GET porque pedirlo los gasta: un enlace o
// una imagen de otra página no deben poder hacerlo.
func (w *web) notices(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	list, err := w.svc.store.takeNotices(r.Context(), who.User, w.svc.clock())
	if err != nil {
		w.svc.log.Warn("avisos", "err", app.Cause(err))
		http.Error(rw, "error", http.StatusInternalServerError)
		return
	}
	rw.Header().Set("Content-Type", "application/json")
	rw.Header().Set("Cache-Control", "no-store")
	json.NewEncoder(rw).Encode(list)
}

// internalToday es POST /interno/hoy, solo para la Agenda (por 127.0.0.1,
// sin pasar por la pasarela): la línea del resumen de la mañana. El usuario
// va en el cuerpo, no en la URL.
func (w *web) internalToday(rw http.ResponseWriter, r *http.Request) {
	if !app.Internal(r) {
		http.Error(rw, "solo para las apps del servidor", http.StatusForbidden)
		return
	}
	var in struct {
		User string `json:"usuario"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4<<10)).Decode(&in); err != nil || in.User == "" {
		http.Error(rw, "petición no válida", http.StatusBadRequest)
		return
	}
	lines, err := w.svc.todayLines(r.Context(), in.User)
	if err != nil {
		w.svc.log.Warn("resumen de hoy", "err", app.Cause(err))
		http.Error(rw, "error", http.StatusInternalServerError)
		return
	}
	if lines == nil {
		lines = []string{}
	}
	rw.Header().Set("Content-Type", "application/json")
	json.NewEncoder(rw).Encode(map[string]any{"lineas": lines})
}

// maxSavedURLs son los enlaces por los que se puede preguntar de una vez.
const maxSavedURLs = 300

// internalIn lee lo que manda otra app del servidor; si no vale, con qué se responde.
func internalIn(rw http.ResponseWriter, r *http.Request, limit int64, user *string, in any) (refused int) {
	if !app.Internal(r) {
		return http.StatusForbidden
	}
	if err := json.NewDecoder(http.MaxBytesReader(rw, r.Body, limit)).Decode(in); err != nil || *user == "" {
		return http.StatusBadRequest
	}
	return 0
}

// internalSave es POST /interno/guardar, solo para Noticias: guarda un enlace sin esperar
// a descargarlo. Un {error} se le puede enseñar a la persona.
func (w *web) internalSave(rw http.ResponseWriter, r *http.Request) {
	var in struct {
		User  string `json:"usuario"`
		URL   string `json:"url"`
		Title string `json:"titulo"`
	}
	if refused := internalIn(rw, r, maxForm, &in.User, &in); refused != 0 {
		http.Error(rw, http.StatusText(refused), refused)
		return
	}
	existed, err := w.svc.saveLater(r.Context(), in.User, in.URL, in.Title, "noticias")
	switch {
	case app.IsBad(err):
		rw.Header().Set("Content-Type", "application/json")
		rw.WriteHeader(http.StatusUnprocessableEntity)
		json.NewEncoder(rw).Encode(map[string]string{"error": err.Error()})
	case err != nil:
		w.svc.log.Error("guardar desde otra app", "err", app.Cause(err))
		http.Error(rw, "error", http.StatusInternalServerError)
	case existed:
		httpx.JSON(rw, map[string]string{"estado": "ya"})
	default:
		httpx.JSON(rw, map[string]string{"estado": "guardada"})
	}
}

// internalSaved es POST /interno/guardados, solo para Noticias: cuáles de esos enlaces
// están ya entre los pendientes. Los archivados no: guardarlos otra vez los devuelve.
func (w *web) internalSaved(rw http.ResponseWriter, r *http.Request) {
	var in struct {
		User string   `json:"usuario"`
		URLs []string `json:"urls"`
	}
	if refused := internalIn(rw, r, 1<<20, &in.User, &in); refused != 0 {
		http.Error(rw, http.StatusText(refused), refused)
		return
	}
	if len(in.URLs) > maxSavedURLs {
		http.Error(rw, "demasiados enlaces", http.StatusBadRequest)
		return
	}
	list, err := w.svc.pending(r.Context(), w.svc.store, in.User, in.URLs)
	if err != nil {
		w.svc.log.Error("enlaces guardados", "err", app.Cause(err))
		http.Error(rw, "error", http.StatusInternalServerError)
		return
	}
	httpx.JSON(rw, map[string]any{"guardados": list})
}
