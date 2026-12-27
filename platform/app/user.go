package app

import (
	"net/http"
	"net/url"
	"strings"
)

// Identity es quién hace la petición, según las cabeceras que fija la
// pasarela. Las apps solo escuchan en 127.0.0.1 y la pasarela borra las que
// mande el cliente; además, como otras apps del móvil sí llegan a 127.0.0.1,
// solo valen si la pasarela demuestra que es ella (proxy.go).
type Identity struct {
	User string // nombre de usuario; vacío si no hay
	Name string // nombre visible
	Role string // admin, usuario o servicio (token sin usuario)
	// Via es por dónde ha entrado (identidad.Quien.Via): «web», con su sesión en el
	// navegador; «token», con un token en su nombre… Sale solo de la identidad firmada; sin
	// ella está vacío. Es para lo que no se le enseña a un token.
	Via string
}

// IsUser indica si es una cuenta de persona (no un token de servicio).
func (i Identity) IsUser() bool {
	return i.User != "" && i.Role != "servicio" && !strings.HasPrefix(i.User, "token:")
}

// IsAdmin indica si la cuenta puede gestionar el contenido de todos en la app.
func (i Identity) IsAdmin() bool { return i.IsUser() && i.Role == "admin" }

// UserFrom lee la identidad de las cabeceras (de una petición HTTP o de una
// llamada MCP, que también las trae).
func UserFrom(h http.Header) Identity {
	name, err := url.QueryUnescape(h.Get("X-Auth-Name"))
	if err != nil || name == "" {
		name = h.Get("X-Auth-User")
	}
	return Identity{User: h.Get("X-Auth-User"), Name: name, Role: h.Get("X-Auth-Role"), Via: h.Get(viaHeader)}
}

// User es UserFrom para una petición HTTP.
func User(r *http.Request) Identity { return UserFrom(r.Header) }
