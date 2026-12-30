package casa

import "homeserver/platform/app"

// exports es lo que cada persona se lleva en «Exportar mis datos» (platform/app/exportar.go).
var exports = []app.Export{
	{Name: "tareas", Table: "tasks", Columns: "id, due, notified, created_at", Sealed: "sealed"},
	{Name: "lecturas", Table: "readings", Columns: "id, day, created_at", Sealed: "sealed"},
	{Name: "ajustes", Table: "settings", Columns: "price_notified", Sealed: "sealed"},
}
