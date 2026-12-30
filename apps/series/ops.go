package series

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"homeserver/platform/app"
	"homeserver/platform/fmtes"
	"homeserver/platform/ops"
)

// Lo que usa la app del móvil (platform/ops): qué toca ver, marcar capítulos y cambiar el
// estado de una serie. Sin tools: el asistente tiene las suyas (mcp.go). Buscar y seguir una
// nueva se quedan en la web: hay que preguntar a TVmaze, y una operación es una transacción.
//
// Las dos consultas son Live: los capítulos los cambia la puesta al día, que no sale en changes.

type (
	episodeDTO struct {
		ID      int64  `json:"id" jsonschema:"el de TVmaze"`
		Season  int    `json:"season"`
		Number  int    `json:"number" jsonschema:"dentro de su temporada; el 1 es un estreno"`
		Name    string `json:"name,omitempty"`
		Day     string `json:"day,omitempty" jsonschema:"AAAA-MM-DD en que sale, en Madrid; falta si aún no se sabe"`
		At      string `json:"at,omitempty" jsonschema:"el instante, en UTC, si se sabe la hora. Ha salido si at ya ha pasado o, sin at, si day es hoy o antes"`
		Watched bool   `json:"watched"`
	}
	showDTO struct {
		ID           string       `json:"id"`
		Rev          int64        `json:"rev"`
		Name         string       `json:"name"`
		State        string       `json:"state" jsonschema:"el de la persona: watching, pending (quiere verla), paused, done o abandoned"`
		Status       string       `json:"status,omitempty" jsonschema:"el de la serie: running, ended, undecided (no se sabe si sigue) o development"`
		Rating       int          `json:"rating,omitzero" jsonschema:"de 1 a 5; falta sin valorar"`
		Poster       string       `json:"poster,omitempty" jsonschema:"qué cartel es: cambia con él; falta si no tiene. El cartel, en GET file/poster/<id>"`
		WatchedCount int          `json:"watched_count" jsonschema:"capítulos vistos"`
		AiredCount   int          `json:"aired_count" jsonschema:"los que han salido"`
		LeftCount    int          `json:"left_count" jsonschema:"los que han salido y no ha visto"`
		Next         []episodeDTO `json:"next" jsonschema:"los 10 primeros sin ver que tienen fecha, en orden; los últimos pueden no haber salido"`
	}
	upcomingDTO struct {
		ShowID  string     `json:"show_id"`
		Episode episodeDTO `json:"episode"`
	}
	showListOut struct {
		Shows    []showDTO     `json:"shows" jsonschema:"todas las que sigue, por nombre"`
		Upcoming []upcomingDTO `json:"upcoming" jsonschema:"lo que sale de hoy a dentro de 6 días y los estrenos de temporada de los próximos 90, en orden; sin las abandonadas"`
	}

	showGetIn struct {
		ID string `json:"id"`
	}
	showDetailDTO struct {
		showDTO
		Network    string   `json:"network,omitempty"`
		Genres     []string `json:"genres,omitempty"`
		Language   string   `json:"language,omitempty"`
		Premiered  string   `json:"premiered,omitempty" jsonschema:"AAAA-MM-DD"`
		Ended      string   `json:"ended,omitempty" jsonschema:"AAAA-MM-DD"`
		RuntimeMin int      `json:"runtime_min,omitzero"`
		Summary    string   `json:"summary,omitempty"`
		Note       string   `json:"note,omitempty" jsonschema:"la de la persona"`
		URL        string   `json:"url,omitempty" jsonschema:"su página en TVmaze, que hay que citar"`
	}
	showGetOut struct {
		Show     showDetailDTO `json:"show"`
		Episodes []episodeDTO  `json:"episodes" jsonschema:"todos, por temporada y número; 3000 como mucho"`
	}

	showMarkIn struct {
		ID         string  `json:"id"`
		EpisodeIDs []int64 `json:"episode_ids" jsonschema:"de 1 a 3000; los que la serie ya no tenga no cuentan"`
		Watched    bool    `json:"watched" jsonschema:"cómo quedan: true, vistos; false, sin ver"`
	}
	showStateIn struct {
		ID    string `json:"id"`
		State string `json:"state" jsonschema:"watching, pending, paused, done o abandoned"`
	}
	changedOut struct {
		Show *showDTO `json:"show,omitempty" jsonschema:"cómo queda; falta si ya no la sigue"`
	}
)

const (
	nextEpisodes = 10   // con lo que se sigue marcando sin red
	maxMarked    = 3000 // los capítulos que se guardan de una serie (convert)
	weekDays     = 7
	returnDays   = 90
)

// Los estados, como salen por la API.
var stateNames = map[string]string{stateWatching: "watching", statePending: "pending", statePaused: "paused", stateDone: "done", stateAbandoned: "abandoned"}

var statusNames = map[string]string{"Running": "running", "Ended": "ended", "To Be Determined": "undecided", "In Development": "development"}

type operations struct{ svc *service }

// describe da el OpenAPI, sin base de datos ni nada en marcha.
func describe() ([]byte, error) {
	return newOps(&app.Env{Name: "series", Title: "Series y pelis"}, &service{}).OpenAPI()
}

func newOps(env *app.Env, svc *service) *ops.Registry {
	r := ops.New(env, svc.now, nil)
	o := &operations{svc}
	const id = "019b5a60-3f1c-7d2a-8a51-0c5f2b7e9d10"
	ops.Add(r, ops.Op[ops.Empty, showListOut]{ID: "show.list", Title: "Qué toca ver", Kind: ops.Query, Live: true,
		Doc: "Las series que sigue, con lo siguiente que le toca de cada una, y lo que sale estos días", Handle: o.list})
	ops.Add(r, ops.Op[showGetIn, showGetOut]{ID: "show.get", Title: "Ver una serie", Kind: ops.Query, Live: true,
		Doc: "La ficha de una serie que sigue, con todos sus capítulos", Example: showGetIn{id}, Handle: o.get})
	ops.Add(r, ops.Op[showMarkIn, changedOut]{ID: "show.mark", Title: "Marcar capítulos", Kind: ops.Command,
		Doc:     "Deja unos capítulos como vistos o sin ver. Al marcar, una serie pendiente pasa a watching, y una acabada que ya ha visto entera, a done",
		Example: showMarkIn{id, []int64{50102}, true}, Handle: o.mark})
	ops.Add(r, ops.Op[showStateIn, changedOut]{ID: "show.state", Title: "Cambiar el estado de una serie", Kind: ops.Command,
		Doc: "Cambia el estado de una serie que sigue, y nada más: ni la valoración, ni la nota, ni lo visto", Example: showStateIn{id, "paused"}, Handle: o.state})
	return r
}

func episodeOf(e episode, watched bool) episodeDTO {
	d := episodeDTO{ID: e.ID, Season: e.Season, Number: e.Number, Name: e.Name, Watched: watched}
	if day := e.day(); !day.IsZero() {
		d.Day = fmtes.ISODay(day)
	}
	if e.hasTime() {
		d.At = e.At.UTC().Format(time.RFC3339)
	}
	return d
}

func showOf(sv showView) showDTO {
	d := showDTO{ID: sv.UID, Rev: sv.Rev, Name: sv.Show.Name, State: stateNames[sv.State], Status: statusNames[sv.Show.Status], Rating: sv.Rating,
		WatchedCount: sv.Prog.Watched, AiredCount: sv.Prog.Aired, LeftCount: sv.Prog.Left, Next: []episodeDTO{}}
	if sv.HasPoster {
		d.Poster = strconv.FormatUint(uint64(sv.poster), 36)
	}
	for _, e := range sv.Show.Episodes {
		if len(d.Next) == nextEpisodes {
			break
		}
		if !sv.watched[e.ID] && !e.day().IsZero() {
			d.Next = append(d.Next, episodeOf(e, false))
		}
	}
	return d
}

func (o *operations) list(ctx context.Context, c *ops.Call, _ ops.Empty) (showListOut, error) {
	out := showListOut{Shows: []showDTO{}, Upcoming: []upcomingDTO{}}
	v, err := o.svc.in(c).load(ctx, c.Owner())
	if err != nil {
		return out, err
	}
	for _, sv := range v.shows {
		out.Shows = append(out.Shows, showOf(sv))
	}
	week := v.today.Add(weekDays * dayUnit)
	for _, a := range v.week(v.today, v.today.Add(returnDays*dayUnit)) {
		if a.Episode.premiere() || a.Episode.day().Before(week) {
			out.Upcoming = append(out.Upcoming, upcomingDTO{a.View.UID, episodeOf(a.Episode, a.View.watched[a.Episode.ID])})
		}
	}
	return out, nil
}

func (o *operations) get(ctx context.Context, c *ops.Call, in showGetIn) (showGetOut, error) {
	svc := o.svc.in(c)
	id, err := svc.store.followID(ctx, c.Owner(), in.ID)
	if err != nil {
		return showGetOut{}, err
	}
	v, err := svc.load(ctx, c.Owner())
	if err != nil {
		return showGetOut{}, err
	}
	sv, ok := v.show(id)
	if !ok {
		return showGetOut{}, app.ErrNotFound
	}
	sh := sv.Show
	out := showGetOut{Show: showDetailDTO{showDTO: showOf(sv), Network: sh.Network, Genres: sh.Genres, Language: sh.Language,
		Premiered: sh.Premiered, Ended: sh.Ended, RuntimeMin: sh.Runtime, Summary: sh.Summary, Note: sv.Note, URL: sh.URL}, Episodes: []episodeDTO{}}
	for _, e := range sh.Episodes {
		out.Episodes = append(out.Episodes, episodeOf(e, sv.watched[e.ID]))
	}
	return out, nil
}

func (o *operations) mark(ctx context.Context, c *ops.Call, in showMarkIn) (changedOut, error) {
	if n := len(in.EpisodeIDs); n == 0 || n > maxMarked {
		return changedOut{}, ops.Invalid("episode_ids", "Hay que decir qué capítulos: de 1 a 3000.")
	}
	return o.change(ctx, c, in.ID, func(svc *service, id int64) error {
		return svc.markEpisodes(ctx, c.Owner(), id, in.EpisodeIDs, in.Watched)
	})
}

func (o *operations) state(ctx context.Context, c *ops.Call, in showStateIn) (changedOut, error) {
	for state, name := range stateNames {
		if name != in.State {
			continue
		}
		return o.change(ctx, c, in.ID, func(svc *service, id int64) error {
			f, err := svc.store.follow(ctx, c.Owner(), id)
			if err != nil {
				return err
			}
			_, err = svc.setMeta(ctx, c.Owner(), id, state, f.Rating, f.Note)
			return err
		})
	}
	return changedOut{}, ops.Invalid("state", "Ese estado no es válido.")
}

// change cambia una serie y dice cómo queda. Que ya no la siga no es un error: lo que se marcó
// sin red puede llegar después de quitarla en la web.
func (o *operations) change(ctx context.Context, c *ops.Call, uid string, do func(svc *service, id int64) error) (changedOut, error) {
	svc := o.svc.in(c)
	id, err := svc.store.followID(ctx, c.Owner(), uid)
	if errors.Is(err, app.ErrNotFound) {
		return changedOut{}, nil
	}
	if err != nil {
		return changedOut{}, err
	}
	if err := do(svc, id); err != nil {
		return changedOut{}, err
	}
	c.After(o.svc.wake)
	v, err := svc.load(ctx, c.Owner())
	if err != nil {
		return changedOut{}, err
	}
	sv, ok := v.show(id)
	if !ok {
		return changedOut{}, app.ErrNotFound
	}
	d := showOf(sv)
	return changedOut{&d}, nil
}

// addPosters es GET file/poster/<id de la serie> (internal/gateway/api_ficheros.go).
func addPosters(mux *http.ServeMux, svc *service) {
	mux.HandleFunc("GET /api/v1/file/poster/{id}", func(w http.ResponseWriter, r *http.Request) {
		who, id, err := app.User(r), int64(0), error(app.ErrNotFound)
		if who.IsUser() {
			id, err = svc.store.followID(r.Context(), who.User, r.PathValue("id"))
		}
		var img []byte
		if err == nil {
			img, err = svc.store.poster(r.Context(), who.User, id)
		}
		if err != nil {
			svc.reg.Fail(w, r, "file/poster", err)
			return
		}
		h := w.Header()
		h.Set("Content-Type", "image/jpeg")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Cache-Control", "private, no-cache") // la dirección no dice qué cartel es
		h.Set("ETag", fmt.Sprintf(`"%x"`, sha256.Sum256(img)))
		http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(img))
	})
}
