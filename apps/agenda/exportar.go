package agenda

import "homeserver/platform/app"

// exports es lo que cada persona se lleva en «Exportar mis datos» (platform/app/exportar.go).
var exports = []app.Export{
	{Name: "ajustes", Table: "users", Columns: "summary_day, created_at", Sealed: "prefs_sealed",
		Where: "t.username = $1"},
	{Name: "calendarios_y_agendas", Table: "collections", Columns: "id, kind, slug, name, color, components, created_at"},
	{Name: "citas_y_tareas", Table: "objects", Columns: "id, collection_id, uid, comp, starts_at, ends_at, all_day, recurring, done, updated_at", Sealed: "sealed", Text: true,
		Where: "t.collection_id IN (SELECT id FROM collections WHERE owner = $1)"},
	{Name: "contactos", Table: "contacts", Columns: "id, collection_id, uid, updated_at", Sealed: "sealed", Text: true,
		Where: "t.collection_id IN (SELECT id FROM collections WHERE owner = $1)"},
	// Sin la contraseña de aplicación ni lo de OAuth.
	{Name: "cuentas_de_correo", Table: "mail_accounts", Columns: "id, kind, address, host, port, username, synced_at, created_at"},
	{Name: "correos", Table: "messages", Columns: "id, account_id, sent_at, seen, flagged, category", Sealed: "sealed",
		Where: "t.account_id IN (SELECT id FROM mail_accounts WHERE owner = $1)"},
	{Name: "envios", Table: "shipments", Columns: "id, account_id, status, expected_on, hidden, updated_at", Sealed: "sealed",
		Where: "t.account_id IN (SELECT id FROM mail_accounts WHERE owner = $1)"},
}
