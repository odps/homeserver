// Package casa es la app de la casa y sus gastos corrientes (fase 1): el precio de
// la luz por horas (PVPC de Red Eléctrica) con las horas y los bloques más
// baratos, el plan de mantenimiento (caldera, filtros, revisión del gas…)
// con avisos cuando toca, y las lecturas de los contadores de luz, agua y
// gas con lo consumido. Se usa desde la web y con el asistente. Todo lo de
// cada persona va cifrado (platform/seal); los precios, que son públicos,
// no.
package casa

import (
	"embed"
	"time"

	"homeserver/platform/app"
)

//go:embed migrations/*.sql
var migrations embed.FS

// Spec describe la app para cmd/hs.
func Spec() app.App {
	return app.App{Name: "casa", Title: "Casa", Migrations: migrations, Keys: &app.Keys{}, Setup: setup}
}

func setup(env *app.Env) error {
	svc := &service{store: store{env.DB, env.Box}, ree: newREE(defaultREE, false), log: env.Log, now: time.Now, once: env.Once}
	env.Go("precios y avisos", svc.run)
	(&web{svc: svc}).routes(env.Mux)
	addTools(env.MCP, svc)
	return nil
}
