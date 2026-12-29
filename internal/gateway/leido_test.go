package gateway

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func envejece(t testing.TB, path string) {
	t.Helper()
	antes := time.Now().Add(-time.Hour).Truncate(time.Second)
	if err := os.Chtimes(path, antes, antes); err != nil {
		t.Fatal(err)
	}
}

// Los cambios de la consola (otro proceso) y los de la pasarela valen desde la
// petición siguiente, aunque el fichero ya esté guardado en memoria.
func TestCambiosDeCuentasYTokensAlMomento(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "t.json")
	s, consola := &tokenStore{path: path}, &tokenStore{path: path}
	now := time.Now()
	for i, quien := range []*tokenStore{s, consola} {
		name := fmt.Sprint("agente", i)
		tok, err := s.create(name, "", []string{"*"}, 0)
		if err != nil {
			t.Fatal(err)
		}
		if _, _, ok := s.check(tok, "hola", now); !ok {
			t.Fatal("token nuevo rechazado")
		}
		envejece(t, path)
		if _, _, ok := s.check(tok, "hola", now); !ok || s.leido.m == nil {
			t.Fatal("no se queda en memoria")
		}
		if err := quien.revoke(name); err != nil {
			t.Fatal(err)
		}
		if _, _, ok := s.check(tok, "hola", now); ok {
			t.Fatalf("token revocado aceptado (%d)", i)
		}
	}

	us := &userStore{path: filepath.Join(dir, "u.json")}
	us.create("ana", "Ana", []string{"hola"}, "usuario")
	envejece(t, us.path)
	if u, ok := us.get("ana"); !ok || u.Disabled || us.leido.m == nil {
		t.Fatal("cuenta nueva")
	}
	us.update("ana", func(u *appUser) error { u.Disabled = true; return nil })
	if u, _ := us.get("ana"); !u.Disabled {
		t.Fatal("una cuenta desactivada sigue entrando")
	}
	// Sin fichero no hay cuentas; si no se puede leer, tampoco entra nadie.
	envejece(t, us.path)
	us.get("ana")
	os.WriteFile(us.path, []byte("{roto"), 0o600)
	if _, ok := us.get("ana"); ok {
		t.Fatal("con el fichero ilegible usa lo de antes")
	}
	os.Remove(us.path)
	if _, ok := us.get("ana"); ok {
		t.Fatal("sin fichero usa lo de antes")
	}
}

// Dos cambios seguidos con la misma fecha y el mismo tamaño: vale el segundo.
func TestLeidoConLaMismaFecha(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x.json")
	var l leido[int]
	at := time.Now()
	for _, n := range []int{1, 2} {
		os.WriteFile(path, fmt.Appendf(nil, `{"a":%d}`, n), 0o600)
		os.Chtimes(path, at, at)
		if m, err := l.get(path); err != nil || m["a"] != n {
			t.Fatalf("quería %d: %v %v", n, m, err)
		}
	}
}

// Apuntar el último uso no deshace una revocación hecha entretanto por consola.
func TestUltimoUsoNoResucitaUnToken(t *testing.T) {
	s := &tokenStore{path: filepath.Join(t.TempDir(), "t.json")}
	tok, _ := s.create("agente", "", []string{"*"}, 0)
	s.create("otro", "", []string{"*"}, 0)
	(&tokenStore{path: s.path}).revoke("agente") // check ya había leído el fichero
	s.touch("agente", hashToken(tok), time.Now())
	if m, _ := s.list(); len(m) != 1 {
		t.Fatalf("el token revocado vuelve: %v", m)
	}
	otro, _ := s.create("tercero", "", []string{"*"}, 0)
	now := time.Now()
	s.check(otro, "hola", now)
	if m, _ := s.list(); m["tercero"].LastUsed == nil {
		t.Fatal("no apunta el último uso")
	}
}

func TestLeidoEnParalelo(t *testing.T) {
	s := &userStore{path: filepath.Join(t.TempDir(), "u.json")}
	s.create("ana", "Ana", []string{"hola"}, "usuario")
	envejece(t, s.path)
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() {
			for range 50 {
				if u, ok := s.get("ana"); !ok || !u.allows("hola") {
					t.Error("cuenta perdida")
					return
				}
				if i == 0 {
					s.touchLogin("ana", time.Now())
				}
			}
		})
	}
	wg.Wait()
}

// El final de un JSONL, leído por bloques, es el mismo que leyéndolo entero.
func TestFinalDeUnJSONL(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.jsonl")
	var b strings.Builder
	total := 0
	for b.Len() < 3*bloqueJSONL {
		fmt.Fprintf(&b, `{"event":"e%d","ip":"%s"}`+"\n", total, strings.Repeat("ñ", total%900))
		total++
		if total%50 == 0 {
			b.WriteString("línea rota {\n\n")
		}
	}
	// Una línea enorme en medio (más de lo que admite bufio.Scanner).
	fmt.Fprintf(&b, `{"event":"e%d","ip":"%s"}`+"\n", total, strings.Repeat("x", 3*bloqueJSONL))
	total++
	fmt.Fprintf(&b, `{"event":"e%d"}`, total) // sin salto al final
	total++
	os.WriteFile(path, []byte(b.String()), 0o600)
	for _, n := range []int{0, 1, 2, 3, 40, total, total + 10} {
		got := tailJSONL[auditEvent](path, n)
		if len(got) != min(n, total) {
			t.Fatalf("n=%d: %d eventos de %d", n, len(got), total)
		}
		for i, e := range got {
			if e.Event != fmt.Sprint("e", total-1-i) {
				t.Fatalf("n=%d: el %d es %q", n, i, e.Event)
			}
		}
	}
	os.WriteFile(path, nil, 0o600)
	if got := tailJSONL[auditEvent](path, 5); len(got) != 0 {
		t.Fatalf("vacío: %v", got)
	}
}

// El panel pregunta a las apps una vez cada ttlEstados, por muchas secciones y
// pestañas que haya, y un cliente que se va no las da por caídas.
func TestEstadoDeLasAppsCompartido(t *testing.T) {
	h := newHarness(t)
	var preguntas atomic.Int32
	soltarApp := make(chan struct{})
	app := atiende(t, func(w http.ResponseWriter, r *http.Request) {
		preguntas.Add(1)
		<-soltarApp
		w.Write([]byte(`{"version":"v1","db":"ok"}`))
	})
	h.g.apps = map[string]appSpec{"hola": {Name: "hola", Port: portOf(t, app)}}

	ido, irse := context.WithCancel(context.Background())
	irse()
	h.g.appStatuses(ido) // pregunta y se va sin esperar

	var wg sync.WaitGroup
	for range 10 {
		wg.Go(func() {
			if st := h.g.appStatuses(context.Background()); len(st) != 1 || !st[0].OK || st[0].Version != "v1" {
				t.Errorf("estado: %+v", st)
			}
		})
	}
	time.Sleep(50 * time.Millisecond)
	close(soltarApp)
	wg.Wait()
	h.g.appStatuses(context.Background())
	if n := preguntas.Load(); n != 1 {
		t.Fatalf("%d preguntas a la app, quería 1", n)
	}
	h.g.estados.olvidar() // tras reiniciar una app desde el panel
	h.g.appStatuses(context.Background())
	h.g.appStatusesSince(context.Background(), 0) // la ronda de avisos
	if n := preguntas.Load(); n != 3 {
		t.Fatalf("%d preguntas, quería 3", n)
	}
}

// La ronda de avisos reutiliza la conexión con cada app y no pide nada a la que
// está caída; en cuanto vuelve, sí.
func TestRondaDeAvisosBarata(t *testing.T) {
	h, tg := avisosDe(t, "agenda", "", func(http.ResponseWriter, *http.Request) {})
	var conexiones, avisos atomic.Int32
	var caida atomic.Bool
	app := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			if caida.Load() {
				w.WriteHeader(http.StatusServiceUnavailable)
			}
			json.NewEncoder(w).Encode(map[string]string{"version": "x", "db": "ok"})
			return
		}
		avisos.Add(1)
		w.Header().Set("Transfer-Encoding", "chunked")
		json.NewEncoder(w).Encode([]appNotice{{Kind: "recordatorio", Text: "Dentista"}})
	}))
	app.Config.ConnState = func(_ net.Conn, s http.ConnState) {
		if s == http.StateNew {
			conexiones.Add(1)
		}
	}
	app.Start()
	defer app.Close()
	h.g.apps = map[string]appSpec{"agenda": {Name: "agenda", Port: portOf(t, app)}}
	now := time.Now()
	for i := range 5 {
		h.g.checkAlerts(context.Background(), now.Add(time.Duration(i)*time.Minute))
	}
	if a, c := avisos.Load(), conexiones.Load(); a != 5 || c != 1 {
		t.Fatalf("%d avisos pedidos por %d conexiones", a, c)
	}
	caida.Store(true)
	h.g.checkAlerts(context.Background(), now.Add(6*time.Minute))
	if a := avisos.Load(); a != 5 {
		t.Fatal("se piden avisos a una app caída")
	}
	caida.Store(false)
	tg.take()
	h.g.checkAlerts(context.Background(), now.Add(7*time.Minute))
	if got := tg.take(); len(got) != 1 {
		t.Fatalf("al volver la app: %q", got)
	}
}
