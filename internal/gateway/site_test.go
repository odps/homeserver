package gateway

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// Una app con su propio puerto (Dossier): el login de la pasarela en /_hs/,
// todo lo demás a la app tal cual, con la identidad, el host público y HTTPS.
func TestSiteApp(t *testing.T) {
	h := newHarness(t)
	var got *http.Request
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Clone(r.Context())
		switch r.URL.Path {
		case "/salir":
			http.Redirect(w, r, "http://"+r.Host+"/login?x=1", http.StatusTemporaryRedirect)
		case "/interna":
			http.Redirect(w, r, "http://127.0.0.1:8116/welcome", http.StatusTemporaryRedirect)
		case "/fuera":
			http.Redirect(w, r, "https://ejemplo.com/a", http.StatusTemporaryRedirect)
		case "/fill":
			w.Header().Set("Cross-Origin-Opener-Policy", "unsafe-none")
			io.WriteString(w, "fill")
		default:
			io.WriteString(w, "dossier:"+r.URL.Path)
		}
	}))
	defer backend.Close()
	h.g.apps["dossier"] = appSpec{Name: "dossier", Port: portOf(t, backend), Title: "Dossier", Site: &siteSpec{Listen: "127.0.0.1:0", PublicPort: 8443}}
	site := httptest.NewServer(h.g.siteHandler("dossier"))
	defer site.Close()
	c := h.client()

	// Sin sesión: al login de la pasarela, que se pinta con sus estilos.
	req, _ := http.NewRequest("GET", site.URL+"/applications?id=3", nil)
	req.Header.Set("Accept", "text/html")
	resp, _ := c.Do(req)
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/_hs/_login?next=%2Fapplications%3Fid%3D3" {
		t.Fatalf("sin sesión: %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}
	resp, _ = c.Get(site.URL + "/_hs/_login?next=%2Fapplications")
	body, _ := io.ReadAll(resp.Body)
	for _, want := range []string{`action="/_hs/_login"`, `href="/_hs/static/`, `/app.css"`, `value="/applications"`, "Dossier"} {
		if !strings.Contains(string(body), want) {
			t.Errorf("login: falta %q", want)
		}
	}
	if resp, _ := c.Get(site.URL + "/_hs/static/app.css"); resp.StatusCode != 200 {
		t.Fatalf("estilos: %d", resp.StatusCode)
	}

	// Entrar: una cuenta con la app; next no puede ir a la pasarela ni fuera.
	pass, err := h.g.users.create("ana", "Ana", []string{"dossier"}, "usuario")
	if err != nil {
		t.Fatal(err)
	}
	for next, want := range map[string]string{"/applications?id=3": "/applications?id=3", "/_hs/_login": "/", "//malo.com/x": "/", "/_hs/_cuenta": "/_hs/_cuenta"} {
		c = h.client() // con una sesión abierta también valdría
		resp, _ = c.PostForm(site.URL+"/_hs/_login", url.Values{"username": {"ana"}, "password": {pass}, "next": {next}})
		if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != want {
			t.Fatalf("login con next %q: %d %q", next, resp.StatusCode, resp.Header.Get("Location"))
		}
	}
	u, _ := url.Parse(site.URL)
	c.Jar.SetCookies(u, resp.Cookies())

	// A la app: la ruta entera, la identidad, el host público y HTTPS; sin las
	// cookies ni las cabeceras de la pasarela.
	req, _ = http.NewRequest("GET", site.URL+"/profile?tab=2", nil)
	req.Header.Set("X-Auth-User", "intruso")
	resp, _ = c.Do(req)
	body, _ = io.ReadAll(resp.Body)
	if resp.StatusCode != 200 || string(body) != "dossier:/profile" || got.URL.RawQuery != "tab=2" || got.Header.Get("X-Auth-User") != "ana" ||
		got.Header.Get("X-Forwarded-Proto") != "https" || got.Host != u.Host || strings.Contains(got.Header.Get("Cookie"), appCookie) {
		t.Fatalf("proxy: %d %s %+v", resp.StatusCode, body, got.Header)
	}
	// Redirecciones de la app a sí misma: rutas locales; las de fuera, igual.
	for path, want := range map[string]string{"/salir": "/login?x=1", "/interna": "/welcome", "/fuera": "https://ejemplo.com/a"} {
		resp, _ = c.Get(site.URL + path)
		if resp.Header.Get("Location") != want {
			t.Errorf("%s: Location %q, quería %q", path, resp.Header.Get("Location"), want)
		}
	}
	// La Cross-Origin-Opener-Policy de la app manda sobre la de la pasarela.
	for path, want := range map[string]string{"/fill": "unsafe-none", "/profile": "same-origin"} {
		resp, _ = c.Get(site.URL + path)
		if got := resp.Header.Values("Cross-Origin-Opener-Policy"); len(got) != 1 || got[0] != want {
			t.Errorf("%s: Cross-Origin-Opener-Policy %q, quería %q", path, got, want)
		}
	}
	// Lo de la pasarela que no existe no llega a la app.
	if resp, _ := c.Get(site.URL + "/_hs/otra"); resp.StatusCode != 404 {
		t.Fatalf("/_hs/otra: %d", resp.StatusCode)
	}

	// Una cuenta sin la app entra, pero la app no se abre: mandarla otra vez a entrar
	// daría vueltas.
	p2, _ := h.g.users.create("luis", "Luis", []string{"hola"}, "usuario")
	c2 := h.client()
	resp, _ = c2.PostForm(site.URL+"/_hs/_login", url.Values{"username": {"luis"}, "password": {p2}, "next": {"/"}})
	c2.Jar.SetCookies(u, resp.Cookies())
	got = nil
	req, _ = http.NewRequest("GET", site.URL+"/", nil)
	req.Header.Set("Accept", "text/html")
	if resp, _ = c2.Do(req); resp.StatusCode != http.StatusForbidden || got != nil {
		t.Fatalf("cuenta sin la app: %d", resp.StatusCode)
	}

	// Por el puerto normal, /dossier/… lleva a su dirección propia.
	resp, _ = c.Get(h.gw.URL + "/dossier/applications")
	gwHost, _ := url.Parse(h.gw.URL)
	if want := "https://" + gwHost.Hostname() + ":8443/applications"; resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != want {
		t.Fatalf("/dossier/: %d %q, quería %q", resp.StatusCode, resp.Header.Get("Location"), want)
	}
}
