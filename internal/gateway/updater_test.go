package gateway

import (
	"net/http"
	"os"
	"strings"
	"testing"
	"time"
)

// Si el updater deja de trabajar, lo dicen el panel y Telegram: él no puede.
func TestUpdaterProblem(t *testing.T) {
	h := newHarness(t)
	g := h.g
	now := time.Now()
	if p := g.updaterProblem(now); p != "" {
		t.Fatalf("sin nada instalado: %q", p)
	}
	os.MkdirAll(g.backupPath("current"), 0o700)
	s := alertsState{Active: map[string]bool{}, Since: map[string]time.Time{}}
	var got []string
	ronda := func(at time.Time) string {
		got = nil
		g.alertUpdater(defaultAlerts(), &s, at, func(_, text string) { got = append(got, text) })
		return strings.Join(got, "")
	}
	senal := func(turn, good time.Time, fallo string) {
		writeJSONFile(g.backupPath("state", "updater-vivo.json"), updaterSignal{Turn: turn, Good: good, Error: fallo})
	}

	// Recién instalado no ha dado ninguna; si pasa el rato y sigue igual, no arranca.
	if ronda(now) != "" || ronda(now.Add(29*time.Minute)) != "" || !strings.Contains(ronda(now.Add(31*time.Minute)), "todavía no ha dado señales") {
		t.Fatalf("%q", got)
	}
	if ronda(now.Add(3*24*time.Hour)) != "" || ronda(now.Add(8*24*time.Hour)) == "" {
		t.Fatal("no lo repite cada semana")
	}

	senal(now, now, "")
	if p := g.updaterProblem(now.Add(time.Hour)); p != "" || ronda(now.Add(time.Hour)) != "" || len(s.Since) != 0 {
		t.Fatalf("funciona y dice %q", p)
	}
	for name, c := range map[string]struct {
		turn, good time.Time
		quiere     string
	}{
		"parado":                  {now.Add(-3 * time.Hour), now.Add(-3 * time.Hour), "no da señales desde"},
		"falla siempre":           {now, now.Add(-25 * time.Hour), "falla en todas las vueltas"},
		"con el reloj del futuro": {now.Add(40 * 24 * time.Hour), now, "no da señales desde"},
		"una vuelta mala":         {now, now.Add(-time.Hour), ""},
	} {
		senal(c.turn, c.good, "GitHub respondió 500")
		if p := g.updaterProblem(now); (p == "") != (c.quiere == "") || !strings.Contains(p, c.quiere) {
			t.Errorf("%s: %q", name, p)
		}
	}

	senal(now.Add(-3*time.Hour), now.Add(-3*time.Hour), "")
	c := h.client()
	h.login(t, c)
	for _, sec := range []string{"resumen", "deploys"} {
		r, err := c.Get(h.gw.URL + "/panel/frag/" + sec)
		if err != nil || r.StatusCode != http.StatusOK {
			t.Fatal(err, r.StatusCode)
		}
		if b := body(t, r); !strings.Contains(b, map[string]string{"resumen": "el updater no funciona", "deploys": "no da señales desde"}[sec]) {
			t.Errorf("%s no lo dice: %s", sec, b)
		}
	}
}
