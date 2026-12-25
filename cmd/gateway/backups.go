package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"filippo.io/age"
)

// Copias de seguridad para sacar del móvil. Las hace el updater cada noche
// (cmd/updater/offsite.go) y el PC las recoge y las comprueba; aquí se configuran
// y se ve cómo van. En el móvil solo están las claves públicas: la que crea «release
// claves» en el PC, que se pega aquí, o una que se genera aquí y cuya privada se
// muestra una sola vez.

type backupConfig struct {
	Recipient string `json:"recipient"`
	// Recipients son las demás claves públicas: cualquiera de las privadas abre las
	// copias. Aparte porque una versión anterior solo conoce la primera.
	Recipients []string `json:"recipients,omitempty"`
	Hour       int      `json:"hour"`
	KeepDaily  int      `json:"keep_daily"`
	KeepWeekly int      `json:"keep_weekly"`
}

// Keys son todas las claves públicas.
func (c backupConfig) Keys() []string {
	var out []string
	for _, k := range append([]string{c.Recipient}, c.Recipients...) {
		if k != "" && !slices.Contains(out, k) {
			out = append(out, k)
		}
	}
	return out
}

// hybridKey dice si una clave pública es de las poscuánticas. Las de antes (age1… sin
// «pq», X25519) siguen valiendo si ya estaban puestas, pero no se pueden mezclar: age
// se niega a cifrar un mismo fichero para una de cada.
func hybridKey(k string) bool { return strings.HasPrefix(k, "age1pq1") }

// OldKeys son las claves de antes que siguen puestas.
func (c backupConfig) OldKeys() []string {
	return slices.DeleteFunc(c.Keys(), hybridKey)
}

// shortKey enseña el principio y el final de una clave pública: las poscuánticas
// tienen casi 2000 letras. «release claves» la enseña igual (cmd/release/claves.go).
func shortKey(k string) string {
	if len(k) <= 64 {
		return k
	}
	return k[:20] + "…" + k[len(k)-12:]
}

func (c *backupConfig) setKeys(keys []string) {
	c.Recipient, c.Recipients = "", nil
	if len(keys) > 0 {
		c.Recipient, c.Recipients = keys[0], keys[1:]
	}
}

// maxBackupKeys son las claves que caben: la de siempre, otra y alguna de paso.
const maxBackupKeys = 5

type backupStatus struct {
	LastTry time.Time `json:"last_try"`
	LastOK  time.Time `json:"last_ok"`
	File    string    `json:"file"`
	Size    int64     `json:"size"`
	Took    string    `json:"took"`
	Error   string    `json:"error"`
	// Warnings son lo que hay que mirar aunque la copia haya salido.
	Warnings []string `json:"warnings"`
}

type backupView struct {
	Config    backupConfig
	Status    backupStatus
	PickedUp  time.Time // última vez que el PC las recogió
	Collected time.Time // de cuándo es la última copia que tiene el PC, comprobada
	Asked     bool      // hay una copia pedida que aún no se ha hecho
	Files     []fileInfo
	// Problem dice, si pasa, que ahora mismo no hay una copia que sirva: es lo
	// primero que se ve en la sección.
	Problem string
}

// staleBackup es desde cuándo una copia recogida ya es vieja.
const staleBackup = 3 * 24 * time.Hour

// problem mira si se podría volver a levantar el servidor sin este móvil.
func (v backupView) problem(now time.Time) string {
	switch {
	case len(v.Config.Keys()) == 0:
		return "No hay copias de seguridad: falta la clave con la que cifrarlas. Si el móvil se pierde o se rompe, se pierde todo."
	case len(v.Files) == 0 && v.PickedUp.IsZero():
		return "Todavía no hay ninguna copia de seguridad. Si el móvil se pierde o se rompe, se pierde todo."
	case v.PickedUp.IsZero():
		return "Ninguna copia ha salido del móvil: si se pierde o se rompe, se pierden con él. Instala en el PC la tarea que las recoge (deploy/pc/instalar-tarea.ps1)."
	case v.Collected.Sub(now) > 24*time.Hour:
		// Hecha con el reloj del móvil adelantado: no dice de cuándo es de verdad.
		return "La última copia que ha recogido el PC tiene una fecha que aún no ha llegado, " + v.Collected.In(madrid).Format("02/01/2006") + ": no se sabe de cuándo es. Mira la hora del móvil y haz otra."
	case now.Sub(v.Collected) > staleBackup:
		return "La última copia que está a salvo en el PC es del " + v.Collected.In(madrid).Format("02/01/2006") + ". Enciéndelo con Tailscale activo y mira si las copias de cada noche fallan."
	}
	return ""
}

func (g *gateway) backupPath(p ...string) string {
	return filepath.Join(append([]string{g.srvDir}, p...)...)
}

func (g *gateway) backupConfig() backupConfig {
	c := backupConfig{Hour: 4, KeepDaily: 7, KeepWeekly: 4}
	if b, err := os.ReadFile(g.backupPath("state", "copias.json")); err == nil {
		json.Unmarshal(b, &c)
	}
	return c
}

func (g *gateway) backupView() backupView {
	v := backupView{Config: g.backupConfig()}
	if b, err := os.ReadFile(g.backupPath("state", "copias-estado.json")); err == nil {
		json.Unmarshal(b, &v.Status)
	}
	mark := g.backupPath("backups", "copias", ".recogida")
	if st, err := os.Stat(mark); err == nil {
		v.PickedUp, v.Collected = st.ModTime(), st.ModTime()
		// Dentro lleva qué copia es. El script de antes la dejaba vacía.
		if b, err := os.ReadFile(mark); err == nil {
			if t, err := time.ParseInLocation("homeserver-20060102-1504.tar.gz.age", strings.TrimSpace(string(b)), madrid); err == nil {
				v.Collected = t
			}
		}
	}
	_, err := os.Stat(g.backupPath("state", "copia-ahora"))
	v.Asked = err == nil
	files, _ := filepath.Glob(g.backupPath("backups", "copias", "homeserver-*.tar.gz.age"))
	sort.Sort(sort.Reverse(sort.StringSlice(files)))
	for _, f := range files {
		if st, err := os.Stat(f); err == nil {
			v.Files = append(v.Files, fileInfo{Name: filepath.Base(f), Size: humanBytes(st.Size()), Time: st.ModTime()})
		}
	}
	v.Problem = v.problem(g.clock())
	return v
}

// askBackup pide una copia, que el updater hace en su próxima vuelta.
func (g *gateway) askBackup() error {
	return os.WriteFile(g.backupPath("state", "copia-ahora"), nil, 0o600)
}

func (g *gateway) backupAction(w http.ResponseWriter, r *http.Request) {
	ip := clientIP(r)
	c := g.backupConfig()
	path := g.backupPath("state", "copias.json")
	switch r.FormValue("action") {
	case "generate":
		id, err := age.GenerateHybridIdentity()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		// Cambia la primera; las demás siguen, menos las de antes, que no se mezclan.
		others := c.Keys()
		if len(others) > 0 {
			others = slices.DeleteFunc(others[1:], func(k string) bool { return !hybridKey(k) })
		}
		c.setKeys(append([]string{id.Recipient().String()}, others...))
		if err := writeJSONFile(path, c); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		// Sin esperar a la noche ni a que nadie se acuerde de pedirla.
		if err := g.askBackup(); err != nil {
			g.log.Warn("pedir una copia", "err", err)
		}
		g.audit.add("copias_clave", ip, map[string]string{"publica": shortKey(c.Recipient)})
		// Sin redirección: la clave privada solo existe en esta respuesta.
		d := g.base(r)
		for _, fill := range sections {
			fill(g, r, d)
		}
		d.NewBackupKey = id.String()
		d.Flash = "Clave de las copias creada. Guarda la clave privada ahora en tu gestor de contraseñas: no se vuelve a mostrar y sin ella no se pueden abrir las copias."
		g.render(w, r, "panel.html", d)
		return
	case "add_key":
		// Al copiarla de una terminal puede venir partida en varias líneas.
		k := strings.Join(strings.Fields(r.FormValue("key")), "")
		if strings.HasPrefix(strings.ToUpper(k), "AGE-SECRET-KEY-") {
			http.Error(w, "esa es la clave privada: no la pegues en ningún sitio. Aquí va la pública, que empieza por age1pq1", http.StatusBadRequest)
			return
		}
		if _, err := age.ParseHybridRecipient(k); err != nil || !hybridKey(k) {
			http.Error(w, "no es una clave pública de las que hacen falta, que empiezan por age1pq1, o no está entera. Las que empiezan por age1 sin «pq» son de las antiguas y ya no se añaden", http.StatusBadRequest)
			return
		}
		keys := c.Keys()
		if old := c.OldKeys(); len(old) > 0 {
			// Se dice antes, no se hace sin más: las copias nuevas dejan de abrirse con
			// la clave que el usuario tiene guardada.
			if r.FormValue("replace") != "1" {
				http.Error(w, "la clave nueva no se puede usar a la vez que las antiguas: marca la casilla para sustituirlas", http.StatusBadRequest)
				return
			}
			keys = slices.DeleteFunc(keys, func(k string) bool { return !hybridKey(k) })
			for _, o := range old {
				g.audit.add("copias_clave_quitada", ip, map[string]string{"publica": shortKey(o)})
			}
			c.setKeys(keys)
		}
		if !slices.Contains(keys, k) {
			if len(keys) >= maxBackupKeys {
				http.Error(w, "hay demasiadas claves: quita alguna antes", http.StatusBadRequest)
				return
			}
			c.setKeys(append(keys, k))
		}
		g.audit.add("copias_clave", ip, map[string]string{"publica": shortKey(k)})
		if err := writeJSONFile(path, c); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		if err := g.askBackup(); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		g.back(w, r, "copia_pedida", "copias")
		return
	case "remove_key":
		keys := c.Keys()
		i := slices.Index(keys, r.FormValue("key"))
		if i < 0 || len(keys) == 1 {
			http.Error(w, "esa clave no está, o es la única que hay: sin ninguna no se hacen copias", http.StatusBadRequest)
			return
		}
		g.audit.add("copias_clave_quitada", ip, map[string]string{"publica": shortKey(keys[i])})
		c.setKeys(slices.Delete(keys, i, i+1))
	case "save":
		hour, err1 := strconv.Atoi(r.FormValue("hour"))
		daily, err2 := strconv.Atoi(r.FormValue("keep_daily"))
		weekly, err3 := strconv.Atoi(r.FormValue("keep_weekly"))
		if err := errors.Join(err1, err2, err3); err != nil || hour < 0 || hour > 23 || daily < 1 || daily > 60 || weekly < 0 || weekly > 52 {
			http.Error(w, "hora entre 0 y 23, de 1 a 60 copias diarias y de 0 a 52 semanales", http.StatusBadRequest)
			return
		}
		c.Hour, c.KeepDaily, c.KeepWeekly = hour, daily, weekly
		g.audit.add("copias_config", ip, nil)
	case "now":
		if len(c.Keys()) == 0 {
			http.Error(w, "primero crea la clave de las copias", http.StatusBadRequest)
			return
		}
		if err := g.askBackup(); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		g.audit.add("copias_ahora", ip, nil)
		g.back(w, r, "copia_pedida", "copias")
		return
	default:
		http.Error(w, "acción desconocida", http.StatusBadRequest)
		return
	}
	if err := writeJSONFile(path, c); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	g.back(w, r, "copias", "copias")
}

const (
	// margenCopias es lo que se espera antes del primer aviso de que no hay copias,
	// para dar tiempo a configurarlas.
	margenCopias = 24 * time.Hour
	claveSin     = "copias_ninguna"
)

// alertCopias avisa si falla la copia nocturna o si el PC deja de recogerlas y,
// además, una vez por semana mientras no haya una copia a salvo, sea por lo que sea:
// los otros dos avisan una vez y se callan, y quien no lo arregle ese día creería
// que está protegido.
func (g *gateway) alertCopias(c alertsConfig, s *alertsState, now time.Time, add func(kind, text string)) {
	b := g.backupView()
	b.Problem = b.problem(now)
	on := len(b.Config.Keys()) > 0
	failed, never := b.Status.Error != "", b.PickedUp.IsZero()
	s.cond("copia_fallida", on && c.Backups.Failed, failed, !failed,
		"Ha fallado la copia de seguridad: "+truncateRunes(b.Status.Error, 300), "Las copias de seguridad vuelven a funcionar.", add)

	pcDays := time.Duration(c.Backups.PCDays) * 24 * time.Hour
	warn, first, text := c.Backups.Failed, margenCopias, b.Problem
	switch {
	case !on || len(b.Files) == 0 && never:
		text += " Se arregla en el panel, en «Copias»."
	case never:
		// Las hay y no ha salido ninguna: falta la tarea del PC. Se le da el mismo
		// plazo que a un PC apagado, contado desde la más antigua.
		warn = pcDays > 0 && now.Sub(b.Files[len(b.Files)-1].Time) > pcDays
		first = 0
	default:
		warn, first = warn || pcDays > 0, semana // de lo que la ha dejado vieja ya se ha avisado
	}
	if on && failed {
		first = semana // acaba de avisar el de arriba
		text += " El último intento falló: " + truncateRunes(b.Status.Error, 200)
	}
	s.weekly(claveSin, warn && b.Problem != "", first, now, text, add)

	late := now.Sub(b.PickedUp) > pcDays
	s.cond("copias_pc", on && !never && pcDays > 0, late, !late,
		fmt.Sprintf("El PC lleva más de %d %s sin recoger las copias de seguridad (última vez: el %s). Enciéndelo con Tailscale activo.", c.Backups.PCDays, plural(c.Backups.PCDays, "día", "días"), b.PickedUp.In(madrid).Format("02/01 a las 15:04")),
		"El PC ha vuelto a recoger las copias de seguridad.", add)
}
