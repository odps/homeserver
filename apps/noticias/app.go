// Package noticias prepara cada mañana un digest de noticias para cada cuenta: lo
// más importante del día (lo que cubren más medios generales) y una sección
// por cada interés (búsqueda en Google News y feeds RSS propios). La
// relevancia se calcula sin IA; el resumen del día, opcional, lo escribe el
// asistente con su modelo. Los titulares enlazan siempre al medio.
package noticias

import (
	"embed"
	"time"

	"homeserver/platform/app"
)

//go:embed migrations/*.sql
var migrations embed.FS

// Spec describe la app para cmd/hs.
func Spec() app.App {
	return app.App{Name: "noticias", Title: "Noticias", Migrations: migrations, Steps: steps, Keys: &app.Keys{}, Setup: setup}
}

func setup(env *app.Env) error {
	svc := &service{store: newStore(env.DB, env.Box), fetch: newFetcher(false), log: env.Log, once: env.Once,
		summarizer:  assistantSummarizer(env.Config("ASSISTANT_URL", "http://127.0.0.1:8103"), env.SignInternal),
		redditPause: 8 * time.Second}
	env.Go("feeds y digests", svc.run)
	(&web{svc: svc}).routes(env.Mux)
	addTools(env.MCP, svc)
	return nil
}
