package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"unicode"

	"filippo.io/age"

	"homeserver/platform/firma"
)

// Las claves privadas viven en %USERPROFILE%\.homeserver, cada una en un fichero
// cifrado con la misma frase de paso (age con scrypt). Son ficheros de age
// normales: sin esta herramienta se abren con «age -d».
const (
	ficheroActual    = "firma-actual.age"    // la que firma
	ficheroSiguiente = "firma-siguiente.age" // la de repuesto, que el móvil ya acepta
	ficheroCopias    = "copias.age"          // abre las copias de seguridad; primero, la de ahora
	ficheroPublicas  = "claves-publicas.json"

	// cabeceraFirma va delante de la semilla, para no confundir un fichero con otro.
	cabeceraFirma = "HOMESERVER-CLAVE-DE-FIRMA-1 "
	// contextoEnsayo no es el de firma: lo que se firma en el ensayo no sirve para
	// aprobar nada.
	contextoEnsayo = "homeserver-ensayo-v1\n"
)

// clavesPublicas es claves-publicas.json: nada de lo que lleva es secreto.
type clavesPublicas struct {
	Actual    string    `json:"firma_actual"`
	Siguiente string    `json:"firma_siguiente"`
	Copias    string    `json:"copias"`
	Creadas   time.Time `json:"creadas"`
}

type almacen struct {
	dir string
	// proteger deja la carpeta, y lo que se cree dentro, solo para esta cuenta.
	proteger func(dir string) error
	// otroDisco dice si dos carpetas están en discos distintos.
	otroDisco func(a, b string) bool
	// factor es el coste de scrypt (2^factor); los tests lo bajan.
	factor int
}

func almacenPropio() (*almacen, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	return &almacen{dir: filepath.Join(home, ".homeserver"), proteger: soloEstaCuenta, otroDisco: otraUnidad, factor: 18}, nil
}

func (a *almacen) path(name string) string { return filepath.Join(a.dir, name) }

func (a *almacen) crear(c *consola) error {
	for _, f := range []string{ficheroActual, ficheroSiguiente, ficheroCopias, ficheroPublicas} {
		if _, err := os.Lstat(a.path(f)); !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("ya hay claves en %s (%s) y no las toco: si se pierden, no se podrían abrir las copias hechas con ellas. Para comprobar que funcionan: go run ./cmd/release ensayo-claves. Para cambiar la de firma: go run ./cmd/release claves -rotar. Para cambiar la de las copias: go run ./cmd/release claves -rotar-copias", a.dir, f)
		}
	}
	c.printf(`Voy a crear tres claves y a guardarlas cifradas en %s:
  - dos para aprobar despliegues: la de ahora y una de repuesto;
  - una para abrir las copias de seguridad.

Las tres se abren con una frase de paso que eliges ahora. Nadie puede recuperarla:
si se olvida, las copias no se abren y para volver a desplegar hay que ir al móvil.
Apúntala en papel. Lo más cómodo son cinco o seis palabras sueltas, sin relación
entre ellas; ni una cita ni nada tuyo. Al escribirla no se ve nada en pantalla.

`, a.dir)
	pass, err := nuevaFrase(c)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(a.dir, 0o700); err != nil {
		return err
	}
	// Antes de escribir: los ficheros nacen ya con los permisos de la carpeta.
	if err := a.proteger(a.dir); err != nil {
		return fmt.Errorf("no puedo dejar %s solo para tu cuenta: %w", a.dir, err)
	}
	c.printf("\nCreando las claves…\n")
	// Poscuántica: las copias salen del móvil y pueden guardarse muchos años.
	copias, err := age.GenerateHybridIdentity()
	if err != nil {
		return err
	}
	pub := clavesPublicas{Copias: copias.Recipient().String(), Creadas: time.Now().UTC().Truncate(time.Second)}
	files := map[string][]byte{ficheroCopias: textoCopias(copias)}
	for _, k := range []struct {
		file string
		pub  *string
	}{{ficheroActual, &pub.Actual}, {ficheroSiguiente, &pub.Siguiente}} {
		public, text, err := nuevaFirma()
		if err != nil {
			return err
		}
		*k.pub, files[k.file] = public, text
	}
	if err := a.guardar(files, pub, pass, nil); err != nil {
		return err
	}
	c.printf("Las he vuelto a abrir con la frase y funcionan.\n\nListo.\n")
	a.resumen(c, pub, true)
	return nil
}

// textoCopias es lo que se cifra en copias.age.
func textoCopias(id *age.HybridIdentity) []byte {
	return []byte("# Clave de las copias de seguridad del homeserver.\n# Clave pública: " + id.Recipient().String() + "\n" + id.String() + "\n")
}

// nuevaFirma crea una clave de firma: la pública, como va en claves.go, y el texto
// que se cifra.
func nuevaFirma() (public string, text []byte, err error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return "", nil, err
	}
	return firma.PublicKey{Key: pub}.Encode(), []byte(cabeceraFirma + base64.StdEncoding.EncodeToString(priv.Seed()) + "\n"), nil
}

// guardar cifra files y los escribe junto a claves-publicas.json. Todo se prepara
// con otro nombre y se vuelve a abrir desde el disco antes de darle el definitivo,
// así que un fallo no deja a medias ni pisa nada. antes, si no es nil, se ejecuta
// cuando ya está comprobado, para apartar lo viejo.
func (a *almacen) guardar(files map[string][]byte, pub clavesPublicas, pass string, antes func() error) (err error) {
	const sufijo = ".nueva"
	var names, hechos []string
	defer func() {
		for _, n := range names {
			os.Remove(a.path(n + sufijo))
		}
		if err != nil {
			for _, n := range hechos {
				os.Remove(a.path(n))
			}
		}
	}()
	for name, text := range files {
		b, err := cifrar(text, pass, a.factor)
		if err != nil {
			return err
		}
		names = append(names, name)
		os.Remove(a.path(name + sufijo)) // de un intento anterior cortado
		if err := escribirNuevo(a.path(name+sufijo), b); err != nil {
			return err
		}
	}
	for name, text := range files {
		got, err := a.abrir(name+sufijo, pass)
		if err != nil || !bytes.Equal(got, text) {
			return fmt.Errorf("lo guardado en %s no se vuelve a abrir bien: %v", name, err)
		}
	}
	js, err := json.MarshalIndent(pub, "", "  ")
	if err != nil {
		return err
	}
	names = append(names, ficheroPublicas)
	os.Remove(a.path(ficheroPublicas + sufijo))
	if err := escribirNuevo(a.path(ficheroPublicas+sufijo), append(js, '\n')); err != nil {
		return err
	}
	if antes != nil {
		if err := antes(); err != nil {
			return err
		}
	}
	for _, n := range names {
		if _, err := os.Lstat(a.path(n)); !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("ya existe %s", a.path(n))
		}
		if err := os.Rename(a.path(n+sufijo), a.path(n)); err != nil {
			return err
		}
		hechos = append(hechos, n)
	}
	// Por último, con su nombre definitivo y tal como se van a usar.
	for name := range files {
		if name == ficheroCopias {
			_, err = a.identidadesCopias(pass)
		} else {
			_, err = a.claveFirma(name, pass)
		}
		if err != nil {
			return err
		}
	}
	return a.cuadran(pub, pass)
}

// cuadran comprueba que las privadas guardadas son las de las públicas de pub.
func (a *almacen) cuadran(pub clavesPublicas, pass string) error {
	for _, k := range []struct{ file, pub string }{{ficheroActual, pub.Actual}, {ficheroSiguiente, pub.Siguiente}} {
		priv, err := a.claveFirma(k.file, pass)
		if err != nil {
			return err
		}
		msg := []byte(contextoEnsayo + rand.Text())
		public, err := base64.StdEncoding.DecodeString(k.pub)
		if err != nil || len(public) != ed25519.PublicKeySize || !ed25519.Verify(public, msg, ed25519.Sign(priv, msg)) {
			return fmt.Errorf("%s no es la pareja de la clave pública de %s", k.file, ficheroPublicas)
		}
	}
	ids, err := a.identidadesCopias(pass)
	if err != nil {
		return err
	}
	rcpt, err := publicaCopias(ids[0])
	if err != nil {
		return err
	}
	if fmt.Sprint(rcpt) != pub.Copias {
		return fmt.Errorf("%s no es la pareja de la clave pública de %s", ficheroCopias, ficheroPublicas)
	}
	msg := []byte(rand.Text())
	var sealed bytes.Buffer
	w, err := age.Encrypt(&sealed, rcpt)
	if err != nil {
		return err
	}
	w.Write(msg)
	if err := w.Close(); err != nil {
		return err
	}
	r, err := age.Decrypt(&sealed, ids[0])
	if err != nil {
		return fmt.Errorf("%s no abre lo cifrado con su clave pública: %w", ficheroCopias, err)
	}
	if got, err := io.ReadAll(r); err != nil || !bytes.Equal(got, msg) {
		return fmt.Errorf("%s no abre lo cifrado con su clave pública", ficheroCopias)
	}
	return nil
}

// ensayo comprueba que las claves guardadas funcionan, sin tocar nada.
func (a *almacen) ensayo(c *consola) error {
	pub, err := a.publicas()
	if err != nil {
		return err
	}
	pass, err := c.secreto("Frase de paso: ")
	if err != nil {
		return err
	}
	if err := a.cuadran(pub, pass); err != nil {
		return err
	}
	c.printf("Bien: la frase abre las tres claves, las dos de firma firman y la de las copias descifra.\n")
	switch keys := firma.PublicKeys(); {
	case len(keys) == 0:
		c.printf("Aviso: platform/firma/claves.go está vacío, así que el móvil todavía no exige firma.\n")
	case !contiene(keys, pub.Actual) || !contiene(keys, pub.Siguiente):
		c.printf("Aviso: las claves de platform/firma/claves.go no son estas dos. Mira «Cambiar la clave» en docs/despliegue.md.\n")
	default:
		c.printf("Son las mismas que lleva este código en platform/firma/claves.go.\n")
	}
	return nil
}

// rotar aparta la clave de firma actual, pone en su sitio la siguiente (que el
// móvil ya acepta) y crea otra de repuesto. La de las copias no cambia: hace falta
// para abrir las que ya hay. Vale también si se ha perdido la actual.
func (a *almacen) rotar(c *consola) error {
	pub, err := a.publicas()
	if err != nil {
		return err
	}
	c.printf(`Voy a cambiar la clave con la que apruebas los despliegues:
  - la de repuesto pasa a ser la que firma (el móvil ya la acepta);
  - se crea otra de repuesto;
  - la de ahora se aparta en la carpeta «antiguas».
La de las copias de seguridad no cambia, ni la frase de paso.

`)
	pass, err := c.secreto("Frase de paso: ")
	if err != nil {
		return err
	}
	// Todo lo que se va a mover se abre antes: no se rota hacia una clave que no va.
	siguiente, err := a.abrir(ficheroSiguiente, pass)
	if err != nil {
		return err
	}
	priv, err := leerFirma(siguiente)
	if err != nil {
		return fmt.Errorf("%s: %w", ficheroSiguiente, err)
	}
	if publica(priv) != pub.Siguiente {
		return fmt.Errorf("%s no es la pareja de la clave pública de %s", ficheroSiguiente, ficheroPublicas)
	}
	if _, err := a.identidadesCopias(pass); err != nil {
		return err
	}
	if ok, err := c.confirma("¿Cambio la clave? Escribe sí: "); err != nil || !ok {
		return errors.Join(errors.New("cancelado; las claves siguen como estaban"), err)
	}
	nueva, text, err := nuevaFirma()
	if err != nil {
		return err
	}
	pub.Actual, pub.Siguiente = pub.Siguiente, nueva
	if pub, err = a.sustituir(map[string][]byte{ficheroActual: siguiente, ficheroSiguiente: text}, pub, pass); err != nil {
		return err
	}
	c.printf("Las he vuelto a abrir con la frase y funcionan.\n\nListo.\n")
	a.resumen(c, pub, false)
	return nil
}

// sustituir guarda files y pub en lugar de los que hay, que se apartan en la carpeta
// «antiguas». Si algo falla, vuelven a su sitio.
func (a *almacen) sustituir(files map[string][]byte, pub clavesPublicas, pass string) (clavesPublicas, error) {
	pub.Creadas = time.Now().UTC().Truncate(time.Second)
	old := a.path(filepath.Join("antiguas", pub.Creadas.Format("20060102-150405")))
	var movidos []string
	apartar := func() error {
		if err := os.MkdirAll(old, 0o700); err != nil {
			return err
		}
		for _, f := range []string{ficheroActual, ficheroSiguiente, ficheroCopias, ficheroPublicas} {
			if _, ok := files[f]; !ok && f != ficheroPublicas {
				continue // esa no cambia
			}
			err := os.Rename(a.path(f), filepath.Join(old, f))
			if errors.Is(err, fs.ErrNotExist) && f == ficheroActual {
				continue // es la que se había perdido
			}
			if err != nil {
				return err
			}
			movidos = append(movidos, f)
		}
		return nil
	}
	err := a.guardar(files, pub, pass, apartar)
	if err != nil {
		for _, f := range movidos {
			if rerr := os.Rename(filepath.Join(old, f), a.path(f)); rerr != nil {
				err = errors.Join(err, fmt.Errorf("devuélvelo a mano: %s está en %s: %w", f, old, rerr))
			}
		}
	}
	return pub, err
}

// rotarCopias crea otra clave para las copias de seguridad. copias.age se queda con la
// nueva delante y las de antes detrás: así las copias viejas se siguen abriendo igual,
// sin tener que saber cuál es de cada clave.
func (a *almacen) rotarCopias(c *consola) error {
	pub, err := a.publicas()
	if err != nil {
		return err
	}
	c.printf(`Voy a crear otra clave para las copias de seguridad:
  - la nueva se guarda en %s, junto a la que ya hay, así que se
    abren tanto las copias nuevas como las de antes;
  - el móvil no la usa hasta que la pongas en el panel.
Las de aprobar despliegues no cambian, ni la frase de paso.

`, ficheroCopias)
	pass, err := c.secreto("Frase de paso: ")
	if err != nil {
		return err
	}
	if err := a.cuadran(pub, pass); err != nil {
		return err
	}
	antes, err := a.abrir(ficheroCopias, pass)
	if err != nil {
		return err
	}
	if ok, err := c.confirma("¿Creo la clave nueva? Escribe sí: "); err != nil || !ok {
		return errors.Join(errors.New("cancelado; las claves siguen como estaban"), err)
	}
	nueva, err := age.GenerateHybridIdentity()
	if err != nil {
		return err
	}
	text := append(textoCopias(nueva), "\n# De antes: abre las copias hechas con ella.\n"...)
	pub.Copias = nueva.Recipient().String()
	if pub, err = a.sustituir(map[string][]byte{ficheroCopias: append(text, antes...)}, pub, pass); err != nil {
		return err
	}
	c.printf(`La he vuelto a abrir con la frase y funciona.

Listo.

QUÉ HACER AHORA

1. Antes de nada, sustituye las copias que tienes fuera del PC de esta carpeta: las
   que hay no llevan la clave nueva.
     %s

2. %s
   Marca «Sustituir las antiguas» si sale. Se hace una copia de seguridad nueva.

3. Cuando el PC la recoja, comprueba que se abre:
     & "%s" ensayo <copia>

`, a.dir, a.alPanel(pub), a.herramienta("copias"))
	return nil
}

// alPanel explica cómo poner en el panel la clave pública de las copias.
func (a *almacen) alPanel(pub clavesPublicas) string {
	return fmt.Sprintf(`Pon en el panel, en Copias, la clave pública de las copias. Es muy larga; esto,
   en PowerShell, la copia entera:

     (Get-Content -Raw '%s' | ConvertFrom-Json).copias | Set-Clipboard

   Empieza y acaba así: %s
   Si el panel dice que no es una clave pública, el móvil aún no tiene la versión que
   la entiende: despliégala antes.`, strings.ReplaceAll(a.path(ficheroPublicas), "'", "''"), claveCorta(pub.Copias))
}

func (a *almacen) resumen(c *consola, pub clavesPublicas, nuevas bool) {
	c.printf(`
QUÉ HACER AHORA

1. Haz DOS copias de esta carpeta fuera del PC (por ejemplo, dos memorias USB
   guardadas en sitios distintos):
     %s
   Los ficheros van cifrados; sin la frase no sirven. No guardes la frase junto a
   ellos: en papel, en otro sitio.

2. Pon las claves públicas en el código y súbelo a main; no son secretas.
   En platform/firma/claves.go:

     claveActual    = "%s"
     claveSiguiente = "%s"

   Y en deploy/termux/bootstrap.sh, en una sola línea:

     claves="%[2]s %[3]s"

   Después, apruébalo como siempre: go run ./cmd/release aprobar
   Desde que el móvil instale esa versión, no instalará nada sin tu firma.
`, a.dir, pub.Actual, pub.Siguiente)
	if nuevas {
		c.printf(`
3. %s
   Si ya había otra puesta, guarda su clave privada: abre las copias de antes.

4. Dentro de unos días, y luego una vez al mes, comprueba que recuerdas la frase:
     go run ./cmd/release ensayo-claves

`, a.alPanel(pub))
	} else {
		c.printf(`
3. Las copias que hiciste de la carpeta ya no están al día: sustitúyelas.

`)
	}
	c.printf("Las claves públicas quedan también en %s.\n", a.path(ficheroPublicas))
}

// otraUnidad compara las letras de unidad. Donde no las hay no se puede saber.
func otraUnidad(a, b string) bool {
	return runtime.GOOS != "windows" || !strings.EqualFold(filepath.VolumeName(a), filepath.VolumeName(b))
}

// exigeOtraCopia no deja seguir sin enseñar una copia buena de la carpeta fuera de
// este disco. Se pide al empezar a exigir firma: desde ahí, si se pierden las claves
// no se puede desplegar nada, y estando solo aquí se perderían con el disco.
func (a *almacen) exigeOtraCopia(c *consola, pub clavesPublicas, pass string) error {
	if err := a.cuadran(pub, pass); err != nil {
		return err
	}
	c.printf(`
Desde esta versión el móvil exigirá tu firma: sin estas claves no se podrá desplegar
nada más. Conecta una de las copias que has hecho de %s fuera del PC.
`, a.dir)
	dir, err := c.linea(`¿En qué carpeta está? (por ejemplo, E:\claves): `)
	if err != nil {
		return err
	}
	if dir = strings.Trim(dir, `"' `); dir == "" {
		return errors.New("sin una copia de las claves fuera del PC no se activa la firma")
	}
	if dir, err = filepath.Abs(dir); err != nil {
		return err
	}
	if !a.otroDisco(dir, a.dir) {
		return fmt.Errorf("%s está en el mismo disco que las claves: si se estropea, se pierden las dos", dir)
	}
	for _, f := range []string{ficheroActual, ficheroSiguiente, ficheroCopias, ficheroPublicas} {
		mia, err := os.ReadFile(a.path(f))
		if err != nil {
			return err
		}
		if otra, err := os.ReadFile(filepath.Join(dir, f)); err != nil || !bytes.Equal(mia, otra) {
			return fmt.Errorf("en %s no está %s, o no es el mismo: vuelve a copiar la carpeta entera", dir, f)
		}
	}
	c.printf("La copia es buena.\n")
	return nil
}

func (a *almacen) publicas() (clavesPublicas, error) {
	var p clavesPublicas
	b, err := os.ReadFile(a.path(ficheroPublicas))
	if errors.Is(err, fs.ErrNotExist) {
		return p, fmt.Errorf("no hay claves en %s: créalas con «go run ./cmd/release claves», o copia ahí la carpeta que guardaste fuera del PC", a.dir)
	}
	if err != nil {
		return p, err
	}
	if err := json.Unmarshal(b, &p); err != nil {
		return p, fmt.Errorf("%s: %w", ficheroPublicas, err)
	}
	return p, nil
}

func (a *almacen) abrir(name, pass string) ([]byte, error) {
	b, err := os.ReadFile(a.path(name))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("falta %s; está en las copias que guardaste fuera del PC", a.path(name))
	}
	if err != nil {
		return nil, err
	}
	id, err := age.NewScryptIdentity(pass)
	if err != nil {
		return nil, errors.New("la frase está vacía")
	}
	r, err := age.Decrypt(bytes.NewReader(b), id)
	if err != nil {
		var no *age.NoIdentityMatchError
		if errors.As(err, &no) {
			return nil, errors.New("la frase de paso no es esa")
		}
		return nil, fmt.Errorf("%s está dañado: %w", name, err)
	}
	return io.ReadAll(r)
}

func (a *almacen) claveFirma(name, pass string) (ed25519.PrivateKey, error) {
	b, err := a.abrir(name, pass)
	if err != nil {
		return nil, err
	}
	k, err := leerFirma(b)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	return k, nil
}

func leerFirma(b []byte) (ed25519.PrivateKey, error) {
	s, ok := strings.CutPrefix(strings.TrimSpace(string(b)), cabeceraFirma)
	seed, err := base64.StdEncoding.DecodeString(s)
	if !ok || err != nil || len(seed) != ed25519.SeedSize {
		return nil, errors.New("no es una clave de firma")
	}
	return ed25519.NewKeyFromSeed(seed), nil
}

// identidadesCopias son las claves de las copias: la de ahora y, detrás, las de antes.
func (a *almacen) identidadesCopias(pass string) ([]age.Identity, error) {
	b, err := a.abrir(ficheroCopias, pass)
	if err != nil {
		return nil, err
	}
	ids, err := age.ParseIdentities(bytes.NewReader(b))
	if err != nil {
		// Sin el detalle: puede llevar un trozo de la línea que no entiende.
		return nil, fmt.Errorf("%s: no es la clave de las copias", ficheroCopias)
	}
	return ids, nil
}

// publicaCopias da la pública de una clave de las copias. Las X25519 son las que
// creaba esta herramienta antes de pasar a las poscuánticas.
func publicaCopias(id age.Identity) (age.Recipient, error) {
	switch id := id.(type) {
	case *age.HybridIdentity:
		return id.Recipient(), nil
	case *age.X25519Identity:
		return id.Recipient(), nil
	}
	return nil, fmt.Errorf("%s: no es la clave de las copias", ficheroCopias)
}

// claveCorta enseña el principio y el final de una clave pública, para compararla: las
// poscuánticas tienen casi 2000 letras. El panel la enseña igual (cmd/gateway/backups.go).
func claveCorta(k string) string {
	if len(k) <= 64 {
		return k
	}
	return k[:20] + "…" + k[len(k)-12:]
}

func publica(k ed25519.PrivateKey) string {
	return firma.PublicKey{Key: k.Public().(ed25519.PublicKey)}.Encode()
}

func contiene(keys []firma.PublicKey, public string) bool {
	for _, k := range keys {
		if len(k.Key) == ed25519.PublicKeySize && k.Encode() == public {
			return true
		}
	}
	return false
}

func cifrar(text []byte, pass string, factor int) ([]byte, error) {
	r, err := age.NewScryptRecipient(pass)
	if err != nil {
		return nil, err
	}
	r.SetWorkFactor(factor)
	var b bytes.Buffer
	w, err := age.Encrypt(&b, r)
	if err != nil {
		return nil, err
	}
	if _, err := w.Write(text); err != nil {
		return nil, err
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// escribirNuevo escribe un fichero que no puede existir y espera a que esté en el disco.
func escribirNuevo(path string, b []byte) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	return errors.Join(err, f.Sync(), f.Close())
}

// nuevaFrase pide una frase buena dos veces.
func nuevaFrase(c *consola) (string, error) {
	for {
		pass, err := c.secreto("Frase de paso: ")
		if err != nil {
			return "", err
		}
		if err := fraseBuena(pass); err != nil {
			c.printf("Esa no vale: %v. Prueba con otra (Ctrl+C para dejarlo).\n", err)
			continue
		}
		again, err := c.secreto("Otra vez, para comprobarla: ")
		if err != nil {
			return "", err
		}
		if again != pass {
			c.printf("No son iguales. Empezamos de nuevo.\n")
			continue
		}
		return pass, nil
	}
}

const minFrase = 16

// Lo primero que probaría quien tuviera los ficheros.
var trilladas = []string{
	"contraseña", "contrasena", "password", "passphrase", "frase de paso", "homeserver", "xperia",
	"qwertyuiop", "qwerty", "asdfghjkl", "asdf", "0123456789", "1234567890", "123456789", "123456", "12345", "1234", "abcdef",
}

// fraseBuena comprueba lo mínimo para que no se adivine probando: larga, variada y
// sin apoyarse en lo más trillado.
func fraseBuena(p string) error {
	if strings.TrimSpace(p) != p {
		return errors.New("empieza o acaba con un espacio, y es fácil olvidarlo")
	}
	if strings.ContainsFunc(p, unicode.IsControl) {
		return errors.New("lleva una tecla que no es una letra ni un signo")
	}
	if n := len([]rune(p)); n < minFrase {
		return fmt.Errorf("tiene %d caracteres y hacen falta %d o más; con cinco palabras sueltas sobra", n, minFrase)
	}
	rest := strings.ToLower(p)
	for _, t := range trilladas {
		rest = strings.ReplaceAll(rest, t, "")
	}
	distintos := map[rune]bool{}
	for _, r := range rest {
		distintos[r] = true
	}
	words := map[string]bool{}
	fields := strings.Fields(rest)
	for _, w := range fields {
		words[w] = true
	}
	switch {
	case len([]rune(rest)) < minFrase-4:
		return errors.New("casi toda es una palabra o una serie de las primeras que se prueban")
	case len(distintos) < 8:
		return errors.New("repite siempre las mismas letras")
	case len(fields) > 2 && len(words) < 3:
		return errors.New("repite siempre la misma palabra")
	}
	return nil
}
