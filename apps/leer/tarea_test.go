package leer

import (
	"context"
	"testing"
	"time"
)

// TestNextRound: los reintentos duermen hasta que toque volver a pedir algo; el aviso, hasta
// las 10:00 de cada día (y solo el domingo mira nada).
func TestNextRound(t *testing.T) {
	svc, s, c := newTestService(t)
	ctx := t.Context()
	next := func(what string, want time.Time) {
		t.Helper()
		if got := svc.tasks.Next(); !got.Equal(want) {
			t.Fatalf("%s: %v, quería %v", what, got, want)
		}
	}
	tomorrow := time.Date(2026, 11, 9, 10, 0, 0, 0, madrid)
	next("recién arrancada, sin prisa", c.Now().Add(roundGap))
	c.Add(roundGap)
	svc.tasks.Pass(ctx)
	next("sin nada", tomorrow)
	s.flaky.Store(1)
	flaky, _, err := svc.save(ctx, "ana", s.url("/cambia"), nil, "web")
	if err != nil || flaky.State != stateError {
		t.Fatalf("la que falla: %+v %v", flaky, err)
	}
	next("una descarga fallida despierta a la tarea", c.Now())
	svc.tasks.Pass(ctx)
	next("tras fallar", c.Now().Add(time.Hour))
	s.flaky.Store(1)
	c.Add(61 * time.Minute)
	svc.tasks.Pass(ctx)
	next("al fallar el reintento", c.Now().Add(4*time.Hour))
	// Uno que se queda a medias, a los 10 minutos.
	if _, _, err := svc.store.add(ctx, "ana", meta{URL: s.url("/latin1"), Origin: "web"}, c.Now()); err != nil {
		t.Fatal(err)
	}
	c.Add(3 * time.Minute)
	svc.retries.Soon(0)
	svc.tasks.Pass(ctx)
	next("a medias", c.Now().Add(roundGap)) // le faltan 7, pero no se mira más a menudo
	c.Add(roundGap)
	if _, err := svc.store.db.Exec(ctx, `DROP TABLE articles CASCADE`); err != nil {
		t.Fatal(err)
	}
	svc.tasks.Pass(ctx)
	next("con la base rota", c.Now().Add(roundGap))
}

// TestWeeklySoon: a quien enciende el aviso en domingo le llega ese mismo día.
func TestWeeklySoon(t *testing.T) {
	svc, _, c := newTestService(t)
	ctx := t.Context()
	c.Add(roundGap)
	svc.tasks.Pass(ctx)
	if _, _, err := svc.store.add(ctx, "ana", meta{URL: "https://ejemplo.org/1"}, c.Now()); err != nil {
		t.Fatal(err)
	}
	if err := svc.setPrefs(ctx, "ana", prefs{Size: "m", Weekly: true}); err != nil {
		t.Fatal(err)
	}
	svc.tasks.Pass(ctx)
	if n, err := svc.store.takeNotices(ctx, "ana", c.Now()); err != nil || len(n) != 1 {
		t.Fatalf("%+v %v", n, err)
	}
}

// TestWeeklyRetries: si algo falla al contar los pendientes o al apuntar el
// aviso, no se da por hecho y sale en la pasada siguiente, una sola vez.
func TestWeeklyRetries(t *testing.T) {
	for _, table := range []string{"articles", "notices"} {
		svc, _, c := newTestService(t)
		ctx := context.Background()
		exec := func(sql string) {
			t.Helper()
			if _, err := svc.store.db.Exec(ctx, sql); err != nil {
				t.Fatal(err)
			}
		}
		if _, _, err := svc.store.add(ctx, "ana", meta{URL: "https://ejemplo.org/1"}, c.Now()); err != nil {
			t.Fatal(err)
		}
		for _, o := range []string{"ana", "luis"} { // luis, sin nada pendiente
			if err := svc.store.setPrefs(ctx, o, prefs{Size: "m", Weekly: true}); err != nil {
				t.Fatal(err)
			}
		}
		exec(`ALTER TABLE ` + table + ` RENAME TO rota`)
		if svc.weekly(ctx) == nil {
			t.Fatalf("sin %s: el aviso se da por bueno", table)
		}
		exec(`ALTER TABLE rota RENAME TO ` + table)
		for range 2 {
			if err := svc.weekly(ctx); err != nil {
				t.Fatalf("sin %s: no se recupera: %v", table, err)
			}
		}
		if n, err := svc.store.takeNotices(ctx, "ana", c.Now()); err != nil || len(n) != 1 || n[0].Text != "📚 Tienes 1 artículo pendiente en Leer después." {
			t.Fatalf("sin %s: %+v %v", table, n, err)
		}
		// A quien no tenía nada no le llega más tarde ese día.
		if _, _, err := svc.store.add(ctx, "luis", meta{URL: "https://ejemplo.org/2"}, c.Now()); err != nil {
			t.Fatal(err)
		}
		if err := svc.weekly(ctx); err != nil {
			t.Fatal(err)
		}
		if n, err := svc.store.takeNotices(ctx, "luis", c.Now()); err != nil || len(n) != 0 {
			t.Fatalf("aviso sin pendientes: %+v %v", n, err)
		}
	}
}

// TestWeeklyInMadrid: el domingo a las 10:00 es el de Madrid, diga lo que diga la
// zona del móvil.
func TestWeeklyInMadrid(t *testing.T) {
	svc, _, c := newTestService(t)
	ctx := context.Background()
	if _, _, err := svc.store.add(ctx, "ana", meta{URL: "https://ejemplo.org/1"}, c.Now()); err != nil {
		t.Fatal(err)
	}
	for at, want := range map[string]int{
		"2026-11-08T08:59:00Z":      0, // 9:59
		"2026-11-08T09:00:00Z":      1,
		"2026-07-05T08:00:00Z":      1, // en verano, dos horas más
		"2026-11-07T23:30:00-11:00": 1, // sábado en el móvil, domingo a las 11:30 aquí
		"2026-11-08T23:30:00Z":      0, // ya es lunes
		"2026-11-08T12:00:00+13:00": 0, // mediodía del domingo en el móvil, medianoche aquí
	} {
		now, err := time.Parse(time.RFC3339, at)
		if err != nil {
			t.Fatal(err)
		}
		c.Set(now) // con su zona
		if _, err := svc.store.db.Exec(ctx, `DELETE FROM prefs`); err != nil {
			t.Fatal(err)
		}
		if err := svc.store.setPrefs(ctx, "ana", prefs{Size: "m", Weekly: true}); err != nil {
			t.Fatal(err)
		}
		svc.weekly(ctx)
		if n, err := svc.store.takeNotices(ctx, "ana", c.Now()); err != nil || len(n) != want {
			t.Errorf("%s: %d avisos, quería %d (%v)", at, len(n), want, err)
		}
	}
}

// TestSavedInMadrid: el día en que se guardó algo, también.
func TestSavedInMadrid(t *testing.T) {
	now := time.Date(2026, 1, 1, 9, 0, 0, 0, madrid)
	for at, want := range map[string]string{
		"2025-12-31T23:30:00Z": "hoy",
		"2025-12-31T22:30:00Z": "ayer",
		"2025-11-30T23:30:00Z": "1 dic 2025",
	} {
		saved, _ := time.Parse(time.RFC3339, at)
		if got := savedES(saved, now); got != want {
			t.Errorf("%s: %q, quería %q", at, got, want)
		}
	}
}

// TestTagsCache: las etiquetas se cuentan una vez y se vuelven a contar al
// cambiar, sin mezclar personas.
func TestTagsCache(t *testing.T) {
	svc, s, _ := newTestService(t)
	ctx := context.Background()
	check := func(owner string, want ...string) {
		t.Helper()
		got, err := svc.allTags(ctx, owner)
		if err != nil || len(got) != len(want) {
			t.Fatalf("%s: %+v %v, quería %v", owner, got, err, want)
		}
		for i := range want {
			if got[i].Name != want[i] {
				t.Fatalf("%s: %+v, quería %v", owner, got, want)
			}
		}
	}
	check("ana")
	a, _, err := svc.save(ctx, "ana", s.url("/articulo/tomates"), []string{"huerto"}, "web")
	if err != nil {
		t.Fatal(err)
	}
	check("ana", "huerto")
	check("luis")
	if _, _, err := svc.save(ctx, "ana", s.url("/articulo/tomates"), []string{"verano"}, "web"); err != nil {
		t.Fatal(err)
	}
	check("ana", "huerto", "verano")
	if _, err := svc.setTags(ctx, "ana", a.ID, []string{"cocina"}); err != nil {
		t.Fatal(err)
	}
	check("ana", "cocina")
	// Sin cambios no se vuelve a leer: ni con la fila ilegible se entera.
	if _, err := svc.store.db.Exec(ctx, `UPDATE articles SET sealed = '\x00'`); err != nil {
		t.Fatal(err)
	}
	check("ana", "cocina")
	if err := svc.delete(ctx, "ana", a.ID); err != nil {
		t.Fatal(err)
	}
	check("ana")
}

// TestListTotal: el total cuenta también lo que no cabe en la lista.
func TestListTotal(t *testing.T) {
	svc, _, c := newTestService(t)
	ctx := context.Background()
	for _, u := range []string{"https://ejemplo.org/1", "https://ejemplo.org/2", "https://ejemplo.org/3"} {
		if _, _, err := svc.store.add(ctx, "ana", meta{URL: u}, c.Now()); err != nil {
			t.Fatal(err)
		}
	}
	for limit, rows := range map[int]int{0: 3, 2: 2, 3: 3, 4: 3} {
		list, total, err := svc.store.list(ctx, "ana", filter{List: listAll, Limit: limit})
		if err != nil || total != 3 || len(list) != rows {
			t.Errorf("con tope %d: %d de %d, %v", limit, len(list), total, err)
		}
	}
}
