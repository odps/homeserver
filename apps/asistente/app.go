// Package asistente es el bot de Telegram del homeserver: responde solo a su dueño,
// consulta las apps (libros, cómics…) con sus tools MCP a través de la
// pasarela, busca en internet y guarda notas. El modelo de IA va por una API
// compatible con la de OpenAI (Groq, Gemini, OpenRouter…).
//
// Las claves las escribe el panel en DATA_DIR/claves.env y se releen solas al
// cambiar. El asistente publica su estado en DATA_DIR/estado.json para que el
// panel lo muestre. Avisos y estado del servidor no pasan por aquí: son tareas
// programadas normales.
package asistente

import (
	"embed"
	"net/http"

	"homeserver/platform/app"
)

//go:embed migrations/*.sql
var migrations embed.FS

// Spec describe la app para cmd/hs.
func Spec() app.App {
	return app.App{Name: "asistente", Title: "Asistente", Migrations: migrations, Steps: steps, Keys: &app.Keys{}, Setup: setup}
}

func setup(env *app.Env) error {
	a := newAgent(store{env.DB, env.Box}, env.Log, env.DataDir, env.Config)
	a.loop, a.once = env.Go, env.Once
	// Poder borrar desde el chat en otra app es otra línea aquí, a propósito.
	a.apps.ops = map[string]opsApp{"gastos": {env.Config("GASTOS_URL", "http://127.0.0.1:8110"), env.SignTo("gastos")}}
	a.piezas().directo.parando = env.Parando()
	env.Go("asistente", a.run)
	env.Mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Write([]byte("Asistente del homeserver: se usa desde Telegram y se configura en Administración, Asistente.\n"))
	})
	env.Mux.HandleFunc("POST /interno/resumir", a.internalSummary)
	return nil
}
