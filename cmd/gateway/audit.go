package main

import (
	"bytes"
	"encoding/json"
	"io"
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
// la más antigua. Lee por bloques desde el final: los ficheros crecen (los de
// despliegues y red no rotan) y solo interesa la cola.
func tailJSONL[T any](path string, n int) []T {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	pos, err := f.Seek(0, io.SeekEnd)
	if err != nil {
		return nil
	}
	var out []T
	add := func(line []byte) {
		var v T
		if len(line) > 0 && json.Unmarshal(line, &v) == nil {
			out = append(out, v)
		}
	}
	var buf []byte // lo leído que aún no se ha partido en líneas
	for pos > 0 && len(out) < n {
		if len(buf) > maxLinea {
			return out
		}
		size := min(pos, bloqueJSONL)
		pos -= size
		block := make([]byte, size, int(size)+len(buf))
		if _, err := f.ReadAt(block, pos); err != nil {
			return out
		}
		buf = append(block, buf...)
		for len(out) < n {
			i := bytes.LastIndexByte(buf, '\n')
			if i < 0 {
				break
			}
			add(buf[i+1:])
			buf = buf[:i]
		}
	}
	if pos == 0 && len(out) < n {
		add(buf)
	}
	return out
}
