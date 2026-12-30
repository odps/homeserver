package app

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"homeserver/platform/identidad"
	"homeserver/platform/proxykey"
	"homeserver/platform/seal"
)

// Lo de cada app lo mira TestExports, en cmd/hs. Aquí, quién puede pedirlo y qué pasa cuando
// algo va mal.
func TestExportDoor(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("sin TEST_DATABASE_URL")
	}
	schema := fmt.Sprintf("test_exportar_%d", time.Now().UnixNano())
	db, err := Connect(t.Context(), dsn, schema)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	box, _ := seal.Load("")
	defer db.Exec(context.Background(), "DROP SCHEMA "+schema+" CASCADE")
	if _, err := db.Exec(t.Context(), `CREATE SCHEMA `+schema+`; CREATE TABLE notas (id bigint, owner text, sealed bytea)`); err != nil {
		t.Fatal(err)
	}
	pon := func(id int, sealed []byte) {
		t.Helper()
		if _, err := db.Exec(t.Context(), `INSERT INTO notas VALUES ($1, 'ana', $2)`, id, sealed); err != nil {
			t.Fatal(err)
		}
	}
	pon(1, box.SealString("notas/notas", "Pan & leche"))
	pon(2, []byte("esto no lo ha cifrado nadie, y es bastante largo"))
	pon(3, nil)

	var logs bytes.Buffer
	log := slog.New(slog.NewTextHandler(&logs, nil))
	a := App{Name: "notas", Title: "Notas", Keys: &Keys{}, Exports: []Export{
		{Name: "notas", Table: "notas", Columns: "id", Sealed: "sealed", Text: true},
		{Name: "sin_json", Table: "notas", Columns: "id", Sealed: "sealed", Where: "t.owner = $1 AND t.id = 1"}, // abierto no es JSON
	}}
	g := newFakeGateway(t)
	env := &Env{Name: "notas", DB: db, Mux: http.NewServeMux(), MCP: mcp.NewServer(&mcp.Implementation{Name: "notas"}, nil), Log: log, Box: box, tasks: newTasks(log)}
	env.Mux.HandleFunc("POST "+ExportPath, env.export(a))
	srv := httptest.NewServer(env.handler(testDoor(proxyRequired, testKey, g.url)))
	defer srv.Close()
	pide := func(q identidad.Quien, kv ...string) (*http.Response, string, error) {
		t.Helper()
		req, _ := http.NewRequest("POST", srv.URL+ExportPath, nil)
		req.Header = headers(append(kv, identidad.Header, g.sign(q, time.Now()), proxykey.Header, testKey)...)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return nil, "", err
		}
		defer resp.Body.Close()
		b, err := io.ReadAll(resp.Body)
		return resp, string(b), err
	}
	buena := ana
	buena.Via = ExportVia

	resp, body, err := pide(buena)
	if err != nil || resp.StatusCode != 200 || resp.Trailer.Get(ExportRows) != "4" || resp.Trailer.Get(ExportUnreadable) != "2" {
		t.Fatal(resp, body, err)
	}
	var out struct {
		Datos struct {
			Notas []struct {
				ID       int
				Datos    *string
				Ilegible bool
			}
			SinJSON []struct{ Ilegible bool } `json:"sin_json"`
		}
		Ilegibles int
	}
	if err := json.Unmarshal([]byte(body), &out); err != nil || out.Ilegibles != 2 || len(out.Datos.Notas) != 3 || len(out.Datos.SinJSON) != 1 || !out.Datos.SinJSON[0].Ilegible {
		t.Fatal(body, err)
	}
	if n := out.Datos.Notas; *n[0].Datos != "Pan & leche" || n[1].Datos != nil || !n[1].Ilegible || n[2].Datos != nil || n[2].Ilegible {
		t.Error(body)
	}

	// Con la sesión de siempre, con un token, por el proxy o sin firma, no hay nada en esa ruta.
	servicio, token := buena, ana
	servicio.Role, token.Via = "servicio", "token"
	for name, c := range map[string]struct {
		q  identidad.Quien
		kv []string
	}{
		"una página": {q: ana}, "un token": {q: token}, "un servicio": {q: servicio},
		"por el proxy": {q: buena, kv: []string{"X-Forwarded-Prefix", "/notas"}},
	} {
		if resp, body, err := pide(c.q, c.kv...); err != nil || resp.StatusCode != 404 || strings.Contains(body, "Pan") {
			t.Errorf("%s: %v %s %v", name, resp, body, err)
		}
	}
	req, _ := http.NewRequest("POST", srv.URL+ExportPath, nil)
	req.Header = headers(proxykey.Header, testKey, "X-Auth-User", "ana", "X-Auth-Via", ExportVia)
	if resp, err := http.DefaultClient.Do(req); err != nil || resp.StatusCode != 404 {
		t.Error("con la clave compartida y diciéndolo en una cabecera:", resp, err)
	}

	env.ExportsTo = func(user string) bool { return user != "ana" }
	if resp, _, err := pide(buena); err != nil || resp.StatusCode != 403 {
		t.Error("a quien la app dice que no:", resp, err)
	}
	env.ExportsTo = nil

	// Si la base falla no parece entera.
	db.Exec(t.Context(), `ALTER TABLE notas RENAME COLUMN sealed TO otra`)
	if resp, body, err := pide(buena); err == nil {
		t.Error("con la base rota:", resp, body)
	}
	srv.Close() // espera a que acaben de responder: hasta entonces siguen escribiendo en el registro
	if s := logs.String(); strings.Contains(s, "Pan") || strings.Contains(s, "ana") || !strings.Contains(s, "no se pueden descifrar") || !strings.Contains(s, "exportar los datos") {
		t.Error(s)
	}
}
