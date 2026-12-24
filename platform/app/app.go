// Package app arranca una app de la plataforma: base de datos con su schema,
// migraciones, HTTP con /health, tools MCP en /mcp y parada ordenada.
//
// Configuración por variables de entorno:
//
//	DATABASE_URL  conexión con el rol de la app (obligatoria)
//	ADDR          dirección HTTP, por ejemplo "127.0.0.1:8101" (por defecto
//	              127.0.0.1:8080): solo local, se accede por la pasarela
//	DATA_DIR      carpeta para los ficheros de la app (la crea el updater)
//	HS_PROXY_KEY_FILE  fichero con la clave de la pasarela (~/srv/env/proxy.key,
//	              lo pone el updater). Sin la variable la app no arranca (proxy.go)
//	HS_DEV        "1" solo para desarrollo: arranca sin HS_PROXY_KEY_FILE y cree
//	              X-Auth-User venga de quien venga
package app

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"
	_ "time/tzdata" // la hora de Madrid en todas las apps, aunque el sistema no tenga zonas

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"homeserver/platform/db"
	_ "homeserver/platform/netfix" // las apps también llaman a APIs externas
	"homeserver/platform/seal"
	"homeserver/platform/version"
)

// App describe una app. Name es también su schema de PostgreSQL.
type App struct {
	Name  string
	Title string
	// Migrations contiene los ficheros migrations/NNN_*.sql.
	Migrations embed.FS
	// Keys son las claves de los datos cifrados; nil, la app no cifra nada.
	Keys *Keys
	// Steps da las migraciones en Go que acompañan a los ficheros (db.Step). Recibe
	// la clave ya comprobada (nil sin Keys).
	Steps func(*seal.Box) map[int]db.Step
	// Setup registra las rutas HTTP y las tools MCP.
	Setup func(*Env) error
	// MaxConns son las conexiones a PostgreSQL que puede tener a la vez; 0, las
	// de casi todas (defaultMaxConns). Pedir más solo si de verdad tiene muchas
	// consultas simultáneas: la suma de todas no puede pasar de max_connections
	// (deploy/termux/bootstrap.sh).
	MaxConns int32
}

// Env es lo que recibe Setup.
type Env struct {
	DB  *pgxpool.Pool
	Mux *http.ServeMux
	MCP *mcp.Server
	Log *slog.Logger
	Box *seal.Box // la clave de la app, ya comprobada; nil sin App.Keys
}

// Run arranca la app y termina el proceso cuando se detiene.
func Run(a App) {
	log := slog.New(slog.NewTextHandler(os.Stderr, nil)).With("app", a.Name)
	if err := run(a, log); err != nil {
		log.Error("detenida por error", "err", err)
		os.Exit(1)
	}
}

func run(a App, log *slog.Logger) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		return errors.New("falta DATABASE_URL")
	}
	addr := os.Getenv("ADDR")
	if addr == "" {
		addr = "127.0.0.1:8080"
	}

	// Antes de tocar la base de datos: si falta la clave no se migra nada.
	key, mode, err := loadProxyKey(log)
	if err != nil {
		return err
	}
	proxyKey = key

	pool, err := connect(ctx, dsn, a.Name, a.MaxConns)
	if err != nil {
		return err
	}
	defer closePool(pool.Close, poolClose)
	var box *seal.Box
	if a.Keys != nil {
		if box, err = OpenKeys(ctx, pool, a.Name, *a.Keys, log); err != nil {
			return err
		}
	}
	var steps map[int]db.Step
	if a.Steps != nil {
		steps = a.Steps(box)
	}
	if err := db.MigrateSteps(ctx, pool, a.Name, a.Migrations, "migrations", steps); err != nil {
		return err
	}

	env := &Env{
		DB:  pool,
		Mux: http.NewServeMux(),
		MCP: mcp.NewServer(&mcp.Implementation{Name: a.Name, Title: a.Title, Version: version.Version}, nil),
		Log: log,
		Box: box,
	}
	if err := a.Setup(env); err != nil {
		return err
	}
	srv := newServer(addr, env.handler(a.Name, key, mode))
	errc := make(chan error, 1)
	go func() { errc <- srv.ListenAndServe() }()
	log.Info("escuchando", "addr", addr, "version", version.Version)

	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	return drain(srv, drainTime)
}

// handler añade a lo que registró Setup lo común a todas las apps: /health, /mcp,
// la clave de la pasarela y la red para los pánicos.
func (e *Env) handler(name, key string, mode proxyMode) http.Handler {
	e.MCP.AddReceivingMiddleware(recoverMCP(e.Log)) // tras Setup: por fuera de todo
	e.Mux.HandleFunc("GET /health", health(name, e.DB.Ping, time.Now, e.Log))
	e.Mux.Handle("/mcp", mcp.NewStreamableHTTPHandler(
		func(*http.Request) *mcp.Server { return e.MCP },
		&mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true},
	))
	return guard(key, mode, recoverPanics(e.Log, e.Mux))
}

const (
	// defaultMaxConns: son 15 procesos contra un solo PostgreSQL. Con dos, quien
	// tenga una abierta (una transacción, o las filas de una consulta a medio
	// leer) no puede pedir otra al pool: bastan dos peticiones así para que la
	// app se quede bloqueada. Dentro de una transacción se usa siempre el tx.
	defaultMaxConns = 2
	// maxConnIdleTime: cada conexión abierta es un proceso de PostgreSQL. Las
	// que no se usan se cierran (el pool lo mira una vez por minuto).
	maxConnIdleTime = 2 * time.Minute
	// maxConnLifetime renueva también las que siempre están ocupadas: el
	// proceso del servidor engorda con el uso.
	maxConnLifetime = 30 * time.Minute

	// Límites de cada consulta, en milisegundos. Las migraciones ponen los suyos
	// mientras duran (db.WithLock). Un trabajo que necesite más lo dice en
	// su transacción, con SET LOCAL statement_timeout.
	statementTimeout = "30000"
	lockTimeout      = "5000" // esperando a otra transacción
)

// Connect abre un pool pequeño con search_path apuntando al schema de la app.
func Connect(ctx context.Context, dsn, schema string) (*pgxpool.Pool, error) {
	return connect(ctx, dsn, schema, 0)
}

func connect(ctx context.Context, dsn, schema string, maxConns int32) (*pgxpool.Pool, error) {
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, fmt.Errorf("DATABASE_URL: %w", err)
	}
	cfg.MaxConns = defaultMaxConns
	if maxConns > 0 {
		cfg.MaxConns = maxConns
	}
	cfg.MinConns, cfg.MinIdleConns = 0, 0
	cfg.MaxConnIdleTime = maxConnIdleTime
	cfg.MaxConnLifetime = maxConnLifetime
	params := cfg.ConnConfig.RuntimeParams
	params["search_path"] = schema
	params["application_name"] = schema
	params["statement_timeout"] = statementTimeout
	params["lock_timeout"] = lockTimeout
	return pgxpool.NewWithConfig(ctx, cfg)
}

// healthEvery es cada cuánto pregunta /health a la base de verdad mientras
// responda. La pasarela lo pide cada minuto: preguntando cada vez, ninguna app
// llegaría a cerrar su conexión (maxConnIdleTime).
const healthEvery = 5 * time.Minute

// health responde sin identidad, así que no dice por qué falla la base (el
// error de pgx lleva el usuario, la base y la dirección): eso va al log, una vez
// por caída, porque la pasarela pregunta cada poco.
//
// La primera vez pregunta siempre, y mientras la base no responda, también: así
// la comprobación del updater tras desplegar es de verdad y la recuperación se
// ve enseguida.
func health(name string, ping func(context.Context) error, now func() time.Time, log *slog.Logger) http.HandlerFunc {
	var mu sync.Mutex
	var okAt time.Time // última vez que respondió; cero, nunca o desde que falla
	var down bool
	check := func(r *http.Request) bool {
		mu.Lock()
		recent := !okAt.IsZero() && now().Sub(okAt) < healthEvery
		mu.Unlock()
		if recent {
			return true
		}
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		err := ping(ctx) // fuera del candado: con la base colgada tarda
		mu.Lock()
		defer mu.Unlock()
		if err == nil {
			if down {
				log.Info("la base de datos vuelve a responder")
			}
			okAt, down = now(), false
			return true
		}
		// Si es el cliente el que se ha ido, no dice nada de la base.
		if r.Context().Err() == nil {
			if !down {
				log.Error("la base de datos no responde", "err", err)
			}
			okAt, down = time.Time{}, true
		}
		return false
	}
	return func(w http.ResponseWriter, r *http.Request) {
		status, dbState := http.StatusOK, "ok"
		if !check(r) {
			status, dbState = http.StatusServiceUnavailable, "no responde"
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		json.NewEncoder(w).Encode(map[string]string{"app": name, "version": version.Version, "db": dbState})
	}
}
