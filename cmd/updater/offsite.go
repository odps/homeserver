package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"filippo.io/age"
	"github.com/jackc/pgx/v5"

	"homeserver/cmd/copias/formato"
)

// Copias completas para sacar del móvil: base de datos entera (pg_dump),
// ficheros de las apps, estado, entornos y el nodo de Tailscale, en un tar.gz
// cifrado con age, y los libros aparte (offsite_libros.go). El formato está en
// cmd/copias/formato. Se cifran para una o varias claves públicas; las privadas
// no están en el móvil: quien lo robe no puede leer las copias. El PC las recoge
// por SSH y las comprueba (deploy/pc/recoger-copias.ps1), y deja una marca.
//
//	state/copias.json         configuración (la escribe el panel)
//	state/copias-estado.json  resultado de la última copia (lo lee el panel)
//	state/copia-ahora         si existe, se hace una copia en la próxima vuelta
//	backups/copias/           las copias, sus índices, objetos/ y objetos.json;
//	                          .recogida es la marca del PC
//
// Antes de cifrar se comprueba lo hecho (nivel 1): pg_restore entiende el volcado
// y están en él todas las tablas, contadas en la misma instantánea.

type offsiteConfig struct {
	// Recipient es la primera clave pública (age1pq1…) y Recipients, las demás. Se
	// puede abrir la copia con cualquiera de las privadas. Van en dos campos porque
	// una versión anterior solo conoce el primero.
	Recipient  string   `json:"recipient"`
	Recipients []string `json:"recipients,omitempty"`
	Hour       int      `json:"hour"` // hora (Madrid) a partir de la que se hace la del día
	KeepDaily  int      `json:"keep_daily"`
	KeepWeekly int      `json:"keep_weekly"`
}

type offsiteStatus struct {
	LastTry time.Time `json:"last_try"`
	LastOK  time.Time `json:"last_ok"`
	File    string    `json:"file,omitempty"`
	Size    int64     `json:"size,omitempty"`
	Took    string    `json:"took,omitempty"`
	Error   string    `json:"error,omitempty"`
	// Warnings son lo que hay que mirar aunque la copia haya salido.
	Warnings []string `json:"warnings,omitempty"`
}

var madrid = func() *time.Location {
	if l, err := time.LoadLocation("Europe/Madrid"); err == nil {
		return l
	}
	return time.FixedZone("CET", 3600)
}()

func (u *updater) offsiteConfig() (offsiteConfig, bool) {
	c := offsiteConfig{Hour: 4, KeepDaily: 7, KeepWeekly: 4}
	b, err := os.ReadFile(u.path("state", "copias.json"))
	if err != nil || json.Unmarshal(b, &c) != nil || len(c.keys()) == 0 {
		return c, false
	}
	return c, true
}

// keys son todas las claves públicas, sin repetir y en orden.
func (c offsiteConfig) keys() []string {
	var out []string
	for _, k := range append([]string{c.Recipient}, c.Recipients...) {
		if k = strings.TrimSpace(k); k != "" {
			out = append(out, k)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// recipients son las claves para las que se cifra. Con una mal escrita se sigue
// con las demás y se avisa: sin copia se está peor. Sin ninguna, es un error.
//
// Las poscuánticas (age1pq1…) y las de antes (age1…, X25519) no se pueden usar en el
// mismo fichero: age se niega, porque quien rompiera la de antes lo abriría igual. El
// panel no deja juntarlas, pero pueden acabar así tras volver a una versión anterior.
// Entonces mandan las poscuánticas, y se avisa.
func (c offsiteConfig) recipients() ([]age.Recipient, []string, error) {
	var hybrid, classic []age.Recipient
	var warnings []string
	var errs []error
	for i, k := range c.keys() {
		if r, err := age.ParseHybridRecipient(k); err == nil {
			hybrid = append(hybrid, r)
			continue
		}
		//lint:ignore SA1019 la clave que ya estaba puesta tiene que seguir valiendo: sin ella no habría copias
		if r, err := age.ParseX25519Recipient(k); err == nil {
			classic = append(classic, r)
			continue
		}
		// Sin el error de age, que repite la clave entera (la nueva tiene casi 2000 letras).
		errs = append(errs, fmt.Errorf("la clave pública %d (%.12s…) no es válida", i+1, k))
		warnings = append(warnings, fmt.Sprintf("Una de las claves públicas (%.12s…) no es válida y con ella no se podrá abrir la copia.", k))
	}
	switch {
	case len(hybrid) > 0 && len(classic) > 0:
		warnings = append(warnings, "Hay claves públicas de las antiguas junto a las nuevas (age1pq1…) y no se pueden usar a la vez: la copia solo se abre con las nuevas. Quita las antiguas de la lista.")
		return hybrid, warnings, nil
	case len(hybrid) > 0:
		return hybrid, warnings, nil
	case len(classic) > 0:
		return classic, warnings, nil
	}
	return nil, nil, errors.Join(errs...)
}

func (u *updater) offsiteStatus() offsiteStatus {
	var s offsiteStatus
	if b, err := os.ReadFile(u.path("state", "copias-estado.json")); err == nil {
		json.Unmarshal(b, &s)
	}
	return s
}

// maybeOffsite hace la copia del día si toca (o si se ha pedido desde el
// panel). Tras un fallo espera media hora antes de reintentar.
func (u *updater) maybeOffsite(ctx context.Context, now time.Time) {
	// Lo que dejó a medias una copia si mataron el proceso: el volcado es la base
	// entera en claro.
	u.cleanOffsite()
	c, ok := u.offsiteConfig()
	if !ok {
		return
	}
	s := u.offsiteStatus()
	_, err := os.Stat(u.path("state", "copia-ahora"))
	asked := err == nil
	local := now.In(madrid)
	due := local.Hour() >= c.Hour && s.LastOK.In(madrid).Format("2006-01-02") != local.Format("2006-01-02") &&
		(now.Sub(s.LastTry) > 30*time.Minute || s.LastTry.After(now)) // del futuro: el reloj iba mal
	if !asked && !due {
		return
	}
	os.Remove(u.path("state", "copia-ahora"))
	s.LastTry = now
	start := time.Now()
	file, size, warnings, err := u.offsite(ctx, c, now)
	if err != nil {
		s.Error = err.Error()
		u.log.Error("copia", "err", err)
	} else {
		s.LastOK, s.File, s.Size, s.Error, s.Warnings = now, filepath.Base(file), size, "", warnings
		s.Took = time.Since(start).Round(time.Second).String()
		u.log.Info("copia hecha", "fichero", s.File, "bytes", size, "tardó", s.Took)
		u.pruneOffsite(c)
	}
	b, _ := json.MarshalIndent(s, "", "  ")
	writeFile(u.path("state", "copias-estado.json"), string(b), 0o600)
}

// cleanOffsite borra los temporales. Las copias se hacen en este mismo hilo: si
// hay alguno, nadie lo está escribiendo.
func (u *updater) cleanOffsite() {
	for _, p := range []string{".*.tmp", "*.tmp", formato.DirObjetos + "/*.tmp"} {
		files, _ := filepath.Glob(u.path("backups", "copias", filepath.FromSlash(p)))
		for _, f := range files {
			os.Remove(f)
		}
	}
}

// offsite hace la copia y devuelve su ruta, su tamaño y los avisos.
func (u *updater) offsite(ctx context.Context, c offsiteConfig, now time.Time) (string, int64, []string, error) {
	fail := func(err error) (string, int64, []string, error) { return "", 0, nil, err }
	rcpts, warnings, err := c.recipients()
	if err != nil {
		return fail(err)
	}
	dir := u.path("backups", "copias")
	if err := os.MkdirAll(filepath.Join(dir, formato.DirObjetos), 0o700); err != nil {
		return fail(err)
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Minute)
	defer cancel()
	dump, roles := filepath.Join(dir, "."+formato.NombreDump+".tmp"), filepath.Join(dir, "."+formato.NombreRoles+".tmp")
	defer os.Remove(dump)
	defer os.Remove(roles)
	tables, err := u.dumpAll(ctx, dump, roles)
	if err != nil {
		return fail(err)
	}
	books, bookWarnings, err := u.sealBooks(ctx, rcpts)
	if err != nil {
		return fail(fmt.Errorf("libros: %w", err))
	}
	warnings = append(warnings, bookWarnings...)

	final := filepath.Join(dir, formato.Prefijo+now.In(madrid).Format("20060102-1504")+formato.Sufijo)
	tmp := final + ".tmp"
	defer os.Remove(tmp)
	sum, err := sealFile(tmp, rcpts, func(w io.Writer) error {
		return writeArchive(ctx, w, archive{srv: u.cfg.SrvDir, dump: dump, roles: roles, tables: tables, books: books, now: now})
	})
	if err != nil {
		return fail(err)
	}
	// El índice, antes que la copia: así no hay copia nueva sin él, que pasaría por
	// una de las de antes y se quedaría sin sus libros.
	index := formato.Indice{Formato: formato.Formato, Archivo: filepath.Base(final), Creada: now.UTC(), Suma: sum, Objetos: []formato.Objeto{}}
	for _, b := range books {
		index.Objetos = append(index.Objetos, b.Objeto)
	}
	if err := writeJSON(formato.RutaIndice(final), index); err != nil {
		return fail(err)
	}
	return final, sum.Tamano, warnings, os.Rename(tmp, final)
}

// dumpAll vuelca la base y los roles, cuenta las filas de cada tabla en la misma
// instantánea que ve pg_dump y comprueba que pg_restore entiende el volcado y
// están todas.
func (u *updater) dumpAll(ctx context.Context, dump, roles string) (map[string]int64, error) {
	conn, err := pgx.Connect(ctx, u.cfg.AdminDSN)
	if err != nil {
		return nil, fmt.Errorf("contar las tablas: %w", err)
	}
	defer conn.Close(context.WithoutCancel(ctx))
	tx, err := conn.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	// Mientras trabaja pg_dump, esta transacción está quieta: sin ella no hay
	// instantánea.
	if _, err := tx.Exec(ctx, "SET LOCAL idle_in_transaction_session_timeout = 0; SET LOCAL statement_timeout = 0"); err != nil {
		return nil, err
	}
	var snapshot string
	if err := tx.QueryRow(ctx, "SELECT pg_export_snapshot()").Scan(&snapshot); err != nil {
		return nil, err
	}
	if out, err := u.exec(ctx, "pg_dump", "--format=custom", "--snapshot="+snapshot, "--file="+dump, "--dbname="+u.cfg.AdminDSN); err != nil {
		return nil, fmt.Errorf("pg_dump: %v: %s", err, out)
	}
	// Los roles no van en pg_dump. Llevan los verificadores de las contraseñas, no
	// las contraseñas, y van cifrados como todo.
	if out, err := u.exec(ctx, "pg_dumpall", "--roles-only", "--file="+roles, "--dbname="+u.cfg.AdminDSN); err != nil {
		return nil, fmt.Errorf("pg_dumpall: %v: %s", err, out)
	}
	rows, err := tx.Query(ctx, formato.SQLTablas)
	if err != nil {
		return nil, err
	}
	names, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (id pgx.Identifier, err error) {
		id = make(pgx.Identifier, 2)
		err = r.Scan(&id[0], &id[1])
		return
	})
	if err != nil {
		return nil, err
	}
	list, err := u.exec(ctx, "pg_restore", "--list", dump)
	if err != nil {
		return nil, fmt.Errorf("pg_restore no entiende el volcado: %v: %s", err, list)
	}
	tables := make(map[string]int64, len(names))
	for _, id := range names {
		if !strings.Contains(string(list), " TABLE DATA "+id[0]+" "+id[1]+" ") {
			return nil, fmt.Errorf("en el volcado falta la tabla %s.%s", id[0], id[1])
		}
		var n int64
		if err := tx.QueryRow(ctx, "SELECT count(*) FROM "+id.Sanitize()).Scan(&n); err != nil {
			return nil, err
		}
		tables[id[0]+"."+id[1]] = n
	}
	return tables, nil
}

// sealFile crea path cifrado con lo que escriba write, espera a que esté en el
// disco y devuelve lo que mide y su SHA-256.
func sealFile(path string, rcpts []age.Recipient, write func(io.Writer) error) (formato.Suma, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return formato.Suma{}, err
	}
	sum := newSummer()
	enc, err := age.Encrypt(io.MultiWriter(f, sum), rcpts...)
	if err == nil {
		if err = write(enc); err == nil {
			err = enc.Close()
		}
	}
	if err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		os.Remove(path)
	}
	return sum.sum(), err
}

// encryptDump cifra el volcado que se hace antes de desplegar (deploy.go), que si no
// se queda en claro al lado de las claves: deja file.age y borra file. Devuelve el
// que queda. Sin ninguna clave que valga lo deja como está: desplegar no depende de
// que las copias estén configuradas, y de eso ya avisan el panel y la de cada
// noche. Se abre en el PC con «copias -extraer».
func (u *updater) encryptDump(file string) (string, error) {
	c, ok := u.offsiteConfig()
	if !ok {
		return file, nil
	}
	rcpts, _, err := c.recipients()
	if err != nil {
		u.log.Error("el volcado se queda sin cifrar", "err", err)
		return file, nil
	}
	f, err := os.Open(file)
	if err != nil {
		return file, err
	}
	defer f.Close()
	final := file + ".age"
	if _, err := sealFile(final+".tmp", rcpts, func(w io.Writer) error { _, err := io.Copy(w, f); return err }); err != nil {
		return file, err
	}
	if err := os.Rename(final+".tmp", final); err != nil {
		os.Remove(final + ".tmp")
		return file, err
	}
	f.Close()
	return final, os.Remove(file)
}

// summer mide y resume lo que se le escribe.
type summer struct {
	n int64
	h interface {
		io.Writer
		Sum([]byte) []byte
	}
}

func newSummer() *summer { return &summer{h: sha256.New()} }

func (s *summer) Write(p []byte) (int, error) {
	s.n += int64(len(p))
	return s.h.Write(p)
}

func (s *summer) sum() formato.Suma {
	return formato.Suma{Tamano: s.n, SHA256: hex.EncodeToString(s.h.Sum(nil))}
}

func writeJSON(path string, v any) error {
	b, err := json.MarshalIndent(v, "", " ")
	if err != nil {
		return err
	}
	_, err = writeFile(path, string(b), 0o600)
	return err
}

// pruneOffsite deja las últimas KeepDaily copias de días distintos y la más
// reciente de cada una de las últimas KeepWeekly semanas, y borra los índices y
// los objetos que ya no necesita ninguna.
func (u *updater) pruneOffsite(c offsiteConfig) {
	files, _ := filepath.Glob(u.path("backups", "copias", "homeserver-*.tar.gz.age"))
	sort.Sort(sort.Reverse(sort.StringSlice(files))) // el nombre empieza por la fecha
	keep := map[string]bool{}
	days, weeks := map[string]bool{}, map[string]bool{}
	for _, f := range files {
		t, err := time.ParseInLocation("20060102-1504", strings.TrimSuffix(strings.TrimPrefix(filepath.Base(f), "homeserver-"), ".tar.gz.age"), madrid)
		if err != nil {
			continue
		}
		day := t.Format("2006-01-02")
		y, w := t.ISOWeek()
		week := fmt.Sprintf("%d-%02d", y, w)
		if !days[day] && len(days) < c.KeepDaily {
			days[day], keep[f] = true, true
		}
		if !weeks[week] && len(weeks) < c.KeepWeekly {
			weeks[week], keep[f] = true, true
		}
	}
	for _, f := range files {
		if !keep[f] {
			os.Remove(f)
		}
	}
	u.pruneObjects()
}

// pruneObjects borra los índices sin copia y los objetos que no están en ningún
// índice ni son de la biblioteca actual.
func (u *updater) pruneObjects() {
	dir := u.path("backups", "copias")
	needed := map[string]bool{}
	for _, b := range u.bookIndex() {
		needed[b.Objeto.Nombre] = true
	}
	indexes, _ := filepath.Glob(filepath.Join(dir, formato.Prefijo+"*"+formato.SufijoIndice))
	for _, i := range indexes {
		file := strings.TrimSuffix(i, formato.SufijoIndice) + formato.Sufijo
		if _, err := os.Stat(file); errors.Is(err, os.ErrNotExist) {
			os.Remove(i)
			continue
		}
		index, err := formato.LeerIndice(file)
		if err != nil {
			// Sin saber qué necesita esa copia, no se borra nada.
			u.log.Error("índice de una copia; no se borran objetos", "fichero", filepath.Base(i), "err", err)
			return
		}
		for _, o := range index.Objetos {
			needed[o.Nombre] = true
		}
	}
	entries, _ := os.ReadDir(filepath.Join(dir, formato.DirObjetos))
	for _, e := range entries {
		if formato.ReObjeto.MatchString(e.Name()) && !needed[e.Name()] {
			os.Remove(filepath.Join(dir, formato.DirObjetos, e.Name()))
		}
	}
}
