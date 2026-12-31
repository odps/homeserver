package hilo

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"homeserver/apps/hilo/telar"
	"homeserver/platform/apptest"
)

// realPath y realReading son los caminos y las lecturas con los que se probó la idea: textos de
// verdad, públicos, hechos a partir de Wikipedia.
func realPath(t testing.TB, name string) (c telar.Camino) {
	t.Helper()
	readJSON(t, "ruta-"+name, &c)
	return c
}

func realReading(t testing.TB, name string) (l telar.Lectura) {
	t.Helper()
	readJSON(t, "lectura-"+name, &l)
	var more struct {
		Fuentes []struct {
			URL string
			Rev int64
		}
		Contraste []string
	}
	readJSON(t, "lectura-"+name, &more)
	for i, f := range more.Fuentes {
		l.Fuentes[i].URL = strings.Replace(f.URL, "/wiki/", "/w/index.php?title=", 1) + "&oldid=" + strconv.FormatInt(f.Rev, 10)
	}
	for _, u := range more.Contraste {
		if p, err := url.Parse(u); err == nil {
			l.Fuentes = append(l.Fuentes, telar.Fuente{Titulo: strings.TrimPrefix(p.Hostname(), "www."), URL: u, Contraste: true})
		}
	}
	l.Contrastada = true
	return l
}

func readJSON(t testing.TB, name string, v any) {
	t.Helper()
	b, err := os.ReadFile("telar/testdata/" + name + ".json")
	if err == nil {
		err = json.Unmarshal(b, v)
	}
	if err != nil {
		t.Fatal(name, err)
	}
}

func doorTo(c telar.Camino, why, field string) telar.Puerta {
	return telar.Puerta{Pregunta: c.Pasos[0].Pregunta, PreguntaGrande: c.PreguntaGrande, Porque: why, Campo: field, Semilla: telar.Semilla{Campo: field, Tipo: "mundo", Titulo: c.Madriguera}}
}

var looseDoors = []telar.Puerta{
	{Pregunta: "¿Por qué el queso huele a pies?", PreguntaGrande: "¿Quién vive encima de ti?", Porque: "La misma bacteria trabaja en los dos sitios, y en uno pagas por ella.", Campo: "biología"},
	{Pregunta: "¿Por qué las tapas de alcantarilla son redondas?", PreguntaGrande: "¿Cuándo es buena una respuesta?", Porque: "Hay seis razones, todas ciertas, y solo una es la que decidió la forma.", Campo: "pensamiento", Semilla: telar.Semilla{Tipo: "pensar"}},
	{Pregunta: "¿Cómo se ponían de acuerdo dos pueblos sin idioma común?", PreguntaGrande: "¿Qué hace falta para entenderse?", Porque: "En los puertos bastaban unas trescientas palabras y nadie las había inventado.", Campo: "lenguaje"},
}

// scene pone a mano lo de una persona, sin la cola.
type scene struct {
	*testApp
	user string
}

func (e *testApp) scene(user string) scene {
	e.t.Helper()
	s := scene{e, user}
	s.sql(`INSERT INTO people (owner, created_at, started_at) VALUES ($1, now(), now())`)
	return s
}

func (s scene) sql(sql string, args ...any) {
	s.t.Helper()
	if _, err := s.env.DB.Exec(s.t.Context(), sql, append([]any{s.user}, args...)...); err != nil {
		s.t.Fatal(err)
	}
}

func (s scene) spent(cents int64) {
	s.sql(`INSERT INTO spending (owner, month, micros) VALUES ($1, '2026-11-01', $2)`, cents*10_000)
}

func (s scene) doors(ready telar.Camino, l *telar.Lectura) {
	s.tx(s.user, func(p person) error {
		ctx := s.t.Context()
		list := looseDoors
		if l != nil {
			list = append([]telar.Puerta{doorTo(ready, "Para un perro es un tablón de anuncios: quién ha pasado, hace cuánto y con qué ánimo.", "animales")}, looseDoors[:2]...)
		}
		if err := p.doorsDone(ctx, list); err != nil || l == nil {
			return err
		}
		b, err := first(p.burrows(ctx, `b.state = 'offered'`))
		if err != nil {
			return err
		}
		if err := p.pathDone(ctx, b, ready); err != nil {
			return err
		}
		path, err := p.stepsOf(ctx, b.ID)
		if err != nil {
			return err
		}
		if err := p.writeDone(ctx, path[0], *l); err != nil {
			return err
		}
		return nil
	})
	s.sql(`DELETE FROM jobs WHERE owner = $1`)
}

// burrow abre una madriguera con su camino y lee los primeros pasos. Lo que no tiene lectura de
// verdad la toma de otra.
func (s scene) burrow(c telar.Camino, read int, readings ...telar.Lectura) (id int64, steps []step) {
	id = s.plain(c)
	return id, s.trace(id, c, read, readings)
}

// plain es una madriguera recién elegida, sin camino.
func (s scene) plain(c telar.Camino) (id int64) {
	s.tx(s.user, func(p person) (err error) {
		id, err = p.addBurrow(s.t.Context(), stateOpen, doorTo(c, "Miras el reloj veinte veces al día y nunca te ha extrañado.", "historia"))
		return err
	})
	return id
}

func (s scene) trace(id int64, c telar.Camino, read int, readings []telar.Lectura) (steps []step) {
	s.tx(s.user, func(p person) error {
		ctx := s.t.Context()
		b, err := p.burrow(ctx, id)
		if err != nil {
			return err
		}
		if err := p.pathDone(ctx, b, c); err != nil {
			return err
		}
		if steps, err = p.stepsOf(ctx, id); err != nil {
			return err
		}
		for i, l := range readings {
			if err := p.writeDone(ctx, steps[i], l); err != nil {
				return err
			}
		}
		for i := range read {
			st, err := p.step(ctx, steps[i].ID)
			if err != nil {
				return err
			}
			opinion := []string{opinionLiked, "", opinionLost, opinionKnown}[i%4]
			if st.State != workReady {
				opinion = opinionKnown
			}
			if _, err := p.end(ctx, st, opinion); err != nil {
				return err
			}
		}
		steps, err = p.stepsOf(ctx, id)
		return err
	})
	s.sql(`DELETE FROM jobs WHERE owner = $1`)
	s.sql(`UPDATE steps SET state = 'none' WHERE owner = $1 AND state = 'queued'`)
	return steps
}

func (s scene) set(st step, state string) {
	s.sql(`UPDATE steps SET state = $3 WHERE owner = $1 AND id = $2`, st.ID, state)
}

func (s scene) job(kind, state string) {
	s.sql(`INSERT INTO jobs (owner, kind, state, run_at, created_at, started_at) VALUES ($1, $2, $3, $4, $4, CASE WHEN $3 = 'running' THEN $4::timestamptz END)`, kind, state, s.c.Now())
}

// doing pone en la cola el trabajo de una madriguera o, con step, de un paso, pedido hace after.
func (s scene) doing(state string, burrow, step int64, after time.Duration) {
	kind := jobPath
	if step != 0 {
		kind = jobWrite
	}
	s.sql(`INSERT INTO jobs (owner, kind, burrow_id, step_id, state, run_at, created_at, started_at)
		VALUES ($1, $2, $3, nullif($4::bigint, 0), $5, $6, least($6, $7::timestamptz), CASE WHEN $5 = 'running' THEN $6::timestamptz END)`,
		kind, burrow, step, state, s.c.Now().Add(-after), s.c.Now())
}

// scenes son todos los estados, uno por persona, y las direcciones que merece la pena ver.
func scenes(e *testApp) (see [][2]string) {
	t := e.t
	clock, animals := realPath(t, "tiempo"), realPath(t, "animales")
	time1, time2, animals1 := realReading(t, "tiempo-1"), realReading(t, "tiempo-2"), realReading(t, "animales-1")
	add := func(user, path string) { see = append(see, [2]string{user, path}) }

	add("nueva", "/")

	s := e.scene("ana") // un día cualquiera
	b, st := s.burrow(clock, 1, time1, time2)
	s.set(st[1], workReady)
	s.sql(`UPDATE reviews SET due_on = '2026-11-08' WHERE owner = $1`)
	s.doors(animals, &animals1)
	s.spent(1240)
	add("ana", "/")
	add("ana", at("paso", st[0].ID))
	add("ana", at("paso", st[1].ID))
	add("ana", at("paso", st[2].ID)) // cerrado
	add("ana", "/mapa")
	add("ana", at("madriguera", b))
	add("ana", at("madriguera", b)+"?borrar=1")
	add("ana", "/puertas")
	add("ana", "/ajustes")

	s = e.scene("leyendo") // con la lectura abierta y la siguiente escribiéndose
	_, st = s.burrow(clock, 0, time1)
	s.sql(`UPDATE steps SET opened_at = now() WHERE owner = $1 AND id = $2`, st[0].ID)
	s.set(st[1], workWriting)
	s.burrow(animals, 0, animals1)
	s.doing("running", st[1].BurrowID, st[1].ID, 4*time.Minute)
	add("leyendo", "/")
	add("leyendo", at("paso", st[0].ID))

	s = e.scene("ultima") // el último paso
	_, st = s.burrow(animals, 5, animals1, animals1, animals1, animals1, animals1, animals1)
	s.sql(`UPDATE steps SET opened_at = now() WHERE owner = $1 AND id = $2`, st[5].ID)
	add("ultima", at("paso", st[5].ID))

	for _, x := range [][2]string{{"escribiendo", workWriting}, {"cola", workQueued}, {"tope", workQueued}, {"fallo", workFailed}, {"pedir", workNone}} {
		user, state := x[0], x[1]
		s = e.scene(user)
		b, st = s.burrow(clock, 1, time1)
		s.set(st[1], state)
		s.sql(`UPDATE reviews SET due_on = '2027-11-08' WHERE owner = $1`)
		s.spent(map[bool]int64{true: 4013, false: 640}[user == "tope"])
		switch user {
		case "escribiendo":
			s.doing("running", b, st[1].ID, 8*time.Minute)
		case "cola":
			s.doing("queued", b, st[1].ID, -30*time.Minute) // ya ha fallado una vez
		case "tope":
			s.doing("queued", b, st[1].ID, time.Minute)
		}
		add(user, "/")
		add(user, at("paso", st[1].ID))
		add(user, at("madriguera", b))
	}

	for _, x := range [][2]string{{"camino", workWriting}, {"sincamino", workFailed}} {
		user, path := x[0], x[1]
		s = e.scene(user)
		b = s.plain(clock)
		s.sql(`UPDATE burrows SET path = $2 WHERE owner = $1`, path)
		if path == workWriting {
			s.doing("running", b, 0, 3*time.Minute)
		}
		add(user, "/")
		add(user, at("madriguera", b))
	}

	s = e.scene("puerta") // recién empezado
	s.doors(animals, &animals1)
	add("puerta", "/")
	add("puerta", "/puertas")
	s = e.scene("elegir") // la primera ya se está preparando sola
	s.doors(animals, nil)
	s.doing("running", e.scan(`SELECT id FROM burrows WHERE owner = 'elegir'`), 0, 3*time.Minute)
	add("elegir", "/")
	add("elegir", "/puertas")
	s = e.scene("caro") // con el tope alcanzado y una puerta escrita
	s.doors(animals, &animals1)
	s.spent(4013)
	add("caro", "/")
	add("caro", "/puertas")
	s = e.scene("dejadas") // nada abierto, y una lectura a medias en lo que dejó
	b, st = s.burrow(clock, 1, time1, time2)
	s.sql(`UPDATE steps SET opened_at = now() WHERE owner = $1 AND id = $2`, st[1].ID)
	s.burrow(animals, 0, animals1)
	s.sql(`UPDATE burrows SET state = 'paused' WHERE owner = $1`)
	add("dejadas", "/")
	add("dejadas", "/mapa")
	add("dejadas", at("paso", st[1].ID))
	add("dejadas", at("madriguera", b))
	for _, x := range [][2]string{{"buscando", "running"}, {"sinpuertas", "failed"}} {
		user := x[0]
		e.scene(user).job(jobDoors, x[1])
		add(user, "/")
		add(user, "/puertas")
	}
	e.scene("nada")
	add("nada", "/")
	add("nada", "/mapa")
	add("nada", "/puertas")
	add("nada", "/ajustes")

	s = e.scene("doce") // el mapa, lleno
	big := []string{"¿Qué es el tiempo?", "¿Qué hace falta para entenderse?", "¿Quién vive encima de ti?", "¿Cuándo es buena una respuesta?", "¿Por qué hay ciudades?", "¿De qué está hecho el sabor?"}
	for i := range 12 {
		c := []telar.Camino{clock, animals}[i%2]
		c.PreguntaGrande = big[i%len(big)]
		c.Pasos = c.Pasos[:len(c.Pasos)-i%3%2] // de cinco y de seis
		read := i % len(c.Pasos)
		if i%4 == 1 {
			read = len(c.Pasos)
		}
		b, _ = s.burrow(c, read, time1, time2)
		if i < 9 {
			s.sql(`UPDATE burrows SET state = 'paused' WHERE owner = $1 AND id = $2 AND state = 'open'`, b)
		}
	}
	s.doors(animals, nil)
	add("doce", "/mapa")
	add("doce", "/")
	add("doce", "/puertas")
	return see
}

// TestSee enseña la app en un navegador, con cada estado en su dirección:
//
//	HS_VER=127.0.0.1:8899 go test ./apps/hilo -run TestSee$ -timeout 0
//
// Sale por la pantalla la lista de direcciones.
func TestSee(t *testing.T) {
	if os.Getenv("HS_VER") == "" {
		t.Skip("sin HS_VER")
	}
	e := newTestApp(t)
	for _, x := range scenes(e) {
		fmt.Printf("/hilo/%s%s\n", x[0], x[1])
	}
	go func() { // lo que se pida se «escribe» al momento, de mentira; lo que está en marcha se queda así
		for t.Context().Err() == nil {
			if did, err := e.svc.work(t.Context()); err != nil || !did {
				time.Sleep(time.Second)
			}
		}
	}()

	// Cada persona, en su carpeta: /hilo/tope/mapa es el mapa de «tope».
	apptest.See(t, "/hilo", "Ana", http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		user, rest, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
		prefix := "/" + user
		r.Header.Set("X-Auth-User", user)
		r.Header.Set("X-Forwarded-Prefix", "/hilo"+prefix)
		r.URL.Path, r.URL.RawPath = "/"+rest, ""
		e.env.Mux.ServeHTTP(&inFolder{rw, prefix}, r)
	}))
}

type inFolder struct {
	http.ResponseWriter
	prefix string
}

func (w *inFolder) WriteHeader(status int) {
	if to := w.Header().Get("Location"); strings.HasPrefix(to, "/") {
		w.Header().Set("Location", w.prefix+to)
	}
	w.ResponseWriter.WriteHeader(status)
}
