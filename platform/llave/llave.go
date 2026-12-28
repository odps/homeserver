// Package llave comprueba las llaves de acceso (passkeys): lo que manda el navegador
// al dar de alta una y al entrar con ella. Es lo justo de WebAuthn
// (https://www.w3.org/TR/webauthn-3/, 7.1 y 7.2), y lo que no se entiende se rechaza.
//
// No guarda nada ni sabe de cuentas. Quien lo usa sigue este orden: LeeFirma, buscar la
// llave por Firma.ID en la cuenta Firma.Usuario, Comprueba y, lo último, Retos.Gasta.
// En un alta, LeeAlta y Gasta. La atestación no se pide ni se mira: da igual quién ha
// hecho el autenticador.
package llave

import (
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"unicode/utf8"
)

const (
	// ES256 y RS256 son los algoritmos que se admiten, con su número de COSE. Son los
	// que hay que pedir en pubKeyCredParams.
	ES256 = -7
	RS256 = -257
)

const (
	// MaxRespuesta es lo que puede medir el JSON del navegador. Con una clave RSA de
	// 4096 bits y el id más largo no llega a 8 KB.
	MaxRespuesta = 16 << 10

	maxDatos    = 4 << 10 // clientDataJSON y authenticatorData, cada uno
	maxFirma    = 512     // la de RSA de 4096 bits; la de ES256 no pasa de 72
	minID       = 16
	maxID       = 1023
	maxUsuario  = 64
	maxReto     = 64
	maxMedios   = 16
	minRSA      = 2048
	maxRSA      = 4096
	exponente   = 65537
	cabecera    = sha256.Size + 1 + 4 // hash del RP, marcas y contador
	antesDelID  = 16 + 2              // AAGUID y largo del id
	profundidad = 4                   // de las extensiones
)

// Las marcas de authenticatorData (6.1). Las otras dos están reservadas.
const (
	marcaUP = 1 << 0 // había alguien
	marcaUV = 1 << 2 // y ha demostrado quién es: huella, cara o PIN
	marcaBE = 1 << 3 // la llave se puede sincronizar
	marcaBS = 1 << 4 // y ya lo está
	marcaAT = 1 << 6 // lleva la clave nueva
	marcaED = 1 << 7 // lleva extensiones

	reservadas = 1<<1 | 1<<5
)

var (
	// ErrMala: lo que manda el navegador no vale. Los errores de este paquete lo llevan
	// siempre, con el motivo y sin ningún dato de quien entra.
	ErrMala = errors.New("la llave de acceso no vale")
	// ErrContador: la firma es buena, pero el contador no ha subido. Puede que alguien
	// haya copiado la llave.
	ErrContador = fmt.Errorf("%w: el contador no ha subido", ErrMala)
)

func mala(motivo string) error { return fmt.Errorf("%w: %s", ErrMala, motivo) }

// Llave es lo que se guarda de una llave de acceso. Nada de esto abre nada por sí solo:
// la parte privada no sale nunca del dispositivo.
type Llave struct {
	ID         []byte   `json:"id"`      // el que le puso el autenticador, 16..1023 bytes
	Publica    []byte   `json:"publica"` // SPKI en DER, hecha aquí a partir de la clave COSE
	Alg        int      `json:"alg"`     // ES256 o RS256
	Cuenta     uint32   `json:"cuenta"`  // contador de firmas; 0 en las sincronizadas
	AAGUID     string   `json:"aaguid,omitempty"`
	Sincroniza bool     `json:"sincroniza,omitempty"` // se puede copiar a otros dispositivos
	RP         string   `json:"rp"`                   // host con el que se creó
	Medios     []string `json:"medios,omitempty"`     // cómo se llega a ella (transports)
}

// Sitio es desde dónde se usa la llave: RP, el host sin puerto, y Origen, el esquema, el
// host y el puerto tal como los escribe el navegador.
type Sitio struct{ RP, Origen string }

// Alta es una llave recién creada. Vale cuando Retos.Gasta diga que sí a su Reto.
type Alta struct {
	Llave
	Reto string
}

// Firma es lo que manda el navegador al entrar. ID, Usuario y Reto los dice él: no valen
// nada hasta que Comprueba diga que sí.
type Firma struct {
	ID []byte
	// Usuario es el user.id que se le dio en el alta. Vacío si el autenticador no lo
	// guarda, y entonces no sirve para entrar sin decir quién es.
	Usuario []byte
	Reto    string

	rp         string
	sincroniza bool
	cuenta     uint32
	firmado    []byte // authenticatorData y, detrás, el SHA-256 de clientDataJSON
	firma      []byte
}

// LeeAlta lee {id, clientDataJSON, authenticatorData, transports}, en base64url sin
// relleno, con lo que da navigator.credentials.create.
func LeeAlta(respuesta []byte, s Sitio) (Alta, error) {
	campos, err := leeRespuesta(respuesta, "id", "clientDataJSON", "authenticatorData", "transports")
	if err != nil {
		return Alta{}, err
	}
	medios, err := leeMedios(campos)
	if err != nil {
		return Alta{}, err
	}
	id, ok := leeB64(campos["id"], maxID)
	if !ok {
		return Alta{}, mala("el id no se lee")
	}
	reto, _, err := leeCliente(campos, "webauthn.create", s)
	if err != nil {
		return Alta{}, err
	}
	a, _, err := leeAutenticador(campos, s)
	if err != nil {
		return Alta{}, err
	}
	if a.marcas&marcaAT == 0 {
		return Alta{}, mala("no trae la clave")
	}
	if len(a.resto) < antesDelID {
		return Alta{}, mala("la clave está cortada")
	}
	aaguid, largo, resto := a.resto[:16], int(binary.BigEndian.Uint16(a.resto[16:])), a.resto[antesDelID:]
	if largo < minID || largo > maxID {
		return Alta{}, mala("el id no mide lo que debe")
	}
	if len(resto) < largo {
		return Alta{}, mala("la clave está cortada")
	}
	if !bytes.Equal(id, resto[:largo]) {
		return Alta{}, mala("el id no es el de la clave")
	}
	publica, alg, resto, err := leeCOSE(resto[largo:])
	if err != nil {
		return Alta{}, err
	}
	if err := sinSobras(a.marcas, resto); err != nil {
		return Alta{}, err
	}
	l := Llave{
		ID: id, Publica: publica, Alg: alg, Cuenta: a.cuenta,
		Sincroniza: a.marcas&marcaBE != 0, RP: s.RP, Medios: medios,
	}
	// Todo a ceros es que no dice de qué gestor es.
	if !bytes.Equal(aaguid, make([]byte, 16)) {
		h := hex.EncodeToString(aaguid)
		l.AAGUID = h[:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
	}
	return Alta{Llave: l, Reto: reto}, nil
}

// LeeFirma lee {id, clientDataJSON, authenticatorData, signature, userHandle}, en
// base64url sin relleno, con lo que da navigator.credentials.get. userHandle puede ser
// null. No dice que la firma sea buena: eso es Comprueba.
func LeeFirma(respuesta []byte, s Sitio) (Firma, error) {
	campos, err := leeRespuesta(respuesta, "id", "clientDataJSON", "authenticatorData", "signature", "userHandle")
	if err != nil {
		return Firma{}, err
	}
	f := Firma{rp: s.RP}
	var ok bool
	if f.ID, ok = leeB64(campos["id"], maxID); !ok || len(f.ID) < minID {
		return Firma{}, mala("el id no se lee")
	}
	if f.firma, ok = leeB64(campos["signature"], maxFirma); !ok {
		return Firma{}, mala("la firma no se lee")
	}
	if u := campos["userHandle"]; u != nil && u != "" {
		if f.Usuario, ok = leeB64(u, maxUsuario); !ok {
			return Firma{}, mala("el usuario no se lee")
		}
	}
	var cliente, datos []byte
	if f.Reto, cliente, err = leeCliente(campos, "webauthn.get", s); err != nil {
		return Firma{}, err
	}
	a, datos, err := leeAutenticador(campos, s)
	if err != nil {
		return Firma{}, err
	}
	if a.marcas&marcaAT != 0 {
		return Firma{}, mala("al entrar no se manda una clave")
	}
	if err := sinSobras(a.marcas, a.resto); err != nil {
		return Firma{}, err
	}
	f.cuenta, f.sincroniza = a.cuenta, a.marcas&marcaBE != 0
	resumen := sha256.Sum256(cliente)
	f.firmado = slices.Concat(datos, resumen[:])
	return f, nil
}

// Comprueba dice si la firma es de esa llave, y devuelve el contador que hay que
// guardar. No mira de quién es la llave ni el reto.
func (f Firma) Comprueba(l Llave) (cuenta uint32, err error) {
	if len(f.ID) == 0 || !bytes.Equal(f.ID, l.ID) {
		return 0, mala("no es esa llave")
	}
	if l.RP == "" || f.rp != l.RP {
		return 0, mala("se creó con otra dirección")
	}
	// Que se pueda sincronizar es de nacimiento: si cambia, no es la misma (7.2).
	if f.sincroniza != l.Sincroniza {
		return 0, mala("ha cambiado de clase")
	}
	clave, err := x509.ParsePKIXPublicKey(l.Publica)
	if err != nil {
		return 0, mala("la clave guardada no se lee")
	}
	resumen := sha256.Sum256(f.firmado)
	buena := false
	switch k := clave.(type) {
	case *ecdsa.PublicKey:
		buena = l.Alg == ES256 && k.Curve == elliptic.P256() && ecdsa.VerifyASN1(k, resumen[:], f.firma)
	case *rsa.PublicKey:
		buena = l.Alg == RS256 && valeRSA(k) && rsa.VerifyPKCS1v15(k, crypto.SHA256, resumen[:], f.firma) == nil
	}
	if !buena {
		return 0, mala("la firma no es suya")
	}
	if (f.cuenta != 0 || l.Cuenta != 0) && f.cuenta <= l.Cuenta {
		return 0, ErrContador
	}
	return f.cuenta, nil
}

// leeRespuesta lee el JSON del navegador, que lo escribe nuestra página: no puede traer
// nada que no se espere.
func leeRespuesta(b []byte, campos ...string) (map[string]any, error) {
	if len(b) > MaxRespuesta {
		return nil, mala("es demasiado grande")
	}
	m, ok := leeObjeto(b)
	if !ok {
		return nil, mala("no se lee")
	}
	for k := range m {
		if !slices.Contains(campos, k) {
			return nil, mala("trae un campo de más")
		}
	}
	return m, nil
}

// leeObjeto lee un objeto JSON de una sola manera. encoding/json se queda con la última
// de dos claves repetidas, no distingue mayúsculas al rellenar un struct y arregla el
// UTF-8 roto; aquí las claves son exactas, y lo demás se rechaza.
func leeObjeto(b []byte) (map[string]any, bool) {
	if !utf8.Valid(b) {
		return nil, false
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	if t, err := d.Token(); err != nil || t != json.Delim('{') {
		return nil, false
	}
	m := map[string]any{}
	for d.More() {
		t, err := d.Token()
		k, ok := t.(string)
		if err != nil || !ok {
			return nil, false
		}
		if _, repetida := m[k]; repetida {
			return nil, false
		}
		var v any
		if d.Decode(&v) != nil {
			return nil, false
		}
		m[k] = v
	}
	if t, err := d.Token(); err != nil || t != json.Delim('}') {
		return nil, false
	}
	_, err := d.Token()
	return m, err == io.EOF
}

// leeB64 lee base64url sin relleno. Strict no basta: el decodificador de Go se salta los
// saltos de línea, y un mismo dato se podría escribir de muchas maneras.
func leeB64(v any, tope int) ([]byte, bool) {
	s, _ := v.(string)
	if s == "" || len(s) > base64.RawURLEncoding.EncodedLen(tope) {
		return nil, false
	}
	b, err := base64.RawURLEncoding.DecodeString(s)
	return b, err == nil && base64.RawURLEncoding.EncodeToString(b) == s
}

// leeMedios se queda con los transports conocidos (5.8.4). Uno nuevo no se guarda, pero
// tampoco impide el alta: solo son una pista para el navegador.
func leeMedios(campos map[string]any) ([]string, error) {
	v, hay := campos["transports"]
	if !hay || v == nil {
		return nil, nil
	}
	lista, ok := v.([]any)
	if !ok || len(lista) > maxMedios {
		return nil, mala("los medios no se leen")
	}
	var medios []string
	for _, v := range lista {
		m, ok := v.(string)
		if !ok {
			return nil, mala("los medios no se leen")
		}
		switch m {
		case "ble", "hybrid", "internal", "nfc", "smart-card", "usb":
			if !slices.Contains(medios, m) {
				medios = append(medios, m)
			}
		}
	}
	return medios, nil
}

// leeCliente mira clientDataJSON, lo que dice el navegador (5.8.1), y devuelve el reto y
// los bytes tal como llegaron. Puede traer claves nuevas: la norma lo avisa, y Chrome
// las pone adrede.
func leeCliente(campos map[string]any, tipo string, s Sitio) (reto string, datos []byte, err error) {
	datos, ok := leeB64(campos["clientDataJSON"], maxDatos)
	if !ok {
		return "", nil, mala("los datos del navegador no se leen")
	}
	m, ok := leeObjeto(datos)
	if !ok {
		return "", nil, mala("los datos del navegador no se leen")
	}
	if m["type"] != tipo {
		return "", nil, mala("es para otra cosa")
	}
	if s.RP == "" || s.Origen == "" || m["origin"] != s.Origen {
		return "", nil, mala("viene de otra dirección")
	}
	if v, hay := m["crossOrigin"]; hay && v != false {
		return "", nil, mala("viene de dentro de otra página")
	}
	if _, hay := m["topOrigin"]; hay {
		return "", nil, mala("viene de dentro de otra página")
	}
	if _, ok := leeB64(m["challenge"], maxReto); !ok {
		return "", nil, mala("el reto no se lee")
	}
	return m["challenge"].(string), datos, nil
}

// autenticador es authenticatorData (6.1). resto es lo que va detrás del contador.
type autenticador struct {
	marcas byte
	cuenta uint32
	resto  []byte
}

// leeAutenticador mira authenticatorData, lo que dice el dispositivo, y devuelve también
// los bytes tal como llegaron.
func leeAutenticador(campos map[string]any, s Sitio) (a autenticador, datos []byte, err error) {
	datos, ok := leeB64(campos["authenticatorData"], maxDatos)
	if !ok || len(datos) < cabecera {
		return a, nil, mala("los datos del dispositivo no se leen")
	}
	rp := sha256.Sum256([]byte(s.RP))
	if subtle.ConstantTimeCompare(datos[:sha256.Size], rp[:]) != 1 {
		return a, nil, mala("es de otra dirección")
	}
	a.marcas = datos[sha256.Size]
	a.cuenta = binary.BigEndian.Uint32(datos[sha256.Size+1:])
	a.resto = datos[cabecera:]
	switch {
	case a.marcas&reservadas != 0:
		return a, nil, mala("trae una marca que no se conoce")
	case a.marcas&marcaUP == 0:
		return a, nil, mala("no había nadie")
	case a.marcas&marcaUV == 0:
		return a, nil, mala("no ha pedido la huella, la cara ni el PIN")
	case a.marcas&marcaBS != 0 && a.marcas&marcaBE == 0:
		return a, nil, mala("dice que está sincronizada y que no se puede")
	}
	return a, datos, nil
}

// sinSobras mira lo que queda al final: nada, o las extensiones si lo dice su marca. No
// se piden, pero Chrome le pone credProtect por su cuenta a una llave USB. No se leen.
func sinSobras(marcas byte, resto []byte) error {
	if marcas&marcaED != 0 {
		if len(resto) == 0 || resto[0]>>5 != cborMapa {
			return mala("las extensiones no se leen")
		}
		var ok bool
		if resto, ok = saltaCBOR(resto, profundidad); !ok {
			return mala("las extensiones no se leen")
		}
	}
	if len(resto) != 0 {
		return mala("sobran datos")
	}
	return nil
}
