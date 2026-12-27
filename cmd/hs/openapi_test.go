package main

import (
	"bytes"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"homeserver/internal/gateway"
)

const openAPIDir = "../../api/openapi"

// Lo que hay en api/openapi es lo que sale del código, y la pasarela deja pasar justo a las
// apps que tienen API.
func TestOpenAPI(t *testing.T) {
	docs, err := describeAll()
	if err != nil {
		t.Fatal(err)
	}
	if len(docs) == 0 {
		t.Fatal("ninguna app tiene API: la prueba no comprueba nada")
	}
	names := slices.Sorted(maps.Keys(docs))
	if got := gateway.AppsConAPI(); !slices.Equal(got, names) {
		t.Errorf("la pasarela (conAPI) tiene %v, y con App.API hay %v", got, names)
	}
	files, _ := filepath.Glob(openAPIDir + "/*")
	for _, f := range files {
		if name := strings.TrimSuffix(filepath.Base(f), ".json"); docs[name] == nil {
			t.Errorf("sobra %s", filepath.Base(f))
		}
	}
	for _, name := range names {
		have, err := os.ReadFile(filepath.Join(openAPIDir, name+".json"))
		if err != nil || !bytes.Equal(have, docs[name]) {
			t.Errorf("api/openapi/%s.json no es lo que dice el código (%v): go run ./cmd/hs openapi -w api/openapi", name, err)
		}
		if lost, err := incompatible(docs[name], docs[name]); err != nil || len(lost) > 0 {
			t.Errorf("%s no es compatible consigo misma: %v %v", name, lost, err)
		}
	}
}

const apiBefore = `{
  "paths": {
    "/api/v1/x/item.update": {"post": {
      "requestBody": {"content": {"application/json": {"schema": {"type": "object", "required": ["id"], "properties": {
        "id": {"type": "string"}, "name": {"type": "string"}, "days": {"type": ["null", "integer"]}, "kind": {"type": "string", "enum": ["a", "b"]},
        "parts": {"type": "array", "items": {"type": "object", "required": ["n"], "properties": {"n": {"type": "integer"}, "m": {"type": "string"}}}}}}}}},
      "responses": {"200": {"content": {"application/json": {"schema": {"type": "object", "required": ["item"], "properties": {
        "item": {"$ref": "#/components/schemas/Item"}, "other": {"anyOf": [{"$ref": "#/components/schemas/Item"}, {"type": "null"}]}}}}}}}}},
    "/api/v1/x/item.list": {"post": {}}
  },
  "components": {"schemas": {
    "Item": {"type": "object", "required": ["id", "name"], "properties": {"id": {"type": "string"}, "name": {"type": "string"}, "note": {"type": "string"}}},
    "Error": {"type": "object", "properties": {"code": {"type": "string", "enum": ["conflict", "internal"]}}}}}
}`

func TestIncompatible(t *testing.T) {
	for _, c := range []struct{ name, old, new, want string }{
		{"nada", "", "", ""},
		{"una operación", `"/api/v1/x/item.list": {"post": {}}`, `"/api/v1/x/item.lista": {"post": {}}`, "item.list: ya no está"},
		{"un campo de entrada", `"name": {"type": "string"}, "days"`, `"days"`, "lo que se manda, name: ya no está"},
		{"cambia de tipo", `"id": {"type": "string"}, "name": {"type": "string"}, "days"`, `"id": {"type": "integer"}, "name": {"type": "string"}, "days"`, "id: era string y ahora es integer"},
		{"ya no admite null", `{"type": ["null", "integer"]}`, `{"type": "integer"}`, "days: era null o integer y ahora es integer"},
		{"admite null", `"name": {"type": "string"}, "days"`, `"name": {"type": ["null", "string"]}, "days"`, ""},
		{"pasa a obligatorio", `"required": ["id"], "properties": {`, `"required": ["id", "name"], "properties": {`, "name: ahora es obligatorio"},
		{"nuevo obligatorio", `"required": ["id"], "properties": {`, `"required": ["id", "z"], "properties": {"z": {"type": ["null", "string"]},`, "z: es nuevo y obligatorio"},
		{"nuevo en un update", `"required": ["id"], "properties": {`, `"required": ["id"], "properties": {"z": {"type": "string"},`, "z: es nuevo y no admite null"},
		{"nuevo en un update, con null", `"required": ["id"], "properties": {`, `"required": ["id"], "properties": {"z": {"type": ["null", "string"]},`, ""},
		{"nuevo dentro de una lista", `"m": {"type": "string"}`, `"m": {"type": "string"}, "z": {"type": "string"}`, "parts, cada uno, z: es nuevo"},
		{"dentro de una lista", `, "m": {"type": "string"}`, ``, "parts, cada uno, m: ya no está"},
		{"un valor de la lista", `["a", "b"]`, `["a"]`, "kind: falta algún valor"},
		{"un valor más", `["a", "b"]`, `["a", "b", "c"]`, ""},
		{"un código de error", `["conflict", "internal"]`, `["conflict"]`, "los errores, code: falta algún valor"},
		{"un campo de salida", `, "note": {"type": "string"}`, ``, "item, note: ya no está"},
		{"no viene siempre", `"required": ["id", "name"]`, `"required": ["id"]`, "item, name: ya no viene siempre"},
		{"la salida puede ser null", `"note": {"type": "string"}`, `"note": {"type": ["null", "string"]}`, "note: era string y ahora es null o string"},
		{"la salida deja de poder", `{"anyOf": [{"$ref": "#/components/schemas/Item"}, {"type": "null"}]}`, `{"$ref": "#/components/schemas/Item"}`, ""},
		{"la salida empieza a poder", `"item": {"$ref": "#/components/schemas/Item"}`, `"item": {"anyOf": [{"$ref": "#/components/schemas/Item"}, {"type": "null"}]}`, "item: era object y ahora es object o null"},
		{"salida nueva", `"note": {"type": "string"}`, `"note": {"type": "string"}, "z": {"type": "string"}`, ""},
	} {
		now := apiBefore
		if c.old != "" {
			if now = strings.Replace(apiBefore, c.old, c.new, 1); now == apiBefore || !json.Valid([]byte(now)) {
				t.Fatalf("%s: el cambio de la prueba no vale", c.name)
			}
		}
		lost, err := incompatible([]byte(apiBefore), []byte(now))
		if all := strings.Join(lost, "; "); err != nil || (c.want == "") != (all == "") || !strings.Contains(all, c.want) {
			t.Errorf("%s: %q %v, quiero %q", c.name, lost, err, c.want)
		}
	}
	if _, err := incompatible([]byte("{}"), []byte(apiBefore)); err == nil {
		t.Error("con uno que no dice nada, no se comprueba nada, y calla")
	}
}

func TestOpenAPICommand(t *testing.T) {
	for _, args := range []string{"hs openapi", "hs openapi -w a -contra b", "hs openapi -w a b", "hs openapi -x"} {
		if start, err := choose(strings.Fields(args)); err == nil || start != nil {
			t.Errorf("%s: lo acepta", args)
		}
	}
	run := func(args ...string) int {
		t.Helper()
		start, err := choose(append([]string{"hs", "openapi"}, args...))
		if err != nil {
			t.Fatal(err)
		}
		return start()
	}
	dir := filepath.Join(t.TempDir(), "api")
	if run("-contra", dir) != 1 {
		t.Error("una carpeta que no existe vale")
	}
	if run("-w", dir) != 0 || run("-contra", dir) != 0 {
		t.Fatal("lo recién escrito no vale")
	}
	files, _ := filepath.Glob(dir + "/*.json")
	b, _ := os.ReadFile(files[0])
	os.WriteFile(files[0], bytes.Replace(b, []byte(`"/api/v1/`), []byte(`"/api/v1/x`), 1), 0o644)
	if run("-contra", dir) != 1 {
		t.Error("una operación perdida vale")
	}
	os.WriteFile(files[0], b, 0o644)
	os.WriteFile(filepath.Join(dir, "otra.json"), b, 0o644)
	if run("-contra", dir) != 1 {
		t.Error("una app perdida vale")
	}
}
