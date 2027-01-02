package gateway

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"homeserver/platform/httpx"
)

// Una app que va dentro de otra no tiene tarjeta si la cuenta tiene las dos; a las apps se les
// dice con cuáles van, y solo entre ellas puede una mandar a la otra.
func TestAppsJuntas(t *testing.T) {
	h := newHarness(t)
	visto := make(chan http.Header, 1)
	app := atiende(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" { // Administración la mira por su cuenta
			return
		}
		visto <- r.Header.Clone()
		if to := r.URL.Query().Get("a"); to != "" {
			w.Header().Set(httpx.VuelveHeader, to)
		}
		http.Redirect(w, r, "/?desde=1#h3", http.StatusSeeOther)
	})
	port := portOf(t, app)
	for _, a := range []appSpec{{Name: "agenda"}, {Name: "habitos", Inside: "agenda"}, {Name: "libros"}} {
		a.Port = port
		h.g.apps[a.Name] = a
	}
	todas := appUser{Apps: []string{"agenda", "habitos", "libros"}}
	dentro := func(u appUser) (out []string) {
		for _, c := range h.g.tarjetas(httptest.NewRequest("GET", "/", nil), "ana", u, false) {
			out = append(out, c.App+">"+c.Dentro)
		}
		return out
	}
	if got := dentro(todas); !slices.Equal(got, []string{"libros>", "agenda>", "habitos>agenda"}) {
		t.Errorf("con las dos: %v", got)
	}
	if got := dentro(appUser{Apps: []string{"habitos"}}); !slices.Equal(got, []string{"habitos>"}) {
		t.Errorf("sin la agenda, la suya se queda: %v", got)
	}
	if got := sueltas(h.g.tarjetas(httptest.NewRequest("GET", "/", nil), "ana", todas, false)); len(got) != 2 {
		t.Errorf("en el inicio: %+v", got)
	}

	// Fuera del inicio se dice dónde está; la que va suelta, sin más. Su permiso sigue siendo aparte.
	if a, b := h.g.tituloEn("habitos", todas), h.g.tituloEn("habitos", appUser{Apps: []string{"habitos"}}); a != "Habitos, en Agenda" || b != "Habitos" {
		t.Errorf("títulos: %q y %q", a, b)
	}
	admin := h.client()
	h.login(t, admin)
	for _, sec := range []string{"users", "apps", "security"} {
		resp, err := admin.Get(h.gw.URL + "/panel/frag/" + sec)
		if err != nil {
			t.Fatal(err)
		}
		html := body(t, resp)
		if !strings.Contains(html, "Habitos, en Agenda") || sec != "apps" && !strings.Contains(html, `name="apps" value="habitos"`) {
			t.Errorf("Administración, %s: no dice dónde va o no tiene su casilla", sec)
		}
	}

	ana, luis := h.client(), h.client()
	h.appLogin(t, ana, "ana", todas.Apps, "usuario")
	h.appLogin(t, luis, "luis", []string{"habitos"}, "usuario")
	clients := map[string]*http.Client{"ana": ana, "luis": luis}
	for _, c := range []struct{ user, path, juntas, loc string }{
		{"ana", "/habitos/", "agenda", "/habitos/?desde=1#h3"},
		{"ana", "/habitos/?a=agenda", "agenda", "/agenda/?desde=1#h3"},
		{"ana", "/habitos/?a=libros", "agenda", "/habitos/?desde=1#h3"},
		{"ana", "/agenda/", "habitos", "/agenda/?desde=1#h3"},
		{"ana", "/libros/", "", "/libros/?desde=1#h3"},
		{"luis", "/habitos/?a=agenda", "", "/habitos/?desde=1#h3"},
	} {
		req, _ := http.NewRequest("GET", h.gw.URL+c.path, nil)
		req.Header.Set(httpx.JuntasHeader, "libros") // de fuera no vale
		resp, err := clients[c.user].Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if got := strings.Join((<-visto).Values(httpx.JuntasHeader), ","); got != c.juntas {
			t.Errorf("%s en %s: va con %q", c.user, c.path, got)
		}
		if got := resp.Header.Get("Location"); got != c.loc || resp.Header.Get(httpx.VuelveHeader) != "" {
			t.Errorf("%s en %s: lleva a %q", c.user, c.path, got)
		}
	}
}
