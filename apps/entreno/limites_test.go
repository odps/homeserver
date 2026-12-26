package entreno

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"homeserver/platform/app"
	"homeserver/platform/apptest"
	"homeserver/platform/images"
	"homeserver/platform/netguard"
)

// ---- Imágenes ----

// pngHeader es un PNG que declara esas medidas y no trae nada más: basta para
// ver si se rechaza por el tamaño, antes de descodificar.
func pngHeader(w, h uint32) []byte {
	ihdr := append([]byte("IHDR"), binary.BigEndian.AppendUint32(binary.BigEndian.AppendUint32(nil, w), h)...)
	ihdr = append(ihdr, 8, 6, 0, 0, 0) // 8 bits, RGBA
	b := append([]byte("\x89PNG\r\n\x1a\n"), 0, 0, 0, 13)
	b = append(b, ihdr...)
	return binary.BigEndian.AppendUint32(b, crc32.ChecksumIEEE(ihdr))
}

func TestPhotoSizeLimit(t *testing.T) {
	for _, c := range []struct {
		w, h uint32
		want string
	}{
		{8064, 6048, "49 megapíxeles"}, {8160, 6144, "50 megapíxeles"}, {6500, 4000, "26 megapíxeles"}, {30000, 30000, "900 megapíxeles"}, {17000, 100, "demasiado larga"},
		// Una de 24 de verdad y una de 12 pasan el límite: fallan después,
		// porque la imagen no trae los datos.
		{5712, 4284, "no es una foto"}, {4032, 3024, "no es una foto"},
	} {
		_, _, _, _, err := processPhoto(pngHeader(c.w, c.h))
		if !app.IsBad(err) || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%dx%d: %v", c.w, c.h, err)
		}
	}
}

// Una sola foto a la vez: mientras otra ocupa el turno se espera, y si la
// persona se va no se descodifica nada.
func TestOnePhotoAtATime(t *testing.T) {
	svc := newTestService(t)
	raw := jpegWithExif(t, 60, 30, 1)
	day := time.Date(2026, 11, 4, 12, 0, 0, 0, madrid)
	done, err := images.Turn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	if _, err := svc.savePhoto(ctx, "ana", day, "frente", "", raw); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("no espera su turno: %v", err)
	}
	done()
	// El turno se devuelve siempre, también tras un error.
	ctx, cancel = context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	svc.savePhoto(ctx, "ana", day, "frente", "", pngHeader(10, 10))
	if _, err := svc.savePhoto(ctx, "ana", day, "frente", "", raw); err != nil {
		t.Fatalf("después: %v", err)
	}
}

// ---- Red ----

// Qué direcciones no se dejan lo prueba netguard; aquí, que cada cliente va solo a lo suyo.
func TestClientHosts(t *testing.T) {
	for name, c := range map[string]*http.Client{"imágenes": newImageCache(t.TempDir()).client, "Open Food Facts": newOFF().http} {
		for raw, want := range map[string]error{"https://example.com/x.png": netguard.ErrHost, "http://wger.de/x.png": netguard.ErrURL,
			"http://world.openfoodfacts.org/x": netguard.ErrURL, "https://127.0.0.1/x.png": netguard.ErrBlocked} {
			resp, err := c.Get(raw)
			if err == nil {
				resp.Body.Close()
			}
			if !errors.Is(err, want) {
				t.Errorf("%s, %s: %v; quería %v", name, raw, err, want)
			}
		}
	}
}

// Las redirecciones: solo a HTTPS, pocas y sin saltarse los límites.
func TestImageDownload(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		rw.Header().Set("Content-Type", "image/png")
		switch r.URL.Path {
		case "/ok.png":
			rw.Write([]byte("imagen"))
		case "/redir.png":
			http.Redirect(rw, r, "/ok.png", http.StatusFound)
		case "/http.png":
			http.Redirect(rw, r, "http://wger.de/ok.png", http.StatusFound)
		case "/puerto.png":
			http.Redirect(rw, r, "https://wger.de:5432/ok.png", http.StatusFound)
		case "/otro.png":
			http.Redirect(rw, r, "https://example.com/ok.png", http.StatusFound)
		case "/bucle.png":
			http.Redirect(rw, r, "/bucle.png", http.StatusFound)
		case "/grande.png":
			rw.Write(make([]byte, imageLimits.MaxBody+1))
		case "/pagina.png":
			rw.Header().Set("Content-Type", "text/html")
			rw.Write([]byte("<html>"))
		}
	}))
	defer srv.Close()
	roots := x509.NewCertPool()
	roots.AddCert(srv.Certificate())
	limits := imageLimits
	limits.Local, limits.TLS = []string{srv.Listener.Addr().String()}, &tls.Config{RootCAs: roots}
	c := newImageCacheWith(t.TempDir(), limits)

	for _, p := range []string{"ok", "redir"} {
		path, ctype, err := c.get(srv.URL + "/" + p + ".png")
		if b, _ := os.ReadFile(path); err != nil || ctype != "image/png" || string(b) != "imagen" {
			t.Fatalf("%s: %q %v", p, b, err)
		}
	}
	for path, max := range map[string]int32{"http": 1, "puerto": 1, "otro": 1, "bucle": netguard.MaxRedirects + 1, "grande": 1, "pagina": 1} {
		hits.Store(0)
		if _, _, err := c.get(srv.URL + "/" + path + ".png"); err == nil {
			t.Errorf("%s: la acepta", path)
		}
		if n := hits.Load(); n > max {
			t.Errorf("%s: %d peticiones", path, n)
		}
	}
	if files, _ := filepath.Glob(filepath.Join(c.dir, "*")); len(files) != 2 {
		t.Errorf("guardadas: %v", files)
	}
}

// ---- Tools ----

// Las tools tienen los mismos límites que los formularios (hoy es el 3 de
// noviembre de 2026).
func TestToolLimits(t *testing.T) {
	e := newWebEnv(t)
	sess := apptest.Session(t, e.env.MCP, "ana")
	call := func(name string, args map[string]any) string { return apptest.Call(t, sess, name, args, nil) } // «»: ha ido bien
	long := func(n int) string { return strings.Repeat("a", n) }
	items := func(n int, it map[string]any) []any {
		out := make([]any, n)
		for i := range out {
			out[i] = it
		}
		return out
	}
	press := "Press banca 3x10 20kg"
	for _, c := range []struct {
		name, tool string
		args       map[string]any
		want       string
	}{
		{"texto largo", "entreno_registrar", map[string]any{"texto": press + "\n" + long(maxText)}, "demasiado largo"},
		{"mañana", "entreno_registrar", map[string]any{"texto": press, "fecha": "2026-11-04"}, "futura"},
		{"año imposible", "entreno_registrar", map[string]any{"texto": press, "fecha": "1026-11-04"}, "no es válida"},
		{"no es fecha", "entreno_registrar", map[string]any{"texto": press, "fecha": "ayer"}, "no es válida"},
		{"alias largo", "entreno_alias", map[string]any{"nombre": long(maxExName + 1), "ejercicio": "bench_press"}, "demasiado largo"},
		{"ejercicio propio largo", "entreno_alias", map[string]any{"nombre": long(maxExName + 1), "ejercicio": "nuevo"}, "demasiado largo"},
		{"alias vacío", "entreno_alias", map[string]any{"nombre": "  ", "ejercicio": "bench_press"}, "falta el nombre"},
		{"historial", "entreno_historial", map[string]any{"ejercicio": long(maxExName + 1)}, "demasiado largo"},
		{"ficha", "entreno_ficha", map[string]any{"ejercicio": long(maxExName + 1)}, "demasiado largo"},
		{"análisis", "entreno_analisis", map[string]any{"ejercicio": long(maxExName + 1)}, "demasiado largo"},
		{"rutina", "entreno_hoy", map[string]any{"rutina": long(maxExName + 1)}, "demasiado largo"},
		{"cambiar: clave", "entreno_cambiar_ejercicio", map[string]any{"desde": "bench_press", "a": "no vale!"}, "no válidos"},
		{"cambiar: nombres", "entreno_cambiar_ejercicio", map[string]any{"desde": "bench_press", "a": "squat", "nombres": []any{long(maxMoveForm + 1)}}, "no válidos"},
		{"comida larga", "entreno_comida_registrar", map[string]any{"texto": "2 huevos, " + long(maxFoodText)}, "demasiadas cosas"},
		{"comida de mañana", "entreno_comida_registrar", map[string]any{"texto": "2 huevos", "fecha": "2026-11-04"}, "futura"},
		{"muchos items", "entreno_comida_registrar", map[string]any{"items": items(maxFoodItems+1, map[string]any{"nombre": "x", "kcal": 10})}, "demasiadas cosas"},
		{"cantidad", "entreno_comida_registrar", map[string]any{"items": items(1, map[string]any{"nombre": "arroz", "cantidad": maxAmount + 1, "kcal": 10})}, "cantidad"},
		{"cantidad negativa", "entreno_comida_registrar", map[string]any{"items": items(1, map[string]any{"nombre": "arroz", "cantidad": -5})}, "cantidad"},
		{"nombre de item", "entreno_comida_registrar", map[string]any{"items": items(1, map[string]any{"nombre": long(200), "cantidad": 5})}, "120 caracteres"},
		{"copiar de mañana", "entreno_comida_copiar", map[string]any{"desde": "2026-11-04"}, "AAAA-MM-DD"},
		{"peso", "entreno_cuerpo_registrar", map[string]any{"peso_kg": 5}, "entre 20 y 400"},
		{"nota del día", "entreno_cuerpo_registrar", map[string]any{"peso_kg": 70, "nota": long(301)}, "300 caracteres"},
		{"cardio", "entreno_cardio_registrar", map[string]any{"tipo": "correr", "minutos": 30, "km": 501}, "distancia"},
		{"objetivos", "entreno_nutricion_objetivos", map[string]any{"kcal": 100}, "800 y 8000"},
	} {
		if got := call(c.tool, c.args); !strings.Contains(got, c.want) {
			t.Errorf("%s: falta %q en %.300q", c.name, c.want, got)
		}
	}
	// No ha quedado nada apuntado.
	for _, table := range []string{"sessions", "aliases", "custom_exercises", "food_logs", "body_logs", "cardio", "nutrition_goals"} {
		var n int
		if err := e.svc.store.db.QueryRow(t.Context(), `SELECT count(*) FROM `+table).Scan(&n); err != nil || n != 0 {
			t.Errorf("%s: %d filas, %v", table, n, err)
		}
	}
	// Y lo normal sigue entrando: hoy, con y sin fecha, y otro día.
	for _, c := range []struct {
		tool string
		args map[string]any
	}{
		{"entreno_registrar", map[string]any{"texto": press}},
		{"entreno_registrar", map[string]any{"texto": press, "fecha": "2026-11-03"}},
		{"entreno_registrar", map[string]any{"texto": press, "fecha": "2026-11-01"}},
		{"entreno_alias", map[string]any{"nombre": " Pressa ", "ejercicio": "leg_press"}},
		{"entreno_comida_registrar", map[string]any{"texto": "2 huevos"}},
		{"entreno_comida_registrar", map[string]any{"items": items(1, map[string]any{"nombre": "Menú del día", "kcal": 900, "proteina": 40}), "fecha": "2026-11-02"}},
		{"entreno_comida_copiar", map[string]any{"desde": "2026-11-02"}},
		{"entreno_nutricion", map[string]any{"fecha": "2026-11-02"}},
		{"entreno_cuerpo_registrar", map[string]any{"peso_kg": 70.5}},
	} {
		if got := call(c.tool, c.args); got != "" {
			t.Errorf("%s %v: %s", c.tool, c.args, got)
		}
	}
}

// ---- Lo que se cuenta de un error ----

func TestInternalErrorsStayInside(t *testing.T) {
	e := newWebEnv(t)
	sess := apptest.Session(t, e.env.MCP, "ana")
	if _, err := e.svc.record(t.Context(), "ana", "Press banca 3x10 20kg canaria", e.svc.clock(), "web"); err != nil {
		t.Fatal(err)
	}
	// El error de pgx nombra la relación.
	for _, table := range []string{"aliases", "sessions", "foods", "body_logs"} {
		if _, err := e.svc.store.db.Exec(t.Context(), `ALTER TABLE `+table+` RENAME TO `+table+`_rota`); err != nil {
			t.Fatal(err)
		}
	}
	bodies := map[string]string{}
	_, bodies["GET /"] = e.get("/", "ana")
	_, bodies["GET /analisis"] = e.get("/analisis", "ana")
	_, _, bodies["POST /apuntar"] = e.post("/apuntar", "ana", map[string][]string{"texto": {"Canario 3x10"}})
	_, _, bodies["POST /alias"] = e.post("/alias", "ana", map[string][]string{"texto": {"Canario 3x10"}, "n_0": {"Canario"}, "m_0": {"nuevo"}})
	_, _, bodies["POST /importar"] = e.upload("/importar", "ana", "chat.txt", "3/11/26, 19:00 - Ana: Press banca 3x10 20kg")
	_, _, bodies["POST /nutricion/apuntar"] = e.post("/nutricion/apuntar", "ana", map[string][]string{"texto": {"canario"}, "comida": {"cena"}})
	for tool, args := range map[string]map[string]any{"entreno_registrar": {"texto": "Canario 3x10"}, "entreno_ultimas": {}, "entreno_historial": {"ejercicio": "Canario"},
		"entreno_comida_registrar": {"texto": "canario"}, "entreno_cuerpo": {}, "entreno_analisis": {}} {
		bodies[tool] = apptest.Call(t, sess, tool, args, nil)
	}
	for where, body := range bodies {
		if !strings.Contains(strings.ToLower(body), "algo ha fallado") || strings.Contains(body, "SQLSTATE") || strings.Contains(body, "relation") {
			t.Errorf("%s: %.400s", where, body)
		}
	}
	// El detalle queda en el log, sin lo que se escribió.
	e.svc.logErr("prueba", app.Bad(fmt.Sprintf("ejercicio desconocido: %s", "canario")))
	out := e.logs.String()
	if !strings.Contains(out, "SQLSTATE") || !strings.Contains(out, "dato no válido") {
		t.Errorf("falta el detalle en el log: %s", out)
	}
	if strings.Contains(strings.ToLower(out), "canari") {
		t.Errorf("el log lleva lo que se escribió: %s", out)
	}
}

// Sin tablas: ni la portada ni ninguna tool lo cuentan.
func TestBrokenDatabase(t *testing.T) {
	e := newWebEnv(t)
	apptest.BrokenDatabase(t, e.env.DB, e.url+"/", e.env.MCP, e.logs)
}
