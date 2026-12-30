package asistente

import "homeserver/platform/app"

// exports es lo que cada persona se lleva en «Exportar mis datos» (platform/app/exportar.go).
var exports = []app.Export{
	// No llevan dueño: son de la cuenta a la que está unida Talia (ExportsTo, en setup).
	{Name: "notas", Table: "notes", Columns: "id, created_at", Sealed: "sealed", Text: true,
		Where: "$1 <> ''"},
	{Name: "recuerdos", Table: "memories", Columns: "id, category, created_at, updated_at", Sealed: "sealed",
		Where: "t.owner = $1 AND t.state = 'guardado'"},
	// Las de cuando el chat era de otra cuenta, no (deEstaCuenta).
	{Name: "conversacion", Table: "messages", Columns: "id, role, said_at, created_at", Sealed: "sealed", Text: true,
		Where: "EXISTS (SELECT 1 FROM chats c WHERE c.chat_id = t.chat_id AND coalesce(c.owner, $1) = $1 AND t.created_at >= coalesce(c.owner_since, '-infinity'))"},
}
