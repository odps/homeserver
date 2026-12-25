package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// Las normas de las piezas comunes (docs/CONVENTIONS.md, «La web» y «Lo común»). Una app
// entra sola en las de la web al usar httpx; ShellOnly, que es la carcasa sin la hoja
// común, la deja fuera de ellas.

// ownGuards son las apps que aún llevan su copia de lo que hace platform/netguard. Solo
// puede menguar: al pasar una, se quita.
var ownGuards = []string{"asistente"}

func TestKitRules(t *testing.T) {
	onKit := 0
	dirs := []string{filepath.Join("..", "nueva", "_plantilla")}
	for _, name := range slices.Sorted(maps.Keys(apps)) {
		dirs = append(dirs, filepath.Join("..", "..", "apps", name))
	}
	for _, dir := range dirs {
		name := filepath.Base(dir)
		app := map[string]string{} // lo que va en hs: ruta en la app → contenido
		err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || strings.HasSuffix(p, "_test.go") || !slices.Contains([]string{".go", ".css", ".html"}, filepath.Ext(p)) {
				return err
			}
			b, err := os.ReadFile(p)
			app[filepath.ToSlash(p)] = string(b)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		kit, guard := usesKit(app), false
		if kit {
			onKit++
		}
		for p, src := range app {
			guard = guard || strings.HasSuffix(p, ".go") && strings.Contains(src, ".IsPrivate()")
			if kit {
				for _, bad := range breaksKit(t, p, src) {
					t.Error(bad)
				}
			}
		}
		switch listed := slices.Contains(ownGuards, name); {
		case guard && !listed:
			t.Errorf("%s decide por su cuenta qué direcciones son de fuera: usa platform/netguard", name)
		case !guard && listed:
			t.Errorf("%s ya no lleva su copia de netguard: quítala de ownGuards", name)
		}
	}
	if onKit < 2 {
		t.Errorf("solo %d apps en la base común: la prueba no mira nada", onKit)
	}
}

// TestIconsDiffer: el icono es lo que distingue una app de otra en la barra y en la
// pantalla del móvil.
func TestIconsDiffer(t *testing.T) {
	files, err := filepath.Glob("../../apps/*/web/static/icon.svg")
	if err != nil || len(files) < 2 {
		t.Fatal(files, err)
	}
	seen := map[string]string{}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if other, ok := seen[string(b)]; ok {
			t.Errorf("%s y %s son el mismo icono", other, f)
		}
		seen[string(b)] = f
	}
}

func usesKit(app map[string]string) bool {
	kit := false
	for p, src := range app {
		if strings.HasSuffix(p, ".go") {
			if strings.Contains(src, "ShellOnly:") {
				return false
			}
			kit = kit || strings.Contains(src, "httpx.New(")
		}
	}
	return kit
}

// Un color escrito a mano: no cambia con el tema ni con tokens.json. En el HTML, solo
// donde puede ir uno: «#reglas» es un enlace.
var (
	reColorCSS  = regexp.MustCompile(`#[0-9a-fA-F]{3,8}\b|\b(rgba?|hsla?|oklch|oklab|hwb|lab|lch)\(`)
	reColorHTML = regexp.MustCompile(`(fill|stroke|color)="#|\sstyle=`)
)

// breaksKit dice qué normas incumple un fichero de una app que está en la base común.
func breaksKit(t *testing.T, p, src string) (out []string) {
	t.Helper()
	colors, instead := reColorCSS, "un color escrito a mano: usa var(--…), de platform/ui/tokens.json"
	switch filepath.Ext(p) {
	case ".html":
		colors, instead = reColorHTML, "un color o un estilo en el HTML: usa una clase"
	case ".go":
		return plainErrors(t, p, src)
	}
	for i, line := range strings.Split(src, "\n") {
		if colors.MatchString(line) {
			out = append(out, p+":"+strconv.Itoa(i+1)+": "+instead)
		}
	}
	return out
}

// plainErrors busca http.Error en las páginas (httpx.Handler): devuelven el error, y
// httpx lo registra y lo explica. Fuera de ellas vale: es para otra app o un script.
func plainErrors(t *testing.T, p, src string) (out []string) {
	t.Helper()
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, p, src, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	is := func(e ast.Expr, pkg, name string) bool {
		sel, ok := e.(*ast.SelectorExpr)
		if !ok || sel.Sel.Name != name {
			return false
		}
		x, ok := sel.X.(*ast.Ident)
		return ok && x.Name == pkg
	}
	check := func(ft *ast.FuncType, body *ast.BlockStmt) {
		if body == nil || ft.Results == nil || !slices.ContainsFunc(ft.Params.List, func(x *ast.Field) bool { return is(x.Type, "http", "ResponseWriter") }) {
			return
		}
		ast.Inspect(body, func(n ast.Node) bool {
			if c, ok := n.(*ast.CallExpr); ok && is(c.Fun, "http", "Error") {
				out = append(out, fset.Position(c.Pos()).String()+": http.Error en una página: devuelve el error (app.Bad, app.ErrNotFound)")
			}
			return true
		})
	}
	ast.Inspect(f, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.FuncDecl:
			check(n.Type, n.Body)
		case *ast.FuncLit:
			check(n.Type, n.Body)
		}
		return true
	})
	return out
}

func TestBreaksKit(t *testing.T) {
	for _, c := range []struct {
		file, src string
		want      int
	}{
		{"a.css", ".x { color: var(--ink); }\n#reglas { margin: 0; }", 0},
		{"a.css", ".x { color: #fff; }\n.y { background: rgba(0,0,0,.5); }", 2},
		{"a.html", `<a href="{{.Base}}/x#fea">x</a> <svg fill="none">`, 0},
		{"a.html", `<svg><path fill="#1f6a66"/></svg>` + "\n" + `<p style="margin:0">`, 2},
		{"a.go", "package x\nfunc p(rw http.ResponseWriter, r *http.Request, who app.Identity) error { http.Error(rw, \"\", 400); return nil }", 1},
		{"a.go", "package x\nfunc p(rw http.ResponseWriter, r *http.Request) { http.Error(rw, \"\", 400) }", 0},
	} {
		if got := breaksKit(t, c.file, c.src); len(got) != c.want {
			t.Errorf("%s: %q, quiero %d", c.src, got, c.want)
		}
	}
	if usesKit(map[string]string{"web.go": "httpx.New(env, ui.App{ShellOnly: true})"}) || !usesKit(map[string]string{"web.go": "httpx.New(env, ui.App{})"}) {
		t.Error("usesKit")
	}
}
