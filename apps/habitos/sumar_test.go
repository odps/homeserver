package habitos

import (
	"context"
	"net/http"
	"net/url"
	"sync"
	"testing"

	"homeserver/platform/fmtes"
)

// TestConcurrentAdd: muchos «+1» a la vez (dobles toques, la web y Talia)
// cuentan todos, también los primeros del día, y ninguno se pierde.
func TestConcurrentAdd(t *testing.T) {
	e := newTestApp(t)
	ctx := context.Background()
	h, err := e.svc.createHabit(ctx, "ana", habitInput{Name: "Beber agua", Kind: kindAmount, Target: 8, Unit: "vasos"})
	if err != nil {
		t.Fatal(err)
	}
	day := fmtes.ISODay(e.svc.today())
	const n = 24
	var wg sync.WaitGroup
	start := make(chan struct{})
	for range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			code, _, body := e.post("/marcar", "ana", url.Values{"habito": {idStr(h.ID)}, "dia": {day}, "accion": {"sumar"}, "cantidad": {"1"}})
			if code != http.StatusSeeOther {
				t.Errorf("sumar: %d %s", code, body)
			}
		}()
	}
	close(start)
	wg.Wait()
	m, err := e.svc.store.habitMarks(ctx, "ana", h.ID)
	if err != nil || m[day] != n {
		t.Fatalf("%d sumas de 1 dan %v (%v)", n, m[day], err)
	}
}
