package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"filippo.io/age"

	"homeserver/cmd/copias/formato"
)

func offsiteUpdater(srv string) *updater {
	return &updater{cfg: config{SrvDir: srv}, log: slog.New(slog.NewTextHandler(io.Discard, nil))}
}

func putFiles(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, body := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		os.MkdirAll(filepath.Dir(p), 0o700)
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func decryptFile(t *testing.T, path string, id age.Identity) []byte {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	dec, err := age.Decrypt(f, id)
	if err != nil {
		t.Fatal(err)
	}
	b, err := io.ReadAll(dec)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// readArchive da los ficheros de un tar.gz.
func readArchive(t *testing.T, b []byte) map[string]string {
	t.Helper()
	gz, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return out
		}
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(tr)
		if err != nil {
			t.Fatal(err)
		}
		out[h.Name] = string(body)
	}
}

// Entra todo lo que no se puede volver a bajar, y el manifiesto lo dice.
func TestOffsiteArchive(t *testing.T) {
	srv, out := t.TempDir(), t.TempDir()
	key := strings.Repeat("k", 32)
	in := map[string]string{
		"data/libros/covers/a": "PORTADA", "data/libros/books/raro.txt": "no es un libro", "data/agenda/clave-datos": key, "data/agenda/clave-correo": key,
		"data/papeles/archivos/tmp": "un fichero que se llama tmp", "data/entreno/fotos/tmp/x": "no es el tmp de la app",
		"state/gateway-users.json": "{}", "env/libros.env": "DATABASE_URL=x", "tailscale/tailscaled.state": "{}",
	}
	putFiles(t, srv, in)
	putFiles(t, srv, map[string]string{
		"state/medio.tmp": "no", "releases/v1/bin/x": "no", "backups/viejo.dump": "no",
		"data/asistente/voz/modelo.onnx": "no", "data/asistente/whisper/modelo.bin": "no", "data/asistente/tmp/nota.ogg": "no",
		"data/libros/tmp/up-1": "no", "data/libros/series-covers/x": "no", "data/entreno/imagenes/x": "no", "data/dossier/ms-playwright/c/x": "no",
		"data/libros/books/uno.epub": "va en su objeto",
	})
	putFiles(t, out, map[string]string{"d.dump": "PGDMP-contenido", "roles.sql": "CREATE ROLE x;"})
	book := formato.Libro{Ruta: "data/libros/books/uno.epub"}
	var buf bytes.Buffer
	if err := writeArchive(context.Background(), &buf, archive{srv: srv, dump: filepath.Join(out, "d.dump"), roles: filepath.Join(out, "roles.sql"),
		tables: map[string]int64{"a.b": 3}, books: []formato.Libro{book}, now: time.Now()}); err != nil {
		t.Fatal(err)
	}
	got := readArchive(t, buf.Bytes())
	var m formato.Manifiesto
	if err := json.Unmarshal([]byte(got[formato.NombreManifiesto]), &m); err != nil {
		t.Fatal(err)
	}
	delete(got, formato.NombreManifiesto)
	if len(m.Ficheros) != len(got) {
		t.Errorf("el manifiesto dice %d ficheros y hay %d", len(m.Ficheros), len(got))
	}
	if got["homeserver.dump"] != "PGDMP-contenido" || got["roles.sql"] != "CREATE ROLE x;" || got["LEEME.txt"] == "" {
		t.Error("falta la base de datos, los roles o el LEEME")
	}
	for _, n := range []string{"homeserver.dump", "roles.sql", "LEEME.txt"} {
		delete(got, n)
	}
	if !maps.Equal(got, in) {
		t.Errorf("en la copia hay %v", slices.Sorted(maps.Keys(got)))
	}
	if len(m.Omitido) != 7 || len(m.Libros) != 1 || m.Tablas["a.b"] != 3 {
		t.Errorf("manifiesto: %+v", m)
	}
	// De las claves, la huella.
	if len(m.Claves) != 2 || m.Claves["data/agenda/clave-datos"] != formato.Huella("data/agenda/clave-datos", []byte(key)) {
		t.Errorf("claves: %v", m.Claves)
	}

	// Sin el volcado no hay copia: no puede parecer que salió bien.
	if err := writeArchive(context.Background(), io.Discard, archive{srv: srv, dump: filepath.Join(out, "no-esta"), roles: filepath.Join(out, "roles.sql"), now: time.Now()}); err == nil {
		t.Error("una copia sin base de datos no es un error")
	}
}

func TestOffsiteRecipients(t *testing.T) {
	a, _ := age.GenerateHybridIdentity()
	b, _ := age.GenerateHybridIdentity()
	other, _ := age.GenerateHybridIdentity()
	ra, rb := a.Recipient().String(), b.Recipient().String()

	c := offsiteConfig{Recipient: ra, Recipients: []string{rb, " " + ra + "\n", "", "age1mal"}}
	rcpts, warnings, err := c.recipients()
	if err != nil || len(rcpts) != 2 || len(warnings) != 1 {
		t.Fatalf("%d claves, avisos %q, %v", len(rcpts), warnings, err)
	}
	// Cualquiera de las privadas la abre; otra, no.
	f := filepath.Join(t.TempDir(), "x.age")
	sum, err := sealFile(f, rcpts, func(w io.Writer) error { _, err := w.Write([]byte("hola")); return err })
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []age.Identity{a, b} {
		if string(decryptFile(t, f, id)) != "hola" {
			t.Fatal("no se abre con una de las claves")
		}
	}
	if raw, _ := os.ReadFile(f); int64(len(raw)) != sum.Tamano {
		t.Fatalf("mide %d y dice %d", len(raw), sum.Tamano)
	}
	raw, _ := os.ReadFile(f)
	if _, err := age.Decrypt(bytes.NewReader(raw), other); err == nil {
		t.Fatal("se descifra con otra clave")
	}

	if _, _, err := (offsiteConfig{Recipient: "age1mal"}).recipients(); err == nil {
		t.Fatal("sin ninguna clave válida no puede haber copia")
	}
	// Basta con que haya una en cualquiera de los dos campos.
	u := offsiteUpdater(t.TempDir())
	for _, c := range []struct {
		json string
		ok   bool
	}{{`{"recipient":"age1x"}`, true}, {`{"recipients":["age1x"]}`, true}, {`{"recipient":" ","recipients":[]}`, false}, {`{}`, false}} {
		putFiles(t, u.cfg.SrvDir, map[string]string{"state/copias.json": c.json})
		if _, ok := u.offsiteConfig(); ok != c.ok {
			t.Errorf("%s: %v", c.json, ok)
		}
	}
}

// claveDeAntes es una clave X25519, como las que había antes de las poscuánticas.
func claveDeAntes(t *testing.T) (age.Identity, string) {
	t.Helper()
	//lint:ignore SA1019 se prueba que las de antes siguen valiendo
	id, err := age.GenerateX25519Identity()
	if err != nil {
		t.Fatal(err)
	}
	return id, id.Recipient().String()
}

// La clave que ya estaba puesta sigue valiendo. Junto a una nueva, que age no deja
// mezclar, se cifra solo para la nueva y se avisa: nunca se queda sin copia.
func TestOffsiteOldKeys(t *testing.T) {
	old, rold := claveDeAntes(t)
	id, _ := age.GenerateHybridIdentity()
	rid := id.Recipient().String()
	for name, c := range map[string]struct {
		config offsiteConfig
		opens  age.Identity
		not    age.Identity
		warns  int
	}{
		"solo la de antes":  {offsiteConfig{Recipient: rold}, old, id, 0},
		"solo la nueva":     {offsiteConfig{Recipient: rid}, id, old, 0},
		"las dos":           {offsiteConfig{Recipient: rold, Recipients: []string{rid}}, id, old, 1},
		"las dos, al revés": {offsiteConfig{Recipient: rid, Recipients: []string{rold}}, id, old, 1},
		"y una mal escrita": {offsiteConfig{Recipient: "age1pq1mal", Recipients: []string{rold}}, old, id, 1},
	} {
		rcpts, warnings, err := c.config.recipients()
		if err != nil || len(warnings) != c.warns {
			t.Fatalf("%s: avisos %q, %v", name, warnings, err)
		}
		f := filepath.Join(t.TempDir(), "x.age")
		if _, err := sealFile(f, rcpts, func(w io.Writer) error { _, err := w.Write([]byte("hola")); return err }); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if string(decryptFile(t, f, c.opens)) != "hola" {
			t.Fatalf("%s: no se abre", name)
		}
		raw, _ := os.ReadFile(f)
		if _, err := age.Decrypt(bytes.NewReader(raw), c.not); err == nil {
			t.Fatalf("%s: se abre con la que no debe", name)
		}
	}
	// El error sale en el panel y por Telegram: sin la clave entera.
	if _, _, err := (offsiteConfig{Recipient: rid[:len(rid)-1]}).recipients(); err == nil || len(err.Error()) > 100 {
		t.Fatalf("%v", err)
	}
}

// Si age empieza a dejar mezclarlas, recipients sobra.
func TestAgeDoesNotMix(t *testing.T) {
	old, _ := claveDeAntes(t)
	id, _ := age.GenerateHybridIdentity()
	if _, err := age.Encrypt(io.Discard, old.(*age.X25519Identity).Recipient(), id.Recipient()); err == nil {
		t.Fatal("age mezcla claves de las dos clases")
	}
}

// El volcado de antes de desplegar se cifra si hay clave; si no, sigue como estaba.
func TestEncryptDump(t *testing.T) {
	u := offsiteUpdater(t.TempDir())
	id, _ := age.GenerateHybridIdentity()
	dump := u.path("backups", "20260101-000000_v1.dump")
	for _, c := range []struct {
		config string
		sealed bool
	}{{"", false}, {`{"recipient":"age1mal"}`, false}, {`{"recipient":"` + id.Recipient().String() + `"}`, true}} {
		putFiles(t, u.cfg.SrvDir, map[string]string{"backups/20260101-000000_v1.dump": "PGDMP", "state/copias.json": c.config})
		got, err := u.encryptDump(dump)
		if err != nil {
			t.Fatal(err)
		}
		entries, _ := os.ReadDir(u.path("backups"))
		want := dump
		if c.sealed {
			want += ".age"
		}
		if got != want || len(entries) != 1 || entries[0].Name() != filepath.Base(want) {
			t.Fatalf("%q: queda %s, %v", c.config, got, entries)
		}
	}
	if string(decryptFile(t, dump+".age", id)) != "PGDMP" {
		t.Fatal("el volcado cifrado no es el que era")
	}
}

// bookFile da el nombre de un libro: el SHA-256 de lo que lleva.
func bookFile(body string) string {
	s := newSummer()
	io.WriteString(s, body)
	return booksDir + "/" + s.sum().SHA256 + ".epub"
}

func objects(t *testing.T, u *updater) []string {
	t.Helper()
	files, _ := filepath.Glob(u.objectPath("*"))
	return files
}

// Cada libro se cifra una vez; el nombre del objeto no dice cuál es.
func TestOffsiteBooks(t *testing.T) {
	u := offsiteUpdater(t.TempDir())
	os.MkdirAll(u.objectPath(""), 0o700)
	id, _ := age.GenerateHybridIdentity()
	c := offsiteConfig{Recipient: id.Recipient().String()}
	sealAll := func(c offsiteConfig) ([]formato.Libro, []string) {
		t.Helper()
		rcpts, _, err := c.recipients()
		if err != nil {
			t.Fatal(err)
		}
		books, warnings, err := u.sealBooks(context.Background(), rcpts)
		if err != nil {
			t.Fatal(err)
		}
		return books, warnings
	}
	if books, _ := sealAll(c); len(books) != 0 {
		t.Fatalf("sin biblioteca: %v", books)
	}
	one, two := bookFile("libro uno"), bookFile("libro dos")
	putFiles(t, u.cfg.SrvDir, map[string]string{one: "libro uno", two: "libro dos", booksDir + "/notas.txt": "no"})
	first, warnings := sealAll(c)
	if len(first) != 2 || len(warnings) != 0 || len(objects(t, u)) != 2 {
		t.Fatalf("%+v %q %v", first, warnings, objects(t, u))
	}
	for _, b := range first {
		if string(decryptFile(t, u.objectPath(b.Objeto.Nombre), id)) != map[string]string{one: "libro uno", two: "libro dos"}[b.Ruta] {
			t.Errorf("%s no lleva su libro", b.Objeto.Nombre)
		}
		if !formato.ReObjeto.MatchString(b.Objeto.Nombre) || strings.Contains(b.Objeto.Nombre, b.Claro.SHA256) {
			t.Errorf("nombre de objeto %s", b.Objeto.Nombre)
		}
	}
	// Otra noche: los mismos, sin volver a cifrar.
	again, _ := sealAll(c)
	if !slices.Equal(first, again) || len(objects(t, u)) != 2 {
		t.Fatalf("se han vuelto a cifrar: %v", again)
	}
	// Uno estropeado en el disco: nunca con el mismo nombre, que el PC ya conoce.
	os.WriteFile(u.objectPath(first[0].Objeto.Nombre), []byte("roto"), 0o600)
	fixed, warnings := sealAll(c)
	if fixed[0].Objeto.Nombre == first[0].Objeto.Nombre || fixed[1] != first[1] || len(warnings) != 1 {
		t.Fatalf("%+v %q", fixed, warnings)
	}
	// Con otra clave se cifran para ella: con los de antes no se abrirían.
	id2, _ := age.GenerateHybridIdentity()
	c.Recipients = []string{id2.Recipient().String()}
	both, _ := sealAll(c)
	if string(decryptFile(t, u.objectPath(both[1].Objeto.Nombre), id2)) == "" {
		t.Fatal("la clave añadida no abre los libros de antes")
	}
	// objetos.json dice para qué claves se cifró de verdad: con una que no se entiende
	// (la nueva, en una versión anterior), los libros no pasan por cifrados para ella.
	bad, _ := sealAll(offsiteConfig{Recipient: c.Recipient, Recipients: []string{"age1mal"}})
	same, _ := sealAll(offsiteConfig{Recipient: c.Recipient})
	if !slices.Equal(bad, same) {
		t.Fatal("una clave que no vale cuenta como si se hubiera usado")
	}
	// Uno borrado de la biblioteca sale; uno dañado se avisa.
	os.Remove(u.path(filepath.FromSlash(one)))
	putFiles(t, u.cfg.SrvDir, map[string]string{bookFile("libro tres"): "otra cosa"})
	last, warnings := sealAll(c)
	if len(last) != 2 || len(warnings) != 1 || !strings.Contains(warnings[0], "dañados") {
		t.Fatalf("%+v %q", last, warnings)
	}
	if n := len(u.bookIndex()); n != 2 {
		t.Fatalf("objetos.json tiene %d", n)
	}
}

// Los objetos viven mientras los necesite alguna copia.
func TestOffsitePruneObjects(t *testing.T) {
	u := offsiteUpdater(t.TempDir())
	obj := func(c string) formato.Objeto { return formato.Objeto{Nombre: strings.Repeat(c, 64) + ".age"} }
	dir := u.path("backups", "copias")
	index := func(day string, o ...formato.Objeto) {
		b, _ := json.Marshal(formato.Indice{Formato: formato.Formato, Objetos: o})
		putFiles(t, dir, map[string]string{"homeserver-" + day + "-0400.indice.json": string(b)})
	}
	for _, c := range []string{"a", "b", "c", "d"} {
		putFiles(t, dir, map[string]string{"objetos/" + obj(c).Nombre: c})
	}
	putFiles(t, dir, map[string]string{"homeserver-20261201-0400.tar.gz.age": "", "homeserver-20261202-0400.tar.gz.age": "", "objetos/ajeno.txt": ""})
	index("20261201", obj("a"))
	index("20261202", obj("b"))
	index("20261130", obj("c")) // de una copia que ya no está
	b, _ := json.Marshal([]sealedBook{{Libro: formato.Libro{Ruta: "x", Objeto: obj("d")}}})
	putFiles(t, dir, map[string]string{"objetos.json": string(b)})
	have := func() string {
		var out []string
		for _, f := range objects(t, u) {
			out = append(out, filepath.Base(f)[:1])
		}
		return strings.Join(out, "")
	}
	// Con un índice que no se entiende no se borra nada: no se sabe qué necesita.
	putFiles(t, dir, map[string]string{"homeserver-20261202-0400.indice.json": "{"})
	u.pruneOffsite(offsiteConfig{KeepDaily: 7, KeepWeekly: 4})
	if have() != "aabcd" {
		t.Fatalf("con un índice dañado quedan %s", have())
	}
	index("20261202", obj("b"))
	u.pruneOffsite(offsiteConfig{KeepDaily: 1})
	if have() != "abd" {
		t.Fatalf("quedan %s", have())
	}
	if left, _ := filepath.Glob(filepath.Join(dir, "*.indice.json")); len(left) != 1 {
		t.Fatalf("índices: %v", left)
	}
}

// Si mataron el proceso a mitad, el volcado se quedó en claro.
func TestOffsiteClean(t *testing.T) {
	u := offsiteUpdater(t.TempDir())
	putFiles(t, u.path("backups", "copias"), map[string]string{".homeserver.dump.tmp": "la base entera", ".roles.sql.tmp": "x",
		"homeserver-20261201-0400.tar.gz.age.tmp": "x", "objetos/a.age.tmp": "x", ".recogida": "", "homeserver-20261201-0400.tar.gz.age": ""})
	u.maybeOffsite(context.Background(), time.Now()) // ni siquiera está configurada
	var left []string
	filepath.WalkDir(u.path("backups"), func(p string, e os.DirEntry, _ error) error {
		if !e.IsDir() {
			left = append(left, e.Name())
		}
		return nil
	})
	if strings.Join(left, " ") != ".recogida homeserver-20261201-0400.tar.gz.age" {
		t.Fatalf("quedan %q", left)
	}
}

func TestOffsitePrune(t *testing.T) {
	srv := t.TempDir()
	dir := filepath.Join(srv, "backups", "copias")
	os.MkdirAll(dir, 0o700)
	// Una copia diaria durante 40 días, y dos el último día.
	start := time.Date(2026, 9, 1, 4, 0, 0, 0, madrid)
	for d := 0; d < 40; d++ {
		os.WriteFile(filepath.Join(dir, "homeserver-"+start.AddDate(0, 0, d).Format("20060102-1504")+".tar.gz.age"), nil, 0o600)
	}
	os.WriteFile(filepath.Join(dir, "homeserver-"+start.AddDate(0, 0, 39).Add(time.Hour).Format("20060102-1504")+".tar.gz.age"), nil, 0o600)
	u := &updater{cfg: config{SrvDir: srv}, log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	u.pruneOffsite(offsiteConfig{KeepDaily: 7, KeepWeekly: 4})
	files, _ := filepath.Glob(filepath.Join(dir, "*.age"))
	// 7 días distintos (el último, con su copia más reciente) + las semanas
	// anteriores que no cubren esos 7 días.
	if len(files) < 8 || len(files) > 10 {
		t.Fatalf("quedan %d copias: %v", len(files), files)
	}
	sort.Strings(files)
	if !strings.Contains(files[len(files)-1], start.AddDate(0, 0, 39).Add(time.Hour).Format("20060102-1504")) {
		t.Fatal("no se queda la copia más reciente")
	}
	for _, f := range files {
		if strings.Contains(f, "202609") && !strings.Contains(f, "2026092") && !strings.Contains(f, "2026093") {
			t.Fatalf("queda una copia de hace más de 4 semanas: %s", f)
		}
	}
}

// Una copia hecha con el reloj adelantado no deja sin copias hasta esa fecha.
func TestOffsiteRelojAdelantado(t *testing.T) {
	srv := t.TempDir()
	u := offsiteUpdater(srv)
	u.cfg.AdminDSN = "postgres://nadie@127.0.0.1:1/x?connect_timeout=1" // falla, pero lo intenta
	id, err := age.GenerateHybridIdentity()
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, madrid)
	estado := func(last time.Time) string {
		b, _ := json.Marshal(offsiteStatus{LastTry: last, LastOK: last})
		return string(b)
	}
	putFiles(t, srv, map[string]string{
		"state/copias.json":        fmt.Sprintf(`{"recipient":%q,"hour":4}`, id.Recipient().String()),
		"state/copias-estado.json": estado(now.AddDate(0, 0, 40)),
	})
	u.maybeOffsite(context.Background(), now)
	if s := u.offsiteStatus(); !s.LastTry.Equal(now) || s.Error == "" {
		t.Fatalf("ni lo intenta: %+v", s)
	}
}
