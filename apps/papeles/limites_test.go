package papeles

import (
	"context"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"homeserver/platform/app"
	"homeserver/platform/apptest"
	"homeserver/platform/images"
)

// pngHeader es un PNG que declara esas medidas y no trae nada más: basta para
// ver si se rechaza por el tamaño, antes de descodificar.
func pngHeader(w, h uint32) []byte {
	ihdr := append([]byte("IHDR"), binary.BigEndian.AppendUint32(binary.BigEndian.AppendUint32(nil, w), h)...)
	ihdr = append(ihdr, 8, 6, 0, 0, 0) // 8 bits, RGBA
	b := append([]byte("\x89PNG\r\n\x1a\n"), 0, 0, 0, 13)
	b = append(b, ihdr...)
	return binary.BigEndian.AppendUint32(b, crc32.ChecksumIEEE(ihdr))
}

func TestImageSizeLimit(t *testing.T) {
	msg := func(w, h uint32) string {
		_, _, _, err := prepare(t.Context(), "foto.png", pngHeader(w, h))
		if !app.IsBad(err) {
			t.Fatalf("%dx%d: %v", w, h, err)
		}
		return err.Error()
	}
	// 48 y 50 MP (modos de alta resolución), algo más de 24 y una bomba.
	for _, c := range []struct {
		w, h uint32
		want string
	}{{8064, 6048, "49 megapíxeles"}, {8160, 6144, "50 megapíxeles"}, {6500, 4000, "26 megapíxeles"}, {30000, 30000, "900 megapíxeles"}, {17000, 100, "demasiado larga"}} {
		if m := msg(c.w, c.h); !strings.Contains(m, c.want) {
			t.Errorf("%dx%d: %q", c.w, c.h, m)
		}
	}
	// Una foto de 24 de verdad (5712×4284) y una de 12 pasan el límite: aquí
	// fallan después, porque la imagen no trae los datos.
	for _, c := range [][2]uint32{{5712, 4284}, {4284, 5712}, {4032, 3024}} {
		if m := msg(c[0], c[1]); !strings.Contains(m, "dañada") {
			t.Errorf("%v: %q", c, m)
		}
	}
}

// Una sola imagen a la vez: mientras otra ocupa el turno se espera, y si la
// persona se va no se descodifica nada. Los PDF no esperan.
func TestOneImageAtATime(t *testing.T) {
	raw := testJPEG(t, 80, 40)
	done, err := images.Turn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if _, _, _, err := prepare(ctx, "a.jpg", raw); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("no espera su turno: %v", err)
	}
	if _, _, _, err := prepare(t.Context(), "a.pdf", []byte(testPDF)); err != nil {
		t.Errorf("pdf: %v", err)
	}
	done()
	// El turno se devuelve siempre, también tras un error.
	ctx, cancel = context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	prepare(ctx, "a.png", pngHeader(10, 10))
	if _, _, _, err := prepare(ctx, "a.jpg", raw); err != nil {
		t.Fatalf("después: %v", err)
	}
}

// Ni datos de los documentos en el log ni detalles internos en la web o en las
// tools.
func TestNoLeaks(t *testing.T) {
	e := newTestApp(t)
	svc, ctx := e.svc, t.Context()

	// La Agenda contesta repitiendo lo que se le mandó.
	ag := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		rw.WriteHeader(http.StatusBadRequest)
		rw.Write([]byte(`{"error":"no vale «DNI canario» de ana"}`))
	}))
	defer ag.Close()
	svc.agenda = newAgenda(ag.URL, testSign)
	if _, err := svc.saveDoc(ctx, "ana", doc{Type: "dni", Title: "DNI canario", Number: "00000000T", Expires: "2031-03-01", Notes: "nota canaria"}); err != nil {
		t.Fatal(err)
	}
	if out := e.logs.String(); !strings.Contains(out, "la agenda respondió 400") || strings.Contains(out, "canari") || strings.Contains(out, "ana") {
		t.Errorf("log de la agenda: %s", out)
	}

	apptest.BrokenDatabase(t, e.env.DB, e.url+"/doc/1", e.env.MCP, e.logs)
	c := apptest.Session(t, e.env.MCP, "ana")
	if got := apptest.Call(t, c, "papeles_guardar", map[string]any{"tipo": "dni", "titulo": "DNI canario"}, nil); got != "error: algo ha fallado en Papeles; prueba otra vez" {
		t.Errorf("guardar: %s", got)
	}
	if code, body := e.get("/", "ana"); code != http.StatusInternalServerError || strings.Contains(body, "SQLSTATE") {
		t.Errorf("inicio: %d %s", code, body)
	}
	if out := e.logs.String(); strings.Contains(out, "canari") {
		t.Errorf("log: %s", out)
	}
}
