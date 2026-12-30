package papeles

import (
	"cmp"
	"embed"
	"errors"
	"fmt"
	"html/template"
	"io"
	"mime"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"homeserver/platform/app"
	"homeserver/platform/fmtes"
	"homeserver/platform/httpx"
	"homeserver/platform/textx"
	"homeserver/platform/ui"
)

// Páginas servidas desde el servidor, sin JavaScript: el inicio (en hojas de
// calendario, lo que caduca pronto y lo caducado; lo demás, por fecha, con buscador),
// la ficha de cada documento, que empieza por sus fotos, y el alta, que también.

//go:embed web
var webFS embed.FS

const maxForm = 64 << 10

// pageData es lo que reciben las plantillas. Cada página usa su parte.
type pageData struct {
	ui.Page
	Today string

	// Inicio
	Query  string
	Total  int      // documentos de la persona (sin filtrar)
	First  *docRow  // el que manda: lo próximo que caduca o, si nada urge, lo último caducado
	Fine   bool     // nada caduca pronto ni está caducado: First es lo primero en caducar
	Sheets []docRow // los demás que caducan pronto y los caducados
	Docs   []docRow // el resto o, al buscar, lo encontrado; por fecha

	// Ficha
	Doc         *docView
	Files       []fileView
	ConfirmFile *fileView // pide confirmar el borrado de un archivo

	// Formulario
	Form  *docForm
	Types []typeOpt
}

// docRow es un documento en una lista.
type docRow struct {
	ID        int64
	Title     string
	Holder    string
	Again     bool // el título ya dice el titular
	Type      string
	TypeLabel string // vacío si el título ya lo dice
	Issuer    string
	Expires   string // «1 mar 2027»
	ExpiresTx string // «1 de marzo de 2027»
	State     string // caducado, caduca_pronto, vigente, sin_caducidad
	Days      int
	Big       string // «23», «Hoy»
	Unit      string // «días»
	Lead      string // «Faltan», «Hace», «Caduca»
	Files     int

	expiresISO string
}

// docView es la ficha de un documento.
type docView struct {
	docRow
	Number   string
	Issued   string // «12 ene 2022»
	Months   int
	Every    string // «cada año», «cada 6 meses»
	Alerts   string // «60, 30 y 7 días antes»
	Amount   string
	Notes    string
	Next     string // caducidad si se renueva por periodo («1 mar 2028»)
	CanRenew bool
}

type fileView struct {
	ID    int64
	Name  string
	Kind  string // PDF o Imagen
	Size  string
	Mini  bool
	W, H  int
	MiniW int  // lo que mide de ancho la miniatura
	Big   bool // se enseña entera y a su tamaño; las demás, con la miniatura
}

// Photos y PDFs reparten los archivos de la ficha.
func (d pageData) Photos() []fileView { return pick(d.Files, true) }
func (d pageData) PDFs() []fileView   { return pick(d.Files, false) }

func pick(list []fileView, mini bool) (out []fileView) {
	for _, f := range list {
		if f.Mini == mini {
			out = append(out, f)
		}
	}
	return out
}

// docForm son los campos del formulario tal como se escribieron.
type docForm struct {
	ID                                    int64
	Type, Title, Holder, Number, Issuer   string
	Issued, Expires, Months, Alerts, Note string
	Amount                                string
}

type typeOpt struct {
	Key, Label string
	Alerts     string
}

func typeOpts() []typeOpt {
	out := make([]typeOpt, len(docTypes))
	for i, t := range docTypes {
		a := alertsText(t.Alerts)
		if a == "" {
			a = "sin avisos"
		}
		out[i] = typeOpt{Key: t.Key, Label: t.Label, Alerts: a}
	}
	return out
}

type web struct {
	*httpx.Site
	svc *service
}

func newWeb(env *app.Env, svc *service) (*web, error) {
	site, err := httpx.New(env, ui.App{
		Title: "Papeles", Accent: ui.Accent{Light: "#63529a", Dark: "#bfb5f8"},
		Foot: "Tus papeles, cifrados en tu servidor.", Web: webFS,
		Funcs: template.FuncMap{"lines": lines}, Flashes: flashes,
	})
	if err != nil {
		return nil, err
	}
	w := &web{site, svc}
	w.HandleFunc("GET /{$}", w.User(w.home))
	w.HandleFunc("GET /doc/nuevo", w.User(w.newDoc))
	w.HandleFunc("GET /doc/{id}", w.User(w.docPage))
	w.HandleFunc("GET /doc/{id}/editar", w.User(w.editDoc))
	w.HandleFunc("POST /doc/{id}", w.User(w.saveDoc))
	w.Delete("/doc/{id}", w.deleteDoc)
	w.HandleFunc("POST /doc/{id}/renovar", w.User(w.renewDoc))
	w.HandleFunc("POST /doc/{id}/archivo", w.User(w.uploadFiles))
	w.HandleFunc("GET /archivo/{id}", w.User(w.serveFile(false)))
	w.HandleFunc("GET /archivo/{id}/mini", w.User(w.serveFile(true)))
	w.HandleFunc("POST /archivo/{id}/borrar", w.User(w.deleteFile))
	w.HandleFunc("POST /agenda", w.User(w.agendaPost))
	return w, nil
}

// lines son las líneas de una nota, sin las vacías.
func lines(s string) []string {
	var out []string
	for _, l := range strings.Split(s, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			out = append(out, l)
		}
	}
	return out
}

// render pinta una página, o la de error si no se puede.
func (w *web) render(rw http.ResponseWriter, r *http.Request, name string, d pageData) {
	d.Today = fmtes.ISODay(w.svc.today())
	if err := w.Render(rw, r, name, &d); err != nil {
		w.Fail(rw, r, name, err)
	}
}

var flashes = map[string]string{
	"guardado": "Guardado.", "borrado": "Documento borrado.", "renovado": "Renovado: la caducidad ya es la nueva.",
	"archivo": "Archivo guardado.", "archivos": "Archivos guardados.", "archivo-borrado": "Archivo borrado.",
	"agenda":       "Vencimientos al día en la Agenda.",
	"agenda-no":    "No usas la Agenda: pide que te la asignen en Usuarios para recibir los avisos.",
	"agenda-error": "La Agenda no responde ahora; se intentará otra vez con el próximo cambio.",
}

// back vuelve a una página de la app con un aviso (la pasarela pone el
// prefijo en la redirección).
func back(rw http.ResponseWriter, r *http.Request, to, ok string) {
	http.Redirect(rw, r, to+"?ok="+ok, http.StatusSeeOther)
}

func pathID(r *http.Request) int64 {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id < 0 {
		return -1
	}
	return id
}

// ---- Fechas y textos ----

var monthShort = []string{"ene", "feb", "mar", "abr", "may", "jun", "jul", "ago", "sept", "oct", "nov", "dic"}

// shortDate es «1 mar 2027».
func shortDate(iso string) string {
	t, err := fmtes.ParseDay(iso)
	if err != nil {
		return ""
	}
	return fmt.Sprintf("%d %s %d", t.Day(), monthShort[t.Month()-1], t.Year())
}

// longDate es «1 de marzo de 2027».
func longDate(iso string) string {
	t, err := fmtes.ParseDay(iso)
	if err != nil {
		return ""
	}
	return fmt.Sprintf("%d de %s de %d", t.Day(), fmtes.Month(t), t.Year())
}

func plural(n int, one, many string) string {
	if n == 1 || n == -1 {
		return one
	}
	return many
}

func everyText(m int) string {
	switch {
	case m == 0:
		return ""
	case m == 12:
		return "cada año"
	case m%12 == 0:
		return fmt.Sprintf("cada %d años", m/12)
	case m == 1:
		return "cada mes"
	}
	return fmt.Sprintf("cada %d meses", m)
}

// alertsLong es «60, 30 y 7 días antes».
func alertsLong(a []int) string {
	if len(a) == 0 {
		return "Sin avisos"
	}
	parts := make([]string, len(a))
	for i, n := range a {
		parts[i] = strconv.Itoa(n)
	}
	s := parts[0]
	if len(parts) > 1 {
		s = strings.Join(parts[:len(parts)-1], ", ") + " y " + parts[len(parts)-1]
	}
	return s + plural(a[len(a)-1], " día antes", " días antes")
}

func sizeText(n int) string {
	switch {
	case n >= 1<<20:
		return fmtes.Num(float64(n)/(1<<20), 1) + " MB"
	case n >= 1<<10:
		return strconv.Itoa(n/(1<<10)) + " KB"
	}
	return strconv.Itoa(n) + " bytes"
}

func (w *web) row(d doc) docRow {
	state, days := d.status(w.svc.today())
	r := docRow{ID: d.ID, Title: d.Title, Holder: d.Holder, Type: d.Type, TypeLabel: typeLabel(d.Type), Issuer: d.Issuer,
		Expires: shortDate(d.Expires), ExpiresTx: longDate(d.Expires), State: state, Days: days, Files: d.Files, expiresISO: d.Expires}
	if strings.HasPrefix(textx.Fold(r.Title), textx.Fold(r.TypeLabel)) {
		r.TypeLabel = "" // «DNI», «DNI de Leo»: no se dice dos veces
	}
	r.Again = r.Holder != "" && strings.Contains(textx.Fold(r.Title), textx.Fold(r.Holder))
	if state != stNone {
		switch {
		case days == 0:
			r.Lead, r.Big = "Caduca", "Hoy"
		case days < 0:
			r.Lead, r.Big, r.Unit = "Hace", strconv.Itoa(-days), plural(days, "día", "días")
		default:
			r.Lead, r.Big, r.Unit = "Faltan", strconv.Itoa(days), plural(days, "día", "días")
		}
		if days == 1 {
			r.Lead = "Falta"
		}
	}
	return r
}

// ---- Inicio ----

func (w *web) home(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	list, err := w.svc.store.docs(r.Context(), who.User)
	if err != nil {
		w.Fail(rw, r, "inicio", err)
		return
	}
	q := textx.Clip(r.URL.Query().Get("q"), 100)
	d := w.homeData(list, q)
	w.render(rw, r, "inicio.html", d)
}

// homeData monta el inicio: las hojas de lo caducado y de lo que caduca pronto, y lo
// demás por fecha. Al buscar, todo lo encontrado va en la lista.
func (w *web) homeData(list []doc, q string) pageData {
	d := pageData{Query: q, Total: len(list)}
	words := textx.Words(q)
	for _, x := range list {
		if len(words) == 0 || x.matches(words) {
			d.Docs = append(d.Docs, w.row(x))
		}
	}
	// Primero lo que caduca antes; al final, lo que no caduca.
	slices.SortStableFunc(d.Docs, func(a, b docRow) int {
		if (a.expiresISO == "") != (b.expiresISO == "") {
			return strings.Compare(b.expiresISO, a.expiresISO)
		}
		return cmp.Or(strings.Compare(a.expiresISO, b.expiresISO), strings.Compare(textx.Fold(a.Title), textx.Fold(b.Title)))
	})
	if q != "" {
		d.Title = "Buscar"
		return d
	}
	var expired, soon, rest []docRow
	for _, x := range d.Docs {
		switch x.State {
		case stExpired:
			expired = append(expired, x)
		case stSoon:
			soon = append(soon, x)
		default:
			rest = append(rest, x)
		}
	}
	slices.Reverse(expired) // lo que acaba de caducar, antes que lo viejo
	d.Sheets, d.Docs = append(expired, soon...), rest
	switch {
	case len(d.Sheets) > 0:
		d.First, d.Sheets = &d.Sheets[0], d.Sheets[1:]
	case len(rest) > 0 && rest[0].State == stValid:
		d.First, d.Fine = &rest[0], true
	}
	return d
}

// ---- Ficha ----

func (w *web) view(d doc) *docView {
	v := &docView{docRow: w.row(d), Number: d.Number, Issued: shortDate(d.Issued), Months: d.Months, Every: everyText(d.Months),
		Alerts: alertsLong(d.Alerts), Notes: d.Notes}
	if d.Amount != nil {
		v.Amount = euros(*d.Amount)
	}
	if next := d.nextRenewal(); next != "" {
		v.Next = shortDate(next)
	}
	v.CanRenew = d.Expires != ""
	return v
}

func fileViews(list []fileMeta) []fileView {
	const whole = 2 // las dos caras de un carné
	out, photos := make([]fileView, len(list)), 0
	for i, f := range list {
		kind := "Imagen"
		if f.Type == typePDF {
			kind = "PDF"
		}
		out[i] = fileView{ID: f.ID, Name: f.Name, Kind: kind, Size: sizeText(f.Size), Mini: f.Mini, W: f.W, H: f.H}
		if f.Mini && f.W > 0 && f.H > 0 {
			photos++
			out[i].MiniW, out[i].Big = min(thumbSide, thumbSide*f.W/f.H, f.W), photos <= whole
		}
	}
	return out
}

// docData prepara la ficha (sin enviarla).
func (w *web) docData(r *http.Request, who app.Identity, id int64) (pageData, error) {
	x, err := w.svc.store.doc(r.Context(), who.User, id)
	if err != nil {
		return pageData{}, err
	}
	files, err := w.svc.store.files(r.Context(), who.User, id)
	if err != nil {
		return pageData{}, err
	}
	return pageData{Page: ui.Page{Title: x.Title, Class: "ficha"}, Doc: w.view(x), Files: fileViews(files)}, nil
}

func (w *web) docPage(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	id := pathID(r)
	if id <= 0 {
		w.NotFound(rw, r)
		return
	}
	d, err := w.docData(r, who, id)
	if errors.Is(err, app.ErrNotFound) {
		w.NotFound(rw, r)
		return
	}
	if err != nil {
		w.Fail(rw, r, "ficha", err)
		return
	}
	q := r.URL.Query()
	if q.Get("falta") == "archivo" {
		d.Field, d.Error = "archivo", app.Bad("El papel está guardado, pero sin alguno de sus archivos: añádelo otra vez aquí.")
	}
	if fid, err := strconv.ParseInt(q.Get("quitar"), 10, 64); err == nil {
		for i := range d.Files {
			if d.Files[i].ID == fid {
				d.ConfirmFile = &d.Files[i]
			}
		}
	}
	w.render(rw, r, "doc.html", d)
}

// renderDoc vuelve a la ficha con un error en field: «archivo» o «fecha», la de renovar.
func (w *web) renderDoc(rw http.ResponseWriter, r *http.Request, who app.Identity, id int64, field, msg string) {
	d, err := w.docData(r, who, id)
	if errors.Is(err, app.ErrNotFound) {
		w.NotFound(rw, r)
		return
	}
	if err != nil {
		w.Fail(rw, r, "ficha", err)
		return
	}
	d.Error, d.Field = app.Bad(msg), field
	w.render(rw, r, "doc.html", d)
}

// ---- Formulario ----

func formOf(d doc) *docForm {
	f := &docForm{ID: d.ID, Type: d.Type, Title: d.Title, Holder: d.Holder, Number: d.Number, Issuer: d.Issuer,
		Issued: d.Issued, Expires: d.Expires, Note: d.Notes, Amount: amountText(d.Amount), Alerts: alertsText(d.Alerts)}
	if d.Months > 0 {
		f.Months = strconv.Itoa(d.Months)
	}
	if d.ID > 0 && f.Alerts == "" {
		f.Alerts = "0"
	}
	return f
}

// renderForm pinta el formulario, con lo que haya que corregir. files: traía archivos.
func (w *web) renderForm(rw http.ResponseWriter, r *http.Request, f *docForm, problem error, files bool) {
	title := "Un papel nuevo"
	if f.ID > 0 {
		title = "Editar"
	}
	d := pageData{Page: ui.Page{Title: title, Error: problem, Field: fieldOf(problem)}, Form: f, Types: typeOpts()}
	if files {
		d.Error = app.Bad(problem.Error() + " Y elige otra vez los archivos: el navegador no los guarda.")
	}
	w.render(rw, r, "form.html", d)
}

// fields: por qué palabra se sabe de qué campo es un error de doc.clean. Van en orden: el
// de «la caducidad no puede ser anterior a la emisión» es de la caducidad.
var fields = [][2]string{
	{"título", "titulo"}, {"titular", "titular"}, {"número", "numero"}, {"emisor", "emisor"}, {"notas", "notas"}, {"caducidad", "caducidad"},
	{"emisión", "emision"}, {"renovación", "cada_meses"}, {"importe", "importe"}, {"aviso", "avisos"}, {"tipo de documento", "tipo"},
}

func fieldOf(err error) string {
	switch {
	case err == nil:
		return ""
	case strings.Contains(err.Error(), "archivo"), strings.Contains(err.Error(), "foto"), strings.Contains(err.Error(), "20 MB"):
		return "archivo"
	}
	for _, f := range fields {
		if strings.Contains(strings.ToLower(err.Error()), f[0]) {
			return f[1]
		}
	}
	return ""
}

// InMore dice si el campo que está mal es de los de «Más datos», que entonces sale abierto.
func (d pageData) InMore() bool {
	return d.Error != nil && !slices.Contains([]string{"", "archivo", "tipo", "caducidad"}, d.Field)
}

func (w *web) newDoc(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	f := &docForm{Type: "dni"}
	if t := r.URL.Query().Get("tipo"); t != "" {
		if _, ok := typeOf(t); ok {
			f.Type = t
		}
	}
	w.renderForm(rw, r, f, nil, false)
}

func (w *web) editDoc(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	id := pathID(r)
	if id <= 0 {
		w.NotFound(rw, r)
		return
	}
	x, err := w.svc.store.doc(r.Context(), who.User, id)
	if errors.Is(err, app.ErrNotFound) {
		w.NotFound(rw, r)
		return
	}
	if err != nil {
		w.Fail(rw, r, "editar", err)
		return
	}
	w.renderForm(rw, r, formOf(x), nil, false)
}

// docFromForm lee el formulario (sin validar lo que valida doc.clean).
func docFromForm(f *docForm) (doc, error) {
	d := doc{ID: f.ID, Type: f.Type, Title: f.Title, Holder: f.Holder, Number: f.Number, Issuer: f.Issuer,
		Issued: f.Issued, Expires: f.Expires, Notes: f.Note}
	if m := strings.TrimSpace(f.Months); m != "" {
		n, err := strconv.Atoi(m)
		if err != nil || n < 0 || n > maxMonths {
			return d, app.Bad(fmt.Sprintf("La renovación periódica va de 1 a %d meses.", maxMonths))
		}
		d.Months = n
	}
	if _, ok := typeOf(d.Type); !ok {
		return d, app.Bad("Elige el tipo de documento.")
	}
	var err error
	if d.Alerts, err = parseAlerts(f.Alerts, d.Type); err != nil {
		return d, err
	}
	if d.Amount, err = parseAmount(f.Amount); err != nil {
		return d, err
	}
	return d, nil
}

// formFrom es lo escrito en el formulario; get da el valor de un campo.
func formFrom(id int64, get func(string) string) *docForm {
	return &docForm{ID: id, Type: get("tipo"), Title: get("titulo"), Holder: get("titular"), Number: get("numero"), Issuer: get("emisor"),
		Issued: get("emision"), Expires: get("caducidad"), Months: get("cada_meses"), Alerts: get("avisos"), Amount: get("importe"), Note: get("notas")}
}

func (w *web) saveDoc(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	id := pathID(r)
	if id < 0 {
		w.NotFound(rw, r)
		return
	}
	if !httpx.Form(rw, r, maxForm) {
		return
	}
	if id > 0 {
		if _, err := w.svc.store.doc(r.Context(), who.User, id); errors.Is(err, app.ErrNotFound) {
			w.NotFound(rw, r)
			return
		} else if err != nil {
			w.Fail(rw, r, "guardar", err)
			return
		}
	}
	w.save(rw, r, who, formFrom(id, r.PostForm.Get), nil)
}

// addDoc es el alta, con sus archivos: POST /doc/0/archivo, porque la pasarela solo deja
// pasar más de 1 MB en /doc/<id>/archivo.
func (w *web) addDoc(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	r.Body = http.MaxBytesReader(rw, r.Body, maxUpload+1<<20)
	files, values, err := readUploads(r, "archivo")
	f := formFrom(0, func(name string) string { return values[name] })
	if err == errNoFile {
		err = nil // los archivos son opcionales
	}
	for i := 0; err == nil && i < len(files); i++ {
		// Lo que se ve sin abrirlo, antes de guardar nada: aún está a tiempo de cambiarlo.
		if _, err = sniff(files[i].raw); len(files[i].raw) == 0 {
			err = errEmptyFile
		}
		if app.IsBad(err) && len(files) > 1 { // cuál, que hay varios
			err = app.Bad("«" + oneLine(files[i].name) + "»: " + err.Error())
		}
	}
	if err != nil {
		w.renderForm(rw, r, f, err, len(files) > 1)
		return
	}
	w.save(rw, r, who, f, files)
}

// save guarda el papel y, si es nuevo, los archivos que traiga.
func (w *web) save(rw http.ResponseWriter, r *http.Request, who app.Identity, f *docForm, files []upload) {
	d, err := docFromForm(f)
	if err == nil && f.ID == 0 && oneLine(d.Title) == "" && d.Type != "otro" {
		d.Title = typeLabel(d.Type) // «DNI de Leo», y no otro «DNI» a secas
		if h := oneLine(d.Holder); h != "" {
			d.Title = textx.Clip(d.Title+" de "+h, maxTitle)
		}
	}
	if err == nil && oneLine(d.Title) == "" {
		err = app.Bad("Falta el título.")
	}
	id := f.ID
	if err == nil {
		id, err = w.svc.saveDoc(r.Context(), who.User, d)
	}
	switch {
	case app.IsBad(err):
		w.renderForm(rw, r, f, err, len(files) > 0)
		return
	case errors.Is(err, app.ErrNotFound):
		w.NotFound(rw, r)
		return
	case err != nil:
		w.Fail(rw, r, "guardar", err)
		return
	}
	lost := false
	for i, u := range files {
		files[i].raw = nil // ya guardado, no hace falta en memoria
		if _, err := w.svc.addFile(r.Context(), who.User, id, "", u.name, u.raw); err != nil {
			lost = true
			if !app.IsBad(err) {
				w.svc.log.Error("guardar un archivo del alta", "err", app.Cause(err))
			}
		}
	}
	if lost { // el papel ya está: se dice en su ficha, y recargar no lo guarda dos veces. Sin ancla: taparía el aviso
		http.Redirect(rw, r, fmt.Sprintf("/doc/%d?falta=archivo", id), http.StatusSeeOther)
		return
	}
	back(rw, r, fmt.Sprintf("/doc/%d", id), "guardado")
}

func (w *web) deleteDoc(rw http.ResponseWriter, r *http.Request, who app.Identity) error {
	if err := w.svc.deleteDoc(r.Context(), who.User, httpx.ID(r)); err != nil {
		return err
	}
	return httpx.Back(rw, r, "/", "borrado")
}

func (w *web) renewDoc(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	id := pathID(r)
	if id <= 0 {
		w.NotFound(rw, r)
		return
	}
	if !httpx.Form(rw, r, maxForm) {
		return
	}
	_, err := w.svc.renewDoc(r.Context(), who.User, id, strings.TrimSpace(r.PostForm.Get("fecha")))
	switch {
	case errors.Is(err, app.ErrNotFound):
		w.NotFound(rw, r)
	case app.IsBad(err):
		w.renderDoc(rw, r, who, id, "fecha", err.Error())
	case err != nil:
		w.Fail(rw, r, "renovar", err)
	default:
		back(rw, r, fmt.Sprintf("/doc/%d", id), "renovado")
	}
}

// ---- Archivos ----

// upload es un archivo recién subido.
type upload struct {
	name string
	raw  []byte
}

// readUploads lee en memoria, con límites, los archivos del formulario: uno o
// varios, y de más de un campo «field» (el de elegir y el de la cámara, por
// ejemplo), que si están vacíos no cuentan. Nada pasa por el disco en claro. Se
// leen todos antes de guardar ninguno: una subida cortada no deja nada. Los demás
// campos van en values, también con un error.
func readUploads(r *http.Request, field string) (list []upload, values map[string]string, err error) {
	mr, err := r.MultipartReader()
	if err != nil {
		return nil, nil, errNoFile
	}
	values = map[string]string{}
	readErr := func(err error) error {
		var mb *http.MaxBytesError
		switch {
		case !errors.As(err, &mb):
			return app.Bad("No se ha podido leer el archivo. Prueba otra vez.")
		case len(list) == 0:
			return errTooBig
		}
		return errTooBigAll
	}
	const maxParts, maxField = 30, 32 << 10 // el campo más largo, las notas, son 4.000 letras
	tooBig := false
	for n, files := 0, 0; ; n++ {
		part, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, values, readErr(err)
		}
		if n >= maxDocFiles+maxParts {
			return nil, values, app.Bad("Como mucho 10 archivos a la vez.")
		}
		if name := part.FormName(); name != field {
			b, err := io.ReadAll(io.LimitReader(part, maxField))
			if err != nil {
				return nil, values, readErr(err)
			}
			values[name] = string(b)
			continue
		}
		if files++; files > maxDocFiles+4 {
			return nil, values, app.Bad("Como mucho 10 archivos a la vez.")
		}
		b, err := io.ReadAll(io.LimitReader(part, maxFile+1))
		if err != nil {
			return nil, values, readErr(err)
		}
		if len(b) > maxFile {
			tooBig = true // se sigue leyendo: lo escrito va detrás
			continue
		}
		name := part.FileName()
		part.Close()
		if len(b) > 0 || name != "" {
			list = append(list, upload{name, b})
		}
	}
	if tooBig {
		return nil, values, errTooBig
	}
	if len(list) == 0 {
		return nil, values, errNoFile
	}
	return list, values, nil
}

// uploadFiles guarda lo subido. Si alguno no vale, guarda los demás y dice
// cuáles faltan y por qué.
func (w *web) uploadFiles(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	id := pathID(r)
	if id == 0 {
		w.addDoc(rw, r, who)
		return
	}
	if id < 0 {
		w.NotFound(rw, r)
		return
	}
	r.Body = http.MaxBytesReader(rw, r.Body, maxUpload+1<<20)
	list, _, err := readUploads(r, "archivo")
	var failed []string
	for i := 0; err == nil && i < len(list); i++ {
		u := list[i]
		list[i].raw = nil // ya guardado, no hace falta en memoria
		_, err = w.svc.addFile(r.Context(), who.User, id, "", u.name, u.raw)
		if app.IsBad(err) && len(list) > 1 {
			failed = append(failed, "«"+oneLine(u.name)+"»: "+err.Error())
			err = nil
		}
	}
	switch {
	case errors.Is(err, app.ErrNotFound):
		w.NotFound(rw, r)
	case app.IsBad(err):
		w.renderDoc(rw, r, who, id, "archivo", err.Error())
	case err != nil:
		w.Fail(rw, r, "subir", err)
	case len(failed) > 0:
		w.renderDoc(rw, r, who, id, "archivo", fmt.Sprintf("Guardados %d de %d. No se ha podido con %s",
			len(list)-len(failed), len(list), strings.Join(failed, " ")))
	case len(list) > 1:
		http.Redirect(rw, r, fmt.Sprintf("/doc/%d?ok=archivos#archivos", id), http.StatusSeeOther)
	default:
		http.Redirect(rw, r, fmt.Sprintf("/doc/%d?ok=archivo#archivos", id), http.StatusSeeOther)
	}
}

// serveFile sirve el archivo (o su miniatura) solo a su dueño, sin caché.
func (w *web) serveFile(mini bool) func(http.ResponseWriter, *http.Request, app.Identity) {
	return func(rw http.ResponseWriter, r *http.Request, who app.Identity) {
		id := pathID(r)
		if id <= 0 {
			w.NotFound(rw, r)
			return
		}
		m, b, err := w.svc.fileContent(r.Context(), who.User, id, mini)
		if errors.Is(err, app.ErrNotFound) {
			w.NotFound(rw, r)
			return
		}
		if err != nil {
			w.Fail(rw, r, "archivo", err)
			return
		}
		h := rw.Header()
		ctype := m.Type
		if mini {
			ctype = typeJPEG
		}
		h.Set("Content-Type", ctype)
		h.Set("Content-Length", strconv.Itoa(len(b)))
		h.Set("Cache-Control", "private, no-store")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Content-Security-Policy", "default-src 'none'; sandbox")
		if !mini {
			// Los PDF se guardan tal como llegaron (pueden traer JavaScript o
			// enlaces) y el visor del navegador no abre uno con «sandbox»: se
			// descargan y los abre la app de PDF, fuera de este origen.
			how := "inline"
			if ctype == typePDF {
				how = "attachment"
			}
			h.Set("Content-Disposition", mime.FormatMediaType(how, map[string]string{"filename": m.Name}))
		}
		rw.Write(b)
	}
}

func (w *web) deleteFile(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	id := pathID(r)
	if id <= 0 {
		w.NotFound(rw, r)
		return
	}
	docID, err := w.svc.deleteFile(r.Context(), who.User, id)
	if errors.Is(err, app.ErrNotFound) {
		w.NotFound(rw, r)
		return
	}
	if err != nil {
		w.Fail(rw, r, "borrar archivo", err)
		return
	}
	http.Redirect(rw, r, fmt.Sprintf("/doc/%d?ok=archivo-borrado#archivos", docID), http.StatusSeeOther)
}

// ---- Agenda ----

// agendaPost es el botón «Actualizar la Agenda ahora».
func (w *web) agendaPost(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	res, err := w.svc.syncAgenda(r.Context(), who.User)
	switch {
	case err != nil:
		w.svc.log.Warn("vencimientos a la agenda", "err", err)
		back(rw, r, "/", "agenda-error")
	case !res.Agenda:
		back(rw, r, "/", "agenda-no")
	default:
		back(rw, r, "/", "agenda")
	}
}
