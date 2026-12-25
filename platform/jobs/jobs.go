// Package jobs hace lo que una app tiene que hacer cada cierto tiempo o una vez al
// día: qué toca y cuándo, qué pasa si falla y cómo se prueba sin esperar.
//
//	s.notices = &jobs.Job{Name: "avisos", Do: s.sendNotices, From: 9 * time.Hour}
//	s.loop = jobs.New(env.Log, time.Now, s.notices, &jobs.Job{Name: "borrar lo antiguo", Do: s.purge})
//	env.Go("tareas", s.loop.Run)
//
// Un trabajo no consta como hecho hasta que acaba bien: si falla, si se corta o si
// entra en pánico, se repite. Por eso Do tiene que poder repetirse, y lo que no deba
// salir dos veces (un aviso) lo apunta ella en la base de datos. Aquí no se guarda
// nada: al arrancar la app toca todo.
package jobs

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"sync"
	"time"

	"homeserver/platform/app"
	"homeserver/platform/hora"
)

const (
	defaultRetry   = 10 * time.Minute
	defaultTimeout = 5 * time.Minute
	// maxNap es lo que se duerme como mucho, por si mientras tanto el móvil se
	// suspende o cambia de hora. Al despertar sin nada que hacer no se lee la base de
	// datos: así el pool puede cerrar la conexión.
	maxNap = 15 * time.Minute
	// minGap es lo que pasa como poco entre dos veces seguidas del mismo trabajo.
	minGap = 10 * time.Second
	// jumpBack es cuánto tiene que retroceder el reloj para dar por no hecho lo que se
	// hizo «en el futuro».
	jumpBack = time.Hour
)

// Job es un trabajo que se repite. Se usa en un solo Loop.
type Job struct {
	Name string // para el registro
	// Do hace el trabajo. Su error se registra, sin los valores que app.Cause sabe
	// quitar: que no lleve otros datos de nadie ni direcciones (netguard.Reason).
	Do func(context.Context) error
	// Every es cada cuánto. 0: una vez al día.
	Every time.Duration
	// From es desde qué hora del día, en Madrid: los avisos, no de madrugada. Vale para
	// todo: también para los reintentos, Soon y At.
	From time.Duration
	// Delay es lo que se espera la primera vez, al arrancar la app.
	Delay time.Duration
	// Retry es cuándo se repite si falla. 0: a los 10 minutos.
	Retry time.Duration
	// Timeout es lo que puede tardar. 0: 5 minutos.
	Timeout time.Duration

	loop    *Loop
	next    time.Time // cuándo toca
	last    time.Time // cuándo empezó la última vez, acabara como acabara
	running bool
	asked   time.Time // lo que se ha pedido con Soon o At mientras se hacía
}

// Loop hace unos trabajos, de uno en uno.
type Loop struct {
	log   *slog.Logger
	now   func() time.Time
	start time.Time
	jobs  []*Job
	wake  chan struct{}
	pass  sync.Mutex // una pasada a la vez
	mu    sync.Mutex // lo de cada Job
}

// New prepara el bucle, que empieza con Run. now es time.Now, o el reloj del test.
func New(log *slog.Logger, now func() time.Time, list ...*Job) *Loop {
	l := &Loop{log: log, now: now, jobs: list, wake: make(chan struct{}, 1)}
	l.start = l.clock()
	for _, j := range list {
		j.loop, j.next = l, j.allowed(l.start.Add(j.Delay))
	}
	return l
}

// clock da la hora sin la parte monótona, que en el móvil se para mientras está
// suspendido.
func (l *Loop) clock() time.Time { return l.now().Round(0) }

// Run hace lo que toca cuando toca, hasta que se cancele: es para env.Go, que si un
// trabajo entra en pánico vuelve a arrancar el bucle. Ese trabajo sigue pendiente, pero
// se pone detrás de los demás.
func (l *Loop) Run(ctx context.Context) {
	for {
		l.Pass(ctx)
		t := time.NewTimer(min(max(l.Next().Sub(l.clock()), time.Second), maxNap))
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-t.C:
		case <-l.wake:
			t.Stop()
		}
	}
}

// Next es cuándo toca lo siguiente.
func (l *Loop) Next() time.Time {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.clock()
	var next time.Time
	for _, j := range l.jobs {
		if at := j.due(now); next.IsZero() || at.Before(next) {
			next = at
		}
	}
	if next.IsZero() {
		return now.Add(maxNap)
	}
	return next
}

// Pass hace una vez lo que toque ahora. La usa Run; en un test, es el paso del tiempo:
// se adelanta el reloj y se llama.
func (l *Loop) Pass(ctx context.Context) {
	l.pass.Lock()
	defer l.pass.Unlock()
	l.mu.Lock()
	now := l.clock()
	var list []*Job
	for _, j := range l.jobs {
		if !j.due(now).After(now) {
			list = append(list, j)
		}
	}
	// Primero lo que hace más que no se intenta: uno que siempre entre en pánico no
	// deja sin hacer los demás.
	slices.SortStableFunc(list, func(a, b *Job) int { return a.last.Compare(b.last) })
	l.mu.Unlock()
	for _, j := range list {
		if ctx.Err() != nil {
			return
		}
		l.do(ctx, j)
	}
}

func (l *Loop) do(ctx context.Context, j *Job) {
	l.mu.Lock()
	start := l.clock()
	j.last, j.running, j.asked = start, true, time.Time{}
	l.mu.Unlock()
	defer func() { // también si entra en pánico
		l.mu.Lock()
		j.running = false
		l.mu.Unlock()
	}()

	jctx, cancel := context.WithTimeout(ctx, or(j.Timeout, defaultTimeout))
	defer cancel()
	err := j.Do(jctx)
	if ctx.Err() != nil {
		return // se para la app: sigue pendiente
	}
	// Si se le ha acabado el tiempo, no está hecho aunque diga que sí.
	if err = errors.Join(err, jctx.Err()); err != nil {
		l.log.Warn("tarea: no ha salido bien, se repetirá", "tarea", j.Name, "err", app.Cause(err))
	}

	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.clock()
	switch {
	case err != nil:
		j.next = now.Add(or(j.Retry, defaultRetry))
	case j.Every > 0:
		j.next = start.Add(j.Every)
	default:
		j.next = Hour(start.In(hora.Madrid).AddDate(0, 0, 1), j.From)
	}
	if !j.asked.IsZero() && j.asked.Before(j.next) {
		j.next = j.asked
	}
	if gap := now.Add(minGap); j.next.Before(gap) {
		j.next = gap
	}
	j.next = j.allowed(j.next)
}

func or(d, def time.Duration) time.Duration {
	if d > 0 {
		return d
	}
	return def
}

// Soon adelanta el trabajo a dentro de d como mucho: porque ha cambiado algo de lo que
// depende. Si se está haciendo ahora mismo, se repite después, que puede haber leído
// ya lo de antes. Se puede llamar desde cualquier sitio, también desde Do.
func (j *Job) Soon(d time.Duration) {
	if j != nil && j.loop != nil {
		j.At(j.loop.clock().Add(d))
	}
}

// At es Soon con la hora: Do la usa para decir cuándo toca lo siguiente (el próximo
// recordatorio), si es antes que lo normal.
func (j *Job) At(t time.Time) {
	if j == nil || j.loop == nil || t.IsZero() {
		return // un test que no arranca las tareas
	}
	l := j.loop
	t = t.Round(0)
	l.mu.Lock()
	defer l.mu.Unlock()
	if j.running {
		if j.asked.IsZero() || t.Before(j.asked) {
			j.asked = t
		}
		return
	}
	if t = j.allowed(t); !t.Before(j.next) {
		return
	}
	j.next = t
	select {
	case l.wake <- struct{}{}:
	default:
	}
}

// due es cuándo toca. Con l.mu.
func (j *Job) due(now time.Time) time.Time {
	set := j.last
	if set.IsZero() {
		set = j.loop.start
	}
	if now.Before(set.Add(-jumpBack)) {
		return j.allowed(now) // next se calculó con el reloj adelantado
	}
	return j.next
}

// allowed retrasa t, si es más temprano que From, hasta From.
func (j *Job) allowed(t time.Time) time.Time {
	if from := Hour(t.In(hora.Madrid), j.From); t.Before(from) {
		return from
	}
	return t
}

// Hour es una hora del día de day, en Madrid: Hour(day, 9*time.Hour) son las nueve
// también el día que cambia la hora. De day solo cuenta la fecha.
func Hour(day time.Time, h time.Duration) time.Time {
	y, m, d := day.Date()
	return time.Date(y, m, d, 0, 0, int(h/time.Second), 0, hora.Madrid)
}
