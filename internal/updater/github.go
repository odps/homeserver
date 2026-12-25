package updater

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"homeserver/platform/firma"
)

const (
	maxPaquete = 300 << 20
	// reservaDisco es lo que tiene que sobrar tras descargar el paquete y extraer
	// otro tanto; reservaExtraer, lo que no se llega a gastar pase lo que pase:
	// PostgreSQL vive en el mismo disco.
	reservaDisco   = 500 << 20
	reservaExtraer = 200 << 20

	plazoConsulta = time.Minute
	plazoPaquete  = 30 * time.Minute
)

type release struct {
	Tag    string  `json:"tag_name"`
	Assets []asset `json:"assets"`
}

type asset struct {
	Name string `json:"name"`
	URL  string `json:"browser_download_url"`
	// Solo para saber si los han cambiado (huella).
	Size    int64  `json:"size"`
	Updated string `json:"updated_at"`
}

// huella cambia cuando cambian los ficheros de la release.
func (r *release) huella() string {
	h := sha256.New()
	for _, a := range r.Assets {
		fmt.Fprintf(h, "%s|%d|%s\n", a.Name, a.Size, a.Updated)
	}
	return hex.EncodeToString(h.Sum(nil)[:8])
}

func (r *release) asset(name string) (asset, error) {
	for _, a := range r.Assets {
		if a.Name == name {
			return a, nil
		}
	}
	return asset{}, fmt.Errorf("la release %s no tiene %s", r.Tag, name)
}

// latest consulta la última release. Usa ETag: las respuestas 304 no gastan
// cuota de la API de GitHub.
func (u *updater) latest(ctx context.Context) (*release, error) {
	ctx, cancel := context.WithTimeout(ctx, plazoConsulta)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", "https://api.github.com/repos/"+u.cfg.Repo+"/releases/latest", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	if u.etag != "" {
		req.Header.Set("If-None-Match", u.etag)
	}
	u.auth(req)
	resp, err := u.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusNotModified:
		return u.last, nil
	case http.StatusNotFound:
		return nil, nil // todavía no hay releases
	case http.StatusOK:
	default:
		return nil, fmt.Errorf("GitHub respondió %s", resp.Status)
	}
	var r release
	if err := json.NewDecoder(resp.Body).Decode(&r); err != nil {
		return nil, err
	}
	u.etag, u.last = resp.Header.Get("ETag"), &r
	return &r, nil
}

func (u *updater) auth(req *http.Request) {
	if u.cfg.Token != "" {
		req.Header.Set("Authorization", "Bearer "+u.cfg.Token)
	}
}

// paquete es lo que hay que descargar, ya comprobado de quién viene.
type paquete struct {
	URL    string
	Size   int64 // 0 si no se sabe
	SHA256 string
	Por    string // porFirma o porChecksums
}

// recibo queda dentro de cada release instalada: qué paquete es y cómo se
// comprobó. Las de updaters anteriores no lo tienen; se comprobaron con
// checksums.txt.
type recibo struct {
	Por    string `json:"por"`
	SHA256 string `json:"sha256"`
}

const (
	ficheroRecibo = "verificada.json"
	porFirma      = "firma"
	porChecksums  = "checksums"
)

func (u *updater) recibo(tag string) recibo {
	var r recibo
	if b, err := os.ReadFile(u.path("releases", tag, ficheroRecibo)); err == nil {
		json.Unmarshal(b, &r)
	}
	return r
}

// verifica decide si la release se puede instalar y con qué paquete. Con claves
// públicas en el binario exige la firma; sin ellas (la transición) se fía de
// checksums.txt, que sale del mismo sitio que el paquete.
func (u *updater) verifica(ctx context.Context, r *release) (paquete, error) {
	if len(u.claves) > 0 {
		return u.verificaFirma(ctx, r)
	}
	pkg, err := r.asset(assetName())
	if err != nil {
		return paquete{}, err
	}
	sums, err := r.asset("checksums.txt")
	if err != nil {
		return paquete{}, err
	}
	b, err := u.get(ctx, sums.URL, firma.MaxManifest)
	if err != nil {
		return paquete{}, err
	}
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) == 2 && strings.TrimPrefix(f[1], "*") == pkg.Name {
			return paquete{URL: pkg.URL, SHA256: f[0], Por: porChecksums}, nil
		}
	}
	return paquete{}, fmt.Errorf("checksums.txt no incluye %s", pkg.Name)
}

func (u *updater) verificaFirma(ctx context.Context, r *release) (paquete, error) {
	// Una firma vale para siempre, así que quien entre en GitHub podría volver a
	// publicar una release antigua con sus fallos: solo se va hacia delante.
	actual, suelo := u.currentTag(), u.estado().Suelo
	for _, t := range []string{actual, suelo} {
		if t != "" && firma.CompareTags(r.Tag, t) <= 0 {
			return paquete{}, rechaza("antigua", "no es más nueva que %s; para volver a una anterior, en el móvil: updater volver", t)
		}
	}
	list, err := r.asset(firma.ManifestName)
	if err != nil {
		return paquete{}, rechaza("firma", "%w: no tiene %s", firma.ErrUnsigned, firma.ManifestName)
	}
	sig, err := r.asset(firma.SigName)
	if err != nil {
		return paquete{}, rechaza("firma", "%w: no tiene %s", firma.ErrUnsigned, firma.SigName)
	}
	pkg, err := r.asset(assetName())
	if err != nil {
		return paquete{}, err
	}
	b, err := u.get(ctx, list.URL, firma.MaxManifest)
	if err != nil {
		return paquete{}, err
	}
	s, err := u.get(ctx, sig.URL, 1<<10)
	if err != nil {
		return paquete{}, err
	}
	m, err := firma.Verify(b, s, u.claves)
	if err != nil {
		return paquete{}, rechaza("firma", "%w", err)
	}
	if m.Tag != r.Tag {
		return paquete{}, rechaza("firma", "la firma es de otra release, %s", m.Tag)
	}
	if actual != "" && m.MinFrom != "" && firma.CompareTags(actual, m.MinFrom) < 0 {
		return paquete{}, rechaza("min_from", "hay que pasar antes por %s o una posterior", m.MinFrom)
	}
	for _, a := range m.Artifacts {
		if a.Name == pkg.Name {
			return paquete{URL: pkg.URL, Size: a.Size, SHA256: a.SHA256, Por: porFirma}, nil
		}
	}
	return paquete{}, rechaza("firma", "%s no incluye %s", firma.ManifestName, pkg.Name)
}

// fetch deja la release comprobada y extraída en releases/<tag>. Lo que hay ahí
// siempre se ha comprobado antes: se extrae aparte y se le cambia el nombre.
func (u *updater) fetch(ctx context.Context, r *release) error {
	dir := u.path("releases", r.Tag)
	// Con su lista ilegible (se fue la luz al extraerla) hay que volver a bajarla.
	lista, err := os.ReadFile(filepath.Join(dir, "apps.json"))
	descargada := err == nil && json.Valid(lista)
	if descargada && len(u.claves) == 0 {
		return nil
	}
	p, err := u.verifica(ctx, r)
	if err != nil {
		return err
	}
	b, _ := json.Marshal(recibo{Por: p.Por, SHA256: p.SHA256})
	if descargada && u.recibo(r.Tag).SHA256 == p.SHA256 {
		_, err := writeFile(filepath.Join(dir, ficheroRecibo), string(b), 0o600)
		return err
	}

	tmp, err := u.descarga(ctx, p.URL, u.cfg.SrvDir, p.Size, p.SHA256)
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	staging := dir + ".tmp"
	if err := u.extrae(tmp, staging); err != nil {
		return err
	}
	if _, err := writeFile(filepath.Join(staging, ficheroRecibo), string(b), 0o600); err != nil {
		return err
	}
	// Solo queda algo aquí si se descargó sin firma y no era lo firmado.
	if err := os.RemoveAll(dir); err != nil {
		return err
	}
	return renombra(staging, dir)
}

// extrae deja en dir el contenido del paquete, o nada.
func (u *updater) extrae(pkg io.Reader, dir string) error {
	if err := os.RemoveAll(dir); err != nil {
		return err
	}
	libre, err := u.libre(u.cfg.SrvDir)
	if err != nil {
		return err
	}
	if libre <= reservaExtraer {
		return fmt.Errorf("no hay sitio en el disco: quedan %d MB", libre>>20)
	}
	if err := extract(pkg, dir, min(maxDescomprimido, libre-reservaExtraer)); err != nil {
		os.RemoveAll(dir)
		return err
	}
	return nil
}

// descarga baja url a un fichero temporal en dir y comprueba su SHA-256. Un corte
// se arregla empezando de cero en el siguiente intento. Quien llama cierra y borra
// el fichero, que queda abierto por el principio.
func (u *updater) descarga(ctx context.Context, url, dir string, size int64, sum string) (_ *os.File, err error) {
	// Los que dejó a medias un updater que murió; con el cerrojo, no hay otros.
	viejos, _ := filepath.Glob(filepath.Join(dir, "download-*"))
	for _, v := range viejos {
		os.Remove(v)
	}
	ctx, cancel := context.WithTimeout(ctx, plazoPaquete)
	defer cancel()
	resp, err := u.pide(ctx, url)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	mide := max(size, resp.ContentLength)
	if mide <= 0 {
		mide = maxPaquete
	}
	if mide > maxPaquete {
		return nil, rechaza("paquete", "el paquete mide %d MB y el máximo son %d", mide>>20, maxPaquete>>20)
	}
	libre, err := u.libre(dir)
	if err != nil {
		return nil, err
	}
	if hace := 2*mide + reservaDisco; libre < hace {
		return nil, fmt.Errorf("no hay sitio en el disco: quedan %d MB y hacen falta %d", libre>>20, hace>>20)
	}

	tmp, err := os.CreateTemp(dir, "download-*")
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			tmp.Close()
			os.Remove(tmp.Name())
		}
	}()
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(tmp, h), io.LimitReader(resp.Body, mide+1))
	if err != nil {
		return nil, fmt.Errorf("descargar %s: %w", url, err)
	}
	if n > mide || size > 0 && n != size {
		return nil, rechaza("paquete", "el paquete no mide lo que dice la release: %d bytes, esperaba %d", n, mide)
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != sum {
		return nil, rechaza("paquete", "el paquete no es el de la release: checksum %s, esperaba %s", got, sum)
	}
	_, err = tmp.Seek(0, io.SeekStart)
	return tmp, err
}

// get baja un fichero pequeño.
func (u *updater) get(ctx context.Context, url string, limit int64) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, plazoConsulta)
	defer cancel()
	resp, err := u.pide(ctx, url)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err == nil && int64(len(b)) > limit {
		err = fmt.Errorf("%s mide más de %d bytes", url, limit)
	}
	return b, err
}

func (u *updater) pide(ctx context.Context, url string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return nil, err
	}
	u.auth(req)
	resp, err := u.http.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, fmt.Errorf("descargar %s: %s", url, resp.Status)
	}
	return resp, nil
}
