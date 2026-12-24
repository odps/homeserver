package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"homeserver/platform/firma"
)

// verificar comprueba la firma y los ficheros de una release, de una carpeta o de
// GitHub, con las claves de este código.
func verificar(c *consola, run ejecutor, repo, que string) error {
	return verificarCon(c, run, repo, que, firma.PublicKeys())
}

func verificarCon(c *consola, run ejecutor, repo, que string, keys []firma.PublicKey) error {
	dir := que
	if st, err := os.Stat(que); err != nil || !st.IsDir() {
		if strings.HasPrefix(que, "-") || strings.ContainsAny(que, `/\`) {
			return fmt.Errorf("no existe la carpeta %s", que)
		}
		tmp, err := os.MkdirTemp("", "release-")
		if err != nil {
			return err
		}
		defer os.RemoveAll(tmp)
		args := []string{"release", "download", que, "--dir", tmp}
		if repo != "" {
			args = append(args, "--repo", repo)
		}
		if _, err := run("", nil, "gh", args...); err != nil {
			return err
		}
		dir = tmp
	}
	b, err := leerTope(filepath.Join(dir, firma.ManifestName), firma.MaxManifest)
	if errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("no tiene %s: es de antes de que hubiera firmas", firma.ManifestName)
	}
	if err != nil {
		return err
	}
	sig, err := leerTope(filepath.Join(dir, firma.SigName), 1024)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	var m *firma.Manifest
	if len(keys) == 0 {
		m, err = firma.Parse(b)
	} else {
		m, err = firma.Verify(b, sig, keys)
	}
	if err != nil {
		return err
	}
	if dir != que && m.Tag != que {
		return fmt.Errorf("%s es de otra release, %s", firma.ManifestName, m.Tag)
	}
	if err := comprobarFicheros(m, dir); err != nil {
		return err
	}
	if len(keys) == 0 {
		c.printf("%s: los ficheros son los de %s, pero la firma no se ha comprobado: %s no tiene claves todavía.\n", m.Tag, firma.ManifestName, rutaClaves)
		return nil
	}
	c.printf("%s: firma buena y ficheros intactos (%d).\n", m.Tag, len(m.Artifacts))
	return nil
}
