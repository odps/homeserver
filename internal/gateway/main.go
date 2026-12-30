// Package gateway es la única puerta pública del servidor. Pide usuario, contraseña y, a
// quien lo tiene, código de verificación; sirve el inicio, Mi cuenta y Administración, y
// reparte por ruta: /<app>/… va al puerto de esa app según apps.json. Tailscale Funnel (u otro
// proxy) le envía todo el tráfico.
//
//	gateway                         sirve (configuración abajo)
//	gateway passwd                  fija la contraseña de /login (la pide sin eco)
//	gateway totp                    pone el código de verificación de Administración y genera
//	                                códigos de recuperación
//	gateway cuenta lista            las cuentas: quién abre Administración y quién tiene código
//	gateway cuenta vincular <u>     esa cuenta, y ninguna otra, abre Administración
//	gateway cuenta desvincular      ninguna: queda /login
//	gateway cuenta clave <u>        le pone una contraseña temporal y quita sus llaves de acceso
//	gateway cuenta sin-codigo <u>   le quita el código de verificación y sus llaves de acceso
//	gateway cuenta reparar          rehace el fichero de cuentas si está roto
//	gateway token new <n> [apps] [días] [usuario]  token para el agente o un cliente MCP
//	                                (apps separadas por comas o *; días 0 = sin caducidad;
//	                                con usuario, actúa en nombre de esa cuenta de app)
//	gateway token list              lista los tokens
//	gateway token revoke <n>        revoca un token
//
// Configuración por variables de entorno (las dos primeras, en env/gateway.env):
//
//	GATEWAY_PASSWORD_HASH  hash argon2id de la contraseña
//	GATEWAY_TOTP_SECRET    secreto del código de verificación, en base32
//	GATEWAY_ADDR           dirección de escucha (por defecto 127.0.0.1:8100)
//	APPS_FILE              apps.json de la versión activa (por defecto ~/srv/current/apps.json)
//	SRV_DIR                directorio base (por defecto ~/srv)
//	SVDIR                  servicios runit (por defecto $PREFIX/var/service)
package gateway

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"golang.org/x/term"

	"homeserver/platform/identidad"
	_ "homeserver/platform/netfix" // DNS en Android: los avisos salen a api.telegram.org
	"homeserver/platform/proxykey"
	"homeserver/platform/statefile"
	"homeserver/platform/version"
)

// Main es el programa, para cmd/hs: args va sin su nombre. Devuelve el código de salida.
func Main(args []string) int {
	home, _ := os.UserHomeDir()
	srv := env("SRV_DIR", filepath.Join(home, "srv"))
	state := filepath.Join(srv, "state")
	envFile := filepath.Join(srv, "env", "gateway.env")
	tokens := &tokenStore{path: filepath.Join(state, "gateway-tokens.json")}
	recovery := &recoveryStore{path: filepath.Join(state, "gateway-recovery.json")}

	audit := &auditLog{path: filepath.Join(state, "audit.jsonl"), log: slog.New(slog.DiscardHandler)}
	con := &consolaCuentas{
		users: &userStore{path: filepath.Join(state, "gateway-users.json")}, cuentas: newCuentaStore(state, filepath.Dir(envFile), ""),
		recovery: recovery, tokens: tokens, audit: audit, out: os.Stderr,
	}
	var err error
	switch {
	case len(args) == 0:
		err = serve(srv, tokens, recovery)
	case args[0] == "passwd":
		err = passwd(envFile, audit)
	case args[0] == "totp":
		err = con.totp()
	case args[0] == "cuenta":
		con.out = os.Stdout
		err = con.cuenta(args[1:])
	case len(args) >= 3 && len(args) <= 6 && args[0] == "token" && args[1] == "new":
		err = newToken(tokens, audit, args[2:])
	case len(args) == 2 && args[0] == "token" && args[1] == "list":
		err = listTokens(tokens)
	case len(args) == 3 && args[0] == "token" && args[1] == "revoke":
		if err = tokens.revoke(args[2]); err == nil {
			audit.add("token_revocado", "", map[string]string{"token": args[2], "origen": "consola"})
		}
	default:
		err = errors.New("uso: gateway [passwd | totp | cuenta … | token new <nombre> [apps] [días] [usuario] | token list | token revoke <nombre>]")
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		return 1
	}
	return 0
}

func serve(srv string, tokens *tokenStore, recovery *recoveryStore) error {
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	hash := os.Getenv("GATEWAY_PASSWORD_HASH")
	if hash == "" {
		// Espera antes de salir para que runit no la reinicie cada segundo.
		log.Error("falta GATEWAY_PASSWORD_HASH: ejecuta «gateway passwd»")
		time.Sleep(time.Minute)
		return errors.New("sin contraseña configurada")
	}
	cat, err := loadApps(env("APPS_FILE", filepath.Join(srv, "current", "apps.json")))
	if err != nil {
		return err
	}
	g, err := monta(srv, hash, os.Getenv(claveTOTP), cat, tokens, recovery, log)
	if err != nil {
		return err
	}
	g.svDir = env("SVDIR", filepath.Join(env("PREFIX", "/data/data/com.termux/files/usr"), "var", "service"))
	addr := env("GATEWAY_ADDR", "127.0.0.1:8100")
	log.Info("escuchando", "addr", addr, "version", version.Version, "apps", len(cat.apps))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	// Con la primera señal se para en orden; una segunda la mata ya.
	context.AfterFunc(ctx, stop)
	return g.atender(ctx, addr, esperaParada, cadaRonda)
}

// monta abre el estado que hay en srv y prepara la pasarela, sin atender todavía.
func monta(srv, hash, secreto string, cat catalogo, tokens *tokenStore, recovery *recoveryStore, log *slog.Logger) (*gateway, error) {
	state := filepath.Join(srv, "state")
	cuentas := newCuentaStore(state, filepath.Join(srv, "env"), secreto)
	if cuentas.panel.actual().id == "" {
		log.Warn("sin código de verificación: Administración está cerrada hasta ejecutar «gateway totp»")
	}
	firma, err := identidad.NuevoFirmante()
	if err != nil {
		return nil, err
	}
	sessions, appSessions, rotas := openSessions(state, hash, log)
	// Ya no se usa: las sesiones viven en el servidor.
	os.Remove(filepath.Join(state, "gateway.key"))
	statefile.Clean(time.Now(), state, filepath.Join(srv, "env"), filepath.Join(srv, "data", assistantApp))
	g := &gateway{
		passwordHash: hash,
		cuentas:      cuentas,
		pasos:        newPasos(),
		codigos:      newLimiteCodigos(),
		confirma:     newBackoff(),
		firma:        firma,
		recovery:     recovery,
		sessions:     sessions,
		appSessions:  appSessions,
		users:        &userStore{path: filepath.Join(state, "gateway-users.json")},
		panelLogins:  newLoginLimits(20, 30),
		appLogins:    newLoginLimits(20, 100),
		passChanges:  newBackoff(),
		masCodigos:   newLimiter(maxCodigosNuevos, loginWindow),
		apiLimite:    newLimiter(maxAPI, ventanaAPI),
		tokens:       tokens,
		apps:         cat.apps,
		retiradas:    cat.retiradas,
		unidades:     cat.unidades,
		audit:        &auditLog{path: filepath.Join(state, "audit.jsonl"), log: log},
		log:          log,
		srvDir:       srv,
		alerts:       newAlerter(srv),
		aperturas:    newAperturas(filepath.Join(state, "aperturas.json")),
		appKey:       newAppKey(filepath.Join(srv, "env", proxykey.File), log),
	}
	g.appSessions.alCerrar = g.alCerrarSesion
	for _, f := range rotas {
		g.audit.add("sesiones_rotas", "", map[string]string{"fichero": f})
	}
	return g, nil
}

func newToken(tokens *tokenStore, audit *auditLog, args []string) error {
	name, apps, days, user := args[0], []string{"*"}, "90", ""
	if len(args) > 1 {
		apps = strings.Split(args[1], ",")
	}
	if len(args) > 2 {
		days = args[2]
	}
	ttl, err := tokenTTL(days)
	if err != nil {
		return err
	}
	if len(args) > 3 {
		user = args[3]
	}
	tok, err := tokens.create(name, user, apps, ttl)
	if err != nil {
		return err
	}
	audit.add("token_creado", "", map[string]string{"token": name, "apps": strings.Join(apps, ","), "dias": days, "origen": "consola"})
	fmt.Printf("Token %q creado para %s. Guárdalo ahora, no se vuelve a mostrar:\n%s\n", name, strings.Join(apps, ","), tok)
	return nil
}

// passwd pide la contraseña dos veces sin eco y guarda su hash en gateway.env.
func passwd(envFile string, audit *auditLog) error {
	fd := int(os.Stdin.Fd())
	if !term.IsTerminal(fd) {
		return errors.New("passwd necesita una terminal (ssh -t)")
	}
	read := func(prompt string) (string, error) {
		fmt.Fprint(os.Stderr, prompt)
		b, err := term.ReadPassword(fd)
		fmt.Fprintln(os.Stderr)
		return string(b), err
	}
	p1, err := read("Contraseña nueva: ")
	if err != nil {
		return err
	}
	if len([]rune(p1)) < 12 {
		return errors.New("usa al menos 12 caracteres")
	}
	p2, err := read("Repítela: ")
	if err != nil {
		return err
	}
	if p1 != p2 {
		return errors.New("no coinciden")
	}
	if err := setEnv(envFile, "GATEWAY_PASSWORD_HASH", hashPassword(p1)); err != nil {
		return err
	}
	audit.add("panel_contraseña", "", map[string]string{"origen": "consola"})
	fmt.Fprintln(os.Stderr, "Guardada. Reinicia la pasarela (cierra las sesiones del panel): sv restart gateway")
	return nil
}

func listTokens(tokens *tokenStore) error {
	m, err := tokens.list()
	if err != nil {
		return err
	}
	names := make([]string, 0, len(m))
	for n := range m {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		e := m[n]
		exp := "sin caducidad"
		if e.Expires != nil {
			exp = "caduca " + e.Expires.Format("2006-01-02")
		}
		fmt.Printf("%-20s %-15s creado %s, %s\n", n, strings.Join(e.Apps, ","), e.Created.Format("2006-01-02"), exp)
	}
	return nil
}

func env(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}
