package gastos

import "homeserver/platform/app"

// exports es lo que cada persona se lleva en «Exportar mis datos» (platform/app/exportar.go).
var exports = []app.Export{
	{Name: "categorias", Table: "categories", Columns: "id, created_at", Sealed: "sealed"},
	{Name: "reglas", Table: "rules", Columns: "id, category_id", Sealed: "sealed"},
	{Name: "movimientos", Table: "movements", Columns: "id, day, category_id, created_at", Sealed: "sealed"},
	{Name: "suscripciones", Table: "subscriptions", Columns: "id, category_id, created_at", Sealed: "sealed"},
}
