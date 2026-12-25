package ui

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
)

// Los tokens: tokens.json es la única fuente. tokens.css se genera de él (css, lo
// comprueba TestTokens), y de él saldrán también los de Android.

type tokens struct {
	Colors    []colorToken `json:"color"`
	Accent    []valueToken `json:"accent"` // solo el nombre: el valor lo da cada app
	Font      []valueToken `json:"font"`
	Type      []valueToken `json:"type"`
	Space     []valueToken `json:"space"`
	Size      []valueToken `json:"size"`
	Radius    []valueToken `json:"radius"`
	Elevation []valueToken `json:"elevation"`
	Motion    []valueToken `json:"motion"`
}

type colorToken struct{ Name, Light, Dark string }

type valueToken struct{ Name, Value string }

func loadTokens() (*tokens, error) {
	b, err := files.ReadFile("tokens.json")
	if err != nil {
		return nil, err
	}
	t := &tokens{}
	if err := json.Unmarshal(b, t); err != nil {
		return nil, fmt.Errorf("tokens.json: %w", err)
	}
	return t, nil
}

func (t *tokens) color(name string) (light, dark string) {
	for _, c := range t.Colors {
		if c.Name == name {
			return c.Light, c.Dark
		}
	}
	return "", ""
}

// darkMedia es el tema oscuro. Con «screen»: al imprimir se usan los colores claros,
// que si no saldría texto casi blanco sobre papel blanco.
const darkMedia = "@media screen and (prefers-color-scheme: dark)"

// css es el contenido de tokens.css.
func (t *tokens) css() string {
	var b strings.Builder
	b.WriteString("/* Generado de tokens.json: no se edita. go test ./platform/ui -run TestTokens -update */\n:root {\n")
	for _, c := range t.Colors {
		fmt.Fprintf(&b, "  --%s: %s;\n", c.Name, c.Light)
	}
	for _, group := range [][]valueToken{t.Font, t.Type, t.Space, t.Size, t.Radius, t.Elevation, t.Motion} {
		for _, v := range group {
			fmt.Fprintf(&b, "  --%s: %s;\n", v.Name, v.Value)
		}
	}
	b.WriteString("}\n" + darkMedia + " {\n  :root {\n")
	for _, c := range t.Colors {
		fmt.Fprintf(&b, "    --%s: %s;\n", c.Name, c.Dark)
	}
	b.WriteString("  }\n}\n")
	return b.String()
}

// Cuánto acento lleva su versión suave, que es el fondo de un distintivo o de la
// pestaña marcada, sobre el papel de cada tema.
const softLight, softDark = 0.13, 0.14

// loadTheme comprueba el acento y da sus reglas. El contraste se mira aquí, al arrancar,
// porque depende de cada app: 4,5:1, el del texto (WCAG 1.4.3).
func (k *Kit) loadTheme() (string, error) {
	t, err := loadTokens()
	if err != nil {
		return "", err
	}
	k.Theme.Light, k.Theme.Dark = t.color("paper")
	cardLight, cardDark := t.color("card")
	ruleLight, ruleDark := t.color("rule-soft")
	mutedLight, mutedDark := t.color("muted")
	mode := func(accent, inkOnIt, paper, card, rule, muted string, soft float64) (string, error) {
		c, err := parseColor(accent)
		if err != nil {
			return "", fmt.Errorf("ui: el acento de %s: %w", k.Title, err)
		}
		s := c.over(mustColor(card), soft)
		for _, x := range []struct {
			fg, bg rgb
			where  string
		}{{c, mustColor(paper), "el fondo"}, {c, mustColor(card), "una tarjeta"}, {c, mustColor(rule), "una fila señalada"}, {c, s, "su versión suave"}, {mustColor(muted), s, "su versión suave, el texto apagado"}, {mustColor(inkOnIt), c, "el acento, el texto"}} {
			if r := contrast(x.fg, x.bg); r < 4.5 {
				return "", fmt.Errorf("ui: el acento %s de %s no se lee: %.2f:1 sobre %s, y hace falta 4,5:1", accent, k.Title, r, x.where)
			}
		}
		return fmt.Sprintf("--accent: %s; --accent-ink: %s; --accent-soft: %s;", accent, inkOnIt, s), nil
	}
	light, err1 := mode(k.Accent.Light, "#ffffff", k.Theme.Light, cardLight, ruleLight, mutedLight, softLight)
	dark, err2 := mode(k.Accent.Dark, "#0b0d0f", k.Theme.Dark, cardDark, ruleDark, mutedDark, softDark)
	if err := errors.Join(err1, err2); err != nil {
		return "", err
	}
	return ":root { " + light + " }\n" + darkMedia + " { :root { " + dark + " } }\n", nil
}

type rgb [3]float64 // de 0 a 255

func parseColor(s string) (rgb, error) {
	n, err := strconv.ParseUint(strings.TrimPrefix(s, "#"), 16, 32)
	if err != nil || len(s) != 7 || s[0] != '#' {
		return rgb{}, fmt.Errorf("«%s» no es un color como #1f6a66", s)
	}
	return rgb{float64(n >> 16), float64(n >> 8 & 0xff), float64(n & 0xff)}, nil
}

// mustColor es para los de tokens.json, que ya comprueban los tests.
func mustColor(s string) rgb {
	c, err := parseColor(s)
	if err != nil {
		panic("tokens.json: " + err.Error())
	}
	return c
}

func (c rgb) String() string {
	return fmt.Sprintf("#%02x%02x%02x", int(math.Round(c[0])), int(math.Round(c[1])), int(math.Round(c[2])))
}

// over mezcla el color con el del fondo; part es cuánto hay de él.
func (c rgb) over(bg rgb, part float64) rgb {
	for i := range c {
		c[i] = c[i]*part + bg[i]*(1-part)
	}
	return c
}

// luminance y contrast, como los define WCAG 2.
func (c rgb) luminance() float64 {
	lin := func(v float64) float64 {
		if v /= 255; v <= 0.04045 {
			return v / 12.92
		}
		return math.Pow((v+0.055)/1.055, 2.4)
	}
	return 0.2126*lin(c[0]) + 0.7152*lin(c[1]) + 0.0722*lin(c[2])
}

func contrast(a, b rgb) float64 {
	x, y := a.luminance(), b.luminance()
	return (max(x, y) + 0.05) / (min(x, y) + 0.05)
}
