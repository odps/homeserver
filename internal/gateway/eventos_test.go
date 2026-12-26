package gateway

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"
)

// Entre dos rondas pueden pasar varias cosas: se avisa de todas, por orden, y ni
// la ronda siguiente ni un reinicio las repiten.
func TestTodosLosEventosDesdeElUltimo(t *testing.T) {
	h, tg := avisosDe(t, "agenda", "", func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, `[]`) })
	g := h.g
	c := g.alerts.config()
	c.Deploys.OK = true
	g.alerts.saveConfig(c)
	reinicio := func() {
		api, phone := g.alerts.telegramAPI, g.alerts.phone
		g.alerts = newAlerter(g.srvDir)
		g.alerts.telegramAPI, g.alerts.phone = api, phone
	}
	ctx := context.Background()
	t0 := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	ronda := func(min int) string {
		t.Helper()
		g.checkAlerts(ctx, t0.Add(time.Duration(min)*time.Minute))
		return strings.Join(tg.take(), "\n")
	}
	deploy := func(d time.Duration, event, tag string) {
		appendJSONL(t, g.deploysPath(), map[string]any{"time": t0.Add(d), "event": event, "tag": tag, "prev": "v1"})
	}
	red := func(d time.Duration, event string, corte int) {
		appendJSONL(t, g.netwatchPath(), map[string]any{"time": t0.Add(d), "event": event, "detail": map[string]any{"corte_s": corte}})
	}
	deploy(-time.Hour, "descartada", "vieja")
	if got := ronda(0); got != "" {
		t.Fatalf("la primera ronda avisa de lo viejo: %s", got)
	}

	// Dos despliegues y dos cortes en la misma ronda; uno, con dos reinicios de
	// la wifi.
	deploy(time.Minute, "descartada", "v2")
	deploy(2*time.Minute, "desplegada", "v3")
	red(time.Minute, "recuperada", 600)
	red(2*time.Minute, "wifi_reiniciada", 0)
	red(3*time.Minute, "wifi_reiniciada", 0)
	red(4*time.Minute, "recuperada", 300)
	got := ronda(5)
	last := -1
	for _, want := range []string{"la versión v2", "la versión v3", "sin red 10 min", "sin red 5 min (de 12:59 a 13:04)"} {
		i := strings.Index(got, want)
		if i <= last {
			t.Fatalf("falta %q, o no va en orden, en:\n%s", want, got)
		}
		last = i
	}
	if strings.Contains(got, "vieja") || strings.Count(got, "Se reinició la wifi") != 1 || !strings.Contains(got, "Se reinició la wifi 2 veces") {
		t.Fatalf("avisos:\n%s", got)
	}
	// Una versión rechazada sin instalarla no se cuenta como si no hubiera arrancado.
	appendJSONL(t, g.deploysPath(), map[string]any{"time": t0.Add(5 * time.Minute), "event": "descartada", "tag": "v3b", "prev": "v3",
		"detail": sinInstalar + " la release no está firmada"})
	if got := ronda(6); !strings.Contains(got, "La versión v3b no se ha instalado; sigue v3.\nla release no está firmada") || strings.Contains(got, "arrancó") {
		t.Fatalf("aviso de una versión rechazada:\n%s", got)
	}
	reinicio()
	if got := ronda(6); got != "" {
		t.Fatalf("tras el reinicio se repiten:\n%s", got)
	}

	// Un corte que dura varias rondas cuenta todos los reinicios de la wifi.
	red(7*time.Minute, "wifi_reiniciada", 0)
	if got := ronda(8); got != "" {
		t.Fatalf("avisa antes de recuperar la red:\n%s", got)
	}
	red(9*time.Minute, "wifi_reiniciada", 0)
	ronda(10)
	reinicio()
	// Dos eventos en el mismo segundo, uno en cada ronda.
	red(11*time.Minute+100*time.Millisecond, "wifi_reiniciada", 0)
	ronda(12)
	red(11*time.Minute+900*time.Millisecond, "recuperada", 400)
	if got := ronda(13); !strings.Contains(got, "Se reinició la wifi 3 veces") {
		t.Fatalf("corte de varias rondas:\n%s", got)
	}

	// Un corte que nunca se dio por recuperado (el móvil se reinició a la mitad) no
	// suma sus reinicios al siguiente.
	red(13*time.Minute+10*time.Second, "wifi_reiniciada", 0)
	red(13*time.Minute+20*time.Second, "wifi_reiniciada", 0)
	red(23*time.Minute, "wifi_reiniciada", 0)
	red(24*time.Minute, "recuperada", 300)
	if got := ronda(25); !strings.Contains(got, "sin red 5 min") || !strings.Contains(got, "Se reinició la wifi 1 vez.") {
		t.Fatalf("corte tras otro sin acabar:\n%s", got)
	}

	// Lo que se rota sin haberlo leído todavía, tampoco se pierde.
	deploy(26*time.Minute, "desplegada", "v4")
	os.Rename(g.deploysPath(), g.deploysPath()+".1")
	deploy(27*time.Minute, "desplegada", "v5")
	if got := ronda(28); !strings.Contains(got, "v4") || !strings.Contains(got, "v5") || strings.Contains(got, "v3") {
		t.Fatalf("tras rotar:\n%s", got)
	}
	// Con los avisos apagados no se guardan para cuando se enciendan.
	c.Enabled = false
	g.alerts.saveConfig(c)
	deploy(29*time.Minute, "descartada", "v6")
	deploy(30*time.Minute, "descartada", "v7")
	ronda(31)
	c.Enabled = true
	g.alerts.saveConfig(c)
	if got := ronda(32); got != "" {
		t.Fatalf("al encenderlos salen los viejos:\n%s", got)
	}
}

// Si la pasarela muere mientras envía un aviso, al volver salen ese y los que
// faltaban, y no los que ya habían salido.
func TestAvisosTrasMorirAMitad(t *testing.T) {
	for corte, quedan := range map[string]string{"Uno": "Uno,Dos,Tres", "Dos": "Dos,Tres"} {
		calls := 0
		h, tg := avisosDe(t, "agenda", "", func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/api/avisos" {
				return
			}
			if calls++; calls == 1 {
				io.WriteString(w, `[{"tipo":"r","texto":"Uno"},{"tipo":"r","texto":"Dos"},{"tipo":"r","texto":"Tres"}]`)
				return
			}
			io.WriteString(w, `[]`)
		})
		// Lo que hay en el disco cuando sale el aviso del corte.
		var enDisco []byte
		h.g.alerts.http.Transport = transporte(func(r *http.Request) (*http.Response, error) {
			b, _ := io.ReadAll(r.Body)
			r.Body = io.NopCloser(strings.NewReader(string(b)))
			if strings.Contains(string(b), corte) {
				enDisco, _ = os.ReadFile(h.g.alerts.statePath)
			}
			return http.DefaultTransport.RoundTrip(r)
		})
		now := time.Now()
		h.g.checkAlerts(context.Background(), now)
		if got := strings.Join(tg.take(), ","); got != "Uno,Dos,Tres" {
			t.Fatalf("primera vez: %q", got)
		}
		if strings.Contains(string(enDisco), "Tres") {
			t.Error("texto en claro en el disco")
		}
		api, phone := h.g.alerts.telegramAPI, h.g.alerts.phone
		os.WriteFile(h.g.alerts.statePath, enDisco, 0o600)
		h.g.alerts = newAlerter(h.g.srvDir)
		h.g.alerts.telegramAPI, h.g.alerts.phone = api, phone
		h.g.checkAlerts(context.Background(), now.Add(time.Minute))
		if got := strings.Join(tg.take(), ","); got != quedan {
			t.Fatalf("muere al enviar %s; al volver: %q, quiero %q", corte, got, quedan)
		}
		for _, a := range h.g.alerts.recentAlerts(5) {
			if a.Error != "" {
				t.Errorf("historial: %+v", a)
			}
		}
	}
}

type transporte func(*http.Request) (*http.Response, error)

func (f transporte) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// Recién rotado, el historial sigue por el fichero anterior, sin repetir nada.
func TestHistorialTrasRotar(t *testing.T) {
	path := t.TempDir() + "/a.jsonl"
	escribe := func(p string, from, to int) {
		var b strings.Builder
		for i := from; i < to; i++ {
			j, _ := json.Marshal(auditEvent{Event: fmt.Sprint("e", i)})
			b.Write(append(j, '\n'))
		}
		os.WriteFile(p, []byte(b.String()), 0o600)
	}
	mira := func(caso string, n, last, total int) {
		t.Helper()
		got := tailJSONL[auditEvent](path, n)
		if len(got) != min(n, total) {
			t.Fatalf("%s: %d eventos", caso, len(got))
		}
		for i, e := range got {
			if e.Event != fmt.Sprint("e", last-i) {
				t.Fatalf("%s: el %d es %s", caso, i, e.Event)
			}
		}
	}
	escribe(path+".1", 0, 10)
	mira("a mitad de rotar", 5, 9, 10)
	escribe(path, 10, 12)
	mira("recién rotado", 10, 11, 12)
	mira("todo", 50, 11, 12)

	// Lo rotan mientras se lee: el .1 pasa a ser lo ya leído.
	n, want := 0, 2
	for range lineasJSONL[auditEvent](path) {
		if n++; n == 1 && os.Rename(path, path+".1") != nil {
			want = 12 // en Windows no se puede con el fichero abierto
		}
	}
	if n != want {
		t.Fatalf("rotado al leerlo: %d eventos, quiero %d", n, want)
	}
}

// Los updaters de antes escribían detrás de los ceros que deja un apagón.
func TestHistorialTrasApagon(t *testing.T) {
	path := t.TempDir() + "/a.jsonl"
	ceros := strings.Repeat("\x00", 120)
	if err := os.WriteFile(path, []byte(`{"event":"e0"}`+"\n"+ceros+`{"event":"e1"}`+"\n"+ceros), 0o600); err != nil {
		t.Fatal(err)
	}
	got := tailJSONL[auditEvent](path, 5)
	if len(got) != 2 || got[0].Event != "e1" || got[1].Event != "e0" {
		t.Fatalf("%+v", got)
	}
}
