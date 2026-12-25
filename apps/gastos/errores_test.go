package gastos

import (
	"context"
	"testing"

	"homeserver/platform/apptest"
)

func TestInternalErrors(t *testing.T) {
	e := newTestApp(t)
	apptest.BrokenDatabase(t, e.env.DB, e.url+"/", e.env.MCP, e.logs)
}

func TestNoticesNeedPost(t *testing.T) {
	e := newTestApp(t)
	if err := e.svc.store.addNotice(context.Background(), "ana", "aviso de prueba", e.c.Now()); err != nil {
		t.Fatal(err)
	}
	apptest.NoticesOnce(t, e.url, "ana", "aviso de prueba")
}
