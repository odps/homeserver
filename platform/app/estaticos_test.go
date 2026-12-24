package app

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/fstest"
	"time"
)

// Un estático que no ha cambiado se contesta con 304 y sin cuerpo; si cambia
// el contenido, cambia el ETag.
func TestStaticFiles(t *testing.T) {
	serve := func(css string) http.Handler {
		return http.StripPrefix("/static/", StaticFiles(fstest.MapFS{"app.css": {Data: []byte(css)}, "sub/icon.svg": {Data: []byte("<svg/>")}}))
	}
	get := func(h http.Handler, path, etag string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", path, nil)
		if etag != "" {
			r.Header.Set("If-None-Match", etag)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		return rec
	}
	h, seen := serve("a{}"), map[string]bool{}
	for path, want := range map[string]string{"/static/app.css": "a{}", "/static/sub/icon.svg": "<svg/>"} {
		first := get(h, path, "")
		tag := first.Header().Get("ETag")
		if first.Code != 200 || first.Body.String() != want || len(tag) != 34 || tag[0] != '"' || seen[tag] || first.Header().Get("Cache-Control") != "no-cache" {
			t.Fatalf("%s: %d %v", path, first.Code, first.Header())
		}
		seen[tag] = true
		// W/: así lo devuelve quien lo haya comprimido por el camino.
		for _, sent := range []string{tag, "W/" + tag, `"otro", ` + tag} {
			if rec := get(h, path, sent); rec.Code != http.StatusNotModified || rec.Body.Len() != 0 || rec.Header().Get("ETag") != tag || rec.Header().Get("Cache-Control") != "no-cache" {
				t.Fatalf("%s con %s: %d, %d bytes", path, sent, rec.Code, rec.Body.Len())
			}
		}
	}
	old := get(h, "/static/app.css", "").Header().Get("ETag")
	if rec := get(serve("b{}"), "/static/app.css", old); rec.Code != 200 || rec.Body.String() != "b{}" || rec.Header().Get("ETag") == old {
		t.Fatalf("con otro contenido: %d %v", rec.Code, rec.Header())
	}
	if rec := get(h, "/static/no-existe.css", ""); rec.Code != 404 || rec.Header().Get("ETag") != "" {
		t.Fatalf("uno que no existe: %d %v", rec.Code, rec.Header())
	}
}

func TestNap(t *testing.T) {
	for d, want := range map[time.Duration]time.Duration{-time.Hour: time.Minute, 5 * time.Minute: 5 * time.Minute, 9 * time.Hour: 15 * time.Minute} {
		if got := Nap(d); got != want {
			t.Errorf("Nap(%v) = %v, quiero %v", d, got, want)
		}
	}
}
