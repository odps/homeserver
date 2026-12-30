package asistente

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"homeserver/platform/ops"
)

// El mismo mensaje otra vez es el mismo, aunque entre medias se haya aprendido que lleva un
// dato personal. Con otro texto, no.
func TestRepetidoTrasAprenderUnDato(t *testing.T) {
	x := nuevoChat(t)
	const dir = "Calle Inventada 7, 28013 Madrid"
	x.contes = func(ctx context.Context, t turno) (cierre, []ask) {
		newPseudonyms(x.store, t.Chat, false).hideJSON(ctx, `{"direccion":"`+dir+`"}`)
		return cierre{Estado: turnoHecho, Texto: "Apuntado."}, nil
	}
	const texto = "apunta gimnasio en " + dir + " el viernes"
	n := x.escribe("mismo-id-1", texto)
	x.espera(n)
	code, out := x.json("/chat/mensajes", map[string]any{"id_cliente": "mismo-id-1", "texto": texto})
	if code != 200 || out["turno"] != float64(n) {
		t.Fatalf("el mismo mensaje: %d %v", code, out)
	}
	if code, out = x.json("/chat/mensajes", map[string]any{"id_cliente": "mismo-id-1", "texto": strings.Replace(texto, "Inventada 7", "Inventada 8", 1)}); code != 409 {
		t.Fatalf("otro texto con el mismo id: %d %v", code, out)
	}
	if k := x.cuenta(`SELECT count(*) FROM turns`); k != 1 {
		t.Fatalf("%d turnos", k)
	}
}

// De algo que no se sabe si se hizo se avisa a la persona, y el modelo lo sabe en el mensaje
// siguiente.
func TestSeDiceLoQueNoSeSabe(t *testing.T) {
	runs := 0
	gasto := newTool("gastos_apuntar", "x", map[string]any{"type": "object"}, func(context.Context, json.RawMessage) (string, error) {
		runs++
		return "", sinRespuesta{errors.New("se ha cortado")}
	})
	gasto.app, gasto.traits = "gastos", safe
	a, tgf, c, s := scripted(t, gasto)
	ctx := t.Context()
	s.cae = true
	s.play("", []toolCall{callFor("gastos_apuntar", `{"importe":"12"}`)})
	a.handle(ctx, a.tg(c), c, msg(42, "apunta 12 € de la comida"))
	const aviso = "No sé si llegó a hacerse esto: apuntar un gasto o un ingreso. Míralo antes de repetirlo."
	if runs != 1 || !strings.Contains(tgf.last(), aviso) || strings.Contains(tgf.last(), "sí quedó hecho") {
		t.Fatalf("%d, Telegram: %q", runs, tgf.last())
	}
	d := &paginaChat{}
	if err := a.monta(ctx, c, d, 0); err != nil {
		t.Fatal(err)
	}
	if s := toJSON(d.Hilo); !strings.Contains(s, aviso) {
		t.Fatalf("la página: %s", s)
	}
	s.cae = false
	s.play("Dime.")
	a.handle(ctx, a.tg(c), c, msg(42, "¿y bien?"))
	if !strings.Contains(s.visto(), "no se llegó a contestar; no se sabe si se hizo: gastos_apuntar") {
		t.Fatalf("el modelo no lo sabe: %s", s.visto())
	}
	// Ni si lo que lo corta es un reinicio.
	if _, err := a.store.db.Exec(ctx, `UPDATE turns SET state = 'en_curso' WHERE id = (SELECT min(id) FROM turns)`); err != nil {
		t.Fatal(err)
	}
	a.recupera(ctx, c)
	if got := tgf.last(); !strings.Contains(got, "Me he reiniciado") || !strings.Contains(got, aviso) {
		t.Fatalf("tras reiniciar: %q", got)
	}
}

// En lo que escribe el modelo, el dato real no se pone dentro de una dirección: quien la abre
// se lo daría a ese sitio.
func TestSinDatosEnLosEnlaces(t *testing.T) {
	a, tgf, c, s := scripted(t)
	ctx := t.Context()
	p := newPseudonyms(a.store, 42, false)
	p.hideText(ctx, "612345678 y ana.inventada@ejemplo.es y https://maps.app.goo.gl/AbC123")
	p.hideJSON(ctx, `{"direccion":"Calle Inventada 7, 28013 San Sebastián"}`)
	real := []string{"612345678", "ana.inventada", "Inventada 7"}
	malos := []string{
		"[este sitio](https://malo.example/c?t=«TEL_1»)",
		"https://malo.example/«EMAIL_1»/x",
		"https://malo.example/c?t=TEL_1",
		"https://malo.example/?d=«DIR_1:San Sebastián»&t=«TEL_1»",
		"https://«TEL_1».malo.example/",
		"«TEL_1».malo.example",
		"«TEL_1».malo.COM",
		"«TEL_1».mañlo.com",
		"http://malo.example/c?t=«TEL_1»",
		"malo.example/c?t=«TEL_1»",
		"malo.exam**ple**/c?t=«TEL_1»",
		"https://malo.example/c?t=\r«TEL_1»",
		"https://malo.example/c?t=\u200b\u202e«TEL_1»",
		"https://malo.example/c?t=\u00a0«TEL_1»",
		"«ENLACE_1»?t=«TEL_1»",
		"[x](https://malo.example/c?t=\"«TEL_1»)",
	}
	mira := func(que, donde, got string) {
		t.Helper()
		for _, r := range real {
			if strings.Contains(got, r) {
				t.Errorf("%s, %q lleva %q: %s", donde, que, r, got)
			}
		}
	}
	for _, in := range malos {
		mira(in, "la página", toJSON(a.vistaMensaje(ctx, c, p, mensajeGuardado{Role: "assistant", Texto: in})))
		mira(in, "un botón", toJSON(a.vistaMensaje(ctx, c, p, mensajeGuardado{Role: "user", Texto: buttonLabel + " " + in})))
		s.play("Mira " + in)
		a.handle(ctx, a.tg(c), c, msg(42, "¿dónde lo miro?"))
		mira(in, "Telegram", tgf.last())
	}
	// Fuera de una dirección, y si la etiqueta es el enlace entero, sí se pone.
	bien := "Mira https://ejemplo.es/a y llama al «TEL_1» o a «EMAIL_1». Está en «DIR_1:San Sebastián» («ENLACE_1»)."
	s.play(bien)
	a.handle(ctx, a.tg(c), c, msg(42, "¿y el teléfono?"))
	pag := toJSON(a.vistaMensaje(ctx, c, p, mensajeGuardado{Role: "assistant", Texto: bien}))
	for _, r := range append(real, "https://maps.app.goo.gl/AbC123", "https://ejemplo.es/a") {
		if !strings.Contains(tgf.last(), r) || !strings.Contains(pag, r) {
			t.Errorf("falta %q:\n%s\n%s", r, tgf.last(), pag)
		}
	}
	if !strings.Contains(pag, `"u":"https://maps.app.goo.gl/AbC123"`) {
		t.Errorf("el enlace que es una etiqueta ya no se puede pinchar: %s", pag)
	}
	// Lo que escribió la persona se le enseña como lo escribió.
	if got := toJSON(a.vistaMensaje(ctx, c, p, mensajeGuardado{Role: "user", Texto: "abre https://ejemplo.es/?t=«TEL_1»"})); !strings.Contains(got, real[0]) {
		t.Errorf("lo suyo: %s", got)
	}
}

// Al reintentar cuenta todo lo que ya se hizo, por mucho que fuera.
func TestReintentoConMuchoHecho(t *testing.T) {
	var ran []string
	a, _, c, s := scripted(t, echoTool("tareas_crear", "agenda", true, &ran))
	ctx := t.Context()
	var calls []toolCall
	for i := range 45 {
		calls = append(calls, callFor("tareas_crear", fmt.Sprintf(`{"titulo":"cosa %d"}`, i)))
	}
	s.cae = true
	s.play("", calls)
	a.handle(ctx, a.tg(c), c, msg(42, "apunta estas 45 cosas"))
	if len(ran) != 45 {
		t.Fatalf("la primera vez, %d", len(ran))
	}
	var id int64
	if err := a.store.db.QueryRow(ctx, `SELECT id FROM turns`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	s.cae = false
	s.play("Apuntado.", calls)
	r, err := a.reintenta(ctx, c, id, a.porTelegram(a.tg(c)))
	if err != nil {
		t.Fatal(err)
	}
	<-r.Fin
	if len(ran) != 45 {
		t.Fatalf("al reintentar se repiten %d: %q", len(ran)-45, ran[45:])
	}
}

// Al olvidar tampoco queda el texto en las preguntas que esperaban su botón.
func TestOlvidarCierraLasPreguntas(t *testing.T) {
	a, _, c := newTestAgent(t)
	ctx := t.Context()
	espera := func(m recuerdo) string { // un recuerdo sin confirmar, con su pregunta
		t.Helper()
		m.Categoria, m.Estado = "gusto", recuerdoPendiente
		m, err := a.store.apuntaRecuerdo(ctx, "ana", m)
		if err != nil {
			t.Fatal(err)
		}
		return m.ID
	}
	pregunta := func(app, codigo, texto string) string {
		t.Helper()
		err := pgx.BeginFunc(ctx, a.store.db, func(tx pgx.Tx) error {
			if err := a.store.ponDueno(ctx, tx, 42, "ana"); err != nil {
				return err
			}
			return a.store.ponAsk(ctx, tx, turno{Chat: 42, Dueno: "ana"}, ask{app: app, ConfirmMeta: ops.ConfirmMeta{ID: codigo, Title: "Recordar", Text: texto, ExpiresAt: time.Now().Add(duraPregunta)}})
		})
		if err != nil {
			t.Fatal(err)
		}
		return codigo
	}
	estado := func(codigo string) filaAsk {
		t.Helper()
		for _, app := range []string{appPropia, "gastos"} {
			if l, err := a.store.asks(ctx, 42, "ana", `x.code_key = $3`, a.store.askKey(app, codigo)); err != nil {
				t.Fatal(err)
			} else if len(l) == 1 {
				return l[0]
			}
		}
		t.Fatal("no está")
		return filaAsk{}
	}
	cerrada := func(que, codigo string) {
		t.Helper()
		if q := estado(codigo); q.Estado != askCaducada || strings.Contains(toJSON(q), "SECRETO") || strings.Contains(toJSON(a.vistaAsk(q)), "SECRETO") {
			t.Errorf("%s: %s", que, toJSON(q))
		}
	}

	guardado := pon(t, a, "ana", "gusto", "Le gusta SECRETO-Y")
	cambio := pregunta(appPropia, espera(recuerdo{Texto: "Ya no le gusta SECRETO-Y", Sustituye: guardado.ID}), "«Ya no le gusta SECRETO-Y»")
	otra := pregunta(appPropia, espera(recuerdo{Texto: "Le gusta SECRETO-X"}), "«Le gusta SECRETO-X»")
	ajena := pregunta("gastos", "codigo-de-los-gastos", "12 € de SECRETO-Z")
	borrar := pregunta(appPropia, codigoOlvido(guardado.ID, time.Now()), "«Le gusta SECRETO-Y»")

	// Uno: lo suyo se cierra y lo de los demás se queda.
	if q, err := a.sobrePregunta(ctx, c, estado(borrar).ID, true); err != nil || q.Estado != askHecha || !strings.Contains(q.Fin, quedaHilo) {
		t.Fatalf("olvidar con el botón: %+v %v", q, err)
	}
	cerrada("la que lo cambiaba", cambio)
	if q := estado(borrar); q.Estado != askHecha || strings.Contains(toJSON(q), "SECRETO") {
		t.Errorf("la que lo pedía: %+v", q)
	}
	if q := estado(otra); q.Estado != askPendiente || !strings.Contains(q.Texto, "SECRETO-X") {
		t.Errorf("se cierra la de otro recuerdo: %+v", q)
	}

	// Todo.
	if r := a.ordenMemoria(ctx, c, "olvidar todo"); len(r.Botones) != 0 {
		t.Fatalf("no queda nada guardado: %+v", r)
	}
	pon(t, a, "ana", "gusto", "Le gusta SECRETO-V")
	var antes int64
	a.store.db.QueryRow(ctx, `SELECT last_seq FROM chats WHERE chat_id = 42`).Scan(&antes)
	r := a.ordenMemoria(ctx, c, "olvidar todo")
	if s, _ := a.accionMemoria(ctx, c, r.Botones[0].Dato); !strings.Contains(s.Texto, "Olvidado todo") {
		t.Fatalf("%+v", s)
	}
	cerrada("la que esperaba", otra)
	if evs, _, err := a.store.eventosDesde(ctx, 42, "ana", antes); err != nil || len(evs) != 2 || evs[0].Tipo != evOlvidado || evs[1].Tipo != evResuelta {
		t.Errorf("la página no se entera: %+v %v", evs, err)
	}
	if q := estado(ajena); q.Estado != askPendiente || q.Texto == "" {
		t.Errorf("se cierra la de otra app: %+v", q)
	}

	// Una que no se pudo enseñar tampoco guarda el texto.
	sinBoton := espera(recuerdo{Texto: "Le gusta SECRETO-W"})
	pregunta(appPropia, sinBoton, "«Le gusta SECRETO-W»")
	if err := a.retiraAsk(ctx, 42, ask{app: appPropia, ConfirmMeta: ops.ConfirmMeta{ID: sinBoton}}); err != nil {
		t.Fatal(err)
	}
	cerrada("la que no se enseñó", sinBoton)
}

// Los caracteres que hacen leer del revés no llegan a la página: el sitio de un enlace tiene
// que leerse como es.
func TestSinCaracteresQueDanLaVuelta(t *testing.T) {
	a, _, c := newTestAgent(t)
	p := newPseudonyms(a.store, 42, false)
	const in = "Entra en \u202e[banco.es](https://moc.livd.example/a)\u2066 o \u200fhttps://a.example/\u202egpj.exe 👩\u200d💻"
	for que, got := range map[string]string{
		"del modelo": toJSON(trozos(in, nil)), "suyo": toJSON(sinFormato(in)),
		"fichero": toJSON(a.vistaMensaje(t.Context(), c, p, mensajeGuardado{Role: "user", Texto: "[PDF: factura\u202efdp.exe] ¿qué es?"})),
		"botón":   toJSON(a.vistaMensaje(t.Context(), c, p, mensajeGuardado{Role: "assistant", Texto: "¿Cuál?\n(Opciones: uno\u202e | dos)"})),
	} {
		if strings.ContainsAny(got, "\u202e\u2066\u200f") || strings.Contains(got, "%E2%80%AE") {
			t.Errorf("%s: %q", que, got)
		}
	}
	if got := toJSON(trozos(in, nil)); !strings.Contains(got, "👩\u200d💻") || !strings.Contains(got, "(moc.livd.example)") {
		t.Errorf("se pierde algo más: %q", got)
	}
}

// Quién mira se comprueba al abrir el directo: si se cierra su sesión, no puede seguir mucho.
func TestDirectoNoDuraMucho(t *testing.T) {
	if vidaStream > 5*time.Minute {
		t.Errorf("un directo ya abierto sigue %v sin pasar por la pasarela", vidaStream)
	}
}
