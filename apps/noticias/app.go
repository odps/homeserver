// Package noticias prepara cada mañana un digest de noticias para cada cuenta: lo
// más importante del día (lo que cubren más medios generales) y una sección
// por cada interés (búsqueda en Google News y feeds RSS propios). La
// relevancia se calcula sin IA; el resumen del día, opcional, lo escribe el
// asistente con su modelo. Los titulares enlazan siempre al medio.
package noticias

import (
	"embed"
	"net/http"
	"time"

	"homeserver/platform/app"
	"homeserver/platform/jobs"
)

//go:embed migrations/*.sql
var migrations embed.FS

// Spec describe la app para cmd/hs.
func Spec() app.App {
	return app.App{Name: "noticias", Title: "Noticias", Migrations: migrations, Steps: steps, Keys: &app.Keys{}, Setup: setup, Exports: exports, API: describe}
}

func setup(env *app.Env) error {
	svc := newService(env, newFetcher(), assistantSummarizer(env.Config("ASSISTANT_URL", "http://127.0.0.1:8103"), env.SignTo("asistente")))
	svc.leer = &leerClient{env.Config("LEER_URL", "http://127.0.0.1:8114"), &http.Client{}, env.SignTo("leer")}
	env.Go("feeds y digests", svc.run)
	reg := newOps(env, svc)
	reg.Mount()
	env.Go("lo caducado", jobs.New(env.Log, time.Now, &jobs.Job{Name: "lo caducado", Do: reg.Purge}).Run)
	addTools(env, svc)
	_, err := newWeb(env, svc)
	return err
}
