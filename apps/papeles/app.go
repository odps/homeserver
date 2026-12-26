// Package papeles guarda los documentos personales y sus vencimientos: DNI,
// pasaporte, carné, ITV, seguros, garantías, contratos… con sus escaneos. Se
// usa desde la web (sobre todo en el móvil) y con el asistente. Los avisos
// los manda la Agenda: tras cada cambio se le pasa la lista de caducidades.
// Todo lo de cada persona va cifrado (platform/seal), también los archivos.
package papeles

import (
	"context"
	"embed"
	"log/slog"
	"time"

	"homeserver/platform/app"
	"homeserver/platform/statefile"
)

//go:embed migrations/*.sql
var migrations embed.FS

// Spec describe la app para cmd/hs.
func Spec() app.App {
	return app.App{Name: "papeles", Title: "Papeles", Migrations: migrations, Keys: &app.Keys{}, Setup: setup}
}

func setup(env *app.Env) error {
	svc := &service{store: store{env.DB, env.Box}, files: newFileStore(env.DataDir, env.Box), log: env.Log,
		agenda: newAgenda(env.Config("AGENDA_URL", "http://127.0.0.1:8105"), env.SignTo("agenda"))}
	statefile.Clean(time.Now(), svc.files.dir)
	addTools(env, svc)
	_, err := newWeb(env, svc)
	return err
}

type service struct {
	store  store
	files  *fileStore
	log    *slog.Logger
	agenda *agendaClient    // nil: sin agenda (tests)
	now    func() time.Time // nil: time.Now
}

func (s *service) clock() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

func (s *service) today() time.Time { return s.clock().In(madrid) }

// saveDoc guarda el documento y avisa a la Agenda.
func (s *service) saveDoc(ctx context.Context, owner string, d doc) (int64, error) {
	id, err := s.store.saveDoc(ctx, owner, d)
	if err == nil {
		s.syncAgendaQuiet(ctx, owner)
	}
	return id, err
}

// renewDoc renueva el documento (fecha nueva o, sin ella, cada_meses) y
// avisa a la Agenda.
func (s *service) renewDoc(ctx context.Context, owner string, id int64, newDate string) (doc, error) {
	d, err := s.store.doc(ctx, owner, id)
	if err != nil {
		return d, err
	}
	if err := d.renew(newDate); err != nil {
		return d, err
	}
	if _, err := s.store.saveDoc(ctx, owner, d); err != nil {
		return d, err
	}
	s.syncAgendaQuiet(ctx, owner)
	return d, nil
}

// deleteDoc borra el documento con sus archivos (también del disco) y avisa
// a la Agenda.
func (s *service) deleteDoc(ctx context.Context, owner string, id int64) error {
	files, err := s.store.deleteDoc(ctx, owner, id)
	if err != nil {
		return err
	}
	for _, f := range files {
		s.files.remove(f)
	}
	s.syncAgendaQuiet(ctx, owner)
	return nil
}
