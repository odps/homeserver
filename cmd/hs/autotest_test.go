package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"

	"homeserver/internal/updater"
)

// Como lo llama «updater comprobar»: cada programa, por su enlace, dice su nombre y su
// versión y termina bien. No hay nada en el entorno, ni una base de datos: si alguno
// intentara arrancar de verdad, daría un error o no acabaría.
func TestSelfTest(t *testing.T) {
	names := []string{"nadie"}
	for name := range apps {
		names = append(names, name)
	}
	for name := range services {
		names = append(names, name)
	}
	bin := release(t, "v20260101.000000-abcdef0")
	ext := ""
	if runtime.GOOS == "windows" {
		ext = ".exe"
	}
	for _, name := range names {
		link := filepath.Join(bin, name+ext)
		if os.Symlink("hs"+ext, link) != nil { // un Windows que no deja crearlos
			if err := os.Link(filepath.Join(bin, "hs"+ext), link); err != nil {
				t.Fatal(err)
			}
		}
		cmd := exec.Command(filepath.Join(bin, name), updater.Autotest)
		home := t.TempDir()
		cmd.Dir, cmd.Env = home, []string{"HS_TEST=hs", "HOME=" + home, "USERPROFILE=" + home, "SYSTEMROOT=" + os.Getenv("SYSTEMROOT")}
		out, err := cmd.CombinedOutput()
		if name == "nadie" {
			if err == nil {
				t.Errorf("arranca uno que no existe: %s", out)
			}
			continue
		}
		if want := name + " v20260101.000000-abcdef0\n"; err != nil || string(out) != want {
			t.Errorf("%s: %v %q, quiero %q", name, err, out, want)
		}
		if left, _ := os.ReadDir(home); len(left) != 0 {
			t.Errorf("%s ha escrito %v", name, left)
		}
	}
}
