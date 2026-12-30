package libros

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"time"

	"homeserver/platform/app"
	"homeserver/platform/ops"
)

// Lo que usa la app del móvil (platform/ops): la biblioteca, por dónde se va en cada libro y las
// series, que se leen en la web. Los ficheros van por su ruta (addFiles). Sin tools: el
// asistente tiene las suyas (mcp.go). Los campos y sus valores van en inglés, como en toda la
// API; lo guardado sigue en español.
//
// Todas las consultas son Live: un libro compartido lo cambia otra persona, y no hay changes que
// lo diga (migrations/011).

type progressDTO struct {
	Location string    `json:"location" jsonschema:"el sitio exacto, un EPUB CFI como lo guarda la web"`
	Fraction float32   `json:"fraction" jsonschema:"de 0 a 1"`
	Label    string    `json:"label,omitempty" jsonschema:"el capítulo, o «pág. 3 de 40»"`
	DeviceID string    `json:"device_id" jsonschema:"el dispositivo donde se leyó"`
	Device   string    `json:"device" jsonschema:"y su nombre"`
	At       time.Time `json:"at"`
}

type bookDTO struct {
	ID          string       `json:"id"`
	Title       string       `json:"title"`
	Authors     []string     `json:"authors"`
	Series      string       `json:"series,omitempty"`
	SeriesIndex *float32     `json:"series_index,omitempty"`
	Format      string       `json:"format" jsonschema:"epub, pdf, mobi, azw3, fb2, fbz o cbz"`
	SizeBytes   int64        `json:"size_bytes"`
	SHA256      string       `json:"sha256" jsonschema:"la huella del fichero, que no cambia nunca"`
	Cover       string       `json:"cover,omitempty" jsonschema:"cambia cuando puede haber otra portada; falta si no tiene"`
	Status      string       `json:"status" jsonschema:"pending (pendiente), reading (leyendo) o read (leído)"`
	Progress    *progressDTO `json:"progress,omitempty" jsonschema:"la lectura más reciente en cualquiera de sus dispositivos; falta si no lo ha abierto"`
	AddedAt     time.Time    `json:"added_at"`
	Path        string       `json:"path" jsonschema:"su página en la web"`
}

type detailDTO struct {
	bookDTO
	Description string   `json:"description,omitempty"`
	Genres      []string `json:"genres"`
	Publisher   string   `json:"publisher,omitempty"`
	Published   string   `json:"published,omitempty" jsonschema:"como venga en el libro: un año o una fecha"`
	Language    string   `json:"language,omitempty"`
	Shared      bool     `json:"shared" jsonschema:"lo ven también las demás cuentas"`
}

type chapterDTO struct {
	Number float32 `json:"number"`
	Title  string  `json:"title,omitempty"`
}

type seriesDTO struct {
	Title    string      `json:"title"`
	Source   string      `json:"source" jsonschema:"la web de origen"`
	LastRead *float32    `json:"last_read,omitempty" jsonschema:"el último capítulo leído; falta si no ha empezado"`
	Next     *chapterDTO `json:"next,omitempty" jsonschema:"el siguiente sin leer; falta si está al día"`
	Unread   int         `json:"unread" jsonschema:"capítulos sin leer"`
	LatestAt *time.Time  `json:"latest_at,omitempty" jsonschema:"cuándo salió el último"`
	Path     string      `json:"path" jsonschema:"su página en la web, donde se lee"`
}

type (
	libraryOut struct {
		Reading []bookDTO   `json:"reading" jsonschema:"lo que está leyendo, lo último primero; 20 como mucho"`
		Series  []seriesDTO `json:"series" jsonschema:"las series que sigue, primero las que tienen algo que seguir leyendo; 200 como mucho"`
	}
	listIn struct {
		ops.PageIn
	}
	idAPI struct {
		ID string `json:"id"`
	}
	detailOut struct {
		Book detailDTO `json:"book"`
	}
	// bookOut va sin libro si ya no está o ya no lo ve: lo que se apuntó sin red no tiene dónde ir,
	// y no hay nada que repetir.
	bookOut struct {
		Book *bookDTO `json:"book,omitempty" jsonschema:"cómo queda; falta si ese libro ya no está"`
	}
	saveIn struct {
		ID       string    `json:"id" jsonschema:"el del libro"`
		Location string    `json:"location" jsonschema:"epubcfi(…), 2000 letras como mucho"`
		Fraction float32   `json:"fraction" jsonschema:"de 0 a 1"`
		Label    string    `json:"label,omitempty" jsonschema:"el capítulo, o «pág. 3 de 40»"`
		DeviceID string    `json:"device_id" jsonschema:"uno al azar que el móvil guarda; 64 letras como mucho"`
		Device   string    `json:"device" jsonschema:"el nombre que se enseña en los demás"`
		At       time.Time `json:"at" jsonschema:"cuándo se leyó, no cuándo se manda"`
	}
	markIn struct {
		ID     string    `json:"id"`
		Status string    `json:"status" jsonschema:"pending, reading o read"`
		At     time.Time `json:"at" jsonschema:"cuándo se marcó, no cuándo se manda"`
	}
)

const (
	maxReading = 20
	maxSeries  = 200
	webPath    = "/libros/#/"
)

// apiStatus une el estado guardado con el de la API.
var apiStatus = map[string]string{"pendiente": "pending", "leyendo": "reading", "leido": "read"}

// reCFI es lo único que entiende el lector de la web: con otra cosa abre por el principio, y
// desde ahí guarda, así que se perdería el sitio.
var reCFI = regexp.MustCompile(`^epubcfi\(/[^\x00-\x1f]+\)$`)

func text(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func bookOf(b Book) bookDTO {
	d := bookDTO{ID: b.UID, Title: b.Title, Authors: b.Authors, Series: text(b.Series), SeriesIndex: b.SeriesIndex, Format: b.Format,
		SizeBytes: b.Size, SHA256: b.SHA256, Status: apiStatus[b.Status], AddedAt: b.AddedAt.UTC(), Path: webPath + "libros/" + strconv.FormatInt(b.ID, 10)}
	if b.HasCover {
		d.Cover = strconv.FormatInt(b.UpdatedAt.UnixMilli(), 36)
	}
	if p := b.Last; p != nil {
		d.Progress = &progressDTO{p.Location, p.Fraction, text(p.Label), p.DeviceID, p.DeviceName, p.UpdatedAt.UTC()}
	}
	return d
}

func booksOf(books []Book) []bookDTO {
	out := make([]bookDTO, len(books))
	for i, b := range books {
		out[i] = bookOf(b)
	}
	return out
}

func seriesOf(s Series) seriesDTO {
	d := seriesDTO{Title: s.Title, Source: s.Source, LastRead: s.LastRead, Unread: s.Unread, Path: webPath + "comics/" + strconv.FormatInt(s.ID, 10)}
	if s.LatestAt != nil {
		at := s.LatestAt.UTC()
		d.LatestAt = &at
	}
	if s.Next != nil {
		d.Next = &chapterDTO{s.Next.Number, s.Next.Title}
	}
	return d
}

type operations struct {
	store  store
	series seriesStore
}

// in son los mismos, dentro de la transacción.
func (o operations) in(c *ops.Call) operations {
	o.store.db, o.series.db = c.Tx, c.Tx
	return o
}

// describe da el OpenAPI, sin base de datos ni nada en marcha.
func describe() ([]byte, error) {
	return newOps(&app.Env{Name: "libros", Title: "Libros"}, store{}, seriesStore{}, nil).OpenAPI()
}

func newOps(env *app.Env, st store, series seriesStore, now func() time.Time) *ops.Registry {
	r := ops.New(env, now, nil)
	o := operations{st, series}
	const id = "019b5a60-7c1e-7d44-9f0a-3b1c5e7a9d21"
	at := time.Date(2026, 1, 15, 21, 30, 0, 0, time.UTC)
	ops.Add(r, ops.Op[ops.Empty, libraryOut]{ID: "library.get", Title: "Ver lo que se está leyendo", Kind: ops.Query, Live: true,
		Doc: "Los libros que está leyendo y las series de cómic que sigue, con por dónde va en cada cosa", Handle: o.library})
	ops.Add(r, ops.Op[listIn, ops.Page[bookDTO]]{ID: "book.list", Title: "Ver la biblioteca", Kind: ops.Query, Live: true,
		Doc: "Los libros que puede ver, suyos y compartidos, del último añadido al primero", Handle: o.list})
	ops.Add(r, ops.Op[idAPI, detailOut]{ID: "book.get", Title: "Ver un libro", Kind: ops.Query, Live: true,
		Doc: "La ficha de un libro, con su sinopsis", Example: idAPI{id}, Handle: o.get})
	ops.Add(r, ops.Op[markIn, bookOut]{ID: "book.mark", Title: "Cambiar el estado de un libro", Kind: ops.Command,
		Doc:     "Lo marca como pendiente, leyendo o leído a esa hora. Si después se puso otro, gana ese",
		Example: markIn{id, "read", at}, Handle: o.mark})
	ops.Add(r, ops.Op[saveIn, bookOut]{ID: "progress.save", Title: "Guardar por dónde se va", Kind: ops.Command,
		Doc:     "Apunta por dónde iba este dispositivo a esa hora. Gana la lectura más reciente, llegue cuando llegue, y es la que devuelve",
		Example: saveIn{id, "epubcfi(/6/8!/4/2/6,/1:0,/3:120)", 0.42, "Capítulo 3", "3f6c0f1e-movil", "Mi móvil", at}, Handle: o.save})
	return r
}

func (o operations) library(ctx context.Context, c *ops.Call, _ ops.Empty) (out libraryOut, err error) {
	o = o.in(c)
	books, err := o.store.list(ctx, c.Who, listQuery{Status: "leyendo", Sort: "recent", Limit: maxReading})
	if err != nil {
		return out, err
	}
	series, err := o.series.followed(ctx, c.Who)
	out = libraryOut{booksOf(books), []seriesDTO{}}
	for _, s := range series[:min(len(series), maxSeries)] {
		out.Series = append(out.Series, seriesOf(s))
	}
	return out, err
}

func (o operations) list(ctx context.Context, c *ops.Call, in listIn) (out ops.Page[bookDTO], err error) {
	// El cursor es el número del último, que ya va en path, y no el cifrado del motor: ese cambia
	// cada vez, y con él el ETag.
	var before int64
	if in.Cursor != "" {
		if before, err = strconv.ParseInt(in.Cursor, 10, 64); err != nil || before <= 0 {
			return out, ops.Invalid("cursor", "Esa página ya no vale: empieza otra vez.")
		}
	}
	books, err := o.in(c).store.page(ctx, c.Who, before, in.Size()+1)
	if err != nil {
		return out, err
	}
	if len(books) > in.Size() {
		books = books[:in.Size()]
		out.NextCursor = strconv.FormatInt(books[in.Size()-1].ID, 10)
	}
	out.Items = booksOf(books)
	return out, err
}

func (o operations) get(ctx context.Context, c *ops.Call, in idAPI) (detailOut, error) {
	b, err := o.in(c).store.getUID(ctx, c.Who, in.ID)
	if err != nil {
		return detailOut{}, opError(err)
	}
	return detailOut{detailDTO{bookOf(b), text(b.Description), append([]string{}, b.Genres...), text(b.Publisher), text(b.Published), text(b.Language),
		b.Visibility == "compartido"}}, nil
}

func (o operations) mark(ctx context.Context, c *ops.Call, in markIn) (bookOut, error) {
	status := ""
	for own, api := range apiStatus {
		if api == in.Status {
			status = own
		}
	}
	if status == "" {
		return bookOut{}, ops.Invalid("status", "El estado es pending, reading o read.")
	}
	return o.in(c).change(ctx, c, in.ID, func(st store, b Book) error {
		return st.setStatusAt(ctx, c.Who, b.ID, status, notAhead(in.At, c.Now), false)
	})
}

func (o operations) save(ctx context.Context, c *ops.Call, in saveIn) (bookOut, error) {
	if !reCFI.MatchString(in.Location) {
		return bookOut{}, ops.Invalid("location", "El sitio del libro tiene que ser un EPUB CFI.")
	}
	p, err := progressIn{in.DeviceID, in.Device, in.Location, in.Fraction, in.Label, in.At}.check(c.Now)
	if err != nil {
		return bookOut{}, opError(err)
	}
	return o.in(c).change(ctx, c, in.ID, func(st store, b Book) error {
		_, err := st.saveProgress(ctx, c.Who, b.ID, p)
		return err
	})
}

// change cambia un libro y dice cómo queda. Si ya no está, no hay nada que cambiar.
func (o operations) change(ctx context.Context, c *ops.Call, uid string, do func(store, Book) error) (bookOut, error) {
	b, err := o.store.getUID(ctx, c.Who, uid)
	if errors.Is(err, errNotFound) {
		return bookOut{}, nil
	}
	if err == nil {
		err = do(o.store, b)
	}
	if err == nil {
		b, err = o.store.getUID(ctx, c.Who, uid)
	}
	if err != nil {
		return bookOut{}, opError(err)
	}
	d := bookOf(b)
	return bookOut{&d}, nil
}

// opError dice los errores de aquí como los entiende el motor.
func opError(err error) error {
	if errors.Is(err, errNotFound) {
		return app.ErrNotFound
	}
	if own, ok := errors.AsType[badRequest](err); ok {
		return app.Bad(own.msg)
	}
	return err
}

// addFiles son los ficheros de la API (internal/gateway/api_ficheros.go): el libro, por trozos si
// se pide, y su portada.
func addFiles(mux *http.ServeMux, reg *ops.Registry, a *api) {
	add := func(what string, give func(http.ResponseWriter, *http.Request, Book) error) {
		mux.HandleFunc("GET /api/v1/file/"+what+"/{id}", func(w http.ResponseWriter, r *http.Request) {
			who, b, err := app.User(r), Book{}, errNotFound
			if who.IsUser() {
				b, err = a.store.getUID(r.Context(), who, r.PathValue("id"))
			}
			if err == nil {
				w.Header().Set("Cache-Control", "private, no-cache") // la dirección no dice qué portada es
				err = give(w, r, b)
			}
			if err != nil {
				reg.Fail(w, r, "file/"+what, opError(err))
			}
		})
	}
	add("book", a.serveBook)
	add("cover", a.serveCover)
}
