package gateway

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"homeserver/internal/gateway/hub"
)

const navegador = "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8"

// Cada error de la pasarela: a un navegador, una página; a los demás, el código y el
// texto de siempre, escritos aquí tal cual porque hay programas que los leen.
func TestPaginasDeError(t *testing.T) {
	h := newHarness(t)
	h.g.plazos = &plazos{cuerpo: cuerpoCorto, respuesta: 300 * time.Millisecond, subida: cuerpoCorto, sitioCuerpo: time.Second, sitio: time.Second, escritura: time.Second}
	h.g.apps = map[string]appSpec{
		"gastos": {Name: "gastos", Port: 1, Title: "Gastos"}, "lenta": {Name: "lenta", Port: portOf(t, lentas(t))},
		"apagada": {Name: "apagada", Port: 1, Title: "Apagada"},
		"dossier": {Name: "dossier", Port: 1, Title: "Dossier", Site: &siteSpec{PublicPort: 8443}},
	}
	os.MkdirAll(filepath.Join(h.g.svDir, "apagada"), 0o700)
	os.WriteFile(filepath.Join(h.g.svDir, "apagada", "down"), nil, 0o600)
	h.g.apps["muere"] = appSpec{Name: "muere", Port: portOf(t, mueren(t)), Title: "Muere"}
	site := httptest.NewServer(h.g.siteHandler("dossier"))
	defer site.Close()
	c := h.client()
	h.login(t, c)
	h.appLogin(t, c, "maria", []string{"gastos", "lenta", "apagada", "dossier", "muere"}, "usuario")
	c.Transport = &http.Transport{DisableCompression: true}

	const inocente = "zz-de-la-peticion-zz"
	for name, k := range map[string]struct {
		base, method, ruta string
		cab                map[string]string
		cuerpo             int64
		status             int
		texto              string // el de antes, sin el salto de línea
		dice, ir, refresh  string
	}{
		"no responde":         {ruta: "/gastos/x", status: 502, texto: "la app no responde", dice: "La app no responde", ir: `href="/">Todas las apps`, refresh: "5"},
		"en su puerto":        {base: site.URL, ruta: "/x", status: 502, texto: "la app no responde", dice: "Ir al inicio de Dossier", ir: `href="/"`, refresh: "5"},
		"muere a medias":      {ruta: "/muere/x", status: 502, texto: "la app no responde", dice: "La app no responde", ir: `href="/muere/"`},
		"apagada":             {ruta: "/apagada/", status: 502, texto: "la app no responde", dice: "La app está apagada", ir: `href="/apagada/"`},
		"un envío":            {method: "POST", ruta: "/gastos/x", status: 502, texto: "la app no responde", dice: "Mira si se ha guardado", ir: `href="/gastos/"`},
		"tarda":               {ruta: "/lenta/eterna", status: 504, texto: "la app tarda demasiado", dice: "La app tarda demasiado", ir: `href="/lenta/"`},
		"no existe la app":    {ruta: "/nada/x", status: 404, texto: "404 page not found", dice: "Aquí no hay nada", ir: `href="/"`},
		"ni sin barra":        {ruta: "/nada", status: 404, texto: "404 page not found", dice: "Aquí no hay nada", ir: `href="/"`},
		"ni su acceso":        {ruta: "/nada/_login", status: 404, texto: "404 page not found", dice: "Aquí no hay nada", ir: `href="/"`},
		"no existe la ruta":   {ruta: "/gastos/_nada", status: 404, texto: "404 page not found", dice: "Aquí no hay nada", ir: `href="/gastos/"`},
		"ni en su puerto":     {base: site.URL, ruta: "/_hs/nada", status: 404, texto: "404 page not found", dice: "Aquí no hay nada", ir: `href="/"`},
		"ni en el panel":      {ruta: "/panel/frag/nada", status: 404, texto: "404 page not found", dice: "Aquí no hay nada", ir: `href="/"`},
		"otro origen":         {method: "POST", ruta: "/gastos/x", cab: map[string]string{"Origin": "https://" + inocente + ".example"}, status: 403, texto: "origen no permitido", dice: "No se ha aceptado el envío", ir: `href="/gastos/"`},
		"formulario viejo":    {method: "POST", ruta: "/panel/restart", status: 403, texto: "formulario caducado, recarga la página", dice: "El formulario ha caducado", ir: `href="/administracion/">Volver a Administración`},
		"el de la cuenta":     {method: "POST", ruta: "/gastos/_cuenta", status: 403, texto: "formulario caducado, recarga la página", dice: "El formulario ha caducado", ir: `href="/gastos/_cuenta"`},
		"demasiado grande":    {method: "POST", ruta: "/gastos/x", cuerpo: 2 << 20, status: 413, texto: "Es demasiado grande: aquí se admiten 1 MB como máximo.", dice: "Es demasiado grande", ir: `href="/gastos/"`},
		"subida que no llega": {method: "POST", ruta: "/lenta/subir", cuerpo: 100, status: 504, texto: "La subida ha tardado demasiado y no se ha guardado. Prueba con una conexión mejor o con menos archivos a la vez.", dice: "La subida ha tardado demasiado", ir: `href="/lenta/"`},
	} {
		t.Run(name, func(t *testing.T) {
			if k.method == "" {
				k.method = "GET"
			}
			if k.base == "" {
				k.base = h.gw.URL
			}
			pide := func(cab map[string]string) (*http.Response, string) {
				var b io.Reader
				if k.cuerpo > 0 {
					r, w := io.Pipe() // promete un cuerpo y no lo manda
					defer w.Close()
					b = r
				}
				req, _ := http.NewRequest(k.method, k.base+k.ruta+"?q="+inocente, b)
				req.ContentLength = k.cuerpo
				req.Header.Set("User-Agent", inocente)
				for _, m := range []map[string]string{k.cab, cab} {
					for k, v := range m {
						req.Header.Set(k, v)
					}
				}
				resp, err := c.Do(req)
				if err != nil {
					t.Fatal(err)
				}
				return resp, body(t, resp)
			}

			resp, page := pide(map[string]string{"Accept": navegador, "Sec-Fetch-Mode": "navigate"})
			if resp.StatusCode != k.status || resp.Header.Get("Content-Type") != "text/html; charset=utf-8" || resp.Header.Get("Refresh") != k.refresh ||
				resp.Header.Get("Content-Security-Policy") != falloCSP || resp.Header.Get("Cache-Control") != "no-store" || resp.Header.Get("X-Frame-Options") != "DENY" {
				t.Errorf("la página: %d %v", resp.StatusCode, resp.Header)
			}
			css := `href="/static/fallo.css?v=`
			if k.base == site.URL {
				css = `href="/_hs/static/fallo.css?v=` // lo demás de su puerto es de la app
			}
			for _, want := range []string{"<!doctype html>", k.dice, k.ir, css} {
				if !strings.Contains(page, want) {
					t.Errorf("la página no lleva %q:\n%s", want, page)
				}
			}
			if strings.Contains(page, "<script") || strings.Contains(page, "style=") || strings.Contains(page, inocente) {
				t.Errorf("lleva algo que no debe:\n%s", page)
			}
			if again := strings.Contains(page, "Probar otra vez"); again != (k.method == "GET" && k.status >= 500) {
				t.Errorf("«Probar otra vez»: %v", again)
			}
			if sola := strings.Contains(page, "vuelve a probar sola"); sola != (k.refresh != "") {
				t.Errorf("dice que vuelve a probar sola: %v", sola)
			}

			for quien, cab := range map[string]map[string]string{
				"un programa":          {"Accept": "*/*"},
				"sin Accept":           {"Accept": ""},
				"JSON":                 {"Accept": "application/json"},
				"un fetch":             {"Accept": "text/html", "Sec-Fetch-Mode": "cors"},
				"un fetch sin CORS":    {"Accept": "*/*", "Sec-Fetch-Mode": "no-cors"},
				"un fetch del panel":   {"Accept": "text/html", "Sec-Fetch-Mode": "same-origin"},
				"no quiere una página": {"Accept": "text/html;q=0, */*"},
			} {
				resp, got := pide(cab)
				if resp.StatusCode != k.status || got != k.texto+"\n" || resp.Header.Get("Content-Type") != "text/plain; charset=utf-8" ||
					resp.Header.Get("Refresh") != "" || resp.Header.Get("Cache-Control") != "" || resp.Header.Get("Content-Security-Policy") != "" {
					t.Errorf("%s: %d %q %v", quien, resp.StatusCode, got, resp.Header)
				}
			}
		})
	}
}

// mueren hace de una app que acepta la petición y muere con ella a medias.
func mueren(t *testing.T) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) }))
	t.Cleanup(srv.Close)
	return srv
}

// Quién ve una página: solo un navegador que la va a enseñar.
func TestEsPagina(t *testing.T) {
	for _, c := range []struct {
		method, ruta, accept, mode string
		want                       bool
	}{
		{"GET", "/gastos/", navegador, "navigate", true},
		{"GET", "/gastos/", navegador, "", true}, // un navegador antiguo
		{"HEAD", "/gastos/", navegador, "", true},
		{"POST", "/gastos/nuevo", navegador, "navigate", true},
		{"POST", "/gastos/nuevo", navegador, "", false},
		{"GET", "/gastos/", "TEXT/HTML ; q=0.5", "", true},
		{"GET", "/gastos/", "*/*", "navigate", false},
		{"GET", "/gastos/", "text/*", "navigate", false},
		{"GET", "/gastos/", "", "", false},
		{"GET", "/gastos/", "text/html;q=0", "", false},
		{"GET", "/gastos/", navegador, "cors", false},
		{"PUT", "/gastos/x", navegador, "navigate", false},
		{"DELETE", "/gastos/x", navegador, "navigate", false},
		{"PROPFIND", "/agenda/x", navegador, "navigate", false},
		{"GET", "/gastos/mcp", navegador, "navigate", false},
		{"POST", "/gastos/mcp", navegador, "navigate", false},
		{"POST", "/api/mcp", navegador, "navigate", false},
		{"GET", "/agenda/dav", navegador, "navigate", false},
		{"GET", "/agenda/dav/ana/x.ics", navegador, "navigate", false},
		{"GET", "/agenda/davila", navegador, "navigate", true},
	} {
		r := httptest.NewRequest(c.method, c.ruta, nil)
		r.Header.Set("Accept", c.accept)
		if c.mode != "" {
			r.Header.Set("Sec-Fetch-Mode", c.mode)
		}
		if got := esPagina(r); got != c.want {
			t.Errorf("%+v: %v", c, got)
		}
	}
}

// El servidor lleno: el mismo reparto, sin haber llegado a ninguna app.
func TestPaginaDeServidorOcupado(t *testing.T) {
	h := newHarness(t)
	for accept, want := range map[string]string{navegador: "El servidor está ocupado", "*/*": "ocupado\n"} {
		r := httptest.NewRequest("GET", "/hola/", nil)
		r.Header.Set("Accept", accept)
		w := httptest.NewRecorder()
		h.g.limitInflight(0, http.NotFoundHandler()).ServeHTTP(w, r)
		if w.Code != 503 || !strings.Contains(w.Body.String(), want) || accept == "*/*" && w.Body.String() != want {
			t.Errorf("%s: %d %q", accept, w.Code, w.Body)
		}
	}
}

// Los colores y las medidas de fallo.css son los de las apps, menos el acento.
func TestFalloComoLasApps(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "platform", "ui", "tokens.css"))
	if err != nil {
		t.Fatal(err)
	}
	css := string(estaticos()["fallo.css"].datos)
	temas := func(css string) (out []map[string]string) {
		for _, bloque := range regexp.MustCompile(`:root \{([^}]*)\}`).FindAllStringSubmatch(css, -1) {
			m := map[string]string{}
			for _, v := range regexp.MustCompile(`--([a-z0-9-]+): ([^;]+);`).FindAllStringSubmatch(bloque[1], -1) {
				m[v[1]] = v[2]
			}
			out = append(out, m)
		}
		return out
	}
	mias, suyas := temas(css), temas(string(b))
	if len(mias) != 2 || len(suyas) != 2 {
		t.Fatalf("%d y %d temas, quiero el claro y el oscuro", len(mias), len(suyas))
	}
	for i, tema := range []string{"claro", "oscuro"} {
		for k, v := range mias[i] {
			if want := suyas[i][k]; k != "accent" && v != want {
				t.Errorf("%s: --%s es %s; en platform/ui/tokens.css, %q", tema, k, v, want)
			}
		}
		for k := range suyas[i] {
			if i == 1 && mias[0][k] != "" && mias[1][k] == "" {
				t.Errorf("a --%s le falta el oscuro", k)
			}
		}
		for _, k := range []string{"ink", "ink-2", "muted", "accent"} {
			if r := contraste(t, mias[i][k], mias[i]["paper"]); r < 4.5 {
				t.Errorf("%s: --%s se lee mal: %.2f:1", tema, k, r)
			}
		}
		if r := contraste(t, mias[i]["field"], mias[i]["paper"]); r < 3 {
			t.Errorf("%s: el borde de los botones no se ve: %.2f:1", tema, r)
		}
	}
	for _, v := range regexp.MustCompile(`var\(--([a-z0-9-]+)\)`).FindAllStringSubmatch(css, -1) {
		if mias[0][v[1]] == "" {
			t.Errorf("--%s no está definida", v[1])
		}
	}
	page, _ := webFS.ReadFile("web/fallo.html")
	for i, accent := range []string{hub.Accent.Light, hub.Accent.Dark} {
		if mias[i]["accent"] != accent {
			t.Errorf("el acento no es el del inicio: %s", mias[i]["accent"])
		}
		if !strings.Contains(string(page), `content="`+mias[i]["paper"]+`"`) {
			t.Error("el theme-color de fallo.html no es el fondo")
		}
	}
}
