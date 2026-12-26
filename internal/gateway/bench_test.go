package gateway

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Lo que se paga en cada petición. En el móvil es unas 4 veces más lento que en
// un PC: valen para comparar un cambio con lo de antes.
//
//	go test -run '^$' -bench . ./internal/gateway

// conCuentas prepara una instalación con varias cuentas y tokens, y devuelve
// las cabeceras para entrar con una sesión y con un token.
func conCuentas(b *testing.B) (h *harness, sesion, token http.Header) {
	b.Helper()
	h = newHarness(b)
	apps := strings.Fields("hola libros noticias agenda entreno papeles compra cartera gastos casa coche habitos leer series dossier")
	var tok string
	for i := range 6 {
		user := fmt.Sprint("cuenta", i)
		h.g.users.create(user, user, apps, "usuario")
		tok, _ = h.g.tokens.create(user, user, apps, 0)
	}
	cookie, _, _ := h.g.appSessions.abre(session{User: "cuenta3", IP: "203.0.113.7", Agent: "banco de pruebas"}, time.Now())
	h.g.tokens.check(tok, "hola", time.Now()) // apunta el último uso
	antes := time.Now().Add(-time.Hour)
	for _, f := range []string{"u.json", "t.json"} {
		os.Chtimes(filepath.Join(h.g.srvDir, f), antes, antes)
	}
	return h, http.Header{"Cookie": {appCookie + "=" + cookie}}, http.Header{"Authorization": {"Bearer " + tok}}
}

func BenchmarkAutorizar(b *testing.B) {
	h, sesion, token := conCuentas(b)
	pasa := h.g.appAuth(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	for nombre, cab := range map[string]http.Header{"sesion": sesion, "token": token} {
		b.Run(nombre, func(b *testing.B) {
			b.ReportAllocs()
			b.RunParallel(func(pb *testing.PB) {
				for pb.Next() {
					r := httptest.NewRequest("GET", "/hola/x", nil)
					r.SetPathValue("app", "hola")
					r.Header = cab.Clone()
					w := httptest.NewRecorder()
					if pasa.ServeHTTP(w, r); w.Code != 200 {
						b.Fatal(w.Code)
					}
				}
			})
		})
	}
}

// Una petición entera, con la app al otro lado.
func BenchmarkReenvio(b *testing.B) {
	css, err := administracionFS.ReadFile("administracion/web/static/app.css")
	if err != nil {
		b.Fatal(err)
	}
	h, sesion, _ := conCuentas(b)
	app := atiende(b, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/json" {
			w.Header().Set("Content-Type", "application/json")
			io.WriteString(w, `{"ok":true}`)
			return
		}
		w.Header().Set("Content-Type", "text/css")
		w.Header().Set("Content-Length", strconv.Itoa(len(css)))
		w.Write(css)
	})
	h.g.apps["hola"] = appSpec{Name: "hola", Port: portOf(b, app)}
	for _, c := range []struct{ nombre, ruta, acepta string }{
		{"json-corto", "/json", "gzip"}, {"css-33KB", "/css", "gzip"}, {"css-33KB-identity", "/css", "identity"},
	} {
		b.Run(c.nombre, func(b *testing.B) {
			b.ReportAllocs()
			var salen int64
			for b.Loop() {
				req, _ := http.NewRequest("GET", h.gw.URL+"/hola"+c.ruta, nil)
				req.Header = sesion.Clone()
				req.Header.Set("Accept-Encoding", c.acepta)
				req.Header.Set("X-Forwarded-For", "203.0.113.7")
				resp, err := http.DefaultTransport.RoundTrip(req)
				if err != nil || resp.StatusCode != 200 {
					b.Fatal(err, resp)
				}
				salen, _ = io.Copy(io.Discard, resp.Body)
				resp.Body.Close()
			}
			b.ReportMetric(float64(salen), "bytes/respuesta")
		})
	}
}

// La sección Seguridad del panel, con la auditoría a punto de rotar.
func BenchmarkAuditoria(b *testing.B) {
	path := filepath.Join(b.TempDir(), "a.jsonl")
	line := `{"time":"2026-11-01T12:00:00Z","event":"app_login","ip":"203.0.113.7","detail":{"app":"hola","usuario":"cuenta3"}}` + "\n"
	os.WriteFile(path, []byte(strings.Repeat(line, maxAuditBytes/len(line))), 0o600)
	b.ReportAllocs()
	for b.Loop() {
		if got := tailJSONL[auditEvent](path, 25); len(got) != 25 {
			b.Fatal(len(got))
		}
	}
}
