package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/signal"
	ruta "path"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/term"

	"homeserver/platform/builds"
	"homeserver/platform/firma"
)

type opcionesAprobar struct {
	tag           string
	repo          string // dueño/nombre; vacío, el de origin
	soloComprobar bool
	motivo        string // para seguir aunque la recompilación no cuadre
	sinFirma      string // para comparar con una publicada que no lleva la firma de la persona
}

// revision es un borrador mientras se comprueba.
type revision struct {
	c    *consola
	run  ejecutor
	raiz string // el repositorio de este PC
	repo string // dueño/nombre en GitHub

	tag, anterior string // el borrador y la publicada ahora (vacío si no hay)
	tmp           string
	ficheros      string // lo descargado
	arbol         string // el código de ese commit

	m         *firma.Manifest
	p         *paquete        // el del móvil
	bytes     []byte          // release.json tal cual
	base      *firma.Manifest // el de la publicada, comprobado; nil si no hay
	aviso     string          // lo que no cuadra en la publicada
	antes     string          // commit de la publicada; vacío si no se conoce
	acepta    []firma.PublicKey
	aceptara  []firma.PublicKey
	noCuadran []string // binarios o huellas que no salen de este código
	propia    bool     // cambia esta herramienta o la de las copias
}

const (
	refMain    = "refs/remotes/origin/main"
	rutaClaves = "platform/firma/claves.go"
)

// aprobar comprueba un borrador, lo firma y lo publica.
func aprobar(c *consola, run ejecutor, a *almacen, o opcionesAprobar) error {
	if o.motivo != "" && len([]rune(o.motivo)) < 15 {
		return errors.New("en -aunque-no-cuadre hay que escribir el motivo, no una palabra")
	}
	if o.sinFirma != "" && len([]rune(o.sinFirma)) < 15 {
		return errors.New("en -publicada-sin-firma hay que escribir el motivo, no una palabra")
	}
	r := &revision{c: c, run: run, tag: o.tag, repo: o.repo}
	if err := r.situar(); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp("", "release-")
	if err != nil {
		return err
	}
	r.tmp, r.ficheros, r.arbol = tmp, filepath.Join(tmp, "ficheros"), filepath.Join(tmp, "codigo")
	defer alInterrumpir(sync.OnceFunc(r.limpiar))()
	if err := os.Mkdir(r.ficheros, 0o700); err != nil {
		return err
	}

	c.printf("\n[1/4] Descargando el borrador %s…\n", r.tag)
	if err := r.descargar(); err != nil {
		return err
	}
	c.printf("[2/4] Comprobando los ficheros y el commit…\n")
	if err := r.comprobarAnterior(a, o); err != nil {
		return err
	}
	if err := r.comprobarCommit(); err != nil {
		return err
	}
	if err := r.comprobarClaves(); err != nil {
		return err
	}
	if err := r.comprobarFormato(); err != nil {
		return err
	}
	c.printf("[3/4] Compilando ese código en este PC para comparar (la primera vez tarda varios minutos)…\n")
	if err := r.recompilar(); err != nil {
		return err
	}
	c.printf("[4/4] Mirando qué cambia…\n")
	if err := r.resumen(); err != nil {
		return err
	}

	if len(r.noCuadran) > 0 {
		c.printf("\nLO QUE SALE AQUÍ NO ES LO QUE HIZO CI:\n")
		for _, d := range r.noCuadran {
			c.printf("  - %s\n", d)
		}
		if o.motivo == "" {
			return errors.New(`el borrador no sale de este código. No lo publiques sin saber por qué. Si lo sabes y es inofensivo: go run ./cmd/release aprobar ` + r.tag + ` -aunque-no-cuadre "el motivo"`)
		}
		c.printf("  Se sigue porque has dicho: %s\n", o.motivo)
	} else {
		c.printf("\nTodo cuadra: los %d binarios son, byte a byte, los que salen de este código, y %s también.\n", len(r.m.Units), builds.FileName)
	}
	if o.soloComprobar {
		c.printf("\nSolo era una comprobación: no se ha firmado ni publicado nada.\n")
		return nil
	}
	return r.publicar(a, o)
}

// alInterrumpir hace que Ctrl+C también recoja, y devuelve lo que hay que hacer al
// acabar. Sin esto quedarían en el disco los paquetes y el código temporal.
func alInterrumpir(recoger func()) func() {
	fd := int(os.Stdin.Fd())
	st, _ := term.GetState(fd)
	ch, fin := make(chan os.Signal, 1), make(chan struct{})
	signal.Notify(ch, os.Interrupt)
	go func() {
		select {
		case <-ch:
			if st != nil {
				term.Restore(fd, st) // por si estaba pidiendo la frase, sin eco
			}
			fmt.Fprintln(os.Stderr, "\nCancelado: no se ha publicado nada nuevo.")
			recoger()
			os.Exit(130)
		case <-fin:
		}
	}()
	return func() {
		signal.Stop(ch)
		close(fin)
		recoger()
	}
}

func (r *revision) limpiar() {
	if _, err := os.Stat(r.arbol); err == nil {
		r.git("worktree", "remove", "--force", r.arbol)
	}
	os.RemoveAll(r.tmp)
	r.git("worktree", "prune")
}

// git ejecuta git en el repositorio del PC, sin sus hooks ni sus conversiones de
// finales de línea: el código tiene que quedar tal como está en git.
func (r *revision) git(args ...string) (string, error) {
	pre := []string{"-c", "core.hooksPath=" + os.DevNull, "-c", "core.autocrlf=false", "-c", "core.eol=lf", "-c", "core.longpaths=true"}
	out, err := r.run(r.raiz, sinVariables(os.Environ(), "GIT_"), "git", append(pre, args...)...)
	if err != nil {
		return "", fmt.Errorf("git %s: %w", args[0], err)
	}
	return strings.TrimRight(string(out), "\r\n"), nil
}

func (r *revision) gh(args ...string) ([]byte, error) {
	return r.run(r.raiz, nil, "gh", append(args, "--repo", r.repo)...)
}

var reGitHub = regexp.MustCompile(`^(?:https://(?:[^/@]*@)?github\.com/|git@github\.com:|ssh://git@github\.com/)([A-Za-z0-9-]+/[A-Za-z0-9._-]+?)(?:\.git)?/?$`)

// ubicar averigua dónde está el repositorio, en este PC y en GitHub.
func (r *revision) ubicar() (err error) {
	if r.raiz, err = r.git("rev-parse", "--show-toplevel"); err != nil {
		return fmt.Errorf("hay que ejecutarlo dentro de la carpeta del repositorio: %w", err)
	}
	if r.repo == "" {
		url, err := r.git("remote", "get-url", "origin")
		if err != nil {
			return err
		}
		p := reGitHub.FindStringSubmatch(url)
		if p == nil {
			return errors.New("origin no es un repositorio de GitHub; dilo con -repo dueño/nombre")
		}
		r.repo = p[1]
	}
	return nil
}

// situar averigua el repositorio, el borrador y la versión publicada.
func (r *revision) situar() error {
	if err := r.ubicar(); err != nil {
		return err
	}
	out, err := r.gh("release", "list", "--limit", "100", "--json", "tagName,isDraft,isLatest")
	if err != nil {
		return err
	}
	var list []struct {
		TagName           string
		IsDraft, IsLatest bool
	}
	if err := json.Unmarshal(out, &list); err != nil {
		return fmt.Errorf("gh release list: %w", err)
	}
	pedido, draft := r.tag, ""
	for _, l := range list {
		if l.IsLatest {
			r.anterior = l.TagName
		}
		if !l.IsDraft {
			if l.TagName == pedido {
				return fmt.Errorf("%s ya está publicada", pedido)
			}
			continue
		}
		if pedido == l.TagName || pedido == "" && firma.CompareTags(l.TagName, draft) > 0 {
			draft = l.TagName
		}
	}
	if draft == "" && pedido != "" {
		return fmt.Errorf("no hay ningún borrador %s", limpio(pedido))
	}
	if draft == "" {
		return errors.New("no hay ningún borrador: súbelo a main y espera a que acabe CI (gh run watch)")
	}
	if _, ok := firma.TagTime(draft); !ok {
		return fmt.Errorf("%s no es una release de CI", limpio(draft))
	}
	r.tag = draft
	if r.anterior != "" && firma.CompareTags(r.tag, r.anterior) <= 0 {
		return fmt.Errorf("%s no es más nueva que la publicada, %s, y el móvil no va hacia atrás. Para volver: docs/despliegue.md, «Volver atrás»", r.tag, limpio(r.anterior))
	}
	if t, _ := firma.TagTime(r.tag); time.Until(t) > time.Hour {
		// El móvil ya no aceptaría ninguna release anterior a esa fecha.
		return fmt.Errorf("%s tiene fecha del futuro", r.tag)
	}
	return nil
}

func (r *revision) descargar() error {
	if _, err := r.gh("release", "download", r.tag, "--dir", r.ficheros); err != nil {
		return err
	}
	b, err := leerTope(filepath.Join(r.ficheros, firma.ManifestName), firma.MaxManifest)
	if errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("el borrador no tiene %s: o es de antes de que hubiera firmas, o CI no terminó. Para que haga uno nuevo: gh workflow run ci.yml", firma.ManifestName)
	}
	if err != nil {
		return err
	}
	if r.m, err = firma.Parse(b); err != nil {
		return err
	}
	r.bytes = b
	if r.m.Tag != r.tag {
		return fmt.Errorf("%s es de otra release, %s", firma.ManifestName, r.m.Tag)
	}
	return comprobarFicheros(r.m, r.ficheros)
}

// comprobarFicheros mira que en dir estén los ficheros de release.json, tal cual, y
// ninguno más.
func comprobarFicheros(m *firma.Manifest, dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	found := map[string]string{}
	for _, e := range entries {
		if e.Name() == firma.ManifestName || e.Name() == firma.SigName {
			continue
		}
		sum, size, err := huella(filepath.Join(dir, e.Name()))
		if err != nil {
			return err
		}
		if err := m.Check(e.Name(), size, sum); err != nil {
			return errors.New(limpio(err.Error()))
		}
		found[e.Name()] = sum
	}
	for _, a := range m.Artifacts {
		if found[a.Name] == "" {
			return fmt.Errorf("falta el fichero %s", a.Name)
		}
	}
	// checksums.txt es lo que mira un updater anterior a las firmas.
	b, err := leerTope(filepath.Join(dir, "checksums.txt"), maxTexto)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for line := range strings.Lines(string(b)) {
		f := strings.Fields(line)
		if len(f) != 2 || found[strings.TrimPrefix(f[1], "*")] != f[0] {
			return fmt.Errorf("checksums.txt no dice lo mismo que %s", firma.ManifestName)
		}
	}
	return nil
}

// comprobarAnterior lee el release.json de la publicada y comprueba que lleva la firma de
// la persona. Todo el resumen (commits, migraciones, qué se reinicia) se compara con ella,
// y GitHub no basta para saber cuál es: quien entrara en la cuenta podría publicar una
// falsa que dijera ser del mismo commit que el borrador, y aquí saldría «no cambia nada».
// El móvil no la instalaría, pero la persona firmaría la otra sin ver lo que lleva.
func (r *revision) comprobarAnterior(a *almacen, o opcionesAprobar) error {
	ultima, commit := a.ultimaAprobada()
	if ultima != "" && ultima != r.anterior {
		r.aviso = "la última que se aprobó en este PC es " + ultima + ". Si no sabes por qué no es la publicada, no sigas."
	}
	if r.anterior == "" {
		return nil
	}
	// Con la herramienta ya puesta al día tras rotar las claves, la publicada va firmada con
	// las de antes: son las que lleva su propio código, si consta que se aprobó aquí.
	keys := embebidas()
	if ultima == r.anterior {
		suyas, err := r.clavesDe(commit)
		if err != nil && len(keys) == 0 {
			return err
		}
		keys = slices.Concat(keys, suyas)
	}
	mal := func(err error) error {
		return fmt.Errorf("no puedo comprobar que la publicada, %s, la aprobaras tú: %w. No la uso para decirte qué cambia. Si no la has publicado tú, alguien ha entrado en GitHub: no apruebes nada. Qué hacer: docs/despliegue.md, «Si no cuadra»", limpio(r.anterior), err)
	}
	if _, ok := firma.TagTime(r.anterior); !ok && len(keys) > 0 {
		return mal(errors.New("no es una release de CI"))
	}
	dir := filepath.Join(r.tmp, "anterior")
	lee := func(name string, tope int64) ([]byte, error) {
		if _, err := r.gh("release", "download", r.anterior, "--pattern", name, "--dir", dir); err != nil {
			return nil, err
		}
		return leerTope(filepath.Join(dir, name), tope)
	}
	b, err := lee(firma.ManifestName, firma.MaxManifest)
	if err != nil {
		if len(keys) == 0 {
			return nil // de antes de que hubiera firmas
		}
		return mal(err)
	}
	if len(keys) > 0 {
		sig, err := lee(firma.SigName, 1024)
		if err == nil {
			_, err = firma.Verify(b, sig, keys)
		}
		if err != nil {
			if o.sinFirma == "" {
				return mal(err)
			}
			r.aviso = "no lleva tu firma, y se compara con ella porque has dicho: " + o.sinFirma
		}
	}
	m, err := firma.Parse(b)
	if err == nil && m.Tag != r.anterior {
		err = fmt.Errorf("su %s es de otra release, %s", firma.ManifestName, m.Tag)
	}
	if err != nil {
		return mal(err)
	}
	r.base = m
	return nil
}

// comprobarCommit saca el código del commit y mira que esté en main y que
// release.json diga lo que hay en él.
func (r *revision) comprobarCommit() error {
	if _, err := r.git("fetch", "--quiet", "--no-tags", "origin", "+refs/heads/main:"+refMain); err != nil {
		return err
	}
	if _, err := r.git("merge-base", "--is-ancestor", r.m.Commit, refMain); err != nil {
		return fmt.Errorf("el commit %s no está en la rama main de GitHub: ese borrador no sale de lo que has subido (%w)", r.m.Commit, err)
	}
	if _, err := r.git("worktree", "add", "--quiet", "--detach", r.arbol, r.m.Commit); err != nil {
		return err
	}
	quiere := &firma.Manifest{}
	if err := delCodigo(quiere, r.arbol); err != nil {
		return err
	}
	if !reflect.DeepEqual(quiere.Migrations, r.m.Migrations) && len(quiere.Migrations)+len(r.m.Migrations) > 0 {
		return fmt.Errorf("las migraciones de %s no son las de ese commit", firma.ManifestName)
	}
	if !slices.Equal(quiere.Vendor, r.m.Vendor) {
		return fmt.Errorf("los paquetes de fuera de %s no son los de ese commit", firma.ManifestName)
	}
	if err := os.Mkdir(filepath.Join(r.tmp, "ci"), 0o700); err != nil {
		return err
	}
	p, err := abrirPaquete(filepath.Join(r.ficheros, paqueteMovil), filepath.Join(r.tmp, "ci"))
	if err != nil {
		return err
	}
	if err := p.comprobar(r.tag, r.arbol); err != nil {
		return err
	}
	if !maps.Equal(p.units, r.m.Units) {
		return fmt.Errorf("los binarios del paquete no son los que dice %s", firma.ManifestName)
	}
	r.p = p
	if r.base != nil {
		// Si no está en este PC, el resumen lo dice.
		r.antes, _ = r.git("rev-parse", "--verify", "--quiet", r.base.Commit+"^{commit}")
	}
	return nil
}

// embebidas son las claves que lleva esta herramienta. Los tests ponen las suyas:
// ensayan la historia desde que no había ninguna.
var embebidas = firma.PublicKeys

// comprobarClaves lee qué claves acepta la versión publicada, que es la que va a
// comprobar la firma en el móvil, y cuáles aceptará esta.
func (r *revision) comprobarClaves() (err error) {
	if r.aceptara, err = r.clavesDe(r.m.Commit); err != nil {
		return err
	}
	if r.antes != "" {
		if r.acepta, err = r.clavesDe(r.antes); err != nil {
			return err
		}
	} else if r.anterior != "" {
		r.acepta = embebidas() // no se conoce su código: se supone que son estas
	}
	if len(r.aceptara) == 0 && (len(r.acepta) > 0 || len(embebidas()) > 0) {
		return fmt.Errorf("esta versión deja %s sin claves: el móvil dejaría de exigir tu firma. No se publica", rutaClaves)
	}
	return nil
}

var (
	reFormato = regexp.MustCompile(`(?m)^\s*Format\s*=\s*([0-9]+)\s*$`)
	reCampo   = regexp.MustCompile("`json:\"([a-z0-9_]+)")
)

const rutaFormato = "platform/firma/firma.go"

// comprobarFormato mira que la versión publicada, que es la que va a leer release.json
// en el móvil, entienda este: rechaza el formato y los campos que no conoce, y lo haría
// también con todas las que vinieran detrás. Sin claves no lo lee.
func (r *revision) comprobarFormato() error {
	if r.antes == "" || len(r.acepta) == 0 {
		return nil
	}
	src, err := r.fichero(r.antes, rutaFormato)
	if err != nil {
		return err
	}
	conoce := map[string]bool{}
	for _, p := range reCampo.FindAllStringSubmatch(src, -1) {
		conoce[p[1]] = true
	}
	formato := reFormato.FindStringSubmatch(src)
	if formato == nil || len(conoce) == 0 {
		return fmt.Errorf("no entiendo %s en la versión publicada, así que no sé si el móvil leería este %s", rutaFormato, firma.ManifestName)
	}
	if formato[1] != fmt.Sprint(r.m.Format) {
		return fmt.Errorf("%s es del formato %d y la versión que hay en el móvil solo entiende el %s: hay que desplegar antes un updater que lo entienda", firma.ManifestName, r.m.Format, formato[1])
	}
	campos, err := camposDe(r.bytes)
	if err != nil {
		return err
	}
	for _, c := range campos {
		if !conoce[c] {
			return fmt.Errorf("%s lleva el campo «%s», que la versión que hay en el móvil no conoce: la rechazaría, y a las siguientes también. Hay que desplegar antes un updater que lo entienda", firma.ManifestName, limpio(c))
		}
	}
	return nil
}

// camposDe son los nombres de los campos de release.json. Los de units y migrations
// son nombres de programas y de apps, no campos.
func camposDe(b []byte) ([]string, error) {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, err
	}
	campos := map[string]bool{}
	listas := map[string]json.RawMessage{"artifacts": m["artifacts"], "vendor": m["vendor"]}
	if len(m["migrations"]) > 0 {
		var apps map[string]json.RawMessage
		if err := json.Unmarshal(m["migrations"], &apps); err != nil {
			return nil, err
		}
		for app, l := range apps {
			listas["migrations/"+app] = l
		}
	}
	for c := range m {
		campos[c] = true
	}
	for _, l := range listas {
		if len(l) == 0 {
			continue
		}
		var items []map[string]json.RawMessage
		if err := json.Unmarshal(l, &items); err != nil {
			return nil, err
		}
		for _, it := range items {
			for c := range it {
				campos[c] = true
			}
		}
	}
	return slices.Sorted(maps.Keys(campos)), nil
}

var reClaves = regexp.MustCompile(`(?m)^\s*claveActual\s*=\s*"([^"]*)"\s*\n\s*claveSiguiente\s*=\s*"([^"]*)"\s*$`)

func (r *revision) clavesDe(commit string) ([]firma.PublicKey, error) {
	src, err := r.fichero(commit, rutaClaves)
	if err != nil || src == "" {
		return nil, err
	}
	p := reClaves.FindStringSubmatch(src)
	if p == nil {
		return nil, fmt.Errorf("no entiendo las claves de %s en %s", rutaClaves, commit)
	}
	keys := firma.ParseKeys(p[1], p[2])
	for _, k := range keys {
		if k.Key == nil {
			return nil, fmt.Errorf("la clave %s de %s está mal copiada en %s", k.Name, rutaClaves, commit)
		}
	}
	return keys, nil
}

// fichero es el contenido de path en un commit, vacío si no existe.
func (r *revision) fichero(commit, path string) (string, error) {
	out, err := r.git("ls-tree", "--name-only", commit, "--", path)
	if err != nil || out == "" {
		return "", err
	}
	return r.git("show", commit+":"+path)
}

func (r *revision) recompilar() error {
	pc := filepath.Join(r.tmp, "pc")
	if err := os.Mkdir(pc, 0o700); err != nil {
		return err
	}
	if err := compilar(r.run, r.arbol, pc); err != nil {
		return fmt.Errorf("no se ha podido compilar aquí, así que no se puede comparar: %w", err)
	}
	var err error
	if r.noCuadran, err = comparar(r.m.Units, pc, filepath.Join(r.tmp, "ci")); err != nil {
		return err
	}
	// Una huella falsa haría que el móvil siguiera con un programa viejo, creyendo que no
	// ha cambiado, o que reiniciara de más.
	ids, err := huellas(r.run, r.arbol)
	if err != nil {
		return fmt.Errorf("no se ha podido calcular %s: %w", builds.FileName, err)
	}
	if d := builds.Changed(r.p.builds, builds.New(ids)); len(d) > 0 {
		r.noCuadran = append(r.noCuadran, fmt.Sprintf("%s: la huella de %s no es la que sale de este código. Si esta versión cambia cmd/release, puede ser que esta copia de la herramienta sea más antigua y las calcule de otra manera", builds.FileName, strings.Join(d, ", ")))
	}
	return nil
}

const maxCommits = 40

var reMigracion = regexp.MustCompile(`^apps/([a-z0-9_]+)/migrations/([^/]+\.sql)$`)

func (r *revision) resumen() error {
	c := r.c
	c.printf("\n== Qué se va a publicar\n")
	c.printf("  Versión nueva:    %s\n", r.tag)
	if r.anterior == "" {
		c.printf("  Publicada ahora:  ninguna\n")
	} else {
		c.printf("  Publicada ahora:  %s\n", limpio(r.anterior))
	}
	if r.aviso != "" {
		c.printf("  AVISO: %s\n", limpio(r.aviso))
	}
	if r.m.MinFrom != "" {
		c.printf("  Solo se instala desde %s o posterior.\n", r.m.MinFrom)
		if r.anterior != "" && firma.CompareTags(r.anterior, r.m.MinFrom) < 0 {
			c.printf("  AVISO: la publicada es anterior; el móvil no la instalará sin pasar antes por una intermedia.\n")
		}
	}

	c.printf("\n== Commits\n")
	if r.antes == "" {
		c.printf("  No conozco el commit de la publicada: no puedo decir qué ha cambiado desde ella.\n  Este es %s.\n", r.m.Commit)
	} else {
		if _, err := r.git("merge-base", "--is-ancestor", r.antes, r.m.Commit); err != nil {
			c.printf("  AVISO: la publicada no está en la historia de esta; puede llevar cambios que aquí no están.\n")
		}
		out, err := r.git("log", "--format=%h %an: %s", r.antes+".."+r.m.Commit)
		if err != nil {
			return err
		}
		if out == "" {
			c.printf("  Ninguno: es el mismo código, compilado otra vez.\n")
		} else {
			lines := strings.Split(limpio(out), "\n")
			for _, l := range lines[:min(len(lines), maxCommits)] {
				c.printf("  %s\n", l)
			}
			if n := len(lines) - maxCommits; n > 0 {
				c.printf("  … y %d más\n", n)
			}
		}
	}
	if out, err := r.git("for-each-ref", "--contains", r.m.Commit, "--format=%(refname)", "refs/heads"); err == nil && out == "" {
		c.printf("  AVISO: ese commit no está en ninguna rama de este PC. Si no lo has subido desde otro sitio, no lo apruebes.\n")
	}
	if head, err := r.git("rev-parse", refMain); err == nil && head != r.m.Commit {
		c.printf("  Nota: en main hay commits más nuevos que este borrador.\n")
	}

	if err := r.resumenCambios(); err != nil {
		return err
	}

	c.printf("\n== Qué se reinicia\n  %s\n", r.reinicios())

	if !slices.EqualFunc(r.acepta, r.aceptara, func(a, b firma.PublicKey) bool { return a.Encode() == b.Encode() }) {
		c.printf("\n== CAMBIA QUIÉN PUEDE APROBAR DESPLIEGUES\n  Desde esta versión el móvil aceptará solo estas claves. Comprueba que son las de tu %s:\n", ficheroPublicas)
		for _, k := range r.aceptara {
			c.printf("  - %s: %s\n", k.Name, k.Encode())
		}
	}
	var otros []string
	for _, a := range r.m.Artifacts {
		if a.Name != paqueteMovil && a.Name != "checksums.txt" {
			otros = append(otros, a.Name)
		}
	}
	if len(otros) > 0 {
		c.printf("\n== Sin comprobar\n  Estos ficheros no son del móvil y no los he recompilado: %s\n", strings.Join(otros, ", "))
	}
	return nil
}

// resumenCambios cuenta qué cambia en la base de datos, en los paquetes de fuera y
// en lo que hace los despliegues.
func (r *revision) resumenCambios() error {
	c := r.c
	if r.antes == "" {
		return nil
	}
	cambios, err := r.cambios("--no-renames")
	if err != nil {
		return err
	}
	c.printf("\n== Base de datos\n")
	var delicadas, hay bool
	for _, f := range cambios {
		for _, p := range codigoHerramientas {
			r.propia = r.propia || strings.HasPrefix(f.path, p) && f.path != rutaClaves
		}
		p := reMigracion.FindStringSubmatch(f.path)
		if p == nil {
			continue
		}
		hay = true
		switch f.estado {
		case "D":
			c.printf("  AVISO: %s: %s ya no está. No debería borrarse una migración.\n", p[1], limpio(p[2]))
			delicadas = true
			continue
		case "A":
		default:
			c.printf("  AVISO: %s: %s ha cambiado, y donde ya se aplicó no se vuelve a aplicar.\n", p[1], limpio(p[2]))
			delicadas = true
			continue
		}
		class := ""
		for _, mg := range r.m.Migrations[p[1]] {
			if mg.File == p[2] {
				class = mg.Class
			}
		}
		texto := map[string]string{
			"":         "sin clase: no se sabe si borra o cambia datos; mírala antes de seguir",
			"expand":   "añade; se puede volver a la versión anterior",
			"data":     "REESCRIBE DATOS que ya hay",
			"contract": "BORRA O RESTRINGE; la versión anterior puede dejar de funcionar",
		}[class]
		c.printf("  %s: %s — %s\n", p[1], limpio(p[2]), texto)
		delicadas = delicadas || class != "expand"
	}
	if !hay {
		c.printf("  Sin migraciones nuevas.\n")
	}
	if delicadas {
		c.printf("  Volver a la versión anterior no deshace esto. Antes de seguir, comprueba que hay una copia de seguridad de hoy.\n")
	}

	viejo, err := r.fichero(r.antes, "deploy/apps.json")
	if err != nil {
		return err
	}
	if viejo != "" {
		vs, err := vendors([]byte(viejo))
		if err != nil {
			return err
		}
		if !slices.Equal(vs, r.m.Vendor) {
			c.printf("\n== Paquetes de otros repositorios\n  Este PC no los comprueba por dentro, solo que el móvil baje exactamente estos.\n")
			for _, v := range vs {
				if !slices.Contains(r.m.Vendor, v) {
					c.printf("  - sale  %s (%s…)\n", limpio(v.Name), limpio(v.SHA256[:min(12, len(v.SHA256))]))
				}
			}
			for _, v := range r.m.Vendor {
				if !slices.Contains(vs, v) {
					c.printf("  - entra %s (%s…)\n", v.Name, v.SHA256[:12])
				}
			}
		}
	}
	return r.resumenMaquinaria()
}

// cambio es un fichero distinto entre la publicada y el borrador.
type cambio struct{ estado, path, antes string } // antes, si estaba en otro sitio

// cambios los pide con -z: sin eso git escribe entre comillas los nombres con eñes o
// tildes, y no se reconocería la carpeta.
func (r *revision) cambios(opciones ...string) ([]cambio, error) {
	out, err := r.git(slices.Concat([]string{"diff", "--name-status", "-z"}, opciones, []string{r.antes, r.m.Commit})...)
	if err != nil {
		return nil, err
	}
	// En pantalla, uno con un salto de línea parecería otra cosa.
	out = strings.NewReplacer("\n", "?", "\t", "?").Replace(out)
	var list []cambio
	for f := strings.Split(out, "\x00"); len(f) > 1; {
		if strings.HasPrefix(f[0], "R") && len(f) > 2 {
			list, f = append(list, cambio{f[0], f[2], f[1]}), f[3:]
		} else {
			list, f = append(list, cambio{f[0], f[1], ""}), f[2:]
		}
	}
	return list, nil
}

// codigoHerramientas es lo que se compila en release y copias, las que ven la frase de
// paso (herramientas).
var codigoHerramientas = []string{"cmd/release/", "cmd/copias/", "platform/firma/", "platform/builds/", "platform/seal/", "go.mod", "go.sum"}

// maquinaria es lo que decide qué llega al móvil y cómo se instala. Con las carpetas de
// antes, para que se vea también lo que sale de ellas.
var maquinaria = []string{
	".github/", "deploy/", "tools/", "go.mod", "go.sum", "cmd/release/", "cmd/hs/",
	"internal/updater/", "cmd/updater/", "platform/firma/", "platform/builds/", "platform/version/",
}

const maxMaquinaria = 60

func (r *revision) resumenMaquinaria() error {
	c := r.c
	// Con los cambios de sitio: un fichero movido y cambiado, visto como uno que sale y
	// otro que entra, no dejaría ver el cambio.
	cambios, err := r.cambios("-M", "-l10000")
	if err != nil {
		return err
	}
	es := func(path string) bool {
		return slices.ContainsFunc(maquinaria, func(p string) bool { return strings.HasPrefix(path, p) })
	}
	var cambian []string
	movidos := map[string]int{}
	for _, f := range cambios {
		path, antes := limpio(f.path), limpio(f.antes)
		switch {
		case !es(f.path) && !es(f.antes):
		case f.estado == "R100":
			movidos[ruta.Dir(antes)+"/ → "+ruta.Dir(path)+"/"]++
		case f.estado == "A":
			cambian = append(cambian, path+" (nuevo)")
		case f.estado == "D":
			cambian = append(cambian, path+" (borrado)")
		case antes != "":
			cambian = append(cambian, path+" (estaba en "+antes+")")
		default:
			cambian = append(cambian, path)
		}
	}
	if len(cambian)+len(movidos) == 0 {
		return nil
	}
	c.printf("\n== Cambia lo que hace los despliegues o las dependencias\n")
	for _, f := range cambian[:min(len(cambian), maxMaquinaria)] {
		c.printf("  %s\n", f)
	}
	if n := len(cambian) - maxMaquinaria; n > 0 {
		c.printf("  … y %d más\n", n)
	}
	for _, m := range slices.Sorted(maps.Keys(movidos)) {
		c.printf("  Solo cambian de sitio, sin tocarlos: %d de %s\n", movidos[m], m)
	}
	c.printf("  Para verlo: git diff -M %s %s -- <fichero>\n", r.antes[:12], r.m.Commit[:12])
	return nil
}

// reinicios dice qué programas cambian respecto a la publicada, que son los que el móvil
// reinicia (internal/updater/seleccion.go). Allí se reinicia también lo que no esté en
// marcha, lo que lleve muchas versiones sin hacerlo y lo que no se sepa qué es.
func (r *revision) reinicios() string {
	if r.anterior == "" {
		return "Todo: es la primera."
	}
	antes, por := r.paqueteAnterior()
	if por != "" {
		return por
	}
	cambian := builds.Changed(antes.builds, r.p.builds)
	// Lo que dice apps.json de una app va a su script de arranque, y la pasarela lo lee.
	// Las de otros repositorios (Dossier) se reinician siempre.
	apps, err1 := fichas(r.p.apps)
	viejas, err2 := fichas(antes.apps)
	if err := errors.Join(err1, err2); err != nil {
		return "No entiendo apps.json: " + limpio(err.Error())
	}
	if !bytes.Equal(r.p.apps, antes.apps) {
		cambian = append(cambian, "gateway")
	}
	for name, f := range apps {
		if f.kind != "" || viejas[name] != f {
			cambian = append(cambian, limpio(name))
		}
	}
	slices.Sort(cambian)
	cambian = slices.Compact(cambian)
	var siguen, quitan []string
	for _, name := range slices.Sorted(maps.Keys(r.p.builds.Units)) {
		if !slices.Contains(cambian, name) {
			siguen = append(siguen, name)
		}
	}
	cambian = slices.DeleteFunc(cambian, func(name string) bool {
		if r.p.builds.ID(name) != "" || apps[name] != (ficha{}) {
			return false
		}
		quitan = append(quitan, name)
		return true
	})
	s := "Nada: ningún programa cambia."
	if len(cambian) > 0 {
		s = "Cambian y se reinician: " + strings.Join(cambian, ", ") + "."
	}
	if len(quitan) > 0 {
		s += "\n  Ya no están: " + strings.Join(quitan, ", ") + "."
	}
	if len(siguen) > 0 {
		s += "\n  Siguen iguales: " + strings.Join(siguen, ", ") + "."
	}
	return s
}

// paqueteAnterior lee el paquete de la publicada. Si no se puede comparar con él,
// devuelve por qué.
func (r *revision) paqueteAnterior() (*paquete, string) {
	const todo = " Como en cada despliegue hasta ahora, se reinicia todo."
	m, dir := r.base, filepath.Join(r.tmp, "anterior")
	if m == nil {
		return nil, "La publicada no tiene " + firma.ManifestName + ": no puedo decirlo programa a programa." + todo
	}
	if m.Units["hs"] == "" {
		return nil, fmt.Sprintf("Todo: la publicada lleva %d binarios, uno por programa, y desde esta van todos en uno, hs.", len(m.Units))
	}
	if _, err := r.gh("release", "download", r.anterior, "--pattern", paqueteMovil, "--dir", dir); err != nil {
		return nil, "No he podido descargar el paquete de la publicada para compararlo: " + limpio(err.Error())
	}
	file := filepath.Join(dir, paqueteMovil)
	sum, size, err := huella(file)
	if err == nil {
		err = m.Check(paqueteMovil, size, sum)
	}
	var p *paquete
	if err == nil {
		p, err = abrirPaquete(file, "")
	}
	if err == nil && p.builds == nil {
		err = fmt.Errorf("no lleva %s", builds.FileName)
	}
	if err != nil {
		return nil, "No puedo comparar con el paquete de la publicada: " + limpio(err.Error()) + "." + todo
	}
	return p, ""
}

// ficha es lo que dice apps.json de una app.
type ficha struct{ kind, texto string }

func fichas(apps []byte) (map[string]ficha, error) {
	var a struct {
		Apps []json.RawMessage `json:"apps"`
	}
	if err := json.Unmarshal(apps, &a); err != nil {
		return nil, err
	}
	m := map[string]ficha{}
	for _, raw := range a.Apps {
		var f struct{ Name, Kind string }
		var b bytes.Buffer
		if err := errors.Join(json.Unmarshal(raw, &f), json.Compact(&b, raw)); err != nil {
			return nil, err
		}
		m[f.Name] = ficha{f.Kind, b.String()}
	}
	return m, nil
}

// publicar firma y publica. Quien comprueba la firma es la versión que ya está en el
// móvil, con sus claves; la que se publica trae las suyas para la siguiente vez.
func (r *revision) publicar(a *almacen, o opcionesAprobar) error {
	c := r.c
	if len(r.aceptara) == 0 {
		c.printf("\nTodavía no hay claves de firma en %s: se publica SIN FIRMA, como hasta ahora.\nCuando quieras empezar a firmar: go run ./cmd/release claves\n", rutaClaves)
		if err := r.confirmar(); err != nil {
			return err
		}
		return r.sacar(a, o, "sin firma")
	}
	pub, err := a.publicas()
	if err != nil {
		return err
	}
	// La clave tiene que valer para la versión de antes (si ya exigía firma). Y
	// además hay que tener una de las de esta, o sería la última que se puede
	// aprobar: se prueba abriéndola, no mirando la lista.
	exige := r.acepta
	if len(exige) == 0 {
		exige = r.aceptara
	}
	c.printf("\nPara aprobarla, escribe la frase de paso (no se ve nada mientras escribes).\n")
	pass, err := c.secreto("Frase de paso: ")
	if err != nil {
		return err
	}
	var sig []byte
	var usada string
	var seguira bool
	var fallos []error
	for _, k := range []struct{ file, pub, name string }{{ficheroActual, pub.Actual, "actual"}, {ficheroSiguiente, pub.Siguiente, "siguiente"}} {
		firmaHoy, firmaLuego := contiene(exige, k.pub), contiene(r.aceptara, k.pub)
		if !(firmaHoy && sig == nil) && !(firmaLuego && !seguira) {
			continue
		}
		priv, err := a.claveFirma(k.file, pass)
		if err == nil && publica(priv) != k.pub {
			err = fmt.Errorf("%s no es la pareja de su clave pública", k.file)
		}
		if err != nil {
			fallos = append(fallos, err)
			continue
		}
		seguira = seguira || firmaLuego
		if firmaHoy && sig == nil {
			sig, usada = firma.Sign(r.bytes, priv), k.name
		}
	}
	if sig == nil {
		return errors.Join(append([]error{errors.New("ninguna de tus claves es de las que acepta la versión publicada")}, fallos...)...)
	}
	if !seguira {
		return errors.Join(append([]error{fmt.Errorf("no tienes ninguna de las claves que pone esta versión en %s: después de instalarla no podrías aprobar ninguna otra", rutaClaves)}, fallos...)...)
	}
	if _, err := firma.Verify(r.bytes, sig, exige); err != nil {
		return err
	}
	if len(r.acepta) == 0 {
		if err := a.exigeOtraCopia(c, pub, pass); err != nil {
			return err
		}
	}
	if err := r.confirmar(); err != nil {
		return err
	}
	file := filepath.Join(r.tmp, firma.SigName)
	if err := os.WriteFile(file, sig, 0o600); err != nil {
		return err
	}
	if _, err := r.gh("release", "upload", r.tag, file, "--clobber"); err != nil {
		return err
	}
	return r.sacar(a, o, "firmada con la clave "+usada)
}

func (r *revision) confirmar() error {
	ok, err := r.c.confirma("\n¿Publico " + r.tag + "? El móvil la instalará en unos minutos. Escribe sí: ")
	if err != nil {
		return err
	}
	if !ok {
		return errors.New("cancelado; el borrador sigue ahí")
	}
	return nil
}

func (r *revision) sacar(a *almacen, o opcionesAprobar, como string) error {
	if _, err := r.gh("release", "edit", r.tag, "--draft=false", "--latest"); err != nil {
		return fmt.Errorf("no se ha podido publicar; se puede repetir la orden: %w", err)
	}
	r.c.printf("\nPublicada %s, %s. El resultado se ve en el panel, en Despliegues; si algo falla, el móvil vuelve solo a la anterior.\n", r.tag, como)
	if _, err := os.Stat(a.herramienta("release")); err == nil && r.propia {
		r.c.printf("\nEsta versión cambia también la herramienta de aprobar o la de las copias. Si has mirado esos cambios, guarda la nueva: git pull, y go run ./cmd/release instalar\n")
	}
	if len(r.noCuadran) > 0 {
		como += "; no cuadraba: " + o.motivo
	}
	if o.sinFirma != "" {
		como += "; la publicada, sin firma: " + o.sinFirma
	}
	// ultimaAprobada lee estas líneas.
	a.apuntar(fmt.Sprintf("%s %s %s %s", time.Now().Format(time.RFC3339), r.tag, r.m.Commit, como))
	return nil
}

// ultimaAprobada es la última release que consta en aprobaciones.log y su commit; vacía,
// si no consta ninguna.
func (a *almacen) ultimaAprobada() (tag, commit string) {
	b, err := os.ReadFile(a.path("aprobaciones.log"))
	if err != nil {
		return "", ""
	}
	for line := range strings.Lines(string(b)) {
		f := strings.Fields(line)
		if len(f) < 3 || len(f[2]) != 40 || !strings.HasPrefix(f[2], f[1][strings.LastIndexByte(f[1], '-')+1:]) {
			continue
		}
		if _, ok := firma.TagTime(f[1]); ok {
			tag, commit = f[1], f[2]
		}
	}
	return tag, commit
}

// apuntar deja constancia de lo aprobado en este PC. No es imprescindible: si no hay
// carpeta de claves o no se puede escribir, se publica igual.
func (a *almacen) apuntar(line string) {
	f, err := os.OpenFile(a.path("aprobaciones.log"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	fmt.Fprintln(f, strings.ReplaceAll(limpio(line), "\n", " "))
}

// leerTope lee un fichero de fuera que no puede medir más de tope.
func leerTope(file string, tope int64) ([]byte, error) {
	st, err := os.Stat(file)
	if err != nil {
		return nil, err
	}
	if st.Size() > tope {
		return nil, fmt.Errorf("%s mide %d bytes, demasiado", filepath.Base(file), st.Size())
	}
	return os.ReadFile(file)
}
