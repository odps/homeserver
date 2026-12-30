package libros

import "homeserver/platform/app"

// exportTitle es el título de un libro, si aún lo ve: uno compartido por otra persona puede
// haber vuelto a ser solo suyo.
const exportTitle = "(SELECT b.title FROM books b WHERE b.id = t.book_id AND (b.owner = $1 OR b.visibility = 'compartido')) AS title"

// exports es lo que cada persona se lleva en «Exportar mis datos» (platform/app/exportar.go).
var exports = []app.Export{
	// Los ficheros se descargan en la app; aquí van sus datos.
	{Name: "libros", Table: "books", Columns: "id, title, authors, genres, series, series_index, language, publisher, published, description, isbn, format, file_name, size, sha256, visibility, source, has_cover, added_at, updated_at"},
	{Name: "leidos", Table: "reading", Where: "t.username = $1",
		Columns: "book_id, status, finished_at, updated_at, favorite, " + exportTitle},
	{Name: "progreso", Table: "progress", Where: "t.username = $1",
		Columns: "book_id, device_name, location, fraction, label, updated_at, " + exportTitle},
	{Name: "comics", Table: "comic_follows", Where: "t.username = $1",
		Columns: "series_id, last_read, favorite, added_at, (SELECT s.title FROM comic_series s WHERE s.id = t.series_id) AS title"},
	{Name: "ajustes", Table: "settings", Columns: "reader, prefs, updated_at", Where: "t.username = $1"},
}
