// Package cartera es la cartera personal de inversión: acciones, ETF, fondos y
// cripto en varias plataformas (DEGIRO, Binance, Kraken…), con su histórico
// de precios, gráficas y alertas por Telegram. Solo mira precios públicos (sin
// cuentas ni claves de API) y hace las cuentas: nunca opera, ni mueve dinero,
// ni recomienda nada. Se usa desde la web, con la app del móvil y con el
// asistente. Todo lo de cada persona va cifrado (platform/seal).
package cartera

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
	return app.App{Name: "cartera", Title: "Cartera", Migrations: migrations, Keys: &app.Keys{}, Setup: setup, Exports: exports, API: describe}
}

func setup(env *app.Env) error {
	svc := newService(store{db: env.DB, box: env.Box}, newMarket(defaultURLs), env.Log, time.Now)
	reg := newOps(env, svc) // antes que las tareas: pone el cerrojo con el que escriben
	reg.Mount()
	env.Go("precios y alertas", svc.tasks.Run)
	env.Go("lo caducado", jobs.New(env.Log, time.Now, &jobs.Job{Name: "lo caducado", Do: reg.Purge}).Run)
	addTools(env, svc)
	_, err := newWeb(env, svc)
	return err
}
