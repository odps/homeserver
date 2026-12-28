package llave_test

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"math/big"
	"slices"
	"strings"
	"testing"

	"homeserver/platform/llave"
	"homeserver/platform/llave/llavetest"
)

var sitio = llave.Sitio{RP: "casa.example", Origen: "https://casa.example:8443"}

const cuenta = "acc_prueba"

var reto = llavetest.B64([]byte("un reto cualquiera"))

// rsaPrueba se hace una vez: es lo único lento.
var rsaPrueba = llavetest.NuevaRS256(sitio, cuenta)

func nuevaRSA() *llavetest.Llave {
	l := *rsaPrueba
	return &l
}

func alta(t *testing.T, l *llavetest.Llave) llave.Llave {
	t.Helper()
	a, err := llave.LeeAlta(l.Alta(reto), sitio)
	if err != nil {
		t.Fatal(err)
	}
	if a.Reto != reto {
		t.Fatalf("reto %q", a.Reto)
	}
	return a.Llave
}

func TestIdaYVuelta(t *testing.T) {
	for nombre, l := range map[string]*llavetest.Llave{"ES256": llavetest.NuevaES256(sitio, cuenta), "RS256": nuevaRSA()} {
		t.Run(nombre, func(t *testing.T) {
			l.Medios = []string{"internal", "hybrid", "internal", "de-mañana"}
			l.AAGUID = [16]byte{0x08, 0x98, 0x70, 0x58, 0xca, 0xdc, 0x4b, 0x81, 0xb6, 0xe1, 0x30, 0xde, 0x50, 0xdc, 0xbe, 0x96}
			l.Cuenta = 7
			g := alta(t, l)
			alg := map[string]int{"ES256": llave.ES256, "RS256": llave.RS256}[nombre]
			if !bytes.Equal(g.ID, l.ID) || g.Alg != alg || g.Cuenta != 7 || g.RP != sitio.RP || g.Sincroniza ||
				g.AAGUID != "08987058-cadc-4b81-b6e1-30de50dcbe96" || !slices.Equal(g.Medios, []string{"internal", "hybrid"}) {
				t.Fatalf("%+v", g)
			}
			spki, _ := x509.MarshalPKIXPublicKey(l.Privada.Public())
			if !bytes.Equal(g.Publica, spki) {
				t.Fatal("la clave guardada no es la suya")
			}
			// Se guarda en JSON y se vuelve a leer.
			var h llave.Llave
			if err := json.Unmarshal(llavetest.JSON(g), &h); err != nil {
				t.Fatal(err)
			}
			f, err := llave.LeeFirma(l.Firma(reto), sitio)
			if err != nil {
				t.Fatal(err)
			}
			if string(f.Usuario) != cuenta || f.Reto != reto || !bytes.Equal(f.ID, l.ID) {
				t.Fatalf("%+v", f)
			}
			if n, err := f.Comprueba(h); err != nil || n != 8 {
				t.Fatal(n, err)
			}
		})
	}
}

// Una llave sincronizada no cuenta, puede no decir el usuario y trae BE y BS.
func TestSincronizada(t *testing.T) {
	l := llavetest.NuevaES256(sitio, "")
	l.Marcas |= llavetest.BE | llavetest.BS
	g := alta(t, l)
	if !g.Sincroniza || g.AAGUID != "" {
		t.Fatalf("%+v", g)
	}
	for _, bs := range []byte{0, llavetest.BS} { // BS puede ir y venir
		l.Marcas = llavetest.UP | llavetest.UV | llavetest.BE | bs
		f, err := llave.LeeFirma(l.Firma(reto), sitio)
		if err != nil || f.Usuario != nil {
			t.Fatal(f.Usuario, err)
		}
		if n, err := f.Comprueba(g); err != nil || n != 0 {
			t.Fatal(n, err)
		}
	}
}

func motivo(t *testing.T, err error, quiere string) {
	t.Helper()
	if !errors.Is(err, llave.ErrMala) || !strings.Contains(err.Error(), quiere) {
		t.Fatalf("salió %v, y se esperaba «%s»", err, quiere)
	}
	if strings.Contains(err.Error(), cuenta) || strings.Contains(err.Error(), "example") {
		t.Fatalf("el error dice de más: %v", err)
	}
}

// pon cambia un campo de clientDataJSON; con nil, lo quita.
func pon(cliente []byte, campo string, v any) []byte {
	var m map[string]any
	if err := json.Unmarshal(cliente, &m); err != nil {
		panic(err)
	}
	if m[campo] = v; v == nil {
		delete(m, campo)
	}
	return llavetest.JSON(m)
}

func marcas(datos []byte, quita, pon byte) []byte {
	b := bytes.Clone(datos)
	b[32] = b[32]&^quita | pon
	return b
}

// Lo que comparten el alta y la firma. Todo lo demás es bueno (y la firma está hecha
// sobre lo cambiado), así que si se rechaza es por esa comprobación y no por otra.
func TestLoComun(t *testing.T) {
	type cambio = func([]byte) []byte
	igual := func(b []byte) []byte { return b }
	texto := func(de, a string) cambio {
		return func(b []byte) []byte {
			s := strings.Replace(string(b), de, a, 1)
			if s == string(b) {
				panic("no ha cambiado nada")
			}
			return []byte(s)
		}
	}
	campo := func(c string, v any) cambio { return func(b []byte) []byte { return pon(b, c, v) } }
	marca := func(quita, pon byte) cambio { return func(b []byte) []byte { return marcas(b, quita, pon) } }

	for _, c := range []struct {
		nombre         string
		cliente, datos cambio
		motivo         string // vacío: vale
	}{
		{"sin cambiar", igual, igual, ""},
		{"sin crossOrigin", campo("crossOrigin", nil), igual, ""},
		{"una clave que no se conoce", campo("other_keys_can_be_added_here", "x"), igual, ""},
		{"tipo", campo("type", "payment.get"), igual, "para otra cosa"},
		{"sin tipo", campo("type", nil), igual, "para otra cosa"},
		{"origen, otro", campo("origin", "https://otra.example:8443"), igual, "viene de otra dirección"},
		{"origen, otro puerto", campo("origin", "https://casa.example"), igual, "viene de otra dirección"},
		{"origen, http", campo("origin", "http://casa.example:8443"), igual, "viene de otra dirección"},
		{"origen, mayúsculas", campo("origin", "https://CASA.example:8443"), igual, "viene de otra dirección"},
		{"origen, con barra", campo("origin", "https://casa.example:8443/"), igual, "viene de otra dirección"},
		{"sin origen", campo("origin", nil), igual, "viene de otra dirección"},
		{"crossOrigin", campo("crossOrigin", true), igual, "dentro de otra página"},
		{"crossOrigin, texto", campo("crossOrigin", "false"), igual, "dentro de otra página"},
		{"crossOrigin, null", texto(`"crossOrigin":false`, `"crossOrigin":null`), igual, "dentro de otra página"},
		{"topOrigin", campo("topOrigin", "https://casa.example:8443"), igual, "dentro de otra página"},
		{"sin reto", campo("challenge", nil), igual, "el reto no se lee"},
		{"reto con relleno", campo("challenge", "YQ=="), igual, "el reto no se lee"},
		{"reto enorme", campo("challenge", strings.Repeat("A", 88)), igual, "el reto no se lee"},
		{"clave repetida", texto(`{`, `{"origin":"https://otra.example",`), igual, "navegador no se leen"},
		{"clave repetida, escapada", texto(`{`, `{"\u006frigin":"https://otra.example",`), igual, "navegador no se leen"},
		{"clave con mayúsculas", texto(`"origin"`, `"Origin"`), igual, "viene de otra dirección"},
		{"cliente, algo detrás", func(b []byte) []byte { return append(b, "{}"...) }, igual, "navegador no se leen"},
		{"cliente cortado", func(b []byte) []byte { return b[:len(b)-1] }, igual, "navegador no se leen"},
		{"cliente, UTF-8 roto", texto(`{`, "{\"a\":\"\xff\","), igual, "navegador no se leen"},
		{"cliente, una lista", func([]byte) []byte { return []byte("[]") }, igual, "navegador no se leen"},
		{"cliente enorme", campo("a", strings.Repeat("a", 4096)), igual, "navegador no se leen"},
		{"otro RP", igual, func(b []byte) []byte { b[0] ^= 1; return b }, "es de otra dirección"},
		{"sin UP", igual, marca(llavetest.UP, 0), "no había nadie"},
		{"sin UV", igual, marca(llavetest.UV, 0), "no ha pedido la huella"},
		{"BS sin BE", igual, marca(0, llavetest.BS), "sincronizada"},
		{"reservada 1", igual, marca(0, 1<<1), "no se conoce"},
		{"reservada 5", igual, marca(0, 1<<5), "no se conoce"},
		{"datos cortados", igual, func(b []byte) []byte { return b[:36] }, "dispositivo no se leen"},
		{"datos enormes", igual, func(b []byte) []byte { return append(b, make([]byte, 4096)...) }, "dispositivo no se leen"},
		{"sobra un byte", igual, func(b []byte) []byte { return append(b, 0xa0) }, "sobran datos"},
		{"ED sin nada", igual, marca(0, llavetest.ED), "extensiones no se leen"},
		{"credProtect", igual, extension("\xa1\x6bcredProtect\x02"), ""},
		{"extensiones, vacías", igual, extension("\xa0"), ""},
		{"extensiones, de todo", igual, extension("\xa3\x61a\x82\xf5\x41x\x61b\xa1\x20\x19\x01\x00\x61c\xfb12345678"), ""},
		{"extensiones, no es un mapa", igual, extension("\x02"), "extensiones no se leen"},
		{"extensiones, y algo más", igual, extension("\xa0\x00"), "sobran datos"},
		{"extensiones, cortadas", igual, extension("\xa1\x61a"), "extensiones no se leen"},
		{"extensiones, texto cortado", igual, extension("\xa1\x61a\x63ab"), "extensiones no se leen"},
		{"extensiones, número cortado", igual, extension("\xa1\x61a\x19\x01"), "extensiones no se leen"},
		{"extensiones, largo indefinido", igual, extension("\xbf\xff"), "extensiones no se leen"},
		{"extensiones, largo que no existe", igual, extension("\xa1\x61a\x1c" + strings.Repeat("\xff", 16)), "extensiones no se leen"},
		{"extensiones, no canónicas", igual, extension("\xa1\x61a\x18\x02"), "extensiones no se leen"},
		{"extensiones, etiqueta", igual, extension("\xa1\x61a\xc1\x02"), "extensiones no se leen"},
		{"extensiones, muy hondas", igual, extension("\xa1\x61a\x81\x81\x81\x81\x00"), "extensiones no se leen"},
		{"extensiones, largo inventado", igual, extension("\xbb\xff\xff\xff\xff\xff\xff\xff\xff\x00"), "extensiones no se leen"},
	} {
		t.Run(c.nombre, func(t *testing.T) {
			mira := func(err error) {
				t.Helper()
				if c.motivo != "" {
					motivo(t, err, c.motivo)
				} else if err != nil {
					t.Fatal(err)
				}
			}
			l := llavetest.NuevaES256(sitio, cuenta)
			g := alta(t, l)
			_, err := llave.LeeAlta(llavetest.JSON(l.RespuestaAlta(
				c.cliente(l.Cliente("webauthn.create", reto)), c.datos(l.DatosAlta()))), sitio)
			mira(err)
			f, err := llave.LeeFirma(llavetest.JSON(l.RespuestaFirma(
				c.cliente(l.Cliente("webauthn.get", reto)), c.datos(l.Datos()))), sitio)
			mira(err)
			if err == nil {
				if _, err := f.Comprueba(g); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

func extension(cbor string) func([]byte) []byte {
	return func(b []byte) []byte { return append(marcas(b, 0, llavetest.ED), cbor...) }
}

// Lo de alrededor: el JSON que escribe la página.
func TestLaRespuesta(t *testing.T) {
	l := llavetest.NuevaES256(sitio, cuenta)
	enorme := strings.Repeat("A", llave.MaxRespuesta)
	for _, c := range []struct {
		nombre, campo string
		v             any
		enAlta        string // el motivo; "-", ese campo no es del alta
		enFirma       string
	}{
		{"campo de más", "otro", 1, "campo de más", "campo de más"},
		{"id con mayúsculas", "ID", "x", "campo de más", "campo de más"},
		{"demasiado", "id", enorme, "demasiado grande", "demasiado grande"},
		{"id con relleno", "id", base64.URLEncoding.EncodeToString(l.ID), "el id no se lee", "el id no se lee"},
		{"id con salto de línea", "id", llavetest.B64(l.ID) + "\n", "el id no se lee", "el id no se lee"},
		{"id con bits de más", "id", bitsDeMas(l.ID), "el id no se lee", "el id no se lee"},
		{"id, base64 normal", "id", "++++++++++++++++++++++++", "el id no se lee", "el id no se lee"},
		{"id, un número", "id", 5, "el id no se lee", "el id no se lee"},
		{"id corto", "id", llavetest.B64(l.ID[:15]), "no es el de la clave", "el id no se lee"},
		{"id largo", "id", llavetest.B64(make([]byte, 1024)), "el id no se lee", "el id no se lee"},
		{"otro id", "id", llavetest.B64(make([]byte, 32)), "no es el de la clave", "-"},
		{"sin cliente", "clientDataJSON", nil, "navegador no se leen", "navegador no se leen"},
		{"sin datos", "authenticatorData", nil, "dispositivo no se leen", "dispositivo no se leen"},
		{"medios, un texto", "transports", "usb", "medios no se leen", "campo de más"},
		{"medios, números", "transports", []int{1}, "medios no se leen", "campo de más"},
		{"medios, muchos", "transports", make([]string, 17), "medios no se leen", "campo de más"},
		{"medios, null", "transports", nil, "", "campo de más"},
		{"sin firma", "signature", nil, "campo de más", "la firma no se lee"},
		{"firma enorme", "signature", llavetest.B64(make([]byte, 513)), "campo de más", "la firma no se lee"},
		{"usuario enorme", "userHandle", llavetest.B64(make([]byte, 65)), "campo de más", "el usuario no se lee"},
		{"usuario con relleno", "userHandle", "YQ==", "campo de más", "el usuario no se lee"},
		{"usuario, un número", "userHandle", 1, "campo de más", "el usuario no se lee"},
		{"usuario vacío", "userHandle", "", "campo de más", ""},
	} {
		t.Run(c.nombre, func(t *testing.T) {
			mira := func(err error, quiere string) {
				t.Helper()
				if quiere == "" && err != nil {
					t.Fatal(err)
				} else if quiere != "" && quiere != "-" {
					motivo(t, err, quiere)
				}
			}
			a := l.RespuestaAlta(l.Cliente("webauthn.create", reto), l.DatosAlta())
			a[c.campo] = c.v
			_, err := llave.LeeAlta(llavetest.JSON(a), sitio)
			mira(err, c.enAlta)
			f := l.RespuestaFirma(l.Cliente("webauthn.get", reto), l.Datos())
			f[c.campo] = c.v
			_, err = llave.LeeFirma(llavetest.JSON(f), sitio)
			mira(err, c.enFirma)
		})
	}

	repetida := func(b []byte) []byte { return slices.Concat([]byte(`{"id":"AAAA",`), b[1:]) }
	_, err := llave.LeeAlta(repetida(l.Alta(reto)), sitio)
	motivo(t, err, "no se lee")
	_, err = llave.LeeFirma(repetida(l.Firma(reto)), sitio)
	motivo(t, err, "no se lee")

	// Un alta no vale para entrar ni al revés, aunque lo demás esté bien.
	_, err = llave.LeeAlta(llavetest.JSON(l.RespuestaAlta(l.Cliente("webauthn.get", reto), l.DatosAlta())), sitio)
	motivo(t, err, "para otra cosa")
	_, err = llave.LeeFirma(llavetest.JSON(l.RespuestaFirma(l.Cliente("webauthn.create", reto), l.Datos())), sitio)
	motivo(t, err, "para otra cosa")
	_, err = llave.LeeFirma(llavetest.JSON(l.RespuestaFirma(l.Cliente("webauthn.get", reto), l.DatosAlta())), sitio)
	motivo(t, err, "no se manda una clave")
	_, err = llave.LeeAlta(llavetest.JSON(l.RespuestaAlta(l.Cliente("webauthn.create", reto), l.Datos())), sitio)
	motivo(t, err, "no trae la clave")

	// Sin sitio no vale nada, ni con un origen vacío a juego.
	l.Sitio = llave.Sitio{}
	_, err = llave.LeeFirma(l.Firma(reto), llave.Sitio{})
	motivo(t, err, "viene de otra dirección")
}

// bitsDeMas escribe b con los bits que sobran del último carácter a uno: base64 sin
// Strict lo lee igual.
func bitsDeMas(b []byte) string {
	s := llavetest.B64(b) // 32 bytes: sobran dos bits
	const letras = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_"
	return s[:len(s)-1] + string(letras[strings.IndexByte(letras, s[len(s)-1])|1])
}

// cose cambia la clave del alta por otra.
func cose(l *llavetest.Llave, clave []byte) []byte {
	d := l.DatosAlta()
	return llavetest.JSON(l.RespuestaAlta(l.Cliente("webauthn.create", reto),
		append(d[:len(d)-len(l.COSE())], clave...)))
}

func claveRSA(n []byte, e string) []byte {
	b := binary.BigEndian.AppendUint16([]byte("\xa4\x01\x03\x03\x39\x01\x00\x20\x59"), uint16(len(n)))
	return slices.Concat(b, n, []byte(e))
}

func TestLaClave(t *testing.T) {
	const e65537 = "\x21\x43\x01\x00\x01"
	ec, rs := llavetest.NuevaES256(sitio, cuenta), nuevaRSA()
	x := ec.COSE()
	cambia := func(b []byte, i int, v byte) []byte { b = bytes.Clone(b); b[i] = v; return b }
	n := rs.Privada.Public().(*rsa.PublicKey).N.Bytes()
	impar := func(largo int, primero byte) []byte {
		b := make([]byte, largo)
		b[0], b[largo-1] = primero, 1
		return b
	}
	p384, _ := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	p, _ := p384.PublicKey.Bytes()

	for _, c := range []struct {
		nombre string
		clave  []byte
		motivo string
	}{
		{"ES256", x, ""},
		{"RS256", rs.COSE(), ""},
		{"RSA de 4096", claveRSA(impar(512, 0x80), e65537), ""},
		{"nada", nil, "no se entiende"},
		{"fuera de la curva", cambia(x, 76, x[76]^1), "no está en la curva"},
		{"punto a ceros", slices.Concat(x[:10], make([]byte, 32), x[42:45], make([]byte, 32)), "no está en la curva"},
		{"cortada", x[:76], "cortada"},
		{"solo la cabecera", x[:10], "cortada"},
		{"otra curva", cambia(x, 6, 2), "no se entiende"},
		{"P-384", slices.Concat([]byte("\xa5\x01\x02\x03\x26\x20\x02\x21\x58\x30"), p[1:49], []byte("\x22\x58\x30"), p[49:]), "no se entiende"},
		{"ES384", cambia(x, 4, 0x27), "no se entiende"},
		{"y comprimida", cambia(x, 43, 0xf5), "no se entiende"},
		{"otro orden", slices.Concat([]byte("\xa5\x03\x26\x01\x02"), x[5:]), "no se entiende"},
		{"número largo", slices.Concat([]byte("\xa5\x18\x01"), x[2:]), "no se entiende"},
		{"mapa largo", slices.Concat([]byte("\xb8\x05"), x[1:]), "no se entiende"},
		{"un campo de más", append(cambia(x, 0, 0xa6), "\x23\x01"...), "no se entiende"},
		{"algo detrás", append(bytes.Clone(x), 0), "sobran datos"},
		{"RSA de 2047", claveRSA(impar(256, 0x7f), e65537), "no mide lo que debe"},
		{"RSA de 1024", claveRSA(impar(128, 0x80), e65537), "no mide lo que debe"},
		{"RSA de 4104", claveRSA(impar(513, 0x80), e65537), "no mide lo que debe"},
		{"RSA con un cero delante", claveRSA(append([]byte{0}, n...), e65537), "no se entiende"},
		{"RSA par", claveRSA(cambia(n, 255, n[255]&^1), e65537), "no mide lo que debe"},
		{"RSA, exponente 3", claveRSA(n, "\x21\x41\x03"), "cortada"},
		{"RSA, exponente 65539", claveRSA(n, "\x21\x43\x01\x00\x03"), "no se entiende"},
		{"RSA, exponente con cero", claveRSA(n, "\x21\x44\x00\x01\x00\x01"), "no se entiende"},
		{"RSA cortada", claveRSA(n, e65537[:4]), "cortada"},
		{"RSA sin módulo", claveRSA(n, e65537)[:9], "cortada"},
		{"PS256", slices.Concat([]byte("\xa4\x01\x03\x03\x38\x24"), rs.COSE()[7:]), "no se entiende"},
		{"RSA, algo detrás", append(rs.COSE(), 0), "sobran datos"},
	} {
		t.Run(c.nombre, func(t *testing.T) {
			_, err := llave.LeeAlta(cose(ec, c.clave), sitio)
			if c.motivo != "" {
				motivo(t, err, c.motivo)
			} else if err != nil {
				t.Fatal(err)
			}
		})
	}

	// El largo del id.
	for largo, quiere := range map[int]string{0: "el id no se lee", 15: "el id no mide", 16: "", 1023: "", 1024: "el id no se lee"} {
		l := llavetest.NuevaES256(sitio, cuenta)
		l.ID = make([]byte, largo)
		if _, err := llave.LeeAlta(l.Alta(reto), sitio); quiere != "" {
			motivo(t, err, quiere)
		} else if err != nil {
			t.Fatal(largo, err)
		}
	}
	// Y cortado antes de la clave.
	d := ec.DatosAlta()
	for _, hasta := range []int{37, 54, 60} {
		_, err := llave.LeeAlta(llavetest.JSON(ec.RespuestaAlta(ec.Cliente("webauthn.create", reto), d[:hasta])), sitio)
		motivo(t, err, "cortada")
	}
	// Dentro de los datos, un id más largo que el máximo.
	largo := bytes.Clone(d)
	binary.BigEndian.PutUint16(largo[53:], 1024)
	_, err := llave.LeeAlta(llavetest.JSON(ec.RespuestaAlta(ec.Cliente("webauthn.create", reto), append(largo, make([]byte, 1024)...))), sitio)
	motivo(t, err, "el id no mide")
}

func TestComprueba(t *testing.T) {
	ec, rs := llavetest.NuevaES256(sitio, cuenta), nuevaRSA()
	// Los tests cambian los datos ya firmados: LeeFirma los da por buenos, Comprueba no.
	lee := func(t *testing.T, m map[string]any) llave.Firma {
		t.Helper()
		f, err := llave.LeeFirma(llavetest.JSON(m), sitio)
		if err != nil {
			t.Fatal(err)
		}
		return f
	}
	for nombre, l := range map[string]*llavetest.Llave{"ES256": ec, "RS256": rs} {
		t.Run(nombre, func(t *testing.T) {
			g := alta(t, l)
			respuesta := func() map[string]any { return l.RespuestaFirma(l.Cliente("webauthn.get", reto), l.Datos()) }
			no := func(m map[string]any, g llave.Llave, quiere string) {
				t.Helper()
				n, err := lee(t, m).Comprueba(g)
				motivo(t, err, quiere)
				if n != 0 {
					t.Fatal("da un contador con un error")
				}
			}
			if _, err := lee(t, respuesta()).Comprueba(g); err != nil {
				t.Fatal(err)
			}

			m := respuesta()
			m["clientDataJSON"] = llavetest.B64(l.Cliente("webauthn.get", llavetest.B64([]byte("otro"))))
			no(m, g, "la firma no es suya")

			m = respuesta()
			d := l.Datos()
			d[36] = 9 // el contador
			m["authenticatorData"] = llavetest.B64(d)
			no(m, g, "la firma no es suya")

			m = respuesta()
			firma, _ := base64.RawURLEncoding.DecodeString(m["signature"].(string))
			m["signature"] = llavetest.B64(append(bytes.Clone(firma), 0))
			no(m, g, "la firma no es suya")
			firma[len(firma)-1] ^= 1
			m["signature"] = llavetest.B64(firma)
			no(m, g, "la firma no es suya")

			// Otra llave con el mismo id, y la misma guardada con otro algoritmo.
			otra := g
			otra.Publica = alta(t, llavetest.NuevaES256(sitio, cuenta)).Publica
			otra.Alg = llave.ES256
			no(respuesta(), otra, "la firma no es suya")
			otra = g
			otra.Alg = llave.ES256 + llave.RS256 - g.Alg
			no(respuesta(), otra, "la firma no es suya")

			otra = g
			otra.ID = make([]byte, 32)
			no(respuesta(), otra, "no es esa llave")
			otra = g
			otra.RP = "otra.example"
			no(respuesta(), otra, "otra dirección")
			otra.RP = ""
			no(respuesta(), otra, "otra dirección")
			otra = g
			otra.Sincroniza = true
			no(respuesta(), otra, "ha cambiado de clase")
			otra = g
			otra.Publica = nil
			no(respuesta(), otra, "no se lee")
		})
	}

	t.Run("contador", func(t *testing.T) {
		for _, c := range []struct {
			guardado, nuevo uint32
			vale            bool
		}{{0, 0, true}, {0, 1, true}, {1, 2, true}, {1 << 31, 1<<32 - 1, true}, {5, 5, false}, {5, 4, false}, {5, 0, false}} {
			g := alta(t, ec)
			g.Cuenta = c.guardado
			ec.Cuenta = c.nuevo
			n, err := lee(t, ec.RespuestaFirma(ec.Cliente("webauthn.get", reto), ec.Datos())).Comprueba(g)
			ec.Cuenta = 0
			if c.vale && (err != nil || n != c.nuevo) || !c.vale && !errors.Is(err, llave.ErrContador) {
				t.Errorf("%d tras %d: %d, %v", c.nuevo, c.guardado, n, err)
			}
		}
	})

	t.Run("ECDSA fuera de ASN.1", func(t *testing.T) {
		m := ec.RespuestaFirma(ec.Cliente("webauthn.get", reto), ec.Datos())
		c := sha256.Sum256(ec.Cliente("webauthn.get", reto))
		h := sha256.Sum256(append(ec.Datos(), c[:]...))
		r, s, err := ecdsa.Sign(rand.Reader, ec.Privada.(*ecdsa.PrivateKey), h[:])
		if err != nil {
			t.Fatal(err)
		}
		cruda := make([]byte, 64)
		r.FillBytes(cruda[:32])
		s.FillBytes(cruda[32:])
		m["signature"] = llavetest.B64(cruda)
		_, err = lee(t, m).Comprueba(alta(t, ec))
		motivo(t, err, "la firma no es suya")
	})

	t.Run("RSA corta guardada", func(t *testing.T) {
		// El fichero va sellado, pero una clave que no se daría de alta tampoco abre.
		g := alta(t, rs)
		corta, _ := x509.MarshalPKIXPublicKey(&rsa.PublicKey{N: new(big.Int).SetBit(big.NewInt(1), 1000, 1), E: 65537})
		g.Publica = corta
		_, err := lee(t, rs.RespuestaFirma(rs.Cliente("webauthn.get", reto), rs.Datos())).Comprueba(g)
		motivo(t, err, "la firma no es suya")
	})

	t.Run("sin leer", func(t *testing.T) {
		_, err := llave.Firma{}.Comprueba(llave.Llave{})
		motivo(t, err, "no es esa llave")
	})
}

// Lo que se lea, que no se caiga, y que lo dado por bueno sea lo que se puede guardar.
func FuzzLeeAlta(f *testing.F) {
	f.Add(llavetest.NuevaES256(sitio, cuenta).Alta(reto))
	f.Add(nuevaRSA().Alta(reto))
	f.Fuzz(func(t *testing.T, b []byte) {
		a, err := llave.LeeAlta(b, sitio)
		if err != nil {
			if !errors.Is(err, llave.ErrMala) || a.ID != nil {
				t.Fatal(err)
			}
			return
		}
		if len(a.ID) < 16 || len(a.ID) > 1023 || a.RP != sitio.RP || a.Reto == "" {
			t.Fatalf("%+v", a)
		}
		if _, err := x509.ParsePKIXPublicKey(a.Publica); err != nil {
			t.Fatal(err)
		}
	})
}

// Lo mismo, pero a authenticatorData sin pasar por el base64, para llegar al CBOR.
func FuzzLeeDatos(f *testing.F) {
	l := llavetest.NuevaES256(sitio, cuenta)
	f.Add(l.DatosAlta()[32:])
	f.Add(nuevaRSA().DatosAlta()[32:])
	f.Add(extension("\xa1\x6bcredProtect\x02")(l.DatosAlta())[32:])
	rp := sha256.Sum256([]byte(sitio.RP))
	f.Fuzz(func(t *testing.T, resto []byte) {
		datos := append(rp[:], resto...)
		if len(datos) >= 55 {
			// Con su id, para que no se quede ahí.
			if n := int(binary.BigEndian.Uint16(datos[53:])); n > 0 && n < 1024 && len(datos) >= 55+n {
				l := *l
				l.ID = datos[55 : 55+n]
				llave.LeeAlta(llavetest.JSON(l.RespuestaAlta(l.Cliente("webauthn.create", reto), datos)), sitio)
			}
		}
		llave.LeeFirma(llavetest.JSON(map[string]any{
			"id": llavetest.B64(l.ID), "clientDataJSON": llavetest.B64(l.Cliente("webauthn.get", reto)),
			"authenticatorData": llavetest.B64(datos), "signature": "AAAA",
		}), sitio)
	})
}

func FuzzLeeFirma(f *testing.F) {
	l := llavetest.NuevaES256(sitio, cuenta)
	a, err := llave.LeeAlta(l.Alta(reto), sitio)
	if err != nil {
		f.Fatal(err)
	}
	buena := l.Firma(reto)
	f.Add(buena)
	f.Add(nuevaRSA().Firma(reto))
	f.Fuzz(func(t *testing.T, b []byte) {
		fi, err := llave.LeeFirma(b, sitio)
		if err != nil {
			if !errors.Is(err, llave.ErrMala) || fi.ID != nil {
				t.Fatal(err)
			}
			return
		}
		if len(fi.ID) < 16 || fi.Reto == "" {
			t.Fatalf("%+v", fi)
		}
		fi.Comprueba(a.Llave)
	})
}
