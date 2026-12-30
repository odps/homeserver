package leer

import "homeserver/platform/app"

// exports es lo que cada persona se lleva en «Exportar mis datos» (platform/app/exportar.go).
var exports = []app.Export{
	{Name: "articulos", Table: "articles", Columns: "id, state, read, favorite, archived, attempts, created_at, fetched_at, read_at", Sealed: "sealed body"},
	{Name: "ajustes", Table: "prefs", Columns: "size, summary, weekly, weekly_on"},
}
