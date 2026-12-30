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

	"github.com/jackc/pgx/v5"

	"homeserver/platform/app"
	"homeserver/platform/jobs"
	"homeserver/platform/ops"
	"homeserver/platform/statefile"
)

//go:embed migrations/*.sql
var migrations embed.FS

// Spec describe la app para cmd/hs.
func Spec() app.App {
	return app.App{Name: "papeles", Title: "Papeles", Migrations: migrations, Keys: &app.Keys{}, Setup: setup, Exports: exports, API: describe}
}

func setup(env *app.Env) error {
	svc := &service{store: store{env.DB, env.Box}, files: newFileStore(env.DataDir, env.Box), log: env.Log, now: time.Now,
		agenda: newAgenda(env.Config("AGENDA_URL", "http://127.0.0.1:8105"), env.SignTo("agenda"))}
	statefile.Clean(time.Now(), svc.files.dir)
	mountAPI(env, svc)
	env.Go("tareas", svc.newTasks().Run)
	addTools(env, svc)
	_, err := newWeb(env, svc)
	return err
}

type service struct {
	store  store
	files  *fileStore
	log    *slog.Logger
	reg    *ops.Registry // lo pone newOps
	agenda *agendaClient // nil: sin agenda (tests)
	now    func() time.Time

	agendaJob *jobs.Job // syncAll, una vez al día
}

func (s *service) newTasks() *jobs.Loop {
	s.agendaJob = &jobs.Job{Name: "vencimientos a la agenda", Do: s.syncAll, Retry: agendaRetry}
	return jobs.New(s.log, s.now, &jobs.Job{Name: "lo caducado", Do: s.reg.Purge}, s.agendaJob)
}

func (s *service) today() time.Time { return s.now().In(madrid) }

// write es una escritura de la web o de una tool, con el cerrojo de la persona (ops.Registry).
// do puede ejecutarse dos veces.
func (s *service) write(ctx context.Context, owner string, do func(ctx context.Context, st store) error) error {
	return s.reg.Write(ctx, owner, func(ctx context.Context, tx pgx.Tx) error { return do(ctx, s.store.in(tx)) })
}

// saveDoc guarda el documento y avisa a la Agenda.
func (s *service) saveDoc(ctx context.Context, owner string, d doc) (int64, error) {
	var id int64
	err := s.write(ctx, owner, func(ctx context.Context, st store) (err error) {
		id, err = st.saveDoc(ctx, owner, d)
		return err
	})
	if err == nil {
		s.syncAgendaQuiet(ctx, owner)
	}
	return id, err
}

// changeDoc cambia un documento y avisa a la Agenda. Se lee ya con el cerrojo: si no, se
// guardaría encima de lo que otro acaba de cambiar.
func (s *service) changeDoc(ctx context.Context, owner string, id int64, change func(*doc) error) (doc, error) {
	var d doc
	err := s.write(ctx, owner, func(ctx context.Context, st store) (err error) {
		if d, err = st.doc(ctx, owner, id); err != nil {
			return err
		}
		if err = change(&d); err != nil {
			return err
		}
		_, err = st.saveDoc(ctx, owner, d)
		return err
	})
	if err == nil {
		s.syncAgendaQuiet(ctx, owner)
	}
	return d, err
}

// renewDoc renueva el documento: fecha nueva o, sin ella, cada_meses.
func (s *service) renewDoc(ctx context.Context, owner string, id int64, newDate string) (doc, error) {
	return s.changeDoc(ctx, owner, id, func(d *doc) error { return d.renew(newDate) })
}

// deleteDoc borra el documento con sus archivos (también del disco) y avisa
// a la Agenda.
func (s *service) deleteDoc(ctx context.Context, owner string, id int64) error {
	var files []int64
	err := s.write(ctx, owner, func(ctx context.Context, st store) (err error) {
		files, err = st.deleteDoc(ctx, owner, id)
		return err
	})
	if err != nil {
		return err
	}
	for _, f := range files {
		s.files.remove(f)
	}
	s.syncAgendaQuiet(ctx, owner)
	return nil
}
