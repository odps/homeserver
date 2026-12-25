// Package compra es la lista de la compra: una por persona, por secciones del súper
// (decididas con un diccionario, sin IA), con lo de siempre y lo que se
// estará acabando según el historial. Se usa desde la web, sobre todo en el
// móvil y en el súper (tachar funciona sin cobertura), y con el asistente.
// Todo lo de cada persona va cifrado (platform/seal).
package compra

import (
	"embed"

	"homeserver/platform/app"
)

//go:embed migrations/*.sql
var migrations embed.FS

// Spec describe la app para cmd/hs.
func Spec() app.App {
	return app.App{Name: "compra", Title: "Compra", Migrations: migrations, Keys: &app.Keys{}, Setup: setup}
}

func setup(env *app.Env) error {
	svc := &service{store: store{env.DB, env.Box}, log: env.Log}
	env.Go("limpieza", svc.run)
	(&web{svc: svc}).routes(env.Mux)
	addTools(env.MCP, svc)
	return nil
}
