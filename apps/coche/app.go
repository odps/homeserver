// Package coche es el cuaderno del coche (o de los coches) de cada persona:
// repostajes con su consumo y su gasto, el mantenimiento por km o por tiempo
// (aceite, ITV, neumáticos…) con avisos por Telegram, los demás gastos
// (seguro, parking, peajes, multas) y las gasolineras más baratas de su
// municipio con los precios públicos del Ministerio. Se usa desde la web, con
// la app del móvil y con el asistente. Todo lo de cada persona va cifrado (platform/seal).
package coche

import (
	"embed"
	"time"

	"homeserver/platform/app"
	"homeserver/platform/jobs"
)

//go:embed migrations/*.sql
var migrations embed.FS

// Spec describe la app para cmd/hs.
func Spec() app.App {
	return app.App{Name: "coche", Title: "Coche", Migrations: migrations, Keys: &app.Keys{Contexts: map[string]string{"prices.sealed": ""}}, Setup: setup, Exports: exports, API: describe}
}

func setup(env *app.Env) error {
	svc := newService(store{db: env.DB, box: env.Box}, newFuelSource(defaultFuelURL), env.Log, time.Now)
	reg := newOps(env, svc) // antes que las tareas: pone el cerrojo con el que escriben
	reg.Mount()
	env.Go("lo caducado", jobs.New(env.Log, time.Now, &jobs.Job{Name: "lo caducado", Do: reg.Purge}).Run)
	env.Go("precios y vencimientos", svc.tasks.Run)
	addTools(env, svc)
	_, err := newWeb(env, svc)
	return err
}
