// agenda es la agenda personal: calendario y tareas, contactos y correo, con
// avisos y un resumen cada mañana por Telegram. Se usa sobre todo a través
// del asistente (tools MCP); la web sirve para ver y retocar, y el móvil se
// sincroniza por CalDAV y CardDAV (DAVx5). El correo se lee por IMAP y la IA
// solo deja borradores: nunca envía.
package main

import (
	"context"
	"embed"
	"os"
	"time"

	"homeserver/platform/app"
	"homeserver/platform/geo"
	sealpkg "homeserver/platform/seal"
)

//go:embed migrations/*.sql
var migrations embed.FS

func main() {
	dir := os.Getenv("DATA_DIR")
	if dir == "" {
		dir = "data"
	}
	app.Run(app.App{Name: "agenda", Title: "Agenda", Migrations: migrations, Steps: steps, Keys: &app.Keys{Dir: dir,
		Contexts: map[string]string{"users.prefs_sealed": sealPrefs},
		// Los secretos del correo van con su propia clave (crypt.go).
		Extra: []app.ExtraKey{{File: "clave-correo", Columns: []string{"mail_accounts.secret"}, Open: func(key, b []byte) error {
			s, err := newSealer(key)
			if err == nil {
				_, err = s.open(b)
			}
			return err
		}}}},
		Setup: func(env *app.Env) error { return setup(env, dir, env.Box) }})
}

func setup(env *app.Env, dir string, box *sealpkg.Box) error {
	assistant := os.Getenv("ASSISTANT_URL")
	if assistant == "" {
		assistant = "http://127.0.0.1:8103"
	}
	gym := os.Getenv("ENTRENO_URL")
	if gym == "" {
		gym = "http://127.0.0.1:8106"
	}
	wallet := os.Getenv("CARTERA_URL")
	if wallet == "" {
		wallet = "http://127.0.0.1:8109"
	}
	seal, err := loadSealer(dir)
	if err != nil {
		return err
	}
	st := store{env.DB, box}
	svc := &service{store: st, mail: newMailer(st, seal, env.Log), log: env.Log, summarizer: assistantSummarizer(assistant),
		gym: gymToday(gym), wallet: appToday("cartera", wallet), extras: newExtras(), now: time.Now, geo: geo.New(), looked: make(chan struct{}, 1)}
	go svc.run(context.Background())
	(&web{svc: svc, dav: newDAV(st, env.Log)}).routes(env.Mux)
	addTools(env.MCP, svc)
	return nil
}
