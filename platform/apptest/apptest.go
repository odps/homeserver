// Package apptest es lo que comparten los tests de las apps: el reloj, buscar texto en
// claro en una tabla, llamar a la web y a las tools como una persona y las
// comprobaciones que valen para todas. Solo se importa desde ficheros _test.go.
package apptest

import (
	"bytes"
	"context"
	"encoding/hex"
	"log/slog"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"homeserver/platform/fmtes"
)

// Clock es un reloj que se mueve a mano. Su Now es el now de la app.
type Clock struct {
	mu sync.Mutex
	t  time.Time
}

// NewClock da un reloj parado en t.
func NewClock(t time.Time) *Clock { return &Clock{t: t} }

// Now es la hora que marca.
func (c *Clock) Now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }

// Set lo pone en t.
func (c *Clock) Set(t time.Time) { c.mu.Lock(); defer c.mu.Unlock(); c.t = t }

// Add lo adelanta d.
func (c *Clock) Add(d time.Duration) { c.mu.Lock(); defer c.mu.Unlock(); c.t = c.t.Add(d) }

// Day es un día escrito en el test: «2026-11-09».
func Day(s string) time.Time {
	d, err := fmtes.ParseDay(s)
	if err != nil {
		panic(err)
	}
	return d
}

// Log guarda lo que registra la app, para buscar en ello:
//
//	logs := &apptest.Log{}
//	svc.log = logs.Logger()
type Log struct {
	mu sync.Mutex
	b  bytes.Buffer
}

// Logger escribe en l sin la hora: a las 15:50:45.671, un test que busca «45,67 €» lo encontraría.
func (l *Log) Logger() *slog.Logger {
	return slog.New(slog.NewTextHandler(l, &slog.HandlerOptions{ReplaceAttr: func(groups []string, a slog.Attr) slog.Attr {
		if len(groups) == 0 && a.Key == slog.TimeKey {
			return slog.Attr{}
		}
		return a
	}}))
}

func (l *Log) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *Log) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// NoPlain falla si alguno de los textos está sin cifrar en la tabla, con mayúsculas o
// sin ellas: en una columna de texto o dentro de un bytea, que PostgreSQL enseña en
// hexadecimal. Un texto de menos de cuatro bytes solo se busca en las de texto: en
// hexadecimal saldría por azar en lo cifrado. También falla si la tabla está vacía,
// porque entonces no se comprueba nada.
func NoPlain(t testing.TB, pool *pgxpool.Pool, table string, texts ...string) {
	t.Helper()
	var dump string
	if err := pool.QueryRow(context.Background(), "SELECT coalesce(string_agg(x::text, E'\\n'), '') FROM "+pgx.Identifier{table}.Sanitize()+" x").Scan(&dump); err != nil {
		t.Errorf("%s: %v", table, err)
		return
	}
	if dump == "" {
		t.Errorf("%s está vacía: la prueba no comprueba nada", table)
		return
	}
	dump = strings.ToLower(dump)
	inBytes := strings.Join(bytea.FindAllString(dump, -1), "\n")
	inText := bytea.ReplaceAllString(dump, " ")
	for _, s := range texts {
		low := strings.ToLower(s)
		found := strings.Contains(inText, low)
		if strings.Trim(s, "0123456789") == "" {
			// Un número, solo entero: sus cifras pueden salir dentro de una huella.
			found = regexp.MustCompile(`(^|[^0-9])` + s + `([^0-9]|$)`).MatchString(inText)
		}
		for _, form := range []string{s, low} {
			found = found || len(form) >= 4 && strings.Contains(inBytes, hex.EncodeToString([]byte(form)))
		}
		if found {
			t.Errorf("%s guarda «%s» en claro", table, s)
		}
	}
}

// bytea es como sale en el texto de una fila.
var bytea = regexp.MustCompile(`\\x[0-9a-f]*`)

// NoticesFail hace que la app no pueda guardar ningún aviso hasta que se llama a fix.
func NoticesFail(t testing.TB, pool *pgxpool.Pool) (fix func()) {
	t.Helper()
	run := func(sql string) {
		t.Helper()
		if _, err := pool.Exec(context.Background(), sql); err != nil {
			t.Fatal(err)
		}
	}
	run(`ALTER TABLE notices ADD CONSTRAINT falla CHECK (false) NOT VALID`)
	return func() { t.Helper(); run(`ALTER TABLE notices DROP CONSTRAINT falla`) }
}
