package gateway

import (
	"bufio"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Lo que ocupa cada servicio, para Administración. Un servicio es su proceso y los que haya
// lanzado: PostgreSQL tiene uno por conexión. Se mira en /proc cada vez; donde no lo hay (al
// desarrollar en Windows) no se dice nada.

type proceso struct {
	padre int
	kb    int64 // VmRSS: lo que tiene en memoria, contando entero lo que comparte
}

// procesos son los que se pueden mirar: en Android, los de Termux.
func procesos(proc string) map[int]proceso {
	dirs, _ := filepath.Glob(filepath.Join(proc, "[0-9]*"))
	out := make(map[int]proceso, len(dirs))
	for _, d := range dirs {
		pid, err := strconv.Atoi(filepath.Base(d))
		if err != nil {
			continue
		}
		v := kbDe(filepath.Join(d, "status"), "PPid:", "VmRSS:")
		if v["PPid:"] > 0 {
			out[pid] = proceso{int(v["PPid:"]), v["VmRSS:"]}
		}
	}
	return out
}

// memoriaDe es lo que ocupan un proceso y los que cuelgan de él, en KB; 0, no se sabe. De cada
// uno se suma su parte de lo que comparte (Pss): con VmRSS, los búferes de PostgreSQL contarían
// una vez por conexión.
func memoriaDe(proc string, todos map[int]proceso, pid int) (kb int64) {
	p, ok := todos[pid]
	if !ok {
		return 0
	}
	kb = p.kb
	if pss := kbDe(filepath.Join(proc, strconv.Itoa(pid), "smaps_rollup"), "Pss:")["Pss:"]; pss > 0 {
		kb = pss
	}
	for hijo, h := range todos {
		if h.padre == pid && hijo != pid {
			kb += memoriaDe(proc, todos, hijo)
		}
	}
	return kb
}

// kbDe lee el número de esas líneas de un fichero de /proc.
func kbDe(path string, lineas ...string) map[string]int64 {
	out := map[string]int64{}
	f, err := os.Open(path)
	if err != nil {
		return out
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() && len(out) < len(lineas) {
		campos := strings.Fields(sc.Text())
		for _, l := range lineas {
			if len(campos) > 1 && campos[0] == l {
				out[l], _ = strconv.ParseInt(campos[1], 10, 64)
			}
		}
	}
	return out
}
