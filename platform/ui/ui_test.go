package ui

import (
	"errors"
	"flag"
	"os"
	"regexp"
	"strings"
	"testing"
	"testing/fstest"
)

var update = flag.Bool("update", false, "escribe tokens.css a partir de tokens.json")

// El error va debajo del título, donde está el formulario, y no encima del enlace de volver.
func TestErrorBelowTitle(t *testing.T) {
	const line = `<p class="toast error" role="alert">Falta el título.</p>` + "\n"
	for in, want := range map[string]string{
		`<header class="hero"><p><a>Volver</a></p><h1>Uno</h1></header><form>`: `<header class="hero"><p><a>Volver</a></p><h1>Uno</h1></header>@<form>`,
		// El título puede llevar dentro otra cosa del mismo tipo, y botones.
		`<div class="reparto"><section class="hero hero-top"><section></section><form></form></section><p>`: `<div class="reparto"><section class="hero hero-top"><section></section><form></form></section>@<p>`,
		`<h1 class="vh">Uno</h1><form>`:                        `<h1 class="vh">Uno</h1>@<form>`,
		`<form></form><header class="hero"><h1></h1></header>`: `@<form></form><header class="hero"><h1></h1></header>`, // ya está junto al formulario
		`<p>sin título`: `@<p>sin título`,
	} {
		got := strings.ReplaceAll(errorBelowTitle("<main>\n"+line+in), "\n", "")
		if want = "<main>" + strings.Replace(want, "@", strings.TrimSpace(line), 1); got != want {
			t.Errorf("%s\nda %s", in, got)
		}
	}
}

// Una app metida en otra lleva la barra de la otra, y las suyas debajo; suelta, se ve como siempre.
func TestInside(t *testing.T) {
	host := &Host{App: "agenda", Title: "Agenda", Tabs: []Tab{{Key: "hoy", Label: "Día", Path: "/"}, {App: "prueba", Label: "Metida", Path: "/"}, {App: "otra", Label: "Otra", Path: "/"}}}
	a := testApp()
	a.Tabs, a.Host = []Tab{{Key: "uno", Label: "Uno", Path: "/"}, {Key: "dos", Label: "Dos", Path: "/dos"}}, host
	guest, err := New(a)
	if err != nil {
		t.Fatal(err)
	}
	b := testApp()
	b.Title, b.Tabs = "Agenda", host.Tabs
	own, err := New(b)
	if err != nil {
		t.Fatal(err)
	}
	type page struct{ Page }
	paint := func(k *Kit, base string, p Page) string {
		d := &page{p}
		k.Prepare(d, base, "Ana")
		var out strings.Builder
		if err := k.Execute(&out, "pagina.html", d); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	for _, c := range []struct {
		name     string
		page     string
		has, not []string
	}{
		{"dentro", paint(guest, "/prueba", Page{Tab: "dos", Juntas: []string{"agenda"}}),
			[]string{"<title>Agenda</title>", `<a class="brand" href="/agenda/"`, `src="/agenda/static/icon.svg"`, `href="/agenda/manifest.webmanifest"`, `<a href="/agenda/"><svg`, `<a href="/prueba/" aria-current="page"><svg`, `aria-label="Secciones de Prueba"><a class="chip" href="/prueba/">Uno</a><a class="chip" href="/prueba/dos" aria-current="page">Dos</a></nav>`, `href="/prueba/static/`}, []string{"/otra/"}},
		{"leyendo", paint(guest, "/prueba", Page{Tabs: []Tab{}, Juntas: []string{"agenda"}}), []string{`href="/agenda/"`}, []string{"<nav"}},
		{"suelta", paint(guest, "/prueba", Page{Tab: "dos"}),
			[]string{"<title>Prueba</title>", `<a class="brand" href="/prueba/"`, `<a href="/prueba/dos" aria-current="page"><svg`}, []string{"secciones", "/agenda/"}},
		{"sin pasarela", paint(guest, "", Page{Juntas: []string{"agenda"}}), []string{`<a class="brand" href="/"`}, []string{"secciones", "/agenda/"}},
		{"la que lleva", paint(own, "/agenda", Page{Tab: "hoy", Juntas: []string{"prueba"}}),
			[]string{`<a href="/agenda/" aria-current="page"><svg`, `<a href="/prueba/"><svg`}, []string{"secciones", "/otra/"}},
		{"la que lleva, sola", paint(own, "/agenda", Page{Tab: "hoy"}), []string{`<a href="/agenda/" aria-current="page"><svg`}, []string{"/prueba/", "/otra/"}},
	} {
		for _, s := range c.has {
			if !strings.Contains(c.page, s) {
				t.Errorf("%s: falta %s en\n%s", c.name, s, c.page)
			}
		}
		for _, s := range c.not {
			if strings.Contains(c.page, s) {
				t.Errorf("%s: sobra %s", c.name, s)
			}
		}
	}
}

func TestTokens(t *testing.T) {
	tk, err := loadTokens()
	if err != nil {
		t.Fatal(err)
	}
	if *update {
		if err := os.WriteFile("tokens.css", []byte(tk.css()), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	got, err := os.ReadFile("tokens.css")
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != tk.css() {
		t.Error("tokens.css no sale de tokens.json: go test ./platform/ui -run TestTokens -update")
	}
}

func testApp() App {
	return App{Title: "Prueba", Accent: Accent{"#1f6a66", "#72d1c8"}, Web: fstest.MapFS{
		"web/pagina.html":     {Data: []byte(`{{define "pagina.html"}}{{template "head" .}}hola{{template "foot" .}}{{end}}`)},
		"web/static/icon.svg": {Data: []byte(`<svg xmlns="http://www.w3.org/2000/svg"/>`)},
		"web/static/app.css":  {Data: []byte(".mio { color: var(--accent); }")},
	}}
}

func with(a App, name, data string) App {
	m := fstest.MapFS{name: {Data: []byte(data)}}
	for k, v := range a.Web.(fstest.MapFS) {
		if k != name {
			m[k] = v
		}
	}
	a.Web = m
	return a
}

// TestContraste: 4,5:1 en el texto y 3:1 en el borde de los campos (WCAG 1.4.3 y 1.4.11),
// en claro y en oscuro. El acento de cada app lo comprueba New.
func TestContraste(t *testing.T) {
	tk, err := loadTokens()
	if err != nil {
		t.Fatal(err)
	}
	check := func(fg, bg string, least float64) {
		t.Helper()
		fl, fd := tk.color(fg)
		bl, bd := tk.color(bg)
		for mode, pair := range map[string][2]string{"claro": {fl, bl}, "oscuro": {fd, bd}} {
			if r := contrast(mustColor(pair[0]), mustColor(pair[1])); r < least {
				t.Errorf("%s: --%s sobre --%s da %.2f:1; hace falta %.1f:1", mode, fg, bg, r, least)
			}
		}
	}
	for _, c := range tk.Colors {
		if c.Name != "paper" && c.Name != "card" && !strings.HasSuffix(c.Name, "-soft") {
			continue
		}
		for _, fg := range []string{"ink", "ink-2", "muted"} {
			check(fg, c.Name, 4.5)
		}
		if fg, soft := strings.CutSuffix(c.Name, "-soft"); soft && fg != "rule" {
			check(fg, c.Name, 4.5)
		}
	}
	for _, bg := range []string{"paper", "card"} {
		check("field", bg, 3)
		for _, fg := range []string{"danger", "ok", "warn", "up", "down"} {
			check(fg, bg, 4.5)
		}
	}
	check("paper", "ink", 4.5) // el botón principal
	if got := contrast(mustColor("#000000"), mustColor("#ffffff")); got != 21 {
		t.Errorf("negro sobre blanco da %v:1", got)
	}
}

func TestAcento(t *testing.T) {
	for _, c := range []struct {
		accent Accent
		want   string
	}{
		{Accent{"#1f6a66", "#72d1c8"}, ""},
		{Accent{"#e9a13b", "#72d1c8"}, "no se lee"}, // un naranja claro sobre papel
		{Accent{"#1f6a66", "#1f6a66"}, "no se lee"}, // el del tema claro, en el oscuro
		{Accent{"teal", "#72d1c8"}, "no es un color"},
		{Accent{}, "no es un color"},
	} {
		a := testApp()
		a.Accent = c.accent
		if _, err := New(a); c.want == "" && err != nil || c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)) {
			t.Errorf("%v: %v; quiero «%s»", c.accent, err, c.want)
		}
	}
}

// TestNewMal: lo que está mal se sabe al arrancar.
func TestNewMal(t *testing.T) {
	for name, a := range map[string]App{
		"sin nombre":        {Web: testApp().Web},
		"plantilla rota":    with(testApp(), "web/pagina.html", `{{define "x"}}{{if}}{{end}}`),
		"redefine la barra": with(testApp(), "web/layout.html", `{{define "head"}}<html>{{end}}`),
		"sin icono":         {Title: "x", Accent: testApp().Accent, Web: fstest.MapFS{"web/a.html": {}, "web/static/app.css": {}}},
	} {
		if _, err := New(a); err == nil {
			t.Errorf("%s: no da error", name)
		}
	}
	if _, err := New(with(testApp(), "web/layout.html", `{{define "bar-extra"}}<b>mío</b>{{end}}`)); err != nil {
		t.Errorf("bar-extra es de la app: %v", err)
	}
	// Con solo la carcasa, la app aún lleva sus piezas; con la base entera, no.
	a := with(testApp(), "web/layout.html", `{{define "bars"}}<svg/>{{end}}`)
	if _, err := New(a); err == nil {
		t.Error("deja cambiar una pieza común")
	}
	a.ShellOnly = true
	if _, err := New(a); err != nil {
		t.Errorf("solo la carcasa: %v", err)
	}
}

// TestHojas: las hojas comunes no pesan más de lo dicho, no llevan colores propios, solo
// usan variables que existen y no piden nada de fuera.
func TestHojas(t *testing.T) {
	read := func(name string) string {
		b, err := files.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	defined := map[string]bool{"accent": true, "accent-ink": true, "accent-soft": true}
	for _, m := range regexp.MustCompile(`--([\w-]+):`).FindAllStringSubmatch(read("tokens.css"), -1) {
		defined[m[1]] = true
	}
	comments := regexp.MustCompile(`(?s)/\*.*?\*/`)
	for name, limit := range map[string]int{"shell.css": 10 << 10, "base.css": 20 << 10} {
		raw := read(name)
		css := comments.ReplaceAllString(raw, "")
		if len(raw) > limit {
			t.Errorf("%s ocupa %d bytes; el tope es %d", name, len(raw), limit)
		}
		for _, m := range regexp.MustCompile(`var\(--([\w-]+)\)`).FindAllStringSubmatch(css, -1) {
			if !defined[m[1]] {
				t.Errorf("%s usa --%s, que no está en tokens.json", name, m[1])
			}
		}
		if m := regexp.MustCompile(`#[0-9a-fA-F]{3,8}\b|\brgba?\(|url\(|@import|https?:`).FindString(css); m != "" {
			t.Errorf("%s: «%s» no puede estar en la hoja común", name, m)
		}
		if strings.Count(css, "{") != strings.Count(css, "}") {
			t.Errorf("%s: llaves sin cerrar", name)
		}
	}
	// Al imprimir con el tema oscuro, los colores son los claros.
	if css := read("tokens.css"); strings.Count(css, "@media") != 1 || !strings.Contains(css, darkMedia) {
		t.Error("el tema oscuro de tokens.css tiene que ser solo para la pantalla")
	}
}

// TestCarcasaSola: sin base.css, y con la hoja de la app detrás, que es la que manda.
func TestCarcasaSola(t *testing.T) {
	sheet := func(a App) string {
		k, err := New(a)
		if err != nil {
			t.Fatal(err)
		}
		return string(k.assets["app.css"].body)
	}
	a := testApp()
	full := sheet(a)
	a.ShellOnly = true
	shell := sheet(a)
	for name, css := range map[string]string{"entera": full, "solo la carcasa": shell} {
		if !strings.HasSuffix(css, ".mio { color: var(--accent); }") || !strings.Contains(css, "--accent: #1f6a66;") || !strings.Contains(css, ".cuenta-menu") {
			t.Errorf("%s: falta algo de la hoja", name)
		}
	}
	if !strings.Contains(full, ".dangerzone") || strings.Contains(shell, ".dangerzone") {
		t.Error("base.css va solo en las apps que la usan")
	}
}

func TestBarras(t *testing.T) {
	str := func(float64) string { return "x" }
	b := Bars{Series: []Series{{"a", "accent"}, {"b", "in"}}, Tick: str, Value: str, Groups: []BarGroup{{Values: []float64{0, 0}}, {Values: []float64{0}}}}
	if b.Chart() != nil || (Bars{}).Chart() != nil {
		t.Error("sin nada que enseñar no hay gráfica")
	}
	b.Groups[1].Values = []float64{0.004, 900} // uno diminuto se ve igual
	c := b.Chart()
	if len(c.Groups) != 2 || len(c.Groups[0].Bars) != 0 || len(c.Groups[1].Bars) != 2 || len(c.Groups[0].Values) != 2 {
		t.Fatalf("%+v", c)
	}
	for _, g := range c.Groups {
		for _, x := range g.Bars {
			if strings.Contains(x.Path, "NaN") || strings.Contains(x.Path, "--") || strings.Contains(x.Path, "e-") {
				t.Errorf("trazo raro: %s", x.Path)
			}
		}
	}
	if len(c.Ticks) < 4 || len(c.Ticks) > 6 {
		t.Errorf("%d marcas en el eje", len(c.Ticks))
	}
	for raw, want := range map[float64]float64{1: 1, 1.2: 2, 230: 250, 260: 500, 0.03: 0.05, 7: 10} {
		if got := niceStep(raw); got < want*0.999 || got > want*1.001 {
			t.Errorf("niceStep(%v) = %v, quiero %v", raw, got, want)
		}
	}
}

// TestCampoMal: el campo que está mal se marca, dice qué le pasa y se lleva el foco; los
// demás, nada, y el texto sale escapado.
func TestCampoMal(t *testing.T) {
	a := with(testApp(), "web/pagina.html", `{{define "pagina.html"}}{{range $n := .Campos}}<input name="{{$n}}" {{$.Invalid $n}}>{{$.FieldError $n}}{{end}}{{end}}`)
	k := newKit(t, a)
	for want, p := range map[string]Page{
		`<input name="uno" ><input name="dos" aria-invalid="true" aria-describedby="mal-dos" autofocus><span class="mal" id="mal-dos">falta &lt;eso&gt;</span>`: {Error: errors.New("falta <eso>"), Field: "dos"},
		`<input name="uno" ><input name="dos" >`: {Field: "dos"},
	} {
		d := &struct {
			Page
			Campos []string
		}{p, []string{"uno", "dos"}}
		k.Prepare(d, "", "")
		var b strings.Builder
		if err := k.Execute(&b, "pagina.html", d); err != nil || b.String() != want {
			t.Errorf("%v\n%s\nquiero\n%s", err, b.String(), want)
		}
	}
}

func TestInitial(t *testing.T) {
	for in, want := range map[string]string{"marta": "M", " ángel": "Á", "": "·", "<b>": "·", "7": "7"} {
		if got := initial(in); got != want {
			t.Errorf("initial(%q) = %q, quiero %q", in, got, want)
		}
	}
}

// TestInicio: el botón que lleva a todas las apps sale solo detrás de la pasarela, y la
// marca, el manifiesto y los estáticos van adonde toca en las páginas de la pasarela, que
// se ven también dentro de una app.
func TestInicio(t *testing.T) {
	const boton = `<a class="hub" href="/" aria-label="Inicio, con todas las apps">`
	normal, hub, panel := testApp(), testApp(), testApp()
	hub.IsHub, panel.Home = true, "/administracion/"
	for name, c := range map[string]struct {
		app  App
		base string
		page Page
		yes  []string
		no   []string
	}{
		"suelta":            {normal, "", Page{}, []string{`class="brand" href="/"`, `href="/manifest.webmanifest"`}, []string{`class="hub"`}},
		"tras la pasarela":  {normal, "/prueba", Page{}, []string{boton, `class="brand" href="/prueba/"`, `href="/prueba/manifest.webmanifest"`, `href="/prueba/static/`}, nil},
		"en otro puerto":    {normal, "/_hs", Page{Hub: "https://casa.example/"}, []string{`class="hub" href="https://casa.example/"`}, nil},
		"inicio":            {hub, "", Page{Hub: "/", Raiz: true, Manifest: "/static/m"}, []string{`class="brand" href="/"`, `href="/static/m"`}, []string{`class="hub"`}},
		"inicio en una app": {hub, "/prueba", Page{Raiz: true, Manifest: "-"}, []string{`class="brand" href="/"`, `href="/static/`}, []string{`class="hub"`, `rel="manifest"`, "/prueba/static/"}},
		"administración":    {panel, "", Page{Hub: "/"}, []string{boton, `class="brand" href="/administracion/"`}, nil},
	} {
		k := newKit(t, c.app)
		d := &struct{ Page }{c.page}
		k.Prepare(d, c.base, "")
		var b strings.Builder
		if err := k.Execute(&b, "pagina.html", d); err != nil {
			t.Fatal(name, err)
		}
		for _, s := range c.yes {
			if !strings.Contains(b.String(), s) {
				t.Errorf("%s: falta %s", name, s)
			}
		}
		for _, s := range c.no {
			if strings.Contains(b.String(), s) {
				t.Errorf("%s: sobra %s", name, s)
			}
		}
	}
}
