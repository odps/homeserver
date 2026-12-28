package gateway

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"strings"
	"testing"
	"time"
)

// Plazos cortos para los tests, con la misma proporción que los reales: 90 s
// de respuesta caen entre los 60 s de leer el cuerpo y los 120 s del total.
const (
	cuerpoCorto   = 200 * time.Millisecond
	entreMedias   = 500 * time.Millisecond // los «90 s»
	respuestaTope = 2 * time.Second
)

// lentas es una app que tarda: /lenta responde pasado entreMedias; /eterna no
// responde; /flujo manda eventos durante el tiempo de d; /subir lee el cuerpo
// y luego tarda.
func lentas(t *testing.T) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		espera := func(d time.Duration) {
			select {
			case <-r.Context().Done():
			case <-time.After(d):
			}
		}
		switch r.URL.Path {
		case "/lenta":
			espera(entreMedias)
			io.WriteString(w, "entera")
		case "/subir":
			b, _ := io.ReadAll(r.Body)
			espera(entreMedias)
			fmt.Fprintf(w, "leídos %d", len(b))
		case "/eterna":
			espera(time.Minute)
		case "/flujo":
			d, _ := time.ParseDuration(r.URL.Query().Get("d"))
			w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
			for fin := time.Now().Add(d); time.Now().Before(fin) && r.Context().Err() == nil; espera(50 * time.Millisecond) {
				io.WriteString(w, "data: x\n\n")
				w.(http.Flusher).Flush()
			}
			io.WriteString(w, "data: fin\n\n")
		default:
			io.WriteString(w, "rápida")
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

// puertosLentos prepara la app lenta en los dos puertos (el normal y el propio
// de una app) con plazos cortos y un token para entrar.
func puertosLentos(t *testing.T, p plazos) (h *harness, bases map[string]string, tok string) {
	t.Helper()
	h = newHarness(t)
	port := portOf(t, lentas(t))
	h.g.plazos = &p
	h.g.apps["hola"] = appSpec{Name: "hola", Port: port}
	h.g.apps["dossier"] = appSpec{Name: "dossier", Port: port, Site: &siteSpec{Listen: "127.0.0.1:0", PublicPort: 8443}}
	site := httptest.NewServer(h.g.siteHandler("dossier"))
	t.Cleanup(site.Close)
	tok, err := h.g.tokens.create("agente", "", []string{"hola", "dossier"}, 0)
	if err != nil {
		t.Fatal(err)
	}
	return h, map[string]string{"puerto normal": h.gw.URL + "/hola", "puerto propio": site.URL}, tok
}

// pide hace una petición y dice si reutilizó la conexión.
func pide(t *testing.T, c *http.Client, method, url, tok, cuerpo string) (status int, texto string, reused bool) {
	t.Helper()
	ctx := httptrace.WithClientTrace(context.Background(), &httptrace.ClientTrace{GotConn: func(i httptrace.GotConnInfo) { reused = i.Reused }})
	req, _ := http.NewRequestWithContext(ctx, method, url, strings.NewReader(cuerpo))
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	resp, err := c.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, url, err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("%s %s: cuerpo cortado tras %q: %v", method, url, b, err)
	}
	return resp.StatusCode, string(b), reused
}

func clienteDeUnaConexion(t *testing.T) *http.Client {
	tr := &http.Transport{MaxConnsPerHost: 1}
	t.Cleanup(tr.CloseIdleConnections)
	return &http.Client{Transport: tr, Timeout: 20 * time.Second}
}

// SEG-07: una respuesta que tarda más que el plazo de leer el cuerpo llega
// entera y no estropea la conexión para las siguientes peticiones.
func TestRespuestaLentaYConexionReutilizada(t *testing.T) {
	_, bases, tok := puertosLentos(t, plazos{cuerpo: cuerpoCorto, respuesta: respuestaTope, sitioCuerpo: cuerpoCorto, sitio: respuestaTope, escritura: time.Second})
	for nombre, base := range bases {
		t.Run(nombre, func(t *testing.T) {
			c := clienteDeUnaConexion(t)
			for _, paso := range []struct{ method, ruta, cuerpo, quiero string }{
				{"GET", "/lenta", "", "entera"},
				{"GET", "/", "", "rápida"},
				{"POST", "/subir", "hola", "leídos 4"},
				{"GET", "/", "", "rápida"},
			} {
				status, got, reused := pide(t, c, paso.method, base+paso.ruta, tok, paso.cuerpo)
				if status != 200 || got != paso.quiero {
					t.Fatalf("%s %s: %d %q", paso.method, paso.ruta, status, got)
				}
				if paso.ruta == "/" && !reused {
					t.Errorf("%s: no reutilizó la conexión; el test no comprueba lo que dice", paso.ruta)
				}
			}
		})
	}
}

// Un flujo de eventos (SSE) dura más que todos los plazos y termina bien.
func TestFlujoSinPlazo(t *testing.T) {
	_, bases, tok := puertosLentos(t, plazos{cuerpo: cuerpoCorto, respuesta: 400 * time.Millisecond, sitioCuerpo: cuerpoCorto, sitio: 400 * time.Millisecond, escritura: 300 * time.Millisecond})
	for nombre, base := range bases {
		t.Run(nombre, func(t *testing.T) {
			c := clienteDeUnaConexion(t)
			status, got, _ := pide(t, c, "GET", base+"/flujo?d=1200ms", tok, "")
			if status != 200 || !strings.HasSuffix(got, "data: fin\n\n") {
				t.Fatalf("flujo: %d %q", status, got)
			}
			if status, _, reused := pide(t, c, "GET", base+"/", tok, ""); status != 200 || !reused {
				t.Fatalf("tras el flujo: %d reutilizada=%v", status, reused)
			}
		})
	}
}

// Lo que no es un flujo sí tiene un tope: 504 limpio, y la conexión sirve.
func TestTopeDeRespuesta(t *testing.T) {
	h, bases, tok := puertosLentos(t, plazos{cuerpo: cuerpoCorto, respuesta: 300 * time.Millisecond, sitioCuerpo: cuerpoCorto, sitio: 300 * time.Millisecond, grande: respuestaTope, escritura: time.Second})
	for nombre, base := range bases {
		t.Run(nombre, func(t *testing.T) {
			c := clienteDeUnaConexion(t)
			if status, got, _ := pide(t, c, "GET", base+"/eterna", tok, ""); status != http.StatusGatewayTimeout {
				t.Fatalf("sin tope: %d %q", status, got)
			}
			if status, _, reused := pide(t, c, "GET", base+"/", tok, ""); status != 200 || !reused {
				t.Fatalf("después: %d reutilizada=%v", status, reused)
			}
		})
	}
	// Las apps con ficheros grandes tienen un tope mayor, también para leer.
	a := h.g.apps["hola"]
	a.MaxUploadMB = 250
	h.g.apps["hola"] = a
	c := clienteDeUnaConexion(t)
	for _, method := range []string{"GET", "POST"} {
		if status, got, _ := pide(t, c, method, h.gw.URL+"/hola/subir", tok, ""); status != 200 {
			t.Fatalf("%s con plazo ampliado: %d %q", method, status, got)
		}
	}
}

// El plazo de lectura sigue protegiendo de quien promete un cuerpo y no lo
// manda: la petición acaba y la conexión se cierra.
func TestCuerpoQueNoLlega(t *testing.T) {
	_, bases, tok := puertosLentos(t, plazos{cuerpo: cuerpoCorto, respuesta: time.Minute, sitioCuerpo: cuerpoCorto, sitio: time.Minute, escritura: time.Second})
	for nombre, base := range bases {
		t.Run(nombre, func(t *testing.T) {
			host, prefijo, _ := strings.Cut(strings.TrimPrefix(base, "http://"), "/")
			if prefijo != "" {
				prefijo = "/" + prefijo
			}
			conn, err := net.Dial("tcp", host)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			conn.SetDeadline(time.Now().Add(10 * time.Second))
			fmt.Fprintf(conn, "POST %s/subir HTTP/1.1\r\nHost: x\r\nAuthorization: Bearer %s\r\nContent-Length: 100\r\n\r\nh", prefijo, tok)
			b, err := io.ReadAll(conn) // termina cuando el servidor cierra
			if err != nil || strings.Contains(string(b), "200 OK") {
				t.Fatalf("cuerpo a medias: %v %q", err, b)
			}
		})
	}
}

// Las rutas que suben ficheros tienen más tiempo aunque la app no sea de ficheros
// grandes, y si aun así no llega se dice qué ha pasado.
func TestPlazoDeSubida(t *testing.T) {
	h := newHarness(t)
	app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if b, err := io.ReadAll(r.Body); err == nil {
			fmt.Fprintf(w, "leídos %d", len(b))
		}
	}))
	defer app.Close()
	h.g.plazos = &plazos{cuerpo: cuerpoCorto, respuesta: respuestaTope, subida: 5 * time.Second, escritura: time.Second}
	h.g.apps["papeles"] = appSpec{Name: "papeles", Port: portOf(t, app), MaxUploadMB: 20}
	tok, _ := h.g.tokens.create("t", "", []string{"papeles"}, 0)
	for ruta, quiero := range map[string]string{"/doc/7/archivo": "leídos 2", "/doc/7": "504 Gateway Timeout"} {
		conn, err := net.Dial("tcp", strings.TrimPrefix(h.gw.URL, "http://"))
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		conn.SetDeadline(time.Now().Add(10 * time.Second))
		fmt.Fprintf(conn, "POST /papeles%s HTTP/1.1\r\nHost: x\r\nAuthorization: Bearer %s\r\nContent-Length: 2\r\nConnection: close\r\n\r\na", ruta, tok)
		// Se lee desde ya: escribir cuando el servidor ha cerrado puede perder la respuesta.
		llega := make(chan []byte, 1)
		go func() { b, _ := io.ReadAll(conn); llega <- b }()
		time.Sleep(entreMedias)
		fmt.Fprint(conn, "b")
		b := <-llega
		if !strings.Contains(string(b), quiero) || strings.Contains(quiero, "504") != strings.Contains(string(b), "La subida ha tardado demasiado") {
			t.Errorf("%s: %q, quiero %q", ruta, b, quiero)
		}
	}
}

// Una conexión que cambia de protocolo (WebSocket) no se corta con el tope.
func TestCambioDeProtocoloSinTope(t *testing.T) {
	eco := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, rw, err := w.(http.Hijacker).Hijack()
		if err != nil {
			return
		}
		defer conn.Close()
		rw.WriteString("HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: eco\r\n\r\n")
		rw.Flush()
		if s, err := rw.ReadString('\n'); err == nil {
			rw.WriteString(s)
			rw.Flush()
		}
	}))
	defer eco.Close()
	h, _, tok := puertosLentos(t, plazos{cuerpo: 100 * time.Millisecond, respuesta: 200 * time.Millisecond, escritura: 100 * time.Millisecond})
	h.g.apps["hola"] = appSpec{Name: "hola", Port: portOf(t, eco)}
	conn, err := net.Dial("tcp", strings.TrimPrefix(h.gw.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(10 * time.Second))
	fmt.Fprintf(conn, "GET /hola/ws HTTP/1.1\r\nHost: x\r\nAuthorization: Bearer %s\r\nConnection: Upgrade\r\nUpgrade: eco\r\n\r\n", tok)
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, nil)
	if err != nil || resp.StatusCode != http.StatusSwitchingProtocols {
		t.Fatalf("cambio de protocolo: %v %v", err, resp)
	}
	time.Sleep(entreMedias)
	fmt.Fprint(conn, "sigo\n")
	if got, err := br.ReadString('\n'); got != "sigo\n" {
		t.Fatalf("cortada: %q %v", got, err)
	}
}

// Al asistente se le manda un audio y tarda en transcribirlo: tiene el plazo de las subidas y
// cabe lo que admite. Y solo sus páginas pueden pedir el micrófono y la ubicación.
func TestAdjuntosDelAsistente(t *testing.T) {
	h := newHarness(t)
	app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			n, err := io.Copy(io.Discard, r.Body)
			if err != nil {
				return
			}
			time.Sleep(entreMedias)
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, `{"leidos":%d}`, n)
			return
		}
		if r.URL.Path == "/chat/sync" {
			w.Header().Set("Content-Type", "application/json")
		} else {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
		}
		io.WriteString(w, "{}")
	}))
	defer app.Close()
	h.g.plazos = &plazos{cuerpo: 5 * time.Second, respuesta: cuerpoCorto, subida: 10 * time.Second, escritura: time.Second}
	h.g.apps["asistente"] = appSpec{Name: "asistente", Port: portOf(t, app)}
	h.g.apps["hola"] = appSpec{Name: "hola", Port: portOf(t, app)}
	tok, _ := h.g.tokens.create("t", "", []string{"asistente", "hola"}, 0)
	manda := func(ruta string, mb int64) (int, string) {
		req, _ := http.NewRequest("POST", h.gw.URL+ruta, io.LimitReader(ceros{}, mb<<20))
		req.ContentLength = mb << 20
		req.Header.Set("Authorization", "Bearer "+tok)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(ruta, err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(b)
	}
	for _, r := range []string{"/asistente/chat/adjuntos", "/asistente/adjuntos"} {
		if code, b := manda(r, 16); code != 200 || b != `{"leidos":16777216}` {
			t.Errorf("%s: %d %s", r, code, b)
		}
		if code, _ := manda(r, 18); code != http.StatusRequestEntityTooLarge {
			t.Errorf("%s, 18 MB: %d", r, code)
		}
	}
	if code, _ := manda("/asistente/chat/mensajes", 2); code != http.StatusRequestEntityTooLarge {
		t.Errorf("un mensaje de 2 MB: %d", code)
	}
	if code, _ := manda("/asistente/chat/mensajes", 0); code != http.StatusGatewayTimeout {
		t.Errorf("las demás rutas tienen el plazo largo: %d", code)
	}
	for ruta, quiero := range map[string]string{"/asistente/": permisosChat, "/asistente/chat/sync": sinPermisos, "/hola/": sinPermisos} {
		req, _ := http.NewRequest("GET", h.gw.URL+ruta, nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if got := res.Header.Values("Permissions-Policy"); len(got) != 1 || got[0] != quiero {
			t.Errorf("%s: %q", ruta, got)
		}
	}
	if !strings.Contains(permisosChat, "camera=()") {
		t.Error("la cámara no hace falta: el fichero lo da el móvil")
	}
}
