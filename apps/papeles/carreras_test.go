package papeles

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// Dos cosas a la vez: el móvil, la web y el asistente escriben los mismos documentos.

// Si el móvil se queda sin cobertura justo al confirmar, no se sabe si la fila ha quedado: el
// fichero no se puede tirar, porque al repetir se contesta que ya está y el móvil borra el suyo.
func TestFileCutAtCommit(t *testing.T) {
	e := newTestApp(t)
	var out docOut
	e.api("ana", "doc.create", obj{"title": "DNI", "type": "dni"}, 200, &out)
	d, err := e.svc.store.one(t.Context(), "ana", out.Doc.ID)
	if err != nil {
		t.Fatal(err)
	}
	// Confirmar tarda, y sigue adelante aunque quien lo pidió ya no esté.
	if _, err := e.env.DB.Exec(t.Context(), `CREATE FUNCTION slow() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN PERFORM pg_sleep(1); RETURN NULL; EXCEPTION WHEN query_canceled THEN RETURN NULL; END $$;
		CREATE CONSTRAINT TRIGGER slow AFTER INSERT ON files DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION slow()`); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() {
		for ctx.Err() == nil {
			var waiting bool
			e.env.DB.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_stat_activity WHERE wait_event = 'PgSleep' AND query ILIKE 'commit%'
				AND pid IN (SELECT pid FROM pg_locks WHERE relation = 'files'::regclass))`).Scan(&waiting)
			if waiting {
				cancel()
			}
			time.Sleep(10 * time.Millisecond)
		}
	}()
	if _, err := e.svc.addFile(ctx, "ana", d.ID, fileID, "dni.pdf", []byte(testPDF)); err == nil {
		t.Fatal("no se ha cortado: la prueba no comprueba nada")
	}
	for until := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if _, err := e.svc.store.fileByUID(t.Context(), "ana", fileID); err == nil {
			break
		} else if time.Now().After(until) {
			t.Fatal("la fila no ha quedado: la prueba no comprueba nada")
		}
	}
	if code, body := e.sube("ana", map[string]string{"doc_id": out.Doc.ID, "id": fileID}, upload{"dni.pdf", []byte(testPDF)}); code != 200 {
		t.Fatalf("al repetir: %d %s", code, body)
	}
	if code, body := e.get("/api/v1/file/full/"+fileID, "ana"); code != 200 || body != testPDF {
		t.Errorf("dice que está, y no: %d %s", code, body)
	}
}

// Lo que cambia el asistente no deshace lo que se renueva a la vez desde el móvil.
func TestSaveToolKeepsRenewal(t *testing.T) {
	e := newTestApp(t)
	svc, ctx := e.svc, t.Context()
	id, err := svc.saveDoc(ctx, "ana", sampleDNI())
	if err != nil {
		t.Fatal(err)
	}
	c := newMCP(t, e, "ana")
	done := make(chan string, 1)
	// El móvil está renovando, y tiene el cerrojo, cuando llega lo del asistente.
	err = svc.write(ctx, "ana", func(ctx context.Context, st store) error {
		d, err := st.doc(ctx, "ana", id)
		if err != nil {
			return err
		}
		go func() { done <- c.call("papeles_guardar", map[string]any{"id": id, "notas": "Cita pedida"}, nil) }()
		for until := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
			var waiting bool
			if err := st.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_locks w JOIN pg_locks h USING (locktype, database, classid, objid, objsubid)
				WHERE w.locktype = 'advisory' AND NOT w.granted AND h.granted AND h.pid = pg_backend_pid())`).Scan(&waiting); err != nil {
				return err
			}
			if waiting {
				break
			}
			if time.Now().After(until) {
				t.Error("el asistente no ha llegado a esperar")
				break
			}
		}
		d.Expires = "2041-03-01"
		_, err = st.saveDoc(ctx, "ana", d)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	<-done
	if d, err := svc.store.doc(ctx, "ana", id); err != nil || d.Expires != "2041-03-01" || d.Notes != "Cita pedida" {
		t.Errorf("caduca %s, notas %q, %v", d.Expires, d.Notes, err)
	}
}

// A la Agenda le llega la lista entera cada vez: la última tiene que ser la de ahora, aunque la
// de antes se haya entretenido por el camino.
func TestAgendaInOrder(t *testing.T) {
	svc, ctx := newTestService(t), t.Context()
	got, release := make(chan string, 2), make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got <- string(b)
		<-release
		w.Write([]byte(`{"agenda":true}`))
	}))
	defer srv.Close()
	id, err := svc.saveDoc(ctx, "ana", sampleDNI())
	if err != nil {
		t.Fatal(err)
	}
	svc.agenda = newAgenda(srv.URL, testSign)
	done := make(chan struct{}, 2)
	renew := func(date string) {
		svc.renewDoc(ctx, "ana", id, date)
		done <- struct{}{}
	}
	go renew("2041-03-01")
	<-got
	go renew("2042-03-01")
	select {
	case <-got:
		t.Error("van dos listas a la vez: la vieja puede llegar la última")
	case <-time.After(300 * time.Millisecond):
	}
	close(release)
	<-done
	<-done
	if last := ""; len(got) == 1 {
		if last = <-got; !strings.Contains(last, "2042-03-01") {
			t.Errorf("la última: %s", last)
		}
	}
}
