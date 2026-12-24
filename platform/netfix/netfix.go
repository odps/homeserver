// Package netfix hace que la resolución DNS funcione en Android (Termux).
// Android no tiene /etc/resolv.conf y el resolvedor de Go sin cgo pregunta
// entonces a localhost:53, donde no hay nadie. Si falta ese fichero, usa, por este
// orden:
//
//  1. los servidores de $PREFIX/etc/resolv.conf, el de Termux;
//  2. si no hay ninguno, los de la variable HS_DNS: direcciones IP, con puerto si
//     no es el 53, separadas por comas («192.168.1.1, 127.0.0.1:5353»);
//  3. y sin ella, los de Google.
//
// Las consultas van sin cifrar: quien responda ve qué servidores se buscan.
//
// En Linux normal (Raspberry Pi, VPS) no hace nada.
//
// Basta con importarlo: import _ "homeserver/platform/netfix"
package netfix

import (
	"bufio"
	"context"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
)

// google es el último recurso, sin nada configurado.
var google = []string{"8.8.8.8:53", "8.8.4.4:53"}

func init() {
	if _, err := os.Stat("/etc/resolv.conf"); err == nil {
		return
	}
	servers := servers(filepath.Join(os.Getenv("PREFIX"), "etc", "resolv.conf"), os.Getenv("HS_DNS"))
	var next atomic.Uint32
	var d net.Dialer
	net.DefaultResolver = &net.Resolver{
		PreferGo: true,
		Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return d.DialContext(ctx, network, servers[int(next.Add(1))%len(servers)])
		},
	}
}

// servers devuelve los servidores DNS que se usan, como «ip:puerto».
func servers(resolvConf, env string) []string {
	if s := nameservers(resolvConf); len(s) > 0 {
		return s
	}
	if s := parseEnv(env); len(s) > 0 {
		return s
	}
	return google
}

func nameservers(path string) []string {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	var out []string
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if f := strings.Fields(sc.Text()); len(f) >= 2 && f[0] == "nameserver" && net.ParseIP(f[1]) != nil {
			out = append(out, net.JoinHostPort(f[1], "53"))
		}
	}
	return out
}

// parseEnv lee HS_DNS. Lo que no entiende lo dice en el log: quien la puso no
// quería acabar en los de Google sin enterarse.
func parseEnv(env string) []string {
	var out []string
	for _, s := range strings.FieldsFunc(env, func(r rune) bool { return r == ',' || r == ' ' }) {
		if ip, err := netip.ParseAddr(s); err == nil {
			out = append(out, netip.AddrPortFrom(ip, 53).String())
		} else if ap, err := netip.ParseAddrPort(s); err == nil && ap.Port() != 0 {
			out = append(out, ap.String())
		} else {
			slog.Warn("HS_DNS: no es una dirección IP y se ignora", "valor", s)
		}
	}
	return out
}
