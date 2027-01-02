package entreno

import "homeserver/platform/app"

// exports es lo que cada persona se lleva en «Exportar mis datos» (platform/app/exportar.go).
var exports = []app.Export{
	{Name: "sesiones", Table: "sessions", Columns: "id, day, started_at, finished_at, source, created_at", Sealed: "sealed"},
	{Name: "ejercicios", Table: "entries", Columns: "id, session_id, position", Sealed: "sealed"},
	{Name: "rutinas", Table: "routines", Columns: "id, position, updated_at", Sealed: "sealed"},
	{Name: "planes", Table: "plans", Columns: "uid, active, created_at, updated_at", Sealed: "sealed"},
	{Name: "molestias", Table: "pains", Columns: "uid, day, created_at", Sealed: "sealed"},
	{Name: "ejercicios_propios", Table: "custom_exercises", Columns: "id", Sealed: "sealed"},
	{Name: "alias", Table: "aliases", Sealed: "sealed"},
	{Name: "cuerpo", Table: "body_logs", Columns: "day, updated_at", Sealed: "sealed"},
	{Name: "cardio", Table: "cardio", Columns: "id, day, started_at, source", Sealed: "sealed"},
	{Name: "alimentos", Table: "foods", Columns: "id, created_at", Sealed: "sealed"},
	{Name: "comidas", Table: "food_logs", Columns: "id, day, logged_at, source", Sealed: "sealed"},
	{Name: "objetivos", Table: "nutrition_goals", Columns: "updated_at", Sealed: "sealed"},
	{Name: "fotos", Table: "photos", Columns: "id, day, created_at", Sealed: "sealed"},
}
