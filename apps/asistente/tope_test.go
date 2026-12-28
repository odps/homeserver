package asistente

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"homeserver/platform/apptest"
)

func (a *agent) gastado(t *testing.T, micros int64) {
	t.Helper()
	if err := a.store.apuntaUso(t.Context(), llmUsage{}, micros); err != nil {
		t.Fatal(err)
	}
}

func resumir(a *agent) *httptest.ResponseRecorder {
	req := httptest.NewRequest("POST", "/interno/resumir", strings.NewReader(`{"prompt":"Resume: hola"}`))
	req.RemoteAddr = "127.0.0.1:5555"
	rec := httptest.NewRecorder()
	a.internalSummary(rec, req)
	return rec
}

// Al llegar al tope no se le pide nada al modelo, tampoco los resúmenes, y se dice qué sigue
// funcionando, hasta cuándo y dónde se cambia. El mes siguiente, vuelve.
func TestTopeDelMes(t *testing.T) {
	a, tgf, c, s := scripted(t)
	a.model = "gpt-5.4-mini"
	ctx := t.Context()
	a.gastado(t, topeDeFabrica) // config{} no dice ninguno: es el de fábrica
	s.play("Hola.")
	a.handle(ctx, a.tg(c), c, msg(42, "hola"))
	got := tgf.last()
	for _, want := range []string{"tope de 4,00 € de este mes", "hasta el 1 de ", "siguen funcionando las órdenes", "Administración, Asistente"} {
		if !strings.Contains(got, want) {
			t.Errorf("falta %q: %q", want, got)
		}
	}
	var codigo string
	if err := a.store.db.QueryRow(ctx, `SELECT error_code FROM turns`).Scan(&codigo); err != nil || codigo != codPresupuesto {
		t.Errorf("%q %v", codigo, err)
	}
	if rec := resumir(a); rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "tope de 4,00 €") {
		t.Errorf("resumen de otra app: %d %s", rec.Code, rec.Body)
	}
	for i := range 40 { // un hilo largo, que ya tocaría resumir
		if err := a.store.addTurns(ctx, 42, turn{"user", fmt.Sprint(i, strings.Repeat(" palabra", 300))}, turn{"assistant", strings.Repeat("palabra ", 300)}); err != nil {
			t.Fatal(err)
		}
	}
	a.resume(ctx, c, 42)
	if s.n != 0 {
		t.Fatalf("%d peticiones pasado el tope", s.n)
	}
	a.handle(ctx, a.tg(c), c, msg(42, "/uso"))
	if got := tgf.last(); !strings.Contains(got, "unos 4,00 € de los 4,00 € de tope") {
		t.Errorf("/uso: %q", got)
	}
	// Con más tope, sigue.
	mas := c
	mas.MonthlyMicros = 2 * topeDeFabrica
	a.handle(ctx, a.tg(mas), mas, msg(42, "hola"))
	if tgf.last() != "Hola." {
		t.Errorf("subido el tope: %q", tgf.last())
	}
	// Lo del mes pasado no cuenta.
	if _, err := a.store.db.Exec(ctx, `UPDATE usage SET day = date_trunc('month', $1::date) - interval '1 day'`, hoyMadrid()); err != nil {
		t.Fatal(err)
	}
	s.n = 0
	a.handle(ctx, a.tg(c), c, msg(42, "hola"))
	if tgf.last() != "Hola." || resumir(a).Code != http.StatusOK || s.n == 0 {
		t.Errorf("mes nuevo: %q", tgf.last())
	}
}

// El tope se escribe con coma o con punto, y nada de lo que se ponga lo quita.
func TestTopeEnLaConfiguracion(t *testing.T) {
	path := filepath.Join(t.TempDir(), "claves.env")
	for in, want := range map[string]int64{"MONTHLY_EUR=3,5": 3_500_000, "MONTHLY_EUR=3.05": 3_050_000, "MONTHLY_EUR=12": 12_000_000,
		"": topeDeFabrica, "MONTHLY_EUR=0": topeDeFabrica, "MONTHLY_EUR=0,00": topeDeFabrica, "MONTHLY_EUR=-1": topeDeFabrica,
		"MONTHLY_EUR=NaN": topeDeFabrica, "MONTHLY_EUR=1e9": topeDeFabrica, "MONTHLY_EUR=mucho": topeDeFabrica, "MONTHLY_EUR=": topeDeFabrica} {
		os.WriteFile(path, []byte(in+"\n"), 0o600)
		if c, _ := loadConfig(path); c.topeMes() != want {
			t.Errorf("%q: %d", in, c.topeMes())
		}
	}
	if (config{}).topeMes() != topeDeFabrica {
		t.Error("sin configuración no hay tope")
	}
}

// Al 80 % se avisa una vez al mes, por donde se conteste.
func TestAvisoDelTope(t *testing.T) {
	const aviso = "Este mes llevo gastados 3,20 € de los 4,00 €"
	a, tgf, c, s := scripted(t)
	a.model = "gpt-5.4-mini"
	s.usage = llmUsage{PromptTokens: 1} // una millonésima
	ctx := t.Context()
	s.play("Hola.")
	dice := func() (n int) {
		tgf.mu.Lock()
		defer tgf.mu.Unlock()
		for _, m := range tgf.sent {
			n += strings.Count(m, aviso)
		}
		return n
	}
	a.gastado(t, topeDeFabrica*8/10-2)
	a.handle(ctx, a.tg(c), c, msg(42, "hola"))
	if n := dice(); n != 0 {
		t.Fatal("avisa antes de tiempo")
	}
	a.gastado(t, 1)
	a.handle(ctx, a.tg(c), c, msg(42, "hola"))
	a.handle(ctx, a.tg(c), c, msg(42, "hola"))
	if n := dice(); n != 1 {
		t.Fatalf("avisa %d veces: %q", n, tgf.sent)
	}
	if err := a.store.ponAvisoTope(ctx, "2020-01"); err != nil { // el de otro mes
		t.Fatal(err)
	}
	for i := range 2 {
		r, err := a.recibe(ctx, c, entrada{Texto: "hola", Via: viaWeb, IDCliente: fmt.Sprint("aviso-web-", i)}, deWeb{})
		if err != nil {
			t.Fatal(err)
		}
		<-r.Fin
	}
	evs, _, err := a.store.eventosDesde(ctx, 42, "ana", 0)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, e := range evs {
		var m evMensaje
		if e.Tipo == evMensajeFin && a.store.abreEvento(e, &m) == nil && len(m.Avisos) > 0 {
			n++
		}
	}
	if n != 2 || dice() != 1 { // el de Telegram y el de la web
		t.Errorf("%d avisos en la página, %d en Telegram", n, dice())
	}
}

// De un modelo sin precio se cuenta algo, más caro que el que se conoce, y se dice.
func TestModeloSinPrecio(t *testing.T) {
	u := llmUsage{PromptTokens: 100_000, CompletionTokens: 1000}
	u.PromptDetails.Cached = 90_000
	sabido, ok := micros("gpt-5.4-mini", u)
	otro, ok2 := micros("mi-modelo", u)
	if !ok || ok2 || otro < 4*sabido {
		t.Fatalf("%d y %d", sabido, otro)
	}
	a, tgf, c, s := scripted(t)
	ctx := t.Context()
	s.play("Hola.")
	a.handle(ctx, a.tg(c), c, msg(42, "hola"))
	if m, _ := a.store.usageMonth(ctx); m.Micros == 0 {
		t.Error("cuesta cero")
	}
	a.handle(ctx, a.tg(c), c, msg(42, "/uso"))
	a.writeStatus(ctx, true)
	b, _ := os.ReadFile(a.statusPath)
	if !strings.Contains(tgf.last(), "No sé lo que cuesta el modelo «m»") || !strings.Contains(string(b), "No sé lo que cuesta") || !strings.Contains(string(b), `"month_limit": 4000000`) {
		t.Errorf("no se dice: %q %s", tgf.last(), b)
	}
}

// Dos a la vez no pasan por el mismo hueco: del tope se pasa, como mucho, la última.
func TestDosALaVezEnElTope(t *testing.T) {
	a, _, c, _ := scripted(t)
	ctx := t.Context()
	a.gastado(t, topeDeFabrica-topeTurno/2)
	uno, err := a.aparta(ctx, c, topeTurno)
	if err != nil {
		t.Fatal(err)
	}
	var tope errTope
	if _, err := a.aparta(ctx, c, topeTurno); !errors.As(err, &tope) {
		t.Fatalf("el segundo entra: %v", err)
	}
	uno.suelta()
	if uno, err = a.aparta(ctx, c, topeTurno); err != nil {
		t.Fatalf("no se devuelve lo que no se usa: %v", err)
	}
	// Lo que no se puede guardar sigue contando.
	if _, err := a.store.db.Exec(ctx, `ALTER TABLE usage RENAME COLUMN cost_micros TO otra`); err != nil {
		t.Fatal(err)
	}
	l := llm{model: "gpt-5.4-mini"}
	uno.apunta(ctx, l, nil, nil, llmUsage{CompletionTokens: 100_000}, nil)
	uno.suelta()
	if _, err := a.store.db.Exec(ctx, `ALTER TABLE usage RENAME COLUMN otra TO cost_micros`); err != nil {
		t.Fatal(err)
	}
	if _, err := a.aparta(ctx, c, 1); !errors.As(err, &tope) {
		t.Fatalf("se olvida lo que no se guardó: %v", err)
	}
}

// Una petición que se corta a mitad puede que se cobre: cuenta lo que se mandó.
func TestPeticionPerdidaCuenta(t *testing.T) {
	a, _, c, _ := scripted(t)
	a.model = "gpt-5.4-mini"
	corta := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		panic(http.ErrAbortHandler)
	}))
	defer corta.Close()
	c.BaseURL = corta.URL
	a.handle(t.Context(), a.tg(c), c, msg(42, "hola"))
	if m, _ := a.store.usageMonth(t.Context()); m.Micros == 0 {
		t.Error("no cuenta")
	}
	corta.Close() // y si ni siquiera se ha podido enviar, no
	if _, err := a.store.db.Exec(t.Context(), `DELETE FROM usage`); err != nil {
		t.Fatal(err)
	}
	a.handle(t.Context(), a.tg(c), c, msg(42, "hola"))
	if m, _ := a.store.usageMonth(t.Context()); m.Micros != 0 {
		t.Errorf("cuenta lo que no se ha enviado: %d", m.Micros)
	}
}

// El día y el mes son los de Madrid, esté la base en la zona que esté.
func TestElDiaEsElDeMadrid(t *testing.T) {
	a, _, _ := newTestAgent(t)                                          // con una sola conexión: SET vale para todo
	for _, zona := range []string{"Etc/GMT+12", "Pacific/Kiritimati"} { // en una de las dos es otro día
		if _, err := a.store.db.Exec(t.Context(), `SELECT set_config('TimeZone', $1, false)`, zona); err != nil {
			t.Fatal(err)
		}
		a.gastado(t, 1)
	}
	var dias int
	var dia string
	if err := a.store.db.QueryRow(t.Context(), `SELECT count(*), min(day)::text FROM usage`).Scan(&dias, &dia); err != nil || dias != 1 || dia != time.Now().In(madrid).Format(time.DateOnly) {
		t.Fatalf("%d días, %s: %v", dias, dia, err)
	}
	if u, _ := a.store.usageToday(t.Context()); u.Requests != 2 {
		t.Errorf("hoy: %+v", u)
	}
}

// ---- Lo que quedaba de la cola ----

// paraAlAcabar pulsa «Parar» en cuanto se tiene la respuesta, antes de guardarla.
type paraAlAcabar struct {
	destino
	para func()
}

func (p paraAlAcabar) empieza(context.Context, turno) func() { return p.para }

// «Parar» mientras se guarda la respuesta: ya está en la página, y a Telegram llega igual.
func TestPararAlGuardar(t *testing.T) {
	a, tgf, c, s := scripted(t)
	s.play("Aquí la tienes.")
	var id int64
	if err := a.store.db.QueryRow(t.Context(), `INSERT INTO turns (chat_id, owner, via, state, said_at) VALUES (42, 'ana', 'telegram', 'en_curso', now()) RETURNING id`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancelCause(t.Context())
	a.resuelve(ctx, c, turno{ID: id, Chat: 42, Dueno: "ana", entrada: entrada{Texto: "hola", Via: viaTelegram, Dicho: time.Now()}, Oculto: "hola", Intento: 1},
		paraAlAcabar{a.porTelegram(a.tg(c)), func() { cancel(errParado) }})
	var estado string
	if err := a.store.db.QueryRow(t.Context(), `SELECT state FROM turns WHERE id = $1`, id).Scan(&estado); err != nil || estado != "hecho" || tgf.last() != "Aquí la tienes." {
		t.Fatalf("%q, Telegram: %q %v", estado, tgf.last(), err)
	}
}

// La respuesta llega a Telegram y no se puede guardar. Al guardarla luego, la pregunta queda con
// el número de su mensaje y como esté: contestada, si ya se ha pulsado el botón.
func TestBotonAntesDeGuardar(t *testing.T) {
	for _, acto := range []string{actConfirm, actCancel, ""} {
		t.Run("pulsa "+acto, func(t *testing.T) {
			y := newConfirming(t, true)
			x := &chatDePrueba{agent: y.agent, t: t, tg: y.tg, conf: y.conf, logs: &apptest.Log{}}
			tg := y.telegramAt
			con := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { // Telegram, que da el número
				resp, err := http.Post(tg+r.URL.Path, "application/json", r.Body)
				if err != nil {
					return
				}
				resp.Body.Close()
				io.WriteString(w, `{"ok":true,"result":{"message_id":77}}`)
			}))
			defer con.Close()
			y.telegramAt = con.URL
			vuelve := x.sinBase("57P03")
			fin := make(chan struct{})
			go func() {
				defer close(fin)
				y.llm.play("Falta que pulses el botón.", []toolCall{callFor("gastos_borrar", `{"id":"`+coffee+`"}`)})
				y.handle(t.Context(), y.agent.tg(y.conf), y.conf, msg(42, "borra el café"))
			}()
			var datos [][]string
			x.hasta("no llega el botón", func() bool { _, datos = y.buttons(); return len(datos) > 0 })
			if n := x.cuenta(`SELECT count(*) FROM asks`); n != 0 {
				t.Fatal("sí se había guardado")
			}
			m := msg(42, "Borrar un movimiento\n"+coffeeAsk)
			m.MessageID = 77
			quiere, veces := askPendiente, 0
			switch acto {
			case actConfirm:
				y.press(datos[0][0], m)
				y.press(datos[0][0], m) // dos veces
				quiere, veces = askHecha, 1
			case actCancel:
				y.press(datos[0][1], m)
				quiere, veces = askNo, 1
			}
			x.hasta("no se apunta el número", func() bool {
				y.agent.mu.Lock()
				defer y.agent.mu.Unlock()
				for _, s := range y.sueltas {
					return s.Mensaje == 77
				}
				return false
			})
			vuelve()
			<-fin
			asks, err := y.store.asks(t.Context(), 42, "ana", `true`)
			if err != nil || len(asks) != 1 || asks[0].Estado != quiere || asks[0].TgMessage != 77 {
				t.Fatalf("%v %+v", err, asks)
			}
			if y.app.has(coffee) != (acto != actConfirm) {
				t.Error("en la app no ha quedado igual")
			}
			evs, _, _ := y.store.eventosDesde(t.Context(), 42, "ana", 0)
			resueltas := 0
			for _, e := range evs {
				if e.Tipo == evResuelta {
					resueltas++
				}
			}
			h := y.historyText()
			if resueltas != veces || strings.Count(h, buttonLabel) != veces || strings.Contains(h, "Pendiente de que") != (veces == 0) || strings.Index(h, "Falta que pulses") > strings.Index(h+buttonLabel, buttonLabel) {
				t.Errorf("%d resueltas; %s", resueltas, h)
			}
			if len(y.sueltas) != 0 {
				t.Error("quedan sueltas")
			}
			if acto == "" { // y en la web se puede contestar
				if q, err := y.resuelveAsk(t.Context(), y.conf, asks[0], true, viaWeb); err != nil || q.Estado != askHecha {
					t.Errorf("%+v %v", q, err)
				}
			}
		})
	}
}

// Tras un reinicio no se dice que no se contestó a lo que se estaba contestando: puede que
// llegara y no diese tiempo a guardarlo.
func TestReinicioContestando(t *testing.T) {
	a, tgf, c, _ := scripted(t)
	for estado, dice := range map[string]string{"en_curso": "mientras contestaba a «hola»", "espera": "antes de contestarte a «hola»"} {
		r, err := a.recibe(t.Context(), c, entrada{Texto: "hola", Via: viaTelegram}, deWeb{})
		if err != nil {
			t.Fatal(err)
		}
		<-r.Fin
		if _, err := a.store.db.Exec(t.Context(), `UPDATE turns SET state = $2 WHERE id = $1`, r.Turno, estado); err != nil {
			t.Fatal(err)
		}
		a.recupera(t.Context(), c)
		if got := tgf.last(); !strings.Contains(got, dice) || estado == "en_curso" && strings.Contains(got, "antes de contestarte") {
			t.Errorf("%s: %q", estado, got)
		}
	}
	if s := textoDeCodigo(codInterrumpido); strings.Contains(s, "antes de") {
		t.Error(s)
	}
}
