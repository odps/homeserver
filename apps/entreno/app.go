// Package entreno es el seguimiento del gimnasio: sesiones con sus ejercicios y
// series (en el formato de las notas de siempre: «Lat machine 3x10 50kg rir
// 2»), el historial de cada ejercicio y la importación de las notas antiguas
// de WhatsApp. Se usa desde la web y con el asistente. Todo lo de cada
// persona va cifrado (platform/seal).
package entreno

import (
	"embed"

	"homeserver/platform/app"
)

//go:embed migrations/*.sql
var migrations embed.FS

// Spec describe la app para cmd/hs.
func Spec() app.App {
	return app.App{Name: "entreno", Title: "Entreno", Migrations: migrations, Keys: &app.Keys{Contexts: map[string]string{
		"custom_exercises.sealed": sealCustom, "body_logs.sealed": sealBody,
		"nutrition_goals.sealed": sealGoals, "foods.sealed": sealFood, "food_logs.sealed": sealMeal}},
		Setup: setup}
}

func setup(env *app.Env) error {
	svc := &service{store: store{env.DB, env.Box}, log: env.Log, imports: newImports(), photos: newPhotoFiles(env.DataDir, env.Box), off: newOFF(),
		agenda: newAgenda(env.Config("AGENDA_URL", "http://127.0.0.1:8105"), env.SignInternal)}
	(&web{svc: svc, images: newImageCache(env.DataDir)}).routes(env.Mux)
	addTools(env.MCP, svc)
	return nil
}
