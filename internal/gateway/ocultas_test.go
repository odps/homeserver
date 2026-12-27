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
	// El inicio: ni ocultas ni retiradas, las más usadas delante y el asistente al final.
	// Este lleva a donde se configura, así que solo le sale a quien puede.
	for administra, quiere := range map[bool]string{
		true: "Libros/libros/ Cartera/cartera/ Álbum/zeta/ Asistente/administracion/#asistente", false: "Libros/libros/ Cartera/cartera/ Álbum/zeta/",
	} {
		var salen []string
		for _, a := range h.g.tarjetas(httptest.NewRequest("GET", "/", nil), appUser{Apps: []string{"hola", "retirada", "zeta", "asistente", "cartera", "libros"}}, administra) {
			salen = append(salen, a.Titulo+a.Href)
		}
		if got := strings.Join(salen, " "); got != quiere {
			t.Errorf("en el inicio, administra %v: %s", administra, got)
		}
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
