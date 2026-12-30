package papeles

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"homeserver/platform/app"
	"homeserver/platform/seal"
)

// store guarda los documentos cifrados (platform/seal). Cada consulta filtra
// por el dueño. Hay pocos cientos de documentos por persona: los filtros y el
// orden se hacen en Go, después de descifrar.
type store struct {
	db interface { // el pool o, dentro de una escritura, su transacción
		Begin(ctx context.Context) (pgx.Tx, error)
		Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
		Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
		QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	}
	box *seal.Box
}

// in es el store dentro de una transacción. Usar allí el pool sería esperarse a sí misma: la
// app solo tiene dos conexiones.
func (s store) in(tx pgx.Tx) store { return store{tx, s.box} }

// Contextos de cifrado: lo de una tabla no se descifra como otra.
const (
	sealDoc  = "papeles/docs"
	sealFile = "papeles/files"
)

const selectDocs = `SELECT d.id, d.uid::text, d.rev, d.sealed, d.created_at, d.updated_at,
	(SELECT count(*) FROM files f WHERE f.doc_id = d.id AND f.owner = $1)
	FROM docs d WHERE d.owner = $1`

func (s store) scanDoc(r pgx.CollectableRow) (doc, error) {
	var d doc
	var sealed []byte
	if err := r.Scan(&d.ID, &d.UID, &d.Rev, &sealed, &d.Created, &d.Updated, &d.Files); err != nil {
		return doc{}, err
	}
	if err := s.box.OpenJSON(sealDoc, sealed, &d); err != nil {
		return doc{}, err
	}
	return d, nil
}

// docs son todos los documentos de la persona con cuántos archivos tiene
// cada uno, sin ordenar.
func (s store) docs(ctx context.Context, owner string) ([]doc, error) {
	rows, _ := s.db.Query(ctx, selectDocs, owner)
	return pgx.CollectRows(rows, s.scanDoc)
}

// owners son quienes tienen documentos, o los han borrado hace poco: para la tarea que manda
// las caducidades a la Agenda, que también tiene que saber que ya no hay ninguna.
func (s store) owners(ctx context.Context) ([]string, error) {
	rows, _ := s.db.Query(ctx, `SELECT owner FROM docs UNION SELECT owner FROM changes ORDER BY 1`)
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

// doc es un documento de la persona (app.ErrNotFound si no es suyo).
func (s store) doc(ctx context.Context, owner string, id int64) (doc, error) {
	rows, _ := s.db.Query(ctx, selectDocs+` AND d.id = $2`, owner, id)
	d, err := pgx.CollectExactlyOneRow(rows, s.scanDoc)
	if errors.Is(err, pgx.ErrNoRows) {
		err = app.ErrNotFound
	}
	return d, err
}

// byUID son los documentos de la persona con esos ids de fuera.
func (s store) byUID(ctx context.Context, owner string, uids ...string) ([]doc, error) {
	rows, _ := s.db.Query(ctx, selectDocs+` AND d.uid = ANY($2::uuid[])`, owner, uids)
	return pgx.CollectRows(rows, s.scanDoc)
}

// saveDoc valida y guarda un documento (ID 0: nuevo). Devuelve su id.
func (s store) saveDoc(ctx context.Context, owner string, d doc) (int64, error) {
	if err := d.clean(); err != nil {
		return 0, err
	}
	if d.Alerts == nil {
		d.Alerts = []int{}
	}
	sealed, err := s.box.SealJSON(sealDoc, d)
	if err != nil {
		return 0, err
	}
	if d.ID == 0 {
		var id int64
		err := s.db.QueryRow(ctx, `INSERT INTO docs (owner, sealed) VALUES ($1, $2) RETURNING id`, owner, sealed).Scan(&id)
		return id, err
	}
	tag, err := s.db.Exec(ctx, `UPDATE docs SET sealed = $3, updated_at = now() WHERE owner = $1 AND id = $2`, owner, d.ID, sealed)
	if err == nil && tag.RowsAffected() == 0 {
		return 0, app.ErrNotFound
	}
	return d.ID, err
}

// deleteDoc borra el documento y devuelve los ids de sus archivos (para
// borrarlos del disco).
func (s store) deleteDoc(ctx context.Context, owner string, id int64) ([]int64, error) {
	var files []int64
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		rows, _ := tx.Query(ctx, `SELECT id FROM files WHERE owner = $1 AND doc_id = $2`, owner, id)
		var err error
		if files, err = pgx.CollectRows(rows, pgx.RowTo[int64]); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `DELETE FROM docs WHERE owner = $1 AND id = $2`, owner, id)
		if err == nil && tag.RowsAffected() == 0 {
			return app.ErrNotFound
		}
		return err
	})
	return files, err
}

// ---- Archivos (metadatos) ----

// fileMeta son los datos de un archivo; el contenido va en el disco.
type fileMeta struct {
	ID      int64  `json:"-"`
	UID     string `json:"-"`
	DocID   int64  `json:"-"`
	Name    string `json:"nombre"`
	Type    string `json:"tipo"` // application/pdf o image/jpeg
	Size    int    `json:"tamano"`
	Mini    bool   `json:"mini,omitempty"`
	W       int    `json:"ancho,omitempty"`
	H       int    `json:"alto,omitempty"`
	Created string `json:"-"`
}

const selectFiles = `SELECT id, uid::text, doc_id, sealed, created_at FROM files WHERE owner = $1 AND `

func (s store) scanFile(r pgx.CollectableRow) (fileMeta, error) {
	var f fileMeta
	var sealed []byte
	var created time.Time
	if err := r.Scan(&f.ID, &f.UID, &f.DocID, &sealed, &created); err != nil {
		return fileMeta{}, err
	}
	if err := s.box.OpenJSON(sealFile, sealed, &f); err != nil {
		return fileMeta{}, err
	}
	f.Created = created.In(madrid).Format(time.DateOnly)
	return f, nil
}

func (s store) files(ctx context.Context, owner string, docID int64) ([]fileMeta, error) {
	rows, _ := s.db.Query(ctx, selectFiles+`doc_id = $2 ORDER BY id`, owner, docID)
	return pgx.CollectRows(rows, s.scanFile)
}

// file es un archivo de la persona (app.ErrNotFound si no es suyo).
func (s store) file(ctx context.Context, owner string, id int64) (fileMeta, error) {
	return s.oneFile(ctx, `id = $2`, owner, id)
}

func (s store) fileByUID(ctx context.Context, owner, uid string) (fileMeta, error) {
	return s.oneFile(ctx, `uid = $2::uuid`, owner, uid)
}

func (s store) oneFile(ctx context.Context, where, owner string, id any) (fileMeta, error) {
	rows, _ := s.db.Query(ctx, selectFiles+where, owner, id)
	f, err := pgx.CollectExactlyOneRow(rows, s.scanFile)
	if errors.Is(err, pgx.ErrNoRows) {
		err = app.ErrNotFound
	}
	return f, err
}

// addFile apunta un archivo ya escrito en el disco, si cabe en el documento.
func (s store) addFile(ctx context.Context, owner string, docID, id int64, uid string, sealed []byte) error {
	tag, err := s.db.Exec(ctx, `INSERT INTO files (id, uid, owner, doc_id, sealed)
		SELECT $3, coalesce(nullif($4, '')::uuid, uuidv7()), $1, $2, $5
		WHERE (SELECT count(*) FROM files WHERE owner = $1 AND doc_id = $2) < $6`, owner, docID, id, uid, sealed, maxDocFiles)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return errTooMany
	}
	return s.touchDoc(ctx, owner, docID)
}

// deleteFile borra su fila y devuelve de qué documento era.
func (s store) deleteFile(ctx context.Context, owner string, id int64) (docID int64, err error) {
	err = s.db.QueryRow(ctx, `DELETE FROM files WHERE owner = $1 AND id = $2 RETURNING doc_id`, owner, id).Scan(&docID)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, app.ErrNotFound
	}
	if err != nil {
		return 0, err
	}
	return docID, s.touchDoc(ctx, owner, docID)
}

// touchDoc cambia el rev del documento: sus archivos van con él.
func (s store) touchDoc(ctx context.Context, owner string, id int64) error {
	_, err := s.db.Exec(ctx, `UPDATE docs SET updated_at = now() WHERE owner = $1 AND id = $2`, owner, id)
	return err
}
