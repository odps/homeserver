package noticias

import "homeserver/platform/app"

// exports es lo que cada persona se lleva en «Exportar mis datos» (platform/app/exportar.go).
var exports = []app.Export{
	{Name: "ajustes", Table: "prefs", Columns: "digest_at, ai_summary, top_count, topic_count, disabled, presets, reddit, world, world_count, updated_at",
		Where: "t.username = $1"},
	{Name: "intereses", Table: "topics", Columns: "id, position", Sealed: "sealed",
		Where: "t.username = $1"},
	{Name: "fuentes_propias", Table: "own_feeds", Columns: "id, topic_id", Sealed: "sealed", Text: true,
		Where: "t.username = $1"},
	{Name: "resumenes", Table: "digests", Columns: "day, created_at", Sealed: "sealed",
		Where: "t.username = $1"},
}
