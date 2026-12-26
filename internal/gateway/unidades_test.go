package gateway

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"homeserver/platform/servicios"
)

// Un servidor con la unidad suite (aa, bb y cc) y dos apps sueltas: libros y la vieja,
// retirada. ordenes son las que ha recibido sv.
type conUnidad struct {
	*harness
	c       *http.Client
	csrf    string
	ordenes *[]string
	mal     *atomic.Bool // la suite no responde
}

func nuevaUnidad(t *testing.T) conUnidad {
	h := newHarness(t)
	u := conUnidad{harness: h, c: h.client(), ordenes: &[]string{}, mal: &atomic.Bool{}}
	app := func(mal *atomic.Bool) int {
		return portOf(t, atiende(t, func(w http.ResponseWriter, r *http.Request) {
			if mal.Load() {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			io.WriteString(w, `{"version":"x","db":"ok"}`)
		}))
	}
	suite, sola := app(u.mal), app(&atomic.Bool{})
	h.g.apps = map[string]appSpec{"libros": {Name: "libros", Port: sola}}
	for _, n := range []string{"aa", "bb", "cc"} {
		h.g.apps[n] = appSpec{Name: n, Port: suite}
	}
	h.g.unidades = []servicios.Unit{{Name: "suite", Apps: []string{"aa", "bb", "cc"}}}
	h.g.retiradas = []string{"vieja"}
	for _, n := range []string{"aa", "bb", "cc", "libros", "vieja", "gateway", ".aparte"} {
		os.MkdirAll(filepath.Join(h.g.svDir, n), 0o700)
		os.WriteFile(filepath.Join(h.g.svDir, n, "run"), nil, 0o600)
	}
	for _, n := range []string{"bb", "cc", "vieja"} {
		u.para(n, servicios.Mark)
	}
	h.g.sv = func(_ context.Context, args ...string) ([]byte, error) {
		if args[0] != "status" {
			for i, a := range args {
				args[i] = filepath.Base(a)
			}
			*u.ordenes = append(*u.ordenes, strings.Join(args, " "))
			return nil, nil
		}
		var out strings.Builder
		for _, dir := range args[1:] {
			estado := "run: /sv/" + filepath.Base(dir) + ": (pid 7) 60s"
			if _, err := os.Stat(filepath.Join(dir, "down")); err == nil {
				estado = "down: /sv/" + filepath.Base(dir) + ": 60s"
			}
			out.WriteString(estado + "\n")
		}
		return []byte(out.String()), errors.New("exit status 2") // hay alguno parado
	}
	h.login(t, u.c)
	u.csrf = h.g.sessions.list(time.Now())[0].CSRF
	return u
}

// para pone el down de un servicio; vacío, el de una persona.
func (u conUnidad) para(name, down string) {
	os.WriteFile(filepath.Join(u.g.svDir, name, "down"), []byte(down), 0o600)
}

func (u conUnidad) arranca(names ...string) {
	for _, n := range names {
		os.Remove(filepath.Join(u.g.svDir, n, "down"))
	}
}

func (u conUnidad) frag(t *testing.T, sec string) string {
	t.Helper()
	u.g.estados.olvidar()
	resp, err := u.c.Get(u.gw.URL + "/panel/frag/" + sec)
	if err != nil || resp.StatusCode != 200 {
		t.Fatal(sec, err, resp)
	}
	return body(t, resp)
}

func (u conUnidad) post(t *testing.T, ruta string, form url.Values) *http.Response {
	t.Helper()
	form.Set("csrf", u.csrf)
	req, _ := http.NewRequest("POST", u.gw.URL+ruta, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", u.gw.URL)
	resp, err := u.c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return resp
}

func TestLeeUnidades(t *testing.T) {
	path := filepath.Join(t.TempDir(), "apps.json")
	os.WriteFile(path, []byte(`{"apps":[{"name":"aa","port":1},{"name":"bb","port":2,"retired":true},{"name":"cc","port":3},{"name":"panel","port":4}],
		"units":[{"name":"suite","apps":["bb","aa","cc","panel"],"memory_mb":96}]}`), 0o600)
	cat, err := loadApps(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(cat.apps) != 2 || cat.apps["cc"].Port != 3 || !slices.Equal(cat.retiradas, []string{"bb"}) {
		t.Errorf("%+v", cat)
	}
	if len(cat.unidades) != 1 || !slices.Equal(cat.unidades[0].Apps, []string{"aa", "cc"}) {
		t.Errorf("unidades: %+v", cat.unidades)
	}
}

// Reiniciar una app agrupada reinicia el servicio de su unidad: levantar el suyo la
// pondría a pelear por el puerto.
func TestReiniciarUnidad(t *testing.T) {
	u := nuevaUnidad(t)
	reinicia := func(name string) string {
		*u.ordenes = nil
		loc := u.post(t, "/panel/restart", url.Values{"name": {name}}).Header.Get("Location")
		_, loc, _ = strings.Cut(loc, "ok=")
		loc, _, _ = strings.Cut(loc, "#")
		return loc + " " + strings.Join(*u.ordenes, ";")
	}
	for _, k := range []struct{ name, want string }{
		{"cc", "unidad -w 15 restart aa"},
		{"aa", "unidad -w 15 restart aa"},
		{"libros", "reiniciado -w 15 restart libros"},
		{"vieja", "retirada "},
		{"nada", "error "},
	} {
		if got := reinicia(k.name); got != k.want {
			t.Errorf("%s: %q, quiero %q", k.name, got, k.want)
		}
	}
	b, _ := os.ReadFile(u.g.audit.path)
	if !strings.Contains(string(b), `"servicio":"cc","unidad":"suite"`) {
		t.Errorf("la auditoría no dice que fue la unidad:\n%s", b)
	}

	u.para("cc", "")
	if got := reinicia("cc"); got != "apagado " {
		t.Errorf("una apagada a mano: %q", got)
	}
	u.para("aa", "") // no queda anfitriona
	if got := reinicia("bb"); got != "error " {
		t.Errorf("sin anfitriona: %q", got)
	}
	u.arranca("aa", "bb", "cc") // separadas
	if got := reinicia("cc"); got != "reiniciado -w 15 restart cc" {
		t.Errorf("separada: %q", got)
	}
}

func TestPanelUnidad(t *testing.T) {
	u := nuevaUnidad(t)
	html := u.frag(t, "apps")
	_, serv, _ := strings.Cut(html, ">Servicios<")
	for _, want := range []string{">suite</span>", "3 apps en un proceso: aa, bb, cc", `name="name" value="aa"`, "gateway"} {
		if !strings.Contains(serv, want) {
			t.Errorf("servicios sin %q:\n%s", want, serv)
		}
	}
	// Las otras están paradas porque corren en ella, y .aparte no lo mira runit.
	if n := strings.Count(serv, "<li>"); n != 3 || strings.Contains(serv, "vieja") || strings.Contains(serv, "aparte") || strings.Contains(serv, "callout") {
		t.Errorf("%d servicios, quiero suite, libros y gateway:\n%s", n, serv)
	}
	if strings.Count(html, "Reiniciar la suite") != 3 || !strings.Contains(html, "Son 3 apps en un solo proceso: aa, bb, cc.") {
		t.Error("las tarjetas no dicen que se reinicia la suite entera")
	}
	if strings.Contains(html, `href="/vieja/"`) || strings.Contains(u.frag(t, "resumen"), "vieja") {
		t.Error("la retirada sigue a la vista")
	}

	// Una apagada por una persona no es una caída.
	u.para("cc", "")
	u.g.apps["cc"] = appSpec{Name: "cc", Port: 1}
	html, res := u.frag(t, "apps"), u.frag(t, "resumen")
	if !strings.Contains(html, "Apagada a propósito") || strings.Contains(html, "is-bad") || strings.Count(html, "Reiniciar la suite") != 2 || strings.Contains(html, `href="/cc/"`) {
		t.Errorf("la apagada:\n%s", html)
	}
	if strings.Contains(res, "caída") || !strings.Contains(res, "1 apagada a propósito") {
		t.Errorf("el resumen con una apagada:\n%s", res)
	}
	u.g.apps["cc"] = appSpec{Name: "cc", Port: 1, Hidden: true}
	if html := u.frag(t, "apps"); !strings.Contains(html, "apagada a propósito") || strings.Contains(html, "caída") {
		t.Error("una oculta apagada sale como caída")
	}
	// Y una que se cae sola, sí.
	u.para("cc", servicios.Mark)
	if res := u.frag(t, "resumen"); !strings.Contains(res, "caída: <strong>cc</strong>") {
		t.Error("el resumen no dice que cc se ha caído")
	}
}

func TestPanelSeparada(t *testing.T) {
	const tag = "v20260202.100000-bbbbbbb"
	u := nuevaUnidad(t)
	u.arranca("bb", "cc")
	if html := u.frag(t, "apps"); !strings.Contains(html, "todavía sin agrupar") || strings.Contains(html, "Reiniciar la suite") || strings.Contains(html, "apps en un proceso") {
		t.Errorf("sin agrupar aún:\n%s", html)
	}
	if strings.Contains(u.frag(t, "resumen"), "una app por proceso") {
		t.Error("el resumen avisa antes de tiempo")
	}

	for _, e := range []deployEvent{
		{Event: "separada", Tag: "v20260101.100000-aaaaaaa", Detail: "de otra versión"},
		{Event: "desplegada", Tag: tag}, {Event: "separada", Tag: tag, Detail: "bb no responde.\n"},
	} {
		appendJSONL(t, u.g.deploysPath(), e)
	}
	for range 12 { // el panel solo enseña los últimos, pero el motivo se busca en todos
		appendJSONL(t, u.g.deploysPath(), deployEvent{Event: "rechazada", Tag: "v20260303.100000-ccccccc"})
	}
	if got := u.g.motivoSeparada(tag); got != "bb no responde" {
		t.Errorf("motivo: %q", got)
	}
	if got := u.g.motivoSeparada("v20260303.100000-ccccccc"); got != "" {
		t.Errorf("motivo de una que no está separada: %q", got)
	}
	if err := os.Symlink(filepath.Join("releases", tag), filepath.Join(u.g.srvDir, "current")); err != nil {
		t.Skip("este sistema no deja crear enlaces:", err)
	}
	html := u.frag(t, "apps")
	if !strings.Contains(html, "La unidad suite va separada") || !strings.Contains(html, "<p>bb no responde.</p>") || strings.Contains(html, "de otra versión") {
		t.Errorf("separada:\n%s", html)
	}
	now := time.Now()
	writeJSONFile(filepath.Join(u.g.srvDir, "state", "updater-vivo.json"), updaterSignal{Turn: now, Good: now})
	if res := u.frag(t, "resumen"); !strings.Contains(res, "una app por proceso") {
		t.Errorf("el resumen no dice que va separada:\n%s", res)
	}
}

// Una app retirada no existe para nadie, pero si vuelve cada uno la tiene como la tenía.
func TestRetirada(t *testing.T) {
	u := nuevaUnidad(t)
	u.g.users.create("ana", "Ana", []string{"libros", "vieja"}, "usuario")

	if resp, err := u.c.Get(u.gw.URL + "/vieja/"); err != nil || resp.StatusCode != 404 {
		t.Errorf("la retirada responde: %v %v", resp, err)
	}
	if html := u.frag(t, "users"); strings.Contains(html, "vieja") || !strings.Contains(html, "libros") {
		t.Errorf("cuentas:\n%s", html)
	}
	u.post(t, "/panel/users", url.Values{"action": {"update"}, "username": {"ana"}, "role": {"usuario"}, "apps": {"libros", "aa"}})
	if a, _ := u.g.users.get("ana"); !slices.Contains(a.Apps, "vieja") || !slices.Contains(a.Apps, "aa") {
		t.Errorf("al guardar la cuenta pierde la retirada: %v", a.Apps)
	}

	// Los avisos de sus apps: no salen, y guardar los demás no los apaga.
	name := noticeApps[0].Name
	u.g.retiradas = append(u.g.retiradas, name)
	if slices.ContainsFunc(u.g.alertsView().Apps, func(a noticeAppView) bool { return a.Name == name }) {
		t.Errorf("los avisos de %s siguen en el panel", name)
	}
	resp := u.post(t, "/panel/avisos", url.Values{"action": {"save"}, "chapters_at": {"20:00"}, "apps_minutes": {"5"}, "network_minutes": {"3"},
		"battery_low": {"20"}, "battery_high": {"90"}, "temp_battery": {"45"}, "temp_cpu": {"80"}, "disk_gb": {"2"}, "backups_pc_days": {"3"},
		"news_at": {"07:30"}, "news_per_section": {"3"}})
	if resp.StatusCode != http.StatusSeeOther || !u.g.alerts.config().appOn(name) {
		t.Errorf("guardar los avisos apaga los de %s (%d)", name, resp.StatusCode)
	}
}

// El asistente deja de ver una app al retirarla y la recupera si vuelve, sin que nadie
// guarde nada; y si se le quitó el acceso, no lo recupera.
func TestAsistenteSinRetiradas(t *testing.T) {
	h := newHarness(t)
	g := h.g
	g.users.create("ana", "Ana", []string{"libros", "vieja"}, "usuario")
	m := map[string]string{}
	var changed []string
	if err := g.assistantAppsToken(m, "ana", &changed); err != nil {
		t.Fatal(err)
	}
	writeEnvFile(g.assistantPath("claves.env"), m)
	apps := func() string {
		m := readEnvFile(g.assistantPath("claves.env"))
		if _, _, ok := g.tokens.check(m["APPS_TOKEN"], "libros", time.Now()); !ok {
			return "sin acceso"
		}
		return m["APPS"]
	}
	for _, k := range []struct {
		retiradas []string
		want      string
	}{{nil, "libros,vieja"}, {[]string{"vieja"}, "libros"}, {nil, "libros,vieja"}} {
		g.retiradas = k.retiradas
		g.syncAssistantApps()
		if got := apps(); got != k.want {
			t.Errorf("con %v retiradas: %q, quiero %q", k.retiradas, got, k.want)
		}
	}
	if err := g.tokens.revoke(assistantToken); err != nil {
		t.Fatal(err)
	}
	g.retiradas = []string{"vieja"}
	g.syncAssistantApps()
	if got := apps(); got != "sin acceso" {
		t.Errorf("arrancar le devuelve el acceso: %q", got)
	}
}

func TestAvisosUnidad(t *testing.T) {
	u := nuevaUnidad(t)
	c := defaultAlerts()
	s := &alertsState{Active: map[string]bool{"app:vieja": true}, Since: map[string]time.Time{"app:vieja": {}}}
	t0 := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	ronda := func(min int) (got []string) {
		u.g.alertApps(context.Background(), c, s, t0.Add(time.Duration(min)*time.Minute), func(_, text string) { got = append(got, text) })
		return got
	}
	quiero := func(que string, got []string, want ...string) {
		t.Helper()
		if !slices.Equal(got, want) {
			t.Errorf("%s: %q, quiero %q", que, got, want)
		}
	}
	quiero("todo bien", ronda(0))
	if s.Active["app:vieja"] {
		t.Error("la retirada se queda como caída")
	}
	u.mal.Store(true)
	quiero("recién caída", ronda(1))
	quiero("la unidad", ronda(12), "3 apps de la unidad suite llevan 11 min sin funcionar: aa, bb y cc.")
	quiero("sigue igual", ronda(13))
	u.mal.Store(false)
	quiero("vuelve", ronda(14), "3 apps de la unidad suite vuelven a funcionar: aa, bb y cc.")

	// Una sola de la unidad, como siempre; y si la ha apagado una persona, nada.
	port := u.g.apps["cc"].Port
	u.g.apps["cc"] = appSpec{Name: "cc", Port: 1}
	ronda(20)
	quiero("una sola", ronda(31), "La app cc lleva 11 min sin funcionar: no responde.")
	u.para("cc", "")
	quiero("la apagan", ronda(32))
	quiero("sigue apagada", ronda(60))
	u.arranca("cc")
	u.g.apps["cc"] = appSpec{Name: "cc", Port: port}
	quiero("la encienden", ronda(61))
}

func TestAvisoSeparada(t *testing.T) {
	h := newHarness(t)
	t0 := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	c := defaultAlerts()
	appendJSONL(t, h.g.deploysPath(), deployEvent{Time: t0, Event: "separada", Tag: "v2", Detail: "bb no responde"})
	for _, failed := range []bool{true, false} {
		c.Deploys.Failed = failed
		var got []string
		h.g.alertEvents(c, &alertsState{DeploysAt: t0.Add(-time.Minute)}, func(_, text string) { got = append(got, text) })
		if avisa := len(got) == 1 && strings.Contains(got[0], "v2 se queda con una app por proceso") && strings.Contains(got[0], "bb no responde"); avisa != failed {
			t.Errorf("con el aviso %v: %q", failed, got)
		}
	}
}
