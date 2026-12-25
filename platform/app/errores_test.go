package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestCause(t *testing.T) {
	_, day := time.Parse("2006-01-02", "secreto")
	_, num := strconv.ParseInt("secreto", 10, 64)
	_, file := os.Open("secreto/no-hay")
	pg := &pgconn.PgError{Code: "23505", Message: "secreto", Detail: "Key (nombre)=(secreto)", TableName: "notas", ConstraintName: "notas_pkey"}
	var path *fs.PathError
	if !errors.As(file, &path) {
		t.Fatal(file)
	}
	for _, c := range []struct {
		err  error
		want string
	}{
		{errors.New("sin conexión"), "sin conexión"},
		{fmt.Errorf("guardar: %w", pg), "guardar: SQLSTATE 23505 notas notas_pkey"},
		{fmt.Errorf("leer: %w", num), "leer: strconv.ParseInt: invalid syntax"},
		{fmt.Errorf("leer: %w", day), "leer: fecha no válida"},
		{fmt.Errorf("abrir: %w", file), "abrir: open: " + path.Err.Error()},
		{fmt.Errorf("pedir: %w", &url.Error{Op: "Get", URL: "https://x.example/?q=secreto", Err: num}), "pedir: Get: strconv.ParseInt: invalid syntax"},
		{errors.Join(num, fmt.Errorf("y: %w", day)), "strconv.ParseInt: invalid syntax\ny: fecha no válida"},
	} {
		if got := Cause(c.err); got != c.want || strings.Contains(got, "secreto") {
			t.Errorf("%q, quiero %q", got, c.want)
		}
	}
}

// TestAddTool: a quien llama le llega lo que puede leer, y lo demás se queda en el
// registro, sin lo que se pedía.
func TestAddTool(t *testing.T) {
	logs := &logBuffer{}
	env := &Env{Name: "notas", Title: "Notas", MCP: mcp.NewServer(&mcp.Implementation{Name: "notas", Version: "test"}, nil), Log: slog.New(slog.NewTextHandler(logs, nil))}
	type in struct {
		Que string `json:"que"`
	}
	type out struct {
		De string `json:"de"`
	}
	_, num := strconv.Atoi("secreto")
	AddTool(env, &mcp.Tool{Name: "notas_leer"}, func(_ context.Context, who Identity, in in) (out, error) {
		return out{who.User}, map[string]error{
			"mal": fmt.Errorf("al leer: %w", Bad("Falta la fecha.")), "falta": ErrNotFound, "falla": fmt.Errorf("leer: %w", num),
		}[in.Que]
	})
	srv := httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return env.MCP }, &mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true}))
	defer srv.Close()
	call := func(user, what string) string {
		t.Helper()
		req, _ := http.NewRequest("POST", srv.URL, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"notas_leer","arguments":{"que":"`+what+`"}}}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		req.Header.Set("X-Auth-User", user)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return string(b)
	}
	for _, c := range []struct{ user, what, want string }{
		{"ana", "", `"de":"ana"`},
		{"", "", "este token no está asociado a ninguna persona"},
		{"token:reloj", "", "este token no está asociado a ninguna persona"},
		{"ana", "mal", "al leer: Falta la fecha."},
		{"ana", "falta", "no existe"},
		{"ana", "falla", "algo ha fallado en Notas; prueba otra vez"},
	} {
		if got := call(c.user, c.what); !strings.Contains(got, c.want) || strings.Contains(got, "secreto") {
			t.Errorf("%s, %q: %s", c.user, c.what, got)
		}
	}
	if s := logs.String(); strings.Count(s, "\n") != 1 || !strings.Contains(s, "notas mcp") || !strings.Contains(s, "tool=notas_leer") || strings.Contains(s, "secreto") {
		t.Errorf("registro: %s", s)
	}
}
