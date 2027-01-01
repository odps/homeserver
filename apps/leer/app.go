// Package leer es «Guardados», que se ve dentro de Noticias: enlaces que cada persona guarda para leerlos con
// calma, desde la web o mandándoselos a Talia. El servidor descarga la página
// (solo HTTPS, nunca de la red local), saca el texto limpio con
// go-readability y lo guarda como bloques de texto: nunca se sirve el HTML
// descargado. Listas de pendientes, favoritos y archivados, etiquetas y
// búsqueda. Todo lo de cada persona va cifrado (platform/seal).
package leer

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
	return app.App{Name: "leer", Title: "Guardados", Migrations: migrations, Keys: &app.Keys{Contexts: map[string]string{"articles.body": sealBody}}, Setup: setup, Exports: exports, API: describe}
}

func setup(env *app.Env) error {
	svc := newService(env, newFetcher(), time.Now)
	reg := newOps(env, svc)
	reg.Mount()
	env.Go("reintentos y aviso semanal", svc.tasks.Run)
	env.Go("lo caducado", jobs.New(env.Log, time.Now, &jobs.Job{Name: "lo caducado", Do: reg.Purge}).Run)
	addTools(env, svc)
	_, err := newWeb(env, svc)
	return err
}
