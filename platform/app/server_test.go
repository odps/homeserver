package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// logBuffer guarda el log para leerlo mientras el servidor sigue escribiendo:
// lo que se registra tras cortar una respuesta llega cuando el cliente ya sigue.
type logBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *logBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *logBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// waitFor espera a que el log contenga text.
func (b *logBuffer) waitFor(t *testing.T, text string) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); !strings.Contains(b.String(), text); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("no se registra %q: %s", text, b.String())
		}
	}
}

// serve arranca el servidor común con los mismos envoltorios que run.
func serve(t *testing.T, log *slog.Logger, mux *http.ServeMux) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := newServer(testDoor(proxyRequired, testKey, closedURL()).guard(recoverPanics(log, mux, nil)), slog.New(slog.DiscardHandler))
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	return "http://" + ln.Addr().String()
}

func TestServerLimits(t *testing.T) {
	srv := newServer(http.NotFoundHandler(), slog.New(slog.DiscardHandler))
	if srv.ReadHeaderTimeout <= 0 || srv.MaxHeaderBytes <= 0 {
		t.Fatalf("sin límites: %v %v", srv.ReadHeaderTimeout, srv.MaxHeaderBytes)
	}
	// La pasarela reenvía con http.DefaultTransport.
	if keep := http.DefaultTransport.(*http.Transport).IdleConnTimeout; srv.IdleTimeout <= keep {
		t.Fatalf("IdleTimeout %v no supera lo que guarda las conexiones la pasarela (%v)", srv.IdleTimeout, keep)
	}

	url := serve(t, slog.New(slog.DiscardHandler), http.NewServeMux())
	for size, want := range map[int]int{33 << 10: http.StatusNotFound, 200 << 10: http.StatusRequestHeaderFieldsTooLarge} {
		req, _ := http.NewRequest("GET", url, nil)
		req.Header.Set("X-Largo", strings.Repeat("a", size))
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("%d bytes: %v", size, err)
		}
		resp.Body.Close()
		if resp.StatusCode != want {
			t.Errorf("%d bytes de cabeceras: %d, quiero %d", size, resp.StatusCode, want)
		}
	}
}

func TestRecover(t *testing.T) {
	var buf logBuffer
	log := slog.New(slog.NewTextHandler(&buf, nil))
	mux := http.NewServeMux()
	mux.HandleFunc("GET /cosa/{id}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Disposition", "attachment")
		panic("SECRETO " + r.PathValue("id"))
	})
	mux.HandleFunc("GET /indice", func(w http.ResponseWriter, r *http.Request) {
		_ = []int{}[len(r.URL.Path)]
	})
	mux.HandleFunc("GET /medias", func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "a medias")
		w.(http.Flusher).Flush()
		panic("SECRETO")
	})
	mux.HandleFunc("GET /corta", func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) })
	mux.HandleFunc("GET /bien", func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "bien") })
	url := serve(t, log, mux)

	get := func(path string) (int, string, http.Header, error) {
		resp, err := http.Get(url + path)
		if err != nil {
			return 0, "", nil, err
		}
		defer resp.Body.Close()
		b, err := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b), resp.Header, err
	}

	code, body, h, err := get("/cosa/DATO7?q=DATO8")
	if err != nil || code != http.StatusInternalServerError || strings.Contains(body, "SECRETO") || h.Get("Content-Disposition") != "" {
		t.Fatalf("pánico: %d %q %v %v", code, body, h, err)
	}
	if code, _, _, err := get("/indice"); err != nil || code != http.StatusInternalServerError {
		t.Fatalf("índice: %d %v", code, err)
	}
	logged := buf.String()
	for _, leak := range []string{"SECRETO", "DATO7", "DATO8"} {
		if strings.Contains(logged, leak) {
			t.Errorf("el log lleva datos de la petición (%s): %s", leak, logged)
		}
	}
	for _, want := range []string{"GET /cosa/{id}", "server_test.go:", "tipo=string", "index out of range"} {
		if !strings.Contains(logged, want) {
			t.Errorf("falta %q en el log: %s", want, logged)
		}
	}

	// Empezada la respuesta, se corta: no puede parecer completa.
	if _, _, _, err := get("/medias"); err == nil {
		t.Error("respuesta a medias dada por buena")
	}
	buf.waitFor(t, "GET /medias")
	// ErrAbortHandler sigue cortando la conexión, sin registrarse.
	if code, _, _, err := get("/corta"); err == nil {
		t.Errorf("ErrAbortHandler tragado: %d", code)
	}
	if code, body, _, err := get("/bien"); err != nil || code != 200 || body != "bien" {
		t.Fatalf("el servidor no sigue: %d %q %v", code, body, err)
	}
	if strings.Contains(buf.String(), "/corta") {
		t.Errorf("ErrAbortHandler registrado: %s", buf.String())
	}
}

// Un fichero servido tras el envoltorio sigue usando el ReadFrom del servidor.
type readerFrom struct {
	http.ResponseWriter
	used bool
}

func (r *readerFrom) ReadFrom(src io.Reader) (int64, error) {
	r.used = true
	return io.Copy(r.ResponseWriter, src)
}

// TestRecoverShowsPage: la página del pánico la pinta la app, si tiene con qué.
func TestRecoverShowsPage(t *testing.T) {
	rec := httptest.NewRecorder()
	recoverPanics(slog.New(slog.DiscardHandler), http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Location", "/a-medias")
		panic("x")
	}), func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "bonito", 500) }).ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
	if rec.Code != 500 || strings.TrimSpace(rec.Body.String()) != "bonito" || rec.Header().Get("Location") != "" {
		t.Errorf("%d %q %v", rec.Code, rec.Body, rec.Header())
	}
}

func TestRecoverKeepsSendfile(t *testing.T) {
	rf := &readerFrom{ResponseWriter: httptest.NewRecorder()}
	h := recoverPanics(slog.New(slog.DiscardHandler), http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		io.Copy(w, io.LimitReader(strings.NewReader("fichero"), 7))
	}), nil)
	h.ServeHTTP(rf, httptest.NewRequest("GET", "/", nil))
	if !rf.used {
		t.Fatal("la copia no llega al ReadFrom del servidor")
	}
}

// El SDK ejecuta las tools en otra goroutine: sin recoverMCP, este test no
// falla, se cae entero.
func TestRecoverMCP(t *testing.T) {
	var buf logBuffer
	log := slog.New(slog.NewTextHandler(&buf, nil))
	server := mcp.NewServer(&mcp.Implementation{Name: "x", Version: "test"}, nil)
	type in struct {
		Texto string `json:"texto"`
	}
	mcp.AddTool(server, &mcp.Tool{Name: "rompe"}, func(_ context.Context, _ *mcp.CallToolRequest, i in) (*mcp.CallToolResult, any, error) {
		panic(errors.New("SECRETO " + i.Texto))
	})
	server.AddReceivingMiddleware(recoverMCP(log))
	mux := http.NewServeMux()
	mux.Handle("/mcp", mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server },
		&mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true}))
	url := serve(t, log, mux)

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	sess, err := mcp.NewClient(&mcp.Implementation{Name: "test"}, nil).Connect(ctx,
		&mcp.StreamableClientTransport{Endpoint: url + "/mcp", DisableStandaloneSSE: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	if _, err := sess.CallTool(ctx, &mcp.CallToolParams{Name: "rompe", Arguments: map[string]any{"texto": "DATO7"}}); err == nil || strings.Contains(err.Error(), "SECRETO") {
		t.Fatalf("tool con pánico: %v", err)
	}
	if tools, err := sess.ListTools(ctx, nil); err != nil || len(tools.Tools) != 1 {
		t.Fatalf("el servidor no sigue: %v", err)
	}
	if logged := buf.String(); strings.Contains(logged, "SECRETO") || strings.Contains(logged, "DATO7") || !strings.Contains(logged, "server_test.go:") {
		t.Fatalf("log: %s", logged)
	}
}

// /health no lleva identidad: no puede contar por qué falla la base.
func TestHealthHidesError(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close() // un puerto en el que no escucha nadie
	pool, err := Connect(context.Background(), "postgres://rol_x@"+addr+"/base_x?sslmode=disable", "x")
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	var buf logBuffer
	h := health("x", pool.Ping, always, nil, time.Now, slog.New(slog.NewTextHandler(&buf, nil)))
	for range 2 {
		rec := httptest.NewRecorder()
		h(rec, httptest.NewRequest("GET", "/health", nil))
		var got map[string]string
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		if rec.Code != http.StatusServiceUnavailable || got["db"] != "no responde" || got["app"] != "x" {
			t.Fatalf("%d %v", rec.Code, got)
		}
	}
	// La causa, en el log y una sola vez por caída.
	if n := strings.Count(buf.String(), "la base de datos no responde"); n != 1 {
		t.Fatalf("registrado %d veces: %s", n, buf.String())
	}
}

// Lo mismo con el montaje de run: que los dos envoltorios estén puestos. Sin el
// de las tools, este test no falla, se cae entero.
func TestHandlerRecovers(t *testing.T) {
	pool, err := Connect(context.Background(), "postgres://rol_x@127.0.0.1:1/base_x?sslmode=disable", "x")
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	log := slog.New(slog.DiscardHandler)
	env := &Env{DB: pool, Mux: http.NewServeMux(), MCP: mcp.NewServer(&mcp.Implementation{Name: "x", Version: "test"}, nil), Log: log}
	env.Mux.HandleFunc("GET /rompe", func(http.ResponseWriter, *http.Request) { panic("SECRETO") })
	mcp.AddTool(env.MCP, &mcp.Tool{Name: "rompe"}, func(context.Context, *mcp.CallToolRequest, struct{}) (*mcp.CallToolResult, any, error) {
		panic("SECRETO")
	})
	srv := httptest.NewServer(env.handler(testDoor(proxyRequired, testKey, closedURL())))
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/rompe")
	if err != nil {
		t.Fatalf("ruta con pánico: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusInternalServerError {
		t.Fatalf("ruta con pánico: %d", resp.StatusCode)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	sess, err := mcp.NewClient(&mcp.Implementation{Name: "test"}, nil).Connect(ctx,
		&mcp.StreamableClientTransport{Endpoint: srv.URL + "/mcp", DisableStandaloneSSE: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	if _, err := sess.CallTool(ctx, &mcp.CallToolParams{Name: "rompe", Arguments: map[string]any{}}); err == nil || strings.Contains(err.Error(), "SECRETO") {
		t.Fatalf("tool con pánico: %v", err)
	}
}
