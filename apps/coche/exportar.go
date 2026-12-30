package coche

import "homeserver/platform/app"

// exports es lo que cada persona se lleva en «Exportar mis datos» (platform/app/exportar.go).
var exports = []app.Export{
	{Name: "vehiculos", Table: "vehicles", Columns: "id, created_at", Sealed: "sealed"},
	{Name: "repostajes", Table: "refuels", Columns: "id, vehicle_id, day, created_at", Sealed: "sealed"},
	{Name: "mantenimiento", Table: "maintenance", Columns: "id, vehicle_id, created_at", Sealed: "sealed"},
	{Name: "gastos", Table: "expenses", Columns: "id, vehicle_id, maintenance_id, day, created_at", Sealed: "sealed"},
	{Name: "ajustes", Table: "settings", Columns: "updated_at", Sealed: "sealed"},
}
