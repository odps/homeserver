package series

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/jackc/pgx/v5"

	"homeserver/platform/apptest"
	"homeserver/platform/db"
	"homeserver/platform/dbtest"
	"homeserver/platform/seal"
)

type obj = map[string]any

const noID = "019b5a60-3f1c-7d2a-8a51-0c5f2b7e9d10"

// op llama a una operación, comprueba el estado y lee la respuesta en out, si no es nil.
func (e *testApp) op(user, op string, in any, want int, out any, header ...string) string {
	e.t.Helper()
	code, _, body := apptest.API(e.t, e.url, user, op, in, header...)
	if code != want {
		e.t.Fatalf("%s: %d, y no %d: %s", op, code, want, body)
	}
	if out != nil {
		if err := json.Unmarshal([]byte(body), out); err != nil {
			e.t.Fatalf("%s: %v en %s", op, err, body)
		}
	}
	return body
}

func (e *testApp) follow(user string, tvmaze int64, state string) follow {
	e.t.Helper()
	f, _, err := e.svc.followShow(e.t.Context(), user, tvmaze, state)
	if err != nil {
		e.t.Fatal(err)
	}
	return f
}

// shows son las de show.list, por nombre.
func (e *testApp) shows(user string) map[string]showDTO {
	e.t.Helper()
	var list showListOut
	e.op(user, "show.list", obj{}, 200, &list)
	out := map[string]showDTO{}
	for _, s := range list.Shows {
		out[s.Name] = s
	}
	return out
}

func ids(list []episodeDTO) (out []int64) {
	for _, e := range list {
		out = append(out, e.ID)
	}
	return out
}

func TestShowList(t *testing.T) {
	e := newTestApp(t)
	e.op("", "show.list", obj{}, 401, nil)
	if body := e.op("ana", "show.list", obj{}, 200, nil); body != `{"shows":[],"upcoming":[]}` {
		t.Fatalf("sin nada: %s", body)
	}
	ej := e.follow("ana", 1001, stateWatching)
	e.follow("ana", 1002, stateAbandoned)
	e.follow("ana", 1003, "")
	e.f1002Returns()
	var list showListOut
	e.op("ana", "show.list", obj{}, 200, &list)
	if len(list.Shows) != 3 {
		t.Fatalf("series: %+v", list.Shows)
	}
	s := list.Shows[1]
	// El 50104 no tiene fecha y no sale; el 50103 aún no se ha emitido.
	if s.ID != ej.UID || s.State != "watching" || s.Status != "running" || s.Poster == "" || s.WatchedCount != 0 || s.AiredCount != 5 || s.LeftCount != 5 ||
		!slices.Equal(ids(s.Next), []int64{50001, 50002, 50003, 50101, 50102, 50103}) {
		t.Errorf("serie: %+v", s)
	}
	if n := s.Next[4]; n.Day != "2026-11-09" || n.At != "2026-11-09T02:00:00Z" || n.Season != 2 || n.Number != 2 || n.Name != "El domingo" {
		t.Errorf("capítulo: %+v", n)
	}
	if o := list.Shows[0]; o.State != "abandoned" || o.Poster != "" || o.Next[0].Day != "2024-03-01" || o.Next[0].At != "" {
		t.Errorf("sin cartel ni horas: %+v", o)
	}
	if f := list.Shows[2]; f.State != "pending" || f.Status != "ended" {
		t.Errorf("acabada: %+v", f)
	}
	upcoming := func(want ...int64) {
		t.Helper()
		var list showListOut
		e.op("ana", "show.list", obj{}, 200, &list)
		var got []int64
		for _, u := range list.Upcoming {
			got = append(got, u.Episode.ID)
		}
		if !slices.Equal(got, want) {
			t.Errorf("próximos: %v, y no %v", got, want)
		}
	}
	upcoming(50102, 50103) // de la abandonada, nada
	other := e.shows("ana")["Otra Serie Inventada"]
	e.op("ana", "show.state", obj{"id": other.ID, "state": "watching"}, 200, nil)
	upcoming(60101, 50102, 50103, 60201) // el 60202, que no es un estreno, no
}

// f1002Returns le pone a la 1002 dos capítulos para dentro de dos meses.
func (e *testApp) f1002Returns() {
	e.t.Helper()
	e.tv.edit(1002, func(m map[string]any) {
		m["updated"] = 1795000000
		emb := m["_embedded"].(map[string]any)
		for i, day := range []string{"2027-01-15", "2027-01-22"} {
			emb["episodes"] = append(emb["episodes"].([]any), map[string]any{"id": 60201 + i, "name": "", "season": 3, "number": i + 1, "type": "regular",
				"airdate": day, "airtime": "", "airstamp": day + "T12:00:00+00:00", "runtime": 30})
		}
	})
	if err := e.svc.updateShows(e.t.Context()); err != nil {
		e.t.Fatal(err)
	}
}

// Lo que cambia la puesta al día no sale en changes, y el ETag lo tiene que ver.
func TestListETag(t *testing.T) {
	e := newTestApp(t)
	e.follow("ana", 1002, stateWatching)
	_, h, _ := apptest.API(t, e.url, "ana", "show.list", obj{})
	tag := h.Get("ETag")
	if code, _, _ := apptest.API(t, e.url, "ana", "show.list", obj{}, "If-None-Match", tag); tag == "" || code != http.StatusNotModified {
		t.Fatalf("igual: %d %q", code, tag)
	}
	e.f1002Returns()
	if code, _, _ := apptest.API(t, e.url, "ana", "show.list", obj{}, "If-None-Match", tag); code != 200 {
		t.Errorf("con capítulos nuevos: %d", code)
	}
}

func TestShowGet(t *testing.T) {
	e := newTestApp(t)
	f := e.follow("ana", 1001, stateWatching)
	if _, err := e.svc.setMeta(t.Context(), "ana", f.ID, stateWatching, 4, "la de los domingos"); err != nil {
		t.Fatal(err)
	}
	e.op("ana", "show.mark", obj{"id": f.UID, "episode_ids": []int64{50002}, "watched": true}, 200, nil)
	var out showGetOut
	e.op("ana", "show.get", obj{"id": f.UID}, 200, &out)
	s := out.Show
	if s.ID != f.UID || s.Rating != 4 || s.Note != "la de los domingos" || s.Network != "Canal de Ejemplo" || s.RuntimeMin != 60 || s.Premiered != "2025-01-06" ||
		s.URL == "" || !strings.HasPrefix(s.Summary, "Una serie inventada") || !slices.Equal(s.Genres, []string{"Drama", "Mystery"}) {
		t.Errorf("ficha: %+v", s)
	}
	if !slices.Equal(ids(out.Episodes), []int64{50001, 50002, 50003, 50101, 50102, 50103, 50104}) || out.Episodes[0].Watched || !out.Episodes[1].Watched || out.Episodes[6].Day != "" {
		t.Errorf("capítulos: %+v", out.Episodes)
	}
	e.op("ana", "show.get", obj{"id": noID}, 404, nil)
	e.op("ana", "show.get", obj{"id": "1"}, 404, nil)
}

func TestShowMark(t *testing.T) {
	e := newTestApp(t)
	ej, fin := e.follow("ana", 1001, ""), e.follow("ana", 1003, "")
	e.c.Set(at(12, 0))
	e.svc.tasks.Pass(t.Context()) // sin nada pendiente hasta mañana
	mark := func(id string, on bool, episodes ...int64) showDTO {
		t.Helper()
		var out changedOut
		e.op("ana", "show.mark", obj{"id": id, "episode_ids": episodes, "watched": on}, 200, &out)
		if out.Show == nil {
			t.Fatal("no dice cómo queda")
		}
		return *out.Show
	}
	// Uno que la serie no tiene no estropea los demás.
	s := mark(ej.UID, true, 50001, 50002, 4040)
	if s.State != "watching" || s.WatchedCount != 2 || s.LeftCount != 3 || s.Next[0].ID != 50003 || s.Rev <= ej.Rev {
		t.Errorf("marcar: %+v", s)
	}
	if next := e.svc.tasks.Next(); !next.Equal(at(12, 5)) {
		t.Errorf("los avisos no se vuelven a mirar: %v", next)
	}
	if again := mark(ej.UID, true, 50001, 50002); again.WatchedCount != 2 || again.Rev != s.Rev {
		t.Errorf("otra vez lo mismo: %+v", again)
	}
	if s = mark(ej.UID, false, 50002); s.State != "watching" || s.WatchedCount != 1 || s.Next[0].ID != 50002 {
		t.Errorf("desmarcar: %+v", s)
	}
	if s = mark(fin.UID, true, 70001, 70002); s.State != "done" || s.LeftCount != 0 || len(s.Next) != 0 {
		t.Errorf("acabada: %+v", s)
	}
	// «Deshacer» en la app son dos pasos: desmarcar no devuelve el estado.
	if s = mark(fin.UID, false, 70002); s.State != "done" || s.LeftCount != 1 {
		t.Errorf("desmarcar una acabada: %+v", s)
	}

	// La misma clave no lo hace otra vez, aunque mientras tanto se haya desmarcado en la web.
	key, in := "marcar-sin-red-0001", obj{"id": ej.UID, "episode_ids": []int64{50003}, "watched": true}
	first := e.op("ana", "show.mark", in, 200, nil, "Idempotency-Key", key)
	mark(ej.UID, false, 50003)
	if again := e.op("ana", "show.mark", in, 200, nil, "Idempotency-Key", key); again != first {
		t.Errorf("repetida: %s", again)
	}
	if s := e.shows("ana")["Serie de Ejemplo"]; s.WatchedCount != 1 {
		t.Errorf("la repetición ha vuelto a marcar: %+v", s)
	}

	e.op("ana", "show.mark", obj{"id": ej.UID, "episode_ids": []int64{}, "watched": true}, 400, nil)
	e.op("ana", "show.mark", obj{"id": ej.UID, "episode_ids": make([]int64, maxMarked+1), "watched": true}, 400, nil)
	if err := e.svc.unfollow(t.Context(), "ana", ej.ID); err != nil {
		t.Fatal(err)
	}
	if body := e.op("ana", "show.mark", in, 200, nil); body != `{}` {
		t.Errorf("la que ya no sigue: %s", body)
	}
}

func TestShowState(t *testing.T) {
	e := newTestApp(t)
	f := e.follow("ana", 1001, stateWatching)
	if _, err := e.svc.setMeta(t.Context(), "ana", f.ID, stateWatching, 4, "se queda"); err != nil {
		t.Fatal(err)
	}
	e.op("ana", "show.mark", obj{"id": f.UID, "episode_ids": []int64{50001}, "watched": true}, 200, nil)
	for state, name := range stateNames {
		var out changedOut
		e.op("ana", "show.state", obj{"id": f.UID, "state": name}, 200, &out)
		got, err := e.svc.store.follow(t.Context(), "ana", f.ID)
		if err != nil || out.Show == nil || out.Show.State != name || got.State != state || got.Rating != 4 || got.Note != "se queda" || len(got.Watched) != 1 {
			t.Errorf("%s: %+v %+v %v", name, out.Show, got, err)
		}
	}
	if len(stateNames) != len(states) {
		t.Error("falta algún estado en la API")
	}
	e.op("ana", "show.state", obj{"id": f.UID, "state": "viendo"}, 400, nil)
	if body := e.op("ana", "show.state", obj{"id": noID, "state": "done"}, 200, nil); body != `{}` {
		t.Errorf("la que no sigue: %s", body)
	}
}

func TestPosterFile(t *testing.T) {
	e := newTestApp(t)
	ej, fin := e.follow("ana", 1001, ""), e.follow("ana", 1003, "")
	get := func(user, id string, want int, header ...string) http.Header {
		t.Helper()
		code, h, body := apptest.Do(t, "GET", e.url+"/api/v1/file/poster/"+id, user, url.Values(nil), header...)
		if code != want || code == 200 && len(body) < 100 {
			t.Fatalf("%s pide %s: %d, y no %d (%.200s)", user, id, code, want, body)
		}
		return h
	}
	h := get("ana", ej.UID, 200)
	if h.Get("Content-Type") != "image/jpeg" || h.Get("Cache-Control") != "private, no-cache" {
		t.Errorf("cabeceras: %v", h)
	}
	get("ana", ej.UID, 304, "If-None-Match", h.Get("ETag"))
	get("ana", fin.UID, 404) // sin cartel
	get("ana", "1", 404)
	get("ana", strings.Repeat("-", 36), 404)
	get("luis", ej.UID, 404)
	get("", ej.UID, 404)
}

func TestOpsPrivacy(t *testing.T) {
	e := newTestApp(t)
	f := e.follow("ana", 1001, stateWatching)
	mine := e.op("ana", "show.get", obj{"id": f.UID}, 200, nil)
	e.op("luis", "show.get", obj{"id": f.UID}, 404, nil)
	for op, in := range map[string]obj{"show.mark": {"id": f.UID, "episode_ids": []int64{50001}, "watched": true}, "show.state": {"id": f.UID, "state": "done"}} {
		if body := e.op("luis", op, in, 200, nil); body != `{}` {
			t.Errorf("luis, %s: %s", op, body)
		}
	}
	if len(e.shows("luis")) != 0 {
		t.Error("luis ve lo de ana")
	}
	if now := e.op("ana", "show.get", obj{"id": f.UID}, 200, nil); now != mine {
		t.Errorf("luis ha cambiado lo de ana: %s", now)
	}
	e.op("ana", "show.mark", obj{"id": f.UID, "episode_ids": []int64{50001}, "watched": true}, 200, nil)
	e.op("ana", "show.state", obj{"id": f.UID, "state": "paused"}, 200, nil)
	for _, table := range []string{"shows", "follows", "changes", "idempotency"} {
		apptest.NoPlain(t, e.env.DB, table, "Serie de Ejemplo", "El principio", "Canal de Ejemplo", "50001", "paused", "pausa", "watching")
	}
	for _, w := range []string{"Serie de Ejemplo", "50001", "paused", f.UID} {
		if strings.Contains(e.logs.String(), w) {
			t.Errorf("en el log sale %q", w)
		}
	}
	e.c.Add(40 * dayUnit)
	if err := e.svc.reg.Purge(t.Context()); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := e.env.DB.QueryRow(t.Context(), `SELECT count(*) FROM idempotency`).Scan(&n); err != nil || n != 0 {
		t.Errorf("quedan %d respuestas guardadas: %v", n, err)
	}
}

// Quien cambia una serie coge antes el cerrojo de la persona que la fila: al revés, se
// esperarían unos a otros, y changes podría saltarse un número.
func TestWritesTakeTheLock(t *testing.T) {
	e := newTestApp(t)
	ctx := t.Context()
	f := e.follow("ana", 1001, stateWatching)
	for _, w := range []struct {
		name string
		do   func() error
	}{
		{"marcar", func() error { _, _, err := e.svc.markWatched(ctx, "ana", f.ID, markOne, 50001, 0, true); return err }},
		{"ajustes", func() error { _, err := e.svc.setMeta(ctx, "ana", f.ID, statePaused, 0, ""); return err }},
		{"seguir", func() error { _, _, err := e.svc.followShow(ctx, "ana", 1001, ""); return err }},
		{"quitar", func() error { return e.svc.unfollow(ctx, "ana", f.ID) }},
	} {
		done := make(chan error, 1)
		err := e.svc.reg.Write(ctx, "ana", func(_ context.Context, tx pgx.Tx) error {
			go func() { done <- w.do() }()
			// Espera el cerrojo y no tiene la fila: aquí se puede coger.
			for range 500 {
				var waiting bool
				if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_locks w JOIN pg_locks h USING (locktype, classid, objid, objsubid)
					WHERE w.locktype = 'advisory' AND NOT w.granted AND h.granted AND h.pid = pg_backend_pid())`).Scan(&waiting); err != nil {
					return err
				}
				if waiting {
					_, err := tx.Exec(ctx, `SELECT 1 FROM follows WHERE owner = 'ana' FOR UPDATE NOWAIT`)
					return err
				}
				time.Sleep(10 * time.Millisecond)
			}
			return fmt.Errorf("no espera el cerrojo")
		})
		if err != nil {
			t.Fatalf("%s: %v", w.name, err)
		}
		if err := <-done; err != nil {
			t.Fatalf("%s: %v", w.name, err)
		}
	}
}

// TestMigrateOperations: una base de la versión anterior, con datos, pasa a la 002 sin que
// cambie nada de lo que había; y el SQL de aquella versión sigue valiendo, que el updater puede
// volver a ella.
func TestMigrateOperations(t *testing.T) {
	ctx := t.Context()
	name, pool := dbtest.Schema(t)
	first, err := migrations.ReadFile("migrations/001_series.sql")
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Migrate(ctx, pool, name, fstest.MapFS{"migrations/001_series.sql": {Data: first}}, "migrations"); err != nil {
		t.Fatal(err)
	}
	box, err := seal.New(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	st := store{db: pool, box: box}
	sealed := func(d followData) []byte {
		b, err := box.SealJSON(sealFollow, d)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	show, err := st.saveShow(ctx, showData{TVmazeID: 1, Name: "Una"}, testNow())
	if err != nil {
		t.Fatal(err)
	}
	// Con el SQL de la versión anterior.
	insert := func(owner string) (id int64) {
		t.Helper()
		if err := pool.QueryRow(ctx, `INSERT INTO follows (owner, show_id, sealed) VALUES ($1, $2, $3) RETURNING id`, owner, show,
			sealed(followData{State: stateWatching, Watched: []int64{7}})).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	ana := insert("ana")
	insert("luis")
	if _, err := st.addItem(ctx, "ana", kindFilm, itemData{Title: "Peli"}); err != nil {
		t.Fatal(err)
	}
	dump := func() string {
		t.Helper()
		var all string
		if err := pool.QueryRow(ctx, `SELECT string_agg(l, E'\n' ORDER BY l) FROM (
			SELECT concat_ws('|', id, owner, show_id, created_at, encode(sealed, 'hex')) l FROM follows
			UNION ALL SELECT concat_ws('|', id, version, encode(sealed, 'hex')) FROM shows
			UNION ALL SELECT concat_ws('|', id, owner, encode(sealed, 'hex')) FROM items)`).Scan(&all); err != nil {
			t.Fatal(err)
		}
		return all
	}
	before := dump()
	if err := db.Migrate(ctx, pool, name, migrations, "migrations"); err != nil {
		t.Fatal(err)
	}
	if after := dump(); after != before {
		t.Fatalf("la migración ha cambiado lo que había:\n%s\n%s", before, after)
	}
	// matches dice si changes tiene una línea por serie, con su rev.
	matches := func(wantDeleted int) {
		t.Helper()
		var bad, deleted int
		if err := pool.QueryRow(ctx, `SELECT count(*) FILTER (WHERE f.uid IS NULL OR c.entity_id IS NULL OR f.rev = 0),
			(SELECT count(*) FROM changes WHERE deleted) FROM follows f
			FULL JOIN (SELECT * FROM changes WHERE NOT deleted) c ON c.owner = f.owner AND c.entity_id = f.uid AND c.entity = 'show' AND c.seq = f.rev`).Scan(&bad, &deleted); err != nil || bad != 0 || deleted != wantDeleted {
			t.Fatalf("%d líneas no cuadran y hay %d borradas: %v", bad, deleted, err)
		}
	}
	matches(0)
	was, err := st.follow(ctx, "ana", ana)
	if err != nil || was.UID == "" || was.Rev == 0 {
		t.Fatalf("la de ana: %+v %v", was, err)
	}

	// La versión anterior sigue escribiendo.
	insert("eva")
	if _, err := pool.Exec(ctx, `UPDATE follows SET sealed = $3 WHERE owner = $1 AND id = $2`, "ana", ana, sealed(followData{State: stateDone})); err != nil {
		t.Fatal(err)
	}
	if now, err := st.follow(ctx, "ana", ana); err != nil || now.UID != was.UID || now.Rev <= was.Rev || now.State != stateDone {
		t.Fatalf("tras escribir la anterior: %+v %v", now, err)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM follows WHERE owner = 'luis'`); err != nil {
		t.Fatal(err)
	}
	matches(1)
}

var uuids = regexp.MustCompile(`[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f-]{21}`)

// Los ejemplos que leen también los tests de la app de Android: series inventadas.
func TestFixtures(t *testing.T) {
	e := newTestApp(t)
	// Los ids salen al azar: en los ejemplos, por el orden en que aparecen, y siempre el mismo
	// para la misma cosa. La huella del cartel lleva el puerto del TVmaze falso.
	fixed := map[string]string{}
	posters := regexp.MustCompile(`"poster":"[0-9a-z]+"`)
	save := func(name, op string, in any, code int) {
		t.Helper()
		body := e.op("ana", op, in, code, nil, "X-Request-Id", "prueba-series")
		body = posters.ReplaceAllString(body, `"poster":"1x9k2f7q0ab3c"`)
		apptest.Fixture(t, "series", name, []byte(uuids.ReplaceAllStringFunc(body, func(id string) string {
			if fixed[id] == "" {
				fixed[id] = fmt.Sprintf("019b5a60-3f1c-7d2a-8a51-%012d", len(fixed)+1)
			}
			return fixed[id]
		})))
	}
	save("show.list-vacia", "show.list", obj{}, 200)

	long := "Las extraordinarias y larguísimas aventuras de una familia inventada que nunca acaba de llegar a la estación de tren"
	e.tv.edit(1003, func(m map[string]any) { m["name"] = long })
	ej := e.follow("ana", 1001, "")
	other := e.follow("ana", 1002, stateWatching)
	fin := e.follow("ana", 1003, "")
	e.f1002Returns()
	if _, err := e.svc.setMeta(t.Context(), "ana", ej.ID, statePending, 4, "Con las luces apagadas."); err != nil {
		t.Fatal(err)
	}
	save("show.mark", "show.mark", obj{"id": ej.UID, "episode_ids": []int64{50001, 50002, 50003, 50101}, "watched": true}, 200)
	e.op("ana", "show.mark", obj{"id": other.UID, "episode_ids": []int64{60001, 60002, 60101}, "watched": true}, 200, nil)
	save("show.list", "show.list", obj{}, 200)
	save("show.get", "show.get", obj{"id": ej.UID}, 200)
	save("show.get-minima", "show.get", obj{"id": other.UID}, 200)
	save("show.state", "show.state", obj{"id": fin.UID, "state": "paused"}, 200)
	save("show.state-invalido", "show.state", obj{"id": fin.UID, "state": "otro"}, 400)
	save("show.mark-ya-no", "show.mark", obj{"id": noID, "episode_ids": []int64{1}, "watched": true}, 200)
}

// Dejar de seguir una serie borra sus datos si no la sigue nadie más; si otra persona la está
// añadiendo en ese momento, no se lleva lo suyo por delante.
func TestUnfollowWhileAnotherFollows(t *testing.T) {
	e := newTestApp(t)
	ctx := t.Context()
	f := e.follow("ana", 1001, stateWatching)
	done := make(chan error, 1)
	err := e.svc.reg.Write(ctx, "luis", func(ctx context.Context, tx pgx.Tx) error {
		if _, _, err := (store{db: tx, box: e.env.Box}).addFollow(ctx, "luis", f.ShowID, followData{State: statePending}); err != nil {
			return err
		}
		go func() { done <- e.svc.unfollow(ctx, "ana", f.ID) }()
		for range 500 {
			var waiting bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_locks WHERE NOT granted AND pg_backend_pid() = ANY(pg_blocking_pids(pid)))`).Scan(&waiting); err != nil || waiting {
				return err
			}
			time.Sleep(10 * time.Millisecond)
		}
		return fmt.Errorf("no espera a luis")
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if len(e.shows("ana")) != 0 || len(e.shows("luis")) != 1 {
		t.Errorf("ana sigue %d y luis %d", len(e.shows("ana")), len(e.shows("luis")))
	}
}
