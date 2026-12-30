package gateway

import (
	"bytes"
	"encoding/json"
	"io"
	"iter"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// La auditoría son dos ficheros JSONL. En audit.jsonl va lo que solo puede provocar quien
// tiene una credencial, o la consola, y todo lo que da un aviso (alerta_seguridad.go). Lo
// que puede provocar cualquiera desde fuera va aparte y agrupado: una avalancha no puede
// borrar la historia. Al pasar de maxAuditBytes cada uno rota a .1, así que ocupa como
// mucho el doble, y lo viejo se borra (repaso).
const (
	maxAuditBytes = 1 << 20
	auditDias     = 180 * 24 * time.Hour
	fallosDias    = 90 * 24 * time.Hour
	auditFallos   = "audit-fallos.jsonl"

	ventanaFallos = 10 * time.Minute
	maxGrupos     = 200
)

type auditEvent struct {
	Time   time.Time         `json:"time"`
	Event  string            `json:"event"`
	IP     string            `json:"ip,omitempty"`
	Detail map[string]string `json:"detail,omitempty"`
}

// repetibles son los que una cuenta puede repetir sin límite y sin dar ninguna contraseña:
// se agrupan también, pero se quedan en audit.jsonl.
var repetibles = map[string]bool{"app_nombre": true, "app_sesiones_cerradas": true, "push_alta": true, "push_baja": true,
	"confirmar_apps_puesto": true, "confirmar_apps_quitado": true}

// repetible: con una llave de acceso, o desde la app, también se entra sin esperar a otro código.
func repetible(evento string, detalle map[string]string) bool {
	return repetibles[evento] || detalle["factor"] == amrLlave || detalle["factor"] == amrMovil
}

// deFuera son los eventos que puede provocar cualquiera.
var deFuera = map[string]bool{
	"login_fallido": true, "login_bloqueado": true, "app_login_fallido": true, "app_login_bloqueado": true,
	"codigo_fallido": true, "codigo_bloqueado": true, "confirmacion_fallida": true, "token_rechazado": true,
	"llave_fallida": true, "llave_bloqueada": true, "movil_fallido": true,
}

type auditLog struct {
	path string
	log  *slog.Logger
	now  func() time.Time // sustituible en los tests

	mu     sync.Mutex
	grupos map[string]*grupoFallos // los de fuera
	suyos  map[string]*grupoFallos // los repetibles: aparte, que los de fuera no les quiten el sitio
	mirado time.Time               // la última vez que se buscó lo viejo
}

// grupoFallos es algo que se repite: lo primero se escribe ya, y lo demás solo se cuenta.
type grupoFallos struct {
	auditEvent           // el primero
	path       string    // en qué fichero va
	mas        int       // los que han venido después
	hasta      time.Time // cuándo se cierra
}

func (a *auditLog) ahora() time.Time {
	if a.now != nil {
		return a.now().UTC()
	}
	return time.Now().UTC()
}

func (a *auditLog) fallos() string { return filepath.Join(filepath.Dir(a.path), auditFallos) }

func (a *auditLog) add(evento, ip string, detalle map[string]string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	// Con la hora de escribirlo: quien busca lo nuevo (alertSecurity) para en lo viejo.
	e := auditEvent{Time: a.ahora(), Event: evento, IP: ip, Detail: detalle}
	if !deFuera[evento] && !repetible(evento, detalle) {
		a.escribe(a.path, e)
		return
	}
	if a.grupos == nil {
		a.grupos, a.suyos = map[string]*grupoFallos{}, map[string]*grupoFallos{}
	}
	path, grupos := a.path, a.suyos
	if deFuera[evento] {
		path, grupos = a.fallos(), a.grupos
	}
	a.cierra(e.Time, false)
	clave := strings.Join([]string{evento, ipKey(ip), detalle["usuario"], detalle["token"], detalle["motivo"]}, "|")
	if _, ok := grupos[clave]; !ok && len(grupos) >= maxGrupos {
		clave, e.IP, e.Detail = "resto", "", map[string]string{"motivo": "demasiados a la vez"}
		if repetible(evento, detalle) { // una cuenta desde muchas redes: que se sepa cuál
			clave, e.Detail["usuario"] = strings.Join([]string{clave, evento, detalle["usuario"]}, "|"), detalle["usuario"]
		}
	}
	if g, ok := grupos[clave]; ok {
		g.mas++
		return
	}
	grupos[clave] = &grupoFallos{auditEvent: e, path: path, hasta: e.Time.Add(ventanaFallos)}
	a.escribe(path, e)
}

// cierra escribe cuántas veces se ha repetido lo de cada grupo cuya ventana ha acabado; con
// todos, los que haya. Con a.mu tomado.
func (a *auditLog) cierra(now time.Time, todos bool) {
	for _, grupos := range []map[string]*grupoFallos{a.grupos, a.suyos} {
		for clave, g := range grupos {
			// También si el reloj ha saltado atrás: si no, no se cerraría en mucho tiempo.
			if !todos && now.Before(g.hasta) && !now.Before(g.Time) {
				continue
			}
			delete(grupos, clave)
			if g.mas == 0 {
				continue
			}
			e := g.auditEvent
			e.Detail = maps.Clone(e.Detail)
			if e.Detail == nil {
				e.Detail = map[string]string{}
			}
			e.Detail["veces"], e.Detail["desde"] = strconv.Itoa(g.mas), g.Time.Format(time.RFC3339)
			e.Time = now
			a.escribe(g.path, e)
		}
	}
}

// parar apunta lo que quede por contar.
func (a *auditLog) parar() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.cierra(a.ahora(), true)
}

// escribe añade una línea, y lo mismo en el log. Con a.mu tomado.
func (a *auditLog) escribe(path string, e auditEvent) {
	a.log.Info("auditoría", "evento", e.Event, "ip", e.IP, "detalle", e.Detail)
	if st, err := os.Stat(path); err == nil && st.Size() > maxAuditBytes {
		rota(path)
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		a.log.Error("auditoría", "err", err)
		return
	}
	defer f.Close()
	json.NewEncoder(f).Encode(e)
}

func rota(path string) { os.Rename(path, path+".1") }

// repaso cierra los grupos que toque y, una vez al día, quita lo que ha cumplido su
// plazo: un fichero cuya primera línea lo ha cumplido rota, y uno ya rotado se borra
// cuando lo cumple la última.
func (a *auditLog) repaso(now time.Time) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.cierra(a.ahora(), false)
	if d := now.Sub(a.mirado); d >= 0 && d < 24*time.Hour {
		return
	}
	a.mirado = now
	for path, plazo := range map[string]time.Duration{a.path: auditDias, a.fallos(): fallosDias} {
		var ultima time.Time
		for e := range lineasDe[auditEvent](path + ".1") {
			ultima = e.Time
			break
		}
		if !ultima.IsZero() && now.Sub(ultima) >= plazo {
			os.Remove(path + ".1") // ya cerrado: Windows no borra lo que está abierto
		}
		if t, ok := primeraLinea(path); ok && now.Sub(t) >= plazo {
			rota(path)
		}
	}
}

// primeraLinea es la fecha de la primera línea que se entiende, entre las primeras.
func primeraLinea(path string) (time.Time, bool) {
	f, err := os.Open(path)
	if err != nil {
		return time.Time{}, false
	}
	defer f.Close()
	b := make([]byte, bloqueJSONL)
	n, _ := io.ReadFull(f, b)
	for line := range bytes.Lines(b[:n]) {
		var e auditEvent
		if json.Unmarshal(bytes.TrimLeft(line, "\x00"), &e) == nil && !e.Time.IsZero() {
			return e.Time, true
		}
	}
	return time.Time{}, false
}

// recientes da los últimos n eventos de los dos ficheros, del más nuevo al más antiguo.
func (a *auditLog) recientes(n int) []auditEvent {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := append(tailJSONL[auditEvent](a.path, n), tailJSONL[auditEvent](a.fallos(), n)...)
	slices.SortStableFunc(out, func(x, y auditEvent) int { return y.Time.Compare(x.Time) })
	return out[:min(n, len(out))]
}

// categoria es de qué trata un evento, para enseñarlos por grupos. No se guarda.
func categoria(evento string) string {
	switch {
	case deFuera[evento], textoSeguridad(evento) != "", strings.HasPrefix(evento, "token_"), strings.HasPrefix(evento, "sesion"), strings.HasPrefix(evento, "movil"),
		evento == "login", evento == "logout", evento == "app_login", evento == "app_logout", strings.HasPrefix(evento, "confirma"), evento == "app_sesiones_cerradas":
		return "Seguridad"
	case strings.HasPrefix(evento, "usuario_"), strings.HasPrefix(evento, "app_"), strings.HasPrefix(evento, "push_"):
		return "Cuentas"
	}
	return "Servidor"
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

// lineasDe son las de un fichero solo, sin seguir por su .1.
func lineasDe[T any](path string) iter.Seq[T] {
	return func(yield func(T) bool) {
		if f, err := os.Open(path); err == nil {
			defer f.Close()
			delFinal(f, yield)
		}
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
