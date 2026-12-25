// Package gastos son los gastos e ingresos de cada persona, apuntados a mano (en la
// web o con el asistente): categorías con reglas para clasificar sin IA,
// presupuesto mensual por categoría, suscripciones y cargos que se repiten, y
// avisos por Telegram (un cobro que llega, un presupuesto superado). Solo
// datos: ni mueve dinero ni aconseja. Todo lo de cada persona va cifrado
// (platform/seal).
package gastos

import (
	"embed"
	"time"

	"homeserver/platform/app"
)

//go:embed migrations/*.sql
var migrations embed.FS

// Spec describe la app para cmd/hs.
func Spec() app.App {
	return app.App{Name: "gastos", Title: "Gastos", Migrations: migrations, Keys: &app.Keys{}, Setup: setup}
}

func setup(env *app.Env) error {
	svc := &service{store: store{env.DB, env.Box}, log: env.Log, now: time.Now}
	env.Go("cobros y avisos", svc.run)
	(&web{svc: svc}).routes(env.Mux)
	addTools(env.MCP, svc)
	return nil
}
