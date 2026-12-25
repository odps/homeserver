// Command iconos hace los iconos en PNG de una app a partir de su icon.svg: los pide
// Android para instalarla. Se ejecuta a mano al cambiar un icono, en el PC, con el Chrome
// o el Edge que haya, y los PNG se guardan en el repositorio.
//
//	go run ./platform/ui/iconos apps/gastos apps/casa …
package main

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"image"
	"image/draw"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
)

const window = 512

// Los tres del manifiesto (ui.ServeManifest). El que se recorta con la forma del
// lanzador va a sangre, con el dibujo dentro del círculo que nunca se corta.
var outputs = []struct {
	file  string
	size  int // del PNG
	draw  int // del dibujo, centrado
	bleed bool
}{
	{"icon-192.png", 192, 192, false},
	{"icon-512.png", 512, 512, false},
	{"icon-maskable.png", 512, 440, true},
}

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "uso: go run ./platform/ui/iconos apps/<app> …")
		os.Exit(2)
	}
	for _, app := range os.Args[1:] {
		if err := icons(filepath.Join(app, "web", "static")); err != nil {
			fmt.Fprintf(os.Stderr, "%s: %v\n", app, err)
			os.Exit(1)
		}
	}
}

func icons(dir string) error {
	svg, err := os.ReadFile(filepath.Join(dir, "icon.svg"))
	if err != nil {
		return err
	}
	// El fondo del dibujo es su primer <rect>.
	fill := regexp.MustCompile(`<rect[^>]*fill="(#[0-9a-fA-F]{6})"`).FindSubmatch(svg)
	if fill == nil {
		return errors.New("icon.svg no empieza por un <rect> con su color")
	}
	for _, o := range outputs {
		background := "transparent"
		if o.bleed {
			background = string(fill[1])
		}
		b, err := render(svg, background, o.size, o.draw)
		if err != nil {
			return fmt.Errorf("%s: %w", o.file, err)
		}
		if err := os.WriteFile(filepath.Join(dir, o.file), b, 0o644); err != nil {
			return err
		}
	}
	return nil
}

func render(svg []byte, background string, size, drawn int) ([]byte, error) {
	browser, err := findBrowser()
	if err != nil {
		return nil, err
	}
	tmp, err := os.MkdirTemp("", "iconos")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)
	page := filepath.Join(tmp, "icono.html")
	shot := filepath.Join(tmp, "icono.png")
	html := fmt.Sprintf(`<!doctype html><body style="margin:0"><div style="width:%dpx;height:%[1]dpx;display:grid;place-items:center;background:%s"><img width="%d" height="%[3]d" src="data:image/svg+xml;base64,%s">`,
		size, background, drawn, base64.StdEncoding.EncodeToString(svg))
	if err := os.WriteFile(page, []byte(html), 0o600); err != nil {
		return nil, err
	}
	out, err := exec.Command(browser, "--headless", "--disable-gpu", "--hide-scrollbars", "--force-device-scale-factor=1",
		"--user-data-dir="+filepath.Join(tmp, "perfil"), "--default-background-color=00000000",
		fmt.Sprintf("--window-size=%d,%[1]d", window), "--screenshot="+shot, "file:///"+filepath.ToSlash(page)).CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("el navegador: %w\n%s", err, out)
	}
	f, err := os.Open(shot)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	full, err := png.Decode(f)
	if err != nil {
		return nil, err
	}
	icon := image.NewNRGBA(image.Rect(0, 0, size, size))
	draw.Draw(icon, icon.Bounds(), full, full.Bounds().Min, draw.Src)
	var b bytes.Buffer
	err = (&png.Encoder{CompressionLevel: png.BestCompression}).Encode(&b, icon)
	return b.Bytes(), err
}

func findBrowser() (string, error) {
	for _, p := range []string{"google-chrome", "chromium", "chrome", "msedge",
		`C:\Program Files\Google\Chrome\Application\chrome.exe`, `C:\Program Files (x86)\Microsoft\Edge\Application\msedge.exe`,
		"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome"} {
		if found, err := exec.LookPath(p); err == nil {
			return found, nil
		}
	}
	return "", errors.New("hace falta Chrome o Edge")
}
