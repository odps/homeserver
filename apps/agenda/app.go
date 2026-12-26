// Package agenda es la agenda personal: calendario y tareas, contactos y correo, con
// avisos y un resumen cada mañana por Telegram. Se usa sobre todo a través
// del asistente (tools MCP); la web sirve para ver y retocar, y el móvil se
// sincroniza por CalDAV y CardDAV (DAVx5). El correo se lee por IMAP y la IA
// solo deja borradores: nunca envía.
package agenda

import (
	"embed"
	"time"

	"homeserver/platform/app"
	"homeserver/platform/geo"
)

//go:embed migrations/*.sql
var migrations embed.FS

// Spec describe la app para cmd/hs.
func Spec() app.App {
	return app.App{Name: "agenda", Title: "Agenda", Migrations: migrations, Steps: steps, Keys: &app.Keys{
		Contexts: map[string]string{"users.prefs_sealed": sealPrefs},
		// Los secretos del correo van con su propia clave (crypt.go).
		Extra: []app.ExtraKey{{File: "clave-correo", Columns: []string{"mail_accounts.secret"}, Open: func(key, b []byte) error {
			s, err := newSealer(key)
			if err == nil {
				_, err = s.open(b)
			}
			return err
		}}}},
		Setup: setup}
}

func setup(env *app.Env) error {
	assistant := env.Config("ASSISTANT_URL", "http://127.0.0.1:8103")
	gym := env.Config("ENTRENO_URL", "http://127.0.0.1:8106")
	wallet := env.Config("CARTERA_URL", "http://127.0.0.1:8109")
	seal, err := loadSealer(env.DataDir)
	if err != nil {
		return err
	}
	st := store{env.DB, env.Box}
	svc := &service{store: st, mail: newMailer(st, seal, env.Log, env.Once), log: env.Log, summarizer: assistantSummarizer(assistant, env.SignTo("asistente")),
		gym: gymToday(gym, env.SignTo("entreno")), wallet: appToday("cartera", wallet, env.SignTo("cartera")), extras: newExtras(env.Config, env.SignTo), now: time.Now, once: env.Once,
		geo: geo.New(), looked: make(chan struct{}, 1)}
	env.Go("avisos", svc.run)
	env.Go("correo", svc.runMail)
	addTools(env, svc)
	_, err = newWeb(env, svc, newDAV(st, env.Log))
	return err
}
