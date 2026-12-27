package asistente

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestAsksCondition(t *testing.T) {
	for text, want := range map[string]bool{
		"si el viernes no llueve apúntame gimnasio":           true,
		"ponme pádel la primera tarde que no llueva":          true,
		"mira si tengo leche en la lista":                     false,
		"sí, apúntalo":                                        false,
		"apunta leche":                                        false,
		"dime si llueve el viernes y si no apúntame gimnasio": true,
		"apunta 20 € de comida, si no te importa":             false,
		"si te parece apunta 12 € de café":                    false,
		"apunta leche y pan, si puede ser":                    false,
		"apunta que si no llamo al banco me cobran":           false,
		"recuérdame preguntar a Ana si viene":                 false,
	} {
		if got := pideCondicion(text); got != want {
			t.Errorf("%q: %v", text, got)
		}
	}
}

// Las seis caen entre dos huecos: no se apunta aunque el modelo lo dé por libre. Repetida, sí:
// puede quererlo aunque choque.
func TestEventMustFitTheGap(t *testing.T) {
	var k condiciones
	hoy := time.Date(2026, 11, 3, 21, 0, 0, 0, madrid)
	k.apuntaHuecos(`{"desde":"2026-11-06","franja":"15:00-22:00","min_minutos":60}`,
		`{"huecos":[{"dia":"vie 6 nov","desde":"15:00","hasta":"17:00","minutos":120},{"dia":"vie 6 nov","desde":"20:00","hasta":"22:00","minutos":120}]}`, hoy)
	bad := `{"titulo":"Gimnasio","inicio":"2026-11-06 18:00"}`
	if why := k.frena("agenda_crear_evento", bad); !strings.Contains(why, "de 15:00 a 17:00, de 20:00 a 22:00") {
		t.Fatalf("%q", why)
	}
	for _, ok := range []string{bad, `{"inicio":"2026-11-06 15:30","fin":"2026-11-06 16:30"}`, `{"inicio":"2026-11-07 18:00"}`, `{"inicio":"2026-11-06 10:00"}`,
		`{"inicio":"2026-11-06"}`, `{"inicio":"2026-11-06 18:00","fin":"2026-11-06 18:15"}`} {
		if why := k.frena("agenda_crear_evento", ok); why != "" {
			t.Errorf("%s: %q", ok, why)
		}
	}
}

// Un día escrito de otra forma no es un día ocupado: no se frena nada.
func TestUnreadableDayIsNotBusy(t *testing.T) {
	var k condiciones
	k.apuntaHuecos(`{"desde":"2026-11-06"}`, `{"huecos":[{"dia":"6/11","desde":"08:00","hasta":"22:00"}]}`, time.Now())
	if why := k.frena("agenda_crear_evento", `{"inicio":"2026-11-06 18:00"}`); why != "" {
		t.Fatalf("%q", why)
	}
}

// Con condiciones no se escribe hasta decir si se cumplen; si falla una, lo que apunte a pesar
// de ello se frena una vez.
func TestConditionsBeforeWriting(t *testing.T) {
	var ran []string
	a, tgf, c, s := scripted(t, echoTool("tiempo", "", true, &ran), echoTool("compra_anadir", "compra", true, &ran))
	cond := condicionesTool()
	cond.run = func(context.Context, json.RawMessage) (string, error) { return "", nil }
	a.tools = append(a.tools, cond)
	add := []toolCall{callFor("compra_anadir", `{"texto":"avena"}`)}
	say := func(final string, rounds ...[]toolCall) {
		t.Helper()
		ran = nil
		s.play(final, rounds...)
		a.handle(t.Context(), a.tg(c), c, msg(42, "si el viernes no llueve añade avena a la compra"))
	}
	fails := []toolCall{callFor(toolCondiciones, `{"condiciones":[{"que":"viernes sin lluvia","dato":"80 %","se_cumple":false}]}`)}
	holds := []toolCall{callFor(toolCondiciones, `{"condiciones":[{"que":"viernes sin lluvia","dato":"0 %","se_cumple":true}]}`)}
	say("Llueve, así que no la añado.", add, fails, add)
	if len(ran) != 0 || !strings.Contains(strings.Join(s.got, " "), "viernes sin lluvia") {
		t.Fatalf("ha escrito: %q %q", ran, tgf.last())
	}
	say("Añadida.", holds, add)
	if len(ran) != 1 {
		t.Fatalf("no lo ha hecho: %q", ran)
	}
	say("Añadida.", fails, add, add) // lo repite: era lo del «si no»
	if len(ran) != 1 {
		t.Fatalf("lo pedido para ese caso: %q", ran)
	}
}

// «Apunta A y añade B»: si A choca, B tampoco, aunque vaya delante.
func TestClashStopsTheWholeBatch(t *testing.T) {
	k := condiciones{hay: true, estado: condCumplen}
	k.apuntaHuecos(`{"desde":"2026-11-06"}`, `{"huecos":[{"dia":"vie 6 nov","desde":"08:00","hasta":"17:00"}]}`, time.Now())
	add, event := callFor("compra_anadir", `{"texto":"avena"}`), callFor("agenda_crear_evento", `{"inicio":"2026-11-06 18:00"}`)
	k.miraHoras([]toolCall{add, event})
	for _, c := range []toolCall{add, event} {
		if why := k.frena(c.Function.Name, c.Function.Arguments); !strings.Contains(why, "de 08:00 a 17:00") {
			t.Errorf("%s: %q", c.Function.Name, why)
		}
	}
}

// Buscaba tres horas y ese día no hay: una hora suelta tampoco vale si lo pidió con condición.
func TestShorterThanAsked(t *testing.T) {
	event := callFor("agenda_crear_evento", `{"inicio":"2026-11-04 17:00","fin":"2026-11-04 18:00"}`)
	for _, hay := range []bool{true, false} {
		k := condiciones{hay: hay, estado: condCumplen}
		k.apuntaHuecos(`{"desde":"2026-11-04","franja":"17:00-20:00","min_minutos":180}`, `{"huecos":[]}`, time.Now())
		k.miraHoras([]toolCall{event})
		if why := k.frena(event.Function.Name, event.Function.Arguments); (why != "") != hay {
			t.Errorf("con condición %v: %q", hay, why)
		}
	}
}

func TestDayAsAgendaSaysIt(t *testing.T) {
	if got := etiquetaDia(time.Date(2026, 11, 6, 0, 0, 0, 0, time.UTC)); got != "vie 6 nov" {
		t.Fatalf("%q: tiene que ser como dayLabel, en apps/agenda", got)
	}
}

// Al preguntar por un recuerdo se dice el motivo de verdad, no que se ha leído algo de fuera.
func TestWhyItAsksAboutAMemory(t *testing.T) {
	a, tgf, c, s := scripted(t)
	a.tools = a.builtinTools()
	s.play("Falta que lo confirmes.", []toolCall{callFor("memoria_guardar", `{"texto":"Su gimnasio cierra los lunes","cita":"El gimnasio cierra los lunes","categoria":"costumbre","delicado":false}`)})
	a.handle(context.Background(), a.tg(c), c, msg(42, "el gimnasio ya abre los domingos, ahora cierra los lunes"))
	if got := strings.Join(tgf.sent, "\n"); !strings.Contains(got, whyOwn) || strings.Contains(got, whyOutside) {
		t.Fatalf("%s", got)
	}
}
