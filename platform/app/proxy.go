package app

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"

	"homeserver/platform/proxykey"
)

// La pasarela demuestra que una petición viene de ella con la cabecera
// proxykey.Header. Sin ella (o con otra clave), la petición puede venir de
// cualquier app del móvil que se conecte a 127.0.0.1: se le quitan las
// cabeceras de identidad y no cuenta como interna, así que llega como anónima
// y los handlers responden como siempre sin usuario (401/403). /health no
// pide usuario y sigue abierto.

// identityHeaders son las cabeceras de identidad que fija la pasarela.
var identityHeaders = []string{"X-Auth-User", "X-Auth-Name", "X-Auth-Role"}

// proxyMode es cómo trata la app la clave de la pasarela.
type proxyMode int

const (
	// proxyRequired: hay clave; solo se cree la identidad con ella.
	proxyRequired proxyMode = iota
	// proxyBroken: HS_PROXY_KEY_FILE apunta a un fichero que no se puede
	// leer. Se rechaza toda identidad (falla cerrado) hasta que se arregle.
	proxyBroken
	// proxyDev: sin HS_PROXY_KEY_FILE y con HS_DEV=1. Se confía en las
	// cabeceras vengan de quien vengan: solo para desarrollo.
	proxyDev
)

// envDev permite arrancar sin clave. Con HS_PROXY_KEY_FILE no cambia nada.
const envDev = "HS_DEV"

// errNoProxyKey para el arranque, en vez de arrancar rechazando a todos: así
// /health no responde y el updater vuelve solo a la versión anterior. Si la app
// arrancase, /health daría 200, la versión se quedaría puesta y nadie podría
// entrar.
var errNoProxyKey = errors.New("falta " + proxykey.EnvFile + ": sin la clave de la pasarela no se puede comprobar quién llama. " +
	"En el servidor la pone el updater al reescribir el script de arranque (reinícialo); en desarrollo, " + envDev + "=1")

// proxyKey es la clave cargada al arrancar, para firmar las llamadas a otras
// apps (SignInternal). Se fija antes de Setup y no cambia.
var proxyKey string

type untrustedKey struct{}

// loadProxyKey lee la clave según HS_PROXY_KEY_FILE. Nunca la registra.
func loadProxyKey(log *slog.Logger) (string, proxyMode, error) {
	path := os.Getenv(proxykey.EnvFile)
	if path == "" {
		if os.Getenv(envDev) != "1" {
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

// guard comprueba la clave de la pasarela antes de que ningún handler (web o
// MCP) lea la identidad, y quita la clave de la petición.
func guard(key string, mode proxyMode, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got := r.Header.Get(proxykey.Header)
		r.Header.Del(proxykey.Header)
		if mode == proxyDev || mode == proxyRequired && proxykey.Equal(got, key) {
			next.ServeHTTP(w, r)
			return
		}
		for _, h := range identityHeaders {
			r.Header.Del(h)
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), untrustedKey{}, true)))
	})
}

// untrusted dice si guard ha rechazado la clave de la petición.
func untrusted(r *http.Request) bool {
	v, _ := r.Context().Value(untrustedKey{}).(bool)
	return v
}

// SignInternal añade la clave a una petición a otra app del servidor (las
// rutas /interno/…). Solo si va a 127.0.0.1: la clave no sale nunca del móvil.
func SignInternal(req *http.Request) {
	if proxyKey != "" && proxykey.Loopback(req.URL) {
		req.Header.Set(proxykey.Header, proxyKey)
	}
}
