package gateway

import (
	"net/http"
	"net/url"
	"strings"
	"time"

	"homeserver/platform/httpx"
	"homeserver/platform/identidad"
	"homeserver/platform/proxykey"
)

// La identidad que la pasarela da a las apps. Va dos veces: en X-Auth-*, que valen con la
// clave compartida (proxykey.go), y firmada en HS-Identity (platform/identidad), que vale
// sola, para una app y un minuto. Las apps creen la firmada si viene; la otra se queda
// hasta que ninguna la necesite, que es lo que cuenta usoIdentidad.

// deIdentidad son las cabeceras que solo pone la pasarela o, HS-Interna, una app a otra.
var deIdentidad = []string{"X-Auth-User", "X-Auth-Name", "X-Auth-Role", identidad.Header, identidad.HeaderInterna, proxykey.Header, httpx.JuntasHeader}

// limpiaIdentidad quita lo que haya mandado un cliente haciéndose pasar por la pasarela.
func (g *gateway) limpiaIdentidad(h http.Header) {
	for _, k := range deIdentidad {
		h.Del(k)
	}
}

// firmar pone en una petición a app quién la hace. Con quien vacío (un icono, /health),
// solo la clave. En un proxy se llama dentro de Rewrite: antes, el cliente podría hacer
// que se quitara, nombrándola en Connection.
func (g *gateway) firmar(h http.Header, app string, q quien) {
	g.limpiaIdentidad(h)
	if key := g.appKey.get(); key != "" {
		h.Set(proxykey.Header, key)
	}
	if q.User == "" {
		return
	}
	h.Set("X-Auth-User", q.User)
	h.Set("X-Auth-Name", url.QueryEscape(q.Name)) // puede llevar tildes
	h.Set("X-Auth-Role", q.Role)
	if j := g.juntas(app, q.User); len(j) > 0 {
		h.Set(httpx.JuntasHeader, strings.Join(j, ","))
	}
	// Las de otro repositorio (Dossier) aún no la entienden.
	if g.firma == nil || g.apps[app].Kind == "node" {
		return
	}
	firmada := identidad.Quien{Aud: app, Sub: q.Cuenta, Usr: q.User, Name: q.Name, Role: q.Role, AMR: q.AMR, Via: q.Via}
	if !q.Auth.IsZero() {
		firmada.AuthTime = q.Auth.Unix()
	}
	// La hora de verdad, no g.clock: la app la compara con la suya.
	h.Set(identidad.Header, g.firma.Firma(firmada, time.Now()))
}

// quienAvisa es la persona en cuyo nombre la pasarela pide los avisos a una app.
func (g *gateway) quienAvisa(usuario string, u appUser) quien {
	c, _ := g.cuentaDe(usuario) // sin id también vale: el dueño en las apps es el nombre
	return quien{Cuenta: c.ID, User: usuario, Name: u.Name, Role: u.Role, Via: "avisos"}
}

// clavePublica da a las apps la clave con la que comprobar la firma (identidad.Ruta). No
// es un secreto, pero solo le hace falta a quien está dentro: lo que llega de fuera trae
// siempre X-Forwarded-For, que lo pone Funnel.
func (g *gateway) clavePublica(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet || len(r.Header.Values("X-Forwarded-For")) > 0 {
		g.noEncontrado(w, r)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	if g.firma == nil {
		http.Error(w, "sin clave", http.StatusServiceUnavailable)
		return
	}
	b, err := g.firma.Respuesta(g.appKey.get(), r.URL.Query().Get("n"))
	switch {
	case err == nil:
		w.Header().Set("Content-Type", "application/json")
		w.Write(b)
	case err == identidad.ErrSinClave: // el updater aún no ha creado proxy.key
		http.Error(w, "sin clave", http.StatusServiceUnavailable)
	default:
		http.Error(w, "petición no válida", http.StatusBadRequest)
	}
}

// usoIdentidad es lo que cuenta cada app de cómo le llega la identidad, desde que
// arrancó. No dice de quién.
type usoIdentidad struct {
	Firmadas       int64     `json:"firmadas"`
	SoloClave      int64     `json:"solo_clave"`       // sin firma, con la clave compartida
	SinComprobar   int64     `json:"sin_comprobar"`    // firmadas, pero sin clave pública a mano
	Malas          int64     `json:"malas"`            // rechazadas
	Desde          time.Time `json:"desde"`            // cuándo empezó a contar
	UltimaSinFirma time.Time `json:"ultima_sin_firma"` // la última de solo_clave o sin_comprobar; cero, ninguna
}

// diasSinClave son los que tiene que llevar una app sin necesitar la clave compartida
// para poder quitársela.
const diasSinClave = 7

// lista dice si a la app se le puede quitar ya la clave compartida.
func (u *usoIdentidad) lista(now time.Time) bool {
	if u == nil || u.Desde.IsZero() {
		return false
	}
	desde := u.Desde
	if u.UltimaSinFirma.After(desde) {
		desde = u.UltimaSinFirma
	}
	return now.Sub(desde) >= diasSinClave*24*time.Hour
}

// listasSinClave cuenta a cuántas apps se les puede quitar la clave compartida, y de
// cuántas. Las de otro repositorio no cuentan: la siguen usando.
func (g *gateway) listasSinClave(apps []appStatus, now time.Time) (listas, total int) {
	for _, a := range apps {
		if g.apps[a.Name].Kind == "node" {
			continue
		}
		total++
		if a.Identidad.lista(now) {
			listas++
		}
	}
	return listas, total
}
