package gateway

import (
	"math"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// Contraste de los colores de app.css en claro y en oscuro: 4,5:1 los textos y
// 3:1 los bordes de los campos (WCAG 1.4.3 y 1.4.11).
func TestContraste(t *testing.T) {
	css := string(estaticos()["app.css"].datos)
	bloques := regexp.MustCompile(`:root \{([^}]*)\}`).FindAllStringSubmatch(css, -1)
	if len(bloques) != 2 {
		t.Fatalf("%d bloques :root, quiero el claro y el oscuro", len(bloques))
	}
	vars := map[string]string{}
	for i, tema := range []string{"claro", "oscuro"} {
		for _, m := range regexp.MustCompile(`--([a-z0-9-]+): (#[0-9a-f]{6});`).FindAllStringSubmatch(bloques[i][1], -1) {
			vars[m[1]] = m[2]
		}
		for _, c := range []struct {
			min    float64
			colors string
			fondos string
		}{
			{4.5, "text muted faint", "bg surface surface-2 field"},
			{4.5, "accent ok-text bad-text warn-text", "bg surface"},
			{4.5, "accent-text", "accent"},
			{4.5, "danger-text", "danger"},
			{3, "field-border", "bg surface surface-2 field"},
		} {
			for _, a := range strings.Fields(c.colors) {
				for _, b := range strings.Fields(c.fondos) {
					if r := contraste(t, vars[a], vars[b]); r < c.min {
						t.Errorf("%s: --%s sobre --%s: %.2f:1, mínimo %.1f", tema, a, b, r, c.min)
					}
				}
			}
		}
	}
	// Los campos usan el borde comprobado.
	for _, sel := range []string{"input, select", ".check", ".switch input"} {
		i := strings.Index(css, "\n"+sel+" {")
		if i < 0 || !strings.Contains(css[i:i+strings.Index(css[i:], "}")], "var(--field-border)") {
			t.Errorf("«%s» no usa --field-border", sel)
		}
	}
	// Ningún texto por debajo de 11 px (0,69 rem).
	for _, m := range regexp.MustCompile(`font-size: ([0-9.]+)(rem|px)`).FindAllStringSubmatch(css, -1) {
		n, _ := strconv.ParseFloat(m[1], 64)
		if m[2] == "rem" {
			n *= 16
		}
		if n < 11 {
			t.Errorf("texto de %.1f px: %s", n, m[0])
		}
	}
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
