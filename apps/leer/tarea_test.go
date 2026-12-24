package main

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
	if got, want := svc.round(ctx), nextWeekly(c.now()); !got.Equal(want) {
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
	} {
		at, _ := time.Parse("2006-01-02 15:04", now)
		if got := nextWeekly(at).Format("2006-01-02 15:04"); got != want {
			t.Errorf("desde %s: %s, quería %s", now, got, want)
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
