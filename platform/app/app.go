// Package app arranca una app de la plataforma: base de datos con su schema,
// migraciones, HTTP con /health, tools MCP en /mcp y parada ordenada.
//
// Cada app es un paquete importable, apps/<app>, que exporta «func Spec() app.App», y
// todas van en un mismo binario, cmd/hs. Cómo se hace una: docs/CONVENTIONS.md.
//
// Configuración, por variables de entorno (o lo que se le dé a Serve):
//
//	DATABASE_URL  conexión con el rol de la app (obligatoria)
//	ADDR          dirección HTTP, por ejemplo "127.0.0.1:8101" (por defecto
//	              127.0.0.1:8080): solo local, se accede por la pasarela
//	DATA_DIR      carpeta para los ficheros de la app (la crea el updater; por
//	              defecto, data)
//	HS_PROXY_KEY_FILE  fichero con la clave de la pasarela (~/srv/env/proxy.key,
//	              lo pone el updater). Sin la variable la app no arranca (proxy.go)
//	HS_GATEWAY_URL  dirección de la pasarela, a la que se pide la clave con la que
//	              firma las identidades (por defecto http://127.0.0.1:8100)
//	HS_DEV        "1" solo para desarrollo: arranca sin HS_PROXY_KEY_FILE y cree
//	              X-Auth-User venga de quien venga
package app

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"
	_ "time/tzdata" // las horas de cada sitio, aunque el sistema no tenga zonas

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"homeserver/platform/db"
	_ "homeserver/platform/netfix" // las apps también llaman a APIs externas
	"homeserver/platform/seal"
	"homeserver/platform/version"
)

// App describe una app: es lo que devuelve su Spec. Describirla no hace nada, ni lee
// la configuración: eso es de Setup. Name es también su schema de PostgreSQL.
type App struct {
	Name  string
	Title string
	// Migrations contiene los ficheros migrations/NNN_*.sql.
	Migrations embed.FS
	// Keys son las claves de los datos cifrados, en DATA_DIR; nil, la app no cifra
	// nada.
	Keys *Keys
	// Steps da las migraciones en Go que acompañan a los ficheros (db.Step). Recibe
	// la clave ya comprobada (nil sin Keys).
	Steps func(*seal.Box) map[int]db.Step
	// Setup registra las rutas HTTP y las tools MCP.
	Setup func(*Env) error
	// API da el OpenAPI de sus operaciones (platform/ops), sin abrir nada; nil, no tiene.
	// Es para «hs openapi»: en marcha no se llama.
	API func() ([]byte, error)
	// Exports son las tablas de las que cada persona se puede llevar lo suyo (exportar.go); nil,
	// la app no tiene nada de nadie.
	Exports []Export
	// MaxConns son las conexiones a PostgreSQL que puede tener a la vez; 0, las
	// de casi todas (defaultMaxConns). Pedir más solo si de verdad tiene muchas
	// consultas simultáneas: la suma de todas no puede pasar de max_connections
	// (deploy/termux/bootstrap.sh).
	MaxConns int32
}

// Lookup da el valor de una variable de configuración, vacío si no está puesta. Es
// os.Getenv en una app que va sola; en una unidad, cada app tiene la suya (RunUnit).
type Lookup func(key string) string

// Env es lo que recibe Setup: todo lo que la app tiene de fuera. En un proceso puede
// haber varias apps, así que nada de esto se guarda en variables del paquete.
type Env struct {
	Name, Title string // los de App
	// ErrorPage enseña que algo ha fallado cuando una página entra en pánico. La pone
	// platform/httpx; sin ella, la respuesta es una línea de texto.
	ErrorPage http.HandlerFunc

	DB      *pgxpool.Pool
	Mux     *http.ServeMux
	MCP     *mcp.Server
	Log     *slog.Logger
	Box     *seal.Box // la clave de la app, ya comprobada; nil sin App.Keys
	DataDir string    // la carpeta de la app; nunca vacía

	// ExportsTo dice a quién se le dan los Exports, si no es a cualquiera que tenga la app. Es
	// para lo que no lleva escrito de quién es: las notas de Talia.
	ExportsTo func(user string) bool

	conf     Lookup
	proxyKey string // la clave de la pasarela, para SignTo
	tasks    *tasks
	parando  <-chan struct{}
}

// Parando se cierra en cuanto la app empieza a parar, antes que nada. Es para las
// respuestas que no acaban solas (un stream de eventos): Serve espera a las peticiones
// abiertas, y una así agotaría el plazo. Lo de fondo usa el contexto de su tarea, que se
// cancela al final. En un test que monta la app sin Serve es nil: no se cierra nunca.
func (e *Env) Parando() <-chan struct{} { return e.parando }

// Config da el valor de una variable de configuración, o def si no está puesta o
// está vacía. Las apps no usan os.Getenv: es del proceso, y puede haber varias.
func (e *Env) Config(key, def string) string {
	if v := e.conf(key); v != "" {
		return v
	}
	return def
}

// Run arranca la app con el entorno del proceso y lo termina cuando se detiene.
func Run(a App) {
	log := processLog().With("app", a.Name)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := Serve(ctx, a, os.Getenv, log); err != nil {
		log.Error("detenida por error", "err", err)
		os.Exit(1)
	}
}

// processLog es el registro del proceso, a la salida, que recoge runit. Cada app escribe
// en él con su «app=». Lo poco que no pasa por env.Log (una biblioteca, platform/db) sale
// por el mismo sitio.
func processLog() *slog.Logger {
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	slog.SetDefault(log)
	return log
}

// Serve ejecuta la app con la configuración que se le da hasta que se cancela ctx, y
// entonces la para ordenadamente. No toca nada del proceso (señales, variables de
// entorno, salida), así que puede haber varias a la vez, cada una con su DATA_DIR,
// su DATABASE_URL y su ADDR.
//
// Lo primero es quedarse con el puerto: una segunda copia de la app no lo consigue, y
// termina sin conectar con la base, migrar ni arrancar tareas. Mientras la app se monta,
// quien llama espera. No evita que se solapen dos copias al parar: el puerto se suelta
// al empezar (1), y la app sigue hasta acabar.
//
// Al parar, en este orden y en menos de lo que espera runit:
//  1. deja de aceptar peticiones y acaba las que tiene a medias. Las tareas de fondo
//     siguen, para que acaben también lo suyo;
//  2. cierra las conexiones a la base cuando dejan de usarse: lo que se esté
//     guardando, se guarda, y nadie empieza nada nuevo;
//  3. cancela las tareas y les deja lo que quede de ese plazo para recoger.
func Serve(ctx context.Context, a App, conf Lookup, log *slog.Logger) error {
	dsn := conf("DATABASE_URL")
	if dsn == "" {
		return errors.New("falta DATABASE_URL")
	}
	addr := conf("ADDR")
	if addr == "" {
		addr = "127.0.0.1:8080"
	}
	dir := conf("DATA_DIR")
	if dir == "" {
		dir = "data"
	}

	// Antes de tocar la base de datos: si falta la clave no se migra nada.
	key, mode, err := loadProxyKey(conf, log)
	if err != nil {
		return err
	}

	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	defer ln.Close() // si no llega a servir; después ya lo ha cerrado el servidor

	pool, err := connect(ctx, dsn, a.Name, a.MaxConns)
	if err != nil {
		return err
	}
	tasks := newTasks(log)
	defer func() {
		start := time.Now()
		closePool(pool.Close, poolClose)
		tasks.stop(poolClose - time.Since(start))
	}()
	var box *seal.Box
	if a.Keys != nil {
		keys := *a.Keys
		if keys.Dir == "" {
			keys.Dir = dir
		}
		if box, err = OpenKeys(ctx, pool, a.Name, keys, log); err != nil {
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
		Name:  a.Name,
		Title: a.Title,

		DB:  pool,
		Mux: http.NewServeMux(),
		MCP: mcp.NewServer(&mcp.Implementation{Name: a.Name, Title: a.Title, Version: version.Version}, nil),
		Log: log,
		Box: box,

		DataDir:  dir,
		conf:     conf,
		proxyKey: key,
		tasks:    tasks,
		parando:  ctx.Done(),
	}
	if err := a.Setup(env); err != nil {
		return err
	}
	if a.Exports != nil {
		env.Mux.HandleFunc("POST "+ExportPath, env.export(a))
	}
	srv := newServer(env.handler(newDoor(a.Name, key, mode, env.Config(envGateway, defaultGateway), log)), log)
	errc := make(chan error, 1)
	go func() { errc <- srv.Serve(ln) }()
	log.Info("escuchando", "addr", ln.Addr().String(), "version", version.Version)

	select {
	case err := <-errc:
		srv.Close() // las peticiones a medias: el proceso puede seguir, con otras apps
		return err
	case <-ctx.Done():
	}
	return drain(srv, drainTime)
}

// handler añade a lo que registró Setup lo común a todas las apps: /health, /mcp,
// la puerta (proxy.go) y la red para los pánicos.
func (e *Env) handler(d *door) http.Handler {
	e.MCP.AddReceivingMiddleware(recoverMCP(e.Log)) // tras Setup: por fuera de todo
	e.Mux.HandleFunc("GET /health", health(d.app, e.DB.Ping, e.tasks.ok, &d.usage, time.Now, e.Log))
	e.Mux.Handle("/mcp", mcp.NewStreamableHTTPHandler(
		func(*http.Request) *mcp.Server { return e.MCP },
		&mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true},
	))
	return d.guard(recoverPanics(e.Log, e.Mux, e.ErrorPage))
}

const (
	// defaultMaxConns: son 15 apps contra un solo PostgreSQL. Con dos, quien
	// tenga una abierta (una transacción, o las filas de una consulta a medio
	// leer) no puede pedir otra al pool: bastan dos peticiones así para que la
	// app se quede bloqueada. Dentro de una transacción se usa siempre el tx.
	defaultMaxConns = 2
	// maxConnIdleTime: cada conexión abierta es un proceso de PostgreSQL. Las
	// que no se usan se cierran: el pool lo mira cada connCheckPeriod.
	maxConnIdleTime = 30 * time.Second
	connCheckPeriod = 30 * time.Second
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
	cfg.MaxConnIdleTime, cfg.HealthCheckPeriod = maxConnIdleTime, connCheckPeriod
	cfg.MaxConnLifetime = maxConnLifetime
	params := cfg.ConnConfig.RuntimeParams
	params["search_path"] = schema
	params["application_name"] = schema
	params["statement_timeout"] = statementTimeout
	params["lock_timeout"] = lockTimeout
	return pgxpool.NewWithConfig(ctx, cfg)
}

// healthEvery es cada cuánto pregunta /health a la base de verdad mientras
// responda. La pasarela lo pide cada minuto: preguntando cada vez, todas las apps
// tendrían su conexión abierta la mitad del tiempo (maxConnIdleTime).
const healthEvery = 5 * time.Minute

// healthEarly es cuánto se adelanta la segunda pregunta de una app: entre 0 y 4 min, según
// su nombre. Las de una unidad arrancan a la vez, y sin esto abrirían también a la vez su
// conexión cada healthEvery.
func healthEarly(name string) time.Duration {
	h := fnv.New32a()
	h.Write([]byte(name))
	return time.Duration(h.Sum32()%5) * time.Minute
}

// health responde sin identidad, así que no dice por qué falla la base (el
// error de pgx lleva el usuario, la base y la dirección): eso va al log, una vez
// por caída, porque la pasarela pregunta cada poco.
//
// La primera vez pregunta siempre, y mientras la base no responda, también: así
// la comprobación del updater tras desplegar es de verdad y la recuperación se
// ve enseguida.
//
// Si una tarea de fondo no hace más que entrar en pánico, tampoco está bien: antes de
// que las tareas se arrancaran solas otra vez (Env.Go) se caía el proceso entero, y es
// lo que hace que el updater deshaga una versión mala. Va en db porque es lo que
// enseñan el updater y el panel; qué tarea es, está en el log.
//
// A la pasarela, y a nadie más, le dice también cómo llegan las identidades (used).
func health(name string, ping func(context.Context) error, tasksOK func() bool, used *usage, now func() time.Time, log *slog.Logger) http.HandlerFunc {
	var mu sync.Mutex
	var askAt time.Time // cuándo se pregunta otra vez; cero, ya: nunca ha respondido, o falla
	var down bool
	check := func(r *http.Request) bool {
		mu.Lock()
		recent := now().Before(askAt)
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
			wait := healthEvery
			if askAt.IsZero() {
				wait -= healthEarly(name)
			}
			askAt, down = now().Add(wait), false
			return true
		}
		// Si es el cliente el que se ha ido, no dice nada de la base.
		if r.Context().Err() == nil {
			if !down {
				log.Error("la base de datos no responde", "err", err)
			}
			askAt, down = time.Time{}, true
		}
		return false
	}
	return func(w http.ResponseWriter, r *http.Request) {
		status, dbState := http.StatusOK, "ok"
		if !check(r) {
			status, dbState = http.StatusServiceUnavailable, "no responde"
		} else if !tasksOK() {
			status, dbState = http.StatusServiceUnavailable, "ok, pero falla una tarea de fondo"
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		out := map[string]any{"app": name, "version": version.Version, "db": dbState}
		if v, _ := verdictOf(r); v.gateway {
			out["identidad"] = used.report()
		}
		json.NewEncoder(w).Encode(out)
	}
}
