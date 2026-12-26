package gateway

import (
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"homeserver/platform/builds"
)

// El updater solo reinicia lo que cambia: que una app siga en una release anterior no
// es un fallo, y el panel lo cuenta sin alarmar.
func TestVersionesQueNoSonLaActiva(t *testing.T) {
	const (
		vieja   = "v20260101.100000-aaaaaaa"
		activa  = "v20260202.100000-bbbbbbb"
		nueva   = "v20260303.100000-ccccccc" // de antes de volver atrás
		borrada = "v20251201.100000-ddddddd" // ya no está en el disco
	)
	h := newHarness(t)
	uno, dos := strings.Repeat("1", 64), strings.Repeat("2", 64)
	for tag, units := range map[string]map[string]string{
		vieja:  {"igual": uno, "distinta": uno},
		activa: {"igual": uno, "distinta": dos, "borrada": uno, "futura": uno, "aldia": uno},
		nueva:  {"futura": uno},
	} {
		dir := filepath.Join(h.g.srvDir, "releases", tag)
		os.MkdirAll(dir, 0o700)
		b, err := builds.New(units).Encode()
		if err != nil {
			t.Fatal(err)
		}
		os.WriteFile(filepath.Join(dir, builds.FileName), b, 0o600)
	}
	h.g.apps = map[string]appSpec{}
	for name, version := range map[string]string{
		"aldia": activa, "igual": vieja, "distinta": vieja, "borrada": borrada, "futura": nueva,
		"dossier": "1.15.3", "muda": "", "rara": "../../" + vieja,
	} {
		app := atiende(t, func(w http.ResponseWriter, r *http.Request) {
			io.WriteString(w, `{"version":"`+version+`","db":"ok"}`)
		})
		h.g.apps[name] = appSpec{Name: name, Port: portOf(t, app), Hidden: name == "borrada"}
	}

	// En dos pasos, porque hay Windows que no dejan crear el enlace current.
	list := h.g.appStatuses(context.Background())
	h.g.compareVersions(list, activa)
	got := map[string]appStatus{}
	for _, a := range list {
		if !a.OK || a.Error != "" {
			t.Errorf("%s se da por mala: %+v", a.Name, a)
		}
		got[a.Name] = a
	}
	for name, want := range map[string]struct {
		other     string
		unchanged bool
	}{
		"aldia": {"", false}, "igual": {vieja, true}, "distinta": {vieja, false}, "borrada": {borrada, false},
		"futura": {nueva, false}, "dossier": {"1.15.3", false}, "muda": {"", false}, "rara": {"../../" + vieja, false},
	} {
		if a := got[name]; a.Other != want.other || a.Unchanged != want.unchanged {
			t.Errorf("%s: %q %v, quiero %q %v", name, a.Other, a.Unchanged, want.other, want.unchanged)
		}
	}

	if err := os.Symlink(filepath.Join("releases", activa), filepath.Join(h.g.srvDir, "current")); err != nil {
		t.Skip("este sistema no deja crear enlaces:", err)
	}
	h.g.estados.olvidar()
	c := h.client()
	h.login(t, c)
	resp, err := c.Get(h.gw.URL + "/administracion/")
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, resp)
	if n := strings.Count(page, `sin cambios desde <span class="mono">`+vieja+`</span>`); n != 1 {
		t.Errorf("«sin cambios desde» sale %d veces", n)
	}
	// La versión activa es la de current, no la de la pasarela, que también puede ser de
	// una release anterior.
	if !strings.Contains(page, `Versión activa: <span class="chip mono">`+activa+`</span>`) {
		t.Error("no sale la versión activa")
	}
	apps := page[strings.Index(page, `id="h-apps"`):strings.Index(page, `id="h-phone"`)]
	if strings.Contains(apps, activa) || strings.Contains(apps, "is-bad") || !strings.Contains(apps, `funcionando · <span class="mono">`+borrada) {
		t.Errorf("la sección de apps:\n%s", apps)
	}
}
