package main

//lint:file-ignore SA1019 X25519 a propósito: es la clave que hay hoy; pasar a las poscuánticas se decide aparte

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"filippo.io/age"

	"homeserver/cmd/copias/formato"
)

// deploy/pc/recoger-copias.ps1 contra un móvil de mentira: este mismo binario hace
// de ssh y de sftp, y el móvil es una carpeta (MOVIL_FALSO). Las órdenes de ssh las
// ejecuta el sh de Git, como lo haría Termux.

func TestMain(m *testing.M) {
	switch strings.TrimSuffix(filepath.Base(os.Args[0]), ".exe") {
	case "ssh":
		cmd := exec.Command(os.Getenv("SH_FALSO"), "-c", os.Args[len(os.Args)-1])
		cmd.Dir, cmd.Stdout, cmd.Stderr = os.Getenv("MOVIL_FALSO"), os.Stdout, os.Stderr
		fmt.Fprintln(os.Stderr, "aviso por stderr: no puede parar el script")
		if os.Getenv("MOVIL_FALSO") == "" || cmd.Run() != nil {
			os.Exit(255)
		}
		os.Exit(0)
	case "sftp":
		os.Exit(sftpFalso())
	}
	os.Exit(m.Run())
}

// sftpFalso entiende lo único que usa el script: -b lote.txt con -get "de" "a".
func sftpFalso() int {
	var lote string
	for i, a := range os.Args {
		if a == "-b" {
			lote = os.Args[i+1]
		}
	}
	f, err := os.Open(lote)
	if err != nil {
		return 1
	}
	defer f.Close()
	for sc := bufio.NewScanner(f); sc.Scan(); {
		p := strings.Split(sc.Text(), `"`)
		if len(p) != 5 || p[0] != "-get " {
			return 1
		}
		src, err := os.Open(filepath.Join(os.Getenv("MOVIL_FALSO"), filepath.FromSlash(p[1])))
		if err != nil {
			continue
		}
		dst, _ := os.Create(p[3])
		io.Copy(dst, src)
		dst.Close()
		src.Close()
	}
	return 0
}

type pcFalso struct {
	t               *testing.T
	movil, pc, bins string
	id              *age.X25519Identity
}

func nuevoPC(t *testing.T) *pcFalso {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no hay sh (el de Git)")
	}
	// Con espacios y tildes, como puede ser la carpeta de cualquiera.
	raiz := filepath.Join(t.TempDir(), "José Ñ")
	p := &pcFalso{t: t, movil: filepath.Join(raiz, "movil"), pc: filepath.Join(raiz, "mis copias"), bins: filepath.Join(raiz, "bin")}
	p.id, _ = age.GenerateX25519Identity()
	self, _ := os.ReadFile(os.Args[0])
	for _, n := range []string{"ssh.exe", "sftp.exe"} {
		guardar(t, filepath.Join(p.bins, n), self)
	}
	os.MkdirAll(p.dir(), 0o700)
	t.Setenv("SH_FALSO", sh)
	t.Setenv("PATH", p.bins+string(os.PathListSeparator)+os.Getenv("PATH"))
	return p
}

// dir es la carpeta de las copias en el móvil.
func (p *pcFalso) dir() string { return filepath.Join(p.movil, "srv", "backups", "copias") }

// recoger ejecuta el script y devuelve lo que dice.
func (p *pcFalso) recoger(quiereBien bool, movil string, args ...string) string {
	p.t.Helper()
	script, _ := filepath.Abs(filepath.Join("..", "..", "deploy", "pc", "recoger-copias.ps1"))
	cmd := exec.Command("powershell.exe", append([]string{"-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", script,
		"-Destino", p.pc, "-SinAvisos", "-MinLibreGB", "0"}, args...)...)
	cmd.Env = append(os.Environ(), "MOVIL_FALSO="+movil)
	out, err := cmd.CombinedOutput()
	if (err == nil) != quiereBien {
		p.t.Fatalf("%v\n%s", err, out)
	}
	b, _ := os.ReadFile(filepath.Join(p.pc, "recogida.log")) // aquí, en UTF-8
	return string(b)
}

// copia pone en el móvil la copia de un día con sus objetos (letras).
func (p *pcFalso) copia(dia time.Time, objetos string) string {
	p.t.Helper()
	nombre := "homeserver-" + dia.Format("20060102-1504") + ".tar.gz.age"
	datos := cifrar(p.t, p.id.Recipient(), tarGz([]entrada{{"homeserver.dump", "PGDMP" + nombre}}))
	guardar(p.t, filepath.Join(p.dir(), nombre), datos)
	i := formato.Indice{Formato: formato.Formato, Archivo: nombre, Suma: sumaDe(datos), Objetos: []formato.Objeto{}}
	for _, o := range objetos {
		n := strings.Repeat(string(o), 64) + ".age"
		b := []byte("objeto " + string(o))
		guardar(p.t, filepath.Join(p.dir(), "objetos", n), b)
		i.Objetos = append(i.Objetos, formato.Objeto{Nombre: n, Suma: sumaDe(b)})
	}
	b, _ := json.Marshal(i)
	guardar(p.t, formato.RutaIndice(filepath.Join(p.dir(), nombre)), b)
	return nombre
}

func (p *pcFalso) marca() string {
	b, _ := os.ReadFile(filepath.Join(p.dir(), ".recogida"))
	return strings.TrimSpace(string(b))
}

func (p *pcFalso) objetos() string {
	var out string
	files, _ := filepath.Glob(filepath.Join(p.pc, "objetos", "*.age"))
	for _, f := range files {
		out += filepath.Base(f)[:1]
	}
	return out
}

func (p *pcFalso) tiene(nombre string) bool {
	_, err := os.Stat(filepath.Join(p.pc, nombre))
	return err == nil
}

func TestRecoger(t *testing.T) {
	p := nuevoPC(t)
	hoy := time.Now().Truncate(time.Minute)

	// El móvil no responde.
	if log := p.recoger(false, ""); !strings.Contains(log, "El móvil no responde") {
		t.Fatalf("sin móvil: %s", log)
	}
	// Responde, pero no hay ninguna copia: ni marca, ni silencio.
	if log := p.recoger(true, p.movil); p.marca() != "" || !strings.Contains(log, "RECORDATORIO: Aún no hay ninguna copia") {
		t.Fatalf("sin copias: marca %q\n%s", p.marca(), log)
	}

	// Una de las de antes, sin índice, y dos nuevas que comparten un libro.
	antigua := "homeserver-" + hoy.AddDate(0, 0, -3).Format("20060102-1504") + ".tar.gz.age"
	guardar(t, filepath.Join(p.dir(), antigua), []byte("de las de antes"))
	ayer := p.copia(hoy.AddDate(0, 0, -1), "ab")
	ultima := p.copia(hoy, "bc")
	log := p.recoger(true, p.movil)
	if !p.tiene(antigua) || !p.tiene(ayer) || !p.tiene(ultima) || p.objetos() != "abc" || p.marca() != ultima {
		t.Fatalf("objetos %q, marca %q\n%s", p.objetos(), p.marca(), log)
	}
	if !strings.Contains(log, "Nunca se ha ensayado la restauración") {
		t.Fatalf("no recuerda el ensayo: %s", log)
	}
	if _, err := orden("verificar", "-clave", guardar(t, filepath.Join(p.movil, "clave"), []byte(p.id.String())), filepath.Join(p.pc, ultima)); err != nil {
		t.Fatal(err)
	}

	// Otra vuelta sin nada nuevo: no repite el recordatorio y repone un libro perdido.
	os.Remove(filepath.Join(p.pc, "objetos", strings.Repeat("a", 64)+".age"))
	if log = p.recoger(true, p.movil); strings.Count(log, "RECORDATORIO: Nunca") != 1 || p.objetos() != "abc" {
		t.Fatalf("objetos %q\n%s", p.objetos(), log)
	}
}

// Lo que llega mal no se da por bueno ni mueve la marca.
func TestRecogerDanadas(t *testing.T) {
	p := nuevoPC(t)
	hoy := time.Now().Truncate(time.Minute)
	buena := p.copia(hoy.AddDate(0, 0, -2), "a")
	p.recoger(true, p.movil)

	romper := func(ruta string) {
		b, err := os.ReadFile(ruta)
		if err != nil {
			t.Fatal(err)
		}
		b[len(b)-1] ^= 1
		guardar(t, ruta, b)
	}
	// La copia no es la que dice su índice.
	otra := p.copia(hoy.AddDate(0, 0, -1), "a")
	romper(filepath.Join(p.dir(), otra))
	if log := p.recoger(false, p.movil); p.tiene(otra) || p.marca() != buena || !strings.Contains(log, "no es la que dice su índice") {
		t.Fatalf("marca %q\n%s", p.marca(), log)
	}
	// Un libro estropeado, y otro que no está.
	conMalo := p.copia(hoy.Add(-time.Hour), "ad")
	romper(filepath.Join(p.dir(), "objetos", strings.Repeat("d", 64)+".age"))
	if log := p.recoger(false, p.movil); p.tiene(conMalo) || p.marca() != buena || !strings.Contains(log, "no han llegado bien 1 de sus libros") {
		t.Fatalf("marca %q\n%s", p.marca(), log)
	}
	os.Remove(filepath.Join(p.dir(), "objetos", strings.Repeat("d", 64)+".age"))
	if p.recoger(false, p.movil); p.tiene(conMalo) || p.marca() != buena {
		t.Fatalf("marca %q", p.marca())
	}
	// Llega una buena: vale, aunque las otras sigan mal en el móvil.
	ultima := p.copia(hoy, "a")
	if log := p.recoger(false, p.movil); !p.tiene(ultima) || p.marca() != ultima {
		t.Fatalf("marca %q\n%s", p.marca(), log)
	}
}

// Una copia hecha con el reloj del móvil adelantado se guarda, pero no hace de última:
// ni en la marca ni para saber si las de ahora llegan.
func TestRecogerFechaFutura(t *testing.T) {
	p := nuevoPC(t)
	hoy := time.Now().Truncate(time.Minute)
	futura := p.copia(hoy.AddDate(0, 0, 40), "a")
	if log := p.recoger(true, p.movil); !p.tiene(futura) || p.marca() != "" || !strings.Contains(log, "Aún no hay ninguna copia") {
		t.Fatalf("marca %q\n%s", p.marca(), log)
	}
	vieja := p.copia(hoy.AddDate(0, 0, -5), "a")
	if log := p.recoger(true, p.movil); p.marca() != vieja || !strings.Contains(log, "La última copia es del "+hoy.AddDate(0, 0, -5).Format("02/01/2006")) {
		t.Fatalf("marca %q\n%s", p.marca(), log)
	}
}

// En el PC quedan 14 y la última de cada mes, y los libros que necesiten.
func TestRecogerPoda(t *testing.T) {
	p := nuevoPC(t)
	dia := time.Date(2026, 11, 28, 4, 0, 0, 0, time.Local)
	var nombres []string
	for i := range 20 { // del 28-11 al 17-12
		o := "a"
		switch i {
		case 0:
			o = "ab" // fuera: no es la última de su mes
		case 2:
			o = "ac" // la última de noviembre
		}
		nombres = append(nombres, p.copia(dia.AddDate(0, 0, i), o))
	}
	log := p.recoger(true, p.movil)
	if !strings.Contains(log, "La última copia es del 17/12/2026") && time.Since(dia.AddDate(0, 0, 19)) > 3*24*time.Hour {
		t.Errorf("no recuerda que la última es vieja: %s", log)
	}
	for i, n := range nombres {
		if quiere := i >= 6 || i == 2; p.tiene(n) != quiere {
			t.Errorf("%s: en el PC %v", n, !quiere)
		}
	}
	if p.objetos() != "ac" {
		t.Errorf("objetos %q", p.objetos())
	}
	if indices, _ := filepath.Glob(filepath.Join(p.pc, "*.indice.json")); len(indices) != 15 {
		t.Errorf("%d índices", len(indices))
	}
	// Las podadas siguen en el móvil: no se vuelven a traer en cada vuelta.
	if log := p.recoger(true, p.movil); !strings.Contains(log, ": 0 nuevas, 0 fallos, 15 guardadas") {
		t.Errorf("segunda vuelta: %s", log)
	}
}
