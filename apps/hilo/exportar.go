package hilo

import "homeserver/platform/app"

// exports es lo que cada persona se lleva en «Exportar mis datos» (platform/app/exportar.go). La
// cola y sus borradores no son nada suyo: duran lo que se tarda en escribir.
var exports = []app.Export{
	{Name: "ajustes", Table: "people", Columns: "created_at, started_at, cap_cents, prev_cap_cents, refreshed_on"},
	{Name: "madrigueras", Table: "burrows", Columns: "id, state, path, created_at, touched_at", Sealed: "sealed"},
	{Name: "pasos", Table: "steps", Columns: "id, burrow_id, n, state, unlocked, written_at, opened_at, read_at", Sealed: "sealed reading"},
	{Name: "puertas", Table: "doors", Columns: "id, burrow_id, state, created_at", Sealed: "sealed"},
	{Name: "repasos", Table: "reviews", Columns: "id, step_id, stage, due_on, done_at", Sealed: "sealed"},
	{Name: "gasto", Table: "spending", Columns: "month, micros"},
}
