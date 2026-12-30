package libros

import (
	"bytes"
	"encoding/json"
	"io"
	"io/fs"
	"maps"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"regexp"
	"strconv"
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

// Al salir no queda en el dispositivo nada de la persona, salvo lo que aún no se
// ha enviado y los libros descargados si dice que no (testdata/salir_prueba.mjs).
func TestSignOutForgets(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("sin node")
	}
	if out, err := exec.Command(node, "testdata/salir_prueba.mjs").CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}

// En un navegador que usan varias personas, lo de una no acaba en la cuenta de otra,
// y un cambio que tarda no tapa la página a la que se ha ido (testdata/persona_prueba.mjs).
func TestSharedBrowser(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("sin node")
	}
	if out, err := exec.Command(node, "testdata/persona_prueba.mjs").CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}

// De un libro no se ejecuta nada, y lo que se le quita no mueve la posición guardada
// (testdata/disarm_prueba.mjs).
func TestBookScripts(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("sin node")
	}
	if out, err := exec.Command(node, "testdata/disarm_prueba.mjs").CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}

var (
	reToken = regexp.MustCompile(`--([a-z0-9-]+): *(#[0-9a-f]{6});`)
	reSize  = regexp.MustCompile(`font-size: *([0-9.]+)rem`)
)

// luminance es la de WCAG de un color #rrggbb.
func luminance(hex string) float64 {
	sum := 0.0
	for i, weight := range []float64{0.2126, 0.7152, 0.0722} {
		n, _ := strconv.ParseUint(hex[1+2*i:3+2*i], 16, 8)
		v := float64(n) / 255
		if v <= 0.04045 {
			v /= 12.92
		} else {
			v = math.Pow((v+0.055)/1.055, 2.4)
		}
		sum += weight * v
	}
	return sum
}

func contrast(a, b string) float64 {
	x, y := luminance(a), luminance(b)
	return (max(x, y) + 0.05) / (min(x, y) + 0.05)
}

// Los textos se leen (4,5:1) y se ve el contorno de los controles (3:1) en los
// dos temas, son los de la suite, y ninguna letra baja de 12 px.
func TestReadableColors(t *testing.T) {
	b, err := webFS.ReadFile("web/assets/app.css")
	if err != nil {
		t.Fatal(err)
	}
	css := string(b)
	block := func(start string) map[string]string {
		t.Helper()
		_, rest, ok := strings.Cut(css, start)
		body, _, _ := strings.Cut(rest, "}")
		if !ok {
			t.Fatalf("no está %q", start)
		}
		out := map[string]string{}
		for _, m := range reToken.FindAllStringSubmatch(body, -1) {
			out[m[1]] = m[2]
		}
		return out
	}
	light, dark, system := block(":root {"), block(":root[data-theme=dark] {"), block(":root:not([data-theme=light]) {")
	if !maps.Equal(dark, system) {
		t.Errorf("el tema oscuro elegido y el del sistema no son iguales:\n%v\n%v", dark, system)
	}
	raw, err := os.ReadFile("../../platform/ui/tokens.json")
	if err != nil {
		t.Fatal(err)
	}
	var kit struct {
		Color []struct{ Name, Light, Dark string }
	}
	if err := json.Unmarshal(raw, &kit); err != nil {
		t.Fatal(err)
	}
	ours := map[string]string{"paper": "bg", "card": "surface", "rule-soft": "surface-2", "rule": "border", "field": "line", "ink": "text", "muted": "muted", "danger": "danger"}
	for _, c := range kit.Color {
		if v := ours[c.Name]; v != "" && (light[v] != c.Light || dark[v] != c.Dark) {
			t.Errorf("--%s es %s y %s; en la suite, %s, %s y %s", v, light[v], dark[v], c.Name, c.Light, c.Dark)
		}
	}
	for name, c := range map[string]map[string]string{"claro": light, "oscuro": dark} {
		check := func(front, back string, least float64) {
			t.Helper()
			if c[front] == "" || c[back] == "" {
				t.Fatalf("%s: falta %s o %s", name, front, back)
			}
			if got := contrast(c[front], c[back]); got < least {
				t.Errorf("%s: %s sobre %s da %.2f, quiero %.1f", name, front, back, got, least)
			}
		}
		for _, back := range []string{"bg", "surface", "surface-2"} {
			for _, front := range []string{"text", "muted", "accent", "new", "danger"} {
				check(front, back, 4.5)
			}
		}
		check("line", "bg", 3) // sobre surface-2 no va ningún contorno
		check("line", "surface", 3)
		check("accent", "accent-soft", 4.5)
		check("muted", "accent-soft", 4.5)
		check("new", "new-soft", 4.5)
		check("accent-text", "accent", 4.5)
		check("new-text", "new", 4.5)
	}
	for _, m := range reSize.FindAllStringSubmatch(css, -1) {
		if rem, _ := strconv.ParseFloat(m[1], 64); rem*16 < 12 {
			t.Errorf("letra de %s: %.1f px", m[0], rem*16)
		}
	}
}

// De Libros se tiene que poder salir a las demás apps en cualquier tamaño: en la barra
// lateral y, en el móvil, que no la tiene, en Inicio y en Perfil.
func TestBotonDeTodasLasApps(t *testing.T) {
	for file, want := range map[string]string{
		"web/index.html":        `<a class="suite" href="/" aria-label="Todas las apps">`,
		"web/assets/home.js":    `href: '/', 'aria-label': 'Todas las apps'`,
		"web/assets/profile.js": `href: '/' }, icon('apps'), 'Todas las apps'`,
	} {
		b, err := webFS.ReadFile(file)
		if err != nil || !strings.Contains(string(b), want) {
			t.Errorf("%s: falta %s (%v)", file, want, err)
		}
	}
}
