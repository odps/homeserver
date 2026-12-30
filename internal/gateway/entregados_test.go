package gateway

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"homeserver/platform/seal"
)

// Lo que la pasarela no puede guardar ni mandar no se da por entregado.

// estorba pone una carpeta donde va un fichero: no se puede leer, y no es que no esté.
func estorba(t *testing.T, path string) (quita func()) {
	t.Helper()
	aparte := path + ".aparte"
	if err := os.Rename(path, aparte); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	return func() {
		t.Helper()
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(aparte, path); err != nil {
			t.Fatal(err)
		}
	}
}

// Con las suscripciones ilegibles, el aviso va a la bandeja y su push sale en cuanto se pueda.
func TestPushConLasSuscripcionesIlegibles(t *testing.T) {
	c := movilDeLuis(t)
	c.tel.activa("uno")
	c.avisa("Recordatorio: Cita")
	id := c.deLuis()[0].ID
	c.push.toma()
	c.tel.pospon(id, c.reloj.now().Add(30*time.Minute))
	quita := estorba(t, c.fichero("push.json"))
	c.reinicia()
	c.avisa("dos")
	c.reloj.pasa(time.Hour)
	c.avisa()
	if l := c.deLuis(); len(l) != 2 || l[0].Cuerpo != "dos" || !l[1].Leido || len(c.push.toma()) != 0 {
		t.Fatalf("%+v", l)
	}
	quita()
	c.avisa()
	if got := c.push.toma(); !acaban(got, "uno", "uno") {
		t.Fatalf("al volver: %v", got)
	}
	if l := c.deLuis(); len(l) != 2 || l[0].ID != id || l[0].Leido {
		t.Fatalf("no vuelve el pospuesto: %+v", l)
	}
	c.avisa()
	if got := c.push.toma(); len(got) != 0 {
		t.Fatalf("se repiten: %v", got)
	}
}

// Pasadas dos horas ya no se espera: lo de la bandeja no se queda pendiente para siempre.
func TestSuscripcionesIlegiblesMuchoRato(t *testing.T) {
	c := movilDeLuis(t)
	c.tel.activa("uno")
	c.avisa("Recordatorio: Cita")
	id := c.deLuis()[0].ID
	c.push.toma()
	c.tel.pospon(id, c.reloj.now().Add(time.Minute))
	quita := estorba(t, c.fichero("push.json"))
	c.reinicia()
	c.avisa("dos")
	c.reloj.pasa(maxReintento + time.Minute)
	c.avisa()
	if l := c.deLuis(); len(l) != 2 || l[0].ID != id || l[0].Leido {
		t.Fatalf("%+v", l)
	}
	quita()
	c.avisa()
	if got := c.push.toma(); len(got) != 0 {
		t.Fatalf("%v", got)
	}
}

// Sin la clave no hay dónde guardar nada: los avisos los sigue teniendo la app, y lo que ya
// estaba pendiente no se borra.
func TestSinLaClaveNoSeRecogen(t *testing.T) {
	a := avisosDeLuis(t)
	a.mu.Lock()
	a.caido = true
	a.mu.Unlock()
	a.avisa("uno") // en la bandeja, y pendiente por Telegram
	quita := estorba(t, filepath.Join(a.srv, "env", seal.KeyFile))
	a.reinicia()
	a.avisa("dos")
	a.mu.Lock()
	quedan := len(a.hay)
	a.mu.Unlock()
	if quedan != 1 {
		t.Fatal("se han recogido sin poder guardarlos")
	}
	quita()
	a.reinicia()
	a.mu.Lock()
	a.caido = false
	a.mu.Unlock()
	a.avisa()
	if l, tg := a.deLuis(), a.tomaTelegram(); len(l) != 2 || l[0].Cuerpo != "dos" || len(tg) != 2 || tg[0] != "uno" {
		t.Fatalf("%+v %q", l, tg)
	}
}

// Una cuenta desactivada no tiene bandeja: sus avisos los guarda la app.
func TestCuentaDesactivadaNoGastaAvisos(t *testing.T) {
	a := avisosDeLuis(t)
	pon := func(si bool) {
		t.Helper()
		if err := a.g.users.update("luis", func(u *appUser) error { u.Disabled = si; return nil }); err != nil {
			t.Fatal(err)
		}
	}
	pon(true)
	a.avisa("uno")
	if tg := a.tomaTelegram(); len(tg) != 0 {
		t.Fatalf("salen por Telegram: %q", tg)
	}
	pon(false)
	a.avisa()
	if l := a.deLuis(); len(l) != 1 || l[0].Cuerpo != "uno" {
		t.Fatalf("%+v", l)
	}
}

// Si la clave se puede abrir otra vez sin que la pasarela se reinicie, lo que estaba pendiente
// sigue estándolo, junto a lo de mientras tanto, y no sale dos veces.
func TestLaClaveVuelveSinReiniciar(t *testing.T) {
	a := avisosDeLuis(t)
	caido := func(si bool) {
		a.mu.Lock()
		a.caido = si
		a.mu.Unlock()
	}
	caido(true)
	a.avisa("uno")
	quita := estorba(t, filepath.Join(a.srv, "env", seal.KeyFile))
	a.reinicia()
	a.avisa("dos")
	quita()
	a.avisa()
	caido(false)
	a.avisa()
	if l, tg := a.deLuis(), a.tomaTelegram(); len(l) != 2 || len(tg) != 2 {
		t.Fatalf("%+v %q", l, tg)
	}
	a.avisa()
	if tg := a.tomaTelegram(); len(tg) != 0 {
		t.Fatalf("se repiten: %q", tg)
	}
}
