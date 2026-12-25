package textx_test

import (
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"homeserver/platform/seal"
	"homeserver/platform/textx"
)

func TestFold(t *testing.T) {
	for in, want := range map[string]string{"": "", "ÁÉÍÓÚ Üü Ññ Çç": "aeiou uu nn cc", "Pingu\u0308ino a\u0301rbol": "pinguino arbol", "L·l 1º ½ €": "l·l 1º ½ €",
		"Straße ﬁn": "straße ﬁn", "ПРИВЕТ й": "привет и", "\xff": "\ufffd"} {
		if got := textx.Fold(in); got != want {
			t.Errorf("Fold(%q) = %q, quiero %q", in, got, want)
		}
	}
	if got := textx.Words("¿Qué tal, señor-García? 2,5 kg (½)\n"); !slices.Equal(got, []string{"que", "tal", "senor", "garcia", "2", "5", "kg", "½"}) {
		t.Errorf("Words: %q", got)
	}
}

// Las huellas de lo ya guardado dependen de que esto dé siempre lo mismo que
// platform/seal.
func FuzzFoldLikeSeal(f *testing.F) {
	for _, s := range []string{"Ñandú", "İstanbul", "ΑΣ", "a\u0301\u0327", "\xc3(", "x²½Ⅷ", "ﷺ", "\u200b\u202e"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		if textx.Fold(s) != seal.Fold(s) || !slices.Equal(textx.Words(s), seal.Words(s)) {
			t.Errorf("%q: distinto de seal", s)
		}
	})
}

func TestLineAndClip(t *testing.T) {
	for _, c := range []struct {
		in         string
		n          int
		line, clip string
	}{
		{"  Pan   de\tmolde \n", 40, "Pan de molde", "Pan   de\tmolde"},
		{"uno\r\ndos\n\n tres ", 40, "uno dos tres", "uno\ndos\n\n tres"},
		{"árbol ñandú", 7, "árbol ñ", "árbol ñ"},
		{"uno dos", 4, "uno", "uno"},
		{"justo", 5, "justo", "justo"},
		{"algo", 0, "", ""},
		{"\u00a0duro\u00a0", 10, "duro", "duro"},
		{"a\x00b\x1b[31m\x7f\u0085", 10, "ab[31m", "ab[31m"},
		{"\ufeffno\u200bmbre\u202efalso\u2066", 20, "nombrefalso", "nombrefalso"},
		{"mal\xff\xfeo", 10, "malo", "malo"},
		{"👨\u200d👩\u200d👧", 10, "👨\u200d👩\u200d👧", "👨\u200d👩\u200d👧"},
		{" \x00 \n", 5, "", ""},
	} {
		if got := textx.Line(c.in, c.n); got != c.line {
			t.Errorf("Line(%q, %d) = %q, quiero %q", c.in, c.n, got, c.line)
		}
		if got := textx.Clip(c.in, c.n); got != c.clip {
			t.Errorf("Clip(%q, %d) = %q, quiero %q", c.in, c.n, got, c.clip)
		}
	}
	long := strings.Repeat("ñ ", 1<<20)
	if got := textx.Line(long, 99); utf8.RuneCountInString(got) != 99 {
		t.Errorf("de un texto largo salen %d caracteres", utf8.RuneCountInString(got))
	}
}
