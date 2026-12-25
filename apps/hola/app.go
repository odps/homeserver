// Package hola es la app de prueba de la plataforma: una tabla, una página y dos tools
// MCP. Sirve para comprobar el ciclo push → CI → despliegue → vuelta atrás. No
// sale en los lanzadores («hidden» en deploy/apps.json); los saludos los ven
// todas las cuentas que tengan la app.
package hola

import (
	"context"
	"embed"
	"errors"
	"html/template"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"homeserver/platform/app"
	"homeserver/platform/version"
)

//go:embed migrations/*.sql
var migrations embed.FS

// Spec describe la app para cmd/hs.
func Spec() app.App {
	return app.App{Name: "hola", Title: "Hola (app de prueba)", Migrations: migrations, Setup: setup}
}

var page = sync.OnceValue(func() *template.Template {
	return template.Must(template.New("").Parse(`<!doctype html>
<html lang="es"><meta charset="utf-8"><meta name="viewport" content="width=device-width">
<title>Hola</title>
<h1>Hola</h1>
<p>Versión {{.Version}}</p>
<form method="post" action="saludos"><input name="texto" required maxlength="500"> <button>Guardar</button></form>
<ul>{{range .Saludos}}<li>{{.Texto}} <small>{{.Creado.Format "02/01/2006 15:04"}}</small></li>{{end}}</ul>
</html>`))
})

type saludarIn struct {
	Texto string `json:"texto" jsonschema:"texto del saludo, hasta 500 caracteres"`
}

type listarIn struct {
	Limite int `json:"limite,omitempty" jsonschema:"número máximo de saludos (por defecto 20)"`
}

type listarOut struct {
	Saludos []Saludo `json:"saludos"`
}

func setup(env *app.Env) error {
	s := store{env.DB}
	addWeb(env.Mux, s, env.Log)
	addTools(env.MCP, s)
	return nil
}

// user exige la identidad que pone la pasarela: ninguna ruta responde sin ella.
func user(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !app.User(r).IsUser() {
			http.Error(w, "entra desde la pasarela", http.StatusUnauthorized)
			return
		}
		h(w, r)
	}
}

// identity exige que el token de la tool actúe en nombre de una persona.
func identity(req *mcp.CallToolRequest) (app.Identity, error) {
	if req.Extra != nil {
		if who := app.UserFrom(req.Extra.Header); who.IsUser() {
			return who, nil
		}
	}
	return app.Identity{}, errors.New("este token no está asociado a ninguna persona: créalo «en nombre de» un usuario en el panel")
}

func addWeb(mux *http.ServeMux, s store, log *slog.Logger) {
	page() // si la plantilla está mal, que no arranque
	mux.HandleFunc("GET /{$}", user(func(w http.ResponseWriter, r *http.Request) {
		saludos, err := s.list(r.Context(), 50)
		if err != nil {
			log.Error("listar", "err", err)
			http.Error(w, "error interno", http.StatusInternalServerError)
			return
		}
		page().Execute(w, map[string]any{"Version": version.Version, "Saludos": saludos})
	}))
	mux.HandleFunc("POST /saludos", user(func(w http.ResponseWriter, r *http.Request) {
		texto, err := validTexto(r.FormValue("texto"))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if _, err := s.add(r.Context(), texto); err != nil {
			log.Error("guardar", "err", err)
			http.Error(w, "error interno", http.StatusInternalServerError)
			return
		}
		http.Redirect(w, r, "./", http.StatusSeeOther)
	}))
}

func validTexto(s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" || utf8.RuneCountInString(s) > 500 {
		return "", errors.New("el texto debe tener entre 1 y 500 caracteres")
	}
	return s, nil
}

func addTools(server *mcp.Server, s store) {
	mcp.AddTool(server, &mcp.Tool{Name: "hola_saludar", Description: "Guarda un saludo nuevo"},
		func(ctx context.Context, req *mcp.CallToolRequest, in saludarIn) (*mcp.CallToolResult, Saludo, error) {
			if _, err := identity(req); err != nil {
				return nil, Saludo{}, err
			}
			texto, err := validTexto(in.Texto)
			if err != nil {
				return nil, Saludo{}, err
			}
			sal, err := s.add(ctx, texto)
			return nil, sal, err
		})
	mcp.AddTool(server, &mcp.Tool{Name: "hola_listar", Description: "Lista los saludos más recientes"},
		func(ctx context.Context, req *mcp.CallToolRequest, in listarIn) (*mcp.CallToolResult, listarOut, error) {
			if _, err := identity(req); err != nil {
				return nil, listarOut{}, err
			}
			if in.Limite <= 0 || in.Limite > 200 {
				in.Limite = 20
			}
			saludos, err := s.list(ctx, in.Limite)
			if saludos == nil {
				saludos = []Saludo{}
			}
			return nil, listarOut{Saludos: saludos}, err
		})
}
