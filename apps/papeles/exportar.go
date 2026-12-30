package papeles

import "homeserver/platform/app"

// exports es lo que cada persona se lleva en «Exportar mis datos» (platform/app/exportar.go).
var exports = []app.Export{
	{Name: "documentos", Table: "docs", Columns: "id, created_at, updated_at", Sealed: "sealed"},
	{Name: "archivos", Table: "files", Columns: "id, doc_id, created_at", Sealed: "sealed"},
}
