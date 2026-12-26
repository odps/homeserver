package app

import (
	"bytes"
	"log/slog"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"homeserver/platform/proxykey"
)

func writeEnv(t *testing.T, text string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "x.env")
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// En una unidad, el fichero se lee como datos; la misma app, sola, lo carga con sh. Lo que
// se admite tiene que dar lo mismo, y lo demás, un error que no enseñe lo que pone.
func TestReadEnv(t *testing.T) {
	good := []string{
		"",
		"DATABASE_URL='postgres://gastos:a+b%20c@127.0.0.1:5432/homeserver?sslmode=disable&x=1'\n",
		"DATABASE_URL=postgres://gastos:a_b-c@127.0.0.1:5432/homeserver?sslmode=disable",
		"# comentario = 'raro' $(x) `y`\n\nA=1\nB='dos palabras'\nA=2\n",
		"VACIA=\nVACIA2=''\n_x9='$HOME `id` \\ \" # ; & | ñ\t.'\n",
		"A=a=b,c@d:e/f.g+h%i?j_k-l\n",
	}
	const secret = "canario"
	bad := []string{
		"A=$HOME" + secret, "A=`id`" + secret, "A=a\\" + secret, "A=a&" + secret, `A="` + secret + `"`, "A=a " + secret, "A= " + secret, " A=" + secret,
		"A =" + secret, "A=" + secret + "\r\n", "\ufeffA=" + secret, "A='" + secret, "A='a'" + secret + "'b'", "A='a'b", "A='", "A=~/" + secret, "A=a;" + secret,
		"A=(" + secret + ")", "A=#" + secret, "A=*" + secret, "A=ñ" + secret, "A='" + secret + "\x00'", "A='" + secret + "\nB=b'", "A='" + secret + "' # nota",
		secret, "export A=" + secret, "1A=" + secret, "A-B=" + secret, "=" + secret, "Ñ=" + secret, "A+=" + secret, "# nota " + secret + "\r",
	}
	sh, _ := exec.LookPath("sh")
	for _, text := range good {
		path := writeEnv(t, text)
		got, err := ReadEnv(path)
		if err != nil {
			t.Errorf("%q: %v", text, err)
			continue
		}
		if sh == "" {
			continue
		}
		want := map[string]string{}
		for k := range got {
			out, err := exec.Command(sh, "-c", `set -a; . "$1"; set +a; printf %s "$`+k+`"`, "sh", filepath.ToSlash(path)).Output()
			if err != nil {
				t.Fatalf("%q, con sh: %v", text, err)
			}
			want[k] = string(out)
		}
		if !maps.Equal(got, want) {
			t.Errorf("%q: %q, y sh lee %q", text, got, want)
		}
	}
	for _, text := range bad {
		text = "BIEN=1\n" + text
		if got, err := ReadEnv(writeEnv(t, text)); err == nil {
			t.Errorf("%q: lo admite: %q", text, got)
		} else if strings.Contains(err.Error(), secret) || !strings.Contains(err.Error(), "x.env, línea 2") {
			t.Errorf("%q: %v", text, err)
		}
	}
	if _, err := ReadEnv(filepath.Join(t.TempDir(), "no")); !os.IsNotExist(err) {
		t.Errorf("sin fichero: %v", err)
	}
}

// Cada app de una unidad ve lo suyo y lo que es del proceso, pero nunca la base de datos,
// el puerto ni la carpeta del proceso, que serían los de otra.
func TestMemberConfig(t *testing.T) {
	process := func(k string) string {
		return map[string]string{"DATABASE_URL": "la del proceso", "ADDR": "la del proceso", "DATA_DIR": "la del proceso",
			"PREFIX": "/usr", "TZ": "UTC", proxykey.EnvFile: "/env/proxy.key"}[k]
	}
	a := Member{Name: "a", Addr: "127.0.0.1:1", DataDir: "/data/a",
		EnvFile: writeEnv(t, "DATABASE_URL='la de a'\nSOLO_A=1\nTZ=\nADDR=0.0.0.0:80\nDATA_DIR=/otra\n"+proxykey.EnvFile+"=/otra.key\n")}
	b := Member{Name: "b", Addr: "127.0.0.1:2", DataDir: "/data/b", EnvFile: writeEnv(t, "DATABASE_URL='la de b'\n")}
	for _, c := range []struct {
		m    Member
		want map[string]string
	}{
		{a, map[string]string{"DATABASE_URL": "la de a", "ADDR": "127.0.0.1:1", "DATA_DIR": "/data/a", "SOLO_A": "1", "PREFIX": "/usr", "TZ": "", proxykey.EnvFile: "/env/proxy.key", "NADA": ""}},
		{b, map[string]string{"DATABASE_URL": "la de b", "ADDR": "127.0.0.1:2", "DATA_DIR": "/data/b", "SOLO_A": "", "PREFIX": "/usr", "TZ": "UTC", proxykey.EnvFile: "/env/proxy.key"}},
	} {
		conf, err := c.m.conf(process)
		if err != nil {
			t.Fatal(err)
		}
		for k, want := range c.want {
			if got := conf(k); got != want {
				t.Errorf("%s: %s = %q, quiero %q", c.m.Name, k, got, want)
			}
		}
	}
	// Sin la suya no arranca, aunque el proceso tenga otra.
	for _, text := range []string{"", "DATABASE_URL=\n", "OTRA=1\n"} {
		b.EnvFile = writeEnv(t, text)
		if _, err := b.conf(process); err == nil || !strings.Contains(err.Error(), "falta DATABASE_URL") {
			t.Errorf("%q: %v", text, err)
		}
	}
}

func TestSafe(t *testing.T) {
	var buf logBuffer
	log := testLog(&buf)
	if !Safe(log, "bien", func() {}) || buf.String() != "" {
		t.Error("lo que va bien")
	}
	if Safe(log, "mal", func() { panic(bytes.ErrTooLarge) }) {
		t.Error("un pánico no puede darse por bueno")
	}
	if s := buf.String(); !strings.Contains(s, "tarea=mal") || !strings.Contains(s, "config_test.go:") || strings.Contains(s, bytes.ErrTooLarge.Error()) {
		t.Errorf("log: %s", s)
	}
}

func testLog(b *logBuffer) *slog.Logger { return slog.New(slog.NewTextHandler(b, nil)) }
