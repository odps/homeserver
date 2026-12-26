package gateway

import (
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// hojaPanel es la hoja de Administración, con la carcasa delante.
func hojaPanel(t *testing.T) string {
	t.Helper()
	w := httptest.NewRecorder()
	kitPanel().ServeStatic(w, httptest.NewRequest("GET", "/static/app.css", nil))
	if w.Code != http.StatusOK {
		t.Fatal(w.Code)
	}
	return w.Body.String()
}

// Los colores de Administración son los comunes, que ya comprueba platform/ui, y los que
// mezcla ella se leen: 4,5:1 los textos (WCAG 1.4.3) en claro y en oscuro.
func TestContraste(t *testing.T) {
	css := hojaPanel(t)
	b, err := administracionFS.ReadFile("administracion/web/static/app.css")
	if err != nil {
		t.Fatal(err)
	}
	propia := string(b)
	if !strings.HasSuffix(css, propia) {
		t.Fatal("la hoja de Administración no va detrás de la carcasa")
	}
	temas := []map[string]string{{}, {}}
	for _, m := range regexp.MustCompile(`:root \{([^}]*)\}`).FindAllStringSubmatchIndex(css, -1) {
		i := 0
		if antes := css[:m[0]]; strings.Count(antes, "{") > strings.Count(antes, "}") { // dentro del @media del oscuro
			i = 1
		}
		for _, v := range regexp.MustCompile(`--([a-z0-9-]+): (#[0-9a-f]{6});`).FindAllStringSubmatch(css[m[2]:m[3]], -1) {
			temas[i][v[1]] = v[2]
		}
	}
	for i, tema := range []string{"claro", "oscuro"} {
		vars := temas[i]
		if vars["accent"] == "" || vars["paper"] == "" {
			t.Fatalf("%s: sin colores", tema)
		}
		for _, k := range []string{"ok", "danger", "warn"} { // los estados, en su fondo suave (.pill)
			if !strings.Contains(propia, "color: var(--"+k+"); background: color-mix(in srgb, var(--"+k+") 9%, transparent)") {
				t.Errorf("el fondo de --%s no es el que se comprueba aquí", k)
			}
			if r := contraste(t, vars[k], mezcla(t, vars[k], vars["card"], .09)); r < 4.5 {
				t.Errorf("%s: --%s en su fondo suave: %.2f:1", tema, k, r)
			}
		}
		if r := contraste(t, vars["accent"], vars["accent-soft"]); r < 4.5 {
			t.Errorf("%s: el acento en su fondo suave: %.2f:1", tema, r)
		}
	}
	for _, m := range regexp.MustCompile(`var\(--([a-z0-9-]+)\)`).FindAllStringSubmatch(propia, -1) {
		if !strings.Contains(css, "--"+m[1]+": ") {
			t.Errorf("usa --%s, que no está en platform/ui", m[1])
		}
	}
	// Los campos usan el borde comprobado.
	for _, sel := range []string{"input, select", ".check"} {
		i := strings.Index(propia, "\n"+sel+" {")
		if i < 0 || !strings.Contains(propia[i:i+strings.Index(propia[i:], "}")], "solid var(--field)") {
			t.Errorf("«%s» no usa --field", sel)
		}
	}
	// Ningún texto por debajo de 11 px (0,69 rem).
	for _, m := range regexp.MustCompile(`font-size: ([0-9.]+)(rem|px)`).FindAllStringSubmatch(propia, -1) {
		n, _ := strconv.ParseFloat(m[1], 64)
		if m[2] == "rem" {
			n *= 16
		}
		if n < 11 {
			t.Errorf("texto de %.1f px: %s", n, m[0])
		}
	}
}

// mezcla es color-mix(in srgb, a <parte>, transparent) sobre b.
func mezcla(t *testing.T, a, b string, parte float64) string {
	t.Helper()
	x, err1 := strconv.ParseUint(a[1:], 16, 32)
	y, err2 := strconv.ParseUint(b[1:], 16, 32)
	if err1 != nil || err2 != nil {
		t.Fatal(a, b)
	}
	var out uint64
	for _, shift := range []uint{16, 8, 0} {
		v := float64(x>>shift&255)*parte + float64(y>>shift&255)*(1-parte)
		out |= uint64(math.Round(v)) << shift
	}
	return fmt.Sprintf("#%06x", out)
}

func contraste(t *testing.T, a, b string) float64 {
	t.Helper()
	lum := func(c string) float64 {
		n, err := strconv.ParseUint(strings.TrimPrefix(c, "#"), 16, 32)
		if err != nil || len(c) != 7 {
			t.Fatalf("color %q", c)
		}
		canal := func(shift uint) float64 {
			v := float64(n>>shift&255) / 255
			if v <= 0.04045 {
				return v / 12.92
			}
			return math.Pow((v+0.055)/1.055, 2.4)
		}
		return 0.2126*canal(16) + 0.7152*canal(8) + 0.0722*canal(0)
	}
	x, y := lum(a), lum(b)
	return (max(x, y) + 0.05) / (min(x, y) + 0.05)
}
