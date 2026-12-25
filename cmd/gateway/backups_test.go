package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"filippo.io/age"
)

func TestBackupsPanel(t *testing.T) {
	h := newHarness(t)
	c := h.client()
	h.login(t, c)
	s := h.g.sessions.list(time.Now())[0]
	post := func(form url.Values) *http.Response {
		form.Set("csrf", s.CSRF)
		req, _ := http.NewRequest("POST", h.gw.URL+"/panel/copias", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Origin", h.gw.URL)
		resp, _ := c.Do(req)
		return resp
	}
	frag := func() string {
		return body(t, func() *http.Response { r, _ := c.Get(h.gw.URL + "/panel/frag/copias"); return r }())
	}
	if !strings.Contains(frag(), "Crear la clave") {
		t.Fatal("sin clave, el panel no ofrece crearla")
	}
	if resp := post(url.Values{"action": {"now"}}); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("copia sin clave: %d", resp.StatusCode)
	}

	// La clave privada sale una vez en la página y no se guarda en ningún sitio.
	page := body(t, post(url.Values{"action": {"generate"}}))
	secret := regexp.MustCompile(`AGE-SECRET-KEY-PQ-1[0-9A-Z]+`).FindString(page)
	if secret == "" {
		t.Fatalf("no se muestra la clave privada: %s", page)
	}
	cfg := h.g.backupConfig()
	if !strings.HasPrefix(cfg.Recipient, "age1pq1") {
		t.Fatalf("clave pública: %+v", cfg)
	}
	filepath.Walk(h.g.srvDir, func(p string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() {
			if b, _ := os.ReadFile(p); strings.Contains(string(b), secret) {
				t.Errorf("la clave privada está en %s", p)
			}
		}
		return nil
	})
	if strings.Contains(frag(), secret) {
		t.Fatal("la clave privada se vuelve a mostrar")
	}

	if resp := post(url.Values{"action": {"save"}, "hour": {"3"}, "keep_daily": {"10"}, "keep_weekly": {"6"}}); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("guardar: %d", resp.StatusCode)
	}
	if cfg := h.g.backupConfig(); cfg.Hour != 3 || cfg.KeepDaily != 10 || cfg.KeepWeekly != 6 || !strings.HasPrefix(cfg.Recipient, "age1pq1") {
		t.Fatalf("configuración: %+v", cfg)
	}
	if resp := post(url.Values{"action": {"save"}, "hour": {"24"}, "keep_daily": {"7"}, "keep_weekly": {"4"}}); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("hora no válida: %d", resp.StatusCode)
	}
	if resp := post(url.Values{"action": {"now"}}); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("copia ahora: %d", resp.StatusCode)
	}
	if _, err := os.Stat(h.g.backupPath("state", "copia-ahora")); err != nil || !strings.Contains(frag(), "copia pedida") {
		t.Fatal("no queda pedida la copia")
	}
}

func TestBackupAlerts(t *testing.T) {
	h := newHarness(t)
	g := h.g
	bot := &fakeBot{}
	tg := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var m tgMessage
		json.NewDecoder(r.Body).Decode(&m)
		bot.mu.Lock()
		bot.sent = append(bot.sent, m)
		bot.mu.Unlock()
		w.Write([]byte(`{"ok":true}`))
	}))
	defer tg.Close()
	g.alerts.telegramAPI = tg.URL
	writeEnvFile(g.assistantPath("claves.env"), map[string]string{"TELEGRAM_TOKEN": "123:abc", "TELEGRAM_USER_ID": "42"})
	g.apps = map[string]appSpec{}
	g.alerts.phone = func(context.Context) phoneStatus { return phoneStatus{} }
	writeJSONFile(g.backupPath("state", "copias.json"), backupConfig{Recipient: "age1x"})
	dir := g.backupPath("backups", "copias")
	os.MkdirAll(dir, 0o700)
	t0 := time.Now()
	copyFile := filepath.Join(dir, "homeserver-20261101-0400.tar.gz.age")
	os.WriteFile(copyFile, nil, 0o600)
	os.Chtimes(copyFile, t0, t0)
	writeJSONFile(g.backupPath("state", "copias-estado.json"), backupStatus{LastTry: t0, Error: "pg_dump: sin espacio"})
	ctx := context.Background()

	g.checkAlerts(ctx, t0)
	got := bot.take()
	if len(got) != 1 || !strings.Contains(got[0].Text, "Ha fallado la copia de seguridad: pg_dump: sin espacio") {
		t.Fatalf("copia fallida: %+v", got)
	}
	// Vuelve a ir bien; cuatro días después, el PC no la ha recogido.
	writeJSONFile(g.backupPath("state", "copias-estado.json"), backupStatus{LastTry: t0, LastOK: t0})
	g.checkAlerts(ctx, t0.Add(4*24*time.Hour))
	all := ""
	for _, m := range bot.take() {
		all += m.Text + "\n"
	}
	if !strings.Contains(all, "vuelven a funcionar") {
		t.Fatalf("copias recuperadas: %s", all)
	}
	g.checkAlerts(ctx, t0.Add(4*24*time.Hour+time.Minute))
	if got := bot.take(); len(got) != 1 || !strings.Contains(got[0].Text, "instalar-tarea.ps1") {
		t.Fatalf("copias sin recoger: %+v", got)
	}
	// El PC las recoge (deja la marca), lo deja cuatro días y vuelve.
	os.WriteFile(filepath.Join(dir, ".recogida"), nil, 0o600)
	now := t0.Add(4*24*time.Hour + time.Minute)
	os.Chtimes(filepath.Join(dir, ".recogida"), now, now)
	g.checkAlerts(ctx, now)
	if got := bot.take(); len(got) != 0 {
		t.Fatalf("recién recogidas: %+v", got)
	}
	g.checkAlerts(ctx, now.Add(4*24*time.Hour))
	if got := bot.take(); len(got) != 1 || !strings.Contains(got[0].Text, "El PC lleva más de 3 días sin recoger las copias de seguridad (última vez: el ") {
		t.Fatalf("copias sin recoger otra vez: %+v", got)
	}
	now = now.Add(4*24*time.Hour + time.Minute)
	os.Chtimes(filepath.Join(dir, ".recogida"), now, now)
	g.checkAlerts(ctx, now)
	if got := bot.take(); len(got) != 1 || !strings.Contains(got[0].Text, "ha vuelto a recoger") {
		t.Fatalf("al recogerlas: %+v", got)
	}
}

// Mientras no haya una copia a salvo, el panel lo dice lo primero.
func TestBackupProblem(t *testing.T) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, madrid)
	key := backupConfig{Recipient: "age1x"}
	file := []fileInfo{{Name: "x"}}
	for _, c := range []struct {
		v      backupView
		quiere string
	}{
		{backupView{}, "falta la clave"},
		{backupView{Config: backupConfig{Recipients: []string{"age1x"}}}, "Todavía no hay ninguna"},
		{backupView{Config: key, Files: file}, "Ninguna copia ha salido del móvil"},
		{backupView{Config: key, Files: file, PickedUp: now, Collected: now.Add(-4 * 24 * time.Hour)}, "es del 20/12/2026"},
		{backupView{Config: key, Files: file, PickedUp: now, Collected: now.Add(-2 * 24 * time.Hour)}, ""},
		{backupView{Config: key, Files: file, PickedUp: now, Collected: now.Add(40 * 24 * time.Hour)}, "una fecha que aún no ha llegado"},
	} {
		got := c.v.problem(now)
		if (got == "") != (c.quiere == "") || !strings.Contains(got, c.quiere) {
			t.Errorf("%q; tendría que decir %q", got, c.quiere)
		}
	}
}

// La marca del PC lleva qué copia es: si las de cada noche dejan de hacerse, que
// el PC siga pasando no lo tapa.
func TestBackupMark(t *testing.T) {
	h := newHarness(t)
	g := h.g
	c := h.client()
	h.login(t, c)
	writeJSONFile(g.backupPath("state", "copias.json"), backupConfig{Recipient: "age1x"})
	dir := g.backupPath("backups", "copias")
	os.MkdirAll(dir, 0o700)
	mark := filepath.Join(dir, ".recogida")
	frag := func() string {
		r, err := c.Get(h.gw.URL + "/panel/frag/copias")
		if err != nil {
			t.Fatal(err)
		}
		return body(t, r)
	}
	old := time.Now().In(madrid).Add(-5 * 24 * time.Hour).Truncate(time.Minute)
	os.WriteFile(mark, []byte("homeserver-"+old.Format("20060102-1504")+".tar.gz.age\n"), 0o600)
	if v := g.backupView(); !v.Collected.Equal(old) || time.Since(v.PickedUp) > time.Hour {
		t.Fatalf("%+v", v)
	}
	if got := frag(); !strings.Contains(got, `class="alert"`) || !strings.Contains(got, "La última copia que está a salvo") {
		t.Fatalf("el panel no avisa: %s", got)
	}
	// El script de antes la dejaba vacía: vale la hora de la marca.
	os.WriteFile(mark, nil, 0o600)
	if v := g.backupView(); v.Problem != "" || !v.Collected.Equal(v.PickedUp) {
		t.Fatalf("%+v", v)
	}
	if strings.Contains(frag(), `class="alert"`) {
		t.Fatal("el panel avisa sin motivo")
	}
}

func TestBackupKeys(t *testing.T) {
	h := newHarness(t)
	c := h.client()
	h.login(t, c)
	s := h.g.sessions.list(time.Now())[0]
	post := func(action, key string, more ...string) int {
		t.Helper()
		form := url.Values{"csrf": {s.CSRF}, "action": {action}, "key": {key}}
		for _, m := range more {
			form.Set(m, "1")
		}
		req, _ := http.NewRequest("POST", h.gw.URL+"/panel/copias", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Origin", h.gw.URL)
		resp, err := c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	newKey := func() *age.HybridIdentity { id, _ := age.GenerateHybridIdentity(); return id }
	a, b := newKey(), newKey()
	asked := h.g.backupPath("state", "copia-ahora")

	if post("add_key", a.String()) != http.StatusBadRequest || post("add_key", "age1mal") != http.StatusBadRequest || len(h.g.backupConfig().Keys()) != 0 {
		t.Fatal("se admite una clave que no es pública o no es una clave")
	}
	if code := post("add_key", " "+a.Recipient().String()+"\n"); code != http.StatusSeeOther {
		t.Fatalf("añadir: %d", code)
	}
	// La primera va en el campo de siempre, que es el que entiende la versión anterior.
	if cfg := h.g.backupConfig(); cfg.Recipient != a.Recipient().String() || len(cfg.Recipients) != 0 {
		t.Fatalf("%+v", cfg)
	}
	if _, err := os.Stat(asked); err != nil {
		t.Fatal("al poner la clave no se pide la primera copia")
	}
	post("add_key", b.Recipient().String())
	post("add_key", b.Recipient().String())
	if cfg := h.g.backupConfig(); len(cfg.Keys()) != 2 || cfg.Recipients[0] != b.Recipient().String() {
		t.Fatalf("%+v", cfg)
	}
	if post("remove_key", "age1otra") != http.StatusBadRequest || post("remove_key", a.Recipient().String()) != http.StatusSeeOther {
		t.Fatal("quitar una clave")
	}
	if cfg := h.g.backupConfig(); cfg.Recipient != b.Recipient().String() || len(cfg.Recipients) != 0 {
		t.Fatalf("%+v", cfg)
	}
	if post("remove_key", b.Recipient().String()) != http.StatusBadRequest {
		t.Fatal("se puede quitar la única clave")
	}

	// Con una de las de antes puesta: sigue, pero no se mezcla con las nuevas ni se
	// quita sin decirlo.
	//lint:ignore SA1019 es la que había antes de las poscuánticas
	id, _ := age.GenerateX25519Identity()
	old, ra, rb := id.Recipient().String(), a.Recipient().String(), b.Recipient().String()
	if post("add_key", old) != http.StatusBadRequest {
		t.Fatal("se añade una clave de las antiguas")
	}
	frag := func() string {
		return body(t, func() *http.Response { r, _ := c.Get(h.gw.URL + "/panel/frag/copias"); return r }())
	}
	if strings.Contains(frag(), `name="replace"`) {
		t.Fatal("ofrece sustituir claves antiguas y no hay")
	}
	path := h.g.backupPath("state", "copias.json")
	writeJSONFile(path, backupConfig{Recipient: old, Hour: 4, KeepDaily: 7})
	if p := frag(); !strings.Contains(p, old) || !strings.Contains(p, `name="replace"`) {
		t.Fatal("el panel no dice que la clave es de las antiguas")
	}
	if post("add_key", ra) != http.StatusBadRequest || h.g.backupConfig().Recipient != old {
		t.Fatal("quita la clave antigua sin decirlo")
	}
	// Partida en líneas, como sale de una terminal.
	if code := post("add_key", ra[:80]+"\r\n"+ra[80:], "replace"); code != http.StatusSeeOther {
		t.Fatalf("sustituir: %d", code)
	}
	if cfg := h.g.backupConfig(); !slices.Equal(cfg.Keys(), []string{ra}) || cfg.Hour != 4 {
		t.Fatalf("%+v", cfg)
	}
	if p := frag(); strings.Contains(p, ">"+ra) || !strings.Contains(p, shortKey(ra)) {
		t.Fatal("la clave nueva no sale acortada")
	}
	// Crear una aquí cambia la primera y quita las antiguas; las demás nuevas siguen.
	writeJSONFile(path, backupConfig{Recipient: ra, Recipients: []string{old, rb}})
	if post("generate", "") != http.StatusOK {
		t.Fatal("crear la clave")
	}
	if keys := h.g.backupConfig().Keys(); len(keys) != 2 || keys[0] == ra || !hybridKey(keys[0]) || keys[1] != rb {
		t.Fatalf("%q", keys)
	}
}

// Que nadie haya configurado las copias también se avisa, una vez por semana.
func TestBackupAlertNone(t *testing.T) {
	h := newHarness(t)
	s := alertsState{Active: map[string]bool{}, Since: map[string]time.Time{}}
	c := defaultAlerts()
	var got []string
	add := func(kind, text string) { got = append(got, text) }
	day := func(n int) time.Time { return time.Now().Add(time.Duration(n) * 24 * time.Hour) }
	count := func(from, to int) int {
		got = nil
		for d := from; d < to; d++ {
			h.g.alertCopias(c, &s, day(d), add)
		}
		return len(got)
	}
	if n := count(0, 1); n != 0 {
		t.Fatalf("recién instalado ya avisa: %q", got)
	}
	if n := count(1, 16); n != 3 || !strings.Contains(got[0], "No hay copias de seguridad") { // los días 1, 8 y 15
		t.Fatalf("%d avisos en 15 días: %q", n, got)
	}
	// Con clave y sin ninguna copia, igual.
	writeJSONFile(h.g.backupPath("state", "copias.json"), backupConfig{Recipient: "age1x"})
	if n := count(16, 30); n != 2 || !strings.Contains(got[0], "Todavía no hay ninguna") {
		t.Fatalf("%d avisos: %q", n, got)
	}
	// Si fallan todas, lo dice el otro aviso el primer día y este sigue cada semana.
	writeJSONFile(h.g.backupPath("state", "copias-estado.json"), backupStatus{Error: "sin espacio"})
	if n := count(30, 45); n != 3 || !strings.Contains(got[0], "Ha fallado") || !strings.Contains(got[2], "El último intento falló: sin espacio") {
		t.Fatalf("%d avisos: %q", n, got)
	}
	// Apagado en los ajustes.
	writeJSONFile(h.g.backupPath("state", "copias-estado.json"), backupStatus{})
	c.Backups.Failed = false
	if n := count(45, 60); n != 0 {
		t.Fatalf("avisa apagado: %q", got)
	}
}

// Con la clave puesta y sin la tarea del PC no sale ninguna copia del móvil: se avisa
// cada semana, y diciendo lo que falta. Lo mismo si el PC dejó de tenerlas al día.
func TestBackupAlertNeverCollected(t *testing.T) {
	h := newHarness(t)
	s := alertsState{Active: map[string]bool{}, Since: map[string]time.Time{}}
	c := defaultAlerts()
	var got []string
	add := func(kind, text string) { got = append(got, text) }
	t0 := time.Now()
	count := func(from, to int) int {
		got = nil
		for d := from; d < to; d++ {
			h.g.alertCopias(c, &s, t0.Add(time.Duration(d)*24*time.Hour), add)
		}
		return len(got)
	}
	writeJSONFile(h.g.backupPath("state", "copias.json"), backupConfig{Recipient: "age1x"})
	dir := h.g.backupPath("backups", "copias")
	os.MkdirAll(dir, 0o700)
	copyFile := filepath.Join(dir, "homeserver-20261101-0400.tar.gz.age")
	os.WriteFile(copyFile, nil, 0o600)
	os.Chtimes(copyFile, t0, t0)
	if n := count(0, 4); n != 0 {
		t.Fatalf("sin dar tiempo a que las recoja: %q", got)
	}
	if n := count(4, 26); n != 3 || strings.Contains(strings.Join(got, ""), "Enciéndelo") { // los días 5, 12 y 19
		t.Fatalf("%d avisos en 3 semanas: %q", n, got)
	}
	for _, m := range got {
		if !strings.Contains(m, "instalar-tarea.ps1") {
			t.Fatalf("no dice lo que falta: %q", m)
		}
	}
	// Recogida una vez y nunca más.
	mark := filepath.Join(dir, ".recogida")
	os.WriteFile(mark, nil, 0o600)
	picked := t0.Add(26 * 24 * time.Hour)
	os.Chtimes(mark, picked, picked)
	if n := count(26, 48); n != 3 || !strings.Contains(got[0], "Enciéndelo") || !strings.Contains(got[1], "está a salvo en el PC") || got[2] != got[1] {
		t.Fatalf("%d avisos: %q", n, got)
	}
}

// Los volcados de antes de desplegar salen en el panel también cuando van cifrados.
func TestDumpsCifrados(t *testing.T) {
	g := newHarness(t).g
	os.MkdirAll(g.backupPath("backups"), 0o700)
	for _, f := range []string{"20261223-1_v1.dump", "20261224-1_v2.dump.age", "20261225-1_v3.dump.age.tmp"} {
		os.WriteFile(g.backupPath("backups", f), nil, 0o600)
	}
	got := g.deploys().Backups
	if len(got) != 2 || got[0].Name != "20261224-1_v2.dump.age" || got[1].Name != "20261223-1_v1.dump" {
		t.Fatalf("%+v", got)
	}
}
