package identidad

import (
	"crypto/hmac"
	"encoding/json"
	"time"
)

// Las llamadas entre apps (/interno/…) no llevan persona: llevan qué app llama, a cuál y
// a qué ruta. Todas conocen la clave compartida, así que esto no separa a una app tomada
// de las demás; sirve para que una llamada valga solo para lo que era y para que la clave
// deje de viajar.

type llamada struct {
	Src  string `json:"src"`
	Aud  string `json:"aud"`
	Path string `json:"path"`
	Iat  int64  `json:"iat"`
	Exp  int64  `json:"exp"`
}

// selloInterna usa una clave sacada de la compartida, no ella misma.
func selloInterna(proxyKey string, datos []byte) []byte {
	return sello(sello([]byte(proxyKey), "hs-interna"), "hs-interna v1\x00"+string(datos))
}

// FirmaInterna da la cabecera HeaderInterna para llamar de src a aud, solo en ruta.
func FirmaInterna(proxyKey, src, aud, ruta string, now time.Time) string {
	datos, _ := json.Marshal(llamada{src, aud, ruta, now.Unix(), now.Add(vida).Unix()})
	return junta(datos, selloInterna(proxyKey, datos))
}

// CompruebaInterna dice qué app hace la llamada. Si puede hacerla lo decide quien
// pregunta (la tabla de platform/app).
func CompruebaInterna(proxyKey, cabecera, aud, ruta string, now time.Time) (src string, err error) {
	datos, firma, ok := separa(cabecera)
	if !ok || proxyKey == "" || !hmac.Equal(firma, selloInterna(proxyKey, datos)) {
		return "", ErrMala
	}
	var l llamada
	if json.Unmarshal(datos, &l) != nil || l.Src == "" || l.Aud == "" || l.Aud != aud || l.Path != ruta || !vigente(l.Iat, l.Exp, now) {
		return "", ErrMala
	}
	return l.Src, nil
}
