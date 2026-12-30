// Package series lleva la cuenta de las series, pelis y juegos de cada persona: las
// series se buscan y se siguen en TVmaze (pública, sin clave), con sus
// capítulos, cuál toca ver, los estrenos de la semana y avisos por Telegram
// cuando sale uno; las pelis y los juegos se apuntan a mano. Se usa desde la
// web y con el asistente. Todo lo de cada persona va cifrado (platform/seal).
package series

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
	return app.App{Name: "series", Title: "Series y pelis", Migrations: migrations, Keys: &app.Keys{Contexts: map[string]string{"posters.sealed": ""}}, Setup: setup, Exports: exports, API: describe}
}

func setup(env *app.Env) error {
	svc := newService(env, newTVmaze(defaultURLs), time.Now)
	env.Go("estrenos y avisos", svc.tasks.Run)
	svc.reg.Mount()
	addPosters(env.Mux, svc)
	env.Go("lo caducado", jobs.New(env.Log, time.Now, &jobs.Job{Name: "lo caducado", Do: svc.reg.Purge}).Run)
	addTools(env, svc)
	_, err := newWeb(env, svc)
	return err
}
