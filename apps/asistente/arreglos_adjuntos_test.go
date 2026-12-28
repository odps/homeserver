package asistente

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"homeserver/platform/transit"
)

// La página sabe por el id que le puso que un fichero llegó, aunque se pierda la respuesta. Lo
// de Telegram no lo lleva.
func TestElMensajeLlevaSuID(t *testing.T) {
	x := nuevoChat(t)
	_, out := x.sube("foto-perdida-1", "foto", "", "a.jpg", fotoConLugar(t, 60, 40, 80, false))
	x.espera(int64(out["turno"].(float64)))
	r, err := x.recibe(t.Context(), x.conf, entrada{Texto: "hola", Via: viaTelegram, IDCliente: "tg:1"}, deWeb{})
	if err != nil {
		t.Fatal(err)
	}
	<-r.Fin
	_, _, cuerpo := x.sync(0)
	if strings.Count(cuerpo, `"id_cliente"`) != 1 || !strings.Contains(cuerpo, `"id_cliente":"foto-perdida-1"`) {
		t.Error(cuerpo)
	}
	// Sin pie, no se enseña lo que pone el programa en su lugar.
	_, pag := x.pide(ana(), "GET", "/", "", "")
	if strings.Contains(strings.SplitN(cuerpo, `"mensaje.fin"`, 2)[0], "Mira esto") {
		t.Error("el evento lleva una frase que no ha escrito")
	}
	if !strings.Contains(pag, `<span class="etiqueta">Foto</span></div>`) {
		t.Error("la página enseña una frase que no ha escrito, o no dice que es una foto")
	}
	js := delChat(t, "chat.js")
	for _, s := range []string{"if (fich && d.id_cliente === fich.id) entregado(fich);", "if (estado.dataset.fijo !== '1') di('');"} {
		if !strings.Contains(js, s) {
			t.Errorf("chat.js ya no hace %q (recorrido-4b.mjs)", s)
		}
	}
}

// Un turno con fichero no se puede reintentar: hay que decir que se vuelva a mandar.
func TestFalloConFichero(t *testing.T) {
	x := nuevoChat(t)
	mal := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer mal.Close()
	c := x.conf
	c.BaseURL = mal.URL
	x.config.Store(&c)
	x.conf = c
	x.piezas().cola.resuelve = nil
	for tipo, dice := range map[string]string{"foto": "La foto no se guarda: vuelve a mandarla.", "pdf": "El PDF no se guarda: vuelve a mandarlo."} {
		datos := fotoConLugar(t, 60, 40, 80, false)
		if tipo == "pdf" {
			datos = []byte("%PDF-1.7")
		}
		_, out := x.sube("fallo-de-"+tipo, tipo, "", "a", datos)
		id := int64(out["turno"].(float64))
		x.espera(id)
		if _, _, cuerpo := x.sync(0); !strings.Contains(cuerpo, dice) {
			t.Errorf("%s: %s", tipo, cuerpo)
		}
		// Y si lo que pasa es que se reinicia.
		x.sql(`UPDATE turns SET state = 'en_curso' WHERE id = $1`, id)
		x.recupera(t.Context(), c)
		_, pag := x.pide(ana(), "GET", "/", "", "")
		if !strings.Contains(pag, "Me he reiniciado mientras te contestaba. "+dice) {
			t.Errorf("%s, al reiniciar: no lo dice", tipo)
		}
	}
	id := x.escribe("fallo-de-texto", "hola")
	x.espera(id)
	if _, pag := x.pide(ana(), "GET", "/", "", ""); strings.Count(pag, "no se guarda") != 2 {
		t.Error("también se lo dice a un texto")
	}
}

// Un proveedor que no dice cuánto ha gastado no sale gratis: el tope no llegaría nunca.
func TestSinUsoCuenta(t *testing.T) {
	a, _, c, _ := scripted(t)
	a.model = "gpt-5.4-mini"
	mudo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		fmt.Fprintf(w, `{"choices":[{"message":{"role":"assistant","content":%q},"finish_reason":"stop"}]}`, strings.Repeat("vale ", 200))
	}))
	defer mudo.Close()
	c.BaseURL = mudo.URL
	_, u, err := a.llm(c).chat(t.Context(), []chatMessage{{Role: "user", Content: strings.Repeat("hola ", 200)}}, nil, "none")
	if err != nil || u.PromptTokens < 100 || u.CompletionTokens < 100 {
		t.Fatalf("%+v %v", u, err)
	}
	a.handle(t.Context(), a.tg(c), c, msg(42, "hola"))
	if m, _ := a.store.usageMonth(t.Context()); m.Micros == 0 {
		t.Error("no cuenta")
	}
}

// Lo que se olvida desde el chat también se va de las otras ventanas.
func TestOlvidadoDesdeElChat(t *testing.T) {
	x := nuevoChat(t)
	x.escribe("olvido-chat-1", "hola")
	m := pon(t, x.agent, "ana", "persona", "Prefiere el tren")
	if code, out := x.json("/chat/acciones", map[string]any{"dato": botonOlvida + m.ID}); code != 200 {
		t.Fatal(code, out)
	}
	if _, _, cuerpo := x.sync(0); !strings.Contains(cuerpo, `{"ids":["`+m.ID+`"]}`) || strings.Contains(cuerpo, "tren") {
		t.Error(cuerpo)
	}
}

// Sin Telegram, las paradas también salen de la ubicación que se dio en la página; y en las
// otras ventanas se ve que la tiene, hasta que se borra.
func TestUbicacionSinTelegram(t *testing.T) {
	x := nuevoChat(t)
	x.geo.Nominatim = fakeGeo(t).URL
	viejo := transitClient
	t.Cleanup(func() { transitClient = viejo })
	transitClient = transit.New()
	transitClient.HTTP = &http.Client{Transport: sinRed{}}
	c := x.conf
	c.TelegramUser = 0
	x.config.Store(&c)
	code, out := x.json("/chat/ubicacion", map[string]any{"lat": 40.4301234, "lon": -3.7012345})
	if code != 200 || out["seq"] == nil {
		t.Fatal(code, out)
	}
	if s := x.runTool(t.Context(), toolMap(x.agent), toolCall{Function: toolFunc("paradas_cerca", `{}`)}); strings.Contains(s, "no sé dónde está") {
		t.Error(s)
	}
	if _, _, cuerpo := x.sync(0); !strings.Contains(cuerpo, "Chamberí, Madrid") || !strings.Contains(cuerpo, "/sinubicacion") {
		t.Error(cuerpo)
	}
	x.store.forgetLocation(t.Context(), conversacion(c))
	if _, _, cuerpo := x.sync(0); strings.Contains(cuerpo, "Chamberí") {
		t.Error("borrada, la zona sigue en el hilo")
	}
}

type sinRed struct{}

func (sinRed) RoundTrip(*http.Request) (*http.Response, error) { return nil, io.ErrUnexpectedEOF }

// En un silencio whisper escribe «[MÚSICA]»: no es algo que haya dicho la persona.
func TestSilencioNoEsUnMensaje(t *testing.T) {
	for text, want := range map[string]bool{"": false, "[BLANK_AUDIO]": false, "[MÚSICA]": false, "(música) [Aplausos] ...": false, "*suspira*": false,
		"Apunta 20 euros": true, "[MÚSICA] ¿Qué tengo hoy?": true, "Sí.": true} {
		if got := seHaHablado(text); got != want {
			t.Errorf("%q: %v", text, got)
		}
	}
}
