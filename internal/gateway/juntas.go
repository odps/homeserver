package gateway

import (
	"net/http"
	"slices"

	"homeserver/platform/httpx"
)

// Las apps que se ven dentro de otra («inside» en deploy/apps.json, platform/juntas).

// dentroDe es la app en la que se ve name para esa cuenta; vacía, va suelta: no está en ninguna
// o la cuenta no tiene la otra.
func (g *gateway) dentroDe(name string, u appUser) string {
	in := g.apps[name].Inside
	if host, ok := g.apps[in]; in == "" || !ok || host.Hidden || !u.allows(in) {
		return ""
	}
	return in
}

// tituloEn es el título de una app diciendo dónde la ve esa cuenta, para las listas que no son
// el inicio: «Guardados, en Noticias».
func (g *gateway) tituloEn(name string, u appUser) string {
	title := g.appTitle(name)
	if in := g.dentroDe(name, u); in != "" {
		title += ", en " + g.appTitle(in)
	}
	return title
}

// dentros es lo mismo para Administración, que llama a las apps por su nombre interno: lo de
// las que van dentro de otra, sin mirar ninguna cuenta.
func (g *gateway) dentros() map[string]string {
	out := map[string]string{}
	for name, a := range g.apps {
		if u := (appUser{Apps: []string{a.Inside}}); g.dentroDe(name, u) != "" {
			out[name] = g.tituloEn(name, u)
		}
	}
	return out
}

// juntas son las apps de la cuenta que van con app: la que la lleva dentro y las que lleva.
func (g *gateway) juntas(app, user string) (out []string) {
	lleva := func(name string) bool { return g.apps[name].Inside == app || g.apps[app].Inside == name }
	if app == "" || g.users == nil {
		return nil
	}
	for name := range g.apps {
		if lleva(name) {
			out = append(out, name)
		}
	}
	if len(out) == 0 {
		return nil // casi todas: sin mirar la cuenta
	}
	u, _ := g.users.get(user)
	out = slices.DeleteFunc(out, func(name string) bool { return !u.allows(name) })
	slices.Sort(out)
	return out
}

// vuelve es la ruta que se pone delante de una redirección de la app name: la suya, o la de una
// de las que van con ella si lo pide (httpx.BackTo).
func (g *gateway) vuelve(resp *http.Response, name string, r *http.Request) string {
	q, _ := quienDe(r)
	if a := resp.Header.Get(httpx.VuelveHeader); a != "" && slices.Contains(g.juntas(name, q.User), a) {
		return "/" + a
	}
	return "/" + name
}
