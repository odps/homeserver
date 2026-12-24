package main

import (
	"bytes"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"testing"
	"testing/fstest"

	"homeserver/platform/version"
)

func webServer(t *testing.T, static fs.FS) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	serveStatic(mux, static)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

// webCopy es la interfaz de verdad con algunos ficheros cambiados.
func webCopy(t *testing.T, changed map[string]string) fs.FS {
	t.Helper()
	static, _ := fs.Sub(webFS, "web")
	out := fstest.MapFS{}
	err := fs.WalkDir(static, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := fs.ReadFile(static, p)
		out[p] = &fstest.MapFile{Data: b}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	for p, extra := range changed {
		if out[p] == nil {
			t.Fatalf("no existe %s", p)
		}
		out[p] = &fstest.MapFile{Data: append(bytes.Clone(out[p].Data), extra...)}
	}
	return out
}

func getWeb(t *testing.T, url, etag string) (*http.Response, string) {
	t.Helper()
	req, _ := http.NewRequest("GET", url, nil)
	if etag != "" {
		req.Header.Set("If-None-Match", etag)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp, string(body)
}

// El service worker cambia, y con él lo que descarga cada dispositivo, cuando
// cambia algún fichero de la interfaz (si no, nunca les llegaría) y solo
// entonces: un despliegue de otra cosa no cuenta.
func TestServiceWorkerFollowsContent(t *testing.T) {
	sw := func(static fs.FS) string {
		t.Helper()
		resp, body := getWeb(t, webServer(t, static).URL+"/sw.js", "")
		if resp.StatusCode != http.StatusOK || resp.Header.Get("Cache-Control") != "no-cache" || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/javascript") {
			t.Fatalf("sw.js: %d %v", resp.StatusCode, resp.Header)
		}
		if strings.Contains(body, "__VERSION__") || strings.Contains(body, "__FILES__") || !strings.Contains(body, `"assets/app.js":"`) {
			t.Fatalf("sw.js sin la versión o sin los ficheros: %.1000s", body)
		}
		return body
	}
	static, _ := fs.Sub(webFS, "web")
	first := sw(static)
	old := version.Version
	version.Version = "v-otra"
	defer func() { version.Version = old }()
	if sw(webCopy(t, nil)) != first {
		t.Error("el service worker cambia aunque la interfaz sea la misma")
	}
	for _, p := range []string{"index.html", "assets/app.js", "vendor/foliate/view.js", "vendor/foliate/vendor/pdfjs/pdf.mjs", "sw.js"} {
		if sw(webCopy(t, map[string]string{p: "\n"})) == first {
			t.Errorf("cambia %s y el service worker no: los dispositivos no lo verían", p)
		}
	}
}

// Los ficheros de la interfaz solo viajan si han cambiado.
func TestStaticFilesRevalidate(t *testing.T) {
	static, _ := fs.Sub(webFS, "web")
	srv, changed := webServer(t, static), webServer(t, webCopy(t, map[string]string{"assets/app.js": "\n", "index.html": "\n", "vendor/foliate/view.js": "\n", "sw.js": "\n"}))
	for _, p := range []string{"/", "/assets/app.js", "/vendor/foliate/view.js", "/sw.js"} {
		resp, body := getWeb(t, srv.URL+p, "")
		etag := resp.Header.Get("ETag")
		if resp.StatusCode != http.StatusOK || !strings.HasPrefix(etag, `"`) || resp.Header.Get("Cache-Control") != "no-cache" || resp.Header.Get("Content-Security-Policy") != csp {
			t.Fatalf("%s: %d %v", p, resp.StatusCode, resp.Header)
		}
		// Con W/ también: es lo que manda el navegador si la pasarela comprimió.
		for _, tag := range []string{etag, "W/" + etag} {
			if resp, body := getWeb(t, srv.URL+p, tag); resp.StatusCode != http.StatusNotModified || body != "" {
				t.Errorf("%s sin cambios: %d y %d bytes, quiero 304", p, resp.StatusCode, len(body))
			}
		}
		if resp, now := getWeb(t, changed.URL+p, etag); resp.StatusCode != http.StatusOK || len(now) < len(body) {
			t.Errorf("%s cambiado: %d", p, resp.StatusCode)
		}
	}
	if resp, _ := getWeb(t, srv.URL+"/assets/no-existe.js", ""); resp.StatusCode != http.StatusNotFound || resp.Header.Get("ETag") != "" {
		t.Errorf("fichero que no existe: %d %v", resp.StatusCode, resp.Header)
	}
}

// Qué se descarga y qué se conserva en cada dispositivo (testdata/sw_prueba.mjs).
func TestServiceWorkerCaches(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("sin node")
	}
	static, _ := fs.Sub(webFS, "web")
	now := webServer(t, static)
	next := webServer(t, webCopy(t, map[string]string{
		"assets/app.css": "/* cambio de prueba */",
		"vendor/foliate/vendor/pdfjs/cmaps/UniJIS-UTF16-H.bcmap": "x",
	}))
	if out, err := exec.Command(node, "testdata/sw_prueba.mjs", now.URL, next.URL).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}
