package version

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// El identificador no dice de quién es ni se hace pasar por un navegador.
func TestUserAgent(t *testing.T) {
	for _, r := range UserAgent {
		if r < ' ' || r > '~' {
			t.Errorf("%q no puede ir en una cabecera", r)
		}
	}
	for _, bad := range []string{"http", "github", "www", "@", "Mozilla"} {
		if strings.Contains(UserAgent, bad) {
			t.Errorf("lleva %q: %s", bad, UserAgent)
		}
	}
}

// Nadie se presenta con otro: ni con uno propio de la app, que diría de más, ni
// con uno escrito a mano. La excepción es comicUserAgent, de Libros: cómo se
// consultan las series de cómic está pendiente de decidir. Cuando se decida, hay
// que quitarla de aquí.
func TestOnlyOneUserAgent(t *testing.T) {
	literal := regexp.MustCompile("[\"`](homeserver-[\\w-]+/\\d|Mozilla/)|\"User-Agent\", *[\"`]")
	pending := regexp.MustCompile(`(?m)^const comicUserAgent = .*$`)
	root, files := filepath.Join("..", ".."), 0
	for _, dir := range []string{"apps", "cmd", "internal", "platform"} {
		err := filepath.WalkDir(filepath.Join(root, dir), func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return err
			}
			b, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			files++
			name, _ := filepath.Rel(root, path)
			if filepath.ToSlash(name) == "apps/libros/catalog.go" {
				b = pending.ReplaceAll(b, nil)
			}
			if filepath.ToSlash(name) != "platform/version/version.go" && literal.Match(b) {
				t.Errorf("%s tiene escrito un User-Agent: hay que usar version.UserAgent", name)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if files < 50 {
		t.Fatalf("solo se han mirado %d ficheros", files)
	}
}
