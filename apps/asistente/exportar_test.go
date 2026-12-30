package asistente

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"homeserver/platform/dbtest"
	"homeserver/platform/seal"
)

// Las notas no dicen de quién son, y el chat puede haber sido de otra cuenta: se lleva las notas,
// sus recuerdos y la conversación de desde que es suya.
func TestExportar(t *testing.T) {
	box, _ := seal.Load("")
	s := store{dbtest.MigratedSteps(t, migrations, steps(box)), box}
	ctx := t.Context()
	if _, err := s.addNote(ctx, "La nota de la caldera"); err != nil {
		t.Fatal(err)
	}
	for _, sql := range []string{
		`INSERT INTO chats (chat_id, reset_at, owner, owner_since) VALUES (1, '-infinity', 'ana', now() - interval '1 day'), (2, '-infinity', 'luis', '-infinity')`,
	} {
		if _, err := s.db.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	for _, m := range []struct {
		chat  int
		texto string
		hace  time.Duration
	}{{1, "Lo de antes, de otra cuenta", 48 * time.Hour}, {1, "Lo de ana", time.Hour}, {2, "Lo de luis", time.Hour}} {
		if _, err := s.db.Exec(ctx, `INSERT INTO messages (chat_id, role, sealed, said_at, created_at) VALUES ($1, 'user', $2, $3, $3)`,
			m.chat, box.SealString(sealTurn, m.texto), time.Now().Add(-m.hace)); err != nil {
			t.Fatal(err)
		}
	}
	var b bytes.Buffer
	if _, bad, err := Spec().ExportTo(ctx, s.db, box, "ana", time.Now(), &b); err != nil || bad != 0 {
		t.Fatal(bad, err)
	}
	out := b.String()
	if !strings.Contains(out, "La nota de la caldera") || !strings.Contains(out, "Lo de ana") || strings.Contains(out, "otra cuenta") || strings.Contains(out, "luis") {
		t.Error(out)
	}
}
