package gateway

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

// Cada app tiene el icono (y, si lo dice, el manifiesto) que enlaza su login.
func TestIconosDeLasApps(t *testing.T) {
	cat, err := loadApps(filepath.Join("..", "..", "deploy", "apps.json"))
	if err != nil {
		t.Fatal(err)
	}
	apps := cat.apps
	existe := func(app, p string) bool {
		_, err := os.Stat(filepath.Join("..", "..", "apps", app, "web", filepath.FromSlash(p)))
		return err == nil
	}
	for name, a := range apps {
		if a.Site != nil {
			continue // su login usa los de la pasarela
		}
		if icon := appIcon(name); icon != "/static/icon.svg" {
			p := strings.TrimPrefix(icon, "/"+name+"/")
			if !publicAsset(p) || !existe(name, p) {
				t.Errorf("%s: su icono %s no existe o no es público", name, icon)
			}
		} else if existe(name, iconoNormal) {
			t.Errorf("%s tiene icono y no se usa", name)
		}
		if conManifiesto[name] && !existe(name, "manifest.webmanifest") {
			t.Errorf("%s no tiene manifiesto", name)
		}
	}
	for name := range iconos {
		if _, ok := apps[name]; !ok && !slices.Contains(cat.retiradas, name) { // una retirada puede volver
			t.Errorf("iconos tiene una app que no existe: %s", name)
		}
	}
}

func TestPublicAsset(t *testing.T) {
	for p, want := range map[string]bool{
		"manifest.webmanifest": true, "assets/icon.svg": true, "static/icon.svg": true, "assets/icon-192.png": true,
		"assets/icon-x/otra.png": false, "assets/icon-/../../api/x.png": false, "static/app.css": false, "static/icon.svg/x": false, "": false,
	} {
		if publicAsset(p) != want {
			t.Errorf("publicAsset(%q) = %v", p, !want)
		}
	}
}

// El icono que enlaza el login se ve sin sesión. En el puerto propio de una app
// (Dossier) nada llega a la app sin sesión, y el login sigue pintándose entero.
func TestRecursosDelLoginSinSesion(t *testing.T) {
	h := newHarness(t)
	h.g.apps["agenda"] = h.g.apps["hola"]
	c := h.client()
	enlaces := func(base, login string) {
		t.Helper()
		resp, err := c.Get(base + login)
		if err != nil || resp.StatusCode != http.StatusOK {
			t.Fatalf("%s: %v %v", login, resp, err)
		}
		found := regexp.MustCompile(`<(?:link|img)[^>]* (?:href|src)="([^"]+)"`).FindAllStringSubmatch(body(t, resp), -1)
		if len(found) < 3 {
			t.Fatalf("%s: enlaces %v", login, found)
		}
		for _, m := range found {
			if resp, _ := c.Get(base + m[1]); resp.StatusCode != http.StatusOK {
				t.Errorf("%s enlaza %s: %d", login, m[1], resp.StatusCode)
			}
		}
	}
	enlaces(h.gw.URL, "/agenda/_login")
	enlaces(h.gw.URL, "/hola/_login")

	llegan := 0
	app := atiende(t, func(http.ResponseWriter, *http.Request) { llegan++ })
	h.g.apps["dossier"] = appSpec{Name: "dossier", Port: portOf(t, app), Title: "Dossier", Site: &siteSpec{Listen: "127.0.0.1:0", PublicPort: 8443}}
	site := httptest.NewServer(h.g.siteHandler("dossier"))
	defer site.Close()
	enlaces(site.URL, "/_hs/_login")
	for _, p := range []string{"/dossier/assets/icon-x.png", "/dossier/assets/icon.svg", "/dossier/static/icon.svg", "/dossier/manifest.webmanifest", "/icon.svg"} {
		req, _ := http.NewRequest("GET", site.URL+p, nil)
		req.Header.Set("Accept", "text/html")
		if resp, _ := c.Do(req); resp.StatusCode != http.StatusSeeOther || !strings.HasPrefix(resp.Header.Get("Location"), "/_hs/_login") {
			t.Errorf("%s sin sesión: %d %s", p, resp.StatusCode, resp.Header.Get("Location"))
		}
		if resp, _ := c.Get(site.URL + p); resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("%s sin sesión: %d", p, resp.StatusCode)
		}
	}
	if llegan > 0 {
		t.Errorf("%d peticiones sin sesión llegan a Dossier", llegan)
	}
}

// La cuenta dice cómo volver, cómo salir y cuándo acaba la sesión como muy tarde.
func TestPaginaDeCuenta(t *testing.T) {
	h := newHarness(t)
	a := h.g.apps["hola"]
	a.Title = "Series y pelis"
	h.g.apps["hola"] = a
	c := h.client()
	h.appLogin(t, c, "ana", []string{"hola"}, "usuario")
	s := h.g.appSessions.list(time.Now())[0]
	h.g.now = func() time.Time { return time.Now().Add(20 * dia) } // el uso no alarga el máximo
	defer func() { h.g.now = nil }()
	resp, _ := c.Get(h.gw.URL + "/hola/_cuenta")
	page := body(t, resp)
	for _, want := range []string{"Volver a Series y pelis", `href="/hola/"`, `action="/hola/_logout"`, "Salir",
		s.Created.Add(90 * dia).In(madrid).Format("02/01/2006"), "90 días como máximo"} {
		if !strings.Contains(page, want) {
			t.Errorf("falta %q", want)
		}
	}
	req, _ := http.NewRequest("POST", h.gw.URL+"/hola/_logout", nil)
	req.Header.Set("Origin", h.gw.URL)
	resp, _ = c.Do(req)
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/hola/_login" {
		t.Fatalf("salir: %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}
	// Libros lo lee en el navegador (app.js) para borrar la copia de quien sale.
	if !slices.ContainsFunc(resp.Cookies(), func(c *http.Cookie) bool {
		return c.Name == salidaCookie && c.Path == "/" && !c.HttpOnly && c.MaxAge > 0
	}) {
		t.Errorf("salir no lo deja dicho: %v", resp.Cookies())
	}
	if n := len(h.g.appSessions.list(time.Now())); n != 0 {
		t.Fatalf("tras salir quedan %d sesiones", n)
	}
}
