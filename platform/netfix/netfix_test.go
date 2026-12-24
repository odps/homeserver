package netfix

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestServers(t *testing.T) {
	file := func(content string) string {
		path := filepath.Join(t.TempDir(), "resolv.conf")
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	termux := file("# comentario\nnameserver 192.0.2.1\nnameserver 2001:db8::1\nnameserver nada\noptions timeout:1\n")
	missing := filepath.Join(t.TempDir(), "no-existe")
	for _, c := range []struct {
		name, resolvConf, env string
		want                  []string
	}{
		{"el fichero de Termux manda", termux, "192.0.2.9", []string{"192.0.2.1:53", "[2001:db8::1]:53"}},
		{"sin fichero, HS_DNS", missing, "192.0.2.9, 127.0.0.1:5353,2001:db8::9 [2001:db8::9]:54",
			[]string{"192.0.2.9:53", "127.0.0.1:5353", "[2001:db8::9]:53", "[2001:db8::9]:54"}},
		{"un fichero sin servidores no cuenta", file("search lan\n"), "192.0.2.9", []string{"192.0.2.9:53"}},
		{"lo que no es una IP se ignora", missing, "dns.example, 192.0.2.9, 192.0.2.8:0", []string{"192.0.2.9:53"}},
		{"sin nada, los de siempre", missing, "", []string{"8.8.8.8:53", "8.8.4.4:53"}},
		{"si nada vale, los de siempre", missing, "dns.example", []string{"8.8.8.8:53", "8.8.4.4:53"}},
	} {
		if got := servers(c.resolvConf, c.env); !slices.Equal(got, c.want) {
			t.Errorf("%s: %v, esperaba %v", c.name, got, c.want)
		}
	}
}
