package app

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func TestPoolConfig(t *testing.T) {
	ctx := context.Background()
	// Crear el pool no conecta: no hace falta base de datos.
	const dsn = "postgres://rol_x@127.0.0.1:1/base_x?sslmode=disable"
	for _, c := range []struct{ pide, quiere int32 }{{0, 2}, {4, 4}} {
		pool, err := connect(ctx, dsn, "x", c.pide)
		if err != nil {
			t.Fatal(err)
		}
		cfg := pool.Config()
		pool.Close()
		if cfg.MaxConns != c.quiere || cfg.MinConns != 0 || cfg.MinIdleConns != 0 || cfg.MaxConnIdleTime != 30*time.Second || cfg.HealthCheckPeriod != 30*time.Second || cfg.MaxConnLifetime != 30*time.Minute {
			t.Errorf("con %d: máximo %d, mínimo %d/%d, ociosa %v, vida %v", c.pide, cfg.MaxConns, cfg.MinConns, cfg.MinIdleConns, cfg.MaxConnIdleTime, cfg.MaxConnLifetime)
		}
	}
}

// Los límites los tiene que aplicar el servidor, no solo estar en la configuración.
func TestPoolLimits(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("sin TEST_DATABASE_URL")
	}
	ctx := context.Background()
	pool, err := Connect(ctx, dsn, "app_de_prueba")
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	for name, want := range map[string]string{
		"statement_timeout": "30s", "lock_timeout": "5s", "application_name": "app_de_prueba", "search_path": "app_de_prueba",
	} {
		var got string
		if err := pool.QueryRow(ctx, "SELECT current_setting($1)", name).Scan(&got); err != nil || got != want {
			t.Errorf("%s = %q (%v), quiero %q", name, got, err, want)
		}
	}
}

// Mientras la base responde, /health no la molesta en cada petición: si lo
// hiciera, ninguna app cerraría su conexión. Cuando deja de responder, se
// pregunta siempre.
func TestHealthAsksSeldom(t *testing.T) {
	var clock time.Time
	var pings int
	var broken error
	var buf logBuffer
	clock = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	h := health("x", func(context.Context) error { pings++; return broken }, always, nil, func() time.Time { return clock },
		slog.New(slog.NewTextHandler(&buf, nil)))
	get := func(want int) {
		t.Helper()
		rec := httptest.NewRecorder()
		h(rec, httptest.NewRequest("GET", "/health", nil))
		if rec.Code != want {
			t.Fatalf("estado %d, quiero %d", rec.Code, want)
		}
	}
	asked := func(want int) {
		t.Helper()
		if pings != want {
			t.Fatalf("%d preguntas a la base, quiero %d", pings, want)
		}
	}

	// Recién arrancada con la base caída: el updater tiene que verlo ya, y ver
	// que vuelve en el siguiente intento.
	broken = errors.New("no hay nadie")
	get(http.StatusServiceUnavailable)
	get(http.StatusServiceUnavailable)
	asked(2)
	broken = nil
	get(http.StatusOK)
	asked(3)

	// La pasarela pregunta cada minuto: una conexión ociosa tiene que poder
	// llegar a cerrarse entre dos preguntas.
	for range 4 {
		clock = clock.Add(time.Minute)
		get(http.StatusOK)
	}
	asked(3)

	// Una caída se ve en unos minutos, y desde ahí se pregunta siempre.
	broken = errors.New("se ha ido")
	clock = clock.Add(time.Minute)
	get(http.StatusServiceUnavailable)
	get(http.StatusServiceUnavailable)
	asked(5)
	broken = nil
	get(http.StatusOK)
	get(http.StatusOK)
	asked(6)
	if n := strings.Count(buf.String(), "no responde"); n != 2 {
		t.Fatalf("dos caídas y %d avisos en el log: %s", n, buf.String())
	}
}

// Las apps de una unidad arrancan a la vez, y la pasarela les pregunta a todas cada minuto.
// Si todas miraran la base en el mismo, abrirían a la vez una conexión cada una. Ninguna
// tarda más de healthEvery en volver a mirar.
func TestHealthSpreads(t *testing.T) {
	names := []string{"agenda", "asistente", "cartera", "casa", "coche", "compra", "entreno", "gastos", "habitos", "hola", "leer", "libros", "noticias", "papeles", "series"}
	clock := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	asked := map[string]time.Time{} // la última vez que miró cada una
	handlers := map[string]http.HandlerFunc{}
	for _, n := range names {
		handlers[n] = health(n, func(context.Context) error { asked[n] = clock; return nil }, always, nil, func() time.Time { return clock }, slog.New(slog.DiscardHandler))
	}
	for minute := range 30 {
		now := 0
		for _, n := range names {
			handlers[n](httptest.NewRecorder(), httptest.NewRequest("GET", "/health", nil))
			if asked[n].Equal(clock) {
				now++
			}
			if d := clock.Sub(asked[n]); d >= healthEvery {
				t.Errorf("minuto %d: %s lleva %v sin mirar la base", minute, n, d)
			}
		}
		if minute > 0 && now > 5 {
			t.Errorf("minuto %d: miran la base %d a la vez", minute, now)
		}
		clock = clock.Add(time.Minute)
	}
}

// Si es el cliente el que se va a media pregunta, no se da la base por caída.
func TestHealthClientGone(t *testing.T) {
	var buf logBuffer
	h := health("x", func(ctx context.Context) error { return ctx.Err() }, always, nil, time.Now, slog.New(slog.NewTextHandler(&buf, nil)))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	h(httptest.NewRecorder(), httptest.NewRequestWithContext(ctx, "GET", "/health", nil))
	if buf.String() != "" {
		t.Fatalf("lo registra: %s", buf.String())
	}
	rec := httptest.NewRecorder()
	h(rec, httptest.NewRequest("GET", "/health", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("estado %d", rec.Code)
	}
}

func always() bool { return true }
