package main

import (
	"database/sql"
	"encoding/json"
	"flag"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// Todo proceso de hs inicializa los paquetes de todas las apps y servicios: lo que
// cueste uno lo pagan todos, unas quince veces. Aquí se vigila que no cueste, y que
// inicializarse no haga nada. Las normas, en docs/CONVENTIONS.md.

// Lo que puede reservar un paquete al inicializarse. Se mide en memoria y no en
// tiempo, que cambia de una máquina a otra. Lo normal en una app son 1 a 5 KB; unas
// plantillas o una tabla de datos que se construye al arrancar, 200 KB o más.
const (
	maxInitBytes, maxInitAllocs = 48 << 10, 500 // de los nuestros
	maxOtherBytes               = 320 << 10     // de una dependencia (la que más, 256 KB: go-readability)
	maxTotalBytes               = 2 << 20
)

// initState es cómo queda un proceso de hs antes de empezar main.
type initState struct {
	Goroutines int
	Stacks     string
	Routes     []string // en http.DefaultServeMux
	Flags      []string
	SQLDrivers []string
}

func reportInit() {
	s := initState{Goroutines: runtime.NumGoroutine(), SQLDrivers: sql.Drivers()}
	buf := make([]byte, 64<<10)
	s.Stacks = string(buf[:runtime.Stack(buf, true)])
	for _, p := range []string{"/", "/x", "/health", "/mcp", "/debug/vars", "/debug/pprof/"} {
		req, _ := http.NewRequest("GET", "http://127.0.0.1"+p, nil)
		if _, pattern := http.DefaultServeMux.Handler(req); pattern != "" {
			s.Routes = append(s.Routes, pattern)
		}
	}
	flag.VisitAll(func(f *flag.Flag) {
		if !strings.HasPrefix(f.Name, "test.") {
			s.Flags = append(s.Flags, f.Name)
		}
	})
	json.NewEncoder(os.Stdout).Encode(s)
}

var initLine = regexp.MustCompile(`(?m)^init (\S+) @[^,]*, [^,]* clock, (\d+) bytes, (\d+) allocs`)

func TestInitIsCheap(t *testing.T) {
	me, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(me)
	// Sin configuración: inicializarse no puede depender de ella.
	cmd.Env = append(slices.DeleteFunc(os.Environ(), func(kv string) bool {
		k, _, _ := strings.Cut(kv, "=")
		return k == "DATABASE_URL" || k == "DATA_DIR" || k == "ADDR" || strings.HasPrefix(k, "HS_")
	}), "HS_TEST=init", "GODEBUG=inittrace=1")
	cmd.Dir = t.TempDir()
	var trace strings.Builder
	cmd.Stderr = &trace
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("%v\n%s", err, &trace)
	}

	total, ours := 0, 0
	for _, m := range initLine.FindAllStringSubmatch(trace.String(), -1) {
		pkg := m[1]
		bytes, _ := strconv.Atoi(m[2])
		allocs, _ := strconv.Atoi(m[3])
		total += bytes
		switch {
		case !strings.HasPrefix(pkg, "homeserver/"):
			if bytes > maxOtherBytes {
				t.Errorf("la dependencia %s reserva %d KB al inicializarse (máximo %d)", pkg, bytes>>10, maxOtherBytes>>10)
			}
			continue
		case strings.HasPrefix(pkg, "homeserver/cmd/hs"): // este test
			continue
		case bytes > maxInitBytes || allocs > maxInitAllocs:
			t.Errorf("%s reserva %d KB en %d veces al inicializarse (máximo %d KB y %d): con sync.OnceValue, solo al usarlo", pkg, bytes>>10, allocs, maxInitBytes>>10, maxInitAllocs)
		}
		ours++
		t.Logf("%-32s %6d B %5d reservas", pkg, bytes, allocs)
	}
	if ours < 3 { // gastos, version, hora…: si no salen, es que no se está midiendo
		t.Fatalf("solo salen %d paquetes nuestros:\n%s", ours, &trace)
	}
	t.Logf("en total, %d KB", total>>10)
	if total > maxTotalBytes {
		t.Errorf("inicializar hs reserva %d KB (máximo %d)", total>>10, maxTotalBytes>>10)
	}

	var s initState
	if err := json.Unmarshal(out, &s); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if s.Goroutines != 1 {
		t.Errorf("%d goroutines antes de empezar:\n%s", s.Goroutines, s.Stacks)
	}
	if len(s.Routes)+len(s.Flags)+len(s.SQLDrivers) > 0 {
		t.Errorf("registrado para todo el proceso: rutas %q, flags %q, drivers %q", s.Routes, s.Flags, s.SQLDrivers)
	}
}

// Lo que no se nota midiendo: qué hace el código al inicializarse, y qué usan las apps
// que sea de todo el proceso.
func TestSourceFollowsRules(t *testing.T) {
	files := 0
	check := func(dir string, isApp bool) {
		err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return err
			}
			src, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			files++
			for _, bad := range breaks(t, path, src, isApp) {
				t.Error(bad)
			}
			return nil
		})
		if err != nil {
			t.Error(err)
		}
	}
	for name := range apps {
		check(filepath.Join("..", "..", "apps", name), true)
	}
	if dir := filepath.Join("..", "..", "internal"); exists(dir) {
		check(dir, false)
	}
	if files < 5 {
		t.Fatalf("solo se han mirado %d ficheros", files)
	}
}

func exists(path string) bool { _, err := os.Stat(path); return err == nil }

// notInInit es lo que no se puede llamar para dar valor a una variable del paquete. "*"
// es cualquier función.
var notInInit = map[string][]string{
	"html/template": {"Must"}, "text/template": {"Must"},
	"time": {"LoadLocation", "AfterFunc", "NewTicker", "Tick"},
	"os":   {"*"}, "os/exec": {"*"}, "net": {"Listen", "Dial"}, "mime": {"AddExtensionType"}, "expvar": {"*"},
}

// outbound es con qué se pide algo a otro servidor.
const outbound = "platform/netguard o, a un servicio fijo, un http.Client con plazo"

// notInApps es lo que una app no usa en ningún sitio, y lo que se usa en su lugar.
var notInApps = map[string]map[string]string{
	"os":      {"Getenv": "env.Config", "LookupEnv": "env.Config", "Environ": "env.Config", "ExpandEnv": "env.Config", "Setenv": "env.Config", "Exit": "un error", "Chdir": "env.DataDir"},
	"context": {"Background": "env.Go o env.Once, o context.WithoutCancel", "TODO": "env.Go o env.Once"},
	"net/http": {"Handle": "env.Mux", "HandleFunc": "env.Mux", "DefaultServeMux": "env.Mux",
		"Get": outbound, "Head": outbound, "Post": outbound, "PostForm": outbound, "DefaultClient": outbound},
	"os/signal":                  {"*": "el contexto de env.Go"},
	"flag":                       {"*": "env.Config"},
	"expvar":                     {"*": "env.Mux"},
	"runtime/debug":              {"*": "GOMEMLIMIT, en deploy/apps.json"},
	"log":                        {"*": "env.Log"},
	"log/slog":                   {"Debug": "env.Log", "Info": "env.Log", "Warn": "env.Log", "Error": "env.Log", "Default": "env.Log", "SetDefault": "env.Log"},
	"time":                       {"AfterFunc": "env.Go, o un time.Timer"}, // ejecuta la función en otra goroutine
	"golang.org/x/sync/errgroup": {"*": "go con app.Safe"},
	"homeserver/platform/app":    {"Run": "Spec, que ejecuta hs"},
}

// breaks dice qué normas incumple un fichero.
func breaks(t *testing.T, path string, src []byte, isApp bool) (out []string) {
	t.Helper()
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, path, src, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	if f.Name.Name == "main" {
		return nil // una herramienta con «//go:build ignore»: no va en hs
	}
	imports := map[string]string{} // nombre en el fichero → paquete
	for _, i := range f.Imports {
		p, _ := strconv.Unquote(i.Path.Value)
		name := p[strings.LastIndex(p, "/")+1:]
		if i.Name != nil {
			name = i.Name.Name
		}
		imports[name] = p
	}
	// used es el paquete y el nombre de x.Nombre, si x es un paquete importado.
	used := func(n ast.Node) (pkg, name string) {
		if sel, ok := n.(*ast.SelectorExpr); ok {
			if x, ok := sel.X.(*ast.Ident); ok {
				return imports[x.Name], sel.Sel.Name
			}
		}
		return "", ""
	}
	bad := func(n ast.Node, text string) {
		out = append(out, fset.Position(n.Pos()).String()+": "+text)
	}

	// runs mira lo que se ejecuta al evaluar n: no entra en las funciones que solo se
	// definen, pero sí en las que se llaman ahí mismo.
	var runs func(n ast.Node)
	runs = func(n ast.Node) {
		ast.Inspect(n, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.FuncLit:
				return false
			case *ast.GoStmt:
				bad(n, "arranca una goroutine al inicializarse")
			case *ast.CallExpr:
				if lit, ok := n.Fun.(*ast.FuncLit); ok {
					runs(lit.Body)
				}
				if pkg, name := used(n.Fun); slices.Contains(notInInit[pkg], name) || slices.Contains(notInInit[pkg], "*") {
					bad(n, pkg+"."+name+" al inicializarse: con sync.OnceValue, o en Setup")
				}
			}
			return true
		})
	}
	for _, d := range f.Decls {
		switch d := d.(type) {
		case *ast.FuncDecl:
			if d.Recv == nil && d.Name.Name == "init" {
				bad(d, "func init(): se ejecuta en todos los procesos")
			}
		case *ast.GenDecl:
			if d.Tok == token.VAR {
				runs(d)
			}
		}
	}
	if isApp {
		ast.Inspect(f, func(n ast.Node) bool {
			if starts(n, used) {
				bad(n, "una goroutine en la que un pánico se lleva a todas las apps: env.Go, env.Once o, dentro, app.Safe")
			}
			pkg, name := used(n)
			instead, ok := notInApps[pkg][name]
			if !ok {
				instead, ok = notInApps[pkg]["*"]
			}
			if ok {
				bad(n, pkg+"."+name+" es de todo el proceso: usa "+instead)
			}
			return true
		})
	}
	return out
}

// starts dice si n arranca una goroutine sin red: ni app.Safe dentro, ni env.Go o
// env.Once, que ya la llevan. El Go de un sync.WaitGroup se conoce por tener un solo
// argumento. No ve las que arranque una biblioteca.
func starts(n ast.Node, used func(ast.Node) (pkg, name string)) bool {
	var fn ast.Expr
	switch n := n.(type) {
	case *ast.GoStmt:
		fn = n.Call.Fun
	case *ast.CallExpr:
		if sel, ok := n.Fun.(*ast.SelectorExpr); !ok || sel.Sel.Name != "Go" || len(n.Args) != 1 {
			return false
		}
		fn = n.Args[0]
	default:
		return false
	}
	safe := false
	if lit, ok := fn.(*ast.FuncLit); ok {
		for _, s := range lit.Body.List { // en la propia función, no en otra que defina
			ast.Inspect(s, func(n ast.Node) bool {
				if c, ok := n.(*ast.CallExpr); ok {
					if pkg, name := used(c.Fun); pkg == "homeserver/platform/app" && name == "Safe" {
						safe = true
					}
				}
				_, inner := n.(*ast.FuncLit)
				return !inner
			})
		}
	}
	return !safe
}

func TestBreaks(t *testing.T) {
	const head = "package x\n\nimport (\n\t\"context\"\n\th \"html/template\"\n\t\"os\"\n\t\"sync\"\n\t\"time\"\n\n\t\"homeserver/platform/app\"\n)\n\n"
	for code, want := range map[string]int{
		`var t = h.Must(h.New("").Parse(""))`:                                               1,
		`var t = sync.OnceValue(func() *h.Template { return h.Must(h.New("").Parse("")) })`: 0,
		`var l = func() any { l, _ := time.LoadLocation("x"); return l }()`:                 1,
		`var l = func() any { l, _ := time.LoadLocation("x"); return l }`:                   0,
		`var ( a = 1; b, _ = os.ReadFile("x") )`:                                            1,
		`var m = map[string]any{"a": h.Must(nil, nil)}`:                                     1,
		`var x = func() int { go f(); return 1 }()`:                                         2,
		`func init() {}`:     1,
		`func (s) init() {}`: 0,
		`func f() { os.ReadFile("x"); h.Must(nil, nil) }`:                                                 0,
		`func f() { os.Getenv("X") }`:                                                                     1,
		`func f() { go g(context.Background()) }`:                                                         2,
		`func f(ctx context.Context) { g(context.WithoutCancel(ctx)) }`:                                   0,
		`func f() { w.Get("/", h); g := c.Get }`:                                                          0,
		`func f() { conf := os.Getenv; app.Run(a); app.User(r); _ = conf }`:                               2,
		`func f() { go func() { defer wg.Done(); g() }() }`:                                               1,
		`func f() { go g() }`:                                                                             1,
		`func f() { go func() { x := func() { app.Safe(l, "g", g) }; g(x) }() }`:                          1,
		`func f() { go func() { defer wg.Done(); err = bad; app.Safe(l, "g", func() { err = g() }) }() }`: 0,
		`func f() { go func() { if !app.Safe(l, "g", g) { bad() } }() }`:                                  0,
		`func f() { wg.Go(func() { g() }) }`:                                                              1,
		`func f() { wg.Go(func() { app.Safe(l, "g", g) }) }`:                                              0,
		`func f() { env.Go("tareas", s.run); s.Go("x", func() { g() }) }`:                                 0,
		`func f() { time.AfterFunc(time.Second, g) }`:                                                     1,
	} {
		if got := breaks(t, "x.go", []byte(head+code), true); len(got) != want {
			t.Errorf("%s: %q, quiero %d", code, got, want)
		}
	}
	if got := breaks(t, "x.go", []byte(head+`func f() { os.Getenv("X") }`), false); len(got) != 0 {
		t.Errorf("un servicio no es una app: %q", got)
	}
}
