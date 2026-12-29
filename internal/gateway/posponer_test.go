package gateway

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"homeserver/platform/statefile"
)

// ---- «Hecho» y «Posponer» ----

func (m *telefono) aviso(id string) avisoApp {
	m.i.t.Helper()
	r := m.hub("notice.get", campos{"id": id})
	var a avisoApp
	if json.Unmarshal([]byte(r.texto), &a); r.StatusCode != http.StatusOK {
		m.i.t.Fatalf("notice.get: %d %s", r.StatusCode, r.texto)
	}
	return a
}

func (m *telefono) pospon(id string, hasta time.Time) contesta {
	return m.hub("notice.snooze", campos{"id": id, "until": hasta})
}

// conAviso es un móvil con los avisos activados y uno de esos en la bandeja.
func conAviso(t *testing.T, texto string) (*conMovil, string) {
	t.Helper()
	c := movilDeLuis(t)
	c.tel.activa("uno")
	c.avisa(texto)
	c.push.toma()
	c.tomaTelegram()
	return c, c.deLuis()[0].ID
}

func TestHechoDesdeElMovil(t *testing.T) {
	c, id := conAviso(t, "Recordatorio: Tarea")
	if a := c.tel.aviso(id); !slices.Equal(a.Actions, []string{"done", "snooze"}) || a.App != "agenda" || a.Read {
		t.Fatalf("%+v", a)
	}
	// Si la app no contesta, o contesta otra cosa, no cambia nada.
	antes := c.lee("bandeja.json")
	defer func(d time.Duration) { esperaHecho = d }(esperaHecho)
	esperaHecho = 200 * time.Millisecond
	for _, estado := range []int{http.StatusInternalServerError, http.StatusUnauthorized, http.StatusSeeOther, http.StatusServiceUnavailable, 0} {
		c.mu.Lock()
		c.estadoHecho, c.tarda = estado, 0
		if estado == 0 {
			c.estadoHecho, c.tarda = http.StatusOK, time.Second
		}
		c.mu.Unlock()
		// Un no de la app no es que no conteste: a la quinta, el móvil deja de repetirlo.
		quiere, codigo := http.StatusInternalServerError, "internal"
		if estado == 0 || estado == http.StatusServiceUnavailable {
			quiere, codigo = http.StatusServiceUnavailable, "unavailable"
		}
		c.dice(c.tel.hub("notice.done", campos{"id": id}), quiere, codigo)
	}
	if c.lee("bandeja.json") != antes {
		t.Fatal("ha cambiado")
	}
	esperaHecho = 5 * time.Second
	c.mu.Lock()
	c.estadoHecho, c.tarda, c.hechos = http.StatusOK, 0, nil
	c.mu.Unlock()

	c.tel.pospon(id, c.reloj.now().Add(time.Hour))
	for range 2 { // la app pudo quedarse sin la respuesta
		if r := c.tel.hub("notice.done", campos{"id": id}); r.texto != `{"unread":0}` {
			t.Fatalf("%d %s", r.StatusCode, r.texto)
		}
	}
	if !slices.Equal(c.hechos, []string{`luis {"ref":"t7"}`}) {
		t.Fatalf("%q", c.hechos)
	}
	if a := c.tel.aviso(id); !a.Read || a.Actions != nil || !a.SnoozedUntil.IsZero() {
		t.Fatalf("%+v", a)
	}
	c.dice(c.tel.pospon(id, c.reloj.now()), http.StatusConflict, "conflict")
	c.reloj.pasa(2 * time.Hour) // hecho, no vuelve
	c.avisa()
	if len(c.push.toma()) != 0 || !c.deLuis()[0].Leido {
		t.Fatal("vuelve")
	}

	// Para la app ya no existe: tampoco aquí hay nada que hacer.
	c.tel.entra()
	c.avisa("Recordatorio: Tarea dos")
	c.mu.Lock()
	c.estadoHecho = http.StatusNotFound
	c.mu.Unlock()
	if r := c.tel.hub("notice.done", campos{"id": c.deLuis()[0].ID}); r.texto != `{"unread":0}` {
		t.Fatalf("%d %s", r.StatusCode, r.texto)
	}
	c.avisa("Recordatorio: Cita", "Suelto")
	c.dice(c.tel.hub("notice.done", campos{"id": c.deLuis()[1].ID}), http.StatusConflict, "conflict")
	c.dice(c.tel.hub("notice.done", campos{"id": c.deLuis()[0].ID}), http.StatusConflict, "conflict")
	c.dice(c.tel.pospon(c.deLuis()[0].ID, c.reloj.now()), http.StatusConflict, "conflict")
	for _, op := range []string{"notice.get", "notice.done"} {
		c.dice(c.tel.hub(op, campos{"id": "nada"}), http.StatusNotFound, "not_found")
		c.dice(c.tel.hub(op, campos{}), http.StatusBadRequest, "invalid_input")
	}
	sinClaro(t, c.srv, `"t7"`, "Recordatorio")
}

func TestAvisosDeOtraCuenta(t *testing.T) {
	c, id := conAviso(t, "Recordatorio: Tarea")
	ana := c.persona()
	c.entra(ana, "ana", "clave-de-ana-2c", c.secret)
	tel := c.otroMovil(ana)
	tel.activa("de-ana")
	for op, in := range map[string]campos{"notice.get": {"id": id}, "notice.done": {"id": id}, "notice.snooze": {"id": id, "until": c.reloj.now()}} {
		c.dice(tel.hub(op, in), http.StatusNotFound, "not_found")
	}
	if a := c.deLuis()[0]; a.Leido || !a.Vuelve.IsZero() || len(c.hechos) != 0 {
		t.Fatalf("%+v %v", a, c.hechos)
	}
	tel.hub("push.unset", campos{})
	c.tel.pospon(id, c.reloj.now())
	tel.activa("de-ana")
	c.avisa()
	if got := c.push.toma(); !acaban(got, "uno") {
		t.Fatalf("%v", got)
	}
}

func TestPosponer(t *testing.T) {
	c := movilDeLuis(t)
	c.tel.activa("uno")
	c.luis.activa(destinoDe("nav"))
	c.config(func(x *alertsConfig) { x.QuietFrom, x.QuietTo = "00:00", "23:59" }) // de noche
	c.avisa("Recordatorio: Cita")
	id := c.deLuis()[0].ID
	if !c.tel.aviso(id).Silent {
		t.Fatal("de noche llega con sonido")
	}
	c.avisa("Suelto")
	c.push.toma()
	c.tomaTelegram()
	now := c.reloj.now()
	for _, mal := range []campos{{"id": id}, {"until": now}, {"id": id, "until": "mañana"}, {"id": id, "until": now.Add(maxPosponer + time.Second)},
		{"id": id, "until": "0000-01-01T00:00:00+23:59"}} { // en UTC, un año que no se sabe escribir

		c.dice(c.tel.hub("notice.snooze", mal), http.StatusBadRequest, "invalid_input")
	}
	c.dice(c.tel.pospon("nada", now), http.StatusNotFound, "not_found")
	hasta := now.Add(90 * time.Minute)
	if r := c.tel.pospon(id, hasta); r.texto != `{"unread":1}` {
		t.Fatalf("%d %s", r.StatusCode, r.texto)
	}
	if a := c.tel.aviso(id); !a.Read || !a.SnoozedUntil.Equal(hasta) || !slices.Equal(a.Actions, []string{"snooze"}) {
		t.Fatalf("%+v", a)
	}
	if p := c.luis.get("/avisos/").texto; !strings.Contains(p, "Vuelve a las "+hasta.In(madrid).Format("15:04")) || strings.Contains(p, "borrar-leidos") {
		t.Fatal("la página no lo dice, o deja borrarlo como leído")
	}
	// «Marcar todos» y «Borrar los leídos» no lo cancelan.
	ult := c.deLuis()[0]
	if r := c.tel.hub("notice.read", campos{"up_to": ult.ID, "at": ult.Hora}); r.texto != `{"unread":0}` {
		t.Fatalf("%s", r.texto)
	}
	c.luis.post("/avisos/borrar", url.Values{"csrf": {c.luis.token()}, "leidos": {"1"}})
	if l := c.deLuis(); len(l) != 1 || l[0].ID != id {
		t.Fatalf("%+v", l)
	}
	c.reloj.pasa(time.Hour)
	c.avisa("Recordatorio: Otra")
	if got := c.push.toma(); !acaban(got, "uno", "nav") || c.deLuis()[1].ID != id {
		t.Fatalf("antes de su hora: %v", got)
	}
	c.tomaTelegram()

	c.reinicia() // en medio
	c.reloj.pasa(30 * time.Minute)
	c.avisa()
	a := c.deLuis()[0]
	if a.ID != id || a.Leido || a.Silencioso || !a.Vuelve.IsZero() || !a.Hora.Equal(c.reloj.now()) || a.Cuerpo != "Recordatorio: Cita" || !a.Posponer {
		t.Fatalf("%+v", a)
	}
	if got := c.push.toma(); !acaban(got, "uno", "nav") {
		t.Fatalf("no sale a todos: %v", got)
	}
	c.reinicia()
	c.avisa()
	if got, tg := c.push.toma(), c.tomaTelegram(); len(got)+len(tg) != 0 {
		t.Fatalf("se repite, o va por Telegram: %v %v", got, tg)
	}
	// Otra vez, con una hora ya pasada: en la ronda siguiente.
	c.tel.entra()
	c.tel.pospon(id, c.reloj.now().Add(-3*time.Hour))
	c.avisa()
	if got := c.push.toma(); !acaban(got, "uno", "nav") || c.deLuis()[0].Leido {
		t.Fatalf("%v", got)
	}
	// Y borrado, no vuelve.
	c.tel.pospon(id, c.reloj.now())
	c.tel.hub("notice.delete", campos{"id": id})
	c.avisa()
	if got := c.push.toma(); len(got) != 0 || len(c.deLuis()) != 1 {
		t.Fatalf("%v %+v", got, c.deLuis())
	}
	sinClaro(t, c.srv, "Recordatorio", "Cita", hasta.UTC().Format("2006-01-02T15:04"))
}

// Al volver es el último: ni «Marcar todos» ni la lista se fían de dónde estaba.
func TestVolverCambiaElOrden(t *testing.T) {
	c, id := conAviso(t, "Recordatorio: Cita")
	c.avisa("dos")
	c.avisa("tres")
	viejo := c.deLuis()[2]
	var pag avisosApp
	json.Unmarshal([]byte(c.tel.hub("notice.list", campos{"limit": 2}).texto), &pag)
	c.tel.pospon(id, c.reloj.now())
	c.avisa()
	l := c.deLuis()
	if l[0].ID != id {
		t.Fatalf("%+v", l)
	}
	if r := c.tel.hub("notice.read", campos{"up_to": id, "at": viejo.Hora}); r.texto != `{"unread":3}` {
		t.Fatalf("marca lo que no se ha visto: %s", r.texto)
	}
	next := id + "." + strings.Split(pag.Next, ".")[1] // como si la página acabara en él
	var sigue avisosApp
	json.Unmarshal([]byte(c.tel.hub("notice.list", campos{"before": next}).texto), &sigue)
	if len(sigue.Notices) != 0 {
		t.Fatalf("%+v", sigue)
	}
}

// El plazo y el tope de la bandeja no se llevan uno que tiene que volver.
func TestPodaConPospuestos(t *testing.T) {
	c, id := conAviso(t, "Recordatorio: Cita")
	c.tel.pospon(id, c.reloj.now().Add(6*24*time.Hour))
	d, _ := c.g.duenoAvisos("luis")
	var muchos []porGuardar
	for range maxBandeja + 5 {
		muchos = append(muchos, porGuardar{d, avisoGuardado{ID: randomToken(6), Hora: c.reloj.now(), Titulo: "x"}})
	}
	b := c.g.alerts.bandeja
	b.mete(muchos)
	l := c.deLuis()
	if len(l) != maxBandeja || l[len(l)-1].ID != id || l[0].ID != muchos[len(muchos)-1].Aviso.ID {
		t.Fatalf("%d", len(l))
	}
	b.repasa(c.reloj.now().Add(time.Hour), func(duenoAvisos) bool { return true })
	if l := c.deLuis(); len(l) != 1 || l[0].ID != id {
		t.Fatalf("%d", len(l))
	}
}

// Con el disco lleno vuelve una vez, y no en cada ronda.
func TestVolverConElDiscoLleno(t *testing.T) {
	c, id := conAviso(t, "Recordatorio: Cita")
	c.tel.pospon(id, c.reloj.now())
	guardaCon(t, func(string, []byte) error { return errors.New("sin espacio") })
	c.avisa()
	c.avisa()
	if got := c.push.toma(); len(got) != 1 {
		t.Fatalf("%v", got)
	}
	guardarFichero = statefile.Write
	c.g.repaso(c.reloj.now())
	c.reinicia()
	c.avisa()
	if got := c.push.toma(); len(got) != 0 || c.deLuis()[0].Leido {
		t.Fatalf("%v", got)
	}
}

func TestVuelveCuando(t *testing.T) {
	now := time.Date(2026, 12, 26, 22, 0, 0, 0, madrid)
	for d, quiere := range map[time.Duration]string{time.Hour: "Vuelve a las 23:00", 11 * time.Hour: "Vuelve mañana a las 09:00", 59 * time.Hour: "Vuelve el mar 29 dic a las 09:00"} {
		if got := vuelveCuando(now.Add(d), now); got != quiere {
			t.Errorf("%s: %q", d, got)
		}
	}
	if vuelveCuando(time.Time{}, now) != "" {
		t.Error("sin posponer")
	}
}

// La app repite la misma petición si se queda sin respuesta: ni otra vez pospuesto, ni suena dos veces.
func TestPosponerRepetido(t *testing.T) {
	c, id := conAviso(t, "Recordatorio: Cita")
	hasta := c.reloj.now().Add(10 * time.Minute)
	c.tel.pospon(id, hasta)
	antes := c.lee("bandeja.json")
	if r := c.tel.pospon(id, hasta); r.texto != `{"unread":0}` || c.lee("bandeja.json") != antes {
		t.Fatalf("%d %s", r.StatusCode, r.texto)
	}
	c.reloj.pasa(10 * time.Minute)
	c.avisa()
	if got := c.push.toma(); !acaban(got, "uno") {
		t.Fatalf("%v", got)
	}
	c.reinicia()
	c.tel.entra()
	if r := c.tel.pospon(id, hasta); r.texto != `{"unread":1}` {
		t.Fatalf("lo pospone otra vez: %d %s", r.StatusCode, r.texto)
	}
	c.avisa()
	if got := c.push.toma(); len(got) != 0 {
		t.Fatalf("suena dos veces: %v", got)
	}
	c.tel.pospon(id, c.reloj.now()) // otra hora sí es otra vez
	c.avisa()
	if got := c.push.toma(); !acaban(got, "uno") {
		t.Fatalf("%v", got)
	}
}

// Un móvil puede arrancar con la fecha muy atrasada y corregirla al tener red: ni vuelve antes ni se pierde.
func TestPospuestoConElRelojAtrasado(t *testing.T) {
	c, id := conAviso(t, "Recordatorio: Cita")
	c.tel.pospon(id, c.reloj.now().Add(6*time.Hour))
	const atras = 60 * 24 * time.Hour
	c.reloj.pasa(-atras)
	c.reinicia()
	c.avisa()
	if got, a := c.push.toma(), c.deLuis()[0]; len(got) != 0 || !a.Leido || a.Vuelve.IsZero() {
		t.Fatalf("vuelve antes: %v %+v", got, a)
	}
	c.reloj.pasa(atras + 6*time.Hour)
	c.avisa()
	if got, a := c.push.toma(), c.deLuis()[0]; !acaban(got, "uno") || a.Leido || !a.Hora.Equal(c.reloj.now()) {
		t.Fatalf("a su hora: %v %+v", got, a)
	}
}
