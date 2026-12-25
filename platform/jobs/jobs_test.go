package jobs

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"homeserver/platform/hora"
)

// rig es un reloj, un registro y lo que se ha hecho.
type rig struct {
	mu   sync.Mutex
	at   time.Time
	log  bytes.Buffer
	done []string
}

func newRig(at string) *rig {
	t, err := time.ParseInLocation("2006-01-02 15:04", at, hora.Madrid)
	if err != nil {
		panic(err)
	}
	return &rig{at: t}
}

func (r *rig) now() time.Time { r.mu.Lock(); defer r.mu.Unlock(); return r.at }

func (r *rig) logger() *slog.Logger { return slog.New(slog.NewTextHandler(&r.log, nil)) }

// job apunta cuándo se hace; fail, si no es nil, es su error.
func (r *rig) job(name string, fail *error) *Job {
	return &Job{Name: name, Do: func(context.Context) error {
		r.done = append(r.done, name+" "+r.now().In(hora.Madrid).Format("02 15:04"))
		if fail != nil {
			return *fail
		}
		return nil
	}}
}

// until pasa el tiempo de paso en paso hasta esa hora.
func (r *rig) until(l *Loop, at string, step time.Duration) {
	for end := newRig(at).at; r.at.Before(end); r.at = r.at.Add(step) {
		l.Pass(context.Background())
	}
}

func (r *rig) want(t *testing.T, want ...string) {
	t.Helper()
	if !slices.Equal(r.done, want) {
		t.Errorf("hecho %v, quiero %v", r.done, want)
	}
	r.done = nil
}

func TestDaily(t *testing.T) {
	r := newRig("2026-11-03 07:30")
	purge, notices := r.job("borrar", nil), r.job("avisos", nil)
	notices.From = 9 * time.Hour
	l := New(r.logger(), r.now, purge, notices)
	if got := l.Next(); !got.Equal(r.at) {
		t.Errorf("al arrancar: %v", got)
	}
	r.until(l, "2026-11-05 12:00", 10*time.Minute)
	r.want(t, "borrar 03 07:30", "avisos 03 09:00", "borrar 04 00:00", "avisos 04 09:00", "borrar 05 00:00", "avisos 05 09:00")

	// Arrancar por la tarde no espera al día siguiente.
	r = newRig("2026-11-03 18:00")
	notices = r.job("avisos", nil)
	notices.From = 9 * time.Hour
	l = New(r.logger(), r.now, notices)
	r.until(l, "2026-11-03 23:59", 10*time.Minute)
	r.want(t, "avisos 03 18:00")
	if got := l.Next(); !got.Equal(newRig("2026-11-04 09:00").at) {
		t.Errorf("lo siguiente: %v", got)
	}
}

// Los días que cambia la hora, las nueve son las nueve.
func TestClockChange(t *testing.T) {
	for _, day := range []string{"2026-03-28", "2026-10-24"} {
		r := newRig(day + " 12:00")
		j := r.job("avisos", nil)
		j.From = 9 * time.Hour
		l := New(r.logger(), r.now, j)
		l.Pass(t.Context())
		if got := l.Next().In(hora.Madrid); got.Format("15:04") != "09:00" || got.Day() != r.at.Day()+1 {
			t.Errorf("después del %s: %v", day, got)
		}
	}
	if got := Hour(time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC), 9*time.Hour+30*time.Minute); got.Format(time.RFC3339) != "2026-07-01T09:30:00+02:00" {
		t.Errorf("Hour: %v", got)
	}
}

func TestEveryAndDelay(t *testing.T) {
	r := newRig("2026-11-03 22:30")
	prices, first := r.job("precios", nil), r.job("primera", nil)
	prices.Every, prices.From = 3*time.Hour, 6*time.Hour
	first.Every, first.Delay = 12*time.Hour, 10*time.Minute
	l := New(r.logger(), r.now, prices, first)
	r.until(l, "2026-11-04 12:30", 5*time.Minute)
	r.want(t, "precios 03 22:30", "primera 03 22:40", "precios 04 06:00", "precios 04 09:00", "primera 04 10:40", "precios 04 12:00")
}

// Lo que falla no consta como hecho: se repite, y nunca antes de su hora.
func TestRetry(t *testing.T) {
	r := newRig("2026-11-03 23:45")
	fail := errors.New("sin conexión")
	bad, good := r.job("mal", &fail), r.job("bien", nil)
	bad.From = 9 * time.Hour
	l := New(r.logger(), r.now, bad, good)
	r.until(l, "2026-11-04 09:15", 5*time.Minute)
	r.want(t, "mal 03 23:45", "bien 03 23:45", "mal 03 23:55", "bien 04 00:00", "mal 04 09:00", "mal 04 09:10")
	fail = nil
	r.until(l, "2026-11-04 23:59", 5*time.Minute)
	r.want(t, "mal 04 09:20")
	if s := r.log.String(); strings.Count(s, "tarea=mal") != 4 || strings.Contains(s, "tarea=bien") || !strings.Contains(s, "sin conexión") {
		t.Errorf("registro: %s", s)
	}
}

// Si se le acaba el tiempo no está hecho, aunque no devuelva el error.
// Un error de la base de datos lleva dentro el valor que no le ha gustado.
func TestErrorWithoutData(t *testing.T) {
	r := newRig("2026-11-03 10:00")
	New(r.logger(), r.now, &Job{Name: "avisos", Do: func(context.Context) error {
		return errors.Join(fmt.Errorf("avisos: %w", &pgconn.PgError{Code: "22P02", Message: `invalid input: "Farmacia"`}))
	}}).Pass(t.Context())
	if out := r.log.String(); !strings.Contains(out, "avisos: SQLSTATE 22P02") || strings.Contains(out, "Farmacia") {
		t.Errorf("registro: %s", out)
	}
}

func TestTimeout(t *testing.T) {
	r := newRig("2026-11-03 10:00")
	j := &Job{Name: "lenta", Timeout: time.Millisecond, Retry: time.Minute, Do: func(ctx context.Context) error { <-ctx.Done(); return nil }}
	l := New(r.logger(), r.now, j)
	l.Pass(t.Context())
	if got := l.Next(); !got.Equal(r.at.Add(time.Minute)) || !strings.Contains(r.log.String(), "deadline") {
		t.Errorf("lo siguiente: %v; registro: %s", got, r.log.String())
	}
}

// Al parar la app, lo que se queda a medias sigue pendiente, y no es un fallo.
func TestStop(t *testing.T) {
	r := newRig("2026-11-03 10:00")
	ctx, cancel := context.WithCancel(t.Context())
	j := &Job{Name: "cortada", Do: func(ctx context.Context) error { cancel(); return ctx.Err() }}
	after := r.job("otra", nil)
	l := New(r.logger(), r.now, j, after)
	l.Run(ctx) // vuelve
	r.want(t)
	if got := l.Next(); !got.Equal(r.at) || r.log.Len() != 0 {
		t.Errorf("lo siguiente: %v; registro: %s", got, r.log.String())
	}
}

// Un trabajo que siempre entra en pánico no deja sin hacer los demás, y se repite.
func TestPanic(t *testing.T) {
	r := newRig("2026-11-03 10:00")
	bad, good := r.job("mal", nil), r.job("bien", nil)
	do, broken := bad.Do, true
	bad.Do = func(ctx context.Context) error {
		do(ctx)
		if broken {
			panic("roto")
		}
		return nil
	}
	l := New(r.logger(), r.now, bad, good)
	pass := func() (p any) {
		defer func() { p = recover() }()
		l.Pass(t.Context())
		return nil
	}
	for range 2 { // la segunda, como al arrancar otra vez el bucle (env.Go)
		if pass() == nil {
			t.Fatal("se ha tragado el pánico")
		}
		r.at = r.at.Add(time.Minute)
	}
	broken = false
	pass()
	r.want(t, "mal 03 10:00", "bien 03 10:01", "mal 03 10:01", "mal 03 10:02")
	if got := l.Next(); !got.Equal(newRig("2026-11-04 00:00").at) {
		t.Errorf("lo siguiente: %v", got)
	}
}

func TestSoon(t *testing.T) {
	r := newRig("2026-11-03 10:00")
	j := r.job("avisos", nil)
	j.From = 9 * time.Hour
	l := New(r.logger(), r.now, j)
	l.Pass(t.Context())
	next := func(want string) {
		t.Helper()
		if got := l.Next(); !got.Equal(newRig(want).at) {
			t.Errorf("lo siguiente: %v, quiero %s", got, want)
		}
	}
	j.Soon(48 * time.Hour) // solo adelanta
	next("2026-11-04 09:00")
	j.Soon(10 * time.Minute)
	j.Soon(20 * time.Minute)
	next("2026-11-03 10:10")
	r.until(l, "2026-11-03 23:55", 5*time.Minute)
	r.want(t, "avisos 03 10:00", "avisos 03 10:10")
	j.Soon(10 * time.Minute) // sería de madrugada
	next("2026-11-04 09:00")
	j.At(time.Time{})
	next("2026-11-04 09:00")

	// Sin bucle no hace nada.
	new(Job).Soon(0)
	(*Job)(nil).Soon(0)
	(*Job)(nil).At(r.at)
}

// Lo que se pide mientras se está haciendo no se pierde; y pedir que se repita ya no
// lo convierte en un bucle sin fin.
func TestSoonWhileRunning(t *testing.T) {
	r := newRig("2026-11-03 10:00")
	var j *Job
	n := 0
	j = &Job{Name: "recordatorios", Do: func(context.Context) error {
		if n++; n == 1 {
			j.At(r.at.Add(3 * time.Hour))
			j.At(r.at.Add(2 * time.Hour))
		} else {
			j.Soon(0)
		}
		return nil
	}}
	l := New(r.logger(), r.now, j)
	l.Pass(t.Context())
	if got := l.Next().Sub(r.at); got != 2*time.Hour {
		t.Errorf("lo siguiente, en %v", got)
	}
	r.at = r.at.Add(2 * time.Hour)
	l.Pass(t.Context())
	if got := l.Next().Sub(r.at); got != minGap || n != 2 {
		t.Errorf("lo siguiente, en %v tras %d veces", got, n)
	}
	// Lo pedido no se arrastra a la vez siguiente.
	r.at = r.at.Add(minGap)
	j.Do = func(context.Context) error { return nil }
	l.Pass(t.Context())
	if got := l.Next(); !got.Equal(newRig("2026-11-04 00:00").at) {
		t.Errorf("lo siguiente: %v", got)
	}
}

// Si el reloj estaba adelantado y se corrige, no se queda sin hacer hasta esa fecha.
func TestClockGoesBack(t *testing.T) {
	r := newRig("2027-06-01 10:00")
	j := r.job("diaria", nil)
	l := New(r.logger(), r.now, j)
	l.Pass(t.Context())
	r.at = newRig("2026-11-03 10:00").at
	r.until(l, "2026-11-04 00:30", 10*time.Minute)
	r.want(t, "diaria 01 10:00", "diaria 03 10:00", "diaria 04 00:00")
	// Unos minutos, como los que corrige la red, no cuentan.
	r.at = r.at.Add(-time.Hour)
	l.Pass(t.Context())
	r.want(t)

	// Tampoco si se corrige antes de la primera vez, que esperaba a su hora.
	r = newRig("2027-06-01 03:00")
	j = r.job("avisos", nil)
	j.From = 9 * time.Hour
	l = New(r.logger(), r.now, j)
	r.at = newRig("2026-11-03 07:00").at
	r.until(l, "2026-11-04 10:00", 10*time.Minute)
	r.want(t, "avisos 03 09:00", "avisos 04 09:00")
}

// El bucle de verdad: duerme hasta lo siguiente y Soon lo despierta.
func TestRun(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var runs atomic.Int32
		j := &Job{Name: "x", Every: 6 * time.Hour, Do: func(context.Context) error { runs.Add(1); return nil }}
		l := New(slog.New(slog.DiscardHandler), time.Now, j)
		ctx, cancel := context.WithCancel(t.Context())
		ended := make(chan struct{})
		go func() { l.Run(ctx); close(ended) }()
		check := func(want int32) {
			t.Helper()
			synctest.Wait()
			if got := runs.Load(); got != want {
				t.Errorf("%d veces, quiero %d", got, want)
			}
		}
		check(1)
		time.Sleep(6*time.Hour - time.Minute)
		check(1)
		time.Sleep(time.Minute)
		check(2)
		j.Soon(30 * time.Second)
		time.Sleep(30 * time.Second)
		check(3)
		cancel()
		<-ended
	})
}
