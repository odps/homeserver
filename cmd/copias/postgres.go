package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"

	"homeserver/cmd/copias/formato"
)

// La copia oficial de la imagen en ECR Public: Docker Hub rechaza a veces las
// descargas anónimas. Es la misma de CI.
const imagenPostgres = "public.ecr.aws/docker/library/postgres:18"

// maxEnsayo es lo que vive como mucho el contenedor aunque nadie lo quite (se va
// la luz del proceso, no del PC): se para solo, y --rm lo borra.
const maxEnsayo = 2 * time.Hour

// postgres es un PostgreSQL desechable en Docker, para datos de verdad:
//   - sin red: ni puerto publicado ni salida; se le habla por docker exec;
//   - con los datos en memoria (tmpfs), y sin que Docker los pueda pasar a su fichero
//     de intercambio: no se escribe nada en el disco;
//   - sin registro de Docker, que guardaría en disco lo que dijeran los errores.
type postgres struct {
	nombre  string
	version string
}

func arrancarPostgres(ctx context.Context, ram string) (*postgres, error) {
	tope, err := topeMemoria(ram)
	if err != nil {
		return nil, err
	}
	id := make([]byte, 6)
	rand.Read(id)
	p := &postgres{nombre: "copias-ensayo-" + hex.EncodeToString(id)}
	out, err := exec.CommandContext(ctx, "docker", "run", "--detach", "--rm", "--name", p.nombre,
		"--network", "none", "--log-driver", "none", "--shm-size", "256m",
		"--tmpfs", "/var/lib/postgresql:rw,size="+ram,
		// Iguales, no puede usar intercambio: lo que no quepa falla.
		"--memory", tope, "--memory-swap", tope,
		"--env", "POSTGRES_HOST_AUTH_METHOD=trust",
		imagenPostgres,
		"timeout", strconv.Itoa(int(maxEnsayo.Seconds())), "docker-entrypoint.sh", "postgres",
		"-c", "fsync=off", "-c", "full_page_writes=off", "-c", "synchronous_commit=off",
		"-c", "maintenance_work_mem=256MB", "-c", "log_min_messages=panic", "-c", "log_min_error_statement=panic").CombinedOutput()
	if err != nil {
		// Puede haberse creado aunque no arranque.
		return nil, errors.Join(fmt.Errorf("no se ha podido arrancar PostgreSQL en Docker (¿está Docker Desktop abierto?): %s", primeraLinea(out)), p.quitar())
	}
	// Por TCP y no por el socket: mientras se prepara, la imagen arranca otro que
	// solo escucha en el socket.
	for fin := time.Now().Add(time.Minute); ; {
		if out, err = p.docker(ctx, nil, "psql", "-h", "127.0.0.1", "-U", "postgres", "-XAtc", "SHOW server_version"); err == nil {
			break
		}
		if ctx.Err() != nil || time.Now().After(fin) {
			return nil, errors.Join(ctx.Err(), errors.New("el PostgreSQL de prueba no responde"), p.quitar())
		}
		time.Sleep(300 * time.Millisecond)
	}
	p.version, _, _ = strings.Cut(primeraLinea(out), " ")
	return p, nil
}

// topeMemoria es lo que puede ocupar el contenedor entero: la base de datos (ram) y
// 1 GB para que trabaje PostgreSQL.
func topeMemoria(ram string) (string, error) {
	p := regexp.MustCompile(`^([1-9][0-9]{0,5})([mg])$`).FindStringSubmatch(ram)
	if p == nil {
		return "", errors.New("-ram es lo que puede ocupar la base de datos en memoria: 2g, 800m…")
	}
	mb, _ := strconv.Atoi(p[1])
	if p[2] == "g" {
		mb *= 1024
	}
	return strconv.Itoa(mb+1024) + "m", nil
}

// quitar borra el contenedor, y con él los datos. Sin ctx: también tras Ctrl-C.
func (p *postgres) quitar() error {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	out, err := exec.CommandContext(ctx, "docker", "rm", "--force", "--volumes", p.nombre).CombinedOutput()
	if err == nil || strings.Contains(string(out), "No such container") {
		return nil
	}
	return fmt.Errorf("ATENCIÓN: no se ha podido quitar el PostgreSQL de prueba, que tiene los datos descifrados en memoria. Quítalo a mano: docker rm -f %s (%s)", p.nombre, primeraLinea(out))
}

func (p *postgres) docker(ctx context.Context, stdin io.Reader, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "docker", append([]string{"exec", "--interactive", p.nombre}, args...)...)
	cmd.Stdin = stdin
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	// Si se cancela, no se queda esperando a que se cierre stdin.
	cmd.WaitDelay = 5 * time.Second
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("%w: %s", err, sinDatos(errOut.String()))
	}
	return out.Bytes(), nil
}

// psql ejecuta órdenes y devuelve las filas, con las columnas separadas por
// tabuladores. De un error solo se ve el código: el texto puede llevar un dato.
func (p *postgres) psql(ctx context.Context, sql string) ([]byte, error) {
	return p.psqlEn(ctx, baseEnsayo, strings.NewReader(sql))
}

const baseEnsayo = "homeserver"

func (p *postgres) psqlEn(ctx context.Context, base string, sql io.Reader) ([]byte, error) {
	out, err := p.docker(ctx, sql, "psql", "-U", "postgres", "-d", base, "-XqAt", "-F", "\t", "-v", "ON_ERROR_STOP=1", "-v", "VERBOSITY=sqlstate", "-f", "-")
	if err != nil {
		return nil, fmt.Errorf("psql: %w", err)
	}
	return out, nil
}

// El superusuario ya está en cualquier PostgreSQL recién creado.
var crearPostgres = regexp.MustCompile(`(?m)^CREATE ROLE postgres;\r?$`)

// roles restaura los roles y crea la base de datos, como la del móvil
// (deploy/termux/bootstrap.sh).
func (p *postgres) roles(ctx context.Context, sql []byte) error {
	if _, err := p.psqlEn(ctx, "postgres", bytes.NewReader(crearPostgres.ReplaceAll(sql, nil))); err != nil {
		return fmt.Errorf("restaurar los roles: %w", err)
	}
	return nil
}

// restaurar pasa el volcado a pg_restore. Sin los roles, sin dueños ni permisos.
func (p *postgres) restaurar(ctx context.Context, volcado io.Reader, conRoles bool) error {
	if _, err := p.psqlEn(ctx, "postgres", strings.NewReader("CREATE DATABASE "+baseEnsayo+" TEMPLATE template0 ENCODING 'UTF8' LOCALE 'C';")); err != nil {
		return err
	}
	args := []string{"pg_restore", "-U", "postgres", "-d", baseEnsayo, "--exit-on-error"}
	if !conRoles {
		args = append(args, "--no-owner", "--no-privileges")
	}
	if _, err := p.docker(ctx, volcado, args...); err != nil {
		return fmt.Errorf("pg_restore: %w", err)
	}
	return nil
}

// contar da las filas de cada tabla.
func (p *postgres) contar(ctx context.Context) (map[string]int64, error) {
	b, err := p.psql(ctx, formato.SQLTablas+";")
	if err != nil {
		return nil, err
	}
	var sql strings.Builder
	var tablas []string
	for _, l := range lineas(b) {
		schema, tabla, ok := strings.Cut(l, "\t")
		if !ok {
			return nil, errors.New("respuesta de psql que no se entiende")
		}
		tablas = append(tablas, schema+"."+tabla)
		fmt.Fprintf(&sql, "SELECT count(*) FROM %s.%s;\n", ident(schema), ident(tabla))
	}
	if b, err = p.psql(ctx, sql.String()); err != nil {
		return nil, err
	}
	filas := lineas(b)
	if len(filas) != len(tablas) {
		return nil, errors.New("respuesta de psql que no se entiende")
	}
	out := map[string]int64{}
	for i, t := range tablas {
		if out[t], err = strconv.ParseInt(filas[i], 10, 64); err != nil {
			return nil, errors.New("respuesta de psql que no se entiende")
		}
	}
	return out, nil
}

func ident(s string) string { return `"` + strings.ReplaceAll(s, `"`, `""`) + `"` }

func lineas(b []byte) []string {
	s := strings.TrimSpace(strings.ReplaceAll(string(b), "\r\n", "\n"))
	if s == "" {
		return nil
	}
	return strings.Split(s, "\n")
}

func primeraLinea(b []byte) string {
	l, _, _ := strings.Cut(strings.TrimSpace(string(b)), "\n")
	return strings.TrimSpace(l)
}

// entreComillas es lo que PostgreSQL cita en un error: nombres de tablas y
// columnas, pero también valores. Con la palabra de delante se distinguen.
var (
	entreComillas = regexp.MustCompile(`(\w+ )?"[^"]*"|\([^)]*\)=\([^)]*\)`)
	esNombre      = regexp.MustCompile(`^(relation|table|column|constraint|index|role|schema|database|extension|function|container) "[\w.-]+"$`)
)

// sinDatos deja de los errores de PostgreSQL lo que dice qué ha fallado, sin los
// datos: un COPY que falla enseña la fila (CONTEXT, DETAIL).
func sinDatos(s string) string {
	var out []string
	for _, l := range strings.Split(s, "\n") {
		l = strings.TrimSpace(l)
		if !strings.Contains(l, "error:") && !strings.Contains(l, "ERROR:") && !strings.HasPrefix(l, "Error") {
			continue
		}
		l = entreComillas.ReplaceAllStringFunc(l, func(c string) string {
			if esNombre.MatchString(c) {
				return c
			}
			return "«…»"
		})
		if len(out) < 3 {
			out = append(out, l)
		}
	}
	return strings.Join(out, " · ")
}
