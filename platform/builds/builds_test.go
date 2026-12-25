package builds

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func id(c string) string { return strings.Repeat(c, 64) }

func TestEncodeAndRead(t *testing.T) {
	b := New(map[string]string{"gastos": id("a"), "tailscale_web": id("b"), "agenda": id("0")})
	out, err := b.Encode()
	if err != nil {
		t.Fatal(err)
	}
	want := `{
  "format": 1,
  "units": {
    "agenda": "` + id("0") + `",
    "gastos": "` + id("a") + `",
    "tailscale_web": "` + id("b") + `"
  }
}
`
	if string(out) != want {
		t.Fatalf("escribe:\n%s", out)
	}
	dir := t.TempDir()
	if _, err := Read(dir); !os.IsNotExist(err) {
		t.Fatalf("sin fichero: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, FileName), out, 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := Read(dir)
	if err != nil || got.ID("gastos") != id("a") || got.ID("otra") != "" {
		t.Fatalf("%+v %v", got, err)
	}
}

func TestParseRejects(t *testing.T) {
	for name, body := range map[string]string{
		"vacío":             ``,
		"no es JSON":        `<html>`,
		"a medias":          `{"format":1,"units":{"a":"` + id("a"),
		"otro formato":      `{"format":2,"units":{"a":"` + id("a") + `"}}`,
		"sin formato":       `{"units":{"a":"` + id("a") + `"}}`,
		"sin huellas":       `{"format":1,"units":{}}`,
		"campo desconocido": `{"format":1,"units":{"a":"` + id("a") + `"},"nuevo":1}`,
		"algo detrás":       `{"format":1,"units":{"a":"` + id("a") + `"}} {}`,
		"huella corta":      `{"format":1,"units":{"a":"abc"}}`,
		"huella vacía":      `{"format":1,"units":{"a":""}}`,
		"en mayúsculas":     `{"format":1,"units":{"a":"` + id("A") + `"}}`,
		"nombre con ruta":   `{"format":1,"units":{"../a":"` + id("a") + `"}}`,
		"enorme":            `{"format":1,"units":{"a":"` + id("a") + `"}}` + strings.Repeat(" ", maxSize),
	} {
		if b, err := Parse([]byte(body)); err == nil {
			t.Errorf("%s: admitido: %+v", name, b)
		}
	}
	for _, b := range []*Builds{{}, New(nil), New(map[string]string{"a": "x"}), New(map[string]string{"A": id("a")})} {
		if out, err := b.Encode(); err == nil {
			t.Errorf("escribe uno que no vale: %s", out)
		}
	}
}

func TestSameAndChanged(t *testing.T) {
	a := New(map[string]string{"igual": id("a"), "cambia": id("a"), "quitada": id("a")})
	b := New(map[string]string{"igual": id("a"), "cambia": id("b"), "nueva": id("a")})
	for unit, want := range map[string]bool{"igual": true, "cambia": false, "quitada": false, "nueva": false, "no_existe": false} {
		if Same(a, b, unit) != want || Same(b, a, unit) != want {
			t.Errorf("%s: quiero %v", unit, want)
		}
	}
	// Lo que no se sabe no es igual, tampoco dos veces.
	if Same(nil, nil, "igual") || Same(a, nil, "igual") || Same(nil, a, "igual") || Same(&Builds{}, &Builds{}, "igual") {
		t.Error("da por igual lo que no se sabe")
	}
	if got, want := Changed(a, b), []string{"cambia", "nueva", "quitada"}; !slices.Equal(got, want) {
		t.Errorf("cambian %q, quiero %q", got, want)
	}
	if got := Changed(a, a); len(got) != 0 {
		t.Errorf("cambian %q", got)
	}
	if got := Changed(nil, a); len(got) != 3 {
		t.Errorf("desde nada: %q", got)
	}
}
