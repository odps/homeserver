// Package coche es el cuaderno del coche (o de los coches) de cada persona:
// repostajes con su consumo y su gasto, el mantenimiento por km o por tiempo
// (aceite, ITV, neumáticos…) con avisos por Telegram, los demás gastos
// (seguro, parking, peajes, multas) y las gasolineras más baratas de su
// municipio con los precios públicos del Ministerio. Se usa desde la web y
// con el asistente. Todo lo de cada persona va cifrado (platform/seal).
package coche

import (
	"embed"
	"time"

	"homeserver/platform/app"
)

//go:embed migrations/*.sql
var migrations embed.FS

// Spec describe la app para cmd/hs.
func Spec() app.App {
	return app.App{Name: "coche", Title: "Coche", Migrations: migrations, Keys: &app.Keys{Contexts: map[string]string{"prices.sealed": ""}}, Setup: setup}
}

func setup(env *app.Env) error {
	svc := &service{store: store{env.DB, env.Box}, fuel: newFuelSource(defaultFuelURL, false), log: env.Log, now: time.Now}
	env.Go("precios y vencimientos", svc.run)
	(&web{svc: svc}).routes(env.Mux)
	addTools(env.MCP, svc)
	return nil
}
