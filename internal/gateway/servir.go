package gateway

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"time"
)

// esperaParada es lo que se espera a las peticiones en curso al parar. runit
// manda TERM y no mata: «sv restart» deja de mirar a los 7 s, pero la pasarela
// nueva arranca en cuanto acaba esta. En un despliegue, el updater para la
// pasarela antes que las apps, para que lo que esté a medias pueda acabar, y a
// los 35 s la mata (internal/updater/restart.go).
const esperaParada = 25 * time.Second

const (
	cadaRonda  = time.Minute // entre rondas de avisos
	cadaRepaso = time.Minute // entre repasos de cuentas y sesiones (cuentas.go)
	// esperaAvisos es lo que se espera, además, a una ronda de avisos a medias:
	// las apps dan por entregado lo que ya ha recogido. Sumado a esperaParada
	// tiene que caber en los 35 s del updater.
	esperaAvisos = 5 * time.Second
)

// atender sirve, repasa las cuentas y manda los avisos hasta que ctx se cierra.
func (g *gateway) atender(ctx context.Context, addr string, espera, ronda time.Duration) error {
	g.repaso(g.clock())
	defer func() { g.guardaAperturas(g.clock()) }()
	defer g.audit.parar()
	go func() {
		t := time.NewTicker(cadaRepaso)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				g.repaso(g.clock())
			}
		}
	}()
	avisos := make(chan struct{})
	go func() {
		defer close(avisos)
		g.runAlerts(ctx, ronda)
	}()
	if err := g.servir(ctx, addr, espera); err != nil {
		return err // no ha llegado a servir: no hay nada que esperar
	}
	select {
	case <-avisos:
	case <-time.After(esperaAvisos):
		g.log.Warn("quedaba una ronda de avisos a medias: se corta")
	}
	return nil
}

func servidor(addr string, h http.Handler) *http.Server {
	return &http.Server{
		Addr:              addr,
		Handler:           h,
		ReadHeaderTimeout: 10 * time.Second,
		// Sin ReadTimeout ni WriteTimeout globales: cada petición recibe los
		// suyos en conPlazos.
		IdleTimeout:    120 * time.Second,
		MaxHeaderBytes: 32 << 10,
	}
}

// servir atiende en addr y en el puerto propio de cada app que lo tiene, hasta
// que ctx se cierra. Entonces deja de aceptar conexiones, corta los flujos y
// espera a lo que esté a medias (subidas, llamadas largas) como mucho espera.
func (g *gateway) servir(ctx context.Context, addr string, espera time.Duration) error {
	g.parada = ctx
	principal := servidor(addr, g.handler())
	todos := []*http.Server{principal}
	for name, a := range g.apps {
		if a.Site == nil || a.Site.Listen == "" {
			continue
		}
		srv := servidor(a.Site.Listen, g.siteHandler(name))
		todos = append(todos, srv)
		go func() {
			g.log.Info("escuchando", "app", name, "addr", srv.Addr)
			if err := srv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
				g.log.Error("puerto propio de la app", "app", name, "err", err)
			}
		}()
	}
	errc := make(chan error, 1)
	go func() { errc <- principal.ListenAndServe() }()
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}

	g.log.Info("parando: espero a las peticiones en curso", "como_mucho", espera)
	limite, cancel := context.WithTimeout(context.Background(), espera)
	defer cancel()
	var wg sync.WaitGroup
	for _, srv := range todos {
		wg.Go(func() {
			if err := srv.Shutdown(limite); err != nil {
				g.log.Warn("quedaban peticiones a medias: se cortan", "addr", srv.Addr)
				srv.Close()
			}
		})
	}
	wg.Wait()
	return nil
}
