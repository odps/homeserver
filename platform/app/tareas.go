package app

import (
	"context"
	"log/slog"
	"sync"
	"time"
)

// Nap es cuánto dormir hasta lo siguiente que toca en una tarea de fondo: como
// mucho 15 minutos, por si el móvil se suspende o cambia de hora mientras tanto
// (si al despertar no toca nada, la tarea no debe leer la base de datos: así el
// pool puede cerrar la conexión), y al menos uno, por si algo ha fallado.
func Nap(d time.Duration) time.Duration { return min(max(d, time.Minute), 15*time.Minute) }

const (
	// Tras un pánico, una tarea se vuelve a arrancar a los taskRetry, y cada vez más
	// tarde si se repite, hasta taskRetryMax.
	taskRetry    = 10 * time.Second
	taskRetryMax = 15 * time.Minute
	// taskSettled es cuánto tiene que aguantar después para darla por buena.
	taskSettled = time.Minute
)

// tasks son las tareas de fondo de una app.
type tasks struct {
	log                      *slog.Logger
	retry, retryMax, settled time.Duration

	ctx    context.Context // se cancela al parar (stop)
	cancel context.CancelFunc
	wg     sync.WaitGroup

	mu sync.Mutex
	// failing son las tareas que han entrado en pánico, y hasta cuándo se dan por
	// malas si no vuelven a hacerlo.
	failing map[string]time.Time
}

// El contexto de las tareas no sale de la señal de parar: la app las cancela ella
// misma, al final (Serve).
func newTasks(log *slog.Logger) *tasks {
	ctx, cancel := context.WithCancel(context.Background())
	return &tasks{log: log, retry: taskRetry, retryMax: taskRetryMax, settled: taskSettled,
		ctx: ctx, cancel: cancel, failing: map[string]time.Time{}}
}

// start ejecuta run en otra goroutine, salvo que la app ya esté parando.
func (t *tasks) start(run func()) {
	t.mu.Lock() // ninguna empieza después de que stop se ponga a esperarlas
	defer t.mu.Unlock()
	if t.ctx.Err() == nil {
		t.wg.Go(run)
	}
}

// once ejecuta fn y dice si ha acabado sin pánico.
func (t *tasks) once(name string, fn func(context.Context)) (ok bool) {
	defer func() {
		if v := recover(); v != nil {
			logPanic(t.log, "pánico en una tarea", v, "tarea", name)
		}
	}()
	fn(t.ctx)
	return true
}

// keep ejecuta fn hasta que vuelva por su pie: si entra en pánico, otra vez.
func (t *tasks) keep(name string, fn func(context.Context)) {
	wait := t.retry
	for {
		start := time.Now()
		if t.once(name, fn) {
			t.mu.Lock()
			delete(t.failing, name)
			t.mu.Unlock()
			return
		}
		if time.Since(start) > t.retryMax {
			wait = t.retry // iba bien: no es el fallo de antes, que se repite
		}
		t.mu.Lock()
		t.failing[name] = time.Now().Add(wait + t.settled)
		t.mu.Unlock()
		t.log.Warn("la tarea se arranca otra vez dentro de un rato", "tarea", name, "espera", wait)
		select {
		case <-t.ctx.Done():
			return
		case <-time.After(wait):
		}
		wait = min(wait*2, t.retryMax)
	}
}

// ok dice si ninguna tarea está fallando.
func (t *tasks) ok() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, until := range t.failing {
		if time.Now().Before(until) {
			return false
		}
	}
	return true
}

// stop cancela las tareas y les deja hasta limit para que acaben de recoger. Las
// que no acaben las corta la salida del proceso.
func (t *tasks) stop(limit time.Duration) {
	t.mu.Lock()
	t.cancel()
	t.mu.Unlock()
	done := make(chan struct{})
	go func() {
		defer close(done)
		t.wg.Wait()
	}()
	select {
	case <-done:
	case <-time.After(limit):
	}
}

// Go arranca un bucle de fondo que dura lo que la app: se llama desde Setup, y
// sustituye a «go s.run(context.Background())».
//
// El contexto se cancela al parar, pero al final: después de acabar las peticiones
// a medias y de cerrar las conexiones a la base, para no cortar lo que se esté
// guardando (Serve). fn tiene que volver cuando se cancele.
//
// Si fn entra en pánico, se registra y se arranca otra vez al cabo de un rato, cada
// vez más largo si se repite; mientras, /health dice que la app no está bien. Lo
// que fn tuviera en memoria se queda como estaba: un candado se suelta con defer. Si
// fn vuelve sin más, no se arranca otra vez.
func (e *Env) Go(name string, fn func(context.Context)) {
	e.tasks.start(func() { e.tasks.keep(name, fn) })
}

// Once ejecuta en segundo plano un trabajo suelto, como lo que empieza en una
// petición y sigue después de responderla. Es como Go, pero si entra en pánico solo
// se registra: no se repite.
func (e *Env) Once(name string, fn func(context.Context)) {
	e.tasks.start(func() { e.tasks.once(name, fn) })
}
