package app

import (
	"net"
	"net/http"
	"slices"
	"strings"
	"time"

	"homeserver/platform/identidad"
	"homeserver/platform/proxykey"
)

// internalPrefix es donde están las rutas a las que una app llama a otra.
const internalPrefix = "/interno/"

// internalCalls son todas las llamadas que una app puede hacer a otra. Una nueva se
// apunta aquí: sin eso, la app a la que llama la rechaza.
var internalCalls = []struct {
	from, to []string
	path     string
}{
	{[]string{"agenda", "noticias"}, []string{"asistente"}, "/interno/resumir"},
	// El modelo y el buscador, sin sus claves (apps/asistente/motor.go).
	{[]string{"hilo"}, []string{"asistente"}, "/interno/ia"},
	{[]string{"hilo"}, []string{"asistente"}, "/interno/buscar"},
	{[]string{"hilo"}, []string{"asistente"}, "/interno/pagina"},
	{[]string{"agenda"}, []string{"cartera", "casa", "coche", "entreno", "gastos", "habitos", "hilo", "leer", "noticias", "series"}, "/interno/hoy"},
	{[]string{"agenda"}, []string{"habitos"}, "/interno/dia"},
	{[]string{"noticias"}, []string{"leer"}, "/interno/guardar"},
	{[]string{"noticias"}, []string{"leer"}, "/interno/guardados"},
	{[]string{"entreno"}, []string{"agenda"}, "/interno/entreno/rutinas"},
	{[]string{"papeles"}, []string{"agenda"}, "/interno/papeles/vencimientos"},
	// El botón que confirma lo que ha pedido el asistente (platform/ops).
	{[]string{"asistente"}, []string{"gastos"}, "/interno/ops/confirmar"},
}

func callAllowed(from, to, path string) bool {
	for _, c := range internalCalls {
		if c.path == path && slices.Contains(c.from, from) && slices.Contains(c.to, to) {
			return true
		}
	}
	return false
}

// SignTo da la función que firma una petición a esa app del servidor, a una de sus rutas
// /interno/… (internalCalls). Se llama con la petición ya hecha: la firma vale para su
// ruta. Solo hacia 127.0.0.1: ni la clave ni la firma salen nunca del móvil.
//
// La clave compartida va también mientras quede alguna app que no entienda la firma.
func (e *Env) SignTo(app string) func(*http.Request) {
	return func(req *http.Request) {
		if e.proxyKey == "" || !proxykey.Loopback(req.URL) {
			return
		}
		req.Header.Set(proxykey.Header, e.proxyKey)
		req.Header.Set(identidad.HeaderInterna, identidad.FirmaInterna(e.proxyKey, e.Name, app, req.URL.Path, time.Now()))
	}
}

// Internal dice si la petición es de otra app del servidor que puede hacerla: viene de
// 127.0.0.1, firmada con SignTo, y ni ha pasado por la pasarela (que siempre pone
// X-Forwarded-Prefix) ni trae una persona. Lo usan las rutas /interno/…. La firma ya la
// ha mirado la puerta (proxy.go).
func Internal(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	ip := net.ParseIP(host)
	return err == nil && ip != nil && ip.IsLoopback() && r.Header.Get("X-Forwarded-Prefix") == "" &&
		r.Header.Get(identidad.Header) == "" && !notInternal(r)
}

func isInternalPath(path string) bool { return strings.HasPrefix(path, internalPrefix) }
