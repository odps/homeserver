package libros

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"homeserver/platform/app"
)

// Book son los metadatos de un libro tal como los ve una persona: su estado
// y su última posición son de quien pregunta. Los ficheros viven en DATA_DIR.
type Book struct {
	ID          int64      `json:"id"`
	UID         string     `json:"-"` // el id de la API (ops.go)
	SHA256      string     `json:"sha256"`
	Format      string     `json:"format"`
	FileName    string     `json:"file_name"`
	Size        int64      `json:"size"`
	Title       string     `json:"title"`
	Authors     []string   `json:"authors"`
	Genres      []string   `json:"genres"`
	Series      *string    `json:"series"`
	SeriesIndex *float32   `json:"series_index"`
	Language    *string    `json:"language"`
	Publisher   *string    `json:"publisher"`
	Published   *string    `json:"published"`
	Description *string    `json:"description"`
	ISBN        *string    `json:"isbn"`
	HasCover    bool       `json:"has_cover"`
	Owner       string     `json:"owner"`
	Source      *string    `json:"source"`     // biblioteca pública de origen, p. ej. gutenberg:2000
	Visibility  string     `json:"visibility"` // privado o compartido
	AddedAt     time.Time  `json:"added_at"`
	UpdatedAt   time.Time  `json:"updated_at"`
	Status      string     `json:"status"` // de quien pregunta
	Favorite    bool       `json:"favorite"`
	FinishedAt  *time.Time `json:"finished_at"`
	// Last es la posición más reciente de quien pregunta en cualquiera de sus
	// dispositivos.
	Last *Progress `json:"last"`
	// CanEdit: dueño o admin (en libros compartidos).
	CanEdit bool `json:"can_edit"`
}

// Progress es dónde va un dispositivo en un libro.
type Progress struct {
	DeviceID   string    `json:"device_id"`
	DeviceName string    `json:"device_name"`
	Location   string    `json:"location"`
	Fraction   float32   `json:"fraction"`
	Label      *string   `json:"label"`
	UpdatedAt  time.Time `json:"updated_at"`
}

var errNotFound = errors.New("no existe")
var errForbidden = errors.New("no permitido")

type store struct{ db conn }

// conn es el pool o la transacción de una operación.
type conn interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Begin(ctx context.Context) (pgx.Tx, error)
}

const bookCols = `b.id, b.uid::text, b.sha256, b.format, b.file_name, b.size, b.title, b.authors, b.genres,
	b.series, b.series_index, b.language, b.publisher, b.published, b.description, b.isbn, b.has_cover,
	b.owner, b.visibility, b.source, b.added_at, b.updated_at,
	coalesce(r.status, 'pendiente'), coalesce(r.favorite, false), r.finished_at,
	p.device_id, p.device_name, p.location, p.fraction, p.label, p.updated_at`

// Estado y posición más reciente de la persona ($1).
const personal = `LEFT JOIN reading r ON r.book_id = b.id AND r.username = $1
	LEFT JOIN LATERAL (
		SELECT * FROM progress WHERE book_id = b.id AND username = $1 ORDER BY updated_at DESC LIMIT 1
	) p ON true`

// Lo que ve una persona: lo compartido y lo suyo.
const visible = `(b.visibility = 'compartido' OR b.owner = $1)`

func scanBook(row pgx.Row, who app.Identity) (Book, error) {
	var b Book
	var devID, devName, loc *string
	var frac *float32
	var label *string
	var at *time.Time
	err := row.Scan(&b.ID, &b.UID, &b.SHA256, &b.Format, &b.FileName, &b.Size, &b.Title, &b.Authors, &b.Genres,
		&b.Series, &b.SeriesIndex, &b.Language, &b.Publisher, &b.Published, &b.Description, &b.ISBN, &b.HasCover,
		&b.Owner, &b.Visibility, &b.Source, &b.AddedAt, &b.UpdatedAt, &b.Status, &b.Favorite, &b.FinishedAt,
		&devID, &devName, &loc, &frac, &label, &at)
	if errors.Is(err, pgx.ErrNoRows) {
		return b, errNotFound
	}
	if err != nil {
		return b, err
	}
	if devID != nil {
		b.Last = &Progress{DeviceID: *devID, DeviceName: *devName, Location: *loc, Fraction: *frac, Label: label, UpdatedAt: *at}
	}
	b.CanEdit = canEdit(b, who)
	return b, nil
}

// canEdit: el dueño siempre; un admin, en los compartidos y en los anteriores
// a las cuentas (dueño vacío).
func canEdit(b Book, who app.Identity) bool {
	return b.Owner == who.User || (who.IsAdmin() && (b.Visibility == "compartido" || b.Owner == ""))
}

// La búsqueda de texto no distingue mayúsculas ni acentos y exige todas las
// palabras, en cualquier orden y en cualquiera de los campos: «principe
// maquiavelo» encuentra «El príncipe» de Nicolás Maquiavelo.
const (
	// Con locale C, lower() de PostgreSQL solo cambia las letras ASCII: las
	// mayúsculas acentuadas también van en la tabla.
	accented   = "áàâäãåéèêëíìîïóòôöõúùûüñçÁÀÂÄÃÅÉÈÊËÍÌÎÏÓÒÔÖÕÚÙÛÜÑÇ"
	unaccented = "aaaaaaeeeeiiiiooooouuuuncaaaaaaeeeeiiiiooooouuuunc"
	searchable = `translate(lower(b.title || ' ' || array_to_string(b.authors, ' ') || ' ' || array_to_string(b.genres, ' ') || ' ' || coalesce(b.series, '')), '` + accented + `', '` + unaccented + `')`
)

var unaccent = func() *strings.Replacer {
	from, to := []rune(accented), []rune(unaccented)
	var pairs []string
	for i := range from {
		pairs = append(pairs, string(from[i]), string(to[i]))
	}
	return strings.NewReplacer(pairs...)
}()

func searchWords(text string) []string {
	words := []string{}
	for _, w := range strings.FieldsFunc(unaccent.Replace(strings.ToLower(text)), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}) {
		words = append(words, w)
	}
	return words
}

type listQuery struct {
	Text   string
	Status string
	Sort   string // recent (último leído), added, title, author
	Scope  string // "" todos los visibles, mine (subidos por mí), shared (compartidos)
	Limit  int
}

func (s store) list(ctx context.Context, who app.Identity, q listQuery) ([]Book, error) {
	order := map[string]string{
		"added":  "b.added_at DESC",
		"title":  "lower(b.title)",
		"author": "lower(coalesce(b.authors[1], '')), lower(b.title)",
	}[q.Sort]
	if order == "" {
		order = "coalesce(p.updated_at, b.added_at) DESC"
	}
	if q.Limit <= 0 || q.Limit > 1000 {
		q.Limit = 1000
	}
	rows, err := s.db.Query(ctx, `SELECT `+bookCols+` FROM books b `+personal+`
		WHERE `+visible+`
		  AND NOT EXISTS (SELECT 1 FROM unnest($2::text[]) w WHERE strpos(`+searchable+`, w) = 0)
		  AND ($3 = '' OR coalesce(r.status, 'pendiente') = $3)
		  AND ($4 = '' OR ($4 = 'mine' AND b.owner = $1) OR ($4 = 'shared' AND b.visibility = 'compartido'))
		ORDER BY `+order+` LIMIT $5`, who.User, searchWords(q.Text), q.Status, q.Scope, q.Limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	books := []Book{}
	for rows.Next() {
		b, err := scanBook(rows, who)
		if err != nil {
			return nil, err
		}
		books = append(books, b)
	}
	return books, rows.Err()
}

// get devuelve el libro si la persona puede verlo.
func (s store) get(ctx context.Context, who app.Identity, id int64) (Book, error) {
	return scanBook(s.db.QueryRow(ctx, `SELECT `+bookCols+` FROM books b `+personal+`
		WHERE b.id = $2 AND `+visible, who.User, id), who)
}

// getUID es get con el id de la API.
func (s store) getUID(ctx context.Context, who app.Identity, uid string) (Book, error) {
	var id pgtype.UUID
	if id.Scan(uid) != nil {
		return Book{}, errNotFound
	}
	return scanBook(s.db.QueryRow(ctx, `SELECT `+bookCols+` FROM books b `+personal+`
		WHERE b.uid = $2 AND `+visible, who.User, id), who)
}

// page son hasta limit libros, del último añadido al primero, desde el anterior a before (0: desde
// el principio).
func (s store) page(ctx context.Context, who app.Identity, before int64, limit int) ([]Book, error) {
	rows, _ := s.db.Query(ctx, `SELECT `+bookCols+` FROM books b `+personal+`
		WHERE `+visible+` AND ($2 = 0 OR b.id < $2) ORDER BY b.id DESC LIMIT $3`, who.User, before, limit)
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (Book, error) { return scanBook(row, who) })
}

// findCopy busca un libro con ese fichero que la persona ya pueda ver: el suyo
// o uno compartido. Así no se duplica al subirlo otra vez.
func (s store) findCopy(ctx context.Context, who app.Identity, sha string) (Book, error) {
	return scanBook(s.db.QueryRow(ctx, `SELECT `+bookCols+` FROM books b `+personal+`
		WHERE b.sha256 = $2 AND `+visible+` ORDER BY b.owner = $1 DESC LIMIT 1`, who.User, sha), who)
}

// idsBySource dice cuáles de esas procedencias («fuente:id») ya están en la
// biblioteca que ve la persona, con el id del libro.
func (s store) idsBySource(ctx context.Context, who app.Identity, keys []string) (map[string]int64, error) {
	out := map[string]int64{}
	if len(keys) == 0 {
		return out, nil
	}
	rows, err := s.db.Query(ctx, `SELECT b.source, b.id FROM books b
		WHERE b.source = ANY($2) AND `+visible+` ORDER BY b.owner = $1`, who.User, keys)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var src string
		var id int64
		if err := rows.Scan(&src, &id); err != nil {
			return nil, err
		}
		out[src] = id // el propio gana: va el último por el ORDER BY
	}
	return out, rows.Err()
}

// fileInUse indica si algún libro sigue usando el fichero.
func (s store) fileInUse(ctx context.Context, sha string) (bool, error) {
	var n int
	err := s.db.QueryRow(ctx, `SELECT count(*) FROM books WHERE sha256 = $1`, sha).Scan(&n)
	return n > 0, err
}

// insert guarda un libro nuevo. Los metadatos ya vienen saneados.
func (s store) insert(ctx context.Context, b Book) (int64, error) {
	var id int64
	err := s.db.QueryRow(ctx, `INSERT INTO books
		(sha256, format, file_name, size, title, authors, genres, series, series_index,
		 language, publisher, published, description, isbn, has_cover, owner, visibility, source)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18) RETURNING id`,
		b.SHA256, b.Format, b.FileName, b.Size, b.Title, b.Authors, b.Genres, b.Series, b.SeriesIndex,
		b.Language, b.Publisher, b.Published, b.Description, b.ISBN, b.HasCover, b.Owner, b.Visibility, b.Source).Scan(&id)
	return id, err
}

// update cambia los metadatos editables y la visibilidad. Quien llama ya ha
// comprobado CanEdit.
func (s store) update(ctx context.Context, b Book) error {
	tag, err := s.db.Exec(ctx, `UPDATE books SET title = $2, authors = $3, genres = $4, series = $5,
		series_index = $6, language = $7, publisher = $8, published = $9, description = $10,
		visibility = $11, isbn = $12, updated_at = now() WHERE id = $1`,
		b.ID, b.Title, b.Authors, b.Genres, b.Series, b.SeriesIndex, b.Language, b.Publisher,
		b.Published, b.Description, b.Visibility, b.ISBN)
	if err == nil && tag.RowsAffected() == 0 {
		return errNotFound
	}
	return err
}

// setStatus cambia el estado de lectura de la persona, ahora.
func (s store) setStatus(ctx context.Context, who app.Identity, id int64, status string) error {
	return s.setStatusAt(ctx, who, id, status, time.Now(), true)
}

// setStatusAt apunta el estado que puso a esa hora. Sin force, si el de ahora es posterior, no lo
// toca: lo del móvil puede llegar horas después.
func (s store) setStatusAt(ctx context.Context, who app.Identity, id int64, status string, at time.Time, force bool) error {
	if _, err := s.get(ctx, who, id); err != nil {
		return err
	}
	_, err := s.db.Exec(ctx, `INSERT INTO reading (book_id, username, status, finished_at, updated_at)
		VALUES ($1, $2, $3, CASE WHEN $3 = 'leido' THEN $4::timestamptz END, $4)
		ON CONFLICT (book_id, username) DO UPDATE SET status = excluded.status, updated_at = excluded.updated_at,
			finished_at = CASE WHEN excluded.status = 'leido' THEN coalesce(reading.finished_at, excluded.finished_at) END
		WHERE $5 OR reading.updated_at <= excluded.updated_at`,
		id, who.User, status, at, force)
	if err != nil || force || status != "pendiente" {
		return err
	}
	// Ya había leído después de dejarlo pendiente: queda como si hubiera llegado en orden.
	_, err = s.db.Exec(ctx, `UPDATE reading r SET status = 'leyendo' WHERE book_id = $1 AND username = $2 AND status = 'pendiente'
		AND EXISTS (SELECT FROM progress p WHERE p.book_id = $1 AND p.username = $2 AND p.updated_at >= r.updated_at)`, id, who.User)
	return err
}

// coverChanged marca el libro (y las copias del mismo fichero, que comparten
// portada) como cambiado, para que los dispositivos pidan la portada nueva.
func (s store) coverChanged(ctx context.Context, sha string) error {
	_, err := s.db.Exec(ctx, `UPDATE books SET has_cover = true, updated_at = now() WHERE sha256 = $1`, sha)
	return err
}

// setFavorite marca o desmarca un libro como favorito de la persona. updated_at es la hora del
// estado (setStatusAt): sin ninguno puesto, la más antigua.
func (s store) setFavorite(ctx context.Context, who app.Identity, id int64, fav bool) error {
	if _, err := s.get(ctx, who, id); err != nil {
		return err
	}
	_, err := s.db.Exec(ctx, `INSERT INTO reading (book_id, username, status, favorite, updated_at) VALUES ($1, $2, 'pendiente', $3, 'epoch')
		ON CONFLICT (book_id, username) DO UPDATE SET favorite = excluded.favorite`, id, who.User, fav)
	return err
}

func (s store) delete(ctx context.Context, id int64) error {
	_, err := s.db.Exec(ctx, `DELETE FROM books WHERE id = $1`, id)
	return err
}

// saveProgress guarda la posición de un dispositivo de la persona si es más
// reciente que la que había (las colas sin conexión pueden llegar
// desordenadas). Un libro pendiente pasa a «leyendo». Devuelve la posición
// más reciente de la persona en ese libro.
func (s store) saveProgress(ctx context.Context, who app.Identity, bookID int64, p Progress) (*Progress, error) {
	if _, err := s.get(ctx, who, bookID); err != nil {
		return nil, err
	}
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `INSERT INTO progress (book_id, username, device_id, device_name, location, fraction, label, updated_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
			ON CONFLICT (book_id, username, device_id) DO UPDATE SET device_name = excluded.device_name,
				location = excluded.location, fraction = excluded.fraction, label = excluded.label,
				updated_at = excluded.updated_at
			WHERE progress.updated_at < excluded.updated_at`,
			bookID, who.User, p.DeviceID, p.DeviceName, p.Location, p.Fraction, p.Label, p.UpdatedAt)
		if err != nil {
			return err
		}
		if tag.RowsAffected() > 0 {
			// Sin tocar updated_at, que es la hora de lo que se marcó: un «leído» de antes de esta
			// lectura aún puede llegar, y vale.
			_, err = tx.Exec(ctx, `INSERT INTO reading (book_id, username, status, updated_at) VALUES ($1, $2, 'leyendo', 'epoch')
				ON CONFLICT (book_id, username) DO UPDATE SET status = 'leyendo'
				WHERE reading.status = 'pendiente' AND reading.updated_at <= $3`, bookID, who.User, p.UpdatedAt)
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	b, err := s.get(ctx, who, bookID)
	return b.Last, err
}

// devices son las posiciones de cada dispositivo de la persona.
func (s store) devices(ctx context.Context, who app.Identity, bookID int64) ([]Progress, error) {
	rows, _ := s.db.Query(ctx, `SELECT device_id, device_name, location, fraction, label, updated_at
		FROM progress WHERE book_id = $1 AND username = $2 ORDER BY updated_at DESC`, bookID, who.User)
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Progress])
}

// claimLegacy asigna a una persona los libros, estados y progreso de antes de
// las cuentas (usuario ”). Lo usa el primer admin que entra.
func (s store) claimLegacy(ctx context.Context, who app.Identity) (int64, error) {
	var n int64
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE books SET owner = $1 WHERE owner = ''
			AND NOT EXISTS (SELECT 1 FROM books o WHERE o.owner = $1 AND o.sha256 = books.sha256)`, who.User)
		if err != nil {
			return err
		}
		n = tag.RowsAffected()
		if _, err := tx.Exec(ctx, `UPDATE reading SET username = $1 WHERE username = ''
			AND NOT EXISTS (SELECT 1 FROM reading o WHERE o.username = $1 AND o.book_id = reading.book_id)`, who.User); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE progress SET username = $1 WHERE username = ''
			AND NOT EXISTS (SELECT 1 FROM progress o WHERE o.username = $1 AND o.book_id = progress.book_id AND o.device_id = progress.device_id)`, who.User)
		return err
	})
	return n, err
}

// Datos de los libros que se mejoran con lo encontrado en internet.

const gapCols = `id, sha256, file_name, added_at, updated_at, title, authors, genres, isbn, has_cover, description, published, publisher, language, visibility`

func scanGap(row pgx.Row) (metaGap, error) {
	var g metaGap
	err := row.Scan(&g.ID, &g.SHA256, &g.FileName, &g.AddedAt, &g.UpdatedAt, &g.Title, &g.Authors, &g.Genres, &g.ISBN, &g.HasCover,
		&g.Description, &g.Published, &g.Publisher, &g.Language, &g.Visibility)
	return g, err
}

func (s store) metaGap(ctx context.Context, id int64) (metaGap, error) {
	g, err := scanGap(s.db.QueryRow(ctx, `SELECT `+gapCols+` FROM books WHERE id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return g, errNotFound
	}
	return g, err
}

// needingMeta devuelve libros compartidos que aún no se han buscado en
// internet, los más recientes primero. Los privados no se buscan solos.
func (s store) needingMeta(ctx context.Context, limit int) ([]metaGap, error) {
	rows, err := s.db.Query(ctx, `SELECT `+gapCols+` FROM books WHERE meta_checked_at IS NULL AND visibility = 'compartido'
		ORDER BY added_at DESC LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []metaGap
	for rows.Next() {
		g, err := scanGap(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

// saveMeta guarda los datos mejorados solo si el libro no ha cambiado desde
// que se leyó (si alguien lo editó mientras tanto, gana lo suyo). updated_at
// no se toca: así un libro mejorado solo no cuenta como «editado a mano».
func (s store) saveMeta(ctx context.Context, g metaGap, u metaUpdate) (bool, error) {
	tag, err := s.db.Exec(ctx, `UPDATE books SET title = $3, authors = $4, genres = $5, isbn = $6, description = $7,
		published = $8, publisher = $9, language = $10, meta_checked_at = now()
		WHERE id = $1 AND updated_at = $2`, g.ID, g.UpdatedAt, u.Title, u.Authors, u.Genres, u.ISBN, u.Description,
		u.Published, u.Publisher, u.Language)
	return err == nil && tag.RowsAffected() == 1, err
}

func (s store) markMetaChecked(ctx context.Context, id int64) error {
	_, err := s.db.Exec(ctx, `UPDATE books SET meta_checked_at = now() WHERE id = $1`, id)
	return err
}

// coveredBooks devuelve id → sha256 de los libros compartidos con portada (a
// los privados no se les busca otra).
func (s store) coveredBooks(ctx context.Context) (map[int64]string, error) {
	rows, err := s.db.Query(ctx, `SELECT id, sha256 FROM books WHERE has_cover AND visibility = 'compartido'`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]string{}
	for rows.Next() {
		var id int64
		var sha string
		if err := rows.Scan(&id, &sha); err != nil {
			return nil, err
		}
		out[id] = sha
	}
	return out, rows.Err()
}

func (s store) resetMetaChecked(ctx context.Context, id int64) error {
	_, err := s.db.Exec(ctx, `UPDATE books SET meta_checked_at = NULL WHERE id = $1`, id)
	return err
}
