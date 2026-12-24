package main

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"filippo.io/age"

	"homeserver/cmd/copias/formato"
	"homeserver/platform/seal"
)

// ensayar es el nivel 3: restaura la copia entera en un PostgreSQL 18 desechable
// y comprueba que se podría volver a levantar el servidor con ella.
//
// No escribe nada descifrado en el disco, ni siquiera un momento: la copia se lee
// dos veces (una para comprobarla y quedarse con las claves en memoria, otra para
// pasar el volcado directamente a pg_restore), los libros se descifran y se tiran,
// y la base de datos vive en la memoria del contenedor (postgres.go). Así no hay
// un directorio temporal que borrar ni que se pueda quedar.
//
// De lo que se descifra no se enseña nada: solo nombres de tablas y cuántas filas.
func ensayar(ctx context.Context, ruta, objetos string, ids []age.Identity, ram string, out io.Writer) (err error) {
	inicio := time.Now()
	paso := func(f string, a ...any) {
		fmt.Fprintf(out, "[%4.0f s] %s\n", time.Since(inicio).Seconds(), fmt.Sprintf(f, a...))
	}
	c, err := leerCopia(ctx, ruta, ids, "")
	if err != nil {
		return err
	}
	if err := c.comprobar(); err != nil {
		return err
	}
	if c.manifiesto != nil {
		paso("La copia se abre y sus %d ficheros y %d claves son los que salieron del móvil.", len(c.ficheros), len(c.manifiesto.Claves))
	} else {
		paso("La copia se abre y se lee hasta el final: %d ficheros. Es de las de antes, sin manifiesto.", len(c.ficheros))
	}
	libros, err := leerLibros(ctx, c, objetos, ids, "")
	if err != nil {
		return err
	}
	if c.manifiesto != nil {
		paso("Están los %d libros y se descifran.", libros)
	}
	recuentos, err := c.recuentos()
	if err != nil {
		return err
	}

	pg, err := arrancarPostgres(ctx, ram)
	if err != nil {
		return err
	}
	defer func() {
		if cerr := pg.quitar(); cerr != nil {
			err = errors.Join(err, cerr)
		} else {
			paso("Quitado el PostgreSQL de prueba, con todo lo que tenía.")
		}
	}()
	paso("PostgreSQL %s de prueba en marcha, en memoria y sin red.", pg.version)

	roles, conRoles := c.pequenos[formato.NombreRoles]
	if conRoles {
		if err := pg.roles(ctx, roles); err != nil {
			return err
		}
		paso("Roles restaurados.")
	} else {
		paso("AVISO: la copia no lleva los roles; se restaura sin dueños ni permisos.")
	}
	restaurando := time.Now()
	err = abrirCopia(ctx, ruta, ids, func(h *tar.Header, r io.Reader) error {
		if h.Name != formato.NombreDump {
			return nil
		}
		return pg.restaurar(ctx, r, conRoles)
	})
	if err != nil {
		return err
	}
	paso("Base de datos restaurada sin errores en %.0f s.", time.Since(restaurando).Seconds())

	filas, err := pg.contar(ctx)
	if err != nil {
		return err
	}
	var total int64
	for _, n := range filas {
		total += n
	}
	if recuentos == nil {
		paso("AVISO: la copia no dice cuántas filas tenía cada tabla; no hay con qué comparar. Restauradas: %d tablas y %d filas.", len(filas), total)
	} else {
		if err := compararFilas(recuentos, filas); err != nil {
			return err
		}
		paso("Cuadran las %d tablas y sus %d filas.", len(filas), total)
	}
	if err := abrirSellados(ctx, pg, c, paso); err != nil {
		return err
	}
	dura := time.Since(inicio).Round(time.Second)
	paso("Ensayo correcto: con esta copia se puede volver a levantar el servidor. Duración: %s.", dura)
	return apuntarEnsayo(ruta, ensayo{Fecha: time.Now().UTC().Truncate(time.Second), Copia: filepath.Base(ruta), Segundos: int(dura.Seconds()), Tablas: len(filas), Filas: total})
}

// ficheroEnsayo queda junto a las copias: recoger-copias.ps1 mira la fecha para
// recordar el siguiente.
const ficheroEnsayo = "ensayo.json"

type ensayo struct {
	Fecha    time.Time `json:"fecha"`
	Copia    string    `json:"copia"`
	Segundos int       `json:"segundos"`
	Tablas   int       `json:"tablas"`
	Filas    int64     `json:"filas"`
}

func apuntarEnsayo(copia string, e ensayo) error {
	b, err := json.MarshalIndent(e, "", " ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(filepath.Dir(copia), ficheroEnsayo), b, 0o600)
}

func compararFilas(quiere map[string]rango, hay map[string]int64) error {
	var mal []string
	for t, r := range quiere {
		n, ok := hay[t]
		switch {
		case !ok:
			mal = append(mal, t+": falta")
		case n < r.min || n > r.max:
			antes := strconv.FormatInt(r.min, 10)
			if r.max != r.min {
				antes += " a " + strconv.FormatInt(r.max, 10)
			}
			mal = append(mal, fmt.Sprintf("%s: %d filas y en el móvil %s", t, n, antes))
		}
	}
	for t := range hay {
		if _, ok := quiere[t]; !ok {
			mal = append(mal, t+": no estaba en el móvil")
		}
	}
	if len(mal) == 0 {
		return nil
	}
	slices.Sort(mal)
	return fmt.Errorf("los recuentos no cuadran:\n  %s", strings.Join(mal, "\n  "))
}

// contextos dice con qué contexto (seal.Box.Seal) se cifra cada columna, si no es
// el de casi todas: «<app>/<tabla>». Es lo mismo que App.Keys.Contexts en cada
// app. Con "" no se prueba, porque cambia de una fila a otra. Si falta alguna, el
// ensayo lo dice, pero solo falla si de una app no se abre nada.
var contextos = map[string]string{
	"agenda.users.prefs_sealed":       "agenda/prefs",
	"coche.prices.sealed":             "",
	"entreno.body_logs.sealed":        "entreno/body",
	"entreno.custom_exercises.sealed": "entreno/custom",
	"entreno.food_logs.sealed":        "entreno/meal",
	"entreno.foods.sealed":            "entreno/food",
	"entreno.nutrition_goals.sealed":  "entreno/goals",
	"leer.articles.body":              "leer/articles.body",
	"series.posters.sealed":           "",
}

// correo son las credenciales del correo, que van con otra clave y sin contexto
// (apps/agenda/crypt.go).
const (
	columnaCorreo = "agenda.mail_accounts.secret"
	claveCorreo   = "data/agenda/clave-correo"
)

// abrirSellados abre con la clave de cada app un valor de cada columna cifrada. El
// contenido no sale de aquí.
func abrirSellados(ctx context.Context, pg *postgres, c *copia, paso func(string, ...any)) error {
	columnas, err := pg.selladas(ctx)
	if err != nil {
		return err
	}
	type cuenta struct{ abiertas, vacias, sinProbar, cerradas []string }
	apps := map[string]*cuenta{}
	var orden, errores []string
	for _, col := range columnas {
		app := col[0]
		nombre := strings.Join(col[:], ".")
		clave := "data/" + app + "/" + seal.KeyFile
		if nombre == columnaCorreo {
			clave = claveCorreo
		}
		id := app
		if nombre == columnaCorreo {
			id = app + " (contraseñas del correo)"
		}
		a := apps[id]
		if a == nil {
			a = &cuenta{}
			apps[id] = a
			orden = append(orden, id)
		}
		que, distinto := contextos[nombre]
		if !distinto {
			que = app + "/" + col[1]
		}
		if que == "" {
			a.sinProbar = append(a.sinProbar, nombre)
			continue
		}
		valores, err := pg.valores(ctx, col)
		if err != nil {
			return err
		}
		if len(valores) == 0 {
			a.vacias = append(a.vacias, nombre)
			continue
		}
		llave, ok := c.pequenos[clave]
		if !ok {
			errores = append(errores, fmt.Sprintf("%s: hay datos cifrados y en la copia falta %s", nombre, clave))
			continue
		}
		if abre(llave, nombre == columnaCorreo, que, valores) {
			a.abiertas = append(a.abiertas, nombre)
		} else {
			a.cerradas = append(a.cerradas, nombre)
		}
	}
	for _, app := range orden {
		a := apps[app]
		switch {
		case len(a.abiertas) > 0:
			paso("%s: su clave abre lo cifrado en %d columnas (%d vacías, %d sin probar).", app, len(a.abiertas), len(a.vacias), len(a.sinProbar))
			if len(a.cerradas) > 0 {
				paso("AVISO: %s: no se abre nada de %s. O se cifra con otro contexto (cmd/copias/ensayo.go) o está dañado.", app, strings.Join(a.cerradas, ", "))
			}
		case len(a.cerradas) > 0:
			errores = append(errores, fmt.Sprintf("%s: su clave no abre nada de lo cifrado (%s)", app, strings.Join(a.cerradas, ", ")))
		default:
			paso("%s: no tiene nada cifrado que probar.", app)
		}
	}
	if len(errores) > 0 {
		return errors.New(strings.Join(errores, "\n"))
	}
	return nil
}

func abre(llave []byte, correo bool, contexto string, valores [][]byte) bool {
	if correo {
		block, err := aes.NewCipher(llave)
		if err != nil {
			return false
		}
		aead, err := cipher.NewGCM(block)
		if err != nil {
			return false
		}
		return slices.ContainsFunc(valores, func(v []byte) bool {
			if len(v) < aead.NonceSize() {
				return false
			}
			_, err := aead.Open(nil, v[:aead.NonceSize()], v[aead.NonceSize():], nil)
			return err == nil
		})
	}
	box, err := seal.New(llave)
	if err != nil {
		return false
	}
	return slices.ContainsFunc(valores, func(v []byte) bool {
		_, err := box.Open(contexto, v)
		return err == nil
	})
}

// valores son los últimos de una columna cifrada: basta con que se abra uno.
func (p *postgres) valores(ctx context.Context, col [3]string) ([][]byte, error) {
	b, err := p.psql(ctx, fmt.Sprintf("SELECT encode(%s, 'hex') FROM %s.%s WHERE %s IS NOT NULL ORDER BY ctid DESC LIMIT 20;",
		ident(col[2]), ident(col[0]), ident(col[1]), ident(col[2])))
	if err != nil {
		return nil, err
	}
	var out [][]byte
	for _, l := range bytes.Fields(b) {
		v, err := hex.DecodeString(string(l))
		if err != nil {
			return nil, errors.New("respuesta de psql que no se entiende")
		}
		out = append(out, v)
	}
	return out, nil
}

// selladas son las columnas bytea de las apps, que no guardan en bytea nada que
// no esté cifrado (platform_meta es de la plataforma, y no lo está). Solo las de
// las apps que tienen clave: Dossier lleva las suyas.
func (p *postgres) selladas(ctx context.Context) ([][3]string, error) {
	b, err := p.psql(ctx, `SELECT n.nspname, c.relname, a.attname
		FROM pg_attribute a JOIN pg_class c ON c.oid = a.attrelid JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE c.relkind = 'r' AND a.atttypid = 'bytea'::regtype AND a.attnum > 0 AND NOT a.attisdropped
			AND n.nspname !~ '^pg_' AND n.nspname <> 'information_schema' AND n.nspname <> 'dossier' AND c.relname <> 'platform_meta'
		ORDER BY 1, 2, 3;`)
	if err != nil {
		return nil, err
	}
	var out [][3]string
	for _, l := range lineas(b) {
		f := strings.Split(l, "\t")
		if len(f) != 3 {
			return nil, errors.New("respuesta de psql que no se entiende")
		}
		out = append(out, [3]string(f))
	}
	return out, nil
}
