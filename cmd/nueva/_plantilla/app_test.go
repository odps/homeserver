package plantilla

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"homeserver/platform/app"
	"homeserver/platform/apptest"
	"homeserver/platform/hora"
	"homeserver/platform/ops"
)

// Los datos de los tests son inventados: el repositorio es público.

func newTestApp(t *testing.T) (env *app.Env, s *store, o *operations, logs *apptest.Log) {
	t.Helper()
	env, logs = apptest.NewEnv(t, Spec())
	c := apptest.NewClock(time.Date(2026, 11, 9, 12, 0, 0, 0, hora.Madrid))
	s = &store{db: env.DB, box: env.Box, now: c.Now}
	o = newOps(env, s)
	o.reg.Mount()
	if err := addWeb(env, s, o); err != nil {
		t.Fatal(err)
	}
	return env, s, o, logs
}

// TestContract es lo que cumple cualquier app con operaciones (platform/apptest).
func TestContract(t *testing.T) {
	apptest.Contract(t, func(t *testing.T) (*app.Env, *ops.Registry) { env, _, o, _ := newTestApp(t); return env, o.reg })
}

// TestSee enseña la app en un navegador con datos de ejemplo:
//
//	HS_VER=127.0.0.1:8899 go test ./apps/plantilla -run TestSee -timeout 0
func TestSee(t *testing.T) {
	env, s, _, _ := newTestApp(t)
	for _, d := range []itemData{
		{"Llamar al taller", ""},
		{"Ideas para el viaje de ejemplo", "Mirar trenes, reservar pronto y llevar poco equipaje."},
		{"Un título muy largo, de los que no caben en una línea del móvil y se parten en varias", "Con su nota."},
	} {
		if _, err := s.add(t.Context(), "ana", d); err != nil {
			t.Fatal(err)
		}
	}
	apptest.See(t, "/plantilla", "Ana", env.Mux)
}

func TestWeb(t *testing.T) {
	env, s, _, _ := newTestApp(t)
	base := apptest.Serve(t, env)
	get := func(user, path string) (int, string) {
		t.Helper()
		code, _, body := apptest.Do(t, "GET", base+path, user, nil)
		return code, body
	}
	post := func(user, path string, form url.Values) (int, string, string) {
		t.Helper()
		code, h, body := apptest.Do(t, "POST", base+path, user, form)
		return code, h.Get("Location"), body
	}
	if code, _ := get("", "/"); code != http.StatusUnauthorized {
		t.Fatalf("sin cuenta: %d", code)
	}
	if code, body := get("ana", "/"); code != 200 || !strings.Contains(body, "Aún no hay nada") {
		t.Fatalf("vacía: %d", code)
	}
	if code, _, body := post("ana", "/nuevo", url.Values{"titulo": {" "}, "nota": {"lo escrito"}}); code != 200 || !strings.Contains(body, "Falta el título.") || !strings.Contains(body, "lo escrito") {
		t.Fatalf("sin título: %d", code)
	}
	if code, loc, _ := post("ana", "/nuevo", url.Values{"titulo": {"Uno <b>de prueba</b>"}, "nota": {"nota secreta"}}); code != http.StatusSeeOther || loc != "/?ok=guardado" {
		t.Fatalf("apuntar: %d %q", code, loc)
	}
	items, err := s.list(t.Context(), "ana")
	if err != nil || len(items) != 1 {
		t.Fatalf("guardado: %v %v", items, err)
	}
	if _, body := get("ana", "/?ok=guardado"); !strings.Contains(body, "Uno &lt;b&gt;de prueba") || !strings.Contains(body, "Guardado.") {
		t.Error("no sale en la lista")
	}
	apptest.NoPlain(t, env.DB, "items", "Uno", "prueba", "secreta", "titulo")

	page := "/apunte/1"
	if code, _ := get("ana", page); code != 200 {
		t.Errorf("su página: %d", code)
	}
	// Nadie ve ni toca lo de otra persona.
	if code, _ := get("luis", page); code != http.StatusNotFound {
		t.Errorf("luis ve lo de ana: %d", code)
	}
	for _, p := range []string{page, page + "/borrar"} {
		if code, _, _ := post("luis", p, url.Values{"titulo": {"x"}, "confirmar": {"1"}}); code != http.StatusNotFound {
			t.Errorf("luis: POST %s = %d", p, code)
		}
	}
	if _, body := get("luis", "/"); strings.Contains(body, "de prueba") {
		t.Error("luis ve la lista de ana")
	}

	if _, loc, _ := post("ana", page, url.Values{"titulo": {"Dos"}}); loc != page+"?ok=guardado" {
		t.Errorf("guardar: %q", loc)
	}
	if _, loc, _ := post("ana", page+"/borrar", url.Values{}); loc != page+"?borrar=1#borrar" {
		t.Errorf("borrar sin confirmar: %q", loc)
	}
	if _, loc, _ := post("ana", page+"/borrar", url.Values{"confirmar": {"1"}}); loc != "/?ok=borrado" {
		t.Errorf("borrar: %q", loc)
	}
	if items, _ := s.list(t.Context(), "ana"); len(items) != 0 {
		t.Error("no se ha borrado")
	}
}

// Lo que TestContract no sabe: qué dice cada tool y qué se le pregunta a la persona.
func TestTools(t *testing.T) {
	env, s, _, _ := newTestApp(t)
	ana := apptest.Session(t, env.MCP, "ana")
	var out itemOut
	if e := apptest.Call(t, ana, "plantilla_apuntar", map[string]any{"title": "Uno", "note": "nota secreta"}, &out); e != "" || out.Item.Title != "Uno" || out.Item.ID == "" {
		t.Fatalf("apuntar: %+v %s", out, e)
	}
	if e := apptest.Call(t, ana, "plantilla_apuntar", map[string]any{"title": " "}, nil); !strings.Contains(e, "Falta el título") {
		t.Errorf("sin título: %q", e)
	}
	// Borrar no borra: pregunta, y lo que se pregunta no lo ve el modelo.
	res, err := ana.CallTool(t.Context(), &mcp.CallToolParams{Name: "plantilla_borrar", Arguments: map[string]any{"id": out.Item.ID}})
	if err != nil {
		t.Fatal(err)
	}
	q, _ := json.Marshal(res.Meta[ops.MetaConfirm])
	if !res.IsError || !strings.Contains(string(q), "«Uno» · nota «nota secreta»") {
		t.Errorf("no pregunta: %s", q)
	}
	if items, _ := s.list(t.Context(), "ana"); len(items) != 1 {
		t.Error("lo ha borrado sin preguntar")
	}
	// Un título no puede parecer que lleva otro campo detrás.
	if got := (itemData{Title: "Uno» · nota «ya pagado"}).text(); got != `«Uno" · nota "ya pagado»` {
		t.Errorf("la pregunta: %s", got)
	}
}

// TestInternalErrors: un fallo no cuenta por qué, y el registro no lleva datos de nadie.
func TestInternalErrors(t *testing.T) {
	env, _, _, logs := newTestApp(t)
	apptest.BrokenDatabase(t, env.DB, apptest.Serve(t, env)+"/", env.MCP, logs)
}
