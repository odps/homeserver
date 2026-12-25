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
)

//go:embed migrations/*.sql
var migrations embed.FS

// Spec describe la app para cmd/hs.
func Spec() app.App {
	return app.App{Name: "series", Title: "Series y pelis", Migrations: migrations, Keys: &app.Keys{Contexts: map[string]string{"posters.sealed": ""}}, Setup: setup}
}

func setup(env *app.Env) error {
	svc := &service{store: store{env.DB, env.Box}, tv: newTVmaze(defaultURLs, false), log: env.Log, now: time.Now}
	env.Go("estrenos y avisos", svc.run)
	(&web{svc: svc}).routes(env.Mux)
	addTools(env.MCP, svc)
	return nil
}
