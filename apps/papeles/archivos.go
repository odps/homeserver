package papeles

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"homeserver/platform/app"
	"homeserver/platform/seal"
	"homeserver/platform/statefile"
)

// Archivos de los documentos: escaneos, fotos y PDF. Son lo más delicado de
// la app, así que:
//   - Se leen en memoria con límite (web.go), nunca pasan por un temporal en
//     claro.
//   - Las imágenes se vuelven a codificar (imagen.go): sin EXIF, con
//     miniatura. Los PDF se guardan tal cual (se comprueba la firma %PDF-).
//   - Se guardan cifrados (platform/seal) en DATA_DIR/archivos/<id>, con el id
//     en el contexto: un fichero no se descifra como si fuera otro.
//   - Solo se sirven a su dueño, sin caché. No salen nunca por MCP.

const (
	maxFile     = 15 << 20 // por archivo
	maxUpload   = 20 << 20 // entre todos los de una subida (max_upload_mb en apps.json)
	maxDocFiles = 10       // por documento
	maxFileName = 120
)

const (
	typePDF  = "application/pdf"
	typeJPEG = "image/jpeg"
)

// Lo que puede leer la persona de un archivo que no vale.
var (
	errNoFile    = app.Bad("Elige un archivo.")
	errTooBig    = app.Bad("El archivo pasa de 15 MB.")
	errTooBigAll = app.Bad("Entre todos pasan de 20 MB: súbelos en varias veces.")
	errFileType  = app.Bad("Solo se admiten PDF y fotos en JPEG, PNG o WebP.")
	errHEIC      = app.Bad("Las fotos HEIC (las del iPhone) no se admiten: cámbialas a JPEG en Ajustes > Cámara > Formatos > «Más compatible», o sube una captura.")
	errEmptyFile = app.Bad("El archivo está vacío.")
	errTooMany   = app.Bad("Este documento ya tiene 10 archivos: borra alguno antes.")
	errOtherDoc  = app.Bad("Ese archivo ya está en otro documento.")
)

// fileStore guarda el contenido cifrado en un directorio.
type fileStore struct {
	dir string
	box *seal.Box
}

func newFileStore(dataDir string, box *seal.Box) *fileStore {
	return &fileStore{dir: filepath.Join(dataDir, "archivos"), box: box}
}

func (f *fileStore) path(id int64, mini bool) string {
	name := strconv.FormatInt(id, 10)
	if mini {
		name += ".mini"
	}
	return filepath.Join(f.dir, name)
}

func fileContext(id int64, mini bool) string {
	c := "papeles/archivo/" + strconv.FormatInt(id, 10)
	if mini {
		c += "/mini"
	}
	return c
}

func (f *fileStore) write(id int64, mini bool, b []byte) error {
	return statefile.Write(f.path(id, mini), f.box.Seal(fileContext(id, mini), b))
}

func (f *fileStore) read(id int64, mini bool) ([]byte, error) {
	b, err := os.ReadFile(f.path(id, mini))
	if err != nil {
		return nil, err
	}
	return f.box.Open(fileContext(id, mini), b)
}

func (f *fileStore) remove(id int64) {
	os.Remove(f.path(id, false))
	os.Remove(f.path(id, true))
}

// ---- Comprobar y preparar lo subido ----

// sniff dice qué es el fichero por sus primeros bytes (no por el nombre ni
// por lo que diga el navegador).
func sniff(b []byte) (string, error) {
	switch {
	case bytes.HasPrefix(b, []byte("%PDF-")):
		return typePDF, nil
	case bytes.HasPrefix(b, []byte{0xFF, 0xD8, 0xFF}):
		return typeJPEG, nil
	case bytes.HasPrefix(b, []byte("\x89PNG\r\n\x1a\n")):
		return "image/png", nil
	case len(b) >= 12 && string(b[:4]) == "RIFF" && string(b[8:12]) == "WEBP":
		return "image/webp", nil
	case isHEIC(b):
		return "", errHEIC
	}
	return "", errFileType
}

// isHEIC reconoce HEIC/HEIF (y AVIF): una caja «ftyp» con su marca.
func isHEIC(b []byte) bool {
	if len(b) < 12 || string(b[4:8]) != "ftyp" {
		return false
	}
	switch string(b[8:12]) {
	case "heic", "heix", "hevc", "hevx", "heim", "heis", "mif1", "msf1", "avif":
		return true
	}
	return false
}

// prepare comprueba lo subido y devuelve los metadatos, el contenido que se
// guarda y la miniatura (nil para los PDF).
func prepare(ctx context.Context, name string, raw []byte) (fileMeta, []byte, []byte, error) {
	if len(raw) == 0 {
		return fileMeta{}, nil, nil, errEmptyFile
	}
	if len(raw) > maxFile {
		return fileMeta{}, nil, nil, errTooBig
	}
	kind, err := sniff(raw)
	if err != nil {
		return fileMeta{}, nil, nil, err
	}
	if kind == typePDF {
		m := fileMeta{Name: cleanName(name, ".pdf"), Type: typePDF, Size: len(raw)}
		return m, raw, nil, nil
	}
	full, thumb, w, h, err := reencodeTurn(ctx, raw, kind)
	if err != nil {
		return fileMeta{}, nil, nil, err
	}
	m := fileMeta{Name: cleanName(name, ".jpg"), Type: typeJPEG, Size: len(full), Mini: true, W: w, H: h}
	return m, full, thumb, nil
}

// cleanName deja el nombre original legible y sin rutas, con la extensión
// de lo que se guarda.
func cleanName(name, ext string) string {
	name = strings.ReplaceAll(name, "\\", "/")
	name = path.Base(name)
	name = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || r == '"' || r == '/' {
			return -1
		}
		return r
	}, name)
	name = strings.TrimSpace(strings.TrimSuffix(name, path.Ext(name)))
	if name == "" || name == "." {
		name = "archivo"
	}
	if utf8.RuneCountInString(name) > maxFileName-len(ext) {
		name = string([]rune(name)[:maxFileName-len(ext)])
	}
	return name + ext
}

// ---- Guardar, leer y borrar ----

// addFile guarda un archivo en un documento de la persona. uid es el id que le ha puesto quien
// lo sube, para no guardarlo dos veces si repite; vacío, uno nuevo.
func (s *service) addFile(ctx context.Context, owner string, docID int64, uid, name string, raw []byte) (int64, error) {
	meta, content, thumb, err := prepare(ctx, name, raw)
	if err != nil {
		return 0, err
	}
	sealed, err := s.store.box.SealJSON(sealFile, meta)
	if err != nil {
		return 0, err
	}
	// El fichero se escribe antes que la fila, con el id ya pedido: así el cerrojo no espera al
	// disco. Si no se guarda la fila, se borra; si se corta al confirmar, no se sabe, y se queda:
	// peor que un fichero de más es una fila sin el suyo.
	var id int64
	if err := s.store.db.QueryRow(ctx, `SELECT nextval('files_id_seq')`).Scan(&id); err != nil {
		return 0, err
	}
	saved := false
	defer func() {
		if !saved {
			s.files.remove(id)
		}
	}()
	if err := s.files.write(id, false, content); err != nil {
		return 0, err
	}
	if thumb != nil {
		if err := s.files.write(id, true, thumb); err != nil {
			return 0, err
		}
	}
	var old int64 // el que ya estaba con ese uid
	err = s.write(ctx, owner, func(ctx context.Context, st store) error {
		old, saved = 0, false
		if _, err := st.doc(ctx, owner, docID); err != nil {
			return err
		}
		if uid != "" {
			switch f, err := st.fileByUID(ctx, owner, uid); {
			case err == nil && f.DocID != docID:
				return errOtherDoc
			case err == nil:
				old = f.ID
				return nil
			case !errors.Is(err, app.ErrNotFound):
				return err
			}
		}
		if err := st.addFile(ctx, owner, docID, id, uid, sealed); err != nil {
			return err
		}
		saved = true
		return nil
	})
	if err != nil {
		return 0, err
	}
	if old != 0 {
		return old, nil
	}
	return id, nil
}

// fileContent es el contenido (o la miniatura) de un archivo de la persona.
func (s *service) fileContent(ctx context.Context, owner string, id int64, mini bool) (fileMeta, []byte, error) {
	m, err := s.store.file(ctx, owner, id)
	if err != nil {
		return m, nil, err
	}
	b, err := s.readFile(m, mini)
	return m, b, err
}

func (s *service) readFile(m fileMeta, mini bool) ([]byte, error) {
	if mini && !m.Mini {
		return nil, app.ErrNotFound
	}
	return s.files.read(m.ID, mini)
}

// deleteFile borra un archivo de la persona, también del disco. Devuelve el
// documento al que pertenecía.
func (s *service) deleteFile(ctx context.Context, owner string, id int64) (int64, error) {
	var docID int64
	err := s.write(ctx, owner, func(ctx context.Context, st store) (err error) {
		docID, err = st.deleteFile(ctx, owner, id)
		return err
	})
	if err != nil {
		return 0, err
	}
	s.files.remove(id)
	return docID, nil
}
