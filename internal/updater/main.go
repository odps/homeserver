// Package updater mantiene el servidor al día: consulta la última Release de GitHub,
// comprueba que lleva la firma de quien aprueba los despliegues (platform/firma),
// la descarga, aprovisiona las apps nuevas (rol, schema y servicio runit), hace una
// copia de la base de datos, cambia de versión, reinicia lo que ha cambiado
// (seleccion.go) y comprueba la pasarela, cada app y los demás servicios (restart.go).
// Si algo falla, vuelve a la versión anterior y la comprueba igual.
//
//	updater                         el servicio
//	updater volver [tag [motivo]]   vuelve a mano a una versión instalada (volver.go)
//	updater separar [motivo]        pone la versión activa con una app por proceso, y
//	updater agrupar                 vuelve a juntar las que comparten (grupos.go)
//	updater comprobar               mira si este updater funciona aquí (comprobar.go)
//
// Configuración por variables de entorno:
//
//	REPO                owner/nombre del repositorio en GitHub (obligatoria)
//	ADMIN_DATABASE_URL  conexión de superusuario para aprovisionar (obligatoria)
//	SRV_DIR             directorio base (por defecto ~/srv)
//	SVDIR               directorio de servicios runit (por defecto $PREFIX/var/service)
//	INTERVAL            intervalo entre consultas (por defecto 2m)
//	GATEWAY_ADDR        dirección de la pasarela (por defecto 127.0.0.1:8100)
//	GITHUB_TOKEN        opcional, para repositorios privados o más cuota
//
// Estructura de SRV_DIR:
//
//	releases/<tag>/   bin/ (hs, y un enlace a él por cada app y servicio), apps.json,
//	                  VERSION, builds.json (platform/builds)
//	current           enlace a la release activa
//	env/<app>.env     DATABASE_URL de cada app (permisos 600)
//	env/proxy.key     clave entre la pasarela y las apps (600, platform/proxykey)
//	data/<app>/       ficheros de cada app (DATA_DIR)
//	releases/<tag>/verificada.json  cómo se comprobó al instalarla
//	backups/          pg_dump antes de cada cambio de versión, cifrado si hay clave
//	backups/copias/   copias completas cifradas para sacar del móvil (offsite.go)
//	state/bad         tags que no se instalan; estado.go dice hasta cuándo
//	state/updater.json  lo que recuerda el updater (estado.go)
//	state/updater-vivo.json  cuándo dio la última vuelta, para la pasarela (comprobar.go)
//	state/deploys.jsonl  historial de despliegues que lee el panel (y .1, el anterior)
package updater

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"sync"
	"syscall"
	"time"

	_ "homeserver/platform/netfix"
	"homeserver/platform/version"
)

type config struct {
	Repo     string
	AdminDSN string
	Token    string
	SrvDir   string
	SvDir    string
	Prefix   string
	Interval time.Duration
	// GatewayAddr es donde escucha la pasarela en este servidor.
	GatewayAddr string
}

func loadConfig() (config, error) {
	home, _ := os.UserHomeDir()
	prefix := env("PREFIX", "/data/data/com.termux/files/usr")
	c := config{
		Repo:     os.Getenv("REPO"),
		AdminDSN: os.Getenv("ADMIN_DATABASE_URL"),
		Token:    os.Getenv("GITHUB_TOKEN"),
		SrvDir:   env("SRV_DIR", filepath.Join(home, "srv")),
		SvDir:    env("SVDIR", filepath.Join(prefix, "var", "service")),
		Prefix:   prefix,

		GatewayAddr: env("GATEWAY_ADDR", "127.0.0.1:8100"),
	}
	var err error
	if c.Interval, err = time.ParseDuration(env("INTERVAL", "2m")); err != nil {
		return c, err
	}
	if c.Repo == "" || c.AdminDSN == "" {
		return c, errors.New("faltan REPO o ADMIN_DATABASE_URL")
	}
	return c, nil
}

func env(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func logger() *slog.Logger { return slog.New(slog.NewTextHandler(os.Stderr, nil)) }

// Main es el programa, para cmd/hs: args va sin su nombre. Devuelve el código de salida.
func Main(args []string) int {
	if len(args) > 0 {
		var err error
		switch args[0] {
		case "volver":
			err = volverCmd(context.Background(), args[1:], os.Stdout)
		case "separar", "agrupar":
			err = grupoCmd(context.Background(), args[0], args[1:], os.Stdout)
		case "comprobar":
			var exe string
			if exe, err = os.Executable(); err == nil {
				err = comprobarCmd(args[1:], exe, os.Stdout)
			}
		default:
			fmt.Fprintln(os.Stderr, "uso: updater [volver [tag [motivo…]] | separar [motivo…] | agrupar | comprobar]")
			return 2
		}
		if err != nil {
			fmt.Fprintf(os.Stderr, "updater %s: %v\n", args[0], err)
			return 1
		}
		return 0
	}
	log := logger()
	cfg, err := loadConfig()
	if err != nil {
		log.Error("configuración", "err", err)
		return 1
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	u := newUpdater(cfg, log)
	log.Info("arrancado", "version", version.Version, "repo", cfg.Repo, "actual", u.currentTag())
	u.avisaFirmas()

	// Al arrancar, deja la versión actual en marcha: servicios creados y arrancados,
	// y apps aprovisionadas.
	if err := u.reconcile(ctx); err != nil {
		log.Error("reconciliar la versión actual", "err", err)
	}

	for {
		restart, err := u.tick(ctx)
		if err != nil {
			log.Error("actualización", "err", err)
		}
		if ctx.Err() == nil {
			u.avisaVivo(time.Now(), err)
		}
		if restart {
			log.Info("la versión activa trae otro updater; salgo para que runit lo arranque")
			return 0
		}
		u.maybeOffsite(ctx, time.Now())
		select {
		case <-ctx.Done():
			return 0
		case <-time.After(cfg.Interval):
		}
	}
}

// patron compila una expresión regular la primera vez que se usa: hs lleva el updater en
// todos los procesos, y entre todas ocupan más de 500 KB.
func patron(expr string) func() *regexp.Regexp {
	return sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(expr) })
}
