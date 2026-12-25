package gateway

import (
	"log/slog"
	"net/http"
	"sync"
	"time"

	"homeserver/platform/proxykey"
)

// appKey es la clave que la pasarela manda a las apps en proxykey.Header
// (~/srv/env/proxy.key, la crea el updater). Si al arrancar aún no existe, se
// vuelve a buscar cada pocos segundos: el updater la crea justo antes de
// reiniciar las apps, y así la pasarela no se queda sin ella. Una vez leída
// no cambia; si el updater la rehace, reinicia también la pasarela.
type appKey struct {
	path string
	log  *slog.Logger

	mu   sync.Mutex
	key  string
	next time.Time // próximo intento de leerla
}

const appKeyRetry = 5 * time.Second

func newAppKey(path string, log *slog.Logger) *appKey {
	k := &appKey{path: path, log: log}
	if k.get() == "" {
		log.Warn("ATENCIÓN: aún no hay clave para las apps (la crea el updater); las apps con clave no aceptarán a los usuarios hasta que exista", "fichero", path)
	}
	return k
}

func (k *appKey) get() string {
	if k == nil {
		return ""
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.key != "" || time.Now().Before(k.next) {
		return k.key
	}
	key, err := proxykey.Load(k.path)
	if err != nil {
		k.next = time.Now().Add(appKeyRetry)
		return ""
	}
	k.key = key
	if !k.next.IsZero() {
		k.log.Info("clave para las apps cargada")
	}
	return key
}

// signApp pone la clave en una petición de la pasarela a una app, o quita
// cualquier copia si no hay clave: nunca llega a una app la que mande un
// cliente.
func (g *gateway) signApp(h http.Header) {
	if key := g.appKey.get(); key != "" {
		h.Set(proxykey.Header, key)
	} else {
		h.Del(proxykey.Header)
	}
}
