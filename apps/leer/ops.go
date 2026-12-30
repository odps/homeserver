package leer

import (
	"context"
	"errors"
	"time"

	"homeserver/platform/app"
	"homeserver/platform/ops"
)

// Lo que usa la app del móvil (platform/ops): guardar un enlace y saber cuáles están ya (también
// desde sus Noticias), la lista, el texto para leerlo sin red, y marcar, archivar y quitar. Sin
// tools: el asistente tiene las suyas (mcp.go).

// itemDTO es una fila de la lista.
type itemDTO struct {
	ID       string    `json:"id"`
	Rev      int64     `json:"rev"`
	Title    string    `json:"title"`
	Site     string    `json:"site"`
	URL      string    `json:"url" jsonschema:"la del original, para abrirlo o compartirlo; https o http"`
	State    string    `json:"state" jsonschema:"queued (aún se está bajando), ready (hay texto) o failed (no se ha podido leer)"`
	Error    string    `json:"error,omitempty" jsonschema:"por qué no se ha podido leer, para enseñarlo"`
	Minutes  int       `json:"minutes,omitzero"`
	Excerpt  string    `json:"excerpt,omitempty"`
	SavedAt  time.Time `json:"saved_at"`
	TextAt   time.Time `json:"text_at,omitzero" jsonschema:"cuándo se bajó el texto; si no cambia, el texto es el mismo. Solo si lo hay"`
	Read     bool      `json:"read"`
	Archived bool      `json:"archived"`
}

func itemDTOOf(a article) itemDTO {
	d := itemDTO{ID: a.UID, Rev: a.Rev, Title: a.title(), Site: a.site(), URL: a.original(), State: "queued",
		Minutes: a.Minutes, Excerpt: oneLine(a.Excerpt, 180), SavedAt: a.Created.UTC(), Read: a.Read, Archived: a.Archived}
	switch a.State {
	case stateOK:
		d.State, d.TextAt = "ready", a.Fetched.UTC()
	case stateError:
		d.State, d.Error = "failed", a.Err
	}
	return d
}

// articleDTO es la fila con su texto.
type articleDTO struct {
	itemDTO
	Author    string     `json:"author,omitempty"`
	Published string     `json:"published,omitempty" jsonschema:"AAAA-MM-DD"`
	Lang      string     `json:"lang" jsonschema:"el idioma del texto: es, en-GB…"`
	Truncated bool       `json:"truncated" jsonschema:"era más largo de lo que se guarda"`
	Blocks    []blockDTO `json:"blocks" jsonschema:"el texto, por trozos; vacío si aún no lo hay"`
}

// blockDTO es un trozo del texto. Es texto plano: nada de HTML que haya que limpiar.
type blockDTO struct {
	Type  string   `json:"type" jsonschema:"p, h2, h3, ul, ol, quote, pre o caption"`
	Text  string   `json:"text,omitempty" jsonschema:"texto plano, con sus saltos de línea"`
	Items []string `json:"items,omitempty" jsonschema:"los elementos de ul y ol"`
}

// blockTypes son los que se guardan con otro nombre (block.Kind).
var blockTypes = map[string]string{"cita": "quote", "pie": "caption"}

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
	itemsIn struct {
		Archived bool `json:"archived,omitempty" jsonschema:"los archivados; sin él, los pendientes"`
		ops.PageIn
	}
	itemsOut struct {
		ops.Page[itemDTO]
		Unread int `json:"unread" jsonschema:"los pendientes sin leer, contando los de las demás páginas"`
	}
	uidIn struct {
		ID string `json:"id"`
	}
	articleRes struct {
		Item articleDTO `json:"item"`
	}
	stateIn struct {
		ID       string    `json:"id"`
		At       time.Time `json:"at" jsonschema:"cuándo se tocó, no cuándo se manda"`
		Read     *bool     `json:"read,omitempty"`
		Archived *bool     `json:"archived,omitempty" jsonschema:"true lo archiva y, si no se dice read, lo da por leído; false lo devuelve a pendientes"`
	}
	stateOut struct {
		Item *itemDTO `json:"item,omitempty" jsonschema:"falta si ya no está"`
	}
)

type operations struct{ svc *service }

// describe da el OpenAPI, sin base de datos ni nada en marcha.
func describe() ([]byte, error) {
	return newOps(&app.Env{Name: "leer", Title: "Leer después"}, &service{}).OpenAPI()
}

func newOps(env *app.Env, svc *service) *ops.Registry {
	r := ops.New(env, svc.now, nil)
	svc.store.write = r.Write
	o := &operations{svc}
	const id = "019b5a60-1111-7000-8000-000000000001"
	at := time.Date(2026, 11, 8, 9, 0, 0, 0, time.UTC)
	yes := true
	ops.Add(r, ops.Op[newItemIn, newItemOut]{ID: "item.save", Title: "Guardar un enlace", Kind: ops.Command,
		Doc:     "Guarda un enlace para leerlo después. La página se descarga luego: no hay que esperar",
		Example: newItemIn{"https://medio.example/noticia", "Una noticia de ejemplo"}, Handle: o.save})
	ops.Add(r, ops.Op[savedIn, savedOut]{ID: "item.saved", Title: "Ver cuáles están guardados", Kind: ops.Query, Live: true,
		Doc: "Cuáles de esos enlaces están ya en sus pendientes", Example: savedIn{[]string{"https://medio.example/noticia"}}, Handle: o.saved})
	ops.Add(r, ops.Op[itemsIn, itemsOut]{ID: "item.list", Title: "Ver lo guardado", Kind: ops.Query,
		Doc: "Los artículos pendientes, o los archivados, del más nuevo al más viejo", Example: itemsIn{}, Handle: o.list})
	ops.Add(r, ops.Op[uidIn, articleRes]{ID: "item.get", Title: "Leer un artículo", Kind: ops.Query,
		Doc: "Un artículo con su texto limpio. No lo marca como leído", Example: uidIn{id}, Handle: o.get})
	ops.Add(r, ops.Op[stateIn, stateOut]{ID: "item.mark", Title: "Marcar o archivar un artículo", Kind: ops.Command,
		Doc:     "Deja un artículo leído o sin leer, archivado o en pendientes. Lo que no se manda no se toca",
		Example: stateIn{id, at, &yes, &yes}, Handle: o.mark})
	ops.Add(r, ops.Op[uidIn, ops.Empty]{ID: "item.delete", Title: "Quitar un artículo", Kind: ops.Destructive,
		Doc: "Borra un artículo guardado. No se puede deshacer", Example: uidIn{id}, Handle: o.delete})
	return r
}

// save, a diferencia de lo que manda otra app (saveLater), da de alta a quien nunca ha
// entrado: aquí ha entrado con su cuenta.
func (o *operations) save(ctx context.Context, c *ops.Call, in newItemIn) (newItemOut, error) {
	st := o.svc.store.in(c.Tx)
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
	st := o.svc.store.in(c.Tx)
	list, err := o.svc.pending(ctx, st, c.Owner(), in.URLs)
	return savedOut{list}, err
}

func (o *operations) list(ctx context.Context, c *ops.Call, in itemsIn) (out itemsOut, err error) {
	st, scope := o.svc.store.in(c.Tx), listPending
	if in.Archived {
		scope = listArchive
	}
	var after position
	if err := c.OpenCursor(in.Cursor, scope, &after); err != nil {
		return out, err
	}
	n, err := st.counts(ctx, c.Owner())
	if err != nil {
		return out, err
	}
	list, err := st.page(ctx, c.Owner(), in.Archived, after, in.Size()+1)
	if err != nil {
		return out, err
	}
	out.Unread = n.Unread
	if len(list) > in.Size() {
		list = list[:in.Size()]
		last := list[len(list)-1]
		if out.NextCursor, err = c.NextCursor(scope, position{last.Created, last.ID}); err != nil {
			return out, err
		}
	}
	for _, a := range list {
		out.Items = append(out.Items, itemDTOOf(a))
	}
	return out, nil
}

func (o *operations) get(ctx context.Context, c *ops.Call, in uidIn) (articleRes, error) {
	st := o.svc.store.in(c.Tx)
	a, err := st.getUID(ctx, c.Owner(), in.ID)
	if errors.Is(err, errNotFound) {
		return articleRes{}, app.ErrNotFound
	} else if err != nil {
		return articleRes{}, err
	}
	blocks, err := st.body(ctx, c.Owner(), a.ID)
	if err != nil {
		return articleRes{}, err
	}
	d := articleDTO{itemDTO: itemDTOOf(a), Author: a.Author, Published: a.Published, Lang: langTag(a.Lang), Truncated: a.Truncated}
	for _, b := range blocks {
		kind, ok := blockTypes[b.Kind]
		if !ok {
			kind = b.Kind
		}
		d.Blocks = append(d.Blocks, blockDTO{kind, b.Text, b.Items})
	}
	return articleRes{d}, nil
}

// mark puede llegar horas después de haberlo tocado. Si mientras tanto se ha borrado, no hay
// nada que marcar, y no es un error.
func (o *operations) mark(ctx context.Context, c *ops.Call, in stateIn) (stateOut, error) {
	if in.Read == nil && in.Archived == nil {
		return stateOut{}, ops.Invalid("", "Falta decir qué cambiar: «read» o «archived».")
	}
	st := o.svc.store.in(c.Tx)
	a, err := st.getUID(ctx, c.Owner(), in.ID)
	if errors.Is(err, errNotFound) {
		return stateOut{}, nil
	} else if err != nil {
		return stateOut{}, err
	}
	at := in.At
	if at.Before(a.Created) {
		at = a.Created
	}
	if at.After(c.Now) {
		at = c.Now
	}
	if a, err = o.svc.markIn(ctx, st, c.Owner(), a.ID, flags{Read: in.Read, Archived: in.Archived}, at); err != nil {
		return stateOut{}, err
	}
	d := itemDTOOf(a)
	return stateOut{&d}, nil
}

func (o *operations) delete(ctx context.Context, c *ops.Call, in uidIn) (ops.Empty, error) {
	st := o.svc.store.in(c.Tx)
	a, err := st.getUID(ctx, c.Owner(), in.ID)
	if err == nil {
		err = st.delete(ctx, c.Owner(), a.ID)
	}
	if errors.Is(err, errNotFound) {
		return ops.Empty{}, nil
	}
	c.After(func() { o.svc.forgetTags(c.Owner()) })
	return ops.Empty{}, err
}
