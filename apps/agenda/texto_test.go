package main

import (
	"strings"
	"testing"
)

func TestValidText(t *testing.T) {
	for in, want := range map[string]string{
		"Año nuevo":      "Año nuevo",
		"A\xd1O NUEVO":   "AÑO NUEVO",
		"Caf\xe9 y café": "Café y café",
		"":               "",
	} {
		if got := validText(in); got != want {
			t.Errorf("validText(%q) = %q, quiero %q", in, got, want)
		}
	}
}

// Lo que se corta para la IA no puede acabar en medio dato: ya no se
// reconocería para ocultarlo.
func TestTruncateWhole(t *testing.T) {
	for _, c := range []struct {
		in, want string
		n        int
	}{
		{"cabe entero 600 000 000", "cabe entero 600 000 000", 40},
		{"llámame al 600 000 000 hoy", "llámame al…", 18},
		{"llámame al 600000000 hoy", "llámame al…", 15},
		{"llámame al 600 000 000 hoy", "llámame al…", 14}, // justo entre dos grupos
		{"escribe a ana@example.com ya", "escribe a…", 17},
		{"una frase corriente", "una frase…", 9},
		{"una frase corriente", "una frase…", 13},
		{"línea\nsiguiente", "línea…", 9},
		{"sinespacios", "…", 5},
		{"600 000 000", "…", 8},
	} {
		if got := truncateWhole(c.in, c.n); got != c.want {
			t.Errorf("truncateWhole(%q, %d) = %q, quiero %q", c.in, c.n, got, c.want)
		}
	}
	// El correo que se manda a resumir pasa por aquí.
	body := strings.Repeat("a", 1990) + " 600 000 000"
	if p := mailPrompt([]message{{Body: body}}); strings.Contains(p, "600") {
		t.Error("mailPrompt deja medio teléfono al final")
	}
}
