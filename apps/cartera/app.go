// Package cartera es la cartera personal de inversión: acciones, ETF, fondos y
// cripto en varias plataformas (DEGIRO, Binance, Kraken…), con su histórico
// de precios, gráficas y alertas por Telegram. Solo mira precios públicos (sin
// cuentas ni claves de API) y hace las cuentas: nunca opera, ni mueve dinero,
// ni recomienda nada. Se usa desde la web y con el asistente. Todo lo de cada
// persona va cifrado (platform/seal).
package cartera

import (
	"embed"
	"time"

	"homeserver/platform/app"
)

//go:embed migrations/*.sql
var migrations embed.FS

// Spec describe la app para cmd/hs.
func Spec() app.App {
	return app.App{Name: "cartera", Title: "Cartera", Migrations: migrations, Keys: &app.Keys{}, Setup: setup}
}

func setup(env *app.Env) error {
	svc := newService(store{env.DB, env.Box}, newMarket(defaultURLs), env.Log, time.Now)
	env.Go("precios y alertas", svc.tasks.Run)
	addTools(env, svc)
	_, err := newWeb(env, svc)
	return err
}
