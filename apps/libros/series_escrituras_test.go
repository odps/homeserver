package main

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"testing"
	"time"

	"homeserver/platform/app"
	"homeserver/platform/dbtest"
)

// rowVersions es la versión física de cada fila de series y capítulos. Cambia
// con cualquier escritura: xmin y ctid al actualizar, xmax también al bloquear.
func rowVersions(t *testing.T, s seriesStore) map[string]string {
	t.Helper()
	rows, err := s.db.Query(context.Background(), `SELECT 'serie ' || id, concat_ws(' ', ctid, xmin, xmax) FROM comic_series
		UNION ALL SELECT 'capítulo ' || number, concat_ws(' ', ctid, xmin, xmax) FROM comic_chapters`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			t.Fatal(err)
		}
		out[k] = v
	}
	if rows.Err() != nil {
		t.Fatal(rows.Err())
	}
	return out
}

// changedRows son las filas que hay en after y no estaban igual en before.
func changedRows(before, after map[string]string) []string {
	return slices.Sorted(func(yield func(string) bool) {
		for k, v := range after {
			if before[k] != v && !yield(k) {
				return
			}
		}
	})
}

func testComic(chapters int) seriesData {
	d := seriesData{Title: "Serie", URL: "https://example.test/s", CoverURL: "https://example.test/c.png", Status: "ongoing", Kind: "manhwa",
		Authors: []string{"Autora"}, Genres: []string{"Acción", "Drama"}, Description: "Sinopsis"}
	for n := 1; n <= chapters; n++ {
		// Con nanosegundos: la base guarda microsegundos y eso no es un cambio.
		at := time.Date(2026, 10, n, 10, 0, 0, 123456789, time.UTC)
		d.Chapters = append(d.Chapters, chapterData{Number: float32(n) + 0.1, Title: fmt.Sprint("Capítulo ", n), URL: fmt.Sprint("https://example.test/s/", n), PublishedAt: &at})
	}
	return d
}

// Una pasada sin novedades no escribe nada, y con novedades solo lo que cambia.
// Antes se reescribían todos los capítulos de todas las series cada vez.
func TestSeriesSaveWritesOnlyChanges(t *testing.T) {
	st := newSeriesStore(dbtest.Migrated(t, migrations))
	ctx := context.Background()
	save := func(d seriesData, wantAdded int, wantChanged ...string) int64 {
		t.Helper()
		before := rowVersions(t, st)
		id, added, err := st.save(ctx, "asura", "serie", d)
		if err != nil {
			t.Fatal(err)
		}
		if added != wantAdded {
			t.Errorf("capítulos nuevos: %d, quiero %d", added, wantAdded)
		}
		if got := changedRows(before, rowVersions(t, st)); !slices.Equal(got, wantChanged) {
			t.Errorf("filas escritas: %v, quiero %v", got, wantChanged)
		}
		return id
	}

	d := testComic(3)
	id := save(d, 3, "capítulo 1.1", "capítulo 2.1", "capítulo 3.1", "serie 1")
	save(d, 0)
	// Lo mismo recién descargado, sin compartir punteros ni listas.
	if again := save(testComic(3), 0); again != id {
		t.Fatalf("id de una serie sin cambios: %d, quiero %d", again, id)
	}

	// Un capítulo corregido no es nuevo, y los demás no se tocan.
	d.Chapters[1].Title = "Otro título"
	save(d, 0, "capítulo 2.1")
	d.Chapters[1].PublishedAt = nil
	save(d, 0, "capítulo 2.1")

	// Uno que estaba en acceso anticipado y pasa a ser para todos ya se contó.
	until := time.Now().Add(time.Hour)
	early := chapterData{Number: 4.1, URL: "https://example.test/s/4", EarlyUntil: &until}
	d.Chapters = append(d.Chapters, early)
	save(d, 1, "capítulo 4.1", "serie 1")
	d.Chapters[3].EarlyUntil = nil
	save(d, 0, "capítulo 4.1")

	// Sale uno y retiran otro a la vez: hay uno nuevo.
	d.Chapters = append(d.Chapters[1:], chapterData{Number: 5, URL: "https://example.test/s/5"})
	save(d, 1, "capítulo 5", "serie 1")
	chapters, err := st.chapters(ctx, id)
	if err != nil || len(chapters) != 4 || chapters[0].Number != 5 || chapters[1].EarlyUntil != nil || chapters[3].Number != 2.1 || chapters[3].Title != "Otro título" {
		t.Fatalf("capítulos: %+v (%v)", chapters, err)
	}

	// Solo cambian los datos de la serie.
	d.Status = "completed"
	save(d, 0, "serie 1")
	s, err := st.get(ctx, app.Identity{User: "ana"}, id)
	if err != nil || s.Status != "completed" || s.LatestNumber == nil || *s.LatestNumber != 5 {
		t.Fatalf("serie: %+v (%v)", s, err)
	}

	// La hora de la comprobación sí se apunta de vez en cuando.
	ageChecks(t, st, checkSaveEvery+time.Minute)
	save(d, 0, "serie 1")
	save(d, 0)
}

// Aunque la base no se toque, cada serie se comprueba con la misma frecuencia
// y la ficha dice cuándo ha sido la última vez.
func TestSeriesCheckedTimeInMemory(t *testing.T) {
	st := newSeriesStore(dbtest.Migrated(t, migrations))
	ctx, ana := context.Background(), app.Identity{User: "ana"}
	save := func(s seriesStore) int64 {
		t.Helper()
		id, _, err := s.save(ctx, "asura", "serie", testComic(2))
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	pending := func(s seriesStore) int {
		t.Helper()
		list, err := s.stale(ctx, 30*time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		return len(list)
	}
	id := save(st)
	if n := pending(st); n != 0 {
		t.Fatalf("una serie que nadie sigue no se comprueba: %d", n)
	}
	if err := st.follow(ctx, ana, id); err != nil {
		t.Fatal(err)
	}
	if n := pending(st); n != 0 {
		t.Fatalf("recién comprobada y sale como pendiente: %d", n)
	}
	ageChecks(t, st, 31*time.Minute)
	if n := pending(st); n != 1 {
		t.Fatalf("a los 31 minutos toca otra vez: %d", n)
	}
	before := rowVersions(t, st)
	save(st)
	if !maps.Equal(before, rowVersions(t, st)) {
		t.Fatal("comprobar sin novedades ha escrito en la base")
	}
	if n := pending(st); n != 0 {
		t.Fatalf("se acaba de comprobar y se volvería a preguntar: %d", n)
	}
	list, err := st.followed(ctx, ana)
	if err != nil || len(list) != 1 || list[0].CheckedAt == nil || time.Since(*list[0].CheckedAt) > time.Minute {
		t.Fatalf("hora de la comprobación: %+v (%v)", list, err)
	}

	// Tras un reinicio solo se sabe lo que hay en la base: se pregunta una vez y
	// se apunta, para que otro reinicio enseguida no vuelva a preguntar.
	st = newSeriesStore(st.db)
	if n := pending(st); n != 1 {
		t.Fatalf("tras reiniciar: %d pendientes, quiero 1", n)
	}
	save(st)
	if n := pending(newSeriesStore(st.db)); n != 0 {
		t.Fatalf("un segundo reinicio vuelve a preguntar: %d", n)
	}
}

// Un capítulo de acceso anticipado no existe hasta que es para todos; entonces
// llega como nuevo y la pasarela lo ve en /api/series, que es de donde salen
// los avisos.
func TestSeriesEarlyAccessBecomesPublic(t *testing.T) {
	h := newHarness(t)
	sv, chapters := newTestSeries(t, h) // publica 3 y el 4 es de pago
	ctx := context.Background()
	h.do(t, "POST", "/api/series", map[string]string{"source": "asura", "id": "killer-pietro"})
	refresh := func(want int) Series {
		t.Helper()
		if _, added, err := sv.refresh(ctx, "asura", "killer-pietro"); err != nil || added != want {
			t.Fatalf("capítulos nuevos: %d (%v), quiero %d", added, err, want)
		}
		list := decode[[]Series](t, h.do(t, "GET", "/api/series", nil))
		if len(list) != 1 || list[0].LatestNumber == nil {
			t.Fatalf("series: %+v", list)
		}
		return list[0]
	}
	if s := refresh(0); *s.LatestNumber != 3 || s.Unread != 3 {
		t.Fatalf("con el 4 de pago: %+v", s)
	}
	*chapters = 4
	if s := refresh(1); *s.LatestNumber != 4 || s.Unread != 4 {
		t.Fatalf("con el 4 para todos: %+v", s)
	}
	if s := refresh(0); *s.LatestNumber != 4 || s.Unread != 4 {
		t.Fatalf("sin novedades: %+v", s)
	}
}

// Guardar la posición de lectura no escribe en ningún índice (updates HOT)
// mientras ninguno lleve una columna que cambie cada vez.
func TestProgressHasNoIndexOnChangingColumns(t *testing.T) {
	db := dbtest.Migrated(t, migrations)
	var names []string
	if err := db.QueryRow(context.Background(), `SELECT coalesce(array_agg(DISTINCT i.indexrelid::regclass::text), '{}')
		FROM pg_index i JOIN pg_attribute a ON a.attrelid = i.indrelid AND a.attnum = ANY(i.indkey)
		WHERE i.indrelid = 'progress'::regclass AND a.attname IN ('location', 'fraction', 'label', 'updated_at')`).Scan(&names); err != nil {
		t.Fatal(err)
	}
	if len(names) > 0 {
		t.Fatalf("índices que se reescriben con cada página: %v", names)
	}
}
