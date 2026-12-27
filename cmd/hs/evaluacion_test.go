package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"homeserver/platform/app"
	"homeserver/platform/dbtest"
	"homeserver/platform/proxykey"
)

// La evaluación de Talia (apps/asistente/evalua_test.go) usa apps falsas con las
// herramientas de las de verdad. Salen de aquí, que es donde están todas las apps.

// anotarHerramientas, con valor, las escribe en vez de compararlas. No es una opción de línea de
// órdenes: en este paquete no se registra nada para todo el proceso (TestInitIsCheap).
const anotarHerramientas = "ANOTAR_HERRAMIENTAS"

const herramientasFile = "../../apps/asistente/testdata/evaluacion/herramientas.json"

var errSoloHerramientas = errors.New("ya se sabe qué herramientas tiene")

// toolsOf monta la app, le pregunta sus herramientas y la para sin que llegue a atender.
func toolsOf(t *testing.T, dsn, keyFile, name string) []*mcp.Tool {
	t.Helper()
	a := apps[name]()
	setup := a.Setup
	var tools []*mcp.Tool
	a.Setup = func(env *app.Env) error {
		if err := setup(env); err != nil {
			return err
		}
		here, there := mcp.NewInMemoryTransports()
		srv, err := env.MCP.Connect(t.Context(), there, nil)
		if err != nil {
			return err
		}
		defer srv.Close()
		c, err := mcp.NewClient(&mcp.Implementation{Name: "prueba", Version: "test"}, nil).Connect(t.Context(), here, nil)
		if err != nil {
			return err
		}
		defer c.Close()
		res, err := c.ListTools(t.Context(), nil)
		if err != nil {
			return errSoloHerramientas // no tiene
		}
		tools = res.Tools
		return errSoloHerramientas
	}
	conf := map[string]string{"DATABASE_URL": dsn, "ADDR": "127.0.0.1:0", "DATA_DIR": filepath.Join(t.TempDir(), name), proxykey.EnvFile: keyFile}
	if err := app.Serve(context.Background(), a, func(k string) string { return conf[k] }, slog.New(slog.DiscardHandler)); !errors.Is(err, errSoloHerramientas) {
		t.Fatalf("%s: %v", name, err)
	}
	return tools
}

func cond(ok bool, a, b string) string {
	if ok {
		return a
	}
	return b
}

func TestEvaluationTools(t *testing.T) {
	var names []string
	for name := range apps {
		if name != "asistente" && name != "hola" {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	dsn := dbtest.Database(t, names...)
	keyFile, _ := writeProxyKey(t)
	all := map[string][]*mcp.Tool{}
	for _, name := range names {
		if tools := toolsOf(t, dsn, keyFile, name); len(tools) > 0 {
			slices.SortFunc(tools, func(a, b *mcp.Tool) int { return strings.Compare(a.Name, b.Name) })
			all[name] = tools
		}
	}
	// Una por línea: en un cambio se ve cuál es.
	var out bytes.Buffer
	for i, name := range slices.Sorted(maps.Keys(all)) {
		fmt.Fprintf(&out, "%s%q: [", cond(i == 0, "{", ",\n"), name)
		for j, tool := range all[name] {
			b, err := json.Marshal(tool)
			if err != nil {
				t.Fatal(err)
			}
			fmt.Fprintf(&out, "%s%s", cond(j == 0, "\n", ",\n"), b)
		}
		out.WriteString("\n]")
	}
	out.WriteString("}\n")
	b := out.Bytes()
	if os.Getenv(anotarHerramientas) != "" {
		if err := os.WriteFile(herramientasFile, b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	have, _ := os.ReadFile(herramientasFile)
	if !bytes.Equal(bytes.ReplaceAll(have, []byte("\r\n"), []byte("\n")), b) {
		t.Error("las herramientas de las apps han cambiado: ANOTAR_HERRAMIENTAS=1 go test ./cmd/hs -run TestEvaluationTools, y mira si algún escenario usa las de antes")
	}
}
