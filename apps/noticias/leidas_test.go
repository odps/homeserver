package noticias

import (
	"context"
	"encoding/json"
	"html"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"homeserver/platform/apptest"
	"homeserver/platform/db"
	"homeserver/platform/dbtest"
	"homeserver/platform/seal"
)

func today() string { return time.Now().In(madrid).Format(time.DateOnly) }

// fakeLeer hace de Leer después y apunta lo que se le pide.
type fakeLeer struct {
	saved  map[string]string // enlace → título
	fail   string            // el error que da al guardar
	stop   chan struct{}     // no contesta hasta que se cierre
	broken bool
}

func (f *fakeLeer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if f.stop != nil {
		<-f.stop
	}
	var in struct {
		Usuario, URL, Titulo string
		URLs                 []string
	}
	json.NewDecoder(r.Body).Decode(&in)
	out := map[string]any{}
	switch {
	case f.broken || r.Header.Get("X-Firma") != "leer" || in.Usuario != "ana":
		http.Error(w, "canario-interno", http.StatusInternalServerError)
		return
	case r.URL.Path == "/interno/guardados":
		have := []string{}
		for _, u := range in.URLs {
			if _, ok := f.saved[u]; ok {
				have = append(have, u)
			}
		}
		out["guardados"] = have
	case f.fail != "":
		w.WriteHeader(http.StatusUnprocessableEntity)
		out["error"] = f.fail
	default:
		out["estado"] = "guardada"
		if _, ok := f.saved[in.URL]; ok {
			out["estado"] = "ya"
		}
		f.saved[in.URL] = in.Titulo
	}
	json.NewEncoder(w).Encode(out)
}

func (h *harness) withLeer(t *testing.T) *fakeLeer {
	t.Helper()
	f := &fakeLeer{saved: map[string]string{}}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	h.svc.leer = &leerClient{srv.URL, srv.Client(), func(r *http.Request) { r.Header.Set("X-Firma", "leer") }}
	return f
}

const (
	asScript = "application/json"
	house    = "https://a.es/vivienda"
	houseB   = "https://b.es/vivienda" // la misma historia en otro medio
	rain     = "https://a.es/lluvias"
)

// unread es el botón de una noticia ya leída.
const unread = `aria-label="Leída. Marcar como no leída"`

func TestMarkRead(t *testing.T) {
	h := newHarness(t)
	ctx := t.Context()
	h.svc.collect(ctx, readAll)
	_, body := h.do(t, "GET", "/", nil)
	if !strings.Contains(body, "Marcar como leída") || strings.Contains(body, " leídas") || strings.Contains(body, unread) {
		t.Fatal("sin nada leído, no se cuenta nada")
	}
	form := func(link, read string) url.Values {
		return url.Values{"dia": {today()}, "enlace": {link}, "leida": {read}}
	}
	// Sin JavaScript vuelve a la noticia; con él, 204.
	resp, _ := h.do(t, "POST", "/leida", form(rain, "1"))
	if to := resp.Header.Get("Location"); resp.StatusCode != http.StatusSeeOther || to != "/#n0-1" {
		t.Fatalf("marcar: %d %q", resp.StatusCode, to)
	}
	if resp, _ := h.do(t, "POST", "/leida", form(house, "1"), "Accept", asScript); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("con script: %d", resp.StatusCode)
	}
	resp, body = h.do(t, "GET", "/", nil)
	if !strings.Contains(body, "2 de 3 leídas") || strings.Count(body, unread) != 2 || !strings.Contains(body, `id="n0-1" class="noticia leida"`) {
		t.Fatalf("la página no dice lo leído:\n%s", body)
	}
	// El titular va directo al medio, y el script solo está en las páginas del digest.
	if !strings.Contains(body, `href="`+house+`" target="_blank"`) || !strings.Contains(body, "/noticias.js") ||
		!strings.Contains(resp.Header.Get("Content-Security-Policy"), "script-src 'self'; connect-src 'self'") {
		t.Fatal("el enlace o el script")
	}
	for _, p := range []string{"/dias", "/ajustes"} {
		if resp, body := h.do(t, "GET", p, nil); strings.Contains(body, "<script") || strings.Contains(resp.Header.Get("Content-Security-Policy"), "script-src") {
			t.Errorf("%s lleva script", p)
		}
	}
	h.do(t, "POST", "/leida", form(rain, "0"))
	if _, body := h.do(t, "GET", "/dia/"+today(), nil); !strings.Contains(body, "1 de 3 leídas") {
		t.Fatal("no se desmarca")
	}
	apptest.NoPlain(t, h.env.DB, "reads", "a.es", "vivienda", "https", "lluvias")

	// Solo un enlace de un digest suyo, de ese día.
	for name, f := range map[string]url.Values{
		"enlace que no está": form("https://otro.es/1", "1"), "otro día": {"dia": {"2026-01-01"}, "enlace": {rain}, "leida": {"1"}},
		"día imposible": {"dia": {"ayer"}, "enlace": {rain}, "leida": {"1"}}, "nada": {},
	} {
		if resp, _ := h.do(t, "POST", "/leida", f); resp.StatusCode != http.StatusNotFound {
			t.Errorf("%s: %d", name, resp.StatusCode)
		}
	}
	// Luis no marca lo del digest de Ana, ni ve lo que ha leído ella.
	if code, _, _ := apptest.Do(t, "POST", h.url+"/leida", "luis", form(rain, "1")); code != http.StatusNotFound {
		t.Errorf("luis marca en el digest de ana: %d", code)
	}
	if _, _, body := apptest.Do(t, "GET", h.url+"/", "luis", nil); !strings.Contains(body, "Marcar como leída") || strings.Contains(body, unread) {
		t.Error("luis ve lo leído por ana")
	}
	var n int
	if err := h.env.DB.QueryRow(ctx, `SELECT count(*) FROM reads`).Scan(&n); err != nil || n != 3 {
		t.Errorf("quedan %d leídas, quiero las de los 3 medios de una (%v)", n, err)
	}
}

// Al rehacer el digest, la historia leída sale por otro medio: sigue leída, y se marca y se
// desmarca también desde una página abierta antes.
func TestReadSurvivesRebuild(t *testing.T) {
	h := newHarness(t)
	leer := h.withLeer(t)
	ctx := t.Context()
	h.svc.collect(ctx, readAll)
	h.do(t, "GET", "/", nil)
	form := func(read string) url.Values {
		return url.Values{"dia": {today()}, "enlace": {house}, "leida": {read}}
	}
	h.do(t, "POST", "/leida", form("1"))
	now := time.Now()
	last := feedItem{Source: "Medio C", Link: "https://c.es/nuevo", Title: "Sánchez anuncia un nuevo plan de vivienda para jóvenes", Summary: "Más.", Published: now.Add(-time.Minute)}
	if err := h.svc.store.saveItems(ctx, generalSources[2].URL, []feedItem{last}, now); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.prepare(ctx, "ana", now); err != nil {
		t.Fatal(err)
	}
	if _, body := h.do(t, "GET", "/", nil); !strings.Contains(body, `href="`+last.Link+`"`) || strings.Contains(body, `href="`+house+`"`) || !strings.Contains(body, "1 de 3 leídas") {
		t.Fatal("la historia leída sale como nueva por otro medio")
	}
	for read, want := range map[string]int{"0": 0, "1": 1} {
		if resp, _ := h.do(t, "POST", "/leida", form(read), "Accept", asScript); resp.StatusCode != http.StatusNoContent {
			t.Fatalf("desde la página de antes: %d", resp.StatusCode)
		}
		if _, body := h.do(t, "GET", "/", nil); strings.Count(body, unread) != want {
			t.Fatalf("leida=%s no sale así", read)
		}
	}
	// Guardar, no: sería otro artículo, o el suyo con el título de otro.
	if resp, _ := h.do(t, "POST", "/guardar", form(""), "Accept", asScript); resp.StatusCode != http.StatusNotFound || len(leer.saved) != 0 {
		t.Fatalf("guardar lo que ya no sale: %d %v", resp.StatusCode, leer.saved)
	}
}

// La que se leyó ayer ya es vieja para el digest de hoy, y otro medio la contó más tarde.
func TestReadYesterdayOutOfWindow(t *testing.T) {
	h := newHarness(t)
	ctx := t.Context()
	day := time.Date(2026, 11, 10, 7, 0, 0, 0, madrid)
	save := func(source int, link string, at time.Time) {
		t.Helper()
		it := feedItem{Source: "Medio", Link: link, Title: "Incendio grave en el puerto de Barcelona", Published: at}
		if err := h.svc.store.saveItems(ctx, generalSources[source].URL, []feedItem{it}, at); err != nil {
			t.Fatal(err)
		}
	}
	save(0, "https://a.es/x", day.Add(-8*time.Hour))
	save(1, "https://b.es/x", day.Add(-5*time.Hour))
	if err := h.svc.store.setRead(ctx, "ana", []string{"https://a.es/x"}, true, day.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	save(1, "https://b.es/y", day.Add(3*time.Hour))
	next := day.AddDate(0, 0, 1)
	if d, err := h.svc.store.buildDigest(ctx, "ana", next); err != nil || len(d.links()) != 0 || !d.AllRead {
		t.Fatalf("vuelve por otro medio: %v %v", d.links(), err)
	}
	// Para quien no la leyó, sale con lo que cabe: la de hace 32 horas, no.
	if d, err := h.svc.store.buildDigest(ctx, "luis", next); err != nil || !slices.Equal(d.group("https://b.es/y"), []string{"https://b.es/y", "https://b.es/x"}) || d.AllRead {
		t.Fatalf("luis: %v %v", d, err)
	}
}

func TestAllRead(t *testing.T) {
	h := newHarness(t)
	ctx := t.Context()
	const all = "Ya has leído todo lo que hay."
	if _, body := h.do(t, "GET", "/", nil); !strings.Contains(body, "Aún no hay noticias.") || strings.Contains(body, all) || !strings.Contains(body, `action="/rehacer"`) {
		t.Fatal("sin nada recogido")
	}
	h.svc.collect(ctx, readAll)
	d, err := h.svc.store.buildDigest(ctx, "ana", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := h.svc.store.setRead(ctx, "ana", d.links(), true, startOfDay(time.Now()).Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, body := h.do(t, "GET", "/", nil); !strings.Contains(body, all) || strings.Contains(body, "Aún no hay noticias") {
		t.Fatal("con todo leído")
	}
}

func TestReadYesterdayStaysOut(t *testing.T) {
	h := newHarness(t)
	ctx := t.Context()
	p, _ := h.svc.store.prefs(ctx, "ana")
	p.Presets, p.AISummary = []string{"hackernews"}, false
	if err := h.svc.store.savePrefs(ctx, "ana", p); err != nil {
		t.Fatal(err)
	}
	h.svc.collect(ctx, readAll)
	now := time.Now()
	links := func(user string) []string {
		t.Helper()
		d, err := h.svc.store.buildDigest(ctx, user, now)
		if err != nil {
			t.Fatal(err)
		}
		return d.links()
	}
	const hn = "https://hn.example/1"
	mark := func(link string, at time.Time) {
		t.Helper()
		if err := h.svc.store.setRead(ctx, "ana", []string{link}, true, at); err != nil {
			t.Fatal(err)
		}
	}
	first := startOfDay(now)
	mark(houseB, first)
	mark(hn, first)
	if got := links("ana"); !slices.Contains(got, house) || !slices.Contains(got, hn) {
		t.Fatalf("lo leído hoy desaparece: %v", got)
	}
	for _, l := range []string{houseB, hn} {
		if err := h.svc.store.setRead(ctx, "ana", []string{l}, false, now); err != nil {
			t.Fatal(err)
		}
		mark(l, first.Add(-time.Second))
		mark(l, now) // abrirlo otra vez hoy no lo hace de hoy
	}
	// Leída en un medio, la historia no vuelve por otro.
	if got := links("ana"); slices.Contains(got, house) || slices.Contains(got, hn) || !slices.Contains(got, rain) || !slices.Contains(got, "https://hn.example/2") {
		t.Fatalf("lo leído ayer: %v", got)
	}
	if got := links("luis"); !slices.Contains(got, house) {
		t.Fatalf("a luis le falta lo que leyó ana: %v", got)
	}
	// Se olvida a los 60 días.
	mark(rain, now.AddDate(0, 0, -keepDays-1))
	if err := h.svc.store.prune(ctx, now); err != nil {
		t.Fatal(err)
	}
	if got, err := h.svc.store.readBefore(ctx, "ana", now); err != nil || len(got) != 2 || got[readToken(h.env.Box, rain)] {
		t.Fatalf("tras limpiar: %v %v", got, err)
	}
}

func TestStartOfDay(t *testing.T) {
	// Las 23:30 UTC del 24 son ya el 25 en Madrid, el día que cambia la hora.
	got := startOfDay(time.Date(2026, 10, 24, 23, 30, 0, 0, time.UTC))
	if want := time.Date(2026, 10, 24, 22, 0, 0, 0, time.UTC); !got.Equal(want) {
		t.Fatalf("%v, quiero %v", got.UTC(), want)
	}
}

func TestSaveToLeer(t *testing.T) {
	h := newHarness(t)
	leer := h.withLeer(t)
	h.svc.collect(t.Context(), readAll)
	if _, body := h.do(t, "GET", "/", nil); strings.Count(body, `aria-label="Guardar en Leer después"`) != 3 || strings.Contains(body, "Guardada") || !strings.Contains(body, `<a href="/leer/">Leer después</a>`) {
		t.Fatal("faltan los botones de guardar o el acceso a Leer")
	}
	form := url.Values{"dia": {today()}, "enlace": {rain}, "titulo": {"Título del navegador"}}
	resp, _ := h.do(t, "POST", "/guardar", form)
	if to := resp.Header.Get("Location"); resp.StatusCode != http.StatusSeeOther || to != "/?ok=guardada#n0-1" {
		t.Fatalf("guardar: %d %q", resp.StatusCode, to)
	}
	if got := leer.saved[rain]; got != "Lluvias torrenciales en Valencia" {
		t.Fatalf("título: %q", got)
	}
	if _, body := h.do(t, "GET", "/", nil); strings.Count(body, `aria-label="Guardada en Leer después"`) != 1 || strings.Count(body, `aria-label="Guardar en Leer después"`) != 2 {
		t.Fatal("no sale como guardada")
	}
	if resp, body := h.do(t, "POST", "/guardar", form, "Accept", asScript); resp.StatusCode != 200 || strings.TrimSpace(body) != `{"estado":"ya"}` {
		t.Fatalf("con script: %d %s", resp.StatusCode, body)
	}
	// Ni un enlace que no está en su digest, ni el de otra persona.
	if resp, _ := h.do(t, "POST", "/guardar", url.Values{"dia": {today()}, "enlace": {"https://otro.es/1"}}); resp.StatusCode != http.StatusNotFound {
		t.Errorf("enlace ajeno: %d", resp.StatusCode)
	}
	if code, _, _ := apptest.Do(t, "POST", h.url+"/guardar", "luis", form); code != http.StatusNotFound {
		t.Errorf("luis guarda del digest de ana: %d", code)
	}
	if len(leer.saved) != 1 {
		t.Errorf("guardado de más: %v", leer.saved)
	}

	// Lo que dice Leer se enseña, sin perder la página.
	leer.fail = "has llegado al <máximo>"
	form.Set("enlace", house)
	if resp, body := h.do(t, "POST", "/guardar", form); resp.StatusCode != 422 || strings.Count(body, html.EscapeString(leer.fail)) != 2 ||
		!strings.Contains(body, `No se ha guardado «<a href="#n0-0">Sánchez anuncia`) || !strings.Contains(body, "Lluvias") {
		t.Errorf("lista llena: %d", resp.StatusCode)
	}
	if resp, body := h.do(t, "POST", "/guardar", form, "Accept", asScript); resp.StatusCode != 422 || !strings.Contains(body, "has llegado al") {
		t.Errorf("lista llena, con script: %d %s", resp.StatusCode, body)
	}
	// Leer falla: la página sale igual y se dice.
	leer.broken = true
	if resp, body := h.do(t, "GET", "/", nil); resp.StatusCode != 200 || !strings.Contains(body, "Lluvias") || strings.Contains(body, "Guardada") {
		t.Errorf("Leer roto: %d", resp.StatusCode)
	}
	if resp, body := h.do(t, "POST", "/guardar", form); resp.StatusCode != 503 || !strings.Contains(body, string(errLeerDown)) || strings.Contains(body, "canario") {
		t.Errorf("guardar con Leer roto: %d", resp.StatusCode)
	}
	if out := h.logs.String(); strings.Contains(out, "a.es") || strings.Contains(out, "http:") || !strings.Contains(out, "respondió 500") {
		t.Errorf("log: %s", out)
	}
}

// Leer lento: la página no lo espera más de savedWait.
func TestSlowLeer(t *testing.T) {
	h := newHarness(t)
	leer := h.withLeer(t)
	h.svc.collect(t.Context(), readAll)
	h.do(t, "GET", "/", nil) // el digest, ya preparado
	leer.stop = make(chan struct{})
	defer close(leer.stop)
	start := time.Now()
	resp, body := h.do(t, "GET", "/", nil)
	if took := time.Since(start); resp.StatusCode != 200 || !strings.Contains(body, "Lluvias") || took < savedWait || took > savedWait+2*time.Second {
		t.Fatalf("%d en %v", resp.StatusCode, took)
	}
}

func TestInternalToday(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	h.svc.collect(ctx, readAll)
	call := func(body string, header ...string) (int, string) {
		req, _ := http.NewRequest("POST", h.url+"/interno/hoy", strings.NewReader(body))
		for i := 0; i+1 < len(header); i += 2 {
			req.Header.Set(header[i], header[i+1])
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, strings.TrimSpace(string(b))
	}
	const ana = `{"usuario":"ana"}`
	const want = `{"lineas":["Sánchez anuncia un nuevo plan de vivienda para jóvenes (Medio A y 2 más)","Lluvias torrenciales en Valencia (Medio A)",` +
		`"UN Security Council votes on Sudan ceasefire resolution (World 1 y 1 más)"]}`
	// Sin digest de hoy: se compone sin IA y no se guarda.
	h.svc.summarizer = func(context.Context, string) (string, error) { t.Error("llama a la IA"); return "", nil }
	if code, body := call(ana); code != 200 || body != want {
		t.Fatalf("%d %s", code, body)
	}
	if days, _ := h.svc.store.days(ctx, "ana", 9); len(days) != 0 {
		t.Errorf("se ha guardado: %v", days)
	}
	// Con él, sale lo guardado; los intereses y las redes no van.
	items := make([]digestItem, 7)
	for i := range items {
		items[i] = digestItem{Title: "Titular " + string(rune('A'+i)), Source: "Uno", Link: "https://a.es"}
	}
	d := digest{Day: today(), Created: time.Now(), Sections: []digestSection{{Kind: "espana", Items: items}, {Kind: "mundo", Items: items}, {Kind: "interes", Items: items}, {Kind: "red", Items: items}}}
	if err := h.svc.store.saveDigest(ctx, "ana", d); err != nil {
		t.Fatal(err)
	}
	if lines, err := h.svc.todayLines(ctx, "ana", time.Now()); err != nil || len(lines) != 7 || lines[4] != "Titular E (Uno)" || lines[6] != "Titular B (Uno)" {
		t.Errorf("%q %v", lines, err)
	}
	// Quien nunca ha entrado, nada, y sigue sin estar.
	if code, body := call(`{"usuario":"luis"}`); code != 200 || body != `{"lineas":[]}` {
		t.Errorf("luis: %d %s", code, body)
	}
	if ok, err := h.svc.store.known(ctx, "luis"); ok || err != nil {
		t.Errorf("luis queda dado de alta (%v)", err)
	}
	if code, _ := call(ana, "X-Forwarded-Prefix", "/noticias"); code != http.StatusForbidden {
		t.Errorf("por la pasarela: %d", code)
	}
	if code, _ := call(`{}`); code != http.StatusBadRequest {
		t.Errorf("sin usuario: %d", code)
	}
	if resp, _ := h.do(t, "GET", "/api/digest/texto", nil); resp.StatusCode != http.StatusNotFound {
		t.Errorf("sigue la ruta de antes: %d", resp.StatusCode)
	}
}

func TestTodayLine(t *testing.T) {
	long := todayLine(digestItem{Title: strings.Repeat("palabra ñ ", 40), Source: "Medio\nraro", Others: []string{"a", "b", "c"}})
	if n := len([]rune(long)); n > maxTodayLine || n < maxTodayLine-5 || !strings.HasSuffix(long, "… (Medio raro y 3 más)") {
		t.Errorf("%d: %q", len([]rune(long)), long)
	}
	if got := todayLine(digestItem{Title: "Dos\nlíneas", Source: "X"}); got != "Dos líneas (X)" {
		t.Errorf("%q", got)
	}
}

// La 007 sobre una base con datos: todo sigue y ya se puede marcar.
func TestReadsMigration(t *testing.T) {
	ctx := context.Background()
	schema, pool := dbtest.Schema(t)
	box, _ := seal.Load("")
	if err := db.MigrateSteps(ctx, pool, schema, migrationsBefore("migrations/007"), "migrations", steps(box)); err != nil {
		t.Fatal(err)
	}
	st := newStore(pool, box)
	d := digest{Day: "2026-11-01", Created: time.Now(), Sections: []digestSection{{Title: "X", Items: []digestItem{{Title: "T", Link: rain}}}}}
	if err := st.ensureUser(ctx, "ana"); err != nil {
		t.Fatal(err)
	}
	if err := st.saveDigest(ctx, "ana", d); err != nil {
		t.Fatal(err)
	}
	if err := db.MigrateSteps(ctx, pool, schema, migrations, "migrations", steps(box)); err != nil {
		t.Fatal(err)
	}
	got, _, _, err := st.digestLink(ctx, "ana", "2026-11-01", rain)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.setRead(ctx, "ana", []string{rain}, true, time.Now()); err != nil {
		t.Fatal(err)
	}
	if read, err := st.readLinks(ctx, "ana", got); err != nil || !read[rain] {
		t.Fatalf("%v %v", read, err)
	}
}

// Un feed con un 404 o un 410 se prueba una vez al día, también tras reiniciar, y solo
// entonces deja algo en el log.
func TestGoneFeedOnceADay(t *testing.T) {
	h, sim := newSimulation(t, time.Date(2026, 3, 10, 9, 0, 0, 0, time.UTC))
	ctx := t.Context()
	p, _ := h.svc.store.prefs(ctx, "ana")
	p.Reddit = []string{"GoLang"}
	if err := h.svc.store.savePrefs(ctx, "ana", p); err != nil {
		t.Fatal(err)
	}
	const sub = "/reddit/r/golang/top/.rss"
	status := http.StatusNotFound
	sim.handle(sub, func(w http.ResponseWriter, r *http.Request) {
		if status == http.StatusOK {
			io.WriteString(w, rss("golang", entryAt("Ya", "https://www.reddit.com/1", "", sim.now())))
			return
		}
		w.WriteHeader(status)
	})
	sim.handle("/a", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusInternalServerError) })
	asked := func() int { n, _ := sim.counts(sub); return n }
	for i := range 47 { // hasta las 23 horas y media
		if i == 10 {
			h.svc.store = newStore(h.svc.store.db, h.svc.store.box)
		}
		h.svc.collect(ctx, readAll)
		sim.advance(collectEvery)
	}
	if n, logs := asked(), strings.Count(h.logs.String(), "feed=subforo"); n != 1 || logs != 1 {
		t.Fatalf("se pide %d veces y se avisa %d", n, logs)
	}
	if n, _ := sim.counts("/a"); n != 47 { // otros fallos, como siempre
		t.Fatalf("el que falla de otra forma se pide %d veces", n)
	}
	if _, body := h.do(t, "GET", "/ajustes", nil); !strings.Contains(body, "r/GoLang: Reddit no deja leerlo (404). Se prueba una vez al día.") || strings.Contains(body, "no existe") {
		t.Fatal("Ajustes no lo dice")
	}
	status = http.StatusGone
	sim.advance(collectEvery)
	h.svc.collect(ctx, readDue)
	if _, body := h.do(t, "GET", "/ajustes", nil); asked() != 2 || !strings.Contains(body, "(410)") {
		t.Fatalf("al día siguiente: %d", asked())
	}
	status = http.StatusOK
	sim.advance(24 * time.Hour)
	h.svc.collect(ctx, readDue)
	if _, body := h.do(t, "GET", "/ajustes", nil); asked() != 3 || !strings.Contains(body, "r/GoLang: leído ") {
		t.Fatalf("cuando vuelve: %d", asked())
	}
}
