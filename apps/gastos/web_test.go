package gastos

import (
	"net/url"
	"regexp"
	"strings"
	"testing"

	"homeserver/platform/apptest"
)

// TestSee enseña la app con los datos de ejemplo: ver apptest.See.
func TestSee(t *testing.T) {
	e := newTestApp(t)
	e.seed()
	apptest.See(t, "/gastos", "Ana", e.env.Mux)
}

// TestLead: con qué abre el mes.
func TestLead(t *testing.T) {
	now := monthView{Current: true, DaysLeft: 21}
	for _, c := range []struct {
		budget, inBudget, all int64
		m                     monthView
		want, sub             string
	}{
		{60000, 53025, 56124, now, "Quedan 69 €", "para 21 días"},
		{60000, 59250, 59250, monthView{Current: true, DaysLeft: 1}, "Quedan 7,50 €", "para 1 día"},
		{60000, 0, 0, monthView{Current: true}, "Quedan 600 €", "para hoy, que acaba el mes"},
		{60000, 62410, 70000, now, "Te has pasado 24 €", "y quedan 21 días"},
		{0, 0, 192840, now, "Llevas 1.928 €", "este mes"},
		{60000, 62410, 70000, monthView{}, "Te pasaste 24 €", ""},
		{60000, 10000, 10000, monthView{}, "Sobraron 500 €", ""},
		{0, 0, 10000, monthView{}, "Gastaste 100 €", ""},
	} {
		if text, sub := lead(&summary{Budget: c.budget, BudgetSpent: c.inBudget, Expenses: c.all}, c.m); text != c.want || sub != c.sub {
			t.Errorf("%+v: %q, %q", c, text, sub)
		}
	}
}

// TestPages mira lo que dice cada página con datos de ejemplo, sin datos y con errores.
func TestPages(t *testing.T) {
	e := newTestApp(t)
	e.seed()
	comida, mascotas := e.id("/categorias", "/categoria/", "Comida"), e.id("/categorias", "/categoria/", "Mascotas")
	super, cafe := e.id("/", "/movimiento/", "Supermercado del barrio"), e.id("/", "/movimiento/", "Café")
	gym, car := e.id("/suscripciones", "/suscripcion/", "Gimnasio"), e.id("/suscripciones", "/suscripcion/", "Seguro del coche")

	mov := url.Values{"tipo": {"ingreso"}, "fecha": {"2026-11-09"}, "importe": {"12,5x"}, "concepto": {"Algo"}, "cuenta": {"Bizum"}, "mes": {"2026-11"}}
	sub := url.Values{"nombre": {"Algo"}, "importe": {"1"}, "periodicidad": {"anual"}, "proximo": {""}}
	for _, p := range []struct {
		name, path, user string
		form             url.Values
		want, not        []string
	}{
		{"movimientos", "/", "ana", nil, []string{"Noviembre 2026", "Gastos", "Balance", "hoy", "ayer", "Gasolinera de ejemplo", "−23,40 €", "&#43;1.650,00 €", "Talia", "suscripción",
			`href="/movimiento/`, `action="/movimiento/nuevo"`, `name="mes" value="2026-11"`, "Automática (por las reglas)", `<option value="Bizum">`,
			`href="?mes=2026-10"`, `class="mnav off"`, "compra de la semana", "En todo octubre, ", "Quedan 69 €", "para 21 días", `class="hoy" x="30.0%"`,
			"Apuntar gasto"}, []string{"Sin movimientos", "aria-invalid", `<details class="fold mas" open`}},
		{"filtro", "/?cat=" + comida, "ana", nil, []string{"Comida: −297,65 € en 2 movimientos", `<option value="` + comida + `" selected>`}, []string{"Gasolinera"}},
		{"error al apuntar", "/movimiento/nuevo", "ana", mov, []string{"El importe no es un número.", `value="12,5x"`, `value="ingreso" checked`, " open",
			`aria-invalid="true" aria-describedby="mal-importe" autofocus`, `id="mal-importe">El importe`}, nil},
		{"sin movimientos", "/", "luis", nil, []string{"Sin movimientos en Noviembre 2026", " open", `href="/categorias"`, "Llevas 0,00 €"}, []string{`class="hoy"`}},
		{"mes pasado", "/?mes=2026-09", "ana", nil, []string{"Septiembre 2026", `href="?mes=2026-10"`, "Alquiler", "Sobraron "}, []string{`class="hoy"`, "para 21 días"}},
		{"movimiento", "/movimiento/" + super, "ana", nil, []string{"Editar movimiento", "compra de la semana", `value="87,65"`, "¿Está mal o sobra?", "Noviembre 2026</a>"},
			[]string{"¿Borrar este movimiento?", "Apuntado por Talia"}},
		{"borrar movimiento", "/movimiento/" + cafe + "?borrar=1", "ana", nil, []string{"Apuntado por Talia", "¿Borrar este movimiento?", `name="confirmar" value="1"`}, nil},
		{"presupuesto", "/presupuesto", "ana", nil, []string{"de 600,00 €", "quedan", "Por categoría", "Comida", "pasado", `class="meter over"`, `class="limit" x="71.8"`, "Mes a mes",
			"Frente a todo octubre", "faltan 21 días", `class="hoy" x="30.0%"`, "el mes va por el 30 %"}, []string{"Asistente"}},
		{"presupuesto de otro mes", "/presupuesto?mes=2026-06", "ana", nil, []string{`class="meter plain"`, "sin presupuesto"}, []string{"días del mes"}},
		{"sin presupuesto", "/presupuesto?mes=2026-09", "luis", nil, []string{"Aún no tienes presupuestos", "Nada gastado en Septiembre 2026"}, nil},
		{"suscripciones", "/suscripciones", "ana", nil, []string{"Al mes, unos", "Al año, unos", "Gimnasio de ejemplo", "Sin registrar", "Registrar cobro", "<strong>hoy</strong>", "sin aviso",
			"aviso el mismo día", "65,22 €/mes", `action="/suscripcion/nueva"`, "/suscripcion/" + gym + "/cobro"}, []string{"/suscripcion/" + car + "/cobro", "Telegram"}},
		{"sin suscripciones", "/suscripciones", "luis", nil, []string{"Sin suscripciones", " open"}, nil},
		{"error en una suscripción", "/suscripcion/nueva", "ana", sub, []string{"La fecha del próximo cobro no es válida", `<option value="anual" selected>`, `value="Algo"`, `id="mal-proximo"`}, nil},
		{"suscripción", "/suscripcion/" + car, "ana", nil, []string{"Seguro del coche de ejemplo", "Unos 35,00 € al mes", "Tras el próximo, el 1 mar 2028", `action="/suscripcion/` + car + `/cobro"`,
			"¿Te has dado de baja?"}, nil},
		{"borrar suscripción", "/suscripcion/" + gym + "?borrar=1", "ana", nil, []string{"¿Borrar esta suscripción?", `action="/suscripcion/` + gym + `/borrar"`}, nil},
		{"categorías", "/categorias", "ana", nil, []string{"Presupuesto al mes", `name="p` + comida + `" value="350"`, "Mascotas", "Reglas", "mercadona", `action="/regla/`,
			`action="/reglas/nueva"`, "este mes"}, nil},
		{"error en una categoría", "/categorias/nueva", "ana", url.Values{"nombre": {"Comida"}, "presupuesto": {"100"}}, []string{"Ya tienes una categoría con ese nombre.", `value="Comida"`}, nil},
		{"presupuesto mal escrito", "/categorias/presupuestos", "ana", url.Values{"p" + comida: {"mucho"}}, []string{`id="mal-p` + comida + `">Ese presupuesto no es un número.`, `name="p` + comida + `" value="mucho"`}, nil},
		{"categoría", "/categoria/" + comida, "ana", nil, []string{"Comida", "de serie", "mercadona", `name="desde" value="categoria"`, `name="categoria" value="` + comida + `"`,
			"7 movimientos"}, []string{"¿Borrar"}},
		{"borrar categoría", "/categoria/" + mascotas + "?borrar=1", "ana", nil, []string{"¿Borrar Mascotas?", "veterinario", `action="/categoria/` + mascotas + `/borrar"`}, nil},
	} {
		t.Run(p.name, func(t *testing.T) {
			method := "GET"
			if p.form != nil {
				method = "POST"
			}
			code, _, body := apptest.Do(t, method, e.url+p.path, p.user, p.form)
			if code != 200 {
				t.Fatalf("%d", code)
			}
			for _, s := range append(p.want, `aria-current="page"`) {
				if !strings.Contains(body, s) {
					t.Errorf("falta %q", s)
				}
			}
			for _, s := range append(p.not, "ZgotmplZ", "<no value>", "style=", "NaN", "Inf") {
				if strings.Contains(body, s) {
					t.Errorf("sobra %q", s)
				}
			}
			if regexp.MustCompile(`\son[a-z]+=`).MatchString(body) {
				t.Error("tiene un manejador de eventos")
			}
		})
	}
}
