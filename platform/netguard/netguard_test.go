package netguard

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestBlocked(t *testing.T) {
	for _, s := range []string{
		"127.0.0.1", "127.8.9.10", "::1", // el propio equipo
		"10.0.0.1", "172.16.5.4", "172.31.255.255", "192.168.1.1", "fc00::1", "fd12:3456::1", "fd7a:115c:a1e0::1", // privadas
		"100.64.0.1", "100.101.102.103", "100.127.255.255", // CGNAT: Tailscale
		"169.254.169.254", "fe80::1", "fe80::1%eth0", // enlace local
		"0.0.0.0", "0.1.2.3", "::", // sin especificar
		"224.0.0.1", "239.255.255.250", "ff02::1", "ff0e::1", "255.255.255.255", "240.0.0.1", // multicast, difusión, reservadas
		"::ffff:127.0.0.1", "::ffff:10.0.0.1", "::ffff:100.64.0.1", "::ffff:169.254.169.254", // IPv4 dentro de IPv6
		"::127.0.0.1", "::ffff:0:127.0.0.1", "64:ff9b::7f00:1", "64:ff9b::a00:1", "64:ff9b:1::a00:1", // y de otras maneras
		"2002:a00:1::1", "2002:7f00:1::", "2001:0:a00:1::1", "192.88.99.1", // 6to4 y Teredo
		"192.0.0.1", "192.0.2.1", "198.18.0.1", "198.51.100.7", "203.0.113.9", "2001:db8::1", "3fff::1", "fec0::1", "100::1", "5f00::1",
	} {
		if !blocked(netip.MustParseAddr(s)) {
			t.Errorf("%s: se deja conectar", s)
		}
	}
	if !blocked(netip.Addr{}) {
		t.Error("se deja conectar a una dirección vacía")
	}
	for _, s := range []string{"93.184.215.14", "1.1.1.1", "100.63.255.255", "100.128.0.1", "172.32.0.1", "192.0.1.1", "198.20.0.1", "223.255.255.254",
		"::ffff:93.184.215.14", "2a00:1450:4003::1", "2606:4700::1111", "2001:4860:4860::8888", "2003::1"} {
		if blocked(netip.MustParseAddr(s)) {
			t.Errorf("%s: no se deja conectar", s)
		}
	}
}

func TestCheck(t *testing.T) {
	for raw, want := range map[string]error{
		"https://ejemplo.es/x?a=1": nil, "https://EJEMPLO.es.:443/": nil, "https://93.184.215.14/": nil, "https://[2606:4700::1111]/": nil,
		"http://ejemplo.es/": ErrURL, "ftp://ejemplo.es/": ErrURL, "file:///etc/passwd": ErrURL, "javascript:alert(1)": ErrURL,
		"https:ejemplo.es": ErrURL, "https:///x": ErrURL, "//ejemplo.es/x": ErrURL, "": ErrURL,
		"https://ejemplo.es:8080/": ErrPort, "https://ejemplo.es:22/": ErrPort, "https://ejemplo.es:80/": ErrPort,
		"https://localhost/": ErrBlocked, "https://LOCALHOST./": ErrBlocked, "https://a.localhost/": ErrBlocked, "https://router.lan/": ErrBlocked,
		"https://impresora.local/": ErrBlocked, "https://movil.tail1234.ts.net/": ErrBlocked, "https://intranet/": ErrBlocked,
		"https://127.0.0.1/": ErrBlocked, "https://127.0.0.1:5432/": ErrBlocked, "https://[::1]/": ErrBlocked, "https://[::ffff:127.0.0.1]/": ErrBlocked,
		"https://[fe80::1%25eth0]/": ErrBlocked, "https://2130706433/": ErrBlocked, "https://0x7f000001/": ErrBlocked,
	} {
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		if got := (Options{}).Check(u); got != want {
			t.Errorf("%s: %v, quiero %v", raw, got, want)
		}
	}
	// Con usuario y contraseña, montado aquí para que los detectores de secretos no lo
	// tomen por uno de verdad.
	if err := (Options{}).Check(&url.URL{Scheme: "https", User: url.UserPassword("usuario", "x"), Host: "ejemplo.es"}); err != ErrURL {
		t.Errorf("con usuario: %v", err)
	}
	if (Options{}).Check(nil) != ErrURL {
		t.Error("nil")
	}
}

func TestHosts(t *testing.T) {
	o := Options{Hosts: []string{"api.ejemplo.es", ".archivo.org"}}
	for host, ok := range map[string]bool{"api.ejemplo.es": true, "API.ejemplo.es.": true, "archivo.org": true, "ia8.us.archivo.org": true,
		"x.api.ejemplo.es": false, "ejemplo.es": false, "malarchivo.org": false, "archivo.org.malo.es": false, "api.ejemplo.es.malo.es": false, "93.184.215.14": false} {
		if got := o.Check(&url.URL{Scheme: "https", Host: host}); (got == nil) != ok || (!ok && got != ErrHost) {
			t.Errorf("%s: %v", host, got)
		}
	}
}

// Los nombres que un cliente normal resolvería al propio equipo, y una IP escrita de
// las maneras raras que entiende el sistema: se mira a dónde se conecta de verdad.
func TestRebinding(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	var hits atomic.Int32
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			hits.Add(1)
			c.Close()
		}
	}()
	_, port, _ := net.SplitHostPort(ln.Addr().String())
	d := Dialer(5 * time.Second)
	for _, host := range []string{"127.0.0.1", "localhost", "::ffff:127.0.0.1"} {
		c, err := d.Dial("tcp", net.JoinHostPort(host, port))
		if err == nil {
			c.Close()
		}
		if !errors.Is(err, ErrBlocked) {
			t.Errorf("%s: %v", host, err)
		}
	}

	// Un dominio de lo más normal que resuelve a la red local: pasa Check, pero no
	// llega a conectarse. El DNS del test contesta siempre 127.0.0.1.
	c := Client(Options{Timeout: 5 * time.Second})
	tr := c.Transport.(*guard).rt.(*http.Transport)
	guarded := tr.DialContext
	tr.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		if address != "pagina.ejemplo.es:443" {
			t.Errorf("se conecta a %s", address)
		}
		return guarded(ctx, network, ln.Addr().String()) // lo que haría la resolución
	}
	if _, err := c.Get("https://pagina.ejemplo.es/"); !errors.Is(err, ErrBlocked) {
		t.Errorf("dominio que resuelve a local: %v", err)
	}
	if n := hits.Load(); n != 0 {
		t.Errorf("ha llegado a conectarse %d veces", n)
	}
}

// world es un «internet» de mentira: varios nombres servidos por el mismo servidor
// HTTPS de este equipo. Lo que hace cada camino depende del test.
type world struct {
	*httptest.Server
	mu   sync.Mutex
	seen []*http.Request
}

func newWorld(t *testing.T, h http.HandlerFunc) *world {
	w := &world{}
	w.Server = httptest.NewUnstartedServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		w.mu.Lock()
		w.seen = append(w.seen, r)
		w.mu.Unlock()
		h(rw, r)
	}))
	w.Config.ErrorLog = log.New(io.Discard, "", 0)
	w.StartTLS()
	t.Cleanup(w.Close)
	return w
}

// client da un cliente como el de verdad, salvo que toda conexión que admitiría acaba
// en el servidor del test. Su certificado vale para example.com y *.example.com.
func (w *world) client(o Options) *http.Client {
	roots := x509.NewCertPool()
	roots.AddCert(w.Certificate())
	if o.TLS == nil {
		o.TLS = &tls.Config{RootCAs: roots}
	}
	c := Client(o)
	c.Transport.(*guard).rt.(*http.Transport).DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return new(net.Dialer).DialContext(ctx, network, w.Listener.Addr().String())
	}
	return c
}

func TestRedirects(t *testing.T) {
	w := newWorld(t, func(rw http.ResponseWriter, r *http.Request) {
		if to := r.URL.Query().Get("a"); to != "" {
			http.Redirect(rw, r, to, http.StatusFound)
			return
		}
		io.WriteString(rw, "hola")
	})
	hop := func(to string) string { return "https://example.com/?a=" + url.QueryEscape(to) }
	for to, want := range map[string]error{
		"/fin":                                  nil,
		"https://a.example.com/":                nil,
		"http://a.example.com/":                 ErrURL,
		"ftp://a.example.com/":                  ErrURL,
		"https://example.com:22/":               ErrPort,
		"https://127.0.0.1/":                    ErrBlocked,
		"https://10.0.0.1/admin":                ErrBlocked,
		"https://100.100.100.100/":              ErrBlocked,
		"https://169.254.169.254/":              ErrBlocked,
		"https://[::1]/":                        ErrBlocked,
		"https://localhost/":                    ErrBlocked,
		"https://x.ts.net/":                     ErrBlocked,
		"//" + w.Listener.Addr().String() + "/": ErrBlocked,
	} {
		w.seen = nil
		resp, err := w.client(Options{}).Get(hop(to))
		if err == nil {
			resp.Body.Close()
		}
		if Reason(err) != want {
			t.Errorf("a %s: %v, quiero %v", to, err, want)
		}
		if want != nil && len(w.seen) != 1 {
			t.Errorf("a %s: %d peticiones", to, len(w.seen))
		}
	}
	// Fuera de los sitios permitidos no se sale tampoco redirigiendo.
	if _, err := w.client(Options{Hosts: []string{"example.com"}}).Get(hop("https://a.example.com/")); Reason(err) != ErrHost {
		t.Errorf("a un sitio no permitido: %v", err)
	}
	// Con UpgradeHTTP se sigue, pero por HTTPS.
	resp, err := w.client(Options{UpgradeHTTP: true}).Get(hop("http://a.example.com:80/x"))
	if err != nil {
		t.Fatalf("http → https: %v", err)
	}
	resp.Body.Close()
	if u := resp.Request.URL.String(); u != "https://a.example.com/x" || resp.TLS == nil {
		t.Errorf("http → https: %s", u)
	}
	// Un bucle se corta.
	loop := newWorld(t, func(rw http.ResponseWriter, r *http.Request) { http.Redirect(rw, r, "/", http.StatusFound) })
	if _, err := loop.client(Options{}).Get("https://example.com/"); Reason(err) != ErrRedirects || len(loop.seen) != MaxRedirects+1 {
		t.Errorf("bucle: %v tras %d peticiones", err, len(loop.seen))
	}
}

// Una clave que va en la cabecera es para el sitio al que se le pide, no para aquel al
// que redirija; tampoco en el segundo paso, donde net/http la vuelve a poner.
func TestRedirectKeepsSecrets(t *testing.T) {
	w := newWorld(t, func(rw http.ResponseWriter, r *http.Request) {
		switch r.Host + r.URL.Path {
		case "example.com/uno":
			http.Redirect(rw, r, "/dos", http.StatusTemporaryRedirect)
		case "example.com/dos":
			http.Redirect(rw, r, "https://a.example.com/tres", http.StatusTemporaryRedirect)
		case "a.example.com/tres":
			http.Redirect(rw, r, "https://a.example.com/cuatro", http.StatusTemporaryRedirect)
		case "a.example.com/cuatro":
			http.Redirect(rw, r, "https://example.com/fin", http.StatusTemporaryRedirect)
		}
	})
	req, _ := http.NewRequest("GET", "https://example.com/uno?q=privado", nil)
	req.Header.Set("X-Subscription-Token", "clave")
	req.Header.Set("Authorization", "Bearer clave")
	req.Header.Set("User-Agent", "prueba")
	req.Header.Set("If-None-Match", `"a"`)
	resp, err := w.client(Options{}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if len(w.seen) != 5 {
		t.Fatalf("%d peticiones", len(w.seen))
	}
	for i, r := range w.seen {
		secret := r.Header.Get("X-Subscription-Token") != "" && r.Header.Get("Authorization") != ""
		if at := r.Host + r.URL.Path; secret != (i < 2) {
			t.Errorf("%s: %v", at, r.Header)
		} else if i >= 2 && r.Header.Get("Referer") != "" {
			t.Errorf("%s sabe de dónde se viene: %s", at, r.Header.Get("Referer"))
		}
		if r.Header.Get("User-Agent") != "prueba" || r.Header.Get("If-None-Match") != `"a"` {
			t.Errorf("petición %d: %v", i, r.Header)
		}
	}
	// Lo que se envía tampoco cambia de sitio.
	w.seen = nil
	if _, err := w.client(Options{}).Post("https://example.com/dos", "text/plain", strings.NewReader("privado")); Reason(err) != ErrHost || len(w.seen) != 1 {
		t.Errorf("POST redirigido: %v, %d peticiones", err, len(w.seen))
	}
}

func TestMaxBody(t *testing.T) {
	big := bytes.Repeat([]byte("relleno "), 1<<10)
	w := newWorld(t, func(rw http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/gz" { // 64 MB que por la red son unos KB
			rw.Header().Set("Content-Encoding", "gzip")
			z := gzip.NewWriter(rw)
			for range 8 << 10 {
				if _, err := z.Write(big); err != nil {
					return
				}
			}
			z.Close()
			return
		}
		rw.Write(big)
	})
	read := func(path string, max int64) (int, error) {
		t.Helper()
		resp, err := w.client(Options{MaxBody: max}).Get("https://example.com" + path)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, err := io.ReadAll(resp.Body)
		return len(b), err
	}
	size := int64(len(big))
	if n, err := read("/", size); n != len(big) || err != nil {
		t.Errorf("justo lo que cabe: %d, %v", n, err)
	}
	if n, err := read("/", size-1); n != len(big)-1 || Reason(err) != ErrTooBig {
		t.Errorf("uno de más: %d, %v", n, err)
	}
	if n, err := read("/gz", 0); n != defaultMaxBody || Reason(err) != ErrTooBig {
		t.Errorf("comprimida: %d, %v", n, err)
	}
}

func TestLimits(t *testing.T) {
	stop := make(chan struct{})
	w := newWorld(t, func(rw http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/gotas" { // contesta enseguida y luego no acaba nunca
			rw.WriteHeader(200)
			rw.(http.Flusher).Flush()
		}
		<-stop
	})
	defer close(stop)
	c := w.client(Options{Timeout: 300 * time.Millisecond})
	if _, err := c.Get("https://example.com/"); Reason(err) != ErrTimeout {
		t.Errorf("no contesta: %v", err)
	}
	resp, err := c.Get("https://example.com/gotas")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadAll(resp.Body); Reason(err) != ErrTimeout {
		t.Errorf("no acaba: %v", err)
	}
	resp.Body.Close()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", "https://example.com/", nil)
	if _, err := w.client(Options{}).Do(req); Reason(err) != context.Canceled {
		t.Errorf("cancelada: %v", err)
	}

	if c := Client(Options{}); c.Timeout != defaultTimeout || c.Jar != nil {
		t.Errorf("por defecto: %+v", c)
	}
	// El proxy del entorno no cuenta.
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:1")
	if tr := Client(Options{}).Transport.(*guard).rt.(*http.Transport); tr.Proxy != nil {
		t.Error("usa un proxy")
	}
}

// El certificado se verifica siempre, aunque la configuración diga que no.
func TestCertificate(t *testing.T) {
	w := newWorld(t, func(http.ResponseWriter, *http.Request) {})
	if _, err := w.client(Options{TLS: &tls.Config{InsecureSkipVerify: true}}).Get("https://example.com/"); Reason(err) != ErrCert {
		t.Errorf("certificado de cualquiera: %v", err)
	}
	if _, err := w.client(Options{}).Get("https://otro.es/"); Reason(err) != ErrCert {
		t.Errorf("certificado de otro sitio: %v", err)
	}
}

// Local abre ese servidor, y nada más.
func TestLocal(t *testing.T) {
	serve := func() *httptest.Server {
		s := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
			if to := r.URL.Query().Get("a"); to != "" {
				http.Redirect(rw, r, to, http.StatusFound)
			}
		}))
		t.Cleanup(s.Close)
		return s
	}
	mine, other := serve(), serve()
	c := Client(Options{Hosts: []string{"api.ejemplo.es"}, Local: []string{mine.Listener.Addr().String()}})
	if _, err := c.Get(mine.URL); err != nil {
		t.Errorf("el del test: %v", err)
	}
	if _, err := c.Get(other.URL); Reason(err) != ErrURL {
		t.Errorf("otro: %v", err)
	}
	if _, err := c.Get(mine.URL + "/?a=" + other.URL); Reason(err) != ErrURL {
		t.Errorf("otro, redirigiendo: %v", err)
	}
	if _, err := Client(Options{}).Get(mine.URL); Reason(err) != ErrURL {
		t.Errorf("sin Local: %v", err)
	}
}

// Lo que se cuenta de un error no lleva la dirección ni la IP.
func TestReasonHidesAddress(t *testing.T) {
	_, err := Client(Options{Timeout: 5 * time.Second}).Get("https://127.0.0.1/privado?q=canario")
	if err == nil || !strings.Contains(err.Error(), "canario") {
		t.Fatalf("el de net/http ya no la lleva: %v", err)
	}
	if s := Reason(err).Error(); strings.Contains(s, "canario") || strings.Contains(s, "127.0.0.1") {
		t.Errorf("lleva la dirección: %s", s)
	}
	if Reason(nil) != nil || Reason(errors.New("dial tcp 10.0.0.1:443")) != ErrNoAnswer {
		t.Error("Reason")
	}
}
