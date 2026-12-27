package app

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"sync/atomic"
	"time"

	"homeserver/platform/identidad"
	"homeserver/platform/proxykey"
)

// A una app se llega por 127.0.0.1, y ahí cualquier app del móvil puede mandarle un
// X-Auth-User inventado. Lo que demuestra de quién viene la petición es:
//
//   - la identidad firmada de la pasarela (identidad.Header), que dice quién es la
//     persona, para esta app y ahora;
//   - la clave compartida (proxykey.Header), con las X-Auth-* tal como llegan: es lo que
//     mandaban las versiones de antes, y sigue valiendo si no viene la firmada;
//   - entre apps, la llamada firmada (identidad.HeaderInterna, internas.go).
//
// Una firma que no vale no se arregla con la clave compartida. Sin nada de esto, la
// petición llega como anónima, sin cabeceras de identidad, y los handlers responden como
// siempre sin usuario (401/403). /health no pide usuario y sigue abierto.

// identityHeaders son las cabeceras de identidad que leen las apps (UserFrom).
var identityHeaders = []string{"X-Auth-User", "X-Auth-Name", "X-Auth-Role", viaHeader}

// viaHeader dice por dónde ha entrado la persona. Solo la pone la puerta, desde la firma:
// la que llegue se borra siempre, venga de quien venga.
const viaHeader = "X-Auth-Via"

// proxyMode es cómo trata la app la clave de la pasarela.
type proxyMode int

const (
	// proxyRequired: hay clave; solo se cree la identidad con ella o firmada.
	proxyRequired proxyMode = iota
	// proxyBroken: HS_PROXY_KEY_FILE apunta a un fichero que no se puede
	// leer. Se rechaza toda identidad (falla cerrado) hasta que se arregle.
	proxyBroken
	// proxyDev: sin HS_PROXY_KEY_FILE y con HS_DEV=1. Se confía en las
	// cabeceras vengan de quien vengan: solo para desarrollo.
	proxyDev
)

const (
	// envDev permite arrancar sin clave. Con HS_PROXY_KEY_FILE no cambia nada.
	envDev = "HS_DEV"
	// envGateway es la dirección de la pasarela, a la que se pide su clave pública.
	envGateway     = "HS_GATEWAY_URL"
	defaultGateway = "http://127.0.0.1:8100"
)

// errNoProxyKey para el arranque, en vez de arrancar rechazando a todos: así
// /health no responde y el updater vuelve solo a la versión anterior. Si la app
// arrancase, /health daría 200, la versión se quedaría puesta y nadie podría
// entrar.
var errNoProxyKey = errors.New("falta " + proxykey.EnvFile + ": sin la clave de la pasarela no se puede comprobar quién llama. " +
	"En el servidor la pone el updater al reescribir el script de arranque (reinícialo); en desarrollo, " + envDev + "=1")

// loadProxyKey lee la clave según HS_PROXY_KEY_FILE. Nunca la registra.
func loadProxyKey(conf Lookup, log *slog.Logger) (string, proxyMode, error) {
	path := conf(proxykey.EnvFile)
	if path == "" {
		if conf(envDev) != "1" {
			return "", proxyBroken, errNoProxyKey
		}
		log.Warn("ATENCIÓN: " + envDev + "=1; la app cree X-Auth-User sin comprobar que viene de la pasarela. Solo para desarrollo")
		return "", proxyDev, nil
	}
	key, err := proxykey.Load(path)
	if err != nil {
		log.Error("ATENCIÓN: no se puede leer la clave de la pasarela; se rechazan todas las identidades y las llamadas internas hasta reiniciar con la clave", "err", err)
		return "", proxyBroken, nil
	}
	log.Info("clave de la pasarela cargada")
	return key, proxyRequired, nil
}

// door es la puerta de una app: decide quién es quien llama antes de que ningún handler
// (web o MCP) lo lea.
type door struct {
	app    string
	key    string
	mode   proxyMode
	log    *slog.Logger
	signed *identidad.Comprobador
	usage  usage
}

func newDoor(app, key string, mode proxyMode, gateway string, log *slog.Logger) *door {
	d := &door{app: app, key: key, mode: mode, log: log, signed: identidad.NuevoComprobador(gateway, key)}
	d.usage.since = time.Now()
	return d
}

// usage cuenta cómo llega la identidad, sin decir de quién: es lo que dirá cuándo se
// puede quitar la clave compartida. Se ve en /health.
type usage struct {
	since     time.Time
	good      atomic.Int64 // firmadas y buenas
	keyOnly   atomic.Int64 // sin firma, con la clave compartida
	unchecked atomic.Int64 // firmadas, y creídas por la clave: no había con qué comprobarlas
	bad       atomic.Int64 // rechazadas
	last      atomic.Int64 // segundo de la última keyOnly o unchecked
	warned    atomic.Bool
}

func (u *usage) unsigned(n *atomic.Int64) {
	n.Add(1)
	u.last.Store(time.Now().Unix())
}

// report es como sale en /health; lo lee la pasarela (usoIdentidad).
func (u *usage) report() map[string]any {
	m := map[string]any{"firmadas": u.good.Load(), "solo_clave": u.keyOnly.Load(), "sin_comprobar": u.unchecked.Load(),
		"malas": u.bad.Load(), "desde": u.since.UTC().Format(time.RFC3339)}
	if t := u.last.Load(); t > 0 {
		m["ultima_sin_firma"] = time.Unix(t, 0).UTC().Format(time.RFC3339)
	}
	return m
}

// verdict es lo que la puerta ha decidido de una petición.
type verdict struct {
	person   bool // las X-Auth-* valen
	internal bool // puede ser una llamada entre apps (Internal)
	gateway  bool // trae la clave compartida y no viene de fuera: puede ver los contadores
}

type verdictKey struct{}

func verdictOf(r *http.Request) (v verdict, ok bool) {
	v, ok = r.Context().Value(verdictKey{}).(verdict)
	return v, ok
}

// notInternal dice si la puerta ha rechazado la petición como llamada entre apps. Sin
// puerta (los tests que llaman al handler) no la ha rechazado nadie.
func notInternal(r *http.Request) bool {
	v, ok := verdictOf(r)
	return ok && !v.internal
}

// guard mira quién llama y quita de la petición lo que lo demuestra.
func (d *door) guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Header.Del(viaHeader)
		v := d.judge(r)
		if !v.person {
			for _, h := range identityHeaders {
				r.Header.Del(h)
			}
		}
		for _, h := range []string{proxykey.Header, identidad.Header, identidad.HeaderInterna} {
			r.Header.Del(h)
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), verdictKey{}, v)))
	})
}

func (d *door) judge(r *http.Request) (v verdict) {
	switch d.mode {
	case proxyDev:
		return verdict{person: true, internal: true}
	case proxyRequired:
	default:
		return verdict{}
	}
	shared := proxykey.Equal(r.Header.Get(proxykey.Header), d.key)
	v.gateway = shared && r.Header.Get("X-Forwarded-Prefix") == ""

	if signed := r.Header.Values(identidad.Header); len(signed) > 0 {
		v.person = d.checkSigned(r, signed, shared)
		return v
	}
	if inner := r.Header.Values(identidad.HeaderInterna); len(inner) > 0 {
		var from string
		err := identidad.ErrMala
		if len(inner) == 1 {
			from, err = identidad.CompruebaInterna(d.key, inner[0], d.app, r.URL.Path, time.Now())
		}
		if v.internal = err == nil && callAllowed(from, d.app, r.URL.Path); v.internal {
			d.usage.good.Add(1)
		} else {
			d.usage.bad.Add(1)
		}
		return v // una llamada entre apps no trae persona
	}
	if shared {
		if r.Header.Get("X-Auth-User") != "" || isInternalPath(r.URL.Path) {
			d.usage.unsigned(&d.usage.keyOnly)
		}
		v.person, v.internal = true, true
	}
	return v
}

// checkSigned dice si se cree a la persona de una petición firmada. Si la firma es buena,
// las X-Auth-* pasan a ser lo que dice ella.
func (d *door) checkSigned(r *http.Request, signed []string, shared bool) bool {
	var who identidad.Quien
	err := identidad.ErrMala
	if len(signed) == 1 {
		who, err = d.signed.Comprueba(r.Context(), signed[0], d.app, time.Now())
	}
	switch {
	case err == nil:
		r.Header.Set("X-Auth-User", who.Usr)
		r.Header.Set("X-Auth-Name", url.QueryEscape(who.Name))
		r.Header.Set("X-Auth-Role", who.Role)
		r.Header.Set(viaHeader, who.Via)
		d.usage.good.Add(1)
		if d.usage.warned.CompareAndSwap(true, false) {
			d.log.Info("la pasarela ya da su clave pública: las identidades se comprueban")
		}
		return true
	case errors.Is(err, identidad.ErrSinClave) && shared:
		// Rechazarla no protegería: quien tiene la clave compartida se ahorra la firma y
		// entra igual. Y con la pasarela en otro puerto se quedarían todos fuera.
		d.usage.unsigned(&d.usage.unchecked)
		if d.usage.warned.CompareAndSwap(false, true) {
			d.log.Warn("la pasarela no da su clave pública: vale la clave compartida. Si escucha en otra dirección, ponla en " + envGateway)
		}
		return true
	case errors.Is(err, identidad.ErrMala):
		d.usage.bad.Add(1)
	}
	return false
}
