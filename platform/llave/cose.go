package llave

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rsa"
	"crypto/x509"
	"encoding/binary"
	"math/big"
)

// La clave llega en COSE (RFC 9052 y 8230) y en CBOR canónico de CTAP2, que solo se puede
// escribir de una manera: el orden de los campos y sus largos son fijos. Por eso no hace
// falta un lector de CBOR: se compara con lo que tiene que haber, byte a byte.
const (
	// {1: 2 (EC2), 3: -7 (ES256), -1: 1 (P-256), -2: x de 32 bytes, -3: y de 32 bytes}
	coseEC2   = "\xa5\x01\x02\x03\x26\x20\x01\x21\x58\x20"
	coseEC2Y  = "\x22\x58\x20"
	ladoP256  = 32
	largoCOSE = len(coseEC2) + ladoP256 + len(coseEC2Y) + ladoP256

	// {1: 3 (RSA), 3: -257 (RS256), -1: n, con el largo en dos bytes, -2: 65537}
	coseRSA  = "\xa4\x01\x03\x03\x39\x01\x00\x20\x59"
	coseRSAE = "\x21\x43\x01\x00\x01"
)

// leeCOSE saca la clave pública del principio de b, y devuelve lo que va detrás.
func leeCOSE(b []byte) (publica []byte, alg int, resto []byte, err error) {
	var clave any
	switch {
	case bytes.HasPrefix(b, []byte(coseEC2)):
		if len(b) < largoCOSE {
			return nil, 0, nil, mala("la clave está cortada")
		}
		x, y := b[len(coseEC2):][:ladoP256], b[largoCOSE-ladoP256:largoCOSE]
		if string(b[len(coseEC2)+ladoP256:largoCOSE-ladoP256]) != coseEC2Y {
			return nil, 0, nil, mala("la clave no se entiende")
		}
		// 4 es «punto sin comprimir». Mira también que esté en la curva.
		k, err := ecdsa.ParseUncompressedPublicKey(elliptic.P256(), append(append([]byte{4}, x...), y...))
		if err != nil {
			return nil, 0, nil, mala("la clave no está en la curva")
		}
		clave, alg, resto = k, ES256, b[largoCOSE:]
	case bytes.HasPrefix(b, []byte(coseRSA)):
		b = b[len(coseRSA):]
		if len(b) < 2 {
			return nil, 0, nil, mala("la clave está cortada")
		}
		largo := int(binary.BigEndian.Uint16(b))
		b = b[2:]
		if len(b) < largo+len(coseRSAE) {
			return nil, 0, nil, mala("la clave está cortada")
		}
		if string(b[largo:largo+len(coseRSAE)]) != coseRSAE {
			return nil, 0, nil, mala("la clave no se entiende")
		}
		// Un cero delante sería otra manera de escribir el mismo número.
		if b[0] == 0 {
			return nil, 0, nil, mala("la clave no se entiende")
		}
		k := &rsa.PublicKey{N: new(big.Int).SetBytes(b[:largo]), E: exponente}
		if !valeRSA(k) {
			return nil, 0, nil, mala("la clave RSA no mide lo que debe")
		}
		clave, alg, resto = k, RS256, b[largo+len(coseRSAE):]
	default:
		return nil, 0, nil, mala("la clave no se entiende")
	}
	if publica, err = x509.MarshalPKIXPublicKey(clave); err != nil {
		return nil, 0, nil, mala("la clave no se entiende")
	}
	return publica, alg, resto, nil
}

func valeRSA(k *rsa.PublicKey) bool {
	bits := k.N.BitLen()
	return bits >= minRSA && bits <= maxRSA && k.N.Bit(0) == 1 && k.E == exponente
}

// Los tipos de CBOR (RFC 8949, 3.1).
const (
	cborBytes   = 2
	cborTexto   = 3
	cborLista   = 4
	cborMapa    = 5
	cborEtica   = 6
	cborSimples = 7
)

// saltaCBOR se salta un valor en CBOR canónico, y devuelve lo que va detrás. Es solo para
// saber dónde acaban las extensiones.
func saltaCBOR(b []byte, hondo int) (resto []byte, ok bool) {
	if len(b) == 0 {
		return nil, false
	}
	tipo, corto := b[0]>>5, b[0]&31
	b = b[1:]
	n := uint64(corto)
	if corto >= 24 {
		// 28 a 31 no existen o son de largo indefinido, que CTAP2 no admite.
		if corto > 27 {
			return nil, false
		}
		octetos := 1 << (corto - 24)
		if len(b) < octetos {
			return nil, false
		}
		n = 0
		for _, o := range b[:octetos] {
			n = n<<8 | uint64(o)
		}
		b = b[octetos:]
		// En canónico, un número va en los menos bytes que quepa. Los de coma flotante
		// miden lo que miden.
		if minimo := [...]uint64{24, 1 << 8, 1 << 16, 1 << 32}[corto-24]; tipo != cborSimples && n < minimo {
			return nil, false
		}
	}
	switch tipo {
	case cborBytes, cborTexto:
		if n > uint64(len(b)) {
			return nil, false
		}
		return b[n:], true
	case cborLista, cborMapa:
		// Cada valor ocupa al menos un byte: así un largo inventado no da vueltas de más.
		if hondo == 0 || n > uint64(len(b)) {
			return nil, false
		}
		if tipo == cborMapa {
			n *= 2
		}
		for range n {
			if b, ok = saltaCBOR(b, hondo-1); !ok {
				return nil, false
			}
		}
		return b, true
	case cborEtica: // CTAP2 no las admite
		return nil, false
	}
	return b, true
}
