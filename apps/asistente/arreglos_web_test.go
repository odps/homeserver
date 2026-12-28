package asistente

import (
	"bufio"
	"context"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

// sinBase hace que cerrar un turno falle como si PostgreSQL se estuviera reiniciando.
func (x *chatDePrueba) sinBase(codigo string) (vuelve func()) {
	x.t.Helper()
	x.sql(`CREATE FUNCTION sin_base() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'no' USING ERRCODE = '` + codigo + `'; END $$`)
	x.sql(`CREATE TRIGGER sin_base BEFORE UPDATE ON turns FOR EACH ROW WHEN (NEW.finished_at IS NOT NULL) EXECUTE FUNCTION sin_base()`)
	return func() { x.sql(`DROP TRIGGER sin_base ON turns`) }
}

func (x *chatDePrueba) sql(q string, args ...any) {
	x.t.Helper()
	if _, err := x.store.db.Exec(x.t.Context(), q, args...); err != nil {
		x.t.Fatal(err)
	}
}

func (x *chatDePrueba) hasta(que string, si func() bool) {
	x.t.Helper()
	for fin := time.Now().Add(10 * time.Second); !si(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(fin) {
			x.t.Fatal(que)
		}
	}
}

// La base se cae justo al acabar un turno: la respuesta que ya se tenía se guarda cuando
// vuelve, una vez, y el turno no se queda «Pensando…».
func TestBaseCaidaAlAcabar(t *testing.T) {
	x := nuevoChat(t)
	x.piezas().cola.resuelve, x.model = nil, "uno" // el de verdad, con el modelo de mentira
	vuelve := x.sinBase("57P03")
	id := x.escribe("caida-uno-1", "hola")
	x.hasta("no insiste", func() bool { return strings.Contains(x.logs.String(), "se insiste") })
	if x.estado(id) != "en_curso " {
		t.Fatalf("%q", x.estado(id))
	}
	vuelve()
	x.espera(id)
	if n := x.cuenta(`SELECT count(*) FROM messages WHERE role = 'assistant' AND turn_id = $1`, id); x.estado(id) != "hecho " || n != 1 {
		t.Errorf("%q, %d respuestas\n%s", x.estado(id), n, x.logs)
	}
	// Si la vez anterior sí llegó a guardarse, otra no la repite.
	if err := x.acabaTurno(t.Context(), turno{ID: id, Chat: conversacion(x.conf), Dueno: "ana"}, cierre{Estado: turnoHecho, Texto: "otra"}, nil); err != nil {
		t.Error(err)
	}
	if n := x.cuenta(`SELECT count(*) FROM messages WHERE role = 'assistant' AND turn_id = $1`, id); n != 1 {
		t.Errorf("%d respuestas", n)
	}
}

// Un fallo que no se pasa no tiene la cola esperando: el turno se queda suelto, y se puede
// parar a mano o lo recoge la limpieza, sin tocar el que se está contestando.
func TestTurnoSuelto(t *testing.T) {
	x := nuevoChat(t)
	vuelve := x.sinBase("P0001")
	a, b := x.escribe("suelto-uno-1", "uno"), x.escribe("suelto-dos-2", "dos")
	x.espera(a)
	x.espera(b)
	vuelve()
	if x.estado(a) != "en_curso " || !x.piezas().cola.sueltos.Load() {
		t.Fatalf("%q", x.estado(a))
	}
	if code, out := x.json(fmt.Sprintf("/chat/turnos/%d/parar", a), nil); code != 200 || x.estado(a) != "parado cancelado" {
		t.Errorf("parar: %d %v %q", code, out, x.estado(a))
	}
	sigue := make(chan struct{})
	x.contes = func(context.Context, turno) (cierre, []ask) {
		<-sigue
		return cierre{Estado: turnoHecho, Texto: "ya"}, nil
	}
	c := x.escribe("suelto-tres", "tres")
	x.hasta("no empieza", func() bool { return x.estado(c) == "en_curso " })
	x.recoge(t.Context(), x.conf, false)
	if x.estado(b) != "fallido interno" || x.estado(c) != "en_curso " {
		t.Errorf("recoger: %q %q", x.estado(b), x.estado(c))
	}
	if _, pag := x.pide(ana(), "GET", "/", "", ""); !strings.Contains(pag, fmt.Sprintf("/turnos/%d/reintentar", b)) || strings.Contains(pag, "reiniciado") {
		t.Error("no se ofrece reintentar, o se dice que fue un reinicio")
	}
	close(sigue)
	x.espera(c)
	if len(x.tg.sent) != 0 {
		t.Error("a Telegram:", x.tg.sent)
	}
}

// Sin JavaScript: #fin está detrás del último mensaje y no en la barra pegada, y mientras se
// contesta la página se recarga yendo a otra dirección (con #fin en la misma, no se recarga).
func TestFinSinJavaScript(t *testing.T) {
	x := nuevoChat(t)
	sigue := make(chan struct{})
	x.contes = func(context.Context, turno) (cierre, []ask) {
		<-sigue
		return cierre{Estado: turnoHecho, Texto: "ya"}, nil
	}
	id := x.escribe("fin-uno-1", "hola")
	<-x.llegado
	_, pag := x.pide(ana(), "GET", "/", "", "")
	if !regexp.MustCompile(`<meta http-equiv="refresh" content="5; url=/\?r=\d+#fin">`).MatchString(pag) {
		t.Error("no se recarga")
	}
	fin, barra := strings.Index(pag, `<div class="fin-hilo" id="fin"></div>`), strings.Index(pag, `<div class="pide-abajo"`)
	if fin < strings.Index(pag, `class="pensando"`) || barra < fin || strings.Count(pag, `id="fin"`) != 1 {
		t.Error("#fin no está al final del hilo")
	}
	if !strings.Contains(pag, `enterkeyhint="enter"`) { // en el móvil, esa tecla salta de línea
		t.Error("la tecla promete enviar")
	}
	close(sigue)
	x.espera(id)
	if _, pag = x.pide(ana(), "GET", "/?r=1", "", ""); strings.Contains(pag, "refresh") {
		t.Error("contestado, se sigue recargando")
	}
}

// Lo de progreso que llega cuando el turno ya está contestado no sale: la página se quedaría
// pensando para siempre.
func TestProgresoTarde(t *testing.T) {
	x := nuevoChat(t)
	a := x.escribe("tarde-uno-1", "uno")
	x.espera(a)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", x.url+"/chat/directo?desde=2", nil)
	for k, v := range ana() {
		req.Header.Set(k, v)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	d := &x.piezas().directo
	d.mu.Lock()
	n := 0
	for o := range d.oyentes[conversacion(x.conf)] {
		o.vivos <- vivo{evTurnoInicio, enMarcha{Turno: a}}
		n++
	}
	d.mu.Unlock()
	x.escribe("tarde-dos-2", "dos")
	s := bufio.NewScanner(res.Body)
	for s.Scan() && s.Text() != "event: mensaje.fin" {
		if s.Text() == fmt.Sprintf(`data: {"turno":%d}`, a) {
			t.Error("progreso de un turno ya contestado")
		}
	}
	if n != 1 || s.Err() != nil {
		t.Error(n, s.Err())
	}
}

// Una pregunta caducada dice cuál era, y no que no se hizo: eso solo lo sabe la app.
func TestPreguntaCaducada(t *testing.T) {
	x := nuevoChat(t)
	q := filaAsk{ID: "x", Estado: askPendiente, Caduca: time.Now().Add(-time.Minute), askGuardada: askGuardada{Titulo: "Borrar", Texto: "gasto de 7,00 € · «Teatro»"}}
	if v := x.vistaAsk(q); v.Estado != askCaducada || v.Fin != "gasto de 7,00 € · «Teatro» — Ha caducado." {
		t.Errorf("%+v", v)
	}
	q.Texto = ""
	if v := x.vistaAsk(q); v.Fin != "Ha caducado." {
		t.Errorf("%q", v.Fin)
	}
}

func TestTextosDeLaWeb(t *testing.T) {
	x := nuevoChat(t)
	p := newPseudonyms(x.store, 42, false)
	if v := x.vistaMensaje(t.Context(), x.conf, p, mensajeGuardado{Role: "user", Texto: buttonLabel + " El jueves"}); v.Etiqueta != "" || fmt.Sprint(v.Texto) != fmt.Sprint(sinFormato("El jueves")) {
		t.Errorf("un botón: %+v", v)
	}
	if v := x.vistaMensaje(t.Context(), x.conf, p, mensajeGuardado{Role: "user", Texto: "[foto] mira"}); v.Etiqueta != "Foto" {
		t.Errorf("una foto: %+v", v)
	}
	if s := recordado(recuerdo{Texto: "Prefiere el tren"}, "").Texto; s != "Lo recordaré: «Prefiere el tren»" {
		t.Error(s)
	}
	for _, c := range []config{{}, {BaseURL: "http://127.0.0.1:1", APIKey: "k", DailyLimit: 5}} {
		v := &vueltas{a: x.agent, c: c}
		if _, err := v.contesta(t.Context()); err == nil || !strings.Contains(err.Error(), "en Administración, Asistente") {
			t.Error(err)
		}
	}
	// A otra cuenta, su inicio; el del asistente le daría el mismo error.
	otra := ana().con("X-Auth-User", "luis").con("Accept", "text/html").con("X-Forwarded-Prefix", "/asistente")
	if code, pag := x.pide(otra, "GET", "/", "", ""); code != 403 || !strings.Contains(pag, `<a href="/">Ir al inicio</a>`) || strings.Contains(pag, "Ir al inicio de") {
		t.Errorf("%d %s", code, pag)
	}
}

// Qué fallos de la base se pasan solos: con esos se insiste en guardar la respuesta.
func TestQueFallosSePasan(t *testing.T) {
	for codigo, quiere := range map[string]bool{"57P03": true, "08006": true, "40001": true, "55P03": true, "23505": false, "42P01": false, "": false} {
		if got := sePasa(fmt.Errorf("guardar: %w", &pgconn.PgError{Code: codigo})); got != quiere {
			t.Errorf("%q: %v", codigo, got)
		}
	}
}
