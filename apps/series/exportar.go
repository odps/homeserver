package series

import "homeserver/platform/app"

// exports es lo que cada persona se lleva en «Exportar mis datos» (platform/app/exportar.go).
var exports = []app.Export{
	{Name: "seguidas", Table: "follows", Columns: "id, show_id, created_at", Sealed: "sealed"},
	{Name: "fichas", Table: "shows", Columns: "id, checked_at", Sealed: "sealed",
		Where: "t.id IN (SELECT show_id FROM follows WHERE owner = $1)"},
	{Name: "pelis_y_otros", Table: "items", Columns: "id, kind, created_at", Sealed: "sealed"},
}
