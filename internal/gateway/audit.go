package gateway

import (
	"bytes"
	"encoding/json"
	"io"
	"iter"
	"log/slog"
	"os"
	"sync"
	"time"
)

// audit guarda los eventos de seguridad (logins, fallos, tokens, acciones del
// panel) en un JSONL. Al pasar de maxAuditBytes rota a .1, así ocupa como
// mucho el doble.
const maxAuditBytes = 1 << 20

type auditEvent struct {
	Time   time.Time         `json:"time"`
	Event  string            `json:"event"`
	IP     string            `json:"ip,omitempty"`
	Detail map[string]string `json:"detail,omitempty"`
}

type auditLog struct {
	path string
	log  *slog.Logger
	mu   sync.Mutex
}

func (a *auditLog) add(event, ip string, detail map[string]string) {
	e := auditEvent{Time: time.Now().UTC(), Event: event, IP: ip, Detail: detail}
	a.log.Info("auditoría", "evento", event, "ip", ip, "detalle", detail)
	a.mu.Lock()
	defer a.mu.Unlock()
	if st, err := os.Stat(a.path); err == nil && st.Size() > maxAuditBytes {
		os.Rename(a.path, a.path+".1")
	}
	f, err := os.OpenFile(a.path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		a.log.Error("auditoría", "err", err)
		return
	}
	defer f.Close()
	json.NewEncoder(f).Encode(e)
}

// recent devuelve los últimos n eventos, del más nuevo al más antiguo.
func (a *auditLog) recent(n int) []auditEvent {
	a.mu.Lock()
	defer a.mu.Unlock()
	return tailJSONL[auditEvent](a.path, n)
}

const (
	bloqueJSONL = 32 << 10 // lo que se lee de cada vez
	maxLinea    = 1 << 20  // una línea más larga no es de estos ficheros
)

// tailJSONL devuelve las últimas n líneas válidas de un JSONL, de la más nueva a
// la más antigua.
func tailJSONL[T any](path string, n int) []T {
	if n <= 0 {
		return nil
	}
	var out []T
	for v := range lineasJSONL[T](path) {
		if out = append(out, v); len(out) == n {
			break
		}
	}
	return out
}

// lineasJSONL recorre las líneas válidas de un JSONL, de la más nueva a la más
// antigua, y sigue por el .1 que deja la rotación. Quien solo quiere la cola se
// para, y no se lee más.
func lineasJSONL[T any](path string) iter.Seq[T] {
	return func(yield func(T) bool) {
		f, err := os.Open(path)
		if err == nil {
			defer f.Close()
			if !delFinal(f, yield) {
				return
			}
		}
		// Sin path puede ser que lo estén rotando ahora mismo: vale el .1.
		ant, err1 := os.Open(path + ".1")
		if err1 != nil {
			return
		}
		defer ant.Close()
		if err == nil {
			a, errA := f.Stat()
			b, errB := ant.Stat()
			if errA != nil || errB != nil || os.SameFile(a, b) {
				return // lo han rotado mientras se leía: es el que ya está leído
			}
		}
		delFinal(ant, yield)
	}
}

// delFinal lee por bloques desde el final. Devuelve false si ya no hay que
// seguir.
func delFinal[T any](f *os.File, yield func(T) bool) bool {
	pos, err := f.Seek(0, io.SeekEnd)
	if err != nil {
		return false
	}
	da := func(line []byte) bool {
		var v T
		// Un apagón puede dejar ceros en vez de la última línea, y la siguiente, detrás.
		line = bytes.TrimLeft(line, "\x00")
		if len(line) == 0 || json.Unmarshal(line, &v) != nil {
			return true
		}
		return yield(v)
	}
	var buf []byte // lo leído que aún no se ha partido en líneas
	for pos > 0 {
		if len(buf) > maxLinea {
			return false
		}
		size := min(pos, bloqueJSONL)
		pos -= size
		block := make([]byte, size, int(size)+len(buf))
		if _, err := f.ReadAt(block, pos); err != nil {
			return false
		}
		buf = append(block, buf...)
		for {
			i := bytes.LastIndexByte(buf, '\n')
			if i < 0 {
				break
			}
			if !da(buf[i+1:]) {
				return false
			}
			buf = buf[:i]
		}
	}
	return da(buf)
}
