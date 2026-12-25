package casa

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"homeserver/platform/apptest"
	"homeserver/platform/fmtes"
)

func TestInternalErrors(t *testing.T) {
	e := newTestApp(t)
	apptest.BrokenDatabase(t, e.env.DB, e.url+"/", e.env.MCP, e.logs)
}

func TestNoticesNeedPost(t *testing.T) {
	e := newTestApp(t)
	if _, err := e.svc.store.db.Exec(context.Background(), `INSERT INTO notices (owner, created_at, sealed) VALUES ('ana', $1, $2)`,
		e.svc.clock(), e.svc.store.box.SealString(sealNotice, "aviso de prueba")); err != nil {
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
	day := fmtes.Day(time.Now())
	_, err := newREE(srv.URL, srv.Listener.Addr().String()).fetch(ctx, day, day)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelada: %v", err)
	}
	if strings.Contains(err.Error(), "canario") || strings.Contains(err.Error(), "http") {
		t.Fatalf("el error lleva la dirección: %v", err)
	}
}
