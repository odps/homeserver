package main

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"homeserver/platform/builds"
)

// builds.json dice, por cada programa del móvil, qué código es: un hash de todo lo que
// entra en él. Todos van en el mismo binario, bin/hs, que cambia en cada release; con
// esto el updater solo reinicia los que han cambiado de verdad (platform/builds). Sale
// del código, sin compilar, y el PC lo vuelve a calcular en vez de fiarse de CI.
//
// En el hash de un programa entran:
//   - su paquete y todos los que importa: los ficheros que se compilan o se incrustan,
//     si son de este repositorio, y la versión y la suma de su módulo, si no;
//   - lo que cmd/hs ejecuta sea cual sea el programa: su código y todo lo que importa.
//     Un paquete al que solo llega cmd/hs se inicializa en todos los procesos, así que
//     cuenta en todos. Las listas de apps y de servicios (apps.go y servicios.go) no
//     cuentan enteras, o una app nueva los reiniciaría a todos: cuenta la línea del
//     programa. Que el paquete de una app no haga nada al inicializarse en el proceso
//     de otra lo vigila cmd/hs/init_test.go;
//   - la versión de Go, la plataforma y las opciones de compilar.
//
// Aquí no se ejecuta nada del código que se mira: «go list» solo lo lee.

// recetaBuilds cambia si se cambia lo que entra en el hash o cómo se escribe.
const recetaBuilds = "homeserver-build 1"

// opcionesGo son las opciones de compilar que cambian el binario.
type opcionesGo struct{ ldflags, tags string }

func (o opcionesGo) args() []string {
	args := []string{"-trimpath", "-buildvcs=false", "-ldflags", o.ldflags}
	if o.tags != "" {
		args = append(args, "-tags", o.tags)
	}
	return args
}

// opcionesHs son las de cmd/hs. Las de Tailscale están en opcionesTailscale.
var opcionesHs = opcionesGo{ldflags: ldflags}

const (
	dirHs     = "cmd/hs"
	listaApps = "apps.go"
	listaServ = "servicios.go"
)

// huellas calcula el hash de cada programa con el código de raiz.
func huellas(run ejecutor, raiz string) (map[string]string, error) {
	textos, err := recetas(run, raiz)
	if err != nil {
		return nil, err
	}
	ids := map[string]string{}
	for name, text := range textos {
		sum := sha256.Sum256([]byte(text))
		ids[name] = hex.EncodeToString(sum[:])
	}
	return ids, nil
}

// enseñarBuilds escribe builds.json, o lo que entra en el hash de un programa: con eso,
// de CI y de aquí, se ve en qué se diferencian.
func enseñarBuilds(c *consola, run ejecutor, raiz, detalle string) error {
	if detalle != "" {
		textos, err := recetas(run, raiz)
		if err == nil && textos[detalle] == "" {
			err = fmt.Errorf("no hay ningún programa %q", detalle)
		}
		if err == nil {
			c.printf("%s", textos[detalle])
		}
		return err
	}
	ids, err := huellas(run, raiz)
	if err != nil {
		return err
	}
	b, err := builds.New(ids).Encode()
	if err == nil {
		c.printf("%s", b)
	}
	return err
}

// recetas es lo que entra en cada hash, para poder ver en qué se diferencian dos.
func recetas(run ejecutor, raiz string) (map[string]string, error) {
	if _, err := os.Lstat(filepath.Join(raiz, "vendor")); err == nil {
		// Go compilaría eso, y aquí solo se miran las versiones de go.mod.
		return nil, errors.New("hay una carpeta vendor, y builds.json no la tiene en cuenta")
	}
	env, err := entornoGo(run, raiz)
	if err != nil {
		return nil, err
	}
	out, err := run(raiz, env, "go", "env", "GOVERSION")
	if err != nil {
		return nil, err
	}
	version := strings.TrimSpace(string(out))

	progs, comunes, sinAlias, err := programas(raiz)
	if err != nil {
		return nil, err
	}
	m := &mirador{sumas: map[string]string{}}
	pkgs, err := m.paquetes(run, raiz, env, opcionesHs, "./"+dirHs)
	if err != nil {
		return nil, err
	}
	hs := pkgs[len(pkgs)-1]
	for _, f := range []string{listaApps, listaServ} {
		if !slices.Contains(hs.GoFiles, f) {
			return nil, fmt.Errorf("%s/%s no se compila", dirHs, f)
		}
	}
	for _, p := range pkgs {
		if slices.Contains(sinAlias, p.ImportPath) && p.Name != path.Base(p.ImportPath) {
			return nil, fmt.Errorf("el paquete de %s se llama %s: en las listas de %s no se sabría cuál es cada uno", p.ImportPath, p.Name, dirHs)
		}
	}
	textos := map[string]string{}
	for name, p := range progs {
		textos[name], err = m.receta(name, version, opcionesHs, pkgs, append([]string{p.paquete}, comunes...),
			fmt.Sprintf("programa %q %s.%s\n", p.lista, p.paquete, p.función))
		if err != nil {
			return nil, err
		}
	}
	o, err := opcionesTailscale(raiz)
	if err != nil {
		return nil, err
	}
	for _, name := range tailscale {
		if textos[name] != "" {
			return nil, fmt.Errorf("%s/%s y Tailscale darían el mismo programa, %s", dirHs, listaServ, name)
		}
		pkgs, err := m.paquetes(run, filepath.Join(raiz, "tools", "tailscale"), env, o, paqueteTailscale+name)
		if err != nil {
			return nil, err
		}
		if textos[name], err = m.receta(name, version, o, pkgs, []string{paqueteTailscale + name}, ""); err != nil {
			return nil, err
		}
	}
	return textos, nil
}

// programa es una línea de las listas de cmd/hs.
type programa struct{ lista, paquete, función string }

// programas lee de cmd/hs qué apps y servicios lleva, por su nombre, y qué paquetes
// importa además de los suyos (comunes). Un import sin alias se da por hecho que se llama
// como su carpeta; sinAlias son esos, para comprobarlo con go list.
//
// Las dos listas solo pueden llevar imports y su mapa, escrito tal cual: lo que haya
// ahí no entra en el hash de los demás programas, y tiene que verse aquí.
func programas(raiz string) (progs map[string]programa, comunes, sinAlias []string, err error) {
	files, err := filepath.Glob(filepath.Join(raiz, filepath.FromSlash(dirHs), "*.go"))
	if err != nil {
		return nil, nil, nil, err
	}
	progs = map[string]programa{}
	vistas := 0
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		mapa := map[string]string{listaApps: "apps", listaServ: "services"}[filepath.Base(file)]
		mode := parser.ImportsOnly
		if mapa != "" {
			mode = parser.ParseComments | parser.SkipObjectResolution
			vistas++
		}
		f, err := parser.ParseFile(token.NewFileSet(), file, nil, mode)
		if err != nil {
			return nil, nil, nil, err
		}
		imports := map[string]string{} // nombre → ruta
		for _, i := range f.Imports {
			p, err := strconv.Unquote(i.Path.Value)
			if err != nil {
				return nil, nil, nil, err
			}
			name := path.Base(p)
			if i.Name != nil {
				name = i.Name.Name
			}
			if mapa == "" || name == "_" || name == "." {
				comunes = append(comunes, p)
			} else {
				imports[name] = p
				if i.Name == nil {
					sinAlias = append(sinAlias, p)
				}
			}
		}
		if mapa == "" {
			continue
		}
		entries, err := entradas(f, mapa)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("%s/%s: %w", dirHs, filepath.Base(file), err)
		}
		usados := map[string]bool{}
		for name, sel := range entries {
			p := imports[sel[0]]
			if p == "" || progs[name].paquete != "" || !reUnidad.MatchString(name) || name == "hs" {
				return nil, nil, nil, fmt.Errorf("%s/%s: no entiendo %q", dirHs, filepath.Base(file), name)
			}
			usados[sel[0]] = true
			progs[name] = programa{lista: mapa, paquete: p, función: sel[1]}
		}
		for name, p := range imports {
			if !usados[name] {
				comunes = append(comunes, p)
			}
		}
	}
	if vistas != 2 || len(progs) == 0 {
		return nil, nil, nil, fmt.Errorf("en %s no están las listas de apps y servicios: es un código de antes de que todo fuera en un binario, y hay que usar la herramienta de entonces", dirHs)
	}
	return progs, comunes, sinAlias, nil
}

// entradas son las del mapa name, «"gastos": gastos.Spec», lo único que puede haber en
// el fichero además de los imports.
func entradas(f *ast.File, name string) (map[string][2]string, error) {
	raro := fmt.Errorf(`solo puede llevar imports y el mapa %s, con líneas «"nombre": paquete.Función»`, name)
	for _, g := range f.Comments {
		for _, c := range g.List {
			if strings.HasPrefix(c.Text, "//go:") || strings.HasPrefix(c.Text, "//line") || strings.HasPrefix(c.Text, "/*line") {
				return nil, raro
			}
		}
	}
	var lit *ast.CompositeLit
	for _, d := range f.Decls {
		g, ok := d.(*ast.GenDecl)
		if ok && g.Tok == token.IMPORT {
			continue
		}
		if !ok || g.Tok != token.VAR || len(g.Specs) != 1 || lit != nil {
			return nil, raro
		}
		v := g.Specs[0].(*ast.ValueSpec)
		if len(v.Names) != 1 || v.Names[0].Name != name || len(v.Values) != 1 {
			return nil, raro
		}
		if lit, ok = v.Values[0].(*ast.CompositeLit); !ok {
			return nil, raro
		}
	}
	if lit == nil {
		return nil, raro
	}
	m := map[string][2]string{}
	for _, e := range lit.Elts {
		kv, ok := e.(*ast.KeyValueExpr)
		if !ok {
			return nil, raro
		}
		k, ok1 := kv.Key.(*ast.BasicLit)
		sel, ok2 := kv.Value.(*ast.SelectorExpr)
		if !ok1 || !ok2 || k.Kind != token.STRING {
			return nil, raro
		}
		x, ok := sel.X.(*ast.Ident)
		key, err := strconv.Unquote(k.Value)
		if !ok || err != nil || m[key] != [2]string{} {
			return nil, raro
		}
		m[key] = [2]string{x.Name, sel.Sel.Name}
	}
	return m, nil
}

// paqueteGo es lo que se usa de «go list -json».
type paqueteGo struct {
	ImportPath, Name, Dir, DefaultGODEBUG string
	Standard                              bool
	Module                                *moduloGo
	Imports                               []string

	GoFiles, CgoFiles, CFiles, CXXFiles, MFiles, HFiles, FFiles, SFiles []string
	SwigFiles, SwigCXXFiles, SysoFiles, EmbedFiles                      []string
}

type moduloGo struct {
	Path, Version, Sum, GoVersion string
	Main                          bool
	Replace                       *moduloGo
}

const camposGo = "ImportPath,Name,Dir,DefaultGODEBUG,Standard,Module,Imports," +
	"GoFiles,CgoFiles,CFiles,CXXFiles,MFiles,HFiles,FFiles,SFiles,SwigFiles,SwigCXXFiles,SysoFiles,EmbedFiles"

// mirador recuerda el hash de los ficheros: casi todos los programas comparten paquetes.
type mirador struct{ sumas map[string]string }

// paquetes son pkg y todo lo que importa; pkg va el último.
func (m *mirador) paquetes(run ejecutor, dir string, env []string, o opcionesGo, pkg string) ([]*paqueteGo, error) {
	args := append([]string{"list", "-deps", "-json=" + camposGo}, o.args()...)
	out, err := run(dir, env, "go", append(args, pkg)...)
	if err != nil {
		return nil, err
	}
	var list []*paqueteGo
	for dec := json.NewDecoder(bytes.NewReader(out)); ; {
		p := &paqueteGo{}
		if err := dec.Decode(p); err == io.EOF {
			break
		} else if err != nil {
			return nil, fmt.Errorf("go list: %w", err)
		}
		list = append(list, p)
	}
	if len(list) == 0 {
		return nil, fmt.Errorf("go list no encuentra %s", pkg)
	}
	return list, nil
}

// receta escribe lo que entra en el hash del programa name: los paquetes de raices, lo
// que importan y, si viene de cmd/hs (extra no está vacío), el código de cmd/hs.
func (m *mirador) receta(name, version string, o opcionesGo, pkgs []*paqueteGo, raices []string, extra string) (string, error) {
	todos := map[string]*paqueteGo{}
	for _, p := range pkgs {
		todos[p.ImportPath] = p
	}
	main := pkgs[len(pkgs)-1]
	entran := map[string]bool{}
	pendientes := slices.Clone(raices)
	for len(pendientes) > 0 {
		p := pendientes[len(pendientes)-1]
		pendientes = pendientes[:len(pendientes)-1]
		switch {
		case p == "C" || p == "unsafe" || entran[p]:
			continue
		case todos[p] == nil:
			return "", fmt.Errorf("%s importa %s y go list no lo da", name, p)
		}
		entran[p] = true
		if !todos[p].Standard { // la biblioteca de Go va con su versión
			pendientes = append(pendientes, todos[p].Imports...)
		}
	}
	if extra != "" {
		entran[main.ImportPath] = true
	}

	var b strings.Builder
	fmt.Fprintf(&b, "%s\n%s%s android/arm64 CGO_ENABLED=0 %q\ngodebug %q\n", recetaBuilds, extra, version, o.args(), main.DefaultGODEBUG)
	mods := map[string]bool{}
	for _, ip := range slices.Sorted(maps.Keys(entran)) {
		p := todos[ip]
		if p.Standard {
			continue
		}
		mod := p.Module
		if mod == nil {
			return "", fmt.Errorf("go list no dice de qué módulo es %s", ip)
		}
		real := cmp.Or(mod.Replace, mod)
		if !mod.Main && real.Version != "" {
			if real.Sum == "" {
				return "", fmt.Errorf("go.sum no tiene la suma de %s %s", real.Path, real.Version)
			}
			mods[fmt.Sprintf("módulo %s %s %s %s\n", mod.Path, real.Path, real.Version, real.Sum)] = true
			continue
		}
		// De este repositorio, o de una carpeta que pone en su sitio un replace.
		fmt.Fprintf(&b, "paquete %s go%s\n", ip, real.GoVersion)
		files := slices.Concat(p.GoFiles, p.CgoFiles, p.CFiles, p.CXXFiles, p.MFiles, p.HFiles, p.FFiles, p.SFiles,
			p.SwigFiles, p.SwigCXXFiles, p.SysoFiles, p.EmbedFiles)
		if p == main {
			files = slices.DeleteFunc(files, func(f string) bool { return extra != "" && (f == listaApps || f == listaServ) })
			// El perfil con el que el compilador optimiza; go list no lo nombra.
			if _, err := os.Lstat(filepath.Join(p.Dir, "default.pgo")); err == nil {
				files = append(files, "default.pgo")
			}
		}
		for i, f := range files {
			files[i] = filepath.ToSlash(f)
		}
		slices.Sort(files)
		for _, f := range slices.Compact(files) {
			sum, err := m.suma(filepath.Join(p.Dir, filepath.FromSlash(f)))
			if err != nil {
				return "", err
			}
			fmt.Fprintf(&b, "  %q %s\n", f, sum)
		}
	}
	for _, l := range slices.Sorted(maps.Keys(mods)) {
		b.WriteString(l)
	}
	return b.String(), nil
}

// suma es el SHA-256 de un fichero tal como está en git: los de texto, con LF, aunque
// esta carpeta los tenga con finales de línea de Windows. Dos ficheros que solo se
// diferencien en eso darían lo mismo, pero deploy/build.sh no compila ninguno con
// finales de Windows.
func (m *mirador) suma(file string) (string, error) {
	if s := m.sumas[file]; s != "" {
		return s, nil
	}
	if st, err := os.Lstat(file); err != nil {
		return "", err
	} else if !st.Mode().IsRegular() {
		return "", fmt.Errorf("%s no es un fichero normal", file)
	}
	b, err := os.ReadFile(file)
	if err != nil {
		return "", err
	}
	if !bytes.ContainsRune(b, 0) && utf8.Valid(b) {
		b = bytes.ReplaceAll(b, []byte("\r\n"), []byte("\n"))
	}
	sum := sha256.Sum256(b)
	m.sumas[file] = hex.EncodeToString(sum[:])
	return m.sumas[file], nil
}
