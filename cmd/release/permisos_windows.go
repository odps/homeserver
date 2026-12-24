package main

import (
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strings"
)

// soloEstaCuenta quita los permisos heredados de dir y deja solo los de quien
// ejecuta esto, también para lo que se cree dentro. En Windows los modos 0600 de Go
// no hacen nada. La cuenta va por su SID: los nombres cambian con el idioma.
func soloEstaCuenta(dir string) error {
	u, err := user.Current()
	if err != nil {
		return err
	}
	icacls := filepath.Join(os.Getenv("SystemRoot"), "System32", "icacls.exe")
	out, err := exec.Command(icacls, dir, "/inheritance:r", "/grant:r", "*"+u.Uid+":(OI)(CI)F").CombinedOutput()
	if err != nil {
		return fmt.Errorf("icacls: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}
