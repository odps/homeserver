package series

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"homeserver/platform/apptest"
)

func TestInternalErrors(t *testing.T) {
	e := newTestApp(t)
	apptest.BrokenDatabase(t, e.env.DB, e.url+"/", e.env.MCP, e.logs)
}

func TestNoticesNeedPost(t *testing.T) {
	e := newTestApp(t)
	if err := e.svc.store.addNotice(t.Context(), "ana", "aviso de prueba", e.c.Now()); err != nil {
		t.Fatal(err)
	}
	apptest.NoticesOnce(t, e.url, "ana", "aviso de prueba")
}

// TestCanceledRequestHidesURL: si se cancela a medias, el error de net/http
// lleva la dirección, con lo que se pedía; el que sale de aquí, no.
func TestCanceledRequestHidesURL(t *testing.T) {
	arrived := make(chan struct{}, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		arrived <- struct{}{}
		<-r.Context().Done()
	}))
	defer srv.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { <-arrived; cancel() }()
	tv := newTVmaze(tvURLs{API: srv.URL, Images: srv.URL}, srv.Listener.Addr().String())
	tv.gap = 0
	err := tv.getJSON(ctx, "/search/shows?q=canario", new(any))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelada: %v", err)
	}
	if strings.Contains(err.Error(), "canario") || strings.Contains(err.Error(), "http") {
		t.Fatalf("el error lleva la dirección: %v", err)
	}
}
