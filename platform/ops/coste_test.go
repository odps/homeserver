package ops_test

import (
	"context"
	"fmt"
	"net/http"
	"runtime"
	"slices"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"homeserver/platform/app"
	"homeserver/platform/apptest"
	"homeserver/platform/ops"
)

// TestCost dice lo que cuesta una llamada y lo que ocupa una operación:
//
//	go test ./platform/ops -run TestCost -v
func TestCost(t *testing.T) {
	if !testing.Verbose() {
		t.Skip("solo mide")
	}
	f := newFake(t)
	for range 50 {
		if _, err := f.create.Do(t.Context(), ana, createIn{noteFields{Title: "Una nota cualquiera", Cents: 5}}); err != nil {
			t.Fatal(err)
		}
	}
	f.exec(t, `INSERT INTO owners VALUES ('eva')`)
	sess, luis := apptest.Session(t, f.env.MCP, "ana"), apptest.Session(t, f.env.MCP, "luis")
	tag := f.post(t.Context(), "ana", "note.list", "", `{}`).Header().Get("ETag")
	since := into[changesReply](t, f.post(t.Context(), "ana", "changes", "", `{}`), 200).Next
	for _, c := range []struct {
		name string
		do   func()
	}{
		{"SELECT 1, para comparar", func() { f.env.DB.Exec(context.Background(), `SELECT 1`) }},
		{"INSERT suelto, sin motor", func() {
			f.env.DB.Exec(context.Background(), `INSERT INTO labels (owner, name) VALUES ('eva', gen_random_uuid()::text)`)
		}},
		{"leer 50 filas, API", func() { f.post(t.Context(), "ana", "note.list", "", `{}`) }},
		{"leer sin cambios (304)", func() { f.post(t.Context(), "ana", "note.list", "", `{}`, "If-None-Match", tag) }},
		{"changes sin nada nuevo", func() { f.post(t.Context(), "ana", "changes", "", `{"since":"`+since+`"}`) }},
		{"leer 50 filas, tool", func() { apptest.Call(t, sess, "fake_lista", nil, nil) }},
		{"escribir, web", func() {
			f.create.Do(t.Context(), app.Identity{User: "luis"}, createIn{noteFields{Title: "x", Cents: 1}})
		}},
		{"escribir, API con clave", func() { f.post(t.Context(), "luis", "note.create", newKey(), oneNote) }},
		{"escribir, tool", func() { apptest.Call(t, luis, "fake_apuntar", map[string]any{"title": "x", "amount_eur": 1}, nil) }},
	} {
		for range 20 {
			c.do()
		}
		all := make([]time.Duration, 300)
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		for i := range all {
			start := time.Now()
			c.do()
			all[i] = time.Since(start)
		}
		runtime.ReadMemStats(&after)
		slices.Sort(all)
		t.Logf("%-28s mediana %7v, p95 %7v, %4d KB reservados", c.name, all[150].Round(10*time.Microsecond), all[285].Round(10*time.Microsecond), (after.TotalAlloc-before.TotalAlloc)/uint64(len(all))/1024)
	}
	t.Logf("por operación: %d bytes sin tool, %d con tool", perOp(t, false), perOp(t, true))
}

// Una operación ocupa poco: con cientos, en un proceso de 192 MB, tiene que seguir dando igual.
func TestMemoryPerOp(t *testing.T) {
	if got := perOp(t, true); got > 64<<10 {
		t.Errorf("%d KB por operación", got/1024)
	}
}

func perOp(t *testing.T, tool bool) uint64 {
	t.Helper()
	const n = 200
	env := &app.Env{Name: "fake", Mux: http.NewServeMux(), MCP: mcp.NewServer(&mcp.Implementation{Name: "fake", Version: "test"}, nil)}
	r := ops.New(env, time.Now, nil)
	heap := func() uint64 {
		var m runtime.MemStats
		runtime.GC()
		runtime.GC()
		runtime.ReadMemStats(&m)
		return m.HeapAlloc
	}
	addIn[createIn](r, "") // los tipos, una vez
	before := heap()
	for i := range n {
		o := ops.Op[createIn, noteOut]{ID: fmt.Sprintf("a.b%d", i), Title: "T", Doc: "D", Handle: func(context.Context, *ops.Call, createIn) (noteOut, error) { return noteOut{}, nil }}
		if tool {
			o.Tool = fmt.Sprintf("fake_b%d", i)
		}
		ops.Add(r, o)
	}
	r.Mount()
	after := heap()
	runtime.KeepAlive(r)
	if after < before {
		return 0
	}
	return (after - before) / n
}
