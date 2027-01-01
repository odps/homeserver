package asistente

import (
	"context"
	"net/url"
	"strings"
	"testing"
)

// Con la conversación vacía los ejemplos se tocan: mandan su texto por el formulario de
// siempre, y no el de la caja. Lo que recuerda va al lado, menos lo delicado.
func TestChatVacio(t *testing.T) {
	x := nuevoChat(t)
	for _, m := range []recuerdo{{Texto: "Prefiere el tren"}, {Texto: "Algo delicado", Delicado: true}} {
		m.Categoria, m.Estado = "persona", recuerdoGuardado
		if _, err := x.store.apuntaRecuerdo(t.Context(), "ana", m); err != nil {
			t.Fatal(err)
		}
	}
	_, pag := x.pide(ana(), "GET", "/", "", "")
	for _, e := range ejemplos {
		if !strings.Contains(pag, `form="escribe" name="texto" value="`+e+`"`) {
			t.Errorf("no se puede tocar %q", e)
		}
	}
	if !strings.Contains(pag, "Prefiere el tren") || strings.Contains(pag, "Algo delicado") {
		t.Error("al lado tiene que salir lo que recuerda, sin lo delicado")
	}
	// El navegador manda antes el botón que la caja, por su orden en la página.
	in := "id_cliente=ejemplo-uno-1&texto=" + url.QueryEscape(ejemplos[0]) + "&texto="
	if code, out := x.pide(ana(), "POST", "/", "application/x-www-form-urlencoded", in); code != 303 {
		t.Fatal(code, out)
	}
	if _, pag = x.pide(ana(), "GET", "/", "", ""); !strings.Contains(pag, `<div class="burbuja"><p>`+ejemplos[0]) || strings.Count(pag, `class="ejemplos"`) != 1 { // el de la plantilla, para cuando se borre
		t.Error("el ejemplo no se ha mandado")
	}
}

// Sin JavaScript no hay menú «+»: la ayuda va en un formulario suyo. En el de la caja, el
// navegador mandaría antes el texto vacío.
func TestAyudaSinJavaScript(t *testing.T) {
	x := nuevoChat(t)
	_, pag := x.pide(ana(), "GET", "/", "", "")
	_, sin, _ := strings.Cut(pag, "<noscript>")
	sin, _, _ = strings.Cut(sin, "</noscript>")
	if strings.Contains(sin, `form="escribe"`) || !strings.Contains(sin, `-a"><button class="btn" name="texto" value="/ayuda">`) {
		t.Fatal(sin)
	}
	if code, out := x.pide(ana(), "POST", "/", "application/x-www-form-urlencoded", "id_cliente=ayuda-uno-1-a&texto=%2Fayuda"); code != 303 {
		t.Fatal(code, out)
	}
	if _, pag = x.pide(ana(), "GET", "/", "", ""); !strings.Contains(pag, "Puedes preguntarme por") {
		t.Error("no sale la ayuda")
	}
}

// Un fallo dice qué quedó hecho, y el botón, lo que va a pasar de verdad.
func TestFalloDiceQueQuedo(t *testing.T) {
	x := nuevoChat(t)
	hecho := []string{"agenda: crear evento"}
	x.contes = func(context.Context, turno) (cierre, []ask) {
		return cierre{Estado: turnoFallido, Codigo: codProveedor, Texto: textoDeCodigo(codProveedor), Hecho: hecho}, nil
	}
	x.espera(x.escribe("fallo-uno-1", "apunta algo"))
	_, pag := x.pide(ana(), "GET", "/", "", "")
	for _, want := range []string{"No he podido terminar. ", "Esto sí quedó hecho: agenda: crear evento.", "Seguir desde ahí"} {
		if !strings.Contains(pag, want) {
			t.Errorf("falta %q", want)
		}
	}
	if js := delChat(t, "chat.js"); !strings.Contains(js, "e.codigo === 'cancelado' || /no he podido/i.test(e.mensaje) ? '' : 'No he podido terminar. '") {
		t.Error("chat.js no dice lo mismo que quePaso")
	}
	hecho = nil
	x.espera(x.escribe("fallo-dos-2", "otra"))
	if _, pag = x.pide(ana(), "GET", "/", "", ""); !strings.Contains(pag, "Repetir todo") {
		t.Error("falta «Repetir todo»")
	}
}

// Que no ha podido se dice una vez.
func TestQuePaso(t *testing.T) {
	for _, c := range [][3]string{
		{codProveedor, textoDeCodigo(codProveedor), "No he podido terminar. El modelo no ha contestado."},
		{codProveedor, "No he podido responder: he tardado demasiado.", "No he podido responder: he tardado demasiado."},
		{codInterno, textoDeCodigo(codInterno), "Algo ha fallado y no he podido contestarte."},
		{codCancelado, textoDeCodigo(codCancelado), "Lo has parado."},
	} {
		if got := quePaso(c[0], c[1]); got != c[2] {
			t.Errorf("%s: %q", c[0], got)
		}
	}
}
