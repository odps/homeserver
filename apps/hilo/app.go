// Package hilo da una lectura al día sobre algo que no se habría buscado, con continuidad: una
// madriguera es una pregunta grande recorrida en pasos, y un paso se abre cuando ya se han leído
// las ideas que necesita. Aquí están lo de cada persona, las reglas de qué se escribe y cuándo, y
// la cola; escribir es cosa de telar. El modelo y el buscador son los del asistente, al que se le
// pide por dentro (motor.go).
//
// Lo que se lee dice lo que le interesa a alguien: va cifrado (platform/seal) y solo lo ve su
// dueño. Fuera del servidor salen los temas, nunca de quién son.
package hilo

import (
	"context"
	"embed"
	"time"

	"homeserver/apps/hilo/telar"
	"homeserver/platform/app"
	"homeserver/platform/jobs"
)

//go:embed migrations/*.sql
var migrations embed.FS

// Spec describe la app para cmd/hs.
func Spec() app.App {
	return app.App{Name: "hilo", Title: "Hilo", Migrations: migrations,
		Keys: &app.Keys{Contexts: map[string]string{"steps.reading": sealReading}}, Setup: setup, Exports: exports, API: describe}
}

func setup(env *app.Env) error {
	m := newMotor(env.Config("ASISTENTE_URL", "http://127.0.0.1:8103"), env.SignTo("asistente"))
	s := newService(env, m, func(m telar.Motor) weaver { return telar.New(m, env.Log) }, time.Now)
	o := newOps(env, s, s.ready)
	o.reg.Mount()
	env.Mux.HandleFunc("POST /interno/hoy", s.internalToday)
	env.Go("lo caducado", jobs.New(env.Log, time.Now, &jobs.Job{Name: "lo caducado", Do: s.purge}).Run)
	env.Go("escribir", s.queue.run)
	env.Go("dejar de escribir al parar", func(ctx context.Context) {
		select {
		case <-env.Parando():
			s.queue.stop()
		case <-ctx.Done():
		}
	})
	return addWeb(env, o)
}
