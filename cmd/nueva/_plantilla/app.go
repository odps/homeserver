// Package plantilla guarda apuntes de cada persona, desde la web o con el asistente. Lo
// que escribe cada una va cifrado (platform/seal) y solo lo ve ella.
package plantilla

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
	return app.App{Name: "plantilla", Title: "Plantilla", Migrations: migrations, Keys: &app.Keys{}, Setup: setup, Exports: exports, API: describe}
}

// exports es lo que cada persona se lleva en «Exportar mis datos» (platform/app/exportar.go).
var exports = []app.Export{{Name: "apuntes", Table: "items", Columns: "id, created_at", Sealed: "sealed"}}

func setup(env *app.Env) error {
	s := &store{db: env.DB, box: env.Box, now: time.Now}
	o := newOps(env, s)
	o.reg.Mount()
	env.Go("lo caducado", jobs.New(env.Log, time.Now, &jobs.Job{Name: "lo caducado", Do: o.reg.Purge}).Run)
	return addWeb(env, s, o)
}
