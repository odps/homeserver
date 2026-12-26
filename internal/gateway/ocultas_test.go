package gateway

import (
	"net/http"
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

	_, crear, _ := strings.Cut(frag("users"), "Crear usuario")
	if strings.Contains(crear, `value="hola"`) || !strings.Contains(crear, `value="libros"`) {
		t.Error("una cuenta nueva: se ofrece la oculta, o falta la normal")
	}
	h.g.users.create("maria", "María", []string{"hola"}, "usuario")
	if gestionar, _, _ := strings.Cut(frag("users"), "Crear usuario"); !strings.Contains(gestionar, `value="hola" checked`) {
		t.Error("al gestionar una cuenta no sale su app oculta: guardar se la quitaría")
	}
}
