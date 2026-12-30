package leer

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"homeserver/platform/apptest"
)

type obj = map[string]any

func TestOps(t *testing.T) {
	e := newTestApp(t)
	ctx := t.Context()
	call := func(user, op string, in any, want int) string {
		t.Helper()
		code, _, body := apptest.API(t, e.url, user, op, in)
		if code != want {
			t.Fatalf("%s: %d, y no %d: %s", op, code, want, body)
		}
		return body
	}
	tomatoes, bread := e.site.url("/articulo/tomates"), e.site.url("/articulo/pan")
	call("", "item.save", obj{"url": tomatoes}, 401)

	// Preguntar no da de alta a nadie; guardar, sí, aunque nunca haya entrado.
	call("ana", "item.saved", obj{"urls": []string{tomatoes}}, 200)
	if ok, err := e.svc.store.entered(ctx, "ana"); ok || err != nil {
		t.Fatalf("dada de alta por preguntar: %v", err)
	}
	e.svc.tasks.Pass(ctx)
	hits := e.site.hits.Load()
	if body := call("ana", "item.save", obj{"url": tomatoes + "?utm_source=x", "title": "Titular\ndel medio"}, 200); body != `{"state":"saved"}` {
		t.Fatalf("guardar: %s", body)
	}
	// En prefs, y no solo por tener un artículo: si lo borra, sigue dada de alta.
	var ok bool
	e.env.DB.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM prefs WHERE owner = 'ana')`).Scan(&ok)
	if !ok || e.site.hits.Load() != hits {
		t.Fatal("sin alta, o se descarga en la petición")
	}
	if body := call("ana", "item.save", obj{"url": tomatoes}, 200); body != `{"state":"already"}` {
		t.Fatalf("otra vez: %s", body)
	}
	apptest.NoPlain(t, e.env.DB, "articles", "Titular", "tomates")
	apptest.NoPlain(t, e.env.DB, "idempotency", "Titular", "tomates")
	if next := e.svc.tasks.Next(); next.After(e.c.Now()) {
		t.Fatalf("la tarea no se adelanta: %v", next)
	}
	e.svc.tasks.Pass(ctx)
	list, _, _ := e.svc.store.list(ctx, "ana", filter{})
	if len(list) != 1 || list[0].State != stateOK || list[0].Origin != "app" {
		t.Fatalf("descargado: %+v", list)
	}

	ask := obj{"urls": []string{bread, tomatoes + "?utm_source=y", "javascript:x"}}
	if body := call("ana", "item.saved", ask, 200); body != `{"saved":["`+tomatoes+`?utm_source=y"]}` {
		t.Fatalf("guardados: %s", body)
	}
	if body := call("luis", "item.saved", ask, 200); body != `{"saved":[]}` {
		t.Fatalf("luis ve lo de ana: %s", body)
	}
	// Lo archivado cuenta como sin guardar, y guardarlo lo devuelve.
	e.svc.mark(ctx, "ana", list[0].ID, flags{Archived: ptr(true)})
	if body := call("ana", "item.saved", ask, 200); body != `{"saved":[]}` {
		t.Fatalf("archivado: %s", body)
	}
	call("ana", "item.save", obj{"url": tomatoes}, 200)
	if a, _ := e.svc.store.get(ctx, "ana", list[0].ID); a.Archived || a.Read {
		t.Fatalf("no vuelve del archivo: %+v", a)
	}

	for _, bad := range []string{"", "javascript:alert(1)", "https://192.168.1.1/"} {
		call("eva", "item.save", obj{"url": bad}, 400)
	}
	if ok, _ := e.svc.store.entered(ctx, "eva"); ok {
		t.Error("dada de alta sin guardar nada")
	}
	call("ana", "item.saved", obj{"urls": make([]string, maxSavedURLs+1)}, 400)
	if _, err := e.env.DB.Exec(ctx, `INSERT INTO articles (owner, url_token, sealed) SELECT 'luis', g, '\x00'::bytea FROM generate_series(1, $1) g`, maxArticles); err != nil {
		t.Fatal(err)
	}
	if body := call("luis", "item.save", obj{"url": bread}, 400); !strings.Contains(body, "has llegado al máximo") {
		t.Errorf("lista llena: %s", body)
	}
}

// uid es el id en la API de un artículo.
func (e *testApp) uid(id int64) (uid string) {
	e.t.Helper()
	if err := e.env.DB.QueryRow(e.t.Context(), `SELECT uid::text FROM articles WHERE id = $1`, id).Scan(&uid); err != nil {
		e.t.Fatal(err)
	}
	return uid
}

// api llama a una operación y lee lo que contesta en out, si no es nil.
func (e *testApp) api(user, op string, in any, want int, out any, header ...string) http.Header {
	e.t.Helper()
	code, h, body := apptest.API(e.t, e.url, user, op, in, header...)
	if code != want {
		e.t.Fatalf("%s: %d, y no %d: %s", op, code, want, body)
	}
	if out != nil {
		if err := json.Unmarshal([]byte(body), out); err != nil {
			e.t.Fatal(err)
		}
	}
	return h
}

func TestOpsList(t *testing.T) {
	e := newTestApp(t)
	ctx := t.Context()
	var out itemsOut
	h := e.api("ana", "item.list", obj{}, 200, &out)
	if out.Items == nil || len(out.Items) != 0 || out.Unread != 0 || out.NextCursor != "" {
		t.Fatalf("vacía: %+v", out)
	}
	tom, _, _ := e.svc.save(ctx, "ana", e.site.url("/redir/tomates"), []string{"huerto"}, "web")
	e.svc.save(ctx, "ana", e.site.url("/vacia"), nil, "web")
	e.svc.store.add(ctx, "ana", meta{URL: "https://www.medio.example/uno"}, e.c.Now())
	old, _, _ := e.svc.save(ctx, "ana", e.site.url("/articulo/pan"), nil, "web")
	e.svc.mark(ctx, "ana", old.ID, flags{Archived: ptr(true)})
	e.svc.save(ctx, "luis", e.site.url("/articulo/bicis"), nil, "web")

	// El ETag cambia aunque lo haya escrito la web, y solo si hay algo nuevo.
	h = e.api("ana", "item.list", obj{}, 200, &out, "If-None-Match", h.Get("ETag"))
	e.api("ana", "item.list", obj{}, 304, nil, "If-None-Match", h.Get("ETag"))
	e.svc.mark(ctx, "ana", tom.ID, flags{Read: ptr(true)})
	e.api("ana", "item.list", obj{}, 200, &out, "If-None-Match", h.Get("ETag"))
	if len(out.Items) != 3 || out.Unread != 2 {
		t.Fatalf("pendientes: %+v", out)
	}
	queued, failed, ready := out.Items[0], out.Items[1], out.Items[2]
	if queued.State != "queued" || queued.Title != "medio.example" || queued.Site != "medio.example" || !queued.TextAt.IsZero() {
		t.Errorf("en cola: %+v", queued)
	}
	if failed.State != "failed" || failed.Error == "" || failed.Title != "Solo un título" || !failed.TextAt.IsZero() {
		t.Errorf("sin texto: %+v", failed)
	}
	if ready.ID != e.uid(tom.ID) || ready.State != "ready" || !ready.Read || ready.Minutes == 0 || ready.Excerpt == "" || ready.Error != "" ||
		ready.URL != e.site.url("/articulo/tomates") || !ready.SavedAt.Equal(e.c.Now()) || !ready.TextAt.Equal(e.c.Now()) || ready.Rev == 0 {
		t.Errorf("con texto: %+v", ready)
	}

	// De uno en uno salen los mismos, aunque se guardaran a la vez; y el total no cambia.
	var ids []string
	cursor, first := "", ""
	for range 3 {
		var page itemsOut
		e.api("ana", "item.list", obj{"limit": 1, "cursor": cursor}, 200, &page)
		if len(page.Items) != 1 || page.Unread != 2 {
			t.Fatalf("página: %+v", page)
		}
		ids = append(ids, page.Items[0].ID)
		cursor = page.NextCursor
		first = cmp.Or(first, cursor)
	}
	if cursor != "" || !slices.Equal(ids, []string{queued.ID, failed.ID, ready.ID}) {
		t.Fatalf("por páginas: %v, y sigue en %q", ids, cursor)
	}
	e.api("ana", "item.list", obj{"limit": 1, "cursor": first, "archived": true}, 400, nil)
	e.api("luis", "item.list", obj{"limit": 1, "cursor": first}, 400, nil)

	e.api("ana", "item.list", obj{"archived": true}, 200, &out)
	if len(out.Items) != 1 || out.Items[0].ID != e.uid(old.ID) || !out.Items[0].Archived || !out.Items[0].Read || out.Unread != 2 {
		t.Fatalf("archivo: %+v", out)
	}
	e.api("luis", "item.list", obj{}, 200, &out)
	if len(out.Items) != 1 || out.Unread != 1 {
		t.Fatalf("lo de luis: %+v", out)
	}
	e.api("", "item.list", obj{}, 401, nil)
}

func TestOpsArticle(t *testing.T) {
	e := newTestApp(t)
	ctx := t.Context()
	tom, _, _ := e.svc.save(ctx, "ana", e.site.url("/articulo/tomates"), nil, "web")
	id := e.uid(tom.ID)
	var got articleRes
	h := e.api("ana", "item.get", obj{"id": id}, 200, &got)
	a := got.Item
	if a.ID != id || a.Author != "Ana Ejemplo" || a.Published != "2026-10-20" || a.Lang != "es" || a.Truncated || a.Read {
		t.Fatalf("artículo: %+v", a)
	}
	seen := map[string]blockDTO{}
	for _, b := range a.Blocks {
		seen[b.Type] = b
	}
	if seen["quote"].Text != "Lo que bien empieza\nbien acaba." || len(seen["ul"].Items) != 2 || seen["ul"].Text != "" ||
		seen["h2"].Text == "" || !strings.Contains(seen["pre"].Text, "1:  regar") || len(seen) != 5 {
		t.Errorf("bloques: %+v", seen)
	}
	if last := a.Blocks[len(a.Blocks)-1].Text; !strings.HasPrefix(last, `<script>alert("escapado")</script>`) {
		t.Errorf("el texto no sale tal cual: %q", last)
	}
	e.api("ana", "item.get", obj{"id": id}, 304, nil, "If-None-Match", h.Get("ETag"))

	// Sin texto, una lista vacía y no nada.
	cola, _, _ := e.svc.store.add(ctx, "ana", meta{URL: "https://medio.example/uno"}, e.c.Now())
	e.api("ana", "item.get", obj{"id": e.uid(cola.ID)}, 200, &got)
	if got.Item.Blocks == nil || len(got.Item.Blocks) != 0 || got.Item.Lang != "es" {
		t.Errorf("sin texto: %+v", got.Item)
	}
	e.api("luis", "item.get", obj{"id": id}, 404, nil)
	e.api("ana", "item.get", obj{"id": "1"}, 404, nil)
	e.api("", "item.get", obj{"id": id}, 401, nil)
}

func TestOpsMark(t *testing.T) {
	e := newTestApp(t)
	ctx := t.Context()
	tom, _, _ := e.svc.save(ctx, "ana", e.site.url("/articulo/tomates"), []string{"huerto"}, "web")
	id, saved := e.uid(tom.ID), e.c.Now()
	e.c.Add(5 * time.Hour)
	touched := saved.Add(time.Hour)
	mark := func(in obj) (out stateOut) {
		t.Helper()
		in["id"] = id
		if in["at"] == nil {
			in["at"] = touched
		}
		e.api("ana", "item.mark", in, 200, &out)
		return out
	}
	readAt := func() time.Time {
		t.Helper()
		a, err := e.svc.store.get(ctx, "ana", tom.ID)
		if err != nil {
			t.Fatal(err)
		}
		return a.ReadAt
	}

	// Archivar es darlo por leído, y a la hora en que se tocó; lo demás no cambia.
	if out := mark(obj{"archived": true}); out.Item == nil || !out.Item.Archived || !out.Item.Read || out.Item.State != "ready" || !readAt().Equal(touched) {
		t.Fatalf("archivar: %+v, leído el %v", out.Item, readAt())
	}
	if out := mark(obj{"archived": false}); out.Item.Archived || !out.Item.Read {
		t.Fatalf("volver a pendientes: %+v", out.Item)
	}
	if out := mark(obj{"read": false}); out.Item.Read || !readAt().IsZero() {
		t.Fatalf("sin leer: %+v", out.Item)
	}
	// Una hora imposible se acerca al límite.
	for at, want := range map[time.Time]time.Time{saved.Add(-time.Hour): saved, e.c.Now().Add(time.Hour): e.c.Now()} {
		mark(obj{"read": false})
		if mark(obj{"read": true, "at": at}); !readAt().Equal(want) {
			t.Errorf("a las %v: %v, y no %v", at, readAt(), want)
		}
	}

	// Repetir con la misma clave contesta lo mismo sin deshacer lo de después.
	in := obj{"id": id, "at": touched, "archived": true}
	_, _, first := apptest.API(t, e.url, "ana", "item.mark", in, "Idempotency-Key", "clave-de-prueba-01")
	mark(obj{"archived": false})
	_, h, again := apptest.API(t, e.url, "ana", "item.mark", in, "Idempotency-Key", "clave-de-prueba-01")
	if a, _ := e.svc.store.get(ctx, "ana", tom.ID); first != again || h.Get("Idempotent-Replayed") != "true" || a.Archived {
		t.Fatalf("repetido: %s y %s", first, again)
	}
	apptest.NoPlain(t, e.env.DB, "idempotency", "tomates", "Huerto")
	apptest.NoPlain(t, e.env.DB, "articles", "tomates", "Huerto")
	apptest.NoPlain(t, e.env.DB, "changes", "tomates", "Huerto")

	e.api("ana", "item.mark", obj{"id": id, "at": touched}, 400, nil)
	e.api("ana", "item.mark", obj{"id": id, "read": true}, 400, nil)
	e.api("", "item.mark", obj{"id": id, "at": touched, "read": true}, 401, nil)

	// Lo de otra persona es como lo que no está: ni se toca ni se sabe.
	for _, op := range []string{"item.mark", "item.delete"} {
		in := obj{"id": id}
		if op == "item.mark" {
			in["at"], in["read"] = touched, false
		}
		if _, _, body := apptest.API(t, e.url, "luis", op, in); body != "{}" {
			t.Errorf("%s de luis: %s", op, body)
		}
	}
	if a, err := e.svc.store.get(ctx, "ana", tom.ID); err != nil || !a.Read {
		t.Fatalf("luis toca lo de ana: %+v %v", a, err)
	}

	// Quitar también lo quita de las etiquetas contadas, y otra vez no es un error.
	if tags, _ := e.svc.allTags(ctx, "ana"); len(tags) != 1 {
		t.Fatalf("etiquetas: %v", tags)
	}
	e.api("ana", "item.delete", obj{"id": id}, 200, nil)
	if tags, _ := e.svc.allTags(ctx, "ana"); len(tags) != 0 {
		t.Errorf("etiquetas de lo quitado: %v", tags)
	}
	e.api("ana", "item.delete", obj{"id": id}, 200, nil)
	if out := mark(obj{"read": true}); out.Item != nil {
		t.Errorf("marcado lo que no está: %+v", out.Item)
	}
	var list itemsOut
	if e.api("ana", "item.list", obj{}, 200, &list); len(list.Items) != 0 {
		t.Errorf("sigue en la lista: %+v", list)
	}
}

// whileLocked hace do con el cerrojo de ana cuando write ya lo está esperando.
func (e *testApp) whileLocked(write func() error, do func(tx pgx.Tx) error) error {
	ctx, done := e.t.Context(), make(chan error, 1)
	err := pgx.BeginFunc(ctx, e.env.DB, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended(current_schema() || '|ana', 0))`); err != nil {
			return err
		}
		go func() { done <- write() }()
		for waiting := false; !waiting; time.Sleep(5 * time.Millisecond) {
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_locks WHERE locktype = 'advisory' AND NOT granted
				AND $1 = ANY(pg_blocking_pids(pid)))`, tx.Conn().PgConn().PID()).Scan(&waiting); err != nil {
				return err
			}
		}
		return do(tx)
	})
	return errors.Join(err, <-done)
}

// Quien escribe desde la web toma el cerrojo de la persona antes que la fila: al revés, él y
// una operación se esperarían el uno al otro.
func TestWritesTakeTheLock(t *testing.T) {
	e := newTestApp(t)
	ctx := t.Context()
	tom, _, _ := e.svc.save(ctx, "ana", e.site.url("/articulo/tomates"), nil, "web")
	for name, write := range map[string]func() error{
		"marcar":    func() error { _, err := e.svc.mark(ctx, "ana", tom.ID, flags{Read: ptr(true)}); return err },
		"etiquetar": func() error { _, err := e.svc.setTags(ctx, "ana", tom.ID, []string{"huerto"}); return err },
		"descargar": func() error { return e.svc.store.saveFetch(ctx, "ana", tom, nil, e.c.Now()) },
	} {
		err := e.whileLocked(write, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `UPDATE articles SET favorite = NOT favorite WHERE owner = 'ana'`)
			return err
		})
		if err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// Una descarga y unas etiquetas a la vez: ninguna pisa lo de la otra, gane quien gane.
func TestTagsWhileDownloading(t *testing.T) {
	e := newTestApp(t)
	ctx, st := t.Context(), e.svc.store
	check := func(name string, id int64) {
		t.Helper()
		a, err := st.get(ctx, "ana", id)
		if err != nil || a.State != stateOK || a.Minutes == 0 || !strings.Contains(a.Title, " en ") || !slices.Equal(a.Tags, []string{"huerto"}) {
			t.Errorf("%s: %+v %v", name, a, err)
		}
		if _, n, _ := st.list(ctx, "ana", filter{Tag: "huerto", Query: a.Title}); n != 1 {
			t.Errorf("%s: no se encuentra por su etiqueta y su título", name)
		}
	}
	// Se etiqueta con la descarga a medias.
	tom, _, _ := st.add(ctx, "ana", meta{URL: e.site.url("/articulo/tomates")}, e.c.Now())
	if _, err := e.svc.setTags(ctx, "ana", tom.ID, []string{"huerto"}); err != nil {
		t.Fatal(err)
	}
	e.svc.download(ctx, "ana", &tom, false)
	check("etiquetado mientras se bajaba", tom.ID)

	// La descarga se guarda cuando ya se estaba etiquetando.
	pan, _, _ := st.add(ctx, "ana", meta{URL: e.site.url("/articulo/pan")}, e.c.Now())
	err := e.whileLocked(func() error { _, err := e.svc.setTags(ctx, "ana", pan.ID, []string{"huerto"}); return err }, func(tx pgx.Tx) error {
		got := pan
		got.State, got.Title, got.Minutes = stateOK, "Pan en casa", 3
		return st.in(tx).saveFetch(ctx, "ana", got, []block{{Kind: "p", Text: "Un texto."}}, e.c.Now())
	})
	if err != nil {
		t.Fatal(err)
	}
	check("bajado mientras se etiquetaba", pan.ID)
}

// Los ejemplos que leen también los tests de la app de Android.
func TestFixtures(t *testing.T) {
	e := newTestApp(t)
	link := "https://medio-a.example/vivienda"
	_, _, body := apptest.API(t, e.url, "ana", "item.save", obj{"url": link, "title": "El Congreso vota hoy el plan de vivienda"})
	apptest.Fixture(t, "leer", "item.save", []byte(body))
	_, _, body = apptest.API(t, e.url, "ana", "item.saved", obj{"urls": []string{link, "https://medio-b.example/lluvias"}})
	apptest.Fixture(t, "leer", "item.saved", []byte(body))
}

// Los de la pantalla: una fila de cada estado, un texto largo y lo que falta cuando la página
// no lo dice.
func TestFixturesScreen(t *testing.T) {
	e := newTestApp(t)
	ctx, st := t.Context(), e.svc.store
	n := 0
	add := func(m meta, state string, blocks []block, f flags) string {
		t.Helper()
		n++
		uid := fmt.Sprintf("019b5a60-1111-7000-8000-%012d", n)
		at := e.c.Now().Add(-time.Duration(n) * 26 * time.Hour)
		a, _, err := st.add(ctx, "eva", m, at)
		if err == nil && state != stateQueued {
			a.State = state
			err = st.saveFetch(ctx, "eva", a, blocks, at.Add(3*time.Second))
		}
		if err == nil {
			err = st.setFlags(ctx, "eva", a.ID, f, at)
		}
		if err == nil { // un id y un rev que salgan siempre igual
			_, err = e.env.DB.Exec(ctx, `UPDATE articles SET uid = $2 WHERE id = $1`, a.ID, uid)
		}
		if err != nil {
			t.Fatal(err)
		}
		return uid
	}
	show := func(name, op string, in obj) {
		t.Helper()
		code, _, body := apptest.API(t, e.url, "eva", op, in)
		if code != 200 {
			t.Fatalf("%s: %d %s", op, code, body)
		}
		apptest.Fixture(t, "leer", name, []byte(body))
	}
	show("item.list-vacio", "item.list", obj{})

	queued := add(meta{URL: "https://medio-b.example/lluvias"}, stateQueued, nil, flags{})
	long := add(meta{URL: "https://www.revista.example/2026/10/huertos-urbanos", Title: "Por qué los huertos urbanos han vuelto a los tejados de media Europa, qué dicen quienes los cuidan y qué haría falta para que no acaben, otra vez, en una moda de tres veranos",
		Site: "Revista de Ejemplo", Author: "Ana Ejemplo y Luis Ejemplo", Published: "2026-10-20", Lang: "es-ES", Words: 5200, Minutes: 24, Truncated: true,
		Excerpt: strings.Repeat("Hace diez años eran una rareza; hoy hay lista de espera para una parcela de seis metros. ", 4)}, stateOK, []block{
		{Kind: "p", Text: "Hace diez años eran una rareza; hoy hay lista de espera para una parcela de seis metros."},
		{Kind: "h2", Text: "Lo que se planta"},
		{Kind: "ul", Items: []string{"Tomates, casi siempre.", "Hierbas: albahaca, romero y menta."}},
		{Kind: "h3", Text: "Y en qué orden"},
		{Kind: "ol", Items: []string{"Primero, la tierra.", "Después, el riego.", "Lo último, la planta."}},
		{Kind: "cita", Text: "Lo que bien empieza\nbien acaba."},
		{Kind: "pie", Text: "Un tejado de ejemplo, en primavera."},
		{Kind: "pre", Text: "riego:\n  lunes:   10 min\n  jueves:  10 min"},
		{Kind: "p", Text: "Un <b> suelto y un &amp; son texto, no etiquetas."},
	}, flags{})
	add(meta{URL: "https://medio-a.example/de-pago", Title: "Una página que no se deja leer", Err: errNoText.msg}, stateError, nil, flags{})
	short := add(meta{URL: "https://medio-c.example/pan", Title: "Pan sin amasar", Minutes: 1, Words: 60}, stateOK, []block{{Kind: "p", Text: "Harina, agua, sal y tiempo."}}, flags{Read: ptr(true)})
	add(meta{URL: "https://medio-c.example/bicis", Title: "Rutas en bicicleta por la sierra", Site: "Rutas de Ejemplo", Minutes: 7, Excerpt: "Tres rutas para empezar."}, stateOK,
		[]block{{Kind: "p", Text: "Tres rutas para empezar."}}, flags{Read: ptr(true), Archived: ptr(true)})

	show("item.list", "item.list", obj{})
	show("item.list-archivo", "item.list", obj{"archived": true})
	show("item.get", "item.get", obj{"id": long})
	show("item.get-corto", "item.get", obj{"id": short})
	show("item.get-cola", "item.get", obj{"id": queued})
	show("item.mark", "item.mark", obj{"id": long, "at": e.c.Now(), "archived": true})
	show("item.delete", "item.delete", obj{"id": short})
	show("item.mark-quitado", "item.mark", obj{"id": short, "at": e.c.Now(), "read": true})
}
