package updater

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5"

	"homeserver/platform/proxykey"
)

// validName limita los nombres de app a identificadores seguros para usarlos
// como schema, rol, servicio y fichero.
var validName = patron(`^[a-z][a-z0-9_]{0,30}$`)

// provisionApps crea lo que necesitan las apps que tienen que ir, sin tocar lo que está en
// marcha: la clave de la pasarela, roles, schemas y carpetas. Es idempotente.
func (u *updater) provisionApps(ctx context.Context, m manifest) error {
	if _, err := u.ensureProxyKey(); err != nil {
		return err
	}
	for _, a := range u.activas(m) {
		if err := u.provision(ctx, a.Name); err != nil {
			return fmt.Errorf("aprovisionar %s: %w", a.Name, err)
		}
		if err := u.prepareDB(ctx, a); err != nil {
			return fmt.Errorf("base de datos de %s: %w", a.Name, err)
		}
		// Ficheros de la app (libros, imágenes…): fuera de las releases para
		// que sobrevivan a los despliegues.
		if err := os.MkdirAll(u.path("data", a.Name), 0o700); err != nil {
			return err
		}
	}
	return nil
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
// fichero ya tiene algo, la app está aprovisionada. En blanco es lo que deja un apagón justo
// al crearlo: entonces se hace otra vez, con otra contraseña.
func (u *updater) provision(ctx context.Context, name string) error {
	envFile := u.path("env", name+".env")
	old, err := os.ReadFile(envFile)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if len(bytes.Trim(old, "\x00 \r\n")) > 0 {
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
	return escribeSeguro(envFile, []byte("DATABASE_URL="+dsn.String()+"\n"))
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
