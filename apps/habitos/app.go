// Package habitos son los hábitos y un diario corto de cada día. Hábitos de sí o no
// o de cantidad con objetivo (8 vasos de agua, 20 min de lectura), diarios,
// de unos días de la semana o unas veces por semana, con su racha, lo
// cumplido por semana y por mes, su calendario y un recordatorio por Telegram
// a la hora que se elija si aún no está hecho. El diario apunta el ánimo, la
// energía, las horas de sueño, una nota y etiquetas, y cruza esos datos con
// los hábitos con medias simples (sin IA). Se usa desde la web y con el
// asistente, y se ve dentro de la Agenda (platform/juntas). Todo lo de cada persona
// va cifrado (platform/seal). Los entrenamientos van en Entreno: aquí los
// hábitos son genéricos.
package habitos

import (
	"embed"
	"time"

	"homeserver/platform/app"
)

//go:embed migrations/*.sql
var migrations embed.FS

// Spec describe la app para cmd/hs.
func Spec() app.App {
	return app.App{Name: "habitos", Title: "Hábitos", Migrations: migrations, Keys: &app.Keys{}, Setup: setup, Exports: exports, API: describe}
}

func setup(env *app.Env) error {
	svc := newService(env, time.Now)
	newOps(env, svc).Mount()
	env.Go("recordatorios", svc.tasks.Run)
	addTools(env, svc)
	_, err := newWeb(env, svc)
	return err
}
