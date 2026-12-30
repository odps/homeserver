package habitos

import "homeserver/platform/app"

// exports es lo que cada persona se lleva en «Exportar mis datos» (platform/app/exportar.go).
var exports = []app.Export{
	{Name: "habitos", Table: "habits", Columns: "id, archived, created_at, reminded_on", Sealed: "sealed"},
	{Name: "marcas", Table: "checkins", Columns: "habit_id, day, updated_at", Sealed: "sealed"},
	{Name: "diario", Table: "journal", Columns: "day, updated_at", Sealed: "sealed"},
	{Name: "ajustes", Table: "settings", Columns: "nudged_on", Sealed: "sealed"},
}
