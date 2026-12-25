package leer

import (
	"context"
	"testing"
	"time"
)

// TestNextRound: sin nada que reintentar se duerme hasta el domingo; si algo
// falla, hasta que toque volver a pedirlo.
func TestNextRound(t *testing.T) {
	svc, s, c := newTestService(t)
	ctx := context.Background()
	if got, want := svc.round(ctx), time.Date(2026, 11, 15, 10, 0, 0, 0, madrid); !got.Equal(want) {
		t.Fatalf("sin nada: %v, quería %v", got, want)
	}
	s.flaky.Store(1)
	flaky, _, err := svc.save(ctx, "ana", s.url("/cambia"), nil, "web")
	if err != nil || flaky.State != stateError {
		t.Fatalf("la que falla: %+v %v", flaky, err)
	}
	if len(svc.kickC) != 1 {
		t.Fatal("una descarga fallida no despierta a la tarea")
	}
	<-svc.kickC
	if got, want := svc.round(ctx), c.now().Add(time.Hour); !got.Equal(want) {
		t.Fatalf("tras fallar: %v, quería %v", got, want)
	}
	if len(svc.kickC) != 0 {
		t.Fatal("la tarea se despierta a sí misma")
	}
	s.flaky.Store(1)
	c.add(61 * time.Minute)
	if got, want := svc.round(ctx), c.now().Add(4*time.Hour); !got.Equal(want) || len(svc.kickC) != 0 {
		t.Fatalf("al fallar el reintento: %v, quería %v; la tarea se despierta a sí misma: %v", got, want, len(svc.kickC) != 0)
	}
	// Uno que se queda a medias, a los 10 minutos.
	if _, _, err := svc.store.add(ctx, "ana", meta{URL: s.url("/latin1"), Origin: "web"}, c.now()); err != nil {
		t.Fatal(err)
	}
	c.add(3 * time.Minute)
	if got := svc.round(ctx).Sub(c.now()); got != roundGap {
		t.Fatalf("a medias: %v", got) // le faltan 7, pero no se mira más a menudo
	}
	if _, err := svc.store.db.Exec(ctx, `DROP TABLE articles CASCADE`); err != nil {
		t.Fatal(err)
	}
	if got := svc.round(ctx).Sub(c.now()); got != roundGap {
		t.Fatalf("con la base rota: %v", got)
	}
}

func TestNextWeekly(t *testing.T) {
	for now, want := range map[string]string{
		"2026-11-09 08:00": "2026-11-15 10:00", // lunes
		"2026-11-15 09:59": "2026-11-15 10:00",
		"2026-11-15 10:00": "2026-11-22 10:00",
		"2026-11-14 23:00": "2026-11-15 10:00",
		"2026-10-24 23:00": "2026-10-25 10:00", // esa noche cambia la hora
	} {
		at, _ := time.ParseInLocation("2006-01-02 15:04", now, madrid)
		if got := nextWeekly(at).Format("2006-01-02 15:04"); got != want {
			t.Errorf("desde %s: %s, quería %s", now, got, want)
		}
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
		if _, _, err := svc.store.add(ctx, "ana", meta{URL: "https://ejemplo.org/1"}, c.now()); err != nil {
			t.Fatal(err)
		}
		for _, o := range []string{"ana", "luis"} { // luis, sin nada pendiente
			if err := svc.store.setPrefs(ctx, o, prefs{Size: "m", Weekly: true}); err != nil {
				t.Fatal(err)
			}
		}
		exec(`ALTER TABLE ` + table + ` RENAME TO rota`)
		if svc.weekly(ctx) {
			t.Fatalf("sin %s: el aviso se da por bueno", table)
		}
		exec(`ALTER TABLE rota RENAME TO ` + table)
		for range 2 {
			if !svc.weekly(ctx) {
				t.Fatalf("sin %s: no se recupera", table)
			}
		}
		if n, err := svc.store.takeNotices(ctx, "ana", c.now()); err != nil || len(n) != 1 || n[0].Text != "📚 Tienes 1 artículo pendiente en Leer después." {
			t.Fatalf("sin %s: %+v %v", table, n, err)
		}
		// A quien no tenía nada no le llega más tarde ese día.
		if _, _, err := svc.store.add(ctx, "luis", meta{URL: "https://ejemplo.org/2"}, c.now()); err != nil {
			t.Fatal(err)
		}
		if !svc.weekly(ctx) {
			t.Fatal("no se recupera")
		}
		if n, err := svc.store.takeNotices(ctx, "luis", c.now()); err != nil || len(n) != 0 {
			t.Fatalf("aviso sin pendientes: %+v %v", n, err)
		}
	}
}

// TestWeeklyInMadrid: el domingo a las 10:00 es el de Madrid, diga lo que diga la
// zona del móvil.
func TestWeeklyInMadrid(t *testing.T) {
	svc, _, c := newTestService(t)
	ctx := context.Background()
	if _, _, err := svc.store.add(ctx, "ana", meta{URL: "https://ejemplo.org/1"}, c.now()); err != nil {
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
		c.mu.Lock()
		c.t = now // con su zona
		c.mu.Unlock()
		if _, err := svc.store.db.Exec(ctx, `DELETE FROM prefs`); err != nil {
			t.Fatal(err)
		}
		if err := svc.store.setPrefs(ctx, "ana", prefs{Size: "m", Weekly: true}); err != nil {
			t.Fatal(err)
		}
		svc.weekly(ctx)
		if n, err := svc.store.takeNotices(ctx, "ana", c.now()); err != nil || len(n) != want {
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
		if _, _, err := svc.store.add(ctx, "ana", meta{URL: u}, c.now()); err != nil {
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
