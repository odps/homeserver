package version

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// En otro proceso, el del test: dice su versión y termina.
func TestMain(m *testing.M) {
	if os.Getenv("HS_VERSION_TEST") == "1" {
		os.Stdout.WriteString(Version)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// release crea <dir>/releases/<tag> como la deja el updater: bin/hs, un enlace
// bin/hola y, fuera, current.
func release(t *testing.T, version string) (dir, bin string) {
	t.Helper()
	dir = t.TempDir()
	bin = filepath.Join(dir, "releases", "v1", "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "hs"), []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "..", "VERSION"), []byte(version), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir, bin
}

func link(t *testing.T, to, from string) {
	t.Helper()
	if err := os.Symlink(to, from); err != nil {
		t.Skip("este sistema no deja crear enlaces:", err)
	}
}

func TestOfRelease(t *testing.T) {
	const tag = "v20260101.000000-abcdef0"
	dir, bin := release(t, tag+"\n") // como lo escribe deploy/build.sh
	if got := ofRelease(filepath.Join(bin, "hs")); got != tag {
		t.Fatalf("directo: %q", got)
	}
	// Fuera de una carpeta bin, un VERSION no cuenta.
	other := filepath.Join(dir, "releases", "v1", "otra")
	os.Mkdir(other, 0o755)
	os.WriteFile(filepath.Join(other, "hs"), []byte("x"), 0o755)
	if got := ofRelease(filepath.Join(other, "hs")); got != dev {
		t.Errorf("fuera de bin: %q", got)
	}
	if got := ofRelease(filepath.Join(bin, "no-existe")); got != dev {
		t.Errorf("sin ejecutable: %q", got)
	}
	for _, bad := range []string{"", "\n", "dos líneas\naquí", "v1\nv2", "con espacio", strings.Repeat("v", maxTag+1), strings.Repeat("v", maxTag) + " y más", "v\x00"} {
		_, bin := release(t, bad)
		if got := ofRelease(filepath.Join(bin, "hs")); got != dev {
			t.Errorf("VERSION %q: %q", bad, got)
		}
	}
	os.Remove(filepath.Join(bin, "..", "VERSION"))
	if got := ofRelease(filepath.Join(bin, "hs")); got != dev {
		t.Errorf("sin VERSION: %q", got)
	}
}

// Como arranca en el móvil: current → releases/<tag>, y bin/<app> → hs. Vale el
// VERSION de la release de verdad, no uno que haya junto a un enlace.
func TestOfReleaseThroughLinks(t *testing.T) {
	dir, bin := release(t, "v1")
	link(t, "hs", filepath.Join(bin, "hola"))
	link(t, filepath.Join("releases", "v1"), filepath.Join(dir, "current"))
	if got := ofRelease(filepath.Join(dir, "current", "bin", "hola")); got != "v1" {
		t.Fatalf("por current: %q", got)
	}
	out := filepath.Join(dir, "fuera", "bin")
	os.MkdirAll(out, 0o755)
	os.WriteFile(filepath.Join(dir, "fuera", "VERSION"), []byte("otra"), 0o644)
	link(t, filepath.Join(bin, "hs"), filepath.Join(out, "hs"))
	if got := ofRelease(filepath.Join(out, "hs")); got != "v1" {
		t.Fatalf("con un enlace de fuera: %q", got)
	}
}

// Version, en un proceso de verdad: el binario de este test, copiado a una release.
func TestVersionOfProcess(t *testing.T) {
	if Version != dev {
		t.Fatalf("en los tests: %q", Version)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	const tag = "v20260101.000000-abcdef0"
	_, bin := release(t, tag+"\n")
	hs := filepath.Join(bin, "hs")
	if runtime.GOOS == "windows" {
		hs += ".exe"
	}
	if err := os.WriteFile(hs, b, 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(hs)
	cmd.Env = append(os.Environ(), "HS_VERSION_TEST=1")
	if out, err := cmd.CombinedOutput(); err != nil || string(out) != tag {
		t.Fatalf("%q, %v", out, err)
	}
}
