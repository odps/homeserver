package cartera

import "homeserver/platform/app"

// exports es lo que cada persona se lleva en «Exportar mis datos» (platform/app/exportar.go).
var exports = []app.Export{
	{Name: "activos", Table: "assets", Columns: "id, watch, created_at", Sealed: "sealed"},
	{Name: "operaciones", Table: "operations", Columns: "id, asset_id, day, created_at", Sealed: "sealed"},
	{Name: "alertas", Table: "alerts", Columns: "id, asset_id, active, crossed, created_at, fired_at", Sealed: "sealed"},
}
