package updater

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	"homeserver/platform/firma"
)

const bootstrapPath = "../../deploy/termux/bootstrap.sh"

var clavesBootstrap = regexp.MustCompile(`(?m)^claves="(.*)"$`)

// bootstrap.sh lleva las mismas claves que el updater. Si no, un móvil nuevo no
// podría instalar nada, o instalaría sin comprobar.
func TestBootstrapMismasClaves(t *testing.T) {
	b, err := os.ReadFile(bootstrapPath)
	if err != nil {
		t.Fatal(err)
	}
	m := clavesBootstrap.FindAllStringSubmatch(string(b), -1)
	if len(m) != 1 {
		t.Fatalf("%d líneas claves=\"…\" en bootstrap.sh", len(m))
	}
	var want []string
	for _, k := range firma.PublicKeys() {
		want = append(want, k.Encode())
	}
	if m[0][1] != strings.Join(want, " ") {
		t.Fatalf("bootstrap.sh lleva claves=%q y platform/firma %q", m[0][1], want)
	}
}

// bootstrap.sh entero, con órdenes de mentira en lugar de las de Termux: la primera
// versión solo se instala si está firmada.
func TestBootstrap(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("necesita un sistema Unix")
	}
	for _, c := range []string{"sh", "openssl", "sha256sum", "tar", "mktemp"} {
		if _, err := exec.LookPath(c); err != nil {
			t.Skip(err)
		}
	}
	script, err := os.ReadFile(bootstrapPath)
	if err != nil {
		t.Fatal(err)
	}
	const paquete = "homeserver_android_arm64.tar.gz"
	k1, k2, otra := nuevaClave("actual"), nuevaClave("siguiente"), nuevaClave("actual")
	// Como los de build.sh: un binario y los demás, enlaces a él.
	paqueteCon := func(hs string) []byte {
		return tgz(t, map[string]string{"VERSION": tag1 + "\n", "apps.json": "{}", "builds.json": "{}", "bin/hs": hs, "bin/updater": "-> hs", "bin/gateway": "-> hs"})
	}
	pkg, alterado := paqueteCon("x"), paqueteCon("y")
	suma := func(b []byte) string { s := sha256.Sum256(b); return hex.EncodeToString(s[:]) }
	lista, err := (&firma.Manifest{Format: firma.Format, Tag: tag1, Commit: strings.Repeat("a", 40), Created: time.Now(),
		Artifacts: []firma.Artifact{
			{Name: "homeserver_linux_arm64.tar.gz", SHA256: suma(alterado), Size: 1},
			{Name: paquete, SHA256: suma(pkg), Size: int64(len(pkg))},
		}}).Encode()
	if err != nil {
		t.Fatal(err)
	}
	// Una firma de la misma clave, pero no de una release.
	sinContexto, err := k1.priv.Sign(nil, lista, &ed25519.Options{})
	if err != nil {
		t.Fatal(err)
	}
	claves := k1.pub.Encode() + " " + k2.pub.Encode()

	for name, c := range map[string]struct {
		claves string
		pkg    []byte
		sums   string
		sig    []byte
		por    string // vacío: no se instala
		quiere string
	}{
		"sin claves":                 {pkg: pkg, sums: suma(pkg), por: porChecksums, quiere: "no se comprueba ninguna firma"},
		"sin claves, otro paquete":   {pkg: alterado, sums: suma(pkg), quiere: "FAILED"},
		"firmada":                    {claves: claves, pkg: pkg, sig: firma.Sign(lista, k1.priv), por: porFirma},
		"firmada con la siguiente":   {claves: claves, pkg: pkg, sig: firma.Sign(lista, k2.priv), por: porFirma},
		"sin firmar":                 {claves: claves, pkg: pkg, sums: suma(pkg), quiere: "no está firmada"},
		"con otra clave":             {claves: claves, pkg: pkg, sig: firma.Sign(lista, otra.priv), quiere: "La firma de la release no es válida"},
		"firma de otra cosa":         {claves: claves, pkg: pkg, sig: sinContexto, quiere: "La firma de la release no es válida"},
		"paquete alterado":           {claves: claves, pkg: alterado, sums: suma(alterado), sig: firma.Sign(lista, k1.priv), quiere: "no es el de la release firmada"},
		"clave mal copiada en el sh": {claves: "abc", pkg: pkg, sig: firma.Sign(lista, k1.priv), quiere: "La firma de la release no es válida"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			prefix, home, web, bin := filepath.Join(dir, "usr"), filepath.Join(dir, "home"), filepath.Join(dir, "web"), filepath.Join(dir, "bin")
			escribe(t, filepath.Join(prefix, "etc", "profile.d", "start-services.sh"), "")
			for _, s := range []string{"postgres", "homeserver-updater", "netwatch", "tailscale_web", "gateway"} {
				escribe(t, filepath.Join(prefix, "var", "service", s, "supervise", "ok"), "")
			}
			os.MkdirAll(home, 0o700)
			escribe(t, filepath.Join(web, paquete), string(c.pkg))
			escribe(t, filepath.Join(web, "checksums.txt"), c.sums+"  "+paquete+"\n")
			if c.sig != nil {
				escribe(t, filepath.Join(web, firma.ManifestName), string(lista))
				escribe(t, filepath.Join(web, firma.SigName), string(c.sig))
			}
			for name, body := range map[string]string{
				"initdb": `mkdir -p "$2" && echo 18 > "$2/PG_VERSION"`,
				"psql":   "echo 1",
				"curl":   `cp "` + web + `/${4##*/}" "$3"`, // curl -fsSL -o <fichero> <url>
				"pkg":    ":", "createdb": ":", "pg_isready": ":", "sv-enable": ":",
			} {
				p := filepath.Join(bin, name)
				escribe(t, p, "#!/bin/sh\n"+body+"\n")
				os.Chmod(p, 0o755)
			}
			sh := filepath.Join(dir, "bootstrap.sh")
			escribe(t, sh, clavesBootstrap.ReplaceAllLiteralString(string(script), `claves="`+c.claves+`"`))
			cmd := exec.Command("sh", sh, "dueno/repo")
			cmd.Env = append(os.Environ(), "PREFIX="+prefix, "HOME="+home, "PATH="+bin+":"+os.Getenv("PATH"))
			out, err := cmd.CombinedOutput()
			if (err == nil) != (c.por != "") || !strings.Contains(string(out), c.quiere) {
				t.Fatalf("%v:\n%s", err, out)
			}

			u := newUpdater(config{SrvDir: filepath.Join(home, "srv")}, logger())
			if c.por == "" {
				if u.currentTag() != "" || len(u.instaladas()) != 0 {
					t.Fatalf("instala %q", u.instaladas())
				}
				return
			}
			if r := u.recibo(tag1); u.currentTag() != tag1 || r.Por != c.por || r.SHA256 != suma(pkg) {
				t.Fatalf("activa %q, recibo %+v\n%s", u.currentTag(), r, out)
			}
			// El servicio ejecuta current/bin/updater.
			link := u.path("current", "bin", "updater")
			if b, err := os.ReadFile(link); err != nil || string(b) != "x" {
				t.Fatalf("%s: %q %v", link, b, err)
			}
			if to, err := os.Readlink(link); err != nil || to != "hs" {
				t.Fatalf("no es un enlace a hs: %q %v", to, err)
			}
		})
	}
}
