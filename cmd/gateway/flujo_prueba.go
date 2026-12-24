package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"sync"
	"time"
)

// Flujo de prueba: una conexión SSE larga para comprobar, antes de hacer el
// chat propio, si Tailscale Funnel aguanta media hora con datos móviles. No
// lleva ningún dato (solo un contador) y exige la sesión del panel. Es
// provisional: cuando la prueba tenga resultado se borran este fichero, su
// test, web/flujo-prueba.html, web/static/flujo-prueba.js y sus rutas en
// server.go.
//
// Uso: en el móvil, sin wifi, entrar en el panel y abrir /_hs/flujo; pulsar
// «Empezar» y dejar la pantalla encendida 35 minutos. Desde una terminal:
//
//	curl -N -H 'Cookie: __Host-hs_session=…' https://<servidor>/_hs/flujo-prueba

const (
	rutaPaginaFlujo = siteBase + "/flujo"
	rutaFlujo       = siteBase + "/flujo-prueba"
	maxFlujos       = 2
)

// flujosAbiertos limita los flujos de prueba a maxFlujos a la vez.
type flujosAbiertos struct {
	mu   sync.Mutex
	list []*flujoAbierto
}

type flujoAbierto struct {
	clave  string
	cortar context.CancelFunc
}

// abrir reserva un hueco. Un flujo con la misma clave sustituye al anterior:
// cuando el móvil cambia de red, el servidor puede tardar minutos en saber que
// la conexión vieja está muerta, y no debe impedir la reconexión.
func (f *flujosAbiertos) abrir(clave string, cortar context.CancelFunc) (cerrar func(), ok bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if clave != "" {
		for _, a := range f.list {
			if a.clave == clave {
				a.cortar()
				f.quitar(a)
				break
			}
		}
	}
	if len(f.list) >= maxFlujos {
		return nil, false
	}
	a := &flujoAbierto{clave, cortar}
	f.list = append(f.list, a)
	return func() {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.quitar(a)
	}, true
}

func (f *flujosAbiertos) quitar(a *flujoAbierto) {
	for i, x := range f.list {
		if x == a {
			f.list = append(f.list[:i], f.list[i+1:]...)
			return
		}
	}
}

// flujoPrueba manda un evento numerado cada latido hasta completar la
// duración. Con Last-Event-ID sigue por el siguiente, así que la prueba dura lo
// mismo aunque haya cortes. Al acabar manda «fin»; quien vuelva después recibe
// 204, que a un EventSource le dice que no reconecte.
func (g *gateway) flujoPrueba() http.Handler {
	abiertos := &flujosAbiertos{}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		l := g.limites()
		total := int(l.flujo / l.latido)
		n, err := strconv.Atoi(r.Header.Get("Last-Event-ID"))
		if err != nil || n < 0 {
			n = 0
		}
		w.Header().Set("Cache-Control", "no-store")
		if n >= total {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		clave := ""
		if p := r.URL.Query().Get("prueba"); p != "" {
			clave = sessionFrom(r).ID + "/" + truncate(p, 40)
		}
		ctx, cortar := context.WithCancel(r.Context())
		defer cortar()
		cerrar, ok := abiertos.abrir(clave, cortar)
		if !ok {
			w.Header().Set("Retry-After", "10")
			http.Error(w, "ya hay dos flujos de prueba abiertos", http.StatusServiceUnavailable)
			return
		}
		defer cerrar()

		p := plazoDe(r)
		p.abrirFlujo()
		out, rc := &escritor{w, p}, http.NewResponseController(w)
		w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
		w.Header().Set("X-Accel-Buffering", "no") // por si hay otro proxy delante
		io.WriteString(out, "retry: 2000\n\n")
		tick := time.NewTicker(l.latido)
		defer tick.Stop()
		for {
			n++
			fmt.Fprintf(out, "id: %d\ndata: %d/%d\n\n", n, n, total)
			if n == total {
				io.WriteString(out, "event: fin\ndata: fin\n\n")
			}
			if rc.Flush() != nil || n == total {
				return
			}
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
			}
		}
	})
}

func (g *gateway) paginaFlujo(w http.ResponseWriter, r *http.Request) {
	l := g.limites()
	w.Header().Set("Cache-Control", "no-store")
	g.render(w, "flujo-prueba.html", map[string]any{
		"Ruta": rutaFlujo, "Latido": int(l.latido.Seconds()), "Minutos": int(l.flujo.Minutes()), "Max": maxFlujos,
	})
}
