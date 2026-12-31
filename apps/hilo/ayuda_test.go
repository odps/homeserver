package hilo

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"homeserver/apps/hilo/telar"
	"homeserver/platform/app"
	"homeserver/platform/apptest"
	"homeserver/platform/hora"
)

// Los datos de los tests son inventados: el repositorio es público.

// fakeMotor cobra lo mismo por cada respuesta, y no sale a ningún sitio.
type fakeMotor struct {
	telar.Motor
	micros int64
	hold   func(phase string) // se llama con la petición ya hecha
}

func (m *fakeMotor) IA(ctx context.Context, p telar.Peticion) (telar.Respuesta, error) {
	if m.hold != nil {
		m.hold(p.Fase)
	}
	return telar.Respuesta{Texto: "{}", Micros: m.micros}, ctx.Err()
}

// loom es un telar de mentira: hace puertas, caminos y lecturas que se reconocen, y apunta qué se
// le ha pedido.
type loom struct {
	mu    sync.Mutex
	calls []string // doors, path, y cada fase de una lectura: guion 1, escribe 1
	last  telar.LecturaIn
	seen  []string           // las preguntas ya vistas, en la última búsqueda de puertas
	fail  error              // lo que falla después de pagar
	hold  func(phase string) // se llama en mitad de cada fase
	doors int
}

type loomFor struct {
	*loom
	m telar.Motor
}

func (l *loom) with(m telar.Motor) weaver { return loomFor{l, m} }

func (l *loom) took() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := l.calls
	l.calls = nil
	return out
}

func (l loomFor) phase(ctx context.Context, name string, cost *telar.Gasto) error {
	l.mu.Lock()
	l.calls = append(l.calls, name)
	hold, fail := l.hold, l.fail
	l.mu.Unlock()
	if hold != nil {
		hold(name)
	}
	r, err := l.m.IA(ctx, telar.Peticion{Fase: name})
	cost.Micros += r.Micros
	if err == nil {
		err = fail
	}
	return err
}

func (l loomFor) Puertas(ctx context.Context, in telar.PuertasIn) (out []telar.Puerta, cost telar.Gasto, err error) {
	if err := l.phase(ctx, "doors", &cost); err != nil {
		return nil, cost, err
	}
	l.seen = in.Vistas
	for _, s := range in.Semillas {
		l.doors++
		out = append(out, telar.Puerta{Pregunta: fmt.Sprintf("¿Pregunta de prueba %d?", l.doors), PreguntaGrande: "¿Pregunta grande de prueba?",
			Porque: "Porque sí, de prueba.", Campo: s.Campo, Semilla: s})
	}
	return out, cost, nil
}

// Camino da cinco pasos en fila: cada uno necesita la idea del anterior.
func (l loomFor) Camino(ctx context.Context, in telar.CaminoIn) (c telar.Camino, cost telar.Gasto, err error) {
	if err := l.phase(ctx, "path", &cost); err != nil {
		return c, cost, err
	}
	return testPath(in.Puerta), cost, nil
}

func testPath(d telar.Puerta) telar.Camino {
	c := telar.Camino{Madriguera: "Madriguera de prueba", PreguntaGrande: d.PreguntaGrande}
	for n := 1; n <= 5; n++ {
		p := telar.Paso{N: n, Pregunta: fmt.Sprintf("¿Paso de prueba %d?", n), DeQueVa: "De esto va el paso.", Campo: d.Campo, Necesita: []string{},
			Explica: []telar.Idea{{ID: fmt.Sprintf("idea-%d", n), Idea: fmt.Sprintf("Idea secreta %d.", n)}}, Articulos: []string{"Clock"}}
		if n == 1 {
			p.Pregunta = d.Pregunta
		} else {
			p.Necesita = []string{fmt.Sprintf("idea-%d", n-1)}
		}
		c.Pasos = append(c.Pasos, p)
	}
	return c
}

func (l loomFor) Lectura(ctx context.Context, in telar.LecturaIn) (out telar.Lectura, cost telar.Gasto, err error) {
	l.mu.Lock()
	l.last = in
	l.mu.Unlock()
	for _, phase := range []string{"guion", "escribe"} {
		if in.Guardado[phase] != nil {
			continue
		}
		if err := l.phase(ctx, fmt.Sprint(phase, " ", in.N), &cost); err != nil {
			return out, cost, err
		}
		if err := in.Guarda(phase, json.RawMessage(`{"borrador":"Borrador secreto"}`)); err != nil {
			return out, cost, err
		}
	}
	return testReading(in.N), cost, nil
}

func testReading(n int) telar.Lectura {
	l := telar.Lectura{Titulo: fmt.Sprintf("Lectura secreta %d", n), Entradilla: "Una frase para empezar.", Minutos: 5, Contrastada: true,
		Previa:    telar.Previa{Pregunta: "¿Cuántos dirías?", Opciones: []string{"Doce", "Sesenta", "Cien"}, Correcta: 1, PorQue: "Porque se reparte bien."},
		Objecion:  telar.Apartado{Titulo: "La pega", Parrafos: []telar.Parrafo{{Texto: "Hay quien lo ve de otra forma."}}},
		Palabras:  []telar.Palabra{{Palabra: "sexagesimal", Es: "que va de sesenta en sesenta"}},
		Repaso:    telar.Repaso{Pregunta: "¿Por qué era cómodo repartir en sesenta?", Respuesta: "Porque se divide sin restos."},
		Fuentes:   []telar.Fuente{{Titulo: "Clock", URL: "https://en.wikipedia.org/w/index.php?title=Clock&oldid=1"}, {Titulo: "Una página", URL: "https://ejemplo.com/", Contraste: true}},
		Hilos:     telar.Hilos{MasAdentro: telar.Hilo{Pregunta: "¿Y antes?"}, LaContraria: telar.Hilo{Pregunta: "¿Y si no?"}, Puente: telar.Hilo{Pregunta: "¿Y en la música?"}},
		Apartados: []telar.Apartado{{Titulo: "Un reloj en la pared", Parrafos: []telar.Parrafo{{Texto: "Miras el reloj y das por hecho lo que ves.", Apoyos: []telar.Apoyo{{F: 1, Cita: "a clock"}, {F: 1, Cita: "the wall"}}}}}},
	}
	l.EnTuVida.Texto = "Reparte algo en partes iguales."
	return l
}

type testApp struct {
	env  *app.Env
	svc  *service
	ops  *operations
	c    *apptest.Clock
	logs *apptest.Log
	loom *loom
	t    *testing.T
}

const oneAnswer = 100_000 // micros: diez céntimos

func newTestApp(t *testing.T) *testApp {
	t.Helper()
	return mount(t, func(s *service) func(context.Context, string) error { return s.ready }, nil)
}

func mount(t *testing.T, ready func(*service) func(context.Context, string) error, more func(*testApp)) *testApp {
	t.Helper()
	env, logs := apptest.NewEnv(t, Spec())
	e := &testApp{env: env, logs: logs, c: apptest.NewClock(time.Date(2026, 11, 9, 12, 0, 0, 0, hora.Madrid)), loom: &loom{}, t: t}
	e.svc = newService(env, &fakeMotor{micros: oneAnswer}, e.loom.with, e.c.Now)
	e.ops = newOps(env, e.svc, ready(e.svc))
	if more != nil {
		more(e)
	}
	e.ops.reg.Mount()
	env.Mux.HandleFunc("POST /interno/hoy", e.svc.internalToday)
	if err := addWeb(env, e.ops); err != nil {
		t.Fatal(err)
	}
	return e
}

func who(user string) app.Identity { return app.Identity{User: user} }

// work hace todo lo que se puede hacer ahora, y dice qué ha sido.
func (e *testApp) work() []string {
	e.t.Helper()
	for range 50 {
		did, err := e.svc.work(e.t.Context())
		if err != nil {
			e.t.Fatal(err)
		}
		if !did {
			return e.loom.took()
		}
	}
	e.t.Fatal("la cola no se acaba")
	return nil
}

func (e *testApp) tx(user string, do func(p person) error) {
	e.t.Helper()
	if err := e.svc.write(e.t.Context(), user, func(_ context.Context, p person) error { return do(p) }); err != nil {
		e.t.Fatal(err)
	}
}

func (e *testApp) today(user string) todayOut {
	e.t.Helper()
	t, err := e.ops.today.Do(e.t.Context(), who(user), struct{}{})
	if err != nil {
		e.t.Fatal(err)
	}
	return t
}

// begin empieza con el tope de serie y deja escrito lo que toque.
func (e *testApp) begin(user string) {
	e.t.Helper()
	if _, err := e.ops.start.Do(e.t.Context(), who(user), startIn{40_00}); err != nil {
		e.t.Fatal(err)
	}
	e.work()
}

// choose elige la puerta i de las que hay y da su madriguera, con todos sus pasos.
func (e *testApp) choose(user string, i int) burrowDTO {
	e.t.Helper()
	out, err := e.ops.doorChoose.Do(e.t.Context(), who(user), idIn{e.today(user).Doors.Items[i].ID})
	if err != nil {
		e.t.Fatal(err)
	}
	e.work()
	return e.burrow(user, out.Burrow.ID)
}

func (e *testApp) burrow(user, id string) burrowDTO {
	e.t.Helper()
	list, err := e.ops.burrowList.Do(e.t.Context(), who(user), listIn{})
	if err != nil {
		e.t.Fatal(err)
	}
	for _, b := range list.Items {
		if b.ID == id {
			return b
		}
	}
	e.t.Fatalf("no está la madriguera %s", id)
	return burrowDTO{}
}

// states son los estados de los pasos, seguidos.
func (b burrowDTO) states() string {
	var out []string
	for _, s := range b.Steps {
		out = append(out, s.State)
	}
	return strings.Join(out, " ")
}

func (e *testApp) open(user, id string) {
	e.t.Helper()
	if _, err := e.ops.stepOpen.Do(e.t.Context(), who(user), idIn{id}); err != nil {
		e.t.Fatal(err)
	}
}

func (e *testApp) finish(user, id, opinion string) {
	e.t.Helper()
	if _, err := e.ops.stepFinish.Do(e.t.Context(), who(user), finishIn{id, opinion}); err != nil {
		e.t.Fatal(err)
	}
}

func (e *testApp) scan(sql string, args ...any) (n int64) {
	e.t.Helper()
	if err := e.env.DB.QueryRow(e.t.Context(), sql, args...).Scan(&n); err != nil && err != pgx.ErrNoRows {
		e.t.Fatal(err)
	}
	return n
}
