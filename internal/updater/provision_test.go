package updater

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
)

// Un apagón al aprovisionar una app puede dejar su env/ vacío o con ceros. No vale como hecho:
// la app no arrancaría nunca más. El que tiene algo no se toca, ni la contraseña de su rol.
func TestProvisionTrasApagon(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("sin TEST_DATABASE_URL")
	}
	ctx := context.Background()
	admin, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close(ctx)
	b := make([]byte, 6)
	rand.Read(b)
	name := "test_" + hex.EncodeToString(b)
	defer func() {
		admin.Exec(ctx, "DROP SCHEMA IF EXISTS "+name+" CASCADE")
		admin.Exec(ctx, "DROP ROLE IF EXISTS app_"+name)
	}()

	u := newUpdater(config{SrvDir: t.TempDir(), AdminDSN: dsn}, registro(t))
	file := u.path("env", name+".env")
	provisiona := func() string {
		t.Helper()
		if err := u.provision(ctx, name); err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	entra := func(env string) {
		t.Helper()
		cfg, err := pgx.ParseConfig(strings.TrimSpace(strings.TrimPrefix(env, "DATABASE_URL=")))
		if err != nil {
			t.Fatalf("%q: %v", env, err)
		}
		// El updater pone 127.0.0.1, donde está en el móvil; aquí puede ser otro contenedor.
		cfg.Host, cfg.Fallbacks = admin.Config().Host, nil
		c, err := pgx.ConnectConfig(ctx, cfg)
		if err != nil {
			t.Fatal(err)
		}
		c.Close(ctx)
	}

	env := provisiona()
	entra(env)
	if otra := provisiona(); otra != env {
		t.Fatal("aprovisiona otra vez lo que ya está")
	}
	for _, resto := range []string{"", strings.Repeat("\x00", 150)} {
		escribe(t, file, resto)
		if env = provisiona(); strings.TrimSpace(env) == "" || strings.Contains(env, "\x00") {
			t.Fatalf("se queda con %q", env)
		}
		entra(env)
	}
	// Lo que ha escrito una persona se respeta, aunque le falte la base.
	escribe(t, file, "OTRA=1\n")
	if got := provisiona(); got != "OTRA=1\n" {
		t.Fatalf("%q", got)
	}
}
