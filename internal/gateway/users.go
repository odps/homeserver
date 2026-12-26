package gateway

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"homeserver/platform/statefile"
)

// Las cuentas: usuario, contraseña y las apps que puede abrir cada una. En disco solo se
// guarda el hash argon2id. Este fichero es el que lee también la versión 2c, sin un campo
// más; el id, el código de verificación y lo demás están en cuentas.go.

type appUser struct {
	Name      string     `json:"name"` // nombre visible
	Hash      string     `json:"hash"`
	Apps      []string   `json:"apps"`
	Role      string     `json:"role"` // admin o usuario (dentro de las apps)
	Disabled  bool       `json:"disabled,omitempty"`
	Created   time.Time  `json:"created"`
	LastLogin *time.Time `json:"last_login,omitempty"`
}

func (u appUser) allows(app string) bool { return !u.Disabled && slices.Contains(u.Apps, app) }

var validUsername = regexpAlUsar(`^[a-z0-9][a-z0-9._-]{1,31}$`)

const minAppPassword = 10

type userStore struct {
	path  string
	mu    sync.Mutex // cambios
	leido leido[appUser]
}

// load lee del disco una copia propia, para cambiarla y guardarla.
func (s *userStore) load() (map[string]appUser, error) {
	m, _, err := leerJSON[appUser](s.path)
	return m, err
}

// todas da las cuentas, compartidas: no se modifican. hay dice si el fichero está.
func (s *userStore) todas() (m map[string]appUser, hay bool, err error) {
	if m, err = s.leido.get(s.path); err != nil || len(m) > 0 {
		return m, err == nil, err
	}
	_, err = os.Stat(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return m, false, nil
	}
	return m, err == nil, err
}

// abre toma los candados para cambiar el fichero y lo lee.
func (s *userStore) abre() (m map[string]appUser, soltar func(), err error) {
	s.mu.Lock()
	soltarFichero, err := statefile.Lock(candado(s.path))
	if err == nil {
		if m, err = s.load(); err == nil {
			return m, func() { soltarFichero(); s.mu.Unlock() }, nil
		}
		soltarFichero()
	}
	s.mu.Unlock()
	return nil, nil, err
}

func (s *userStore) save(m map[string]appUser) error { return s.leido.guardar(s.path, m) }

type userView struct {
	Username string
	appUser
}

func (s *userStore) list() ([]userView, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m, err := s.load()
	if err != nil {
		return nil, err
	}
	out := make([]userView, 0, len(m))
	for k, u := range m {
		out = append(out, userView{k, u})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Username < out[j].Username })
	return out, nil
}

// get la usa cada petición: no espera a los cambios en curso.
func (s *userStore) get(username string) (appUser, bool) {
	m, err := s.leido.get(s.path)
	if err != nil {
		return appUser{}, false
	}
	u, ok := m[username]
	return u, ok
}

func cleanApps(apps []string) []string {
	out := []string{}
	for _, a := range apps {
		if a = strings.TrimSpace(a); a != "" && !slices.Contains(out, a) {
			out = append(out, a)
		}
	}
	sort.Strings(out)
	return out
}

// create da de alta una cuenta con una contraseña temporal aleatoria, que se
// devuelve para enseñarla una sola vez.
func (s *userStore) create(username, name string, apps []string, role string) (string, error) {
	username = strings.ToLower(strings.TrimSpace(username))
	if !validUsername().MatchString(username) {
		return "", errors.New("usuario no válido: 2-32 caracteres en minúscula, números, punto, guion o guion bajo")
	}
	if role != "admin" && role != "usuario" {
		return "", errors.New("rol no válido")
	}
	name = strings.TrimSpace(name)
	if name == "" {
		name = username
	}
	pass := tempPassword()
	hash := hashPassword(pass) // con los candados no: tarda
	m, soltar, err := s.abre()
	if err != nil {
		return "", err
	}
	defer soltar()
	if _, dup := m[username]; dup {
		return "", fmt.Errorf("ya existe el usuario «%s»", username)
	}
	m[username] = appUser{Name: truncate(name, 60), Hash: hash, Apps: cleanApps(apps), Role: role, Created: time.Now().UTC()}
	return pass, s.save(m)
}

func (s *userStore) update(username string, fn func(*appUser) error) error {
	m, soltar, err := s.abre()
	if err != nil {
		return err
	}
	defer soltar()
	u, ok := m[username]
	if !ok {
		return fmt.Errorf("no existe el usuario «%s»", username)
	}
	if err := fn(&u); err != nil {
		return err
	}
	m[username] = u
	return s.save(m)
}

func (s *userStore) delete(username string) error {
	m, soltar, err := s.abre()
	if err != nil {
		return err
	}
	defer soltar()
	if _, ok := m[username]; !ok {
		return fmt.Errorf("no existe el usuario «%s»", username)
	}
	delete(m, username)
	return s.save(m)
}

// resetPassword pone una contraseña temporal nueva y la devuelve.
func (s *userStore) resetPassword(username string) (string, error) {
	pass := tempPassword()
	return pass, s.ponHash(username, hashPassword(pass))
}

func (s *userStore) ponHash(username, hash string) error {
	return s.update(username, func(u *appUser) error { u.Hash = hash; return nil })
}

// check valida usuario y contraseña. Con un usuario inexistente también
// calcula argon2, para no revelar por el tiempo de respuesta qué cuentas existen.
func (s *userStore) check(ctx context.Context, username, pass string) (appUser, bool, error) {
	u, ok := s.get(username)
	hash := u.Hash
	if !ok {
		hash = dummyHash
	}
	valid, err := checkPassword(ctx, hash, pass)
	if err != nil {
		return u, false, err
	}
	return u, ok && valid && !u.Disabled, nil
}

// dummyHash tiene la forma y los parámetros de los de verdad, pero no es el de ninguna
// contraseña: calcular uno al arrancar costaba 19 MB en todos los procesos de hs.
var dummyHash = formatHash(make([]byte, 16), make([]byte, argonKeyLen))

func (s *userStore) touchLogin(username string, now time.Time) {
	s.update(username, func(u *appUser) error { t := now.UTC(); u.LastLogin = &t; return nil })
}

// tempPassword genera una contraseña legible de 4 grupos (unos 80 bits).
func tempPassword() string {
	const alphabet = "abcdefghjkmnpqrstuvwxyz23456789"
	b := make([]byte, 16)
	rand.Read(b)
	var out strings.Builder
	for i := 0; i < 16; i++ {
		if i > 0 && i%4 == 0 {
			out.WriteByte('-')
		}
		out.WriteByte(alphabet[int(b[i])%len(alphabet)])
	}
	return out.String()
}
