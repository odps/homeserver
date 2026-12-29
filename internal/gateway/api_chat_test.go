package gateway

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"homeserver/platform/identidad"
)

// chatDeLuis es un móvil de Luis, con un asistente de mentira detrás.
func chatDeLuis(t *testing.T) (*conMovil, *appConOps) {
	t.Helper()
	c, app := movilDeLuis(t), &appConOps{}
	c.g.apps[assistantApp] = appSpec{Name: assistantApp, Port: portOf(t, atiende(t, app.ServeHTTP))}
	c.g.users.update("luis", func(u *appUser) error { u.Apps = append(u.Apps, assistantApp); return nil })
	return c, app
}

// sube manda un cuerpo que no es JSON; sinDecir, sin decir cuánto ocupa.
func (c *conMovil) sube(ruta, tok, tipo string, cuerpo []byte, sinDecir bool) contesta {
	c.conAvisos.t.Helper()
	var r io.Reader = bytes.NewReader(cuerpo)
	if sinDecir {
		r = io.MultiReader(r)
	}
	req, _ := http.NewRequest("POST", c.gw.URL+"/api/v1/"+ruta, r)
	req.Header.Set("Content-Type", tipo)
	req.Header.Set("X-Forwarded-For", "192.0.2.77")
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		c.conAvisos.t.Fatal(err)
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	return contesta{resp, string(out)}
}

// Entra por la API como lo demás, y al asistente le llega por dónde: él solo abre a la app.
func TestChatPorLaAPI(t *testing.T) {
	c, app := chatDeLuis(t)
	via := func(r contesta) string {
		t.Helper()
		_, req, _ := app.ultima()
		if r.StatusCode != http.StatusOK || req.URL.Path != "/api/v1/chat.get" || req.Header.Get("Authorization") != "" {
			t.Fatalf("%d %s, %s", r.StatusCode, r.texto, req.URL.Path)
		}
		var q identidad.Quien
		b, _ := base64.RawURLEncoding.DecodeString(strings.Split(req.Header.Get(identidad.Header), ".")[1])
		json.Unmarshal(b, &q)
		return q.Usr + " " + q.Via
	}
	if got := via(c.api("asistente/chat.get", c.tel.tok, campos{"wait": 25})); got != "luis app" {
		t.Error(got)
	}
	tok, _ := c.g.tokens.create("agente", "luis", []string{"*"}, time.Hour)
	if got := via(c.api("asistente/chat.get", tok, campos{})); got != "luis token" {
		t.Error(got)
	}
	antes, _, _ := app.ultima()
	c.dice(c.api("asistente/chat.get", "", campos{}), http.StatusUnauthorized, "unauthenticated")
	c.dice(c.api("asistente/chat.send", c.tel.tok, `{"text":"`+strings.Repeat("a", cuerpoAPI)+`"}`), http.StatusRequestEntityTooLarge, "payload_too_large")
	c.dice(c.sube("asistente/chat.send", c.tel.tok, "multipart/form-data; boundary=x", nil, false), http.StatusBadRequest, "invalid_input")
	c.dice(c.api("asistente/chat.attach", c.tel.tok, campos{}), http.StatusBadRequest, "invalid_input")
	c.g.users.update("luis", func(u *appUser) error { u.Apps = []string{"hola"}; return nil })
	c.dice(c.api("asistente/chat.get", c.tel.tok, campos{}), http.StatusForbidden, "forbidden")
	if n, _, _ := app.ultima(); n != antes {
		t.Errorf("%d peticiones llegan a la app", n-antes)
	}
}

// Un fichero pasa, hasta 17 MB y con su plazo: transcribir tarda.
func TestChatSubePorLaAPI(t *testing.T) {
	const tipo = "multipart/form-data; boundary=x"
	c, app := chatDeLuis(t)
	r := c.sube("asistente/chat.attach", c.tel.tok, tipo, make([]byte, 16<<20), false)
	if _, req, cuerpo := app.ultima(); r.StatusCode != http.StatusOK || len(cuerpo) != 16<<20 || req.URL.Path != "/api/v1/chat.attach" || req.Header.Get("Content-Type") != tipo {
		t.Fatalf("%d %s, %d", r.StatusCode, r.texto, len(cuerpo))
	}
	for _, sinDecir := range []bool{false, true} {
		r := c.sube("asistente/chat.attach", c.tel.tok, tipo, make([]byte, 17<<20+1), sinDecir)
		c.dice(r, http.StatusRequestEntityTooLarge, "payload_too_large")
		if !strings.Contains(r.texto, "17 MB") {
			t.Error(r.texto)
		}
	}
	p := plazosNormales
	p.respuesta = 200 * time.Millisecond
	c.g.plazos = &p
	app.contesta(func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(600 * time.Millisecond)
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{}`)
	})
	if r := c.sube("asistente/chat.attach", c.tel.tok, tipo, []byte("x"), false); r.StatusCode != http.StatusOK {
		t.Errorf("lo que tarda: %d %s", r.StatusCode, r.texto)
	}
	c.dice(c.api("asistente/chat.send", c.tel.tok, campos{}), http.StatusServiceUnavailable, "unavailable")
}
