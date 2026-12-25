package entreno

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"homeserver/platform/app"
	"homeserver/platform/netguard"
	"homeserver/platform/statefile"
	"homeserver/platform/version"
)

// Imágenes de las fichas: se bajan de wger o de free-exercise-db la primera
// vez que se ven y se guardan en el móvil (DATA_DIR/imagenes). Así la web no
// carga nada de fuera (la CSP no lo deja) y esas webs no saben cuándo se mira
// una ficha.

var imageLimits = netguard.Options{Hosts: []string{"wger.de", "raw.githubusercontent.com"}, Timeout: 20 * time.Second, MaxBody: 3 << 20}

type imageCache struct {
	dir    string
	opts   netguard.Options
	client *http.Client
	mu     sync.Mutex // una descarga a la vez
}

// newImageCache las guarda en dir, la carpeta de la app.
func newImageCache(dir string) *imageCache { return newImageCacheWith(dir, imageLimits) }

func newImageCacheWith(dir string, o netguard.Options) *imageCache {
	return &imageCache{dir: filepath.Join(dir, "imagenes"), opts: o, client: netguard.Client(o)}
}

var imageTypes = map[string]string{".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".gif": "image/gif", ".webp": "image/webp"}

// get devuelve la ruta local de la imagen, bajándola si hace falta.
func (c *imageCache) get(raw string) (string, string, error) {
	u, err := url.Parse(raw)
	if err != nil || c.opts.Check(u) != nil {
		return "", "", errors.New("imagen de un sitio no permitido")
	}
	ext := strings.ToLower(filepath.Ext(u.Path))
	ctype, ok := imageTypes[ext]
	if !ok {
		return "", "", errors.New("tipo de imagen no permitido")
	}
	sum := sha256.Sum256([]byte(raw))
	path := filepath.Join(c.dir, hex.EncodeToString(sum[:12])+ext)
	if _, err := os.Stat(path); err == nil {
		return path, ctype, nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, err := os.Stat(path); err == nil {
		return path, ctype, nil
	}
	req, _ := http.NewRequest("GET", raw, nil)
	req.Header.Set("User-Agent", version.UserAgent)
	resp, err := c.client.Do(req)
	if err != nil {
		// Sin la dirección, que dice qué ejercicio se estaba mirando.
		return "", "", fmt.Errorf("no se ha podido bajar la imagen: %w", netguard.Reason(err))
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.HasPrefix(resp.Header.Get("Content-Type"), "image/") {
		return "", "", errors.New("la imagen no está disponible")
	}
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", "", fmt.Errorf("no se ha podido bajar la imagen: %w", netguard.Reason(err))
	}
	return path, ctype, statefile.Write(path, b)
}

// imagePage sirve la imagen n de la ficha de un ejercicio.
func (w *web) imagePage(rw http.ResponseWriter, r *http.Request, _ app.Identity) {
	e, ok := lookup(r.PathValue("key"))
	n, err := strconv.Atoi(r.PathValue("n"))
	if !ok || err != nil || n < 0 {
		w.NotFound(rw, r)
		return
	}
	imgs := details(e).Images
	if n >= len(imgs) {
		w.NotFound(rw, r)
		return
	}
	path, ctype, err := w.images.get(imgs[n].URL)
	if err != nil {
		w.svc.log.Warn("imagen de una ficha", "err", err)
		http.Error(rw, "La imagen no está disponible ahora.", http.StatusBadGateway)
		return
	}
	f, err := os.Open(path)
	if err != nil {
		w.NotFound(rw, r)
		return
	}
	defer f.Close()
	rw.Header().Set("Content-Type", ctype)
	rw.Header().Set("Cache-Control", "private, max-age=2592000")
	rw.Header().Set("X-Content-Type-Options", "nosniff")
	io.Copy(rw, f)
}
