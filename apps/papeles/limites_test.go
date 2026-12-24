package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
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
		var fe fileErr
		if !errors.As(err, &fe) {
			t.Fatalf("%dx%d: %v", w, h, err)
		}
		return string(fe)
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
	imageTurn <- struct{}{}
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if _, _, _, err := prepare(ctx, "a.jpg", raw); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("no espera su turno: %v", err)
	}
	if _, _, _, err := prepare(t.Context(), "a.pdf", []byte(testPDF)); err != nil {
		t.Errorf("pdf: %v", err)
	}
	<-imageTurn
	// El turno se devuelve siempre, también tras un error.
	prepare(t.Context(), "a.png", pngHeader(10, 10))
	if _, _, _, err := prepare(t.Context(), "a.jpg", raw); err != nil || len(imageTurn) != 0 {
		t.Fatalf("después: %v (turnos ocupados: %d)", err, len(imageTurn))
	}
}

// Ni datos de los documentos en el log ni detalles internos en la web o en las
// tools.
func TestNoLeaks(t *testing.T) {
	svc := newTestService(t)
	var buf bytes.Buffer
	svc.log = slog.New(slog.NewTextHandler(&buf, nil))
	ctx := t.Context()
	e := newWebEnvWith(t, svc)

	// La Agenda contesta repitiendo lo que se le mandó.
	ag := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		rw.WriteHeader(http.StatusBadRequest)
		rw.Write([]byte(`{"error":"no vale «DNI canario» de ana"}`))
	}))
	defer ag.Close()
	svc.agenda = &agendaClient{base: ag.URL, http: ag.Client()}
	if _, err := svc.saveDoc(ctx, "ana", doc{Type: "dni", Title: "DNI canario", Number: "00000000T", Expires: "2031-03-01", Notes: "nota canaria"}); err != nil {
		t.Fatal(err)
	}
	if out := buf.String(); !strings.Contains(out, "la agenda respondió 400") || strings.Contains(out, "canari") || strings.Contains(out, "ana") {
		t.Errorf("log de la agenda: %s", out)
	}

	c := newMCP(t, svc, "ana")
	if _, err := svc.store.db.Exec(ctx, `ALTER TABLE docs RENAME TO docs_rota`); err != nil {
		t.Fatal(err)
	}
	bodies := map[string]string{}
	for tool, args := range map[string]map[string]any{"papeles_lista": {}, "papeles_ver": {"id": 1}, "papeles_guardar": {"tipo": "dni", "titulo": "DNI canario"},
		"papeles_renovar": {"id": 1}, "papeles_borrar": {"id": 1}} {
		res, err := c.sess.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: args})
		if err != nil || !res.IsError {
			t.Fatalf("%s: %v %+v", tool, err, res)
		}
		bodies[tool] = res.Content[0].(*mcp.TextContent).Text
	}
	_, bodies["/"] = e.get("/", "ana")
	_, bodies["/doc/1"] = e.get("/doc/1", "ana")
	for where, body := range bodies {
		if !strings.Contains(body, string(errInternal)) || strings.Contains(body, "SQLSTATE") || strings.Contains(body, "relation") {
			t.Errorf("%s: %s", where, body)
		}
	}
	if out := buf.String(); !strings.Contains(out, "SQLSTATE") || strings.Contains(out, "canari") {
		t.Errorf("log: %s", out)
	}
}
