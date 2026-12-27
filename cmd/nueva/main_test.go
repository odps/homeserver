package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const root = "../.."

// TestNewApp hace una app en una copia del código, y la compila y la prueba allí, con las
// normas de cmd/hs y la comprobación de su clave.
func TestNewApp(t *testing.T) {
	if testing.Short() {
		t.Skip("compila todas las apps")
	}
	dir := copyModule(t)
	const name = "recetas_de_casa" // más largo que el de la plantilla
	port, err := create(dir, name, "Recetas de casa", "#2b5c86,#8db8f2")
	if err != nil {
		t.Fatal(err)
	}
	if port < 8102 {
		t.Errorf("puerto %d", port)
	}
	run := func(want string, args ...string) {
		t.Helper()
		cmd := exec.Command(args[0], args[1:]...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if err != nil || !strings.Contains(string(out), want) {
			t.Fatalf("%s: %v\n%s", strings.Join(args, " "), err, out)
		}
	}
	if out, err := exec.Command("gofmt", "-l", dir).CombinedOutput(); err != nil || len(out) != 0 {
		t.Errorf("sin gofmt: %s %v", out, err)
	}
	run("", "go", "vet", "./apps/"+name, "./cmd/hs", "./platform/app")
	run("", "go", "run", "./cmd/hs", "openapi", "-w", "api/openapi")
	// La evaluación del asistente lleva la lista de herramientas de todas las apps.
	t.Setenv("ANOTAR_HERRAMIENTAS", "1")
	run("ok", "go", "test", "-run", "TestEvaluationTools", "./cmd/hs")
	t.Setenv("ANOTAR_HERRAMIENTAS", "") // vacía, no se anota
	run("ok", "go", "test", "./apps/"+name, "./cmd/hs")
	run("ok", "go", "test", "-run", "TestInternalCalls", "./platform/app")
	if os.Getenv("TEST_DATABASE_URL") != "" { // sin base de datos no prueban nada
		run("--- PASS: TestContract", "go", "test", "-v", "-run", "TestContract", "./apps/"+name)
		run("--- PASS: TestWeb", "go", "test", "-v", "-run", "TestWeb", "./apps/"+name)
		run("--- PASS: TestAppsWithPreviousSchema/"+name, "go", "test", "-v", "-run", "TestAppsWithPreviousSchema/^"+name+"$", "./platform/app")
	}

	filepath.WalkDir(filepath.Join(dir, "apps", name), func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, _ := os.ReadFile(p)
		for _, word := range []string{templateName, templateTitle, templateAccent[:7], templateAccent[8:]} {
			if strings.Contains(string(b), word) || strings.Contains(d.Name(), word) {
				t.Errorf("en %s queda «%s»", d.Name(), word)
			}
		}
		return nil
	})
	if _, err := create(dir, name, "Otra", templateAccent); err == nil {
		t.Error("la hace dos veces")
	}
}

// copyModule copia lo que hace falta para compilar.
func copyModule(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for _, d := range []string{"api", "apps", "cmd", "internal", "platform", "deploy"} {
		if err := os.CopyFS(filepath.Join(dir, d), os.DirFS(filepath.Join(root, d))); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range []string{"go.mod", "go.sum"} {
		b, err := os.ReadFile(filepath.Join(root, f))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, f), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// Lo que no vale se dice antes de escribir nada.
func TestRejects(t *testing.T) {
	for _, c := range [][3]string{
		{"Recetas", "Recetas", templateAccent}, {"../x", "X", templateAccent}, {"func", "X", templateAccent}, {"gateway", "X", templateAccent}, {"api", "X", templateAccent}, {"administracion", "X", templateAccent},
		{"pg_x", "X", templateAccent}, {"gastos", "Gastos", templateAccent}, {"recetas", `X"`, templateAccent}, {"recetas", "<b>", templateAccent},
		{"recetas", "X", "azul"},
	} {
		if _, err := create(root, c[0], c[1], c[2]); err == nil {
			t.Errorf("%q: lo acepta", c)
			os.RemoveAll(filepath.Join(root, "apps", c[0]))
		}
	}
}

func TestLists(t *testing.T) {
	const hs = "package main\n\nimport (\n\t\"homeserver/apps/beta\"\n\t\"homeserver/platform/app\"\n)\n\nvar apps = map[string]func() app.App{\n\t\"beta\": beta.Spec,\n}\n"
	for name, want := range map[string]string{
		"alfa": "\t\"alfa\": alfa.Spec,\n\t\"beta\": beta.Spec,\n}",
		"zeta": "\t\"beta\": beta.Spec,\n\t\"zeta\": zeta.Spec,\n}",
	} {
		if got, err := addToHs(hs, name); err != nil || !strings.Contains(got, want) {
			t.Errorf("%s: %v\n%s", name, err, got)
		}
	}
	const one = "{\n  \"apps\": [\n    { \"name\": \"beta\", \"port\": 8101, \"title\": \"Beta\" }"
	for _, rest := range []string{"\n  ]\n}\n", ",\n    {\n      \"name\": \"grande\", \"port\": 8105\n    }\n  ]\n}\n"} {
		got, port, err := addToDeploy(one+rest, "alfa", "Alfa")
		if want := map[bool]int{true: 8106, false: 8102}[strings.Contains(rest, "8105")]; err != nil || port != want || !strings.Contains(got, `"title": "Beta" },`+"\n    { \"name\": \"alfa\"") {
			t.Errorf("puerto %d, quiero %d; %v\n%s", port, want, err, got)
		}
	}
	// En la unidad, detrás: la primera es la que da su servicio a todas.
	unidad := func(u string) string { return one + "\n  ],\n  \"units\": [\n    " + u + "\n  ]\n}\n" }
	got, _, err := addToDeploy(unidad("{\n      \"name\": \"suite\", \"memory_mb\": 192,\n      \"apps\": [\"zeta\", \"beta\"]\n    }"), "alfa", "Alfa")
	if err != nil || !strings.Contains(got, `"apps": ["zeta", "beta", "alfa"]`) {
		t.Errorf("%v\n%s", err, got)
	}
	if _, _, err := addToDeploy(unidad(`{ "name": "otra", "apps": ["beta"] }`), "alfa", "Alfa"); err == nil {
		t.Error("la deja fuera de la unidad sin decirlo")
	}
	// Y con el de verdad.
	b, err := os.ReadFile(filepath.Join(root, "deploy", "apps.json"))
	if err != nil {
		t.Fatal(err)
	}
	if got, _, err := addToDeploy(string(b), "alfa", "Alfa"); err != nil || strings.Count(got, `, "alfa"]`) != 1 {
		t.Errorf("%v\n%s", err, got)
	}
}
