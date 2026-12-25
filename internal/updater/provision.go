package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5"

	"homeserver/platform/proxykey"
)

// validName limita los nombres de app a identificadores seguros para usarlos
// como schema, rol, servicio y fichero.
var validName = regexp.MustCompile(`^[a-z][a-z0-9_]{0,30}$`)

// ensureApps aprovisiona las apps que aún no lo están y deja su servicio runit
// escrito. Es idempotente. Devuelve las apps cuyo script de arranque cambió,
// que hay que reiniciar para que lo apliquen.
func (u *updater) ensureApps(ctx context.Context, m manifest) (changed []string, err error) {
	keyNew, err := u.provisionApps(ctx, m)
	if err != nil {
		return nil, err
	}
	for _, a := range m.Apps {
		c, err := u.writeService(a)
		if err != nil {
			return nil, fmt.Errorf("servicio %s: %w", a.Name, err)
		}
		if c || keyNew {
			changed = append(changed, a.Name)
		}
	}
	return changed, nil
}

// provisionApps crea lo que necesitan las apps sin tocar lo que está en marcha:
// la clave de la pasarela (dice si es nueva), roles, schemas y carpetas.
func (u *updater) provisionApps(ctx context.Context, m manifest) (keyNew bool, err error) {
	// La clave de la pasarela va antes que los scripts, que la usan.
	keyNew, err = u.ensureProxyKey()
	if err != nil {
		return false, err
	}
	for _, a := range m.Apps {
		if err := u.provision(ctx, a.Name); err != nil {
			return keyNew, fmt.Errorf("aprovisionar %s: %w", a.Name, err)
		}
		if err := u.prepareDB(ctx, a); err != nil {
			return keyNew, fmt.Errorf("base de datos de %s: %w", a.Name, err)
		}
		// Ficheros de la app (libros, imágenes…): fuera de las releases para
		// que sobrevivan a los despliegues.
		if err := os.MkdirAll(u.path("data", a.Name), 0o700); err != nil {
			return keyNew, err
		}
	}
	return keyNew, nil
}

// proxyKeyPath es la clave compartida entre la pasarela y las apps
// (platform/proxykey), con los demás secretos que crea el updater.
func (u *updater) proxyKeyPath() string { return u.path("env", proxykey.File) }

// ensureProxyKey crea la clave de la pasarela si falta (0600; una que ya
// existe no se cambia). Dice si es nueva: entonces hay que reiniciar las apps
// y la pasarela para que la lean.
func (u *updater) ensureProxyKey() (bool, error) {
	created, err := proxykey.Ensure(u.proxyKeyPath())
	if err != nil {
		return false, fmt.Errorf("clave de la pasarela: %w", err)
	}
	if created {
		u.log.Info("clave de la pasarela creada", "fichero", u.proxyKeyPath())
	}
	return created, nil
}

// provision crea el rol app_<nombre> con una contraseña aleatoria y el schema
// <nombre> de su propiedad, y guarda DATABASE_URL en env/<nombre>.env. Si el
// fichero ya existe, la app está aprovisionada.
func (u *updater) provision(ctx context.Context, name string) error {
	envFile := u.path("env", name+".env")
	if _, err := os.Stat(envFile); err == nil {
		return nil
	}
	b := make([]byte, 24)
	rand.Read(b)
	pass := hex.EncodeToString(b) // solo hexadecimal: seguro dentro de un literal SQL
	roleName := "app_" + name
	role, schema := pgx.Identifier{roleName}.Sanitize(), pgx.Identifier{name}.Sanitize()

	conn, err := pgx.Connect(ctx, u.cfg.AdminDSN)
	if err != nil {
		return err
	}
	defer conn.Close(ctx)
	var exists bool
	if err := conn.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = $1)", roleName).Scan(&exists); err != nil {
		return err
	}
	verb := "CREATE"
	if exists {
		verb = "ALTER"
	}
	if _, err := conn.Exec(ctx, fmt.Sprintf("%s ROLE %s LOGIN PASSWORD '%s'", verb, role, pass)); err != nil {
		return err
	}
	if _, err := conn.Exec(ctx, fmt.Sprintf("CREATE SCHEMA IF NOT EXISTS %s AUTHORIZATION %s", schema, role)); err != nil {
		return err
	}

	// La app se conecta por TCP local con su rol y contraseña, a la misma base.
	db := conn.Config().Database
	dsn := url.URL{
		Scheme:   "postgres",
		User:     url.UserPassword(roleName, pass),
		Host:     fmt.Sprintf("127.0.0.1:%d", conn.Config().Port),
		Path:     "/" + db,
		RawQuery: "sslmode=disable",
	}
	u.log.Info("app aprovisionada", "app", name, "rol", roleName)
	_, err = writeFile(envFile, "DATABASE_URL="+dsn.String()+"\n", 0o600)
	return err
}

// prepareDB crea las extensiones que la app necesita (su rol no puede) y, en
// las apps de Node, pone su schema primero en el search_path de su rol: sus
// consultas no siempre lo nombran. Idempotente.
func (u *updater) prepareDB(ctx context.Context, a appSpec) error {
	if len(a.Extensions) == 0 && a.Kind != kindNode {
		return nil
	}
	conn, err := pgx.Connect(ctx, u.cfg.AdminDSN)
	if err != nil {
		return err
	}
	defer conn.Close(ctx)
	for _, e := range a.Extensions {
		if _, err := conn.Exec(ctx, fmt.Sprintf("CREATE EXTENSION IF NOT EXISTS %s WITH SCHEMA public", pgx.Identifier{e}.Sanitize())); err != nil {
			return err
		}
	}
	if a.Kind == kindNode {
		role, schema := pgx.Identifier{"app_" + a.Name}.Sanitize(), pgx.Identifier{a.Name}.Sanitize()
		if _, err := conn.Exec(ctx, fmt.Sprintf("ALTER ROLE %s SET search_path = %s, public", role, schema)); err != nil {
			return err
		}
	}
	return nil
}

// downMark es lo que lleva el fichero down de runit cuando lo pone el updater.
const downMark = "homeserver-updater\n"

func (u *updater) downPath(service string) string {
	return filepath.Join(u.cfg.SvDir, service, "down")
}

// writeService escribe el servicio runit de la app. Se reescribe en cada
// despliegue por si cambia el puerto; devuelve si el script cambió.
func (u *updater) writeService(a appSpec) (bool, error) {
	dir := filepath.Join(u.cfg.SvDir, a.Name)
	// El que puso una persona con sv-disable está vacío y se respeta.
	if b, err := os.ReadFile(u.downPath(a.Name)); err == nil && string(b) == downMark {
		os.Remove(u.downPath(a.Name))
	}
	sh := filepath.Join(u.cfg.Prefix, "bin", "sh")
	if a.Kind == kindNode {
		return u.writeRun(dir, sh, u.nodeService(a, sh))
	}
	run := fmt.Sprintf(`#!%s
# Generado por el updater de homeserver; no editar.
exec 2>&1
set -a
. %s
set +a
export ADDR="127.0.0.1:%d"
export DATA_DIR="%s"
export %s="%s"
exec %s
`, sh, u.path("env", a.Name+".env"), a.Port, u.path("data", a.Name), proxykey.EnvFile, u.proxyKeyPath(), u.path("current", "bin", a.Name))
	return u.writeRun(dir, sh, run)
}

// nodeService es el script de una app de Node: sus variables de apps.json,
// luego las de env/<app>.env (que mandan), y node con su fichero.
func (u *updater) nodeService(a appSpec, sh string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "#!%s\n# Generado por el updater de homeserver; no editar.\nexec 2>&1\n", sh)
	fmt.Fprintf(&b, "export PREFIX=\"%s\"\nexport DATA_DIR=\"%s\"\nexport PORT=\"%d\" HOSTNAME=\"127.0.0.1\"\n",
		u.cfg.Prefix, u.path("data", a.Name), a.Port)
	b.WriteString("export NODE_ENV=production NEXT_TELEMETRY_DISABLED=1 CHECKPOINT_DISABLE=1\n")
	keys := make([]string, 0, len(a.Env))
	for k := range a.Env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		fmt.Fprintf(&b, "export %s=\"%s\"\n", k, a.Env[k])
	}
	// Variables de otro fichero: se leen con sed (el valor no se ejecuta) y
	// solo si está y tiene valor.
	for _, ef := range a.EnvFrom {
		file := u.path(filepath.FromSlash(ef.File))
		dsts := make([]string, 0, len(ef.Vars))
		for k := range ef.Vars {
			dsts = append(dsts, k)
		}
		sort.Strings(dsts)
		for _, k := range dsts {
			fmt.Fprintf(&b, "v=$(sed -n 's/^%s=//p' \"%s\" 2>/dev/null | tail -n 1); [ -n \"$v\" ] && export %s=\"$v\"\n", ef.Vars[k], file, k)
		}
		b.WriteString("unset v\n")
	}
	// La clave de la pasarela, igual: leída con sed, nunca ejecutada ni
	// escrita en el log. La app la compara con la cabecera X-HS-Proxy-Key.
	fmt.Fprintf(&b, "v=$(sed -n '1p' \"%s\" 2>/dev/null); [ -n \"$v\" ] && export DOSSIER_PROXY_SECRET=\"$v\"\nunset v\n", u.proxyKeyPath())
	fmt.Fprintf(&b, "set -a\n. %s\nset +a\n", u.path("env", a.Name+".env"))
	fmt.Fprintf(&b, "exec %s %s\n", filepath.Join(u.cfg.Prefix, "bin", "node"), u.path("current", a.Main))
	return b.String()
}

// writeRun deja el script run y el de su log; dice si run cambió.
func (u *updater) writeRun(dir, sh, run string) (bool, error) {
	// svlogger de termux-services guarda el log en $PREFIX/var/log/sv/<servicio>.
	logRun := fmt.Sprintf("#!%s\nexec %s \"$@\"\n", sh, filepath.Join(u.cfg.Prefix, "share", "termux-services", "svlogger"))

	if err := os.MkdirAll(filepath.Join(dir, "log"), 0o755); err != nil {
		return false, err
	}
	if _, err := writeFile(filepath.Join(dir, "log", "run"), logRun, 0o755); err != nil {
		return false, err
	}
	return writeFile(filepath.Join(dir, "run"), run, 0o755)
}

// writeFile solo escribe si el contenido cambia, de forma atómica, y dice si
// lo ha cambiado.
func writeFile(path, content string, mode os.FileMode) (bool, error) {
	if old, err := os.ReadFile(path); err == nil && string(old) == content {
		return false, nil
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(content), mode); err != nil {
		return false, err
	}
	return true, os.Rename(tmp, path)
}
