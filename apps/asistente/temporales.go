package asistente

import (
	"log/slog"
	"os"
	"path/filepath"
)

// El audio de una nota de voz (la que llega y la que se manda) pasa por
// ficheros, porque ffmpeg, whisper y la voz trabajan con ellos. Van en una
// carpeta privada que se borra siempre al acabar, y al arrancar se quita lo que
// dejara un corte de luz o Android matando el proceso.

var tempPrefixes = []string{"voz-", "habla-"}

// withTemp llama a fn con una carpeta privada y la borra después, también si
// fn entra en pánico.
func withTemp(tmp, prefix string, fn func(dir string) error) error {
	if err := os.MkdirAll(tmp, 0o700); err != nil {
		return err
	}
	dir, err := os.MkdirTemp(tmp, prefix) // 0700
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	return fn(dir)
}

// privateFile crea vacío, solo para el dueño, el fichero que otro programa va
// a escribir: si lo crease él, saldría con los permisos por defecto.
func privateFile(path string) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	return f.Close()
}

// cleanTemp borra lo que quedó de otra vez. Se llama al arrancar, antes de
// atender mensajes.
func cleanTemp(tmp string, log *slog.Logger) {
	for _, p := range tempPrefixes {
		left, _ := filepath.Glob(filepath.Join(tmp, p+"*"))
		for _, dir := range left {
			if err := os.RemoveAll(dir); err != nil {
				log.Warn("no se ha podido borrar un audio temporal")
			}
		}
	}
}
