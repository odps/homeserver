package gateway

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Una app con "hidden" en apps.json no tiene tarjeta ni se ofrece a una cuenta
// nueva, pero el panel la sigue vigilando y quien ya la tenía la conserva.
func TestAppsOcultas(t *testing.T) {
	fich := filepath.Join(t.TempDir(), "apps.json")
	os.WriteFile(fich, []byte(`{"apps":[{"name":"hola","port":1,"hidden":true},{"name":"libros","port":2}]}`), 0o600)
	cat, err := loadApps(fich)
	if err != nil || !cat.apps["hola"].Hidden || cat.apps["libros"].Hidden {
		t.Fatalf("apps.json: %v %+v", err, cat)
	}

	h := newHarness(t)
	caida := atiende(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusServiceUnavailable) })
	h.g.apps["libros"] = appSpec{Name: "libros", Port: h.g.apps["hola"].Port}
	h.g.apps["hola"] = appSpec{Name: "hola", Port: portOf(t, caida), Hidden: true}
	h.g.apps["cartera"], h.g.apps["zeta"], h.g.apps["asistente"] = appSpec{Name: "cartera"}, appSpec{Name: "zeta", Title: "Álbum"}, appSpec{Name: "asistente"}
	// El inicio: ni ocultas ni retiradas, y las más usadas delante. El asistente abre su chat a
	// la cuenta unida a él; a otra le sale al final, y solo si puede configurarlo.
	if err := writeEnvFile(h.g.assistantPath("claves.env"), map[string]string{"APPS_USER": "ana"}); err != nil {
		t.Fatal(err)
	}
	const demas = "Libros/libros/ Cartera/cartera/ Álbum/zeta/"
	for _, c := range []struct {
		user       string
		administra bool
		quiere     string
	}{
		{"ana", true, "Libros/libros/ Cartera/cartera/ Álbum/zeta/ Asistente/asistente/"},
		{"ana", false, "Libros/libros/ Cartera/cartera/ Álbum/zeta/ Asistente/asistente/"},
		{"luis", true, demas + " Asistente/administracion/#asistente"},
		{"luis", false, demas},
		{"", false, demas},
	} {
		var salen []string
		for _, a := range h.g.tarjetas(httptest.NewRequest("GET", "/", nil), c.user, appUser{Apps: []string{"hola", "retirada", "zeta", "asistente", "cartera", "libros"}}, c.administra) {
			salen = append(salen, a.Titulo+a.Href)
			if a.Titulo == "Asistente" && (a.Icono == "/asistente/static/icon.svg") != (c.user == "ana") {
				t.Errorf("icono del asistente para %q: %q", c.user, a.Icono)
			}
		}
		if got := strings.Join(salen, " "); got != c.quiere {
			t.Errorf("en el inicio de %q, administra %v: %s", c.user, c.administra, got)
		}
	}
	// Sin cuenta elegida, el asistente no es de nadie.
	if err := writeEnvFile(h.g.assistantPath("claves.env"), map[string]string{"TELEGRAM_USER_ID": "42"}); err != nil {
		t.Fatal(err)
	}
	if got := h.g.tarjetas(httptest.NewRequest("GET", "/", nil), "ana", appUser{Apps: []string{"asistente"}}, false); len(got) != 0 {
		t.Errorf("sin APPS_USER sale el chat: %+v", got)
	}
	delete(h.g.apps, "cartera")
	delete(h.g.apps, "zeta")
	delete(h.g.apps, "asistente")
	c := h.client()
	h.login(t, c)
	frag := func(sec string) string {
		resp, err := c.Get(h.gw.URL + "/panel/frag/" + sec)
		if err != nil || resp.StatusCode != 200 {
			t.Fatalf("%s: %v %v", sec, err, resp)
		}
		return body(t, resp)
	}

	html := frag("apps")
	if strings.Contains(html, `href="/hola/"`) || !strings.Contains(html, `href="/libros/"`) {
		t.Error("la app oculta tiene tarjeta, o la normal no")
	}
	if _, ocultas, ok := strings.Cut(html, "Apps ocultas"); !ok || !strings.Contains(ocultas, "hola") || !strings.Contains(ocultas, "caída") {
		t.Error("la app oculta no se vigila en el panel")
	}
	if !strings.Contains(frag("resumen"), "caída: <strong>hola</strong>") {
		t.Error("el resumen no avisa de una app oculta caída")
	}

	_, crear, _ := strings.Cut(frag("users"), "Crear cuenta")
	if strings.Contains(crear, `value="hola"`) || !strings.Contains(crear, `value="libros"`) {
		t.Error("una cuenta nueva: se ofrece la oculta, o falta la normal")
	}
	h.g.users.create("maria", "María", []string{"hola"}, "usuario")
	if gestionar, _, _ := strings.Cut(frag("users"), "Crear cuenta"); !strings.Contains(gestionar, `value="hola" checked`) {
		t.Error("al gestionar una cuenta no sale su app oculta: guardar se la quitaría")
	}
}
