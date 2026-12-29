package gateway

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

func atiende(t testing.TB, h http.HandlerFunc) *httptest.Server {
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return srv
}

func puertoLibre(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().String()
}

// arranca pone en marcha los dos puertos como en producción. parar manda la
// señal; fin da cuánto tardó en terminar desde entonces.
func arranca(t *testing.T, h *harness, espera time.Duration) (principal, sitio string, parar func(), fin func() time.Duration) {
	t.Helper()
	principal, sitio = puertoLibre(t), puertoLibre(t)
	h.g.apps["dossier"] = appSpec{Name: "dossier", Port: h.g.apps["hola"].Port, Site: &siteSpec{Listen: sitio, PublicPort: 8443}}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	errc := make(chan error, 1)
	go func() { errc <- h.g.servir(ctx, principal, espera) }()
	for _, addr := range []string{principal, sitio} {
		for i := 0; ; i++ {
			conn, err := net.Dial("tcp", addr)
			if err == nil {
				conn.Close()
				break
			}
			if i == 100 {
				t.Fatalf("%s no escucha: %v", addr, err)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	var desde time.Time
	return principal, sitio, func() { desde = time.Now(); cancel() }, func() time.Duration {
		select {
		case err := <-errc:
			if err != nil {
				t.Fatalf("servir: %v", err)
			}
		case <-time.After(15 * time.Second):
			t.Fatal("no para")
		}
		return time.Since(desde)
	}
}

type respuesta struct {
	status int
	body   string
	err    error
}

func pideEnSegundoPlano(url, tok string) <-chan respuesta {
	c := make(chan respuesta, 1)
	go func() {
		req, _ := http.NewRequest("GET", url, nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			c <- respuesta{err: err}
			return
		}
		defer resp.Body.Close()
		b, err := io.ReadAll(resp.Body)
		c <- respuesta{resp.StatusCode, string(b), err}
	}()
	return c
}

// SEG-07 (R2): al parar se deja acabar lo que está a medias, en los dos
// puertos, sin aceptar nada nuevo.
func TestParadaOrdenada(t *testing.T) {
	h := newHarness(t)
	dentro, soltar := make(chan struct{}, 2), make(chan struct{})
	suelta := sync.OnceFunc(func() { close(soltar) })
	defer suelta()
	app := atiende(t, func(w http.ResponseWriter, r *http.Request) {
		dentro <- struct{}{}
		<-soltar
		io.WriteString(w, "acabada")
	})
	h.g.apps["hola"] = appSpec{Name: "hola", Port: portOf(t, app)}
	tok, _ := h.g.tokens.create("agente", "", []string{"hola", "dossier"}, 0)
	principal, sitio, parar, fin := arranca(t, h, 10*time.Second)
	a := pideEnSegundoPlano("http://"+principal+"/hola/x", tok)
	b := pideEnSegundoPlano("http://"+sitio+"/x", tok)
	<-dentro
	<-dentro
	parar()
	for _, addr := range []string{principal, sitio} {
		for i := 0; ; i++ {
			conn, err := net.DialTimeout("tcp", addr, time.Second)
			if err != nil {
				break
			}
			conn.Close()
			if i == 100 {
				t.Fatalf("%s sigue aceptando conexiones", addr)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	suelta()
	for nombre, c := range map[string]<-chan respuesta{"puerto normal": a, "puerto propio": b} {
		if r := <-c; r.err != nil || r.status != 200 || r.body != "acabada" {
			t.Errorf("%s: petición cortada al parar: %+v", nombre, r)
		}
	}
	fin()
}

// Lo que no acaba se corta al vencer la espera; un flujo, en el momento.
func TestParadaNoEsperaDeMas(t *testing.T) {
	t.Run("petición eterna", func(t *testing.T) {
		h := newHarness(t)
		dentro := make(chan struct{}, 1)
		app := atiende(t, func(w http.ResponseWriter, r *http.Request) {
			dentro <- struct{}{}
			<-r.Context().Done()
		})
		h.g.apps["hola"] = appSpec{Name: "hola", Port: portOf(t, app)}
		tok, _ := h.g.tokens.create("agente", "", []string{"hola"}, 0)
		principal, _, parar, fin := arranca(t, h, 300*time.Millisecond)
		c := pideEnSegundoPlano("http://"+principal+"/hola/x", tok)
		<-dentro
		parar()
		if d := fin(); d < 300*time.Millisecond || d > 5*time.Second {
			t.Fatalf("tardó %v en parar", d)
		}
		<-c
	})
	t.Run("flujo de una app", func(t *testing.T) {
		h := newHarness(t)
		dentro := make(chan struct{}, 1)
		app := atiende(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			io.WriteString(w, "data: 1\n\n")
			w.(http.Flusher).Flush()
			dentro <- struct{}{}
			<-r.Context().Done()
		})
		h.g.apps["hola"] = appSpec{Name: "hola", Port: portOf(t, app)}
		tok, _ := h.g.tokens.create("agente", "", []string{"hola"}, 0)
		principal, _, parar, fin := arranca(t, h, 10*time.Second)
		req, _ := http.NewRequest("GET", "http://"+principal+"/hola/x", nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		resp, err := http.DefaultClient.Do(req) // vuelve cuando la pasarela ya reenvía el flujo
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		<-dentro
		parar()
		if d := fin(); d > 5*time.Second {
			t.Fatalf("un flujo abierto retuvo la parada %v", d)
		}
	})
	t.Run("la app espera novedades del chat", func(t *testing.T) {
		h := newHarness(t)
		var log bytes.Buffer
		h.g.log = slog.New(slog.NewTextHandler(&log, nil))
		dentro := make(chan struct{}, 1)
		app := atiende(t, func(w http.ResponseWriter, r *http.Request) {
			io.Copy(io.Discard, r.Body) // si no, no se entera de que se van
			dentro <- struct{}{}
			<-r.Context().Done()
		})
		h.g.apps[assistantApp] = appSpec{Name: assistantApp, Port: portOf(t, app)}
		tok, _ := h.g.tokens.create("agente", "", []string{assistantApp}, 0)
		principal, _, parar, fin := arranca(t, h, 10*time.Second)
		c := make(chan string, 1)
		go func() {
			req, _ := http.NewRequest("POST", "http://"+principal+"/api/v1/asistente/chat.get", strings.NewReader(`{"wait":25}`))
			req.Header.Set("Authorization", "Bearer "+tok)
			req.Header.Set("Content-Type", "application/json")
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				c <- err.Error()
				return
			}
			defer resp.Body.Close()
			b, _ := io.ReadAll(resp.Body)
			c <- resp.Status + " " + string(b)
		}()
		select {
		case <-dentro:
		case got := <-c:
			t.Fatal(got)
		}
		parar()
		if d := fin(); d > 5*time.Second {
			t.Errorf("la espera del chat retuvo la parada %v", d)
		}
		if got := <-c; !strings.HasPrefix(got, "503") || !strings.Contains(got, `"unavailable"`) {
			t.Error(got)
		}
		if strings.Contains(log.String(), "ERROR") {
			t.Error(log.String())
		}
	})
}

// Quien deja de esperar no es un fallo de la app: con el chat pasa cada poco. Si la app muere, sí.
func TestIrseNoEsUnError(t *testing.T) {
	h := newHarness(t)
	log := make(renglones, 20)
	h.g.log = slog.New(slog.NewTextHandler(log, nil))
	dentro := make(chan struct{}, 1)
	app := atiende(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/muere" {
			panic(http.ErrAbortHandler)
		}
		dentro <- struct{}{}
		<-r.Context().Done()
	})
	h.g.apps["hola"] = appSpec{Name: "hola", Port: portOf(t, app)}
	tok, _ := h.g.tokens.create("agente", "", []string{"hola"}, 0)
	acaba := make(chan struct{}, 2)
	srv := atiende(t, func(w http.ResponseWriter, r *http.Request) {
		h.g.handler().ServeHTTP(w, r)
		acaba <- struct{}{}
	})
	ctx, vete := context.WithCancel(t.Context())
	req, _ := http.NewRequestWithContext(ctx, "GET", srv.URL+"/hola/x", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	go func() { <-dentro; vete() }()
	if _, err := http.DefaultClient.Do(req); err == nil {
		t.Fatal("ha contestado")
	}
	<-acaba
	if len(log) != 0 {
		t.Errorf("al irse: %s", <-log)
	}
	if r := <-pideEnSegundoPlano(srv.URL+"/hola/muere", tok); r.status != http.StatusBadGateway {
		t.Errorf("%+v", r)
	}
	select {
	case l := <-log:
		if !strings.Contains(l, "app no responde") {
			t.Error(l)
		}
	default:
		t.Error("la app muere y no queda apuntado")
	}
}

// renglones es un log que se puede leer mientras se escribe.
type renglones chan string

func (r renglones) Write(b []byte) (int, error) { r <- string(b); return len(b), nil }

// Una ronda de avisos empezada acaba antes de salir: lo recogido de las apps no
// se vuelve a ofrecer.
func TestParadaEsperaAvisos(t *testing.T) {
	h := newHarness(t)
	dentro, soltar := make(chan struct{}, 1), make(chan struct{})
	var cancelado error
	h.g.alerts.phone = func(ctx context.Context) phoneStatus {
		dentro <- struct{}{}
		<-soltar
		cancelado = ctx.Err()
		return phoneStatus{}
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	errc := make(chan error, 1)
	go func() { errc <- h.g.atender(ctx, puertoLibre(t), time.Second, 20*time.Millisecond) }()
	<-dentro
	cancel()
	select {
	case err := <-errc:
		t.Fatalf("sale con una ronda a medias: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	close(soltar)
	select {
	case err := <-errc:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("no para")
	}
	if cancelado != nil {
		t.Errorf("la ronda sigue con el contexto cancelado: %v", cancelado)
	}
	if _, err := os.Stat(h.g.alerts.statePath); err != nil {
		t.Errorf("la ronda no guardó su estado: %v", err)
	}
}
