package llave

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"sync"
	"time"
)

const (
	// VidaReto es lo que hay para poner el dedo desde que se pide el reto.
	VidaReto = 5 * time.Minute
	// margenReloj es lo que se perdona si el reloj del móvil se corrige hacia atrás.
	margenReloj = time.Minute

	azarReto  = 16
	antesMAC  = azarReto + 8
	largoReto = antesMAC + sha256.Size

	contextoReto = "hs-llave-reto v1\x00"
)

// Retos da los retos que se firman, y dice si uno que vuelve es suyo. Un reto lleva su
// vencimiento y un HMAC, así que no se guarda al darlo: pedir muchos no gasta memoria ni
// echa a nadie. Solo se apuntan los usados. La clave es de este proceso: al reiniciar, los
// que había a medias dejan de valer.
type Retos struct {
	mu     sync.Mutex
	clave  [32]byte
	usados map[[azarReto]byte]int64 // vencimiento, en ms
	visto  int64                    // la hora más tardía que se ha visto, en ms
}

func NuevosRetos() *Retos {
	r := &Retos{}
	r.estrena()
	return r
}

// estrena cambia la clave: no vale ningún reto de los dados hasta ahora.
func (r *Retos) estrena() {
	rand.Read(r.clave[:]) // no falla: si el sistema no da azar, el proceso se para
	r.usados = map[[azarReto]byte]int64{}
}

// mira apunta la hora. Si el reloj se ha ido atrás, puede que ya se hayan olvidado retos
// usados que volverían a valer: se empieza con otra clave, y solo se pierden los que había a
// medias. Con mu tomado.
func (r *Retos) mira(t int64) {
	if r.visto-t > margenReloj.Milliseconds() {
		r.estrena()
		r.visto = t
	}
	r.visto = max(r.visto, t)
}

// Da hace un reto para uso, en base64url. uso dice para qué es y ata lo que haga falta
// (entrar; confirmar, con la sesión): al gastarlo tiene que ser el mismo.
func (r *Retos) Da(uso string, ahora time.Time) string {
	b := make([]byte, antesMAC, largoReto)
	rand.Read(b[:azarReto])
	binary.BigEndian.PutUint64(b[azarReto:], uint64(ahora.Add(VidaReto).UnixMilli()))
	r.mu.Lock()
	defer r.mu.Unlock()
	r.mira(ahora.UnixMilli())
	return base64.RawURLEncoding.EncodeToString(append(b, r.mac(b, uso)...))
}

// Gasta dice si el reto es de aquí, para ese uso, y ni ha vencido ni se ha usado. Una
// sola vez: de varias llamadas a la vez con el mismo, una dice que sí. Se llama después
// de comprobar la firma, para que solo quien tiene una llave haga apuntar algo.
func (r *Retos) Gasta(reto, uso string, ahora time.Time) bool {
	b, ok := leeB64(reto, largoReto)
	if !ok || len(b) != largoReto {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.mira(ahora.UnixMilli())
	if !hmac.Equal(b[antesMAC:], r.mac(b[:antesMAC], uso)) {
		return false
	}
	vence, t := int64(binary.BigEndian.Uint64(b[azarReto:])), ahora.UnixMilli()
	if t >= vence || vence-t > (VidaReto+margenReloj).Milliseconds() {
		return false
	}
	// Con el margen: mientras el reloj no baje más que eso, un usado se recuerda o ha vencido.
	for k, v := range r.usados {
		if v+margenReloj.Milliseconds() <= t {
			delete(r.usados, k)
		}
	}
	azar := [azarReto]byte(b)
	if _, usado := r.usados[azar]; usado {
		return false
	}
	r.usados[azar] = vence
	return true
}

// mac va sobre el azar y el vencimiento, que miden siempre lo mismo, y el uso al final:
// no hay dos maneras de repartir los bytes. Con mu tomado.
func (r *Retos) mac(b []byte, uso string) []byte {
	h := hmac.New(sha256.New, r.clave[:])
	h.Write([]byte(contextoReto))
	h.Write(b)
	h.Write([]byte(uso))
	return h.Sum(nil)
}
