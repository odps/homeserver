// updater mantiene el servidor al día: consulta la última Release de GitHub,
// comprueba que lleva la firma de quien aprueba los despliegues (platform/firma),
// la descarga, aprovisiona las apps nuevas (rol, schema y servicio runit), hace una
// copia de la base de datos, cambia de versión, reinicia y comprueba la pasarela,
// cada app y los demás servicios (restart.go). Si algo falla, vuelve a la versión
// anterior y la comprueba igual.
//
//	updater                         el servicio
//	updater volver [tag [motivo]]   vuelve a mano a una versión instalada (volver.go)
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
//	releases/<tag>/   bin/, apps.json, VERSION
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
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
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

func main() {
	if len(os.Args) > 1 {
		var err error
		switch os.Args[1] {
		case "volver":
			err = volverCmd(context.Background(), os.Args[2:], os.Stdout)
		case "comprobar":
			err = comprobarCmd(os.Args[2:], os.Stdout)
		default:
			fmt.Fprintln(os.Stderr, "uso: updater [volver [tag [motivo…]] | comprobar]")
			os.Exit(2)
		}
		if err != nil {
			fmt.Fprintf(os.Stderr, "updater %s: %v\n", os.Args[1], err)
			os.Exit(1)
		}
		return
	}
	log := logger()
	cfg, err := loadConfig()
	if err != nil {
		log.Error("configuración", "err", err)
		os.Exit(1)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	u := newUpdater(cfg, log)
	log.Info("arrancado", "version", version.Version, "repo", cfg.Repo, "actual", u.currentTag())
	u.avisaFirmas()

	// Al arrancar, deja la versión actual en marcha: apps aprovisionadas,
	// servicios creados y arrancados.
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
			return
		}
		u.maybeOffsite(ctx, time.Now())
		select {
		case <-ctx.Done():
			return
		case <-time.After(cfg.Interval):
		}
	}
}
