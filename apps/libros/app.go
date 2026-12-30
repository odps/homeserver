// Package libros es la biblioteca personal: guarda los libros (EPUB, PDF, MOBI, AZW3,
// FB2, FBZ, CBZ) con sus metadatos, los sirve a un lector web basado en
// foliate-js y sincroniza el progreso de lectura entre dispositivos. La
// interfaz es una PWA que también funciona sin conexión.
package libros

import (
	"context"
	"embed"
	"time"

	"homeserver/platform/app"
	"homeserver/platform/jobs"
)

//go:embed migrations/*.sql
var migrations embed.FS

// Spec describe la app para cmd/hs.
func Spec() app.App {
	// Cuatro conexiones: la estantería pide muchas portadas a la vez, y además hay
	// dos tareas de fondo. Con la clave solo se cifra lo de la API (idempotency); los libros y
	// por dónde va cada uno siguen como estaban.
	return app.App{Name: "libros", Title: "Libros", Migrations: migrations, Keys: &app.Keys{}, Setup: setup, Exports: exports, API: describe, MaxConns: 4}
}

func setup(env *app.Env) error {
	f, err := newFiles(env.DataDir)
	if err != nil {
		return err
	}
	series, err := newSeriesService(env.DB, env.DataDir, defaultSeriesURLs, seriesHosts, false, env.Log)
	if err != nil {
		return err
	}
	// Comprueba cada 30 minutos los capítulos nuevos de las series seguidas.
	env.Go("series", func(ctx context.Context) { series.watch(ctx, 30*time.Minute) })
	a := &api{store: store{env.DB}, files: f, log: env.Log, catalog: newCatalog(defaultCatalogURLs, catalogHosts, false, env.Log), series: series,
		metaQueue: make(chan metaJob, 1024)}
	// Busca en internet los datos que les falten a los libros.
	env.Go("datos de los libros", a.metaWorker)
	a.routes(env.Mux)
	reg := newOps(env, a.store, series.store, time.Now)
	reg.Mount()
	addFiles(env.Mux, reg, a)
	env.Go("lo caducado", jobs.New(env.Log, time.Now, &jobs.Job{Name: "lo caducado", Do: reg.Purge}).Run)
	serveWeb(env.Mux)
	addTools(env.MCP, a, series.store)
	return nil
}
