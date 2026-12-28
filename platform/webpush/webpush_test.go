package webpush

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

// secreto está en el endpoint de las pruebas: no puede salir en ningún error.
const secreto = "SECRETO-del-navegador"

func de64(t *testing.T, s string) []byte {
	t.Helper()
	b, err := b64.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// navegador hace un destino con sus claves privadas, como las que se queda el navegador.
func navegador(t *testing.T, endpoint string) (Destino, *ecdh.PrivateKey, []byte) {
	t.Helper()
	k, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	auth := make([]byte, 16)
	rand.Read(auth)
	return Destino{endpoint, b64.EncodeToString(k.PublicKey().Bytes()), b64.EncodeToString(auth)}, k, auth
}

func emisor(t *testing.T) *Emisor {
	t.Helper()
	e, err := Abre(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return e
}

type transporte func(*http.Request) (*http.Response, error)

func (f transporte) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// contesta es un servicio que responde siempre lo mismo y cuenta las peticiones.
func contesta(codigo int, cabeceras ...string) (transporte, *int) {
	n := new(int)
	return func(r *http.Request) (*http.Response, error) {
		*n++
		io.Copy(io.Discard, r.Body)
		w := httptest.NewRecorder()
		for i := 0; i < len(cabeceras); i += 2 {
			w.Header().Set(cabeceras[i], cabeceras[i+1])
		}
		w.WriteHeader(codigo)
		w.WriteString("no vale " + r.URL.String())
		resp := w.Result()
		resp.Request = r
		return resp, nil
	}, n
}

// El ejemplo del apéndice A de la RFC 8291.
func TestVectorRFC8291(t *testing.T) {
	r := receptor{auth: de64(t, "BTBZMqHH6r4Tts7J_aSIgg")}
	var err error
	if r.clave, err = ecdh.P256().NewPublicKey(de64(t, "BCVxsr7N_eNgVRqvHtD0zTZsEc6-VV-JvLexhqUzORcxaOzi6-AYWXvTBHm4bjyPjs7Vd8pZGH6SRpkNtoIAiw4")); err != nil {
		t.Fatal(err)
	}
	k, err := ecdh.P256().NewPrivateKey(de64(t, "yfWPiYE-n46HLnH0KqZOF1fJJU3MYrct3AELtAQ-oRw"))
	if err != nil {
		t.Fatal(err)
	}
	got, err := cifra(r, k, de64(t, "DGv6ra1nlYgDCS1FRnbzlw"), []byte("When I grow up, I want to be a watermelon"), 0)
	if err != nil {
		t.Fatal(err)
	}
	const want = "DGv6ra1nlYgDCS1FRnbzlwAAEABBBP4z9KsN6nGRTbVYI_c7VJSPQTBtkgcy27mlmlMoZIIgDll6e3vCYLoc" +
		"InmYWAmS6TlzAC8wEqKK6PBru3jl7A_yl95bQpu6cVPTpK4Mqgkf1CXztLVBSt2Ks3oZwbuwXPXLWyouBWLVWGNWQexSgSxsj_Qulcy4a-fN"
	if s := b64.EncodeToString(got); s != want {
		t.Errorf("sale\n%s\ny es\n%s", s, want)
	}
}

// descifra hace lo del navegador, escrito aparte de cifra.
func descifra(t *testing.T, k *ecdh.PrivateKey, auth, sobre []byte) []byte {
	t.Helper()
	sal, tam, largo := sobre[:16], binary.BigEndian.Uint32(sobre[16:20]), int(sobre[20])
	pub, cifrado := sobre[21:21+largo], sobre[21+largo:]
	if int(tam) <= len(cifrado) {
		t.Errorf("el registro declarado (%d) no es mayor que lo que va (%d)", tam, len(cifrado))
	}
	otra, err := ecdh.P256().NewPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	comun, err := k.ECDH(otra)
	if err != nil {
		t.Fatal(err)
	}
	saca := func(secreto, sal []byte, info string, n int) []byte {
		prk, err := hkdf.Extract(sha256.New, secreto, sal)
		if err != nil {
			t.Fatal(err)
		}
		b, err := hkdf.Expand(sha256.New, prk, info, n)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	ikm := saca(comun, auth, "WebPush: info\x00"+string(k.PublicKey().Bytes())+string(pub), 32)
	c, _ := aes.NewCipher(saca(ikm, sal, "Content-Encoding: aes128gcm\x00", 16))
	gcm, _ := cipher.NewGCM(c)
	claro, err := gcm.Open(nil, saca(ikm, sal, "Content-Encoding: nonce\x00", 12), cifrado, nil)
	if err != nil {
		t.Fatal(err)
	}
	claro = bytes.TrimRight(claro, "\x00")
	if len(claro) == 0 || claro[len(claro)-1] != 2 {
		t.Fatal("falta el delimitador del último registro")
	}
	return claro[:len(claro)-1]
}

// La petición entera, como la ve el servicio: el navegador la descifra, siempre mide lo
// mismo, y la firma vale con la clave pública que se le dio.
func TestManda(t *testing.T) {
	e := emisor(t)
	d, k, auth := navegador(t, "https://updates.push.services.mozilla.com:443/wpush/v2/"+secreto)
	var sobres [][]byte
	var pet *http.Request
	e.SoloTests(transporte(func(r *http.Request) (*http.Response, error) {
		b, _ := io.ReadAll(r.Body)
		sobres, pet = append(sobres, b), r
		return &http.Response{StatusCode: 201, Body: http.NoBody, Request: r}, nil
	}))
	cuerpos := []string{"", `{"v":1,"id":"a"}`, `{"v":1,"id":"a"}`, strings.Repeat("x", MaxCuerpo)}
	for i, c := range cuerpos {
		if err := e.Manda(t.Context(), d, []byte(c), Opciones{TTL: 90 * time.Minute, Urgencia: "high"}); err != nil {
			t.Fatal(err)
		}
		if got := string(descifra(t, k, auth, sobres[i])); got != c {
			t.Errorf("el navegador lee %q y era %q", got, c)
		}
		if len(sobres[i]) != len(sobres[0]) {
			t.Errorf("un cuerpo de %d mide %d, y el vacío %d", len(c), len(sobres[i]), len(sobres[0]))
		}
	}
	if bytes.Equal(sobres[1][:86], sobres[2][:86]) {
		t.Error("dos envíos con la misma sal o la misma clave")
	}
	if err := e.Manda(t.Context(), d, make([]byte, MaxCuerpo+1), Opciones{}); err == nil || len(sobres) != len(cuerpos) {
		t.Errorf("uno que no cabe: %v", err)
	}

	if pet.Method != "POST" || pet.URL.String() != d.Endpoint {
		t.Errorf("pide %s %s", pet.Method, pet.URL)
	}
	for c, want := range map[string]string{"TTL": "5400", "Urgency": "high", "Content-Encoding": "aes128gcm", "Content-Type": "application/octet-stream"} {
		if got := pet.Header.Get(c); got != want {
			t.Errorf("%s es %q y no %q", c, got, want)
		}
	}
	compruebaFirma(t, e, pet.Header.Get("Authorization"), "https://updates.push.services.mozilla.com")
}

func compruebaFirma(t *testing.T, e *Emisor, aut, origen string) {
	t.Helper()
	var jwt, clave string
	if n, _ := fmt.Sscanf(aut, "vapid t=%s k=%s", &jwt, &clave); n != 2 {
		t.Fatalf("Authorization: %q", aut)
	}
	jwt = strings.TrimSuffix(jwt, ",")
	if clave != e.Clave() || strings.Contains(clave, "=") {
		t.Errorf("k=%q y la clave es %q", clave, e.Clave())
	}
	pub, err := ecdsa.ParseUncompressedPublicKey(elliptic.P256(), de64(t, clave))
	if err != nil {
		t.Fatal(err)
	}
	p := strings.Split(jwt, ".")
	if len(p) != 3 {
		t.Fatalf("el JWT tiene %d partes", len(p))
	}
	f, h := de64(t, p[2]), sha256.Sum256([]byte(p[0]+"."+p[1]))
	if len(f) != 64 || !ecdsa.Verify(pub, h[:], new(big.Int).SetBytes(f[:32]), new(big.Int).SetBytes(f[32:])) {
		t.Error("la firma no vale con la clave pública")
	}
	var cab struct{ Typ, Alg string }
	var datos struct {
		Aud, Sub string
		Exp      int64
	}
	if err := errors.Join(json.Unmarshal(de64(t, p[0]), &cab), json.Unmarshal(de64(t, p[1]), &datos)); err != nil {
		t.Fatal(err)
	}
	if cab.Typ != "JWT" || cab.Alg != "ES256" || datos.Aud != origen || datos.Sub != "mailto:avisos@example.com" {
		t.Errorf("el JWT dice %+v %+v", cab, datos)
	}
	if q := time.Until(time.Unix(datos.Exp, 0)); q <= 0 || q > 12*time.Hour {
		t.Errorf("caduca en %v", q)
	}
}

func TestValida(t *testing.T) {
	bueno, _, _ := navegador(t, "")
	for _, u := range []string{
		"https://fcm.googleapis.com/fcm/send/" + secreto,
		"https://fcm.googleapis.com:443/wp/" + secreto,
		"https://FCM.googleapis.com/wp/" + secreto,
		"https://updates.push.services.mozilla.com/wpush/v2/" + secreto,
		"https://wns2-am3p.notify.windows.com/w/?token=" + secreto + "%2b%3d",
		"https://web.push.apple.com/" + secreto,
	} {
		d := bueno
		d.Endpoint = u
		if err := Valida(d); err != nil {
			t.Errorf("%s: %v", u, err)
		}
	}

	e := emisor(t)
	rt, n := contesta(201)
	e.SoloTests(rt)
	malo := func(d Destino) {
		t.Helper()
		for _, err := range []error{Valida(d), e.Manda(t.Context(), d, nil, Opciones{})} {
			if !errors.Is(err, ErrDestino) {
				t.Errorf("%q: %v", d.Endpoint, err)
			} else if strings.Contains(err.Error(), secreto) {
				t.Errorf("el error lleva la dirección: %v", err)
			}
		}
	}
	for _, u := range []string{
		"", secreto, "https://", "//fcm.googleapis.com/" + secreto,
		"http://fcm.googleapis.com/" + secreto,
		"https:fcm.googleapis.com/" + secreto,
		"https://fcm.googleapis.com:8443/" + secreto,
		"https://fcm.googleapis.com:80/" + secreto,
		"https://" + secreto + "@fcm.googleapis.com/",
		"https://fcm.googleapis.com@127.0.0.1/" + secreto,
		"https://fcm.googleapis.com/#" + secreto,
		"https://fcm.googleapis.com/" + secreto + "#",
		"https://127.0.0.1/" + secreto, "https://[::1]/" + secreto, "https://[::1]:443/" + secreto,
		"https://localhost/" + secreto, "https://192.168.1.1/" + secreto,
		"https://fcm.googleapis.com.example.com/" + secreto,
		"https://otro.fcm.googleapis.com/" + secreto,
		"https://xfcm.googleapis.com/" + secreto,
		"https://fcm.googleapis.com./" + secreto,
		"https://notify.windows.com/" + secreto, "https://.notify.windows.com/" + secreto,
		"https://a..notify.windows.com/" + secreto, "https://xnotify.windows.com/" + secreto,
		"https://push.apple.com/" + secreto, "https://web.push.apple.com.example.com/" + secreto,
		"https://fcm.googleapis.com/%zz" + secreto,
		"https://fcm.googleapis.com/ " + secreto, "https://fcm.googleapis.com/\n" + secreto, "https://fcm.googleapis.com/ñ" + secreto,
		"https://fcm.googleapis.com/" + secreto + strings.Repeat("a", 2<<10),
	} {
		d := bueno
		d.Endpoint = u
		malo(d)
	}

	bueno.Endpoint = "https://fcm.googleapis.com/fcm/send/" + secreto
	conRelleno := bueno
	conRelleno.P256dh += "="
	conRelleno.Auth += "=="
	if err := Valida(conRelleno); err != nil {
		t.Errorf("con el relleno de base64: %v", err)
	}
	fuera := de64(t, bueno.P256dh)
	fuera[64] ^= 1 // ya no es un punto de la curva
	for _, s := range []string{"", secreto, bueno.P256dh[:86], bueno.P256dh + "AA", bueno.P256dh[:86] + "\n", "*" + bueno.P256dh[1:],
		b64.EncodeToString(fuera), b64.EncodeToString(make([]byte, 65))} {
		d := bueno
		d.P256dh = s
		malo(d)
	}
	for _, s := range []string{"", b64.EncodeToString(make([]byte, 15)), b64.EncodeToString(make([]byte, 17)), bueno.Auth[:20] + "\r\n"} {
		d := bueno
		d.Auth = s
		malo(d)
	}
	if *n != 0 {
		t.Errorf("ha llamado %d veces con un destino que no vale", *n)
	}
	if s := fmt.Sprintf("%v %+v %#v %s", bueno, bueno, bueno, struct{ D Destino }{bueno}); strings.Contains(s, secreto) || strings.Contains(s, bueno.Auth) {
		t.Errorf("al escribirlo se ve: %s", s)
	}
}

func TestRespuestas(t *testing.T) {
	d, _, _ := navegador(t, "https://fcm.googleapis.com/fcm/send/"+secreto)
	e := emisor(t)
	manda := func(rt http.RoundTripper) error {
		t.Helper()
		e.SoloTests(rt)
		err := e.Manda(t.Context(), d, []byte("x"), Opciones{})
		for u := err; u != nil; u = errors.Unwrap(u) {
			if strings.Contains(u.Error(), secreto) {
				t.Errorf("el error lleva la dirección: %v", u)
			}
		}
		return err
	}
	for _, c := range []int{200, 201, 202} {
		if rt, _ := contesta(c); manda(rt) != nil {
			t.Errorf("%d es un error", c)
		}
	}
	for _, c := range []int{404, 410} {
		rt, _ := contesta(c)
		if err := manda(rt); !errors.Is(err, ErrBaja) {
			t.Errorf("%d: %v", c, err)
		}
	}
	var ee *ErrEspera
	for _, x := range []struct {
		codigo int
		cab    string
		hasta  time.Duration
	}{
		{429, "", 0}, {429, "120", 2 * time.Minute}, {500, "", 0}, {503, "30", 30 * time.Second}, {502, "pronto", 0},
		{429, "-5", 0}, {429, "4000000000", 24 * time.Hour}, {429, "99999999999999999999", 0},
	} {
		rt, _ := contesta(x.codigo, "Retry-After", x.cab)
		if err := manda(rt); !errors.As(err, &ee) || ee.Hasta != x.hasta {
			t.Errorf("%d con Retry-After %q: %v", x.codigo, x.cab, err)
		}
	}
	// Una redirección no se sigue, ni a un sitio de la lista: la firma no es para él.
	for _, c := range []int{301, 302, 307, 308} {
		rt, n := contesta(c, "Location", "https://updates.push.services.mozilla.com/"+secreto)
		if err := manda(rt); err == nil || errors.Is(err, ErrBaja) || errors.As(err, &ee) || *n != 1 {
			t.Errorf("%d: %v, con %d peticiones", c, err, *n)
		}
	}
	for _, c := range []int{400, 401, 403, 413} {
		rt, _ := contesta(c)
		if err := manda(rt); err == nil || errors.Is(err, ErrBaja) || errors.As(err, &ee) || !strings.Contains(err.Error(), fmt.Sprint(c)) {
			t.Errorf("%d: %v", c, err)
		}
	}
	// Sin red.
	if err := manda(transporte(func(r *http.Request) (*http.Response, error) {
		return nil, errors.New("dial " + r.URL.String())
	})); !errors.As(err, &ee) {
		t.Errorf("sin red: %v", err)
	}
	rt, n := contesta(201)
	e.SoloTests(rt)
	if err := e.Manda(t.Context(), d, nil, Opciones{Urgencia: "muchísima"}); err == nil || *n != 0 {
		t.Errorf("una urgencia que no existe: %v", err)
	}
	// Uno sin motivo, como los que hacen los tests de otros paquetes.
	if s := (&ErrEspera{Hasta: time.Minute}).Error(); s == "" {
		t.Error("sin texto")
	}
}

func TestEspera(t *testing.T) {
	ahora := time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC)
	for s, want := range map[string]time.Duration{
		"Mon, 28 Dec 2026 10:05:00 GMT": 5 * time.Minute, "Mon, 28 Dec 2026 09:00:00 GMT": 0, "Mon, 28 Dec 2099 10:05:00 GMT": maxEspera,
	} {
		if got := espera(s, ahora); got != want {
			t.Errorf("%q: %v", s, got)
		}
	}
}

func TestTTL(t *testing.T) {
	d, _, _ := navegador(t, "https://fcm.googleapis.com/fcm/send/x")
	e := emisor(t)
	var ttl, urgencia string
	e.SoloTests(transporte(func(r *http.Request) (*http.Response, error) {
		ttl, urgencia = r.Header.Get("TTL"), r.Header.Get("Urgency")
		return &http.Response{StatusCode: 201, Body: http.NoBody, Request: r}, nil
	}))
	for o, want := range map[time.Duration]string{0: "0", -time.Hour: "0", time.Hour: "3600", 365 * 24 * time.Hour: "2419200"} {
		if err := e.Manda(t.Context(), d, nil, Opciones{TTL: o}); err != nil || ttl != want || urgencia != "normal" {
			t.Errorf("%v: TTL %q, urgencia %q (%v)", o, ttl, urgencia, err)
		}
	}
}

// Un servicio que no contesta se deja a los diez segundos, y uno que contesta pero no
// acaba el cuerpo no retiene nada.
func TestLenta(t *testing.T) {
	d, _, _ := navegador(t, "https://fcm.googleapis.com/fcm/send/"+secreto)
	e := emisor(t)
	muda := transporte(func(r *http.Request) (*http.Response, error) {
		<-r.Context().Done()
		return nil, r.Context().Err()
	})
	synctest.Test(t, func(t *testing.T) {
		e.SoloTests(muda)
		antes := time.Now()
		err := e.Manda(t.Context(), d, nil, Opciones{})
		var ee *ErrEspera
		if q := time.Since(antes); !errors.As(err, &ee) || q != 10*time.Second || strings.Contains(err.Error(), secreto) {
			t.Errorf("a los %v: %v", q, err)
		}

		// Con el plazo de quien llama, más corto.
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		antes = time.Now()
		if err := e.Manda(ctx, d, nil, Opciones{}); !errors.As(err, &ee) || time.Since(antes) != time.Second {
			t.Errorf("a los %v: %v", time.Since(antes), err)
		}

		// Cancelado desde fuera no es un fallo del servicio.
		ctx, cancel = context.WithCancel(t.Context())
		time.AfterFunc(time.Second, cancel)
		if err := e.Manda(ctx, d, nil, Opciones{}); !errors.Is(err, context.Canceled) || errors.As(err, &ee) {
			t.Errorf("cancelado: %v", err)
		}

		antes = time.Now()
		pr, pw := io.Pipe()
		defer pw.Close()
		e.SoloTests(transporte(func(r *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: 201, Body: pr, Request: r, ContentLength: -1}, nil
		}))
		if err := e.Manda(t.Context(), d, nil, Opciones{}); err != nil || time.Since(antes) != 0 {
			t.Errorf("un cuerpo que no acaba: %v, a los %v", err, time.Since(antes))
		}
	})
}

// El cliente de verdad: con un nombre de la lista que resuelva a este equipo tampoco se
// conecta, y no sigue redirecciones.
func TestClienteDeVerdad(t *testing.T) {
	e := emisor(t)
	if e.cliente.Timeout != plazo || e.cliente.CheckRedirect(nil, nil) != http.ErrUseLastResponse {
		t.Error("sin plazo, o siguiendo redirecciones")
	}
	for _, u := range []string{"https://127.0.0.1/" + secreto, "https://example.com/" + secreto, "http://fcm.googleapis.com/"} {
		if _, err := e.cliente.Transport.RoundTrip(httptest.NewRequest("POST", u, nil)); err == nil {
			t.Errorf("pide %s", u)
		}
	}
	// Todo lo que admite Valida lo admite el cliente, o se quedaría sin mandar.
	for _, h := range []string{"fcm.googleapis.com", "updates.push.services.mozilla.com", "a.notify.windows.com", "a.push.apple.com"} {
		if !servicio(h) {
			t.Errorf("Valida no admite %s", h)
		}
		ctx, cancel := context.WithCancel(t.Context())
		cancel() // para que no llegue a conectarse
		_, err := e.cliente.Transport.RoundTrip(httptest.NewRequest("POST", (&url.URL{Scheme: "https", Host: h, Path: "/"}).String(), nil).WithContext(ctx))
		if !errors.Is(err, context.Canceled) {
			t.Errorf("el cliente no admite %s: %v", h, err)
		}
	}
}

func TestClave(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "env")
	path := filepath.Join(dir, "vapid.key")
	// Varios a la vez en el primer arranque: una sola clave.
	claves := make([]string, 8)
	var wg sync.WaitGroup
	for i := range claves {
		wg.Go(func() {
			e, err := Abre(dir)
			if err != nil {
				t.Error(err)
				return
			}
			claves[i] = e.Clave()
		})
	}
	wg.Wait()
	for _, c := range claves {
		if c == "" || c != claves[0] {
			t.Fatal("dos claves distintas")
		}
	}
	if pub := de64(t, claves[0]); len(pub) != 65 || pub[0] != 4 {
		t.Errorf("la pública mide %d", len(pub))
	}
	if i, err := os.Stat(path); err != nil {
		t.Fatal(err)
	} else if runtime.GOOS != "windows" && i.Mode().Perm() != 0o600 {
		t.Errorf("con permisos %v", i.Mode())
	}

	buena, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	cambiada := bytes.Clone(buena)
	if i := bytes.IndexByte(buena, '\n') + 60; cambiada[i] == 'A' { // dentro de la privada
		cambiada[i] = 'B'
	} else {
		cambiada[i] = 'A'
	}
	for nombre, b := range map[string][]byte{"vacía": {}, "a medias": buena[:len(buena)/2], "basura": []byte("hola"), "ceros": make([]byte, len(buena)), "una letra cambiada": cambiada} {
		if err := os.WriteFile(path, b, 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := Abre(dir); err == nil {
			t.Errorf("%s: la da por buena", nombre)
		}
		if despues, _ := os.ReadFile(path); !bytes.Equal(despues, b) {
			t.Errorf("%s: la ha cambiado", nombre)
		}
	}
	if err := os.WriteFile(path, buena, 0o600); err != nil {
		t.Fatal(err)
	}
	if e, err := Abre(dir); err != nil || e.Clave() != claves[0] {
		t.Errorf("la restaurada no vale: %v", err)
	}
}

// Fuera de los tests nadie cambia a dónde van las peticiones.
func TestNadieUsaSoloTests(t *testing.T) {
	raiz := filepath.Join("..", "..")
	err := filepath.WalkDir(raiz, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if n := d.Name(); p != raiz && (strings.HasPrefix(n, ".") || n == "node_modules") {
				return fs.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
			return nil
		}
		b, err := os.ReadFile(p)
		if err == nil && bytes.Contains(b, []byte(".SoloTests(")) {
			t.Errorf("%s usa SoloTests", p)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}
