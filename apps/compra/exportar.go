package compra

import "homeserver/platform/app"

// exports es lo que cada persona se lleva en «Exportar mis datos» (platform/app/exportar.go).
var exports = []app.Export{
	{Name: "lista", Table: "items", Columns: "id, done, source", Sealed: "sealed"},
	{Name: "comprado", Table: "history", Columns: "last_bought", Sealed: "sealed"},
	{Name: "secciones", Table: "section_prefs", Columns: "updated_on", Sealed: "sealed"},
	{Name: "ajustes", Table: "settings", Sealed: "sealed"},
}
