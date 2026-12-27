package gateway

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

// Al mudarse a la carcasa común, Administración no pierde nada: cada sección con su
// ancla, y cada cosa que se podía hacer, con su formulario.
func TestAdministracionEntera(t *testing.T) {
	h := newHarness(t)
	g := h.g
	c := h.client()
	h.login(t, c)
	g.apps["asistente"] = appSpec{Name: "asistente", Port: 1}
	g.users.create("ana", "Ana", []string{"hola"}, "admin")
	g.users.create("luis", "Luis", []string{"hola"}, "usuario")
	g.appSessions.abre(session{User: "luis", IP: "203.0.113.7", Agent: "x"}, time.Now())
	g.tokens.create("agente", "", []string{"hola"}, 0)
	g.sessions.abre(session{IP: "203.0.113.7", Agent: "x"}, time.Now())
	os.MkdirAll(filepath.Dir(g.assistantPath("claves.env")), 0o700)
	writeEnvFile(g.assistantPath("claves.env"), map[string]string{"TELEGRAM_TOKEN": "123:abc", "TELEGRAM_USER_ID": "42"})
	paginas := func(ruta string) string {
		resp, err := c.Get(h.gw.URL + ruta)
		if err != nil || resp.StatusCode != http.StatusOK {
			t.Fatalf("%s: %v %v", ruta, resp, err)
		}
		return body(t, resp)
	}
	page := paginas(rutaAdministracion)
	for _, sec := range []string{"resumen", "apps", "phone", "deploys", "copias", "users", "asistente", "avisos", "security"} {
		if !strings.Contains(page, `<section id="`+sec+`"`) || !strings.Contains(page, `href="#`+sec+`"`) {
			t.Errorf("falta la sección %s o su enlace", sec)
		}
		if frag := paginas("/panel/frag/" + sec); strings.Contains(frag, "<html") {
			t.Errorf("%s: el fragmento es una página entera", sec)
		}
	}
	for _, quiere := range []string{`class="hub" href="/"`, `action="/logout"`, `rel="manifest" href="/static/manifest.webmanifest"`,
		`name="misma"`, `name="con_seguridad"`} {
		if !strings.Contains(page, quiere) {
			t.Errorf("falta %s", quiere)
		}
	}
	// Con una clave de copias salen los formularios que faltan.
	sin := page
	writeJSONFile(g.backupPath("state", "copias.json"), backupConfig{Recipient: "age1x"})
	page += paginas("/panel/frag/copias")
	formularios := regexp.MustCompile(`(?s)<form[^>]* action="([^"]+)".*?</form>`).FindAllStringSubmatch(page, -1)
	hay := func(ruta, accion string) bool {
		return slices.ContainsFunc(formularios, func(f []string) bool {
			return f[1] == ruta && strings.Contains(f[0], `name="csrf"`) && (accion == "" || strings.Contains(f[0], `name="action" value="`+accion+`"`))
		})
	}
	for ruta, acciones := range map[string]string{
		"/panel/restart": "", "/panel/sessions/revoke": "", "/panel/tokens": "", "/panel/tokens/revoke": "",
		"/panel/users": "create update toggle reset delete revoke-session", "/panel/asistente": "clear",
		"/panel/avisos": "test", "/panel/copias": "add_key generate save now",
	} {
		if !hay(ruta, "") {
			t.Errorf("no queda ningún formulario a %s", ruta)
		}
		for _, a := range strings.Fields(acciones) {
			if !hay(ruta, a) {
				t.Errorf("no queda ninguna forma de hacer «%s» en %s", a, ruta)
			}
		}
	}
	if strings.Contains(sin, "style=") || regexp.MustCompile(`<script(?:[^>]*src=)?[^>]*>[^<]`).MatchString(sin) {
		t.Error("lleva estilos o scripts en línea, que la CSP prohíbe")
	}
}

// Un formulario que no vale no se pierde: se dice por qué y sigue escrito.
func TestCuentaNuevaQueNoVale(t *testing.T) {
	h := newHarness(t)
	c := h.client()
	h.login(t, c)
	h.g.users.create("ana", "Ana", []string{"hola"}, "usuario")
	csrf := h.g.sessions.list(time.Now())[0].CSRF
	resp, err := c.PostForm(h.gw.URL+"/panel/users", url.Values{"csrf": {csrf}, "action": {"create"}, "username": {"ana"}, "name": {"Otra Ana"}, "apps": {"hola"}, "role": {"usuario"}})
	if err != nil || resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("%v %v", resp, err)
	}
	page := body(t, resp)
	for _, quiere := range []string{`class="toast error" role="alert"`, `name="name" value="Otra Ana"`, `value="hola" checked`,
		`name="username" value="ana" autofocus`} { // la página es larga: lleva a donde hay que corregir
		if !strings.Contains(page, quiere) {
			t.Errorf("falta %s", quiere)
		}
	}
}

// Las casillas sin marcar no llegan: una página de avisos abierta antes de actualizar no
// tiene la de Seguridad, y guardarla no puede apagarla.
func TestAvisosDeUnaPaginaDeAntes(t *testing.T) {
	c := defaultAlerts()
	if !c.Security.On {
		t.Fatal("de serie no están encendidos")
	}
	for _, paso := range []struct {
		extra string
		on    bool
	}{{"", true}, {"&con_seguridad=1", false}, {"", false}, {"&con_seguridad=1&security=1", true}} {
		r := httptest.NewRequest("POST", "/panel/avisos", strings.NewReader("chapters_at=20:00&news_at=07:30&news_per_section=3&network_minutes=3"+
			"&battery_low=25&battery_high=90&temp_battery=45&temp_cpu=80&apps_minutes=5&disk_gb=2&backups_pc_days=3"+paso.extra))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if err := applyAlertsForm(&c, r); err != nil || c.Security.On != paso.on {
			t.Fatalf("%q: %v, quiero %v (%v)", paso.extra, c.Security.On, paso.on, err)
		}
	}
}

// Los iconos copiados son el mismo.
func TestMismoIcono(t *testing.T) {
	for copia, original := range map[string]string{
		"hub/web/static/icon.svg": "web/static/icon.svg", "administracion/web/static/icon.svg": "web/static/icon.svg",
		"hub/web/static/icon-maskable.png": "web/static/icon-192.png",
	} {
		a, err1 := os.ReadFile(filepath.FromSlash(copia))
		b, err2 := os.ReadFile(filepath.FromSlash(original))
		if err1 != nil || err2 != nil || !bytes.Equal(a, b) {
			t.Errorf("%s no es %s (%v %v)", copia, original, err1, err2)
		}
	}
}

func TestUsoIdentidades(t *testing.T) {
	now := time.Now()
	viejo := now.Add(-20 * 24 * time.Hour)
	g := &gateway{apps: map[string]appSpec{"dossier": {Kind: "node"}}}
	got := g.usoIdentidades([]appStatus{
		{Name: "a", Identidad: &usoIdentidad{Desde: viejo}}, {Name: "b", Identidad: &usoIdentidad{Desde: viejo, UltimaSinFirma: now.Add(-time.Hour)}},
		{Name: "c", Identidad: &usoIdentidad{Desde: now.Add(-time.Hour), Malas: 2}}, {Name: "d"}, {Name: "dossier"},
	}, now)
	for i, quiere := range []string{"lista", "la última petición con la antigua, hace 1 h", "sin ninguna con la antigua desde hace 1 h · 2 rechazadas", "sin datos", "usa la clave antigua: no sabe leer la nueva"} {
		if got[i].Estado != quiere || got[i].Lista != (i == 0) {
			t.Errorf("%s: %+v; quiero %q", got[i].App, got[i], quiere)
		}
	}
}

func TestAparato(t *testing.T) {
	for agente, quiere := range map[string]string{
		"Mozilla/5.0 (Linux; Android 15) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/143.0 Mobile Safari/537.36":                  "Chrome en Android",
		"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/143.0 Safari/537.36 Edg/143.0":     "Edge en Windows",
		"Mozilla/5.0 (iPhone; CPU iPhone OS 18_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.0 Safari/604.1": "Safari en iPhone",
		"Mozilla/5.0 (X11; Linux x86_64; rv:145.0) Gecko/20100101 Firefox/145.0":                                                    "Firefox en Linux",
		"curl/8.9": "Un dispositivo", "": "Un dispositivo",
	} {
		if got := aparato(agente); got != quiere {
			t.Errorf("%q: %s; quiero %s", agente, got, quiere)
		}
	}
}

// Con el fichero de cuentas dañado, el inicio de quien administra lleva a donde se
// arregla, y Administración dice cómo entrar. A los demás no se les cuenta nada.
func TestInicioConLasCuentasRotas(t *testing.T) {
	h := newHarness(t)
	admin, otra := h.client(), h.client()
	h.appLogin(t, admin, "ana", []string{"hola"}, "admin")
	h.appLogin(t, otra, "luis", []string{"hola"}, "usuario")
	os.WriteFile(h.g.cuentas.path, []byte("{roto"), 0o600)
	h.g.repaso(time.Now())

	resp, _ := admin.Get(h.gw.URL + "/")
	if page := body(t, resp); resp.StatusCode != http.StatusOK || !strings.Contains(page, "necesitan una reparación") || !strings.Contains(page, `href="/administracion/"`) {
		t.Errorf("el inicio de quien administra no lleva a la reparación: %d", resp.StatusCode)
	}
	req, _ := http.NewRequest("GET", h.gw.URL+rutaAdministracion, nil)
	req.Header.Set("Accept", "text/html")
	resp, _ = admin.Do(req)
	if page := body(t, resp); resp.StatusCode != http.StatusForbidden || !strings.Contains(page, `href="/login`) {
		t.Errorf("Administración no dice cómo entrar: %d", resp.StatusCode)
	}
	resp, _ = otra.Get(h.gw.URL + "/")
	if page := body(t, resp); resp.StatusCode != http.StatusOK || strings.Contains(page, "reparación") || strings.Contains(page, "/administracion/") {
		t.Errorf("a los demás se les cuenta: %d", resp.StatusCode)
	}
}

// Quien pide una contraseña nueva para su cuenta, que es la que abre Administración, se
// queda sin sesión con ella: la página lo dice, y el refresco no se la lleva (panel.js,
// testdata/panel_prueba.mjs).
func TestAdministracionSinSesion(t *testing.T) {
	i := de2c(t)
	p := i.persona()
	p.quiere(p.post("/login", url.Values{"password": {"panel-de-prueba-largo"}, "code": {i.codigo(i.secret)}}), http.StatusSeeOther, "/administracion/")
	pide := func(user string) string {
		r := p.envia("/administracion/", "/panel/users", url.Values{"action": {"reset"}, "username": {user}})
		m := regexp.MustCompile(`id="new-secret">([^<]+)<`).FindStringSubmatch(r.texto)
		if r.StatusCode != http.StatusOK || m == nil {
			t.Fatalf("%s: %d", user, r.StatusCode)
		}
		if avisa := strings.Contains(r.texto, "Cópiala antes de salir de aquí"); avisa != (user == "ana") {
			t.Errorf("%s: avisa de que se cierra la sesión: %v", user, avisa)
		}
		return m[1]
	}
	pide("luis")
	clave := pide("ana")
	if r := p.get("/panel/frag/users"); r.StatusCode != http.StatusUnauthorized {
		t.Fatalf("el refresco: %d", r.StatusCode)
	}
	i.entra(i.persona(), "ana", clave, i.secret)

	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("sin node")
	}
	if out, err := exec.Command(node, "testdata/panel_prueba.mjs").CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}
