// Package plantilla guarda apuntes de cada persona, desde la web o con el asistente. Lo
// que escribe cada una va cifrado (platform/seal) y solo lo ve ella.
package plantilla

import (
	"embed"
	"time"

	"homeserver/platform/app"
)

//go:embed migrations/*.sql
var migrations embed.FS

// Spec describe la app para cmd/hs.
func Spec() app.App {
	return app.App{Name: "plantilla", Title: "Plantilla", Migrations: migrations, Keys: &app.Keys{}, Setup: setup}
}

func setup(env *app.Env) error {
	s := &store{db: env.DB, box: env.Box, now: time.Now}
	addTools(env, s)
	return addWeb(env, s)
}
