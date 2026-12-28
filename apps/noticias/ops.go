package noticias

import (
	"context"
	"errors"
	"time"

	"homeserver/platform/app"
	"homeserver/platform/ops"
)

// Lo que usa la app del móvil (platform/ops): el digest, el archivo y marcar lo leído. Sin
// tools: el asistente tiene las suyas (mcp.go). Los campos y sus valores van en inglés, como
// en toda la API.

type digestDTO struct {
	Day       string       `json:"day"`
	CreatedAt time.Time    `json:"created_at"`
	Summary   []summaryDTO `json:"summary" jsonschema:"el resumen del día; vacío si no lo hay"`
	Sections  []sectionDTO `json:"sections"`
	AllRead   bool         `json:"all_read" jsonschema:"está vacío porque lo que hay ya se leyó otro día"`
}

type summaryDTO struct {
	Title string   `json:"title" jsonschema:"puede ir vacío"`
	Lines []string `json:"lines"`
}

type sectionDTO struct {
	Title string    `json:"title"`
	Kind  string    `json:"kind" jsonschema:"spain, world, topic (una categoría), interest (un interés suyo) o network (en el orden de una red); vacío en alguno antiguo"`
	Items []itemDTO `json:"items"`
}

type itemDTO struct {
	Title       string    `json:"title"`
	Link        string    `json:"link"`
	Source      string    `json:"source" jsonschema:"el medio"`
	Excerpt     string    `json:"excerpt,omitempty"`
	PublishedAt time.Time `json:"published_at"`
	Others      []string  `json:"others,omitempty" jsonschema:"los otros medios que la cuentan"`
	Read        bool      `json:"read"`
}

type dayDTO struct {
	Day   string `json:"day"`
	Items int    `json:"items" jsonschema:"cuántas noticias tiene"`
	Read  int    `json:"read" jsonschema:"cuántas ha leído"`
}

type (
	digestIn struct {
		Day string `json:"day,omitempty" jsonschema:"AAAA-MM-DD; sin él, hoy en Madrid"`
	}
	daysOut struct {
		Days []dayDTO `json:"days" jsonschema:"del más nuevo al más viejo, 60 como mucho"`
	}
	markIO struct {
		Day  string `json:"day" jsonschema:"el día del digest, AAAA-MM-DD"`
		Link string `json:"link" jsonschema:"el enlace de la noticia, como sale en ese digest"`
		Read bool   `json:"read"`
	}
)

// kindNames une la clase guardada de una sección con la de la API.
var kindNames = map[string]string{"espana": "spain", "mundo": "world", "tema": "topic", "interes": "interest", "red": "network"}

func apiTime(t time.Time) time.Time { return t.UTC().Truncate(time.Second) }

func digestOf(d digest, read map[string]bool) digestDTO {
	out := digestDTO{Day: d.Day, CreatedAt: apiTime(d.Created), Summary: []summaryDTO{}, Sections: []sectionDTO{}, AllRead: d.AllRead}
	for _, b := range d.Blocks {
		out.Summary = append(out.Summary, summaryDTO{b.Title, append([]string{}, b.Lines...)})
	}
	if len(d.Blocks) == 0 && d.Summary != "" {
		out.Summary = append(out.Summary, summaryDTO{Lines: []string{d.Summary}})
	}
	for _, s := range d.Sections {
		sec := sectionDTO{s.Title, kindNames[s.Kind], []itemDTO{}}
		for _, it := range s.Items {
			sec.Items = append(sec.Items, itemDTO{it.Title, it.Link, it.Source, it.Summary, apiTime(it.Time), it.Others, read[it.Link]})
		}
		out.Sections = append(out.Sections, sec)
	}
	return out
}

type operations struct{ svc *service }

// describe da el OpenAPI, sin base de datos ni nada en marcha.
func describe() ([]byte, error) {
	return newOps(&app.Env{Name: "noticias", Title: "Noticias"}, &service{}).OpenAPI()
}

func newOps(env *app.Env, svc *service) *ops.Registry {
	// Como en la web, a quien entra por primera vez se le da de alta: sin su fila no se le
	// prepara digest.
	r := ops.New(env, func() time.Time { return svc.now() }, func(ctx context.Context, owner string) error { return svc.store.ensureUser(ctx, owner) })
	o := &operations{svc}
	ops.Add(r, ops.Op[digestIn, digestDTO]{ID: "digest.get", Title: "Ver el digest de un día", Kind: ops.Query, Live: true,
		Doc:    "El digest de un día. El de hoy, si aún no está preparado, se compone en el momento con lo último, sin resumen",
		Handle: o.digest})
	ops.Add(r, ops.Op[ops.Empty, daysOut]{ID: "digest.list", Title: "Ver el archivo", Kind: ops.Query, Live: true,
		Doc: "Los días que tienen digest guardado, con cuántas noticias tiene cada uno y cuántas ha leído", Handle: o.days})
	ops.Add(r, ops.Op[markIO, markIO]{ID: "item.mark", Title: "Marcar una noticia", Kind: ops.Command,
		Doc:     "Marca una noticia de un digest suyo como leída o como no leída, en todos los medios que la cuentan. Repetirlo no cambia nada",
		Example: markIO{"2026-01-15", "https://medio.example/noticia", true}, Handle: o.mark})
	return r
}

func (o *operations) digest(ctx context.Context, c *ops.Call, in digestIn) (digestDTO, error) {
	st := o.svc.store.in(c.Tx)
	d, err := st.dayDigest(ctx, c.Owner(), in.Day, c.Now)
	if err != nil {
		return digestDTO{}, err
	}
	read, err := st.readLinks(ctx, c.Owner(), d)
	return digestOf(d, read), err
}

// dayDigest es el digest de un día: el guardado o, si es el de hoy y aún no está, uno
// compuesto en el momento.
func (s store) dayDigest(ctx context.Context, user, day string, now time.Time) (digest, error) {
	if day != "" {
		if _, err := time.Parse(time.DateOnly, day); err != nil {
			return digest{}, ops.Invalid("day", "La fecha va como AAAA-MM-DD.")
		}
	}
	if day == "" || day == now.In(madrid).Format(time.DateOnly) {
		return s.ownDigest(ctx, user, now)
	}
	d, err := s.digest(ctx, user, day)
	if errors.Is(err, errNotFound) {
		err = app.ErrNotFound
	}
	return d, err
}

func (o *operations) days(ctx context.Context, c *ops.Call, _ ops.Empty) (daysOut, error) {
	st, out := o.svc.store.in(c.Tx), daysOut{Days: []dayDTO{}}
	list, err := st.digests(ctx, c.Owner(), keepDays)
	if err != nil {
		return out, err
	}
	read, err := st.readAll(ctx, c.Owner())
	for _, d := range list {
		out.Days = append(out.Days, dayDTO{d.Day, len(d.links()), len(st.readIn(d, read))})
	}
	return out, err
}

func (o *operations) mark(ctx context.Context, c *ops.Call, in markIO) (markIO, error) {
	if in.Day == "" {
		return in, ops.Invalid("day", "Falta el día.")
	}
	st := o.svc.store.in(c.Tx)
	// También la de un digest de hoy que aún no está guardado: es el que le enseña digest.get.
	d, err := st.dayDigest(ctx, c.Owner(), in.Day, c.Now)
	if err != nil {
		return in, err
	}
	sec, n, err := d.find(in.Link)
	if err != nil {
		return in, app.ErrNotFound
	}
	return in, st.setRead(ctx, c.Owner(), d.group(d.Sections[sec].Items[n].Link), in.Read, c.Now)
}
