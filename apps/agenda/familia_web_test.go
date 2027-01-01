package agenda

import (
	"math"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"

	"homeserver/platform/juntas"
	"homeserver/platform/ui"
)

// Lo que comparten las apps de formularios: los colores, los campos y las pestañas. De la hoja
// común ya responden los tests de platform/ui; aquí se mira lo que llega con la de cada una
// detrás. Está aquí por ser la primera de la lista; lee los ficheros de todas.

var familia = []string{"agenda", "asistente", "cartera", "casa", "coche", "compra", "entreno", "gastos", "habitos", "leer", "noticias", "papeles", "series"}

func ficheroWeb(t *testing.T, app, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", app, "web", filepath.FromSlash(name)))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

var acento = regexp.MustCompile(`ui\.Accent\{(?:Light: )?"(#[0-9a-f]{6})", (?:Dark: )?"(#[0-9a-f]{6})"\}`)

// Las que van juntas no lo escriben: usan el de platform/juntas.
var (
	acentoJuntas = regexp.MustCompile(`Accent: +juntas\.(\w+)\.Accent`)
	lasJuntas    = map[string]ui.Accent{"Agenda": juntas.Agenda.Accent, "Noticias": juntas.Noticias.Accent}
)

func acentoDe(t *testing.T, app, src string) ui.Accent {
	t.Helper()
	code := ficheroWeb(t, app, src)
	if m := acentoJuntas.FindStringSubmatch(code); m != nil {
		return lasJuntas[m[1]]
	}
	m := acento.FindStringSubmatch(code)
	if m == nil {
		t.Fatalf("%s: no se encuentra su acento", app)
	}
	return ui.Accent{Light: m[1], Dark: m[2]}
}

// hoja es la hoja de estilos que llega al navegador: los colores comunes con el acento de la
// app, la carcasa y, detrás, lo suyo.
func hoja(t *testing.T, app string) string {
	t.Helper()
	css := ficheroWeb(t, app, "static/app.css")
	src := "../web.go"
	if app == "asistente" {
		src = "../app.go"
	}
	kit, err := ui.New(ui.App{Title: app, Accent: acentoDe(t, app, src), Web: fstest.MapFS{
		"web/vacia.html":      {Data: []byte(`{{define "vacia"}}{{end}}`)}, // tiene que haber alguna
		"web/static/icon.svg": {Data: []byte(ficheroWeb(t, app, "static/icon.svg"))},
		"web/static/app.css":  {Data: []byte(css)},
	}})
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	kit.ServeStatic(rec, httptest.NewRequest("GET", "/static/app.css", nil))
	return rec.Body.String()
}

// luminancia y contraste, como los define WCAG 2.
func luminancia(t *testing.T, hex string) float64 {
	t.Helper()
	h := strings.TrimPrefix(hex, "#")
	if len(h) == 3 {
		h = string([]byte{h[0], h[0], h[1], h[1], h[2], h[2]})
	}
	n, err := strconv.ParseUint(h, 16, 32)
	if err != nil || len(h) != 6 {
		t.Fatalf("color %q", hex)
	}
	lin := func(v uint64) float64 {
		c := float64(v&0xff) / 255
		if c <= 0.04045 {
			return c / 12.92
		}
		return math.Pow((c+0.055)/1.055, 2.4)
	}
	return 0.2126*lin(n>>16) + 0.7152*lin(n>>8) + 0.0722*lin(n)
}

func contraste(t *testing.T, a, b string) float64 {
	x, y := luminancia(t, a), luminancia(t, b)
	return (max(x, y) + 0.05) / (min(x, y) + 0.05)
}

var (
	reglaRoot  = regexp.MustCompile(`:root \{([^}]*)\}`)
	tokenColor = regexp.MustCompile(`--([\w-]+): (#[0-9a-fA-F]+);`)
	temaOscuro = regexp.MustCompile(`@media (?:screen and )?\(prefers-color-scheme: dark\) \{\s*:root \{[^}]*\}`)
)

// temas devuelve los tokens de color de una hoja en claro y en oscuro. Lo que
// el oscuro no cambia vale lo mismo que en claro.
func temas(css string) (claro, oscuro map[string]string) {
	claro, oscuro = map[string]string{}, map[string]string{}
	read := func(text string, into map[string]string) {
		for _, r := range reglaRoot.FindAllStringSubmatch(text, -1) {
			for _, m := range tokenColor.FindAllStringSubmatch(r[1], -1) {
				into[m[1]] = m[2]
			}
		}
	}
	read(temaOscuro.ReplaceAllString(css, ""), claro)
	for k, v := range claro {
		oscuro[k] = v
	}
	read(strings.Join(temaOscuro.FindAllString(css, -1), "\n"), oscuro)
	return claro, oscuro
}

// TestContraste calcula el contraste de los tokens: 4,5:1 en el texto y 3:1 en
// el borde de los campos (WCAG 1.4.3 y 1.4.11), en claro y en oscuro.
func TestContraste(t *testing.T) {
	const texto, borde = 4.5, 3.0
	for _, a := range familia {
		css := hoja(t, a)
		claro, oscuro := temas(css)
		for name, tk := range map[string]map[string]string{"claro": claro, "oscuro": oscuro} {
			check := func(fg, bg string, least float64) {
				t.Helper()
				if tk[fg] == "" || tk[bg] == "" {
					t.Errorf("%s, %s: falta --%s o --%s", a, name, fg, bg)
				} else if r := contraste(t, tk[fg], tk[bg]); r < least {
					t.Errorf("%s, %s: --%s sobre --%s da %.2f:1; hace falta %.1f:1", a, name, fg, bg, r, least)
				}
			}
			var fondos, suaves []string
			for k := range tk {
				if slices.Contains([]string{"paper", "card", "today"}, k) {
					fondos = append(fondos, k)
				} else if strings.HasSuffix(k, "-soft") {
					suaves = append(suaves, k)
				}
			}
			for _, bg := range slices.Concat(fondos, suaves) { // el texto normal va en cualquier sitio
				for _, fg := range []string{"ink", "ink-2", "muted"} {
					check(fg, bg, texto)
				}
			}
			for _, bg := range fondos {
				check("field", bg, borde)
				check("accent", bg, texto)
				for _, fg := range []string{"ok", "up", "down", "warn", "danger", "star", "cheap", "mid", "dear"} {
					if tk[fg] != "" {
						check(fg, bg, texto)
					}
				}
			}
			for _, bg := range suaves { // los distintivos: cada color sobre el suyo
				if fg := strings.TrimSuffix(bg, "-soft"); fg != "rule" {
					check(fg, bg, texto)
				}
			}
			check("accent", "rule-soft", texto)
			check("accent-ink", "accent", texto)
			check("paper", "ink", texto) // el botón principal
			if tk["warn-soft"] == "" && tk["warn"] != "" {
				check("warn", "accent-soft", texto) // el aviso de error de Noticias
			}
		}
	}
}

var (
	reglaCampo   = regexp.MustCompile(`(?m)^input(?::where\(|\[type=text\])[^{]*\{([^}]*)\}`)
	reglaPestana = regexp.MustCompile(`(?m)^\s*\.tabs a \{([^}]*)\}`)
	tamano       = regexp.MustCompile(`font-size: ([\d.]+)(rem|px);`)
	atenuado     = regexp.MustCompile(`(?m)^(?:::placeholder|\.ver|\.hecho .*|\.others .*) \{[^}]*opacity: \.\d`)
)

// TestCamposYPestanas: los campos usan el borde comprobado arriba, nada vuelve a
// bajar el contraste con opacity y las pestañas se leen (11 px o más).
func TestCamposYPestanas(t *testing.T) {
	for _, a := range familia {
		css := hoja(t, a)
		campo := reglaCampo.FindStringSubmatch(css)
		if campo == nil || !strings.Contains(campo[1], "border: 1px solid var(--field)") {
			t.Errorf("%s: el borde de los campos no es var(--field)", a)
		}
		if !strings.Contains(css, "::placeholder { color: var(--muted); opacity: 1; }") {
			t.Errorf("%s: el texto de ejemplo de los campos no va en --muted entero", a)
		}
		if m := atenuado.FindString(css); m != "" {
			t.Errorf("%s: texto atenuado con opacity: %s", a, m)
		}
		for _, r := range reglaPestana.FindAllStringSubmatch(css, -1) {
			for _, m := range tamano.FindAllStringSubmatch(r[1], -1) {
				px, _ := strconv.ParseFloat(m[1], 64)
				if m[2] == "rem" {
					px *= 16
				}
				if px < 11 {
					t.Errorf("%s: pestañas a %.1f px", a, px)
				}
			}
		}
	}
}
