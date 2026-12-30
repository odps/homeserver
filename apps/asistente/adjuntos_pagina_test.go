package asistente

import (
	"context"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"homeserver/platform/apptest"
)

func delChat(t *testing.T, fichero string) string {
	t.Helper()
	b, err := os.ReadFile("web/static/" + fichero)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// Sin JavaScript no se ofrece lo que solo hace chat.js, y un fichero se manda con su propio
// formulario. El identificador no es el mismo: volver atrás y mandar lo otro no lo repite.
func TestPaginaAdjuntos(t *testing.T) {
	x := nuevoChat(t)
	_, pag := x.pide(ana(), "GET", "/", "", "")
	for _, id := range []string{"ficha", "grabando", "adjuntar", "menu-adjuntar", "ubicacion"} {
		if !regexp.MustCompile(`<[^>]* id="` + id + `"[^>]* hidden>`).MatchString(pag) {
			t.Errorf("%s: no está, o se ve sin JavaScript", id)
		}
	}
	sin := regexp.MustCompile(`(?s)<noscript>.*?</noscript>`).FindString(pag)
	if !strings.Contains(sin, `action="/adjuntos" enctype="multipart/form-data"`) || !strings.Contains(sin, `name="fichero"`) {
		t.Error("sin JavaScript no se puede mandar un fichero")
	}
	ids := regexp.MustCompile(`name="id_cliente" value="([^"]+)"`).FindAllStringSubmatch(pag, -1)
	vistos := map[string]bool{} // el de la caja, el del fichero y el de la ayuda
	for _, id := range ids {
		vistos[id[1]] = len(id[1]) <= 64
	}
	if len(ids) != 3 || len(vistos) != 3 || !vistos[ids[1][1]] || !vistos[ids[2][1]] {
		t.Error(ids)
	}
	if strings.Contains(pag, "por ahora, por Telegram") || strings.Contains(pag, " style=") || strings.Contains(pag, " onclick") {
		t.Error("texto viejo, o algo en línea")
	}
}

// Lo que mira la página antes de subir es lo mismo que admite el servidor.
func TestTopesDeLaPagina(t *testing.T) {
	m := regexp.MustCompile(`topes = \{ foto: (\d+) << 20, pdf: (\d+) << 20, voz: (\d+) << 20 \}`).FindStringSubmatch(delChat(t, "chat.js"))
	if m == nil {
		t.Fatal("no están")
	}
	for i, quiere := range []int{maxFoto, maxAttachment, maxVoiceBytes} {
		if n, _ := strconv.Atoi(m[i+1]); n<<20 != quiere {
			t.Errorf("%d MB, y el servidor admite %d", n, quiere>>20)
		}
	}
}

// Sin JavaScript la página se recarga mientras se contesta, y borraría lo que se escriba:
// entonces no hay dónde escribir.
func TestEsperaSinCaja(t *testing.T) {
	x := nuevoChat(t)
	sigue := make(chan struct{})
	contes := x.contes
	x.contes = func(ctx context.Context, t turno) (cierre, []ask) { <-sigue; return contes(ctx, t) }
	id := x.escribe("espera-uno-1", "hola")
	<-x.llegado
	_, pag := x.pide(ana(), "GET", "/", "", "")
	if !strings.Contains(pag, `id="abajo" data-en-marcha>`) || !strings.Contains(pag, "Cuando conteste podrás seguir escribiendo") {
		t.Error("no se esconde la caja, o no se dice por qué")
	}
	if !strings.Contains(delChat(t, "app.css"), "@media (scripting: none) { [data-en-marcha] :is(.escribe, .suelto) { display: none; } }") {
		t.Error("falta la regla que la esconde")
	}
	close(sigue)
	x.espera(id)
	if _, pag = x.pide(ana(), "GET", "/", "", ""); strings.Contains(pag, "data-en-marcha") {
		t.Error("contestado, sigue sin caja")
	}
}

// Lo olvidado en la página Recuerdos se cuenta a las del chat que haya abiertas, y sin decir
// qué era.
func TestOlvidadoEnOtraVentana(t *testing.T) {
	x := nuevoChat(t)
	x.escribe("olvido-uno-1", "hola")
	apunta := func(texto string) string {
		m, err := x.store.apuntaRecuerdo(t.Context(), "ana", recuerdo{Texto: texto, Categoria: "persona", Estado: recuerdoGuardado})
		if err != nil {
			t.Fatal(err)
		}
		return m.ID
	}
	a, b, c := apunta("Prefiere el tren"), apunta("Le gusta el té"), apunta("Entrena por la tarde")
	olvidados := func(ruta string) string {
		t.Helper()
		_, desde, _, err := x.pendientes(t.Context(), x.conf, 0)
		if err != nil {
			t.Fatal(err)
		}
		o, sale, _ := x.piezas().directo.entra(conversacion(x.conf), &x.piezas().directo.streams, maxStreams)
		defer sale()
		if code, _ := x.pide(ana(), "POST", ruta, "application/x-www-form-urlencoded", "confirmar=1"); code != http.StatusSeeOther {
			t.Fatal(code)
		}
		select {
		case <-o.despierta:
		default:
			t.Error("no se despierta a las páginas")
		}
		evs, _, _, err := x.pendientes(t.Context(), x.conf, desde)
		if err != nil {
			t.Fatal(err)
		}
		out := ""
		for _, e := range evs {
			if e.Tipo == evOlvidado {
				out += string(e.Datos)
			}
		}
		return out
	}
	if got := olvidados("/recuerdos/" + a + "/borrar"); got != `{"ids":["`+a+`"]}` {
		t.Errorf("uno: %s", got)
	}
	if got := olvidados("/recuerdos/" + a + "/borrar"); got != "" {
		t.Errorf("otra vez: %s", got)
	}
	if got := olvidados("/recuerdos/borrar"); !strings.Contains(got, b) || !strings.Contains(got, c) || strings.Contains(got, "té") {
		t.Errorf("todo: %s", got)
	}
	js := delChat(t, "chat.js")
	if !strings.Contains(js, "case 'recuerdo.olvidado': olvida(d)") || strings.Count(js, "'recuerdo.olvidado'") != 2 {
		t.Error("la página no lo escucha")
	}
}

// Para ver la página con lo que se sube (HS_VER=127.0.0.1:8899). Hace de servidor lento, y
// lo que falla se pide en el texto.
func TestVerAdjuntos(t *testing.T) {
	x := nuevoChat(t)
	x.geo.Nominatim = fakeGeo(t).URL
	contes := x.contes
	x.contes = func(ctx context.Context, t turno) (cierre, []ask) {
		if strings.Contains(t.Texto, "en marcha") {
			time.Sleep(3 * time.Second)
		}
		return contes(ctx, t)
	}
	apptest.See(t, "/asistente", "Ana", http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		r.Header.Set("X-Auth-Via", "web")
		switch {
		case r.URL.Path == "/_recuerda":
			m, _ := x.store.apuntaRecuerdo(t.Context(), "ana", recuerdo{Texto: "Prefiere entrenar por la tarde", Categoria: "persona", Estado: recuerdoGuardado})
			g := evOrdenDada{Aviso: guardaAvisos(r.Context(), newPseudonyms(x.store, conversacion(x.conf), false), []aviso{recordado(m, "")})[0]}
			pgx.BeginFunc(r.Context(), x.store.db, func(tx pgx.Tx) error {
				_, err := x.store.publica(r.Context(), tx, conversacion(x.conf), "ana", 0, evOrden, g)
				return err
			})
			x.avisaPaginas(conversacion(x.conf))
		case r.URL.Path == "/chat/adjuntos":
			in, err := leeSubida(rw, r)
			if err != nil {
				chatWeb{x.agent, nil}.contestaErr(rw, err)
				return
			}
			if strings.Contains(in.texto, "dañada") {
				fallaJSON(rw, http.StatusUnprocessableEntity, "no_se_lee", "No puedo leer esa foto: está dañada o es de otro tipo. Prueba con otra.")
				return
			}
			e := entrada{Texto: in.texto, Etiqueta: "[" + in.tipo + "]", Dicho: time.Now(), Via: viaWeb, IDCliente: in.idCliente}
			if in.tipo == subeVoz {
				time.Sleep(1500 * time.Millisecond)
				e.Texto, e.Etiqueta = "Apunta que el jueves a las seis tengo dentista", ""
			}
			rec, err := x.recibe(r.Context(), x.conf, e, deWeb{})
			if err != nil {
				chatWeb{x.agent, nil}.contestaErr(rw, errDeCola(err))
				return
			}
			daJSON(rw, http.StatusAccepted, map[string]any{"turno": rec.Turno, "texto": e.Texto, "bytes": len(in.datos)})
		default:
			x.h.ServeHTTP(rw, r)
		}
	}))
}
