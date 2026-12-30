package papeles

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"homeserver/platform/app"
	"homeserver/platform/ops"
	"homeserver/platform/textx"
)

// Lo que usa la app del móvil (platform/ops): la lista, la ficha, añadir y renovar, y al final
// los ficheros, que van por dos rutas suyas. Lo demás se hace en la web. Sin tools: el
// asistente tiene las suyas (mcp.go).
//
// El número del documento solo sale por doc.number. Ni en la lista, ni en changes, ni en lo
// que contesta una escritura, que se queda guardado para poder repetirla.

// docBase es lo que llevan una fila de la lista y la ficha. No dice si ha caducado: depende del
// día, y el móvil tiene que saberlo también sin red.
type docBase struct {
	ID          string `json:"id"`
	Rev         int64  `json:"rev"`
	Type        string `json:"type" jsonschema:"uno de los de types, en doc.list"`
	Title       string `json:"title"`
	Holder      string `json:"holder,omitempty" jsonschema:"de quién es, si lo dice"`
	Issuer      string `json:"issuer,omitempty"`
	Expires     string `json:"expires,omitempty" jsonschema:"AAAA-MM-DD; falta si no caduca"`
	NextExpires string `json:"next_expires,omitempty" jsonschema:"la caducidad que tendría al renovarlo, si se renueva cada cierto tiempo"`
	FileCount   int    `json:"file_count"`
}

// docDTO es la fila de la lista, y la entidad de changes.
type docDTO struct{ docBase }

type fileDTO struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Kind   string `json:"kind" jsonschema:"image (siempre JPEG) o pdf"`
	Size   int    `json:"size" jsonschema:"en bytes"`
	Thumb  bool   `json:"thumb" jsonschema:"tiene miniatura"`
	Width  int    `json:"width,omitzero"`
	Height int    `json:"height,omitzero"`
}

type docFullDTO struct {
	docBase
	Issued      string    `json:"issued,omitempty" jsonschema:"AAAA-MM-DD"`
	Months      int       `json:"months,omitzero" jsonschema:"cada cuántos meses se renueva"`
	Alerts      []int     `json:"alerts" jsonschema:"días antes en que avisa la Agenda, de más a menos; vacío, no avisa"`
	AmountCents *int64    `json:"amount_cents,omitempty" jsonschema:"prima o precio"`
	Notes       string    `json:"notes,omitempty"`
	HasNumber   bool      `json:"has_number" jsonschema:"tiene número: se pide con doc.number"`
	Files       []fileDTO `json:"files"`
}

type typeDTO struct {
	Key    string `json:"key"`
	Label  string `json:"label"`
	Alerts []int  `json:"alerts" jsonschema:"los avisos que se le ponen, en días antes"`
}

type (
	docListOut struct {
		Docs     []docDTO  `json:"docs" jsonschema:"todos, por tipo; dentro, primero lo que caduca antes y al final lo que no caduca"`
		Types    []typeDTO `json:"types" jsonschema:"en su orden"`
		SoonDays int       `json:"soon_days" jsonschema:"desde cuántos días antes se dice que caduca pronto"`
	}
	docIn struct {
		ID string `json:"id"`
	}
	docOut struct {
		Doc docFullDTO `json:"doc"`
	}
	numberOut struct {
		Number string `json:"number" jsonschema:"vacío, no tiene"`
	}
	newDocIn struct {
		Title   string `json:"title" jsonschema:"hasta 120 letras"`
		Type    string `json:"type"`
		Holder  string `json:"holder,omitempty" jsonschema:"hasta 80 letras"`
		Number  string `json:"number,omitempty" jsonschema:"hasta 60 letras"`
		Expires string `json:"expires,omitempty" jsonschema:"AAAA-MM-DD"`
		Months  int    `json:"months,omitzero" jsonschema:"cada cuántos meses se renueva, hasta 120"`
	}
	renewDocIn struct {
		ID      string `json:"id"`
		Expires string `json:"expires,omitempty" jsonschema:"la caducidad nueva, AAAA-MM-DD; hace falta siempre, y no puede ser anterior a issued"`
	}
)

type operations struct{ svc *service }

// describe da el OpenAPI, sin base de datos ni nada en marcha.
func describe() ([]byte, error) {
	return newOps(&app.Env{Name: "papeles", Title: "Papeles"}, &service{now: time.Now}).OpenAPI()
}

func newOps(env *app.Env, svc *service) *ops.Registry {
	r := ops.New(env, svc.now, nil)
	svc.reg = r
	o := &operations{svc}
	const example = "019b5a60-0000-7000-8000-000000000001"
	ops.Add(r, ops.Op[ops.Empty, docListOut]{ID: "doc.list", Title: "Ver los documentos", Kind: ops.Query,
		Doc: "Todos sus documentos y cuándo caducan, sin sus números", Handle: o.list})
	ops.Add(r, ops.Op[docIn, docOut]{ID: "doc.get", Title: "Ver un documento", Kind: ops.Query,
		Doc: "La ficha de un documento con la lista de sus ficheros. El número va aparte", Example: docIn{example}, Handle: o.get})
	ops.Add(r, ops.Op[docIn, numberOut]{ID: "doc.number", Title: "Ver el número de un documento", Kind: ops.Query,
		Doc: "El número de un documento. No sale en ningún otro sitio", Example: docIn{example}, Handle: o.number})
	ops.Add(r, ops.Op[newDocIn, docOut]{ID: "doc.create", Title: "Añadir un documento", Kind: ops.Command,
		Doc:     "Añade un documento, con los avisos de su tipo. Los ficheros se suben después, con su id",
		Example: newDocIn{"DNI de Ana", "dni", "Ana Pérez", "12345678Z", "2031-03-01", 120}, Handle: o.create})
	ops.Add(r, ops.Op[renewDocIn, docOut]{ID: "doc.renew", Title: "Renovar un documento", Kind: ops.Command,
		Doc:     "Le pone la caducidad nueva y no toca nada más",
		Example: renewDocIn{example, "2041-03-01"}, Handle: o.renew})
	ops.AddEntity(r, "doc", o.load)
	return r
}

// mountAPI pone en marcha las operaciones y las rutas de los ficheros.
func mountAPI(env *app.Env, svc *service) {
	newOps(env, svc).Mount()
	env.Mux.HandleFunc("POST /api/v1/file.add", svc.apiRoute("file.add", svc.apiAddFile))
	env.Mux.HandleFunc("GET /api/v1/file/full/{id}", svc.apiRoute("file/full", svc.apiGetFile(false)))
	env.Mux.HandleFunc("GET /api/v1/file/thumb/{id}", svc.apiRoute("file/thumb", svc.apiGetFile(true)))
}

func baseOf(d doc) docBase {
	return docBase{ID: d.UID, Rev: d.Rev, Type: d.Type, Title: d.Title, Holder: d.Holder, Issuer: d.Issuer,
		Expires: d.Expires, NextExpires: d.nextRenewal(), FileCount: d.Files}
}

func (o *operations) list(ctx context.Context, c *ops.Call, _ ops.Empty) (docListOut, error) {
	docs, err := o.svc.store.in(c.Tx).docs(ctx, c.Owner())
	if err != nil {
		return docListOut{}, err
	}
	slices.SortFunc(docs, compareDocs)
	out := docListOut{Docs: make([]docDTO, len(docs)), Types: make([]typeDTO, len(docTypes)), SoonDays: soonDays}
	for i, d := range docs {
		out.Docs[i] = docDTO{baseOf(d)}
	}
	for i, t := range docTypes {
		out.Types[i] = typeDTO{t.Key, t.Label, defaultAlerts(t.Key)}
	}
	return out, nil
}

func (o *operations) load(ctx context.Context, c *ops.Call, ids []string) (map[string]docDTO, error) {
	docs, err := o.svc.store.in(c.Tx).byUID(ctx, c.Owner(), ids...)
	out := map[string]docDTO{}
	for _, d := range docs {
		out[d.UID] = docDTO{baseOf(d)}
	}
	return out, err
}

// one es un documento de la persona por su id de fuera.
func (s store) one(ctx context.Context, owner, uid string) (doc, error) {
	docs, err := s.byUID(ctx, owner, uid)
	if err == nil && len(docs) == 0 {
		err = app.ErrNotFound
	}
	if err != nil {
		return doc{}, err
	}
	return docs[0], nil
}

// full es la ficha tal como está ahora.
func (s store) full(ctx context.Context, owner, uid string) (docOut, error) {
	d, err := s.one(ctx, owner, uid)
	if err != nil {
		return docOut{}, err
	}
	files, err := s.files(ctx, owner, d.ID)
	if err != nil {
		return docOut{}, err
	}
	f := docFullDTO{docBase: baseOf(d), Issued: d.Issued, Months: d.Months, Alerts: append([]int{}, d.Alerts...), AmountCents: d.Amount,
		Notes: d.Notes, HasNumber: d.Number != "", Files: make([]fileDTO, len(files))}
	for i, x := range files {
		kind := "image"
		if x.Type == typePDF {
			kind = "pdf"
		}
		f.Files[i] = fileDTO{x.UID, x.Name, kind, x.Size, x.Mini, x.W, x.H}
	}
	return docOut{f}, nil
}

func (o *operations) get(ctx context.Context, c *ops.Call, in docIn) (docOut, error) {
	return o.svc.store.in(c.Tx).full(ctx, c.Owner(), in.ID)
}

func (o *operations) number(ctx context.Context, c *ops.Call, in docIn) (numberOut, error) {
	d, err := o.svc.store.in(c.Tx).one(ctx, c.Owner(), in.ID)
	return numberOut{d.Number}, err
}

func (o *operations) create(ctx context.Context, c *ops.Call, in newDocIn) (docOut, error) {
	return o.save(ctx, c, doc{Type: in.Type, Title: in.Title, Holder: in.Holder, Number: in.Number, Expires: in.Expires,
		Months: in.Months, Alerts: defaultAlerts(in.Type)})
}

func (o *operations) renew(ctx context.Context, c *ops.Call, in renewDocIn) (docOut, error) {
	if in.Expires == "" { // la fecha final, y no «lo que toque»: tiene que dar igual repetirlo
		return docOut{}, ops.Invalid("expires", errNoNewDate.Error())
	}
	d, err := o.svc.store.in(c.Tx).one(ctx, c.Owner(), in.ID)
	if err == nil {
		err = d.renew(in.Expires)
	}
	if err != nil {
		return docOut{}, err
	}
	return o.save(ctx, c, d)
}

// save guarda el documento y, ya guardado, se lo dice a la Agenda.
func (o *operations) save(ctx context.Context, c *ops.Call, d doc) (docOut, error) {
	st := o.svc.store.in(c.Tx)
	id, err := st.saveDoc(ctx, c.Owner(), d)
	if err != nil {
		return docOut{}, err
	}
	if d, err = st.doc(ctx, c.Owner(), id); err != nil {
		return docOut{}, err
	}
	c.After(func() { o.svc.syncAgendaQuiet(ctx, c.Owner()) })
	return st.full(ctx, c.Owner(), d.UID)
}

// compareDocs ordena por tipo; dentro, primero lo que caduca antes, al final lo que no caduca, y
// luego por título.
func compareDocs(a, b doc) int {
	never := func(d doc) string { // detrás de cualquier fecha
		if d.Expires == "" {
			return "~"
		}
		return d.Expires
	}
	if n := typeIndex(a.Type) - typeIndex(b.Type); n != 0 {
		return n
	}
	if n := strings.Compare(never(a), never(b)); n != 0 {
		return n
	}
	if n := strings.Compare(textx.Fold(a.Title), textx.Fold(b.Title)); n != 0 {
		return n
	}
	return int(a.ID - b.ID)
}

// ---- Ficheros ----
//
// No son operaciones: una recibe un formulario y las otras contestan el fichero. La pasarela
// las deja pasar con el mismo token (uploads y api_ficheros.go, en internal/gateway).

// apiRoute comprueba quién pide y contesta los errores como los de una operación.
func (s *service) apiRoute(name string, do func(http.ResponseWriter, *http.Request, string) error) http.HandlerFunc {
	return func(rw http.ResponseWriter, r *http.Request) {
		who, err := app.User(r), error(errNobody)
		if who.IsUser() {
			err = do(rw, r, who.User)
		}
		if err != nil {
			s.reg.Fail(rw, r, name, err)
		}
	}
}

// reUUID: como los escribe PostgreSQL.
var reUUID = regexp.MustCompile(`^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$`)

// tooLarge le da su código a lo que pasa del tope: el móvil no lo repite.
func tooLarge(err error) error {
	if err == errTooBig || err == errTooBigAll {
		return &ops.Error{Code: "payload_too_large", Message: err.Error()}
	}
	return err
}

var errNobody = &ops.Error{Code: "unauthenticated", Message: "Hay que entrar con la cuenta de una persona."}

// apiAddFile es file.add: doc_id, id y file. De uno en uno: con mala cobertura, lo que ya ha
// subido no se repite.
func (s *service) apiAddFile(rw http.ResponseWriter, r *http.Request, owner string) error {
	r.Body = http.MaxBytesReader(rw, r.Body, maxFile+1<<20)
	list, values, err := readUploads(r, "file")
	if err != nil {
		return tooLarge(err)
	}
	if len(list) > 1 {
		return ops.Invalid("file", "Los archivos se suben de uno en uno.")
	}
	uid := values["id"]
	if !reUUID.MatchString(uid) {
		return ops.Invalid("id", "Falta el id del archivo: un UUID en minúsculas.")
	}
	if !reUUID.MatchString(values["doc_id"]) {
		return app.ErrNotFound
	}
	d, err := s.store.one(r.Context(), owner, values["doc_id"])
	if err != nil {
		return err
	}
	if _, err := s.addFile(r.Context(), owner, d.ID, uid, list[0].name, list[0].raw); err != nil {
		return tooLarge(err)
	}
	out, err := s.store.full(r.Context(), owner, d.UID)
	if err != nil {
		return err
	}
	b, err := json.Marshal(out)
	if err != nil {
		return err
	}
	rw.Header().Set("Content-Type", "application/json")
	rw.Header().Set("Cache-Control", "no-store")
	rw.Write(b)
	return nil
}

// apiGetFile es GET file/full/<id> y file/thumb/<id>. Con Range, para seguir uno que se cortó.
func (s *service) apiGetFile(thumb bool) func(http.ResponseWriter, *http.Request, string) error {
	return func(rw http.ResponseWriter, r *http.Request, owner string) error {
		id := r.PathValue("id")
		if !reUUID.MatchString(id) {
			return app.ErrNotFound
		}
		m, err := s.store.fileByUID(r.Context(), owner, id)
		if err != nil {
			return err
		}
		b, err := s.readFile(m, thumb)
		if err != nil {
			return err
		}
		h := rw.Header()
		h.Set("Content-Type", m.Type) // las miniaturas son JPEG, como su imagen
		h.Set("Cache-Control", "private, no-store")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("ETag", `"`+id+`"`) // para If-Range: un fichero no cambia nunca
		http.ServeContent(rw, r, "", time.Time{}, bytes.NewReader(b))
		return nil
	}
}
