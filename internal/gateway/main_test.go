package gateway

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// consola ejecuta Main como «gateway <args…>» y da lo que escribe y con qué sale.
func consola(t *testing.T, args ...string) (salida string, code int) {
	t.Helper()
	out, err := os.Create(filepath.Join(t.TempDir(), "salida"))
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	in, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	stdin, stdout, stderr := os.Stdin, os.Stdout, os.Stderr
	defer func() { os.Stdin, os.Stdout, os.Stderr = stdin, stdout, stderr }()
	os.Stdin, os.Stdout, os.Stderr = in, out, out
	code = Main(args)
	out.Seek(0, io.SeekStart)
	b, _ := io.ReadAll(out)
	return string(b), code
}

// Las órdenes de consola, como las da el usuario: «bin/gateway passwd».
func TestOrdenesDeConsola(t *testing.T) {
	srv := t.TempDir()
	t.Setenv("SRV_DIR", srv)
	os.MkdirAll(filepath.Join(srv, "state"), 0o700)
	usuarios := &userStore{path: filepath.Join(srv, "state", "gateway-users.json")}
	for user, role := range map[string]string{"ana": "admin", "luis": "usuario"} {
		if _, err := usuarios.create(user, user, []string{"hola"}, role); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		args, dice string
		code       int
	}{
		{"passwd", "passwd necesita una terminal", 1},
		{"totp", "totp necesita una terminal", 1},
		{"token new agente hola 30", `Token "agente" creado para hola`, 0},
		{"token list", "agente", 0},
		{"token revoke agente", "", 0},
		{"token revoke agente", "error:", 1},
		{"token", "uso: gateway", 1},
		{"nada", "uso: gateway", 1},
		{"cuenta", "uso: gateway cuenta", 1},
		{"cuenta lista", "abre Administración", 0}, // Ana, la única de administrador, se une sola
		{"cuenta clave luis", "enseñar", 0},
		{"cuenta desvincular", "", 0},
		{"cuenta vincular luis", "error:", 1},
		{"cuenta vincular ana", "", 0},
		{"cuenta sin-codigo ana", "gateway totp", 1},
		{"cuenta reparar", "error:", 1},
	} {
		salida, code := consola(t, strings.Fields(c.args)...)
		if code != c.code || !strings.Contains(salida, c.dice) {
			t.Errorf("gateway %s: sale con %d: %s", c.args, code, salida)
		}
	}
	if salida, _ := consola(t, "token", "list"); strings.Contains(salida, "agente") {
		t.Errorf("sigue el token revocado: %s", salida)
	}
}
