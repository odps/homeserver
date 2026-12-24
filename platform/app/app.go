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
	"sync/atomic"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"homeserver/platform/db"
	_ "homeserver/platform/netfix" // las apps también llaman a APIs externas
	"homeserver/platform/version"
)

// App describe una app. Name es también su schema de PostgreSQL.
type App struct {
	Name  string
	Title string
	// Migrations contiene los ficheros migrations/NNN_*.sql.
	Migrations embed.FS
	// Steps son migraciones en Go que acompañan a los ficheros (db.Step).
	Steps map[int]db.Step
	// Setup registra las rutas HTTP y las tools MCP.
	Setup func(*Env) error
}

// Env es lo que recibe Setup.
type Env struct {
	DB  *pgxpool.Pool
	Mux *http.ServeMux
	MCP *mcp.Server
	Log *slog.Logger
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

	pool, err := Connect(ctx, dsn, a.Name)
	if err != nil {
		return err
	}
	defer pool.Close()
	if err := db.MigrateSteps(ctx, pool, a.Name, a.Migrations, "migrations", a.Steps); err != nil {
		return err
	}

	env := &Env{
		DB:  pool,
		Mux: http.NewServeMux(),
		MCP: mcp.NewServer(&mcp.Implementation{Name: a.Name, Title: a.Title, Version: version.Version}, nil),
		Log: log,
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
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return srv.Shutdown(shutdownCtx)
}

// handler añade a lo que registró Setup lo común a todas las apps: /health, /mcp,
// la clave de la pasarela y la red para los pánicos.
func (e *Env) handler(name, key string, mode proxyMode) http.Handler {
	e.MCP.AddReceivingMiddleware(recoverMCP(e.Log)) // tras Setup: por fuera de todo
	e.Mux.HandleFunc("GET /health", health(name, e.DB, e.Log))
	e.Mux.Handle("/mcp", mcp.NewStreamableHTTPHandler(
		func(*http.Request) *mcp.Server { return e.MCP },
		&mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true},
	))
	return guard(key, mode, recoverPanics(e.Log, e.Mux))
}

// Connect abre un pool pequeño con search_path apuntando al schema de la app.
func Connect(ctx context.Context, dsn, schema string) (*pgxpool.Pool, error) {
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, fmt.Errorf("DATABASE_URL: %w", err)
	}
	cfg.MaxConns = 4
	cfg.ConnConfig.RuntimeParams["search_path"] = schema
	cfg.ConnConfig.RuntimeParams["application_name"] = schema
	return pgxpool.NewWithConfig(ctx, cfg)
}

// health responde sin identidad, así que no dice por qué falla la base (el
// error de pgx lleva el usuario, la base y la dirección): eso va al log, una vez
// por caída, porque la pasarela pregunta cada poco.
func health(name string, pool *pgxpool.Pool, log *slog.Logger) http.HandlerFunc {
	var down atomic.Bool
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		status, dbState := http.StatusOK, "ok"
		if err := pool.Ping(ctx); err != nil {
			status, dbState = http.StatusServiceUnavailable, "no responde"
			// Si es el cliente el que se ha ido, no dice nada de la base.
			if r.Context().Err() == nil && !down.Swap(true) {
				log.Error("la base de datos no responde", "err", err)
			}
		} else if down.Swap(false) {
			log.Info("la base de datos vuelve a responder")
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		json.NewEncoder(w).Encode(map[string]string{"app": name, "version": version.Version, "db": dbState})
	}
}
