package main

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// Con esta variable, el propio test hace de ffmpeg y de whisper: apunta los
// permisos del fichero que va a escribir y «transcribe».
const audioFalso = "TEST_AUDIO_FALSO"

func init() {
	report := os.Getenv(audioFalso)
	if report == "" {
		return
	}
	if slices.Contains(os.Args, "-nt") {
		fmt.Println("hola mundo")
		os.Exit(0)
	}
	wav := os.Args[len(os.Args)-1]
	st, err := os.Stat(wav)
	if err != nil || !slices.Contains(os.Args, "-y") {
		os.Exit(1)
	}
	os.WriteFile(report, []byte(fmt.Sprintf("%o", st.Mode().Perm())), 0o600)
	os.WriteFile(wav, []byte("wav"), 0o644)
	os.Exit(0)
}

func empty(t *testing.T, dir string) {
	t.Helper()
	if left, _ := os.ReadDir(dir); len(left) != 0 {
		t.Fatalf("queda %v", left)
	}
}

func TestVoiceNoteFiles(t *testing.T) {
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	report, tmp := filepath.Join(t.TempDir(), "permisos"), filepath.Join(t.TempDir(), "tmp")
	t.Setenv(audioFalso, report)
	text, err := transcriber{ffmpeg: bin, whisper: bin, model: bin, tmp: tmp}.transcribe(context.Background(), []byte("ogg"))
	if err != nil || text != "hola mundo" {
		t.Fatalf("%q %v", text, err)
	}
	empty(t, tmp)
	mode, _ := os.ReadFile(report)
	if runtime.GOOS != "windows" && string(mode) != "600" {
		t.Errorf("el audio convertido queda con permisos %s", mode)
	}
}

func TestTempAfterPanic(t *testing.T) {
	tmp := filepath.Join(t.TempDir(), "tmp")
	func() {
		defer func() { recover() }()
		withTemp(tmp, "voz-", func(dir string) error {
			f := filepath.Join(dir, "nota.wav")
			if err := privateFile(f); err != nil {
				t.Error(err)
			}
			if st, err := os.Stat(f); err != nil || (runtime.GOOS != "windows" && st.Mode().Perm() != 0o600) {
				t.Errorf("%v %v", st, err)
			}
			panic("a mitad")
		})
	}()
	empty(t, tmp)
}

// Lo que dejó un proceso muerto a mitad se borra al arrancar, y nada más.
func TestCleanTempAtStart(t *testing.T) {
	dir := t.TempDir()
	tmp := filepath.Join(dir, "tmp")
	for _, d := range []string{"voz-1", "habla-2", "otra"} {
		os.MkdirAll(filepath.Join(tmp, d), 0o700)
		os.WriteFile(filepath.Join(tmp, d, "nota.ogg"), []byte("x"), 0o600)
	}
	newAgent(store{}, slog.New(slog.NewTextHandler(io.Discard, nil)), filepath.Join(dir, "claves.env"), filepath.Join(dir, "estado.json"), "")
	left, _ := filepath.Glob(filepath.Join(tmp, "*"))
	if len(left) != 1 || !strings.HasSuffix(left[0], "otra") {
		t.Fatalf("queda %q", left)
	}
}
