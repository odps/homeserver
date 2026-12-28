package llave

import (
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

var hoy = time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)

func TestReto(t *testing.T) {
	r := NuevosRetos()
	for _, c := range []struct {
		nombre string
		uso    string
		cuando time.Duration
		vale   bool
	}{
		{"en el momento", "entrar", 0, true},
		{"por los pelos", "entrar", VidaReto - time.Millisecond, true},
		{"vencido", "entrar", VidaReto, false},
		{"otro uso", "confirmar", 0, false},
		{"otra sesión", "entrar\x00s2", 0, false},
		{"reloj un minuto atrás", "entrar", -time.Minute, true},
		{"reloj más atrás", "entrar", -time.Minute - time.Millisecond, false},
	} {
		if r.Gasta(r.Da("entrar", hoy), c.uso, hoy.Add(c.cuando)) != c.vale {
			t.Error(c.nombre)
		}
	}
	reto := r.Da("entrar", hoy)
	if reto == r.Da("entrar", hoy) {
		t.Error("dos retos iguales")
	}
	if len(reto) > maxReto*4/3 {
		t.Error("no cabe en lo que lee leeCliente")
	}
	if NuevosRetos().Gasta(reto, "entrar", hoy) {
		t.Error("vale el de otro proceso")
	}
	for i := range reto {
		b := []byte(reto)
		if b[i] == 'A' {
			b[i] = 'B'
		} else {
			b[i] = 'A'
		}
		if r.Gasta(string(b), "entrar", hoy) {
			t.Fatal("vale cambiado en", i)
		}
	}
	for _, malo := range []string{"", "A", reto + "=", reto + "\n", reto[1:], strings.Repeat("A", 1<<20)} {
		if r.Gasta(malo, "entrar", hoy) {
			t.Errorf("vale %.20q", malo)
		}
	}
	// Nada de esto lo ha gastado.
	if !r.Gasta(reto, "entrar", hoy) || r.Gasta(reto, "entrar", hoy) {
		t.Error("no vale una vez justa")
	}
}

func TestRetoALaVez(t *testing.T) {
	r := NuevosRetos()
	for range 200 {
		reto := r.Da("entrar", hoy)
		var si atomic.Int32
		var wg sync.WaitGroup
		salida := make(chan struct{})
		for range 16 {
			wg.Go(func() {
				<-salida
				if r.Gasta(reto, "entrar", hoy) {
					si.Add(1)
				}
			})
		}
		close(salida)
		wg.Wait()
		if si.Load() != 1 {
			t.Fatal(si.Load())
		}
	}
}

// Pedir retos no apunta nada, y los usados se olvidan al vencer.
func TestRetosNoCrecen(t *testing.T) {
	r := NuevosRetos()
	for i := range 1000 {
		ahora := hoy.Add(time.Duration(i) * time.Minute)
		r.Da("entrar", ahora)
		if !r.Gasta(r.Da("entrar", ahora), "entrar", ahora) {
			t.Fatal(i)
		}
	}
	if len(r.usados) > 6 {
		t.Fatal(len(r.usados))
	}
}

// El reloj salta adelante, se olvidan los usados, y vuelve: uno ya usado no vale otra vez.
func TestRetoRelojAdelanteYAtras(t *testing.T) {
	r := NuevosRetos()
	reto := r.Da("entrar", hoy)
	if !r.Gasta(reto, "entrar", hoy) {
		t.Fatal("no vale")
	}
	luego := hoy.Add(time.Hour)
	if !r.Gasta(r.Da("entrar", luego), "entrar", luego) {
		t.Fatal("no vale el de luego")
	}
	if r.Gasta(reto, "entrar", hoy.Add(time.Second)) {
		t.Fatal("se ha usado dos veces")
	}
	if despues := hoy.Add(2 * time.Second); !r.Gasta(r.Da("entrar", despues), "entrar", despues) {
		t.Fatal("no vale uno nuevo")
	}
}

// Tras un día con el reloj adelantado y dos entradas, las llaves valen en cuanto se corrige.
func TestRetoTrasUnRelojAdelantado(t *testing.T) {
	r := NuevosRetos()
	manana := hoy.Add(24 * time.Hour)
	var usado string
	for _, d := range []time.Duration{0, 6 * time.Minute, 12 * time.Minute} {
		if usado = r.Da("entrar", manana.Add(d)); !r.Gasta(usado, "entrar", manana.Add(d)) {
			t.Fatal("no vale con el reloj adelantado")
		}
	}
	for _, d := range []time.Duration{0, 10 * time.Minute, 12 * time.Hour, 25 * time.Hour} {
		if ahora := hoy.Add(d); !r.Gasta(r.Da("entrar", ahora), "entrar", ahora) {
			t.Errorf("no vale %v después de corregirlo", d)
		}
	}
	if r.Gasta(usado, "entrar", manana.Add(12*time.Minute)) {
		t.Error("vale otra vez uno usado")
	}
}
