package leer

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"homeserver/platform/apptest"
)

// internal llama a una ruta de las que solo usan otras apps del servidor.
func (e *testApp) internal(path string, in any, header ...string) (int, string) {
	e.t.Helper()
	b, _ := json.Marshal(in)
	req, _ := http.NewRequest("POST", e.url+path, strings.NewReader(string(b)))
	for i := 0; i+1 < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, strings.TrimSpace(string(out))
}

func TestSaveFromNews(t *testing.T) {
	e := newTestApp(t)
	ctx := t.Context()
	save := func(user, link, title string) (int, string) {
		return e.internal("/interno/guardar", map[string]string{"usuario": user, "url": link, "titulo": title})
	}
	pending := func(user string, urls ...string) string {
		t.Helper()
		code, body := e.internal("/interno/guardados", map[string]any{"usuario": user, "urls": urls})
		if code != 200 {
			t.Fatalf("guardados: %d %s", code, body)
		}
		return body
	}
	tomatoes, news, bread := e.site.url("/articulo/tomates"), "https://news.google.com/rss/articles/canario", e.site.url("/articulo/pan")

	// Quien nunca ha entrado: se le dice, y no se guarda nada.
	if code, body := save("ana", tomatoes, "x"); code != 422 || !strings.Contains(body, "entra antes una vez en Leer después") {
		t.Fatalf("sin haber entrado: %d %s", code, body)
	}
	e.get("/", "ana")
	e.get("/", "luis")
	hits := e.site.hits.Load()
	if code, body := save("ana", tomatoes+"?utm_source=x", "Titular\ndel medio"); code != 200 || body != `{"estado":"guardada"}` {
		t.Fatalf("guardar: %d %s", code, body)
	}
	if n := e.site.hits.Load(); n != hits {
		t.Fatal("se descarga en la petición")
	}
	if code, body := save("ana", tomatoes, "Otro"); code != 200 || body != `{"estado":"ya"}` {
		t.Fatalf("otra vez: %d %s", code, body)
	}
	save("ana", news, "Titular de otro medio")
	save("ana", e.site.url("/vacia"), "Titular bueno")
	list, _, err := e.svc.store.list(ctx, "ana", filter{})
	if err != nil || len(list) != 3 || list[2].Title != "Titular del medio" || list[2].State != stateQueued || list[2].Origin != "noticias" {
		t.Fatalf("en cola: %+v %v", list, err)
	}
	apptest.NoPlain(t, e.env.DB, "articles", "Titular", "tomates", "canario")

	// La tarea lo descarga ya, sin esperar a los 10 minutos de uno a medias.
	if next := e.svc.tasks.Next(); next.After(e.c.Now()) {
		t.Fatalf("la tarea no se adelanta: %v", next)
	}
	e.svc.tasks.Pass(ctx)
	list, _, _ = e.svc.store.list(ctx, "ana", filter{})
	if a := list[2]; a.State != stateOK || a.Title != "Cómo cultivar tomates en el balcón" {
		t.Fatalf("descargado: %+v", a)
	}
	// Si no se puede leer, se queda el título del medio.
	if a := list[1]; a.State != stateError || a.Title != "Titular de otro medio" || a.Err != errGoogle.msg || a.URL != news {
		t.Fatalf("Google News: %+v", a)
	}
	if a := list[0]; a.State != stateError || a.Title != "Titular bueno" {
		t.Fatalf("sin texto: %+v", a)
	}

	if got := pending("ana", bread, tomatoes+"?utm_source=y", "javascript:x"); got != `{"guardados":["`+tomatoes+`?utm_source=y"]}` {
		t.Fatalf("guardados: %s", got)
	}
	if got := pending("luis", tomatoes); got != `{"guardados":[]}` {
		t.Fatalf("luis ve lo de ana: %s", got)
	}
	// Lo archivado cuenta como sin guardar, y guardarlo lo devuelve.
	e.svc.mark(ctx, "ana", list[2].ID, flags{Archived: ptr(true)})
	if got := pending("ana", tomatoes); got != `{"guardados":[]}` {
		t.Fatalf("archivado: %s", got)
	}
	save("ana", tomatoes, "")
	if a, _ := e.svc.store.get(ctx, "ana", list[2].ID); a.Archived || a.Read {
		t.Fatalf("no vuelve del archivo: %+v", a)
	}

	for _, bad := range []string{"", "javascript:alert(1)", "https://192.168.1.1/"} {
		if code, body := save("ana", bad, "x"); code != 422 || !strings.Contains(body, `"error"`) {
			t.Errorf("acepta %q: %d %s", bad, code, body)
		}
	}
	if code, _ := e.internal("/interno/guardados", map[string]any{"usuario": "ana", "urls": make([]string, maxSavedURLs+1)}); code != 400 {
		t.Errorf("demasiados enlaces: %d", code)
	}
	if _, err := e.env.DB.Exec(ctx, `INSERT INTO articles (owner, url_token, sealed) SELECT 'luis', g, '\x00'::bytea FROM generate_series(1, $1) g`, maxArticles); err != nil {
		t.Fatal(err)
	}
	if code, body := save("luis", bread, "x"); code != 422 || !strings.Contains(body, "has llegado al máximo") {
		t.Errorf("lista llena: %d %s", code, body)
	}
}

// Desde fuera, por la pasarela, no se llega a lo interno.
func TestInternalClosed(t *testing.T) {
	e := newTestApp(t)
	e.get("/", "ana")
	for _, path := range []string{"/interno/hoy", "/interno/guardar", "/interno/guardados"} {
		in := map[string]any{"usuario": "ana", "url": "https://ejemplo.org/1", "titulo": "x"}
		if code, _ := e.internal(path, in, "X-Forwarded-Prefix", "/leer"); code != http.StatusForbidden {
			t.Errorf("%s por la pasarela: %d", path, code)
		}
		if code, _ := e.internal(path, map[string]string{}); code != http.StatusBadRequest {
			t.Errorf("%s sin usuario: %d", path, code)
		}
	}
	if n, _, _ := e.svc.store.list(t.Context(), "ana", filter{}); len(n) != 0 {
		t.Errorf("se ha guardado algo: %+v", n)
	}
}
