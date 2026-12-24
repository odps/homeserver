package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"homeserver/platform/version"
)

// Una versión cuyo updater no funciona aquí no se llega a poner en marcha: después no
// quedaría quien volviera.
func TestUpdaterRoto(t *testing.T) {
	u, f, g, pkg := conGitHub(t)
	g.publica(tag2, pkg("2"))
	u.cfg.Repo = "ana/homeserver"
	var probados []string
	u.prueba = func(_ context.Context, bin, repo string) ([]byte, error) {
		probados = append(probados, bin+" "+repo)
		return []byte("bad system call\n"), errors.New("exit status 159")
	}
	f.olvida()
	if err := tick(t, u); err == nil || !strings.Contains(err.Error(), "bad system call") {
		t.Fatalf("%v", err)
	}
	if want := u.path("releases", tag2, "bin", "updater") + " " + u.cfg.Repo; len(probados) != 1 || probados[0] != want {
		t.Fatalf("prueba %q, quiero %q", probados, want)
	}
	quiereActiva(t, u, f, tag1)
	if len(f.hechas()) != 0 || u.isBad(tag2) {
		t.Fatalf("ha tocado algo: %q, descartadas %q", f.hechas(), u.descartados())
	}
	if ev := eventos(t, u); len(ev) != 1 || ev[0]["event"] != "descartada" || !strings.Contains(ev[0]["detail"], "su updater no funciona") {
		t.Fatalf("historial %v", ev)
	}
	// A mano, tampoco.
	if err := u.volver(context.Background(), tag2, ""); err == nil {
		t.Fatal("vuelve a una sin updater")
	}
	// A una no más nueva que este no se le pregunta: puede no conocer la orden.
	antes := version.Version
	defer func() { version.Version = antes }()
	version.Version = tag2
	if err := u.compruebaUpdater(context.Background(), tag1); err != nil {
		t.Fatal(err)
	}
	if err := u.compruebaUpdater(context.Background(), tag3); err == nil {
		t.Fatal("no comprueba una más nueva")
	}
}

// Al updater nuevo se le llama sin REPO en el entorno: uno que no conozca la orden
// tiene que terminar, y no quedarse de servicio.
func TestComprobarUpdaterSinRepo(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("necesita sh")
	}
	t.Setenv("REPO", "ana/homeserver")
	bin := filepath.Join(t.TempDir(), "updater")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\necho \"$1 $2 [$REPO]\"\nexit 3\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	out, err := comprobarUpdater(context.Background(), bin, "ana/otro")
	if err == nil || strings.TrimSpace(string(out)) != "comprobar ana/otro []" {
		t.Fatalf("%q %v", out, err)
	}
}

func TestComprobar(t *testing.T) {
	srv := t.TempDir()
	t.Setenv("SRV_DIR", srv)
	for _, k := range []string{"REPO", "ADMIN_DATABASE_URL", "INTERVAL"} {
		t.Setenv(k, "")
	}
	escribe(t, filepath.Join(srv, ".comprobar-1", "resto"), "x")
	var out bytes.Buffer
	if err := comprobarCmd([]string{"ana/homeserver"}, &out); err == nil {
		t.Fatal("da por buena una configuración a medias")
	}
	escribe(t, filepath.Join(srv, "env", "updater.env"), "REPO=ana/homeserver\nADMIN_DATABASE_URL=postgres://x\n")
	if err := comprobarCmd(nil, &out); err != nil || !strings.Contains(out.String(), "funciona aquí") {
		t.Fatalf("%v %q", err, &out)
	}
	entries, _ := os.ReadDir(srv)
	if len(entries) != 1 {
		t.Fatalf("deja restos: %v", entries)
	}
}

// La señal dice cuándo acabó la última vuelta y cuándo la última sin error.
func TestAvisaVivo(t *testing.T) {
	u := newUpdater(config{SrvDir: t.TempDir()}, slog.New(slog.DiscardHandler))
	lee := func() (s señal) {
		b, err := os.ReadFile(u.path("state", "updater-vivo.json"))
		if err != nil || json.Unmarshal(b, &s) != nil {
			t.Fatalf("%s %v", b, err)
		}
		return s
	}
	t0 := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	u.avisaVivo(t0, errors.New("sin red"))
	if s := lee(); !s.Vuelta.Equal(t0) || !s.Bien.Equal(t0) || s.Error != "sin red" {
		t.Fatalf("%+v", s)
	}
	u.avisaVivo(t0.Add(time.Hour), errors.New("sin red"))
	if s := lee(); !s.Vuelta.Equal(t0.Add(time.Hour)) || !s.Bien.Equal(t0) {
		t.Fatalf("%+v", s)
	}
	u.avisaVivo(t0.Add(2*time.Hour), nil)
	if s := lee(); !s.Bien.Equal(t0.Add(2*time.Hour)) || s.Error != "" {
		t.Fatalf("%+v", s)
	}
}
