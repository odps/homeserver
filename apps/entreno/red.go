package entreno

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"syscall"
	"time"
)

// Salidas a internet (imágenes de las fichas y Open Food Facts) con las reglas
// de apps/leer/fetch.go, hasta que haya un paquete común:
//   - solo HTTPS por el puerto 443, también tras las redirecciones (pocas);
//   - nunca con la red local, el propio móvil, Tailscale ni direcciones
//     especiales: se mira la IP a la que de verdad se conecta, ya resuelto el
//     nombre;
//   - sin proxy, sin cookies y con un plazo para todo.

const maxRedirects = 3

var (
	errNotHTTPS  = errors.New("solo se conecta por HTTPS")
	errBlocked   = errors.New("dirección de la red local o especial")
	errRedirects = errors.New("demasiadas redirecciones")
)

// Rangos a los que nunca se conecta, además de los que ya marca netip
// (privados, loopback, enlace local, multicast).
var blockedNets = func() []netip.Prefix {
	var out []netip.Prefix
	for _, s := range []string{
		"0.0.0.0/8",       // «esta red»
		"100.64.0.0/10",   // CGNAT: Tailscale y otros dispositivos
		"192.0.0.0/24",    // asignaciones especiales
		"192.0.2.0/24",    // documentación
		"198.18.0.0/15",   // pruebas de red
		"198.51.100.0/24", // documentación
		"203.0.113.0/24",  // documentación
		"240.0.0.0/4",     // reservada (y difusión)
		"64:ff9b::/96",    // NAT64: llevaría a cualquier IPv4
		"64:ff9b:1::/48",
		"2001:db8::/32", // documentación
		"2002::/16",     // 6to4
		"fec0::/10",     // site-local antigua
	} {
		out = append(out, netip.MustParsePrefix(s))
	}
	return out
}()

// blockedIP dice si una IP es de la red local, del propio equipo o especial.
func blockedIP(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsValid() || ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsInterfaceLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified() {
		return true
	}
	for _, p := range blockedNets {
		if p.Contains(ip) {
			return true
		}
	}
	return false
}

// dialCheck mira la IP a la que se va a conectar de verdad: así no vale un
// dominio que apunte a la red local.
func dialCheck(address string) error {
	ap, err := netip.ParseAddrPort(address)
	if err != nil || blockedIP(ap.Addr()) {
		return errBlocked
	}
	return nil
}

// httpsTarget comprueba una dirección antes de pedirla.
func httpsTarget(u *url.URL) error {
	if u.Scheme != "https" || u.Host == "" || u.User != nil || (u.Port() != "" && u.Port() != "443") {
		return errNotHTTPS
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return errBlocked
	}
	return nil
}

// httpsOnly pasa cada petición (la primera y las de las redirecciones) por
// httpsTarget.
type httpsOnly struct{ rt http.RoundTripper }

func (h httpsOnly) RoundTrip(r *http.Request) (*http.Response, error) {
	if err := httpsTarget(r.URL); err != nil {
		return nil, err
	}
	return h.rt.RoundTrip(r)
}

func limitRedirects(_ *http.Request, via []*http.Request) error {
	if len(via) > maxRedirects {
		return errRedirects
	}
	return nil
}

// newSafeClient es un cliente con esas reglas y ese plazo para toda la
// petición, cuerpo incluido.
func newSafeClient(timeout time.Duration) *http.Client {
	d := &net.Dialer{Timeout: 10 * time.Second, Control: func(_, address string, _ syscall.RawConn) error { return dialCheck(address) }}
	return safeClient(timeout, d.DialContext)
}

func safeClient(timeout time.Duration, dial func(context.Context, string, string) (net.Conn, error)) *http.Client {
	return &http.Client{
		Timeout:       timeout,
		CheckRedirect: limitRedirects,
		Transport: httpsOnly{&http.Transport{
			Proxy:                  nil,
			DialContext:            dial,
			TLSHandshakeTimeout:    10 * time.Second,
			ResponseHeaderTimeout:  15 * time.Second,
			MaxIdleConns:           4,
			IdleConnTimeout:        60 * time.Second,
			MaxResponseHeaderBytes: 64 << 10,
		}},
	}
}
