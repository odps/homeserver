package noticias

import (
	"testing"

	"homeserver/platform/apptest"
)

func TestInternalErrors(t *testing.T) {
	h := newHarness(t)
	apptest.BrokenDatabase(t, h.env.DB, h.url+"/", h.env.MCP, h.logs)
}
