package leer

import (
	"strings"
	"testing"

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

// Los ejemplos que leen también los tests de la app de Android.
func TestFixtures(t *testing.T) {
	e := newTestApp(t)
	link := "https://medio-a.example/vivienda"
	_, _, body := apptest.API(t, e.url, "ana", "item.save", obj{"url": link, "title": "El Congreso vota hoy el plan de vivienda"})
	apptest.Fixture(t, "leer", "item.save", []byte(body))
	_, _, body = apptest.API(t, e.url, "ana", "item.saved", obj{"urls": []string{link, "https://medio-b.example/lluvias"}})
	apptest.Fixture(t, "leer", "item.saved", []byte(body))
}
