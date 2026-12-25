package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestOtroDiscoFisico(t *testing.T) {
	aqui := t.TempDir()
	vol := filepath.VolumeName(aqui)
	if otroDiscoFisico(aqui, filepath.Join(vol+`\`, "otra")) {
		t.Error("dos carpetas de la misma unidad no están en discos distintos")
	}
	mio, err := numeroDisco(vol)
	if err != nil {
		t.Fatalf("no se sabe en qué disco está %s: %v", vol, err)
	}
	for l := 'A'; l <= 'Z'; l++ {
		otra := string(l) + ":"
		if _, err := os.Stat(otra + `\`); err != nil || otra == vol || deRed(otra) {
			continue
		}
		d, err := numeroDisco(otra)
		t.Logf("%s está en %+v (%v); %s, en %+v", otra, d, err, vol, mio)
		if got, want := otroDiscoFisico(aqui, otra+`\`), err == nil && d != mio; got != want {
			t.Errorf("otroDiscoFisico(%s, %s) = %v", vol, otra, got)
		}
	}
	if otroDiscoFisico(aqui, `?:\no-existe`) {
		t.Error("una unidad que no se puede mirar no vale")
	}
}
