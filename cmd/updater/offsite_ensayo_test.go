package main

//lint:file-ignore SA1019 X25519 a propósito: es la clave que hay hoy; pasar a las poscuánticas se decide aparte

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"filippo.io/age"
	"github.com/jackc/pgx/v5"

	"homeserver/cmd/copias/formato"
	"homeserver/platform/seal"
)

const testPostgres = "public.ecr.aws/docker/library/postgres:18"

// dockerPostgres arranca el PostgreSQL del que se hace la copia y pone en u.exec
// sus pg_dump, pg_dumpall y pg_restore, para no exigirlos en el PC. En CI hay
// Docker con la imagen y este test no se salta.
func dockerPostgres(t *testing.T, u *updater) {
	t.Helper()
	if testing.Short() {
		t.Skip("necesita Docker")
	}
	if err := exec.Command("docker", "image", "inspect", testPostgres).Run(); err != nil {
		if os.Getenv("CI") != "" {
			t.Fatal("en CI tiene que haber Docker con la imagen de PostgreSQL")
		}
		t.Skip("no hay Docker con ", testPostgres)
	}
	id := make([]byte, 6)
	rand.Read(id)
	name := "copias-origen-" + hex.EncodeToString(id)
	docker := func(args ...string) string {
		out, err := exec.Command("docker", args...).CombinedOutput()
		if err != nil {
			t.Fatalf("docker %s: %v: %s", args[0], err, out)
		}
		return strings.TrimSpace(string(out))
	}
	docker("run", "--detach", "--rm", "--name", name, "--publish", "127.0.0.1::5432", "--tmpfs", "/var/lib/postgresql",
		"--env", "POSTGRES_HOST_AUTH_METHOD=trust", "--env", "POSTGRES_DB=homeserver", testPostgres, "-c", "fsync=off")
	t.Cleanup(func() { exec.Command("docker", "rm", "--force", "--volumes", name).Run() })
	addr, _, _ := strings.Cut(docker("port", name, "5432/tcp"), "\n")
	u.cfg.AdminDSN = "postgres://postgres@" + strings.TrimSpace(addr) + "/homeserver?sslmode=disable"
	for deadline := time.Now().Add(time.Minute); ; time.Sleep(300 * time.Millisecond) {
		// Por TCP desde dentro: el de la preparación solo escucha en el socket.
		if exec.Command("docker", "exec", name, "psql", "-h", "127.0.0.1", "-U", "postgres", "-c", "SELECT 1", "homeserver").Run() == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("PostgreSQL no arranca")
		}
	}
	u.exec = func(ctx context.Context, tool string, args ...string) ([]byte, error) {
		cmd := []string{"exec", "--interactive", name, tool}
		var file string
		var stdin *os.File
		for _, a := range args {
			switch {
			case strings.HasPrefix(a, "--file="):
				file = strings.TrimPrefix(a, "--file=")
			case strings.HasPrefix(a, "--dbname="):
				cmd = append(cmd, "--dbname=postgres://postgres@/homeserver")
			case strings.HasPrefix(a, "-"):
				cmd = append(cmd, a)
			default:
				f, err := os.Open(a)
				if err != nil {
					return nil, err
				}
				defer f.Close()
				stdin = f
			}
		}
		c := exec.CommandContext(ctx, "docker", cmd...)
		var out, errOut bytes.Buffer
		c.Stdout, c.Stderr = &out, &errOut
		if stdin != nil {
			c.Stdin = stdin
		}
		if err := c.Run(); err != nil {
			return errOut.Bytes(), err
		}
		if file != "" {
			return nil, os.WriteFile(file, out.Bytes(), 0o600)
		}
		return out.Bytes(), nil
	}
}

// Nivel 4: datos inventados → copia con el código de verdad → «copias ensayo» la
// restaura en otro PostgreSQL y compara. Mientras se hace, alguien sigue
// escribiendo: los recuentos solo cuadran si son de la instantánea del volcado.
func TestCopiaIdaYVuelta(t *testing.T) {
	srv := t.TempDir()
	u := offsiteUpdater(srv)
	dockerPostgres(t, u)
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, u.cfg.AdminDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	key := make([]byte, 32)
	rand.Read(key)
	box, _ := seal.New(key)
	const secret = "una nota inventada"
	if _, err := conn.Exec(ctx, fmt.Sprintf(`CREATE EXTENSION citext WITH SCHEMA public;
		CREATE ROLE app_notas LOGIN PASSWORD 'inventada'; ALTER ROLE app_notas SET search_path = notas, public;
		CREATE SCHEMA notas AUTHORIZATION app_notas; SET ROLE app_notas;
		CREATE TABLE notas.notas (id bigserial PRIMARY KEY, titulo public.citext, sealed bytea NOT NULL);
		CREATE TABLE notas.vacia (id bigint, sealed bytea);
		INSERT INTO notas.notas (titulo, sealed) SELECT 'n' || i, '\x%s' FROM generate_series(1, 2000) i;`,
		hex.EncodeToString(box.Seal("notas/notas", []byte(secret))))); err != nil {
		t.Fatal(err)
	}
	stop, stopped := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(stopped)
		for {
			select {
			case <-stop:
				return
			default:
				conn.Exec(ctx, "INSERT INTO notas.notas (titulo, sealed) SELECT titulo, sealed FROM notas.notas LIMIT 5")
			}
		}
	}()
	stopWriting := func() {
		select {
		case <-stop:
		default:
			close(stop)
		}
		<-stopped
	}
	defer stopWriting()

	putFiles(t, srv, map[string]string{"data/notas/clave-datos": string(key), "state/a.json": "{}", "env/notas.env": "DATABASE_URL=x",
		bookFile("libro uno"): "libro uno", bookFile("libro dos"): "libro dos"})
	id, _ := age.GenerateX25519Identity()
	putFiles(t, srv, map[string]string{"state/copias.json": `{"recipients":["` + id.Recipient().String() + `"]}`, "state/copia-ahora": ""})
	now := time.Now()
	u.maybeOffsite(ctx, now)
	stopWriting()
	s := u.offsiteStatus()
	if s.Error != "" || s.File == "" || len(s.Warnings) > 0 {
		t.Fatalf("copia: %+v", s)
	}
	file := u.path("backups", "copias", s.File)
	if left, _ := filepath.Glob(u.path("backups", "copias", ".*")); len(left) > 0 {
		t.Fatalf("queda en claro: %v", left)
	}
	index, err := formato.LeerIndice(file)
	if err != nil || len(index.Objetos) != 2 || index.Tamano != s.Size {
		t.Fatalf("índice: %+v %v", index, err)
	}

	bin := filepath.Join(t.TempDir(), "copias")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	if out, err := exec.Command("go", "build", "-o", bin, "homeserver/cmd/copias").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	keyFile := filepath.Join(t.TempDir(), "clave.txt")
	os.WriteFile(keyFile, []byte(id.String()), 0o600)
	out, err := exec.Command(bin, "verificar", "-clave", keyFile, file).CombinedOutput()
	if err != nil || !strings.Contains(string(out), "se abre con la clave") {
		t.Fatalf("verificar: %v\n%s", err, out)
	}
	out, err = exec.Command(bin, "ensayo", "-clave", keyFile, "-ram", "300m", file).CombinedOutput()
	if err != nil || !strings.Contains(string(out), "Cuadran las 2 tablas") || !strings.Contains(string(out), "notas: su clave abre") || !strings.Contains(string(out), "Están los 2 libros") {
		t.Fatalf("ensayo: %v\n%s", err, out)
	}
	if strings.Contains(string(out), secret) || strings.Contains(string(out), id.String()) {
		t.Fatal("el ensayo enseña lo que no debe")
	}
	t.Logf("%s", out)

	// Si una tabla no llega al volcado, no hay copia: hoy se notaría al restaurar.
	run := u.exec
	u.exec = func(ctx context.Context, tool string, args ...string) ([]byte, error) {
		if tool == "pg_dump" {
			args = append(args, "--exclude-table-data=notas.vacia")
		}
		return run(ctx, tool, args...)
	}
	if _, err := u.dumpAll(ctx, u.path("backups", "a.tmp"), u.path("backups", "b.tmp")); err == nil || !strings.Contains(err.Error(), "falta la tabla notas.vacia") {
		t.Fatalf("volcado sin una tabla: %v", err)
	}
}
