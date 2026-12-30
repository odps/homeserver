package apptest

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"homeserver/platform/app"
	"homeserver/platform/dbtest"
)

// spy apunta los fallos en vez de hacer fallar el test: así se comprueba que las
// comprobaciones comprueban.
type spy struct {
	testing.TB
	fails []string
}

func (s *spy) Helper()                      {}
func (s *spy) Errorf(f string, args ...any) { s.fails = append(s.fails, fmt.Sprintf(f, args...)) }

func (s *spy) want(t *testing.T, name string, parts ...string) {
	t.Helper()
	ok := len(s.fails) == len(parts)
	for i := range min(len(parts), len(s.fails)) {
		ok = ok && strings.Contains(s.fails[i], parts[i])
	}
	if !ok {
		t.Errorf("%s: fallos %q, quiero %q", name, s.fails, parts)
	}
}

func TestClock(t *testing.T) {
	c := NewClock(Day("2026-11-09"))
	c.Add(36 * time.Hour)
	if got := c.Now().Format(time.RFC3339); got != "2026-11-10T12:00:00Z" {
		t.Errorf("tras adelantarlo: %s", got)
	}
	if c.Set(Day("2026-01-01")); !c.Now().Equal(Day("2026-01-01")) {
		t.Errorf("tras ponerlo: %v", c.Now())
	}
}

func TestNoPlain(t *testing.T) {
	_, pool := dbtest.Schema(t)
	ctx := context.Background()
	if _, err := pool.Exec(ctx, "CREATE TABLE t (id bigint, note text, sealed bytea); CREATE TABLE empty (n int)"); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, "INSERT INTO t VALUES (9100177, 'Cita en Dentista', $1), (42, 'cafe', $2)",
		[]byte{0xca, 0xfe, 0xba, 0xbe, 'P', 'e', 'z', 1}, []byte(`{"calle":"Mayor 5"}`)); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		text  string
		found bool
	}{
		{"Dentista", true}, {"dentista", true}, {"DENTISTA", true},
		{"Mayor", true},     // sin cifrar en un bytea
		{"cafe", true},      // solo cifras hexadecimales, en un texto
		{"babe", false},     // solo en el hexadecimal de un bytea: azar
		{"1001", false},     // dentro de otro número: azar
		{"9100177", true},   // entero
		{"Pez", false},      // corto: en un bytea no se puede saber
		{"Hospital", false}, // no está
	} {
		s := &spy{TB: t}
		NoPlain(s, pool, "t", c.text)
		if c.found {
			s.want(t, c.text, "guarda «"+c.text+"» en claro")
		} else {
			s.want(t, c.text)
		}
	}
	s := &spy{TB: t}
	NoPlain(s, pool, "empty", "x")
	NoPlain(s, pool, "tt", "x")
	s.want(t, "sin nada que mirar", "vacía", "tt")
}

type args struct {
	Text  string `json:"texto"`
	Day   string `json:"dia"`
	Count int    `json:"cuantos"`
	Sure  bool   `json:"seguro"`
	Extra string `json:"otro,omitempty"`
}

// tiny es una app mínima. leak dice qué hace mal.
func tiny(pool *pgxpool.Pool, logs *Log, leak string) (page string, server *mcp.Server, done func()) {
	log := logs.Logger()
	server = mcp.NewServer(&mcp.Implementation{Name: "mini", Version: "test"}, nil)
	mcp.AddTool(server, &mcp.Tool{Name: "mini_guardar"}, func(ctx context.Context, r *mcp.CallToolRequest, a args) (*mcp.CallToolResult, map[string]string, error) {
		user := app.UserFrom(r.Extra.Header).User
		if user == "" {
			return nil, nil, errors.New("sin cuenta")
		}
		if a.Day != "2026-10-01" || a.Count != 1 || !a.Sure || a.Extra != "" {
			return nil, nil, errors.New("argumentos")
		}
		if _, err := pool.Exec(ctx, "SELECT * FROM t"); err != nil {
			switch leak {
			case "tool":
				return nil, nil, err
			case "log":
				log.Warn("mini mcp", "err", err, "texto", a.Text)
			case "sin log":
			default:
				log.Warn("mini mcp", "err", err)
			}
			return nil, nil, errors.New("algo ha fallado en mini")
		}
		return nil, map[string]string{"texto": a.Text, "de": user}, nil
	})
	notices := `["aviso"]`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/avisos" {
			if r.Method != "POST" && leak != "avisos" {
				http.Error(w, "", http.StatusMethodNotAllowed)
				return
			}
			io.WriteString(w, notices)
			notices = "[]"
			return
		}
		if _, err := pool.Exec(r.Context(), "SELECT * FROM t"); err != nil {
			msg := "algo ha fallado"
			if leak == "web" {
				msg = err.Error()
			}
			http.Error(w, msg, http.StatusInternalServerError)
		}
	}))
	return srv.URL, server, srv.Close
}

func TestBrokenDatabase(t *testing.T) {
	for leak, want := range map[string][]string{"": nil, "web": {"la web cuenta"}, "tool": {"mini_guardar cuenta", "ninguna tool", "no queda en el log"},
		"log": {"canario-privado"}, "sin log": {"no queda en el log"}} {
		_, pool := dbtest.Schema(t)
		if _, err := pool.Exec(t.Context(), "CREATE TABLE t (n int)"); err != nil {
			t.Fatal(err)
		}
		logs, s := &Log{}, &spy{TB: t}
		page, server, done := tiny(pool, logs, leak)
		BrokenDatabase(s, pool, page, server, logs)
		done()
		s.want(t, "con fuga en «"+leak+"»", want...)
	}
}

func TestNoticesOnce(t *testing.T) {
	_, pool := dbtest.Schema(t)
	for leak, want := range map[string][]string{"": nil, "avisos": {"GET", "HEAD", "ha gastado"}} {
		page, _, done := tiny(pool, &Log{}, leak)
		s := &spy{TB: t}
		NoticesOnce(s, page, "ana", "aviso")
		done()
		s.want(t, "con fuga en «"+leak+"»", want...)
	}
}

func TestCall(t *testing.T) {
	_, pool := dbtest.Schema(t)
	if _, err := pool.Exec(t.Context(), "CREATE TABLE t (n int)"); err != nil {
		t.Fatal(err)
	}
	_, server, done := tiny(pool, &Log{}, "")
	defer done()
	in := map[string]any{"texto": "hola", "dia": "2026-10-01", "cuantos": 1, "seguro": true}
	var out map[string]string
	if msg := Call(t, Session(t, server, "ana"), "mini_guardar", in, &out); msg != "" || out["texto"] != "hola" || out["de"] != "ana" {
		t.Errorf("como ana: %q %v", msg, out)
	}
	if msg := Call(t, Session(t, server, ""), "mini_guardar", in, nil); msg != "error: sin cuenta" {
		t.Errorf("sin cuenta: %q", msg)
	}
}

func TestDo(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		who := app.User(r)
		w.Header().Set("Location", "/otra")
		w.WriteHeader(http.StatusSeeOther)
		fmt.Fprintf(w, "%s %s|%s|%s|%s", r.Method, who.User, who.Name, r.PostFormValue("nota"), r.Header.Get("X-Otra"))
	}))
	defer srv.Close()
	code, h, body := Do(t, "POST", srv.URL, "peña", url.Values{"nota": {"a&b"}}, "X-Otra", "sí")
	if code != http.StatusSeeOther || h.Get("Location") != "/otra" || body != "POST peña|peña|a&b|sí" {
		t.Errorf("%d %q %q", code, h.Get("Location"), body)
	}
	if _, _, body := Do(t, "GET", srv.URL, "", nil); body != "GET |||" {
		t.Errorf("sin cuenta: %q", body)
	}
}

// La hora no cuenta como algo que haya registrado la app.
func TestLogWithoutTime(t *testing.T) {
	logs := &Log{}
	h := logs.Logger().Handler()
	if err := h.Handle(t.Context(), slog.NewRecord(time.Date(2026, 12, 30, 15, 50, 45, 671e6, time.UTC), slog.LevelInfo, "hola", 0)); err != nil {
		t.Fatal(err)
	}
	if s := logs.String(); !strings.Contains(s, "hola") || strings.Contains(s, "45.67") {
		t.Error(s)
	}
}
