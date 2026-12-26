package libros

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"image"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// bombPNG es un PNG diminuto que declara ese tamaño.
func bombPNG(w, h uint32) []byte {
	b := append([]byte(nil), pngPixel...)
	binary.BigEndian.PutUint32(b[16:], w)
	binary.BigEndian.PutUint32(b[20:], h)
	binary.BigEndian.PutUint32(b[29:], crc32.ChecksumIEEE(b[12:29]))
	return b
}

// allocated dice cuántos bytes se piden mientras corre f.
func allocated(f func()) uint64 {
	var a, b runtime.MemStats
	runtime.ReadMemStats(&a)
	f()
	runtime.ReadMemStats(&b)
	return b.TotalAlloc - a.TotalAlloc
}

func TestImageBombs(t *testing.T) {
	// 100 megapíxeles: sin tope, 400 MB (bastante para notarlo sin tumbar el test).
	bomb := bombPNG(10_000, 10_000)
	if cfg, _, err := image.DecodeConfig(bytes.NewReader(bomb)); err != nil || cfg.Width != 10_000 {
		t.Fatalf("la bomba no es un PNG válido: %v", err)
	}
	used := allocated(func() {
		if blankCover(t.Context(), bomb) {
			t.Error("la bomba cuenta como portada en blanco")
		}
		if _, err := shrinkImage(t.Context(), bomb, 360); !errors.Is(err, errImageHuge) {
			t.Errorf("shrinkImage: %v", err)
		}
		if coverPixels(bomb) != 0 {
			t.Error("la bomba pasa por portada con más resolución")
		}
	})
	if used > 5<<20 {
		t.Errorf("rechazar la bomba pide %d MB", used>>20)
	}
	for _, d := range [][2]uint32{{1 << 31, 1 << 31}, {1 << 30, 1}, {1, 12_001}, {4001, 4000}} {
		if _, err := measure(bombPNG(d[0], d[1])); err == nil {
			t.Errorf("acepta %d×%d", d[0], d[1])
		}
	}
	if _, err := measure(bombPNG(4000, 4000)); err != nil {
		t.Errorf("rechaza 16 megapíxeles: %v", err)
	}

	// Al subirla: el libro entra, sin portada; al cambiarla, se explica.
	h := newHarness(t)
	put := func(id string, data []byte) *http.Response {
		req, _ := http.NewRequest("PUT", h.srv.URL+"/api/books/"+id+"/cover", bytes.NewReader(data))
		h.identify(req)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}
	b := uploadBook(t, h, "a.epub", map[string]any{"title": "x"})
	if resp := put(itoa(b.ID), bomb); resp.StatusCode != http.StatusBadRequest {
		t.Errorf("cambiar la portada por una bomba: %d", resp.StatusCode)
	}
	if data, _ := os.ReadFile(h.files.coverPath(b)); !bytes.Equal(data, pngPixel) {
		t.Error("la bomba ha sustituido a la portada")
	}

	// De una web de fuera: ni se descodifica, ni se guarda, ni llega al navegador.
	// Con relleno, para que pase de 300 KB y toque reducirla.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write(append(bombPNG(10_000, 10_000), make([]byte, 400<<10)...))
	}))
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	dir := t.TempDir()
	cc, _ := newCoverCache(dir, newCatalog(catalogURLs{}, []string{u.Hostname()}, true, slog.New(slog.DiscardHandler)))
	rec := httptest.NewRecorder()
	cc.serve(rec, httptest.NewRequest("GET", "/", nil), srv.URL+"/c.png")
	if files, _ := os.ReadDir(dir); rec.Code != http.StatusNotFound || len(files) != 0 {
		t.Errorf("portada bomba de fuera: %d, %d ficheros guardados", rec.Code, len(files))
	}
}

// Solo una imagen descodificada a la vez, también mientras se usa.
func TestOneImageAtATime(t *testing.T) {
	img := bigCover(t)
	var now, most atomic.Int32
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			err := withImage(t.Context(), img, func(image.Image) {
				most.Store(max(most.Load(), now.Add(1)))
				time.Sleep(5 * time.Millisecond)
				now.Add(-1)
			})
			if err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if most.Load() != 1 {
		t.Errorf("%d imágenes a la vez", most.Load())
	}
}

func writeZip(t *testing.T, fill func(*zip.Writer)) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "x.zip")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	z := zip.NewWriter(f)
	fill(z)
	if err := errors.Join(z.Close(), f.Close()); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestZipLimits(t *testing.T) {
	entries := func(n, nameLen int) string {
		return writeZip(t, func(z *zip.Writer) {
			w, _ := z.Create("mimetype")
			io.WriteString(w, "application/epub+zip")
			for i := range n - 1 {
				z.CreateRaw(&zip.FileHeader{Name: fmt.Sprintf("%0*d", nameLen, i)})
			}
		})
	}
	if got, err := zipFormat(entries(maxZipEntries, 6), "epub"); got != "epub" {
		t.Errorf("rechaza un EPUB de %d entradas: %v", maxZipEntries, err)
	}
	if _, err := zipFormat(entries(maxZipEntries+1, 6), "epub"); err != errZipIndex {
		t.Errorf("demasiadas entradas: %v", err)
	}
	// Un índice enorme se deja de leer al llegar al tope.
	big := entries(400_000, 6)
	used := allocated(func() {
		if _, err := openBookZip(big); err != errZipIndex {
			t.Errorf("índice enorme: %v", err)
		}
		if m := readEPUBMeta(big); m.Title != "" {
			t.Errorf("lee los metadatos: %+v", m)
		}
	})
	if used > 80<<20 {
		t.Errorf("abrir el índice enorme pide %d MB", used>>20)
	}
}

// Dentro del EPUB, lo que pasa de su tope descomprimido no se usa.
func TestEPUBEntryLimits(t *testing.T) {
	epub := func(title string, cover []byte) string {
		return writeZip(t, func(z *zip.Writer) {
			for _, e := range []struct{ name, data string }{
				{"META-INF/container.xml", `<container><rootfiles><rootfile full-path="p.opf"/></rootfiles></container>`},
				{"p.opf", `<package><metadata><title>` + title + `</title></metadata><manifest><item id="c" href="c.png" media-type="image/png" properties="cover-image"/></manifest></package>`},
				{"c.png", string(cover)},
			} {
				w, _ := z.Create(e.name)
				io.WriteString(w, e.data)
			}
		})
	}
	if m := readEPUBMeta(epub("T", pngPixel)); m.Title != "T" || m.cover == nil {
		t.Fatalf("EPUB normal: %+v", m)
	}
	huge := append(append([]byte(nil), pngPixel...), make([]byte, 100<<20)...)
	path := epub("T", huge)
	if st, _ := os.Stat(path); st.Size() > 1<<20 {
		t.Fatalf("la bomba ocupa %d", st.Size())
	}
	used := allocated(func() {
		if m := readEPUBMeta(path); m.Title != "T" || m.cover != nil {
			t.Errorf("portada de 100 MB: %d bytes", len(m.cover))
		}
	})
	if used > 40<<20 {
		t.Errorf("leer la portada bomba pide %d MB", used>>20)
	}
	if m := readEPUBMeta(epub(strings.Repeat("a", 2<<20), pngPixel)); m.Title != "" {
		t.Error("lee un OPF de 2 MB")
	}
}

// Recortar una descripción de 1 MB no puede tardar minutos.
func TestCleanLongText(t *testing.T) {
	start := time.Now()
	if got := clean(strings.Repeat("ñ", 500_000), 20_000); len(got) != 40_000 {
		t.Errorf("recorte: %d bytes", len(got))
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Errorf("tarda %s", d)
	}
}

// Una subida cortada es cosa de quien sube, no un error interno.
func TestInterruptedTransfer(t *testing.T) {
	f, _ := newFiles(t.TempDir())
	_, err := f.receive(io.MultiReader(strings.NewReader("%PDF-"), brokenReader{}), maxBookBytes)
	if !errors.As(err, new(badRequest)) || strings.Contains(err.Error(), "reset") {
		t.Errorf("transferencia cortada: %v", err)
	}
	if left, _ := os.ReadDir(filepath.Join(f.dir, "tmp")); len(left) != 0 {
		t.Error("queda el temporal")
	}
}

type brokenReader struct{}

func (brokenReader) Read([]byte) (int, error) { return 0, errors.New("connection reset by peer") }
