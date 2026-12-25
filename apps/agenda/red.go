package agenda

import (
	"errors"
	"net"
	"net/netip"
	"syscall"
	"time"
)

// El servidor de correo lo escribe la persona: sin límites, cualquiera con
// cuenta podría usar la agenda para tantear los puertos del móvil, de la red
// de casa o de Tailscale. Solo se admite IMAP con TLS por el 993 y fuera de la
// red local.

const imapPort = 993

const portMessage = "Solo se admite IMAP con TLS por el puerto 993: desconecta la cuenta y vuelve a añadirla con ese puerto."

var errLocalAddr = errors.New("dirección de la red local")

// Rangos a los que nunca se conecta, además de los que ya marca netip
// (privados, el propio equipo, enlace local, multicast).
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
	ip = ip.Unmap().WithZone("")
	if !ip.IsValid() || ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsMulticast() || ip.IsUnspecified() {
		return true
	}
	for _, p := range blockedNets {
		if p.Contains(ip) {
			return true
		}
	}
	return false
}

// outsideDialer solo conecta con direcciones de fuera. Mira la IP a la que se
// va a conectar de verdad, ya resuelto el nombre: no vale un dominio que
// apunte a la red local.
func outsideDialer(timeout time.Duration) *net.Dialer {
	return &net.Dialer{Timeout: timeout, Control: func(_, address string, _ syscall.RawConn) error {
		ap, err := netip.ParseAddrPort(address)
		if err != nil || blockedIP(ap.Addr()) {
			return errLocalAddr
		}
		return nil
	}}
}
