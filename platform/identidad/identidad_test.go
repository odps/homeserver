package identidad

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const clavePrueba = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

var (
	ahora = time.Date(2026, 12, 26, 18, 0, 0, 0, time.UTC)
	ana   = Quien{Aud: "agenda", Sub: "acc_x", Usr: "ana", Name: "Ana <Núñez>", Role: "admin", Via: "web",
		AMR: []string{"pwd", "otp"}, AuthTime: 1798300000}
)

func firmante(t testing.TB) *Firmante {
	f, err := NuevoFirmante()
	if err != nil {
		t.Fatal(err)
	}
	return f
}

// pasarela contesta a quien pide la clave pública. antes, si no es nil, se ejecuta con
// cada pregunta y puede contestar ella.
type pasarela struct {
	*httptest.Server
	f         atomic.Pointer[Firmante]
	preguntas atomic.Int32
}

func nuevaPasarela(t testing.TB, antes func(n int32, w http.ResponseWriter, r *http.Request) bool) *pasarela {
	p := &pasarela{}
	p.f.Store(firmante(t))
	p.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := p.preguntas.Add(1)
		if antes != nil && antes(n, w, r) {
			return
		}
		b, err := p.f.Load().Respuesta(clavePrueba, r.URL.Query().Get("n"))
		if err != nil {
			t.Error(err)
		}
		w.Write(b)
	}))
	t.Cleanup(p.Close)
	return p
}

func TestComprueba(t *testing.T) {
	p := nuevaPasarela(t, nil)
	c := NuevoComprobador(p.URL+"/", clavePrueba)
	f := p.f.Load()
	q, err := c.Comprueba(t.Context(), f.Firma(ana, ahora), "agenda", ahora)
	want := ana
	want.Iat, want.Exp = ahora.Unix(), ahora.Unix()+60
	if err != nil || !reflect.DeepEqual(q, want) {
		t.Fatalf("%+v %v", q, err)
	}

	// Hasta cuándo vale, con lo que se perdona al reloj.
	for d, ok := range map[time.Duration]bool{
		0: true, 60 * time.Second: true, 90 * time.Second: true, 91 * time.Second: false, 24 * time.Hour: false,
		-30 * time.Second: true, -31 * time.Second: false, -24 * time.Hour: false,
	} {
		if _, err := c.Comprueba(t.Context(), f.Firma(ana, ahora), "agenda", ahora.Add(d)); (err == nil) != ok || !ok && err != ErrMala {
			t.Errorf("a los %v: %v", d, err)
		}
	}

	// Firmadas de verdad, pero que no pueden valer.
	firma := func(q Quien) string {
		b, _ := json.Marshal(q)
		return junta(b, ed25519.Sign(f.privada, append([]byte(contexto), b...)))
	}
	con := func(cambia func(*Quien)) string { q := want; cambia(&q); return firma(q) }
	buena := firma(want)
	partes := strings.Split(buena, ".")
	datos, _ := b64.DecodeString(partes[1])
	for name, cab := range map[string]string{
		"de otra app":               con(func(q *Quien) { q.Aud = "gastos" }),
		"sin app":                   con(func(q *Quien) { q.Aud = "" }),
		"para un día":               con(func(q *Quien) { q.Exp += 24 * 3600 }),
		"caduca antes de hacerse":   con(func(q *Quien) { q.Exp = q.Iat - 1 }),
		"sin hora":                  con(func(q *Quien) { q.Iat, q.Exp = 0, 0 }),
		"hora negativa":             con(func(q *Quien) { q.Iat, q.Exp = -1<<63, 1<<63-1 }),
		"sin el contexto":           junta(datos, ed25519.Sign(f.privada, datos)),
		"no es JSON":                junta([]byte("hola"), ed25519.Sign(f.privada, []byte(contexto+"hola"))),
		"otros datos, misma firma":  partes[0] + "." + b64.EncodeToString([]byte(strings.Replace(string(datos), "ana", "eva", 1))) + "." + partes[2],
		"firma cortada":             buena[:len(buena)-1],
		"sin firma":                 partes[0] + "." + partes[1] + ".",
		"dos partes":                partes[0] + "." + partes[1],
		"cuatro partes":             buena + ".x",
		"otra versión":              "v2" + buena[2:],
		"vacía":                     "",
		"con espacios":              " " + buena,
		"con un salto de línea":     buena[:20] + "\n" + buena[20:],
		"con relleno":               buena + "==",
		"base64 de otra clase":      partes[0] + "." + base64.StdEncoding.EncodeToString(datos) + "." + partes[2],
		"dos seguidas, como en una": buena + ", " + buena,
		"enorme":                    "v1." + strings.Repeat("A", maxCabecera) + "." + partes[2],
	} {
		if q, err := c.Comprueba(t.Context(), cab, "agenda", ahora); err != ErrMala || !reflect.DeepEqual(q, Quien{}) {
			t.Errorf("%s: %+v %v", name, q, err)
		}
	}
	if _, err := c.Comprueba(t.Context(), con(func(q *Quien) { q.Aud = "" }), "", ahora); err != ErrMala {
		t.Errorf("sin app en ningún lado: %v", err)
	}
	if _, err := c.Comprueba(t.Context(), buena, "agenda", ahora); err != nil {
		t.Errorf("después de todo esto, la buena: %v", err)
	}
}

// En el puerto de la pasarela puede estar otra app del móvil mientras ella reinicia. Sin
// conocer la clave compartida no consigue que se crea la suya.
func TestOtroEnElPuerto(t *testing.T) {
	malo := firmante(t)
	buena := firmante(t)
	vieja, _ := buena.Respuesta(clavePrueba, strings.Repeat("ab", nonceBytes))
	for name, contesta := range map[string]func(w http.ResponseWriter, nonce string){
		"otra clave compartida": func(w http.ResponseWriter, n string) {
			b, _ := malo.Respuesta(strings.Repeat("f", 64), n)
			w.Write(b)
		},
		"su clave con la prueba de otra": func(w http.ResponseWriter, n string) {
			b, _ := buena.Respuesta(clavePrueba, n)
			var r respuesta
			json.Unmarshal(b, &r)
			r.Clave = malo.publica
			json.NewEncoder(w).Encode(r)
		},
		"una respuesta de antes": func(w http.ResponseWriter, _ string) { w.Write(vieja) },
		"sin prueba":             func(w http.ResponseWriter, _ string) { json.NewEncoder(w).Encode(respuesta{Clave: malo.publica}) },
		"redirige":               func(w http.ResponseWriter, _ string) { w.Header().Set("Location", "/"); w.WriteHeader(302) },
		"nada":                   func(http.ResponseWriter, string) {},
		"sin parar":              func(w http.ResponseWriter, _ string) { w.Write([]byte(strings.Repeat(" ", 1<<20))) },
		"error":                  func(w http.ResponseWriter, _ string) { w.WriteHeader(500) },
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { contesta(w, r.URL.Query().Get("n")) }))
		c := NuevoComprobador(srv.URL, clavePrueba)
		if _, err := c.Comprueba(t.Context(), malo.Firma(ana, ahora), "agenda", ahora); err != ErrSinClave {
			t.Errorf("%s: %v", name, err)
		}
		srv.Close()
	}
}

// Solo se pregunta a la propia máquina.
func TestSoloLoopback(t *testing.T) {
	for _, u := range []string{"http://192.0.2.1:8100", "https://ejemplo.com", "", "::"} {
		if _, err := NuevoComprobador(u, clavePrueba).trae(); err != errClave {
			t.Errorf("%q: %v", u, err)
		}
	}
}

// Una firma que no cuadra espera a un intento que empiece después de ella. La respuesta a
// uno que ya iba puede ser la de la pasarela de antes.
func TestEsperaAUnIntentoPosterior(t *testing.T) {
	enMarcha, sigue := make(chan struct{}), make(chan struct{})
	var p *pasarela
	p = nuevaPasarela(t, func(n int32, w http.ResponseWriter, r *http.Request) bool {
		if n != 1 {
			return false
		}
		b, _ := p.f.Load().Respuesta(clavePrueba, r.URL.Query().Get("n")) // la clave de antes…
		close(enMarcha)
		<-sigue // … que llega tarde
		w.Write(b)
		return true
	})
	c := NuevoComprobador(p.URL, clavePrueba)
	antes, despues := p.f.Load(), firmante(t)
	var wg sync.WaitGroup
	wg.Go(func() {
		if _, err := c.Comprueba(t.Context(), antes.Firma(ana, ahora), "agenda", ahora); err != nil {
			t.Errorf("la de antes: %v", err)
		}
	})
	<-enMarcha
	p.f.Store(despues)
	for range 20 {
		wg.Go(func() {
			if _, err := c.Comprueba(t.Context(), despues.Firma(ana, ahora), "agenda", ahora); err != nil {
				t.Errorf("la nueva: %v", err)
			}
		})
	}
	time.Sleep(100 * time.Millisecond) // que lleguen a esperar
	close(sigue)
	wg.Wait()
	if n := p.preguntas.Load(); n != 2 {
		t.Errorf("%d preguntas", n)
	}
}

// Quien mande firmas falsas no hace que se pregunte más de una vez por segundo, ni que
// falle una buena.
func TestAvalanchaDeFalsas(t *testing.T) {
	p := nuevaPasarela(t, nil)
	c := NuevoComprobador(p.URL, clavePrueba)
	falsa := firmante(t).Firma(ana, ahora)
	ctx, cancel := context.WithTimeout(t.Context(), 2500*time.Millisecond)
	defer cancel()
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			for ctx.Err() == nil {
				if _, err := c.Comprueba(ctx, falsa, "agenda", ahora); err != ErrMala && !errors.Is(err, context.DeadlineExceeded) {
					t.Errorf("la falsa: %v", err)
				}
			}
		})
	}
	for ctx.Err() == nil {
		if _, err := c.Comprueba(ctx, p.f.Load().Firma(ana, ahora), "agenda", ahora); err != nil && ctx.Err() == nil {
			t.Errorf("la buena: %v", err)
		}
		time.Sleep(time.Millisecond)
	}
	wg.Wait()
	if n := p.preguntas.Load(); n > 4 {
		t.Errorf("%d preguntas en 2,5 s", n)
	}
}

func TestRespuesta(t *testing.T) {
	f := firmante(t)
	for _, n := range []string{"", "ab", strings.Repeat("a", 33), strings.Repeat("z", 32), strings.Repeat("a", 64)} {
		if b, err := f.Respuesta(clavePrueba, n); err != errPregunta || b != nil {
			t.Errorf("%q: %v", n, err)
		}
	}
	if b, err := f.Respuesta("", strings.Repeat("a", 32)); err != ErrSinClave || b != nil {
		t.Errorf("sin clave compartida: %v", err)
	}
	b, err := f.Respuesta(clavePrueba, strings.Repeat("a", 32))
	if err != nil || strings.Contains(string(b), clavePrueba) || len(b) > maxRespuesta/2 {
		t.Errorf("%s %v", b, err)
	}
}

func TestInterna(t *testing.T) {
	const ruta = "/interno/hoy"
	h := FirmaInterna(clavePrueba, "agenda", "gastos", ruta, ahora)
	if src, err := CompruebaInterna(clavePrueba, h, "gastos", ruta, ahora); src != "agenda" || err != nil {
		t.Fatalf("%q %v", src, err)
	}
	for name, c := range map[string]struct {
		clave, cab, aud, ruta string
		at                    time.Time
	}{
		"otra app":             {clavePrueba, h, "casa", ruta, ahora},
		"otra ruta":            {clavePrueba, h, "gastos", "/interno/otra", ahora},
		"caducada":             {clavePrueba, h, "gastos", ruta, ahora.Add(91 * time.Second)},
		"futura":               {clavePrueba, h, "gastos", ruta, ahora.Add(-31 * time.Second)},
		"otra clave":           {strings.Repeat("0", 64), h, "gastos", ruta, ahora},
		"sin clave":            {"", FirmaInterna("", "agenda", "gastos", ruta, ahora), "gastos", ruta, ahora},
		"sin origen":           {clavePrueba, FirmaInterna(clavePrueba, "", "gastos", ruta, ahora), "gastos", ruta, ahora},
		"sin destino":          {clavePrueba, FirmaInterna(clavePrueba, "agenda", "", ruta, ahora), "", ruta, ahora},
		"cortada":              {clavePrueba, h[:len(h)-2], "gastos", ruta, ahora},
		"vacía":                {clavePrueba, "", "gastos", ruta, ahora},
		"la firma de personas": {clavePrueba, firmante(t).Firma(Quien{Aud: "gastos", Usr: "ana"}, ahora), "gastos", ruta, ahora},
	} {
		if src, err := CompruebaInterna(c.clave, c.cab, c.aud, c.ruta, c.at); err != ErrMala || src != "" {
			t.Errorf("%s: %q %v", name, src, err)
		}
	}
	// La clave compartida no sale de aquí, ni sirve de sello tal cual.
	if strings.Contains(h, clavePrueba) {
		t.Error("lleva la clave")
	}
}

// Lo que se acepta tiene una sola forma de escribirse, y nada de lo que llegue hace que
// entre en pánico ni que valga sin firma.
func FuzzSepara(f *testing.F) {
	fir := firmante(f)
	buena := fir.Firma(ana, ahora)
	for _, s := range []string{buena, "", "v1", "v1.", "v1..", "v1.x.y", "v1.e30.AAAA", "v2.e30.AAAA", buena + ".", buena[:40], "v1.\n.\n", "v1.A.A", "v1.AB.AB",
		FirmaInterna(clavePrueba, "a", "b", "/interno/c", ahora)} {
		f.Add(s)
	}
	pub := fir.privada.Public().(ed25519.PublicKey)
	f.Fuzz(func(t *testing.T, s string) {
		datos, firma, ok := separa(s)
		if !ok {
			return
		}
		if junta(datos, firma) != s {
			t.Errorf("%q se puede escribir de dos formas", s)
		}
		if comprueba(pub, datos, firma) && s != buena {
			t.Errorf("vale sin que la haya firmado nadie: %q", s)
		}
		if _, err := CompruebaInterna(strings.Repeat("0", 64), s, "b", "/interno/c", ahora); err == nil {
			t.Errorf("vale como interna: %q", s)
		}
	})
}

// Los datos, aunque estén bien firmados, solo valen para su app y su minuto.
func FuzzLee(f *testing.F) {
	b, _ := json.Marshal(Quien{Aud: "agenda", Usr: "ana", Role: "admin", Via: "web", Iat: ahora.Unix(), Exp: ahora.Unix() + 60})
	for _, s := range []string{string(b), "", "null", "[]", "{}", `{"aud":"agenda"}`, `{"aud":"agenda","iat":9223372036854775807,"exp":-9223372036854775808}`,
		`{"aud":"agenda","iat":1e3,"exp":1.5}`, `{"AUD":"agenda","aud":"gastos","iat":1798308000,"exp":1798308060}`, `{"aud":"agenda","amr":"pwd"}`} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, b []byte) {
		q, err := lee(b, "agenda", ahora)
		if err != nil {
			if !reflect.DeepEqual(q, Quien{}) {
				t.Errorf("da algo de lo que no vale: %+v", q)
			}
			return
		}
		if d := q.Exp - q.Iat; q.Aud != "agenda" || d < 0 || d > 60 || ahora.Unix() < q.Iat-30 || ahora.Unix() > q.Exp+30 {
			t.Errorf("vale: %+v", q)
		}
	})
}

// Lo que añade a cada petición: Firma, en la pasarela, y Comprueba, en la app.
func BenchmarkFirma(b *testing.B) {
	f := firmante(b)
	b.ReportAllocs()
	for b.Loop() {
		f.Firma(ana, ahora)
	}
}

func BenchmarkComprueba(b *testing.B) {
	p := nuevaPasarela(b, nil)
	c := NuevoComprobador(p.URL, clavePrueba)
	h := p.f.Load().Firma(ana, ahora)
	b.ReportAllocs()
	for b.Loop() {
		if _, err := c.Comprueba(b.Context(), h, "agenda", ahora); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkInterna(b *testing.B) {
	b.ReportAllocs()
	for b.Loop() {
		h := FirmaInterna(clavePrueba, "agenda", "gastos", "/interno/hoy", ahora)
		if _, err := CompruebaInterna(clavePrueba, h, "gastos", "/interno/hoy", ahora); err != nil {
			b.Fatal(err)
		}
	}
}
