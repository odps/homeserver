package compra

import (
	"testing"

	"homeserver/platform/apptest"
)

func TestInternalErrors(t *testing.T) {
	e := newTestApp(t)
	apptest.BrokenDatabase(t, e.env.DB, e.url+"/", e.env.MCP, e.logs)
}
