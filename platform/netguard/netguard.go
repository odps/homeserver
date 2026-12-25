// Package netguard es la salida a internet para direcciones que decide otro: la
// persona (un feed, un artículo, su servidor de correo) o un tercero (los enlaces y
// las redirecciones de lo que se descarga). Sin él, cualquiera con cuenta podría usar
// una app para llegar a lo que solo escucha en el móvil, a la red de casa o a los
// dispositivos de Tailscale.
//
// Client solo habla HTTPS por el 443, sin proxy ni cookies, con un plazo y un tamaño
// máximos, y comprueba cada redirección. La IP se mira al conectar, ya resuelto el
// nombre: no vale un dominio que apunte a la red local, ni uno que cambie de dirección
// entre que se comprueba y se usa. Dialer es solo esa última parte, para lo que no es
// HTTP (IMAP) o tiene ya su propio cliente.
//
// Lo que no puede saber: que una dirección IPv6 pública sea de un aparato de casa.
// Tampoco sirve para hablar con otra app del homeserver (/interno/…): eso va por
// 127.0.0.1 con env.SignInternal.
package netguard

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"syscall"
	"time"
)

// Lo que devuelve Reason. Ninguno lleva la dirección: se pueden registrar.
var (
	ErrURL       = errors.New("la dirección no es de una página web con https://")
	ErrBlocked   = errors.New("la dirección es de la red local, del propio equipo o especial")
	ErrPort      = errors.New("solo se conecta por el puerto normal de la web")
	ErrHost      = errors.New("sitio no permitido")
	ErrRedirects = errors.New("demasiadas redirecciones")
	ErrTooBig    = errors.New("la respuesta es demasiado grande")
	ErrCert      = errors.New("la conexión no es segura: el certificado no vale")
	ErrTimeout   = errors.New("no responde a tiempo")
	ErrNoAnswer  = errors.New("no se ha podido conectar")
)

// MaxRedirects son las redirecciones que se siguen.
const MaxRedirects = 4

const (
	defaultTimeout = 30 * time.Second
	defaultMaxBody = 8 << 20
)

// Options son los límites de un cliente. El valor cero es el más estricto para
// direcciones de cualquiera.
type Options struct {
	// Hosts son los únicos sitios a los que se conecta, también tras una redirección:
	// "api.kraken.com", solo ese; ".archive.org", ese y sus subdominios. Vacío:
	// cualquiera de fuera.
	Hosts []string
	// Timeout es para toda la petición, cuerpo incluido. 0: 30 segundos.
	Timeout time.Duration
	// MaxBody es lo que se lee de una respuesta, ya descomprimida; al pasarse, la
	// lectura da ErrTooBig con lo leído hasta ahí. 0: 8 MB.
	MaxBody int64
	// UpgradeHTTP sigue una redirección a http:// pidiéndola por https://. Sin él, no
	// se sigue.
	UpgradeHTTP bool
	// TLS es para un servidor que necesite algo especial. El certificado se verifica
	// siempre.
	TLS *tls.Config
	// Local son direcciones host:puerto de este equipo a las que sí se conecta, también
	// por http://. Solo para los tests, que ponen ahí su servidor.
	Local []string
}

// Client es el cliente con esos límites. Sus errores llevan la dirección que se pedía:
// se cuentan y se registran con Reason.
func Client(o Options) *http.Client {
	if o.Timeout <= 0 {
		o.Timeout = defaultTimeout
	}
	if o.MaxBody <= 0 {
		o.MaxBody = defaultMaxBody
	}
	conf := &tls.Config{}
	if o.TLS != nil {
		conf = o.TLS.Clone()
	}
	conf.InsecureSkipVerify = false
	conf.MinVersion = max(conf.MinVersion, tls.VersionTLS12)
	connect := max(10*time.Second, o.Timeout/6)
	g := &guard{Options: o, rt: &http.Transport{
		Proxy:                  nil, // un proxy resolvería él los nombres
		DialContext:            dialer(connect, o.Local).DialContext,
		TLSClientConfig:        conf,
		TLSHandshakeTimeout:    connect,
		ResponseHeaderTimeout:  o.Timeout * 2 / 3,
		MaxResponseHeaderBytes: 64 << 10,
		MaxIdleConns:           4,
		IdleConnTimeout:        time.Minute,
	}}
	return &http.Client{Timeout: o.Timeout, Transport: g, CheckRedirect: g.redirect}
}

// Dialer solo conecta con direcciones de fuera. El puerto lo decide quien llama.
func Dialer(timeout time.Duration) *net.Dialer { return dialer(timeout, nil) }

func dialer(timeout time.Duration, local []string) *net.Dialer {
	return &net.Dialer{Timeout: timeout, Control: func(_, address string, _ syscall.RawConn) error {
		if slices.Contains(local, address) {
			return nil
		}
		ap, err := netip.ParseAddrPort(address)
		if err != nil || blocked(ap.Addr()) {
			return ErrBlocked
		}
		return nil
	}}
}

// guard pone los límites a cada petición, la primera y las de las redirecciones.
type guard struct {
	Options
	rt http.RoundTripper
}

func (g *guard) RoundTrip(r *http.Request) (*http.Response, error) {
	if err := g.Check(r.URL); err != nil {
		if r.Body != nil {
			r.Body.Close()
		}
		return nil, err
	}
	resp, err := g.rt.RoundTrip(r)
	if err != nil {
		return nil, err
	}
	resp.Body = &capped{ReadCloser: resp.Body, left: g.MaxBody}
	return resp, nil
}

// Check mira, sin conectarse, si Client pediría esa dirección: para decirlo al
// guardarla. Que pase no quita que luego el nombre resuelva a la red local: eso se mira
// al conectar.
func (o Options) Check(u *url.URL) error {
	if u == nil || u.Host == "" || u.Opaque != "" || u.User != nil || (u.Scheme != "https" && u.Scheme != "http") {
		return ErrURL
	}
	if slices.Contains(o.Local, u.Host) {
		return nil
	}
	if u.Scheme != "https" {
		return ErrURL
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if ip, err := netip.ParseAddr(host); err == nil {
		if blocked(ip) {
			return ErrBlocked
		}
	} else if localName(host) {
		return ErrBlocked
	}
	if p := u.Port(); p != "" && p != "443" {
		return ErrPort
	}
	if len(o.Hosts) > 0 && !slices.ContainsFunc(o.Hosts, func(h string) bool {
		return host == strings.TrimPrefix(h, ".") || (strings.HasPrefix(h, ".") && strings.HasSuffix(host, h))
	}) {
		return ErrHost
	}
	return nil
}

// Lo que se manda a otro sitio cuando una redirección lleva a él.
var harmless = []string{"Accept", "Accept-Language", "If-Modified-Since", "If-None-Match", "Range", "User-Agent"}

// redirect prepara el paso siguiente; si la dirección vale, lo mira RoundTrip.
func (g *guard) redirect(req *http.Request, via []*http.Request) error {
	if len(via) > MaxRedirects {
		return ErrRedirects
	}
	if g.UpgradeHTTP && req.URL.Scheme == "http" {
		req.URL.Scheme = "https"
		req.URL.Host = strings.TrimSuffix(req.URL.Host, ":80")
	}
	// Fuera del sitio al que se pidió no van ni las claves que net/http no conoce como
	// tales (X-…), ni la dirección de la que se viene, ni el cuerpo. Se mira todo el
	// camino y no solo el paso anterior: net/http vuelve a poner en cada paso las
	// cabeceras de la primera petición.
	first := via[0].URL.Host
	if !strings.EqualFold(req.URL.Host, first) ||
		slices.ContainsFunc(via, func(r *http.Request) bool { return !strings.EqualFold(r.URL.Host, first) }) {
		if req.Body != nil && req.Body != http.NoBody {
			return ErrHost
		}
		for k := range req.Header {
			if !slices.Contains(harmless, k) {
				delete(req.Header, k)
			}
		}
	}
	return nil
}

// capped corta el cuerpo de una respuesta.
type capped struct {
	io.ReadCloser
	left int64
	over bool
}

func (c *capped) Read(p []byte) (int, error) {
	if c.over {
		return 0, ErrTooBig
	}
	if int64(len(p)) > c.left+1 { // uno de más, para saber si se pasa
		p = p[:c.left+1]
	}
	n, err := c.ReadCloser.Read(p)
	if int64(n) > c.left {
		n, c.over, err = int(c.left), true, ErrTooBig
	}
	c.left -= int64(n)
	return n, err
}

// Nombres que solo existen en una red local (o en una que no es internet).
var localSuffixes = []string{".localhost", ".local", ".localdomain", ".lan", ".home", ".internal", ".intranet", ".corp", ".home.arpa", ".onion", ".ts.net"}

func localName(host string) bool {
	return !strings.Contains(host, ".") || slices.ContainsFunc(localSuffixes, func(s string) bool { return strings.HasSuffix(host, s) })
}

// Rangos a los que no se conecta, además de los que marca netip (privados, el propio
// equipo, enlace local, multicast).
var special = prefixes(
	"0.0.0.0/8",       // «esta red»
	"100.64.0.0/10",   // CGNAT: Tailscale y otros dispositivos
	"192.0.0.0/24",    // asignaciones especiales
	"192.0.2.0/24",    // documentación
	"192.88.99.0/24",  // pasarelas 6to4
	"198.18.0.0/15",   // pruebas de red
	"198.51.100.0/24", // documentación
	"203.0.113.0/24",  // documentación
	"240.0.0.0/4",     // reservada (y difusión)
	"2001::/23",       // asignaciones especiales; con Teredo, que lleva dentro una IPv4
	"2001:db8::/32",   // documentación
	"2002::/16",       // 6to4: lleva dentro una IPv4
	"3fff::/20",       // documentación
)

// Las direcciones IPv6 de internet. Lo de fuera no lo es, o lleva dentro una IPv4
// cualquiera: NAT64 (64:ff9b::/96 y 64:ff9b:1::/48), ::a.b.c.d, ::ffff:0:a.b.c.d,
// site-local… Lo que solo tenga IPv4 en una red con NAT64 se alcanza por su IPv4.
var global6 = netip.MustParsePrefix("2000::/3")

func prefixes(list ...string) []netip.Prefix {
	out := make([]netip.Prefix, len(list))
	for i, s := range list {
		out[i] = netip.MustParsePrefix(s)
	}
	return out
}

// blocked dice si una IP es de la red local, del propio equipo o especial.
func blocked(ip netip.Addr) bool {
	ip = ip.Unmap().WithZone("")
	return !ip.IsValid() || ip.IsUnspecified() || ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsMulticast() ||
		(ip.Is6() && !global6.Contains(ip)) ||
		slices.ContainsFunc(special, func(p netip.Prefix) bool { return p.Contains(ip) })
}

// Reason es el motivo de un error de Client, o de leer su respuesta, sin la dirección
// que se pedía ni la IP a la que resolvía: uno de los errores de este paquete o
// context.Canceled, si se ha cancelado desde fuera.
func Reason(err error) error {
	if err == nil {
		return nil
	}
	for _, e := range []error{ErrURL, ErrBlocked, ErrPort, ErrHost, ErrRedirects, ErrTooBig} {
		if errors.Is(err, e) {
			return e
		}
	}
	var cert *tls.CertificateVerificationError
	var ne net.Error
	switch {
	case errors.As(err, &cert):
		return ErrCert
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &ne) && ne.Timeout():
		return ErrTimeout
	case errors.Is(err, context.Canceled):
		return context.Canceled
	}
	return ErrNoAnswer
}
