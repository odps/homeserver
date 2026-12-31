// Package asistente es Talia, el asistente del homeserver, por Telegram y en su página:
// responde solo a su dueño,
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
	"html/template"

	"homeserver/platform/app"
	"homeserver/platform/httpx"
	"homeserver/platform/ui"
)

var (
	//go:embed migrations/*.sql
	migrations embed.FS
	//go:embed web
	webFS embed.FS
)

// Spec describe la app para cmd/hs.
func Spec() app.App {
	return app.App{Name: "asistente", Title: "Talia", Migrations: migrations, Steps: steps, Keys: &app.Keys{}, Setup: setup, Exports: exports}
}

func setup(env *app.Env) error {
	a := newAgent(store{env.DB, env.Box}, env.Log, env.DataDir, env.Config)
	a.loop, a.once = env.Go, env.Once
	env.ExportsTo = func(user string) bool { return a.cfg().AppsUser == user }
	// Poder borrar desde el chat en otra app es otra línea aquí, a propósito.
	a.apps.ops = map[string]opsApp{"gastos": {env.Config("GASTOS_URL", "http://127.0.0.1:8110"), env.SignTo("gastos")}}
	a.piezas().directo.parando = env.Parando()
	site, err := webSite(env)
	if err != nil {
		return err
	}
	a.chatRutas(site)
	a.memoriaRutas(site)
	env.Mux.HandleFunc("POST /interno/resumir", a.internalSummary)
	newMotor(a).rutas(env.Mux)
	env.Go("asistente", a.run)
	return nil
}

func webSite(env *app.Env) (*httpx.Site, error) {
	return httpx.New(env, ui.App{
		Title: "Talia", Web: webFS,
		Accent: ui.Accent{Light: "#8a36ab", Dark: "#c48fe2"},
		Tabs: []ui.Tab{
			{Key: "chat", Label: "Chat", Path: "/", Icon: `<path d="M5 5.5h14a1.5 1.5 0 0 1 1.5 1.5v8.5A1.5 1.5 0 0 1 19 17h-7.5L7 20.5V17H5a1.5 1.5 0 0 1-1.5-1.5V7A1.5 1.5 0 0 1 5 5.5z"/>`},
			{Key: "recuerdos", Label: "Recuerdos", Path: "/recuerdos", Icon: `<path d="M7 4h10a1 1 0 0 1 1 1v15l-6-4.2L6 20V5a1 1 0 0 1 1-1z"/>`},
		},
		Foot:  "La misma conversación en la web, en la app y en Telegram.",
		Funcs: template.FuncMap{"ejemplos": func() []string { return ejemplos }, "quePaso": quePaso},
	})
}
