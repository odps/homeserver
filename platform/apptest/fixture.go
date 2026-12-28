package apptest

import (
	"bytes"
	"encoding/json"
	"flag"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"testing"
)

var update = flag.Bool("update", false, "escribe los ficheros de api/fixtures con lo que contesta ahora la app")

// Fixture compara una respuesta de la API con api/fixtures/<app>/<op>.json, que leen también
// los tests de la app de Android: así los dos lados prueban lo mismo. Con -update, lo escribe.
// La respuesta tiene que salir siempre igual: reloj parado y datos de mentira.
func Fixture(t testing.TB, app, op string, body []byte) {
	t.Helper()
	var got bytes.Buffer
	if err := json.Indent(&got, bytes.TrimSpace(body), "", "  "); err != nil {
		t.Fatalf("%s/%s no contesta JSON: %.200q", app, op, body)
	}
	got.WriteByte('\n')
	root, _ := os.Getwd()
	for {
		if _, err := os.Stat(filepath.Join(root, "go.mod")); err == nil {
			break
		}
		if filepath.Dir(root) == root {
			t.Fatal("no se encuentra go.mod")
		}
		root = filepath.Dir(root)
	}
	name := filepath.Join(root, "api", "fixtures", app, op+".json")
	if *update {
		if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, got.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(name)
	if err != nil {
		t.Fatalf("falta el ejemplo: go test -run %s -update (%v)", t.Name(), err)
	}
	if want = bytes.ReplaceAll(want, []byte("\r\n"), []byte("\n")); !bytes.Equal(got.Bytes(), want) {
		t.Errorf("%s/%s ya no contesta lo de api/fixtures. Si es adrede, -update.\n%s", app, op, got.Bytes())
	}
}

// API llama a una operación como user, por la dirección de la app (Serve), con su
// Idempotency-Key. header son más cabeceras: nombre, valor…
func API(t testing.TB, base, user, op string, in any, header ...string) (code int, h http.Header, body string) {
	t.Helper()
	b, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest("POST", base+"/api/v1/"+op, bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	identify(req, user)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", newKey())
	for i := 0; i+1 < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	out, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, resp.Header, string(out)
}
