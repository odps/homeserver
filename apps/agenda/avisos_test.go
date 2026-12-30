package agenda

import (
	"context"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/emersion/go-ical"
	"github.com/emersion/go-imap/v2/imapclient"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"homeserver/platform/apptest"
)

// Avisos que no se pierden: con el reloj en la mano, lo que sale y lo que no.

type noticesBench struct {
	t   *testing.T
	svc *service
	c   *apptest.Clock
}

func newNoticesBench(t *testing.T, now string) *noticesBench {
	t.Helper()
	b := &noticesBench{t, newTestService(t), apptest.NewClock(at(now))}
	b.svc.now = b.c.Now
	b.svc.once = func(_ string, f func(context.Context)) { f(t.Context()) }
	if err := b.svc.store.ensureUser(t.Context(), "ana"); err != nil {
		t.Fatal(err)
	}
	return b
}

func (b *noticesBench) pool() *pgxpool.Pool { return b.svc.store.db.(*pgxpool.Pool) }

func (b *noticesBench) sql(sql string, args ...any) {
	b.t.Helper()
	if _, err := b.pool().Exec(b.t.Context(), sql, args...); err != nil {
		b.t.Fatal(err)
	}
}

// add crea algo de Ana a esa hora; un día solo es de todo el día.
func (b *noticesBench) add(comp, title, when string, alarms ...int) entry {
	b.t.Helper()
	allDay := len(when) == 10
	if allDay {
		when += " 00:00"
	}
	start := at(when)
	in := eventInput{Title: &title, AllDay: &allDay, Alarms: &alarms, Start: &start}
	if comp == ical.CompToDo {
		in.Start, in.Due = nil, &start
	}
	e, err := b.svc.create(b.t.Context(), "ana", "", comp, in)
	if err != nil {
		b.t.Fatal(err)
	}
	return e
}

// tick es una vuelta de la tarea a esa hora (vacía, a la de ahora): lo que recoge la pasarela.
func (b *noticesBench) tick(when string) string {
	b.t.Helper()
	if when != "" {
		b.c.Set(at(when))
	}
	b.svc.fireAlarms(b.t.Context())
	list, err := b.svc.store.takeNotices(b.t.Context(), "ana", b.c.Now())
	if err != nil {
		b.t.Fatal(err)
	}
	var out []string
	for _, n := range list {
		out = append(out, strings.ReplaceAll(strings.TrimPrefix(n.Text, "Recordatorio: "), "\n", " | "))
	}
	return strings.Join(out, " || ")
}

func (b *noticesBench) want(when, want string) {
	b.t.Helper()
	if got := b.tick(when); got != want {
		b.t.Fatalf("a las %s: %q, quería %q", b.c.Now().In(madrid).Format("02 15:04"), got, want)
	}
}

// El servidor ha estado parado desde antes del aviso hasta esa hora.
func TestLateReminders(t *testing.T) {
	b := newNoticesBench(t, "2026-11-01 08:00")
	event, task := ical.CompEvent, ical.CompToDo
	// Todos tenían su aviso el 3 a las 9:00.
	for _, c := range []struct {
		name, comp, when string
		alarm            int
		at, want         string
	}{
		{"cita, a su hora", event, "2026-11-03 20:00", 660, "2026-11-03 09:00", "X | Hoy a las 20:00."},
		{"cita, 31 min", event, "2026-11-03 20:00", 660, "2026-11-03 09:31", "X | Hoy a las 20:00."},
		{"cita, 10 h", event, "2026-11-03 20:00", 660, "2026-11-03 19:00", "X | Hoy a las 20:00."},
		{"cita, empezada", event, "2026-11-03 20:00", 660, "2026-11-03 20:00", ""},
		{"cita, al día siguiente", event, "2026-11-03 20:00", 660, "2026-11-04 09:00", ""},
		{"cita de mañana, al día siguiente", event, "2026-11-04 12:00", 27 * 60, "2026-11-04 09:00", "X | Hoy a las 12:00."},
		{"cita que avisa al empezar, 29 min", event, "2026-11-03 09:00", 0, "2026-11-03 09:29", "X | Hoy a las 09:00."},
		{"cita que avisa al empezar, 31 min", event, "2026-11-03 09:00", 0, "2026-11-03 09:31", ""},
		{"todo el día, 31 min", event, "2026-11-04", 900, "2026-11-03 09:31", "X | Mañana, todo el día."},
		{"todo el día, 10 h", event, "2026-11-04", 900, "2026-11-03 19:00", "X | Mañana, todo el día."},
		{"todo el día, el mismo día", event, "2026-11-04", 900, "2026-11-04 23:59", "X | Hoy, todo el día."},
		{"todo el día, pasado", event, "2026-11-04", 900, "2026-11-05 00:00", ""},
		{"tarea, 31 min", task, "2026-11-03 09:00", 0, "2026-11-03 09:31", "X | Vencía hoy a las 09:00."},
		{"tarea, 10 h", task, "2026-11-03 09:00", 0, "2026-11-03 19:00", "X | Vencía hoy a las 09:00."},
		{"tarea, al día siguiente", task, "2026-11-03 09:00", 0, "2026-11-04 08:59", "X | Vencía ayer a las 09:00."},
		{"tarea, dos días", task, "2026-11-03 09:00", 0, "2026-11-04 09:00", ""},
		{"tarea que vence hoy, 10 h", task, "2026-11-04", 900, "2026-11-04 19:00", "X | Vence hoy."},
	} {
		t.Run(c.name, func(t *testing.T) {
			b.t = t
			b.c.Set(at("2026-11-01 08:00"))
			e := b.add(c.comp, "X", c.when, c.alarm)
			b.want("2026-11-03 08:59", "")
			b.want(c.at, c.want)
			b.want("", "") // una sola vez
			if _, err := b.svc.remove(t.Context(), "ana", e.ID); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// Una serie parada varios días no suelta de golpe todas las veces; y con dos avisos
// pasados de la misma cita sale uno.
func TestLateSeries(t *testing.T) {
	b := newNoticesBench(t, "2026-11-01 08:00")
	e := b.add(ical.CompToDo, "Regar", "2026-11-01 10:00", 0)
	daily := "FREQ=DAILY"
	if _, err := b.svc.update(t.Context(), "ana", e.ID, eventInput{Repeat: &daily}); err != nil {
		t.Fatal(err)
	}
	b.want("2026-11-01 10:00", "Regar | Vence hoy a las 10:00.")
	b.want("2026-11-05 11:00", "Regar | Vencía hoy a las 10:00.")
	b.want("2026-11-06 10:00", "Regar | Vence hoy a las 10:00.")
	b.svc.remove(t.Context(), "ana", e.ID)
	b.add(ical.CompEvent, "Tren", "2026-11-08 12:00", 24*60, 60)
	b.want("2026-11-08 11:30", "Tren | Hoy a las 12:00.")
	b.want("2026-11-08 11:59", "")
}

// Una tarea sin fecha, con su aviso a una hora (así las guardan algunas apps del móvil).
func TestLateTaskWithoutDue(t *testing.T) {
	b := newNoticesBench(t, "2026-11-01 08:00")
	cal := mustCal(t, ics("BEGIN:VTODO", "UID:sola", "DTSTAMP:20261101T000000Z", "SUMMARY:Llamar",
		"BEGIN:VALARM", "ACTION:DISPLAY", "TRIGGER;VALUE=DATE-TIME:20261103T080000Z", "END:VALARM", "END:VTODO"))
	c, err := b.svc.store.collection(t.Context(), "ana", "cal", "personal")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.svc.store.putObject(t.Context(), c.ID, "sola.ics", cal, "", true, b.c.Now()); err != nil {
		t.Fatal(err)
	}
	b.want("2026-11-03 19:00", "Llamar")
	b.want("", "")
}

// El domingo que cambia la hora tiene 23: el lunes sigue siendo mañana.
func TestReminderAcrossDST(t *testing.T) {
	b := newNoticesBench(t, "2027-03-27 08:00")
	b.add(ical.CompEvent, "Notaría", "2027-03-29 09:00", 24*60)
	b.want("2027-03-28 09:00", "Notaría | Mañana a las 09:00.")
}

// Si algo falla una vez, el aviso sale a la siguiente, y solo uno.
func TestReminderFailsOnce(t *testing.T) {
	b := newNoticesBench(t, "2026-11-03 08:00")
	const dentist = "Dentista | Hoy a las 12:00."
	b.add(ical.CompEvent, "Dentista", "2026-11-03 12:00", 60, 30)
	fix := apptest.NoticesFail(t, b.pool())
	b.want("2026-11-03 11:00", "")
	fix()
	b.want("2026-11-03 11:01", dentist)
	b.want("2026-11-03 11:02", "")

	var good []byte
	if err := b.pool().QueryRow(t.Context(), `SELECT prefs_sealed FROM users WHERE username = 'ana'`).Scan(&good); err != nil {
		t.Fatal(err)
	}
	b.sql(`UPDATE users SET prefs_sealed = 'roto'`)
	b.want("2026-11-03 11:30", "")
	b.sql(`UPDATE users SET prefs_sealed = $1`, good)
	b.want("2026-11-03 11:31", dentist)
	b.want("2026-11-03 11:32", "")
}

// Un evento que no se puede leer no deja a los demás sin aviso.
func TestBrokenEventDoesNotStopTheRest(t *testing.T) {
	b := newNoticesBench(t, "2026-11-03 08:00")
	bad := b.add(ical.CompEvent, "Roto", "2026-11-03 12:00", 60)
	b.add(ical.CompEvent, "Sano", "2026-11-03 12:00", 60)
	b.sql(`UPDATE objects SET sealed = 'roto' WHERE id = $1`, bad.ID)
	b.want("2026-11-03 11:00", "Sano | Hoy a las 12:00.")
}

// Retocarlo entre su hora y la vuelta de la tarea no se salta el aviso; moverlo, sí.
func TestEditWhileDue(t *testing.T) {
	b := newNoticesBench(t, "2026-11-03 08:00")
	e := b.add(ical.CompEvent, "Dentista", "2026-11-03 12:00", 60)
	b.c.Set(at("2026-11-03 11:00").Add(20 * time.Second))
	title := "Dentista nuevo"
	if _, err := b.svc.update(t.Context(), "ana", e.ID, eventInput{Title: &title}); err != nil {
		t.Fatal(err)
	}
	b.want("2026-11-03 11:01", "Dentista nuevo | Hoy a las 12:00.")
	b.want("2026-11-03 11:02", "")

	f := b.add(ical.CompEvent, "Banco", "2026-11-03 13:00", 60)
	b.c.Set(at("2026-11-03 12:00").Add(20 * time.Second))
	later := at("2026-11-03 18:00")
	if _, err := b.svc.update(t.Context(), "ana", f.ID, eventInput{Start: &later}); err != nil {
		t.Fatal(err)
	}
	b.want("2026-11-03 12:01", "")
	b.want("2026-11-03 17:00", "Banco | Hoy a las 18:00.")
}

// Papeles: el aviso de hoy sale aunque la lista llegue tarde, y no se repite.
func TestDeadlineArrivesLate(t *testing.T) {
	b := newNoticesBench(t, "2026-11-03 11:00")
	send := func(title string) {
		t.Helper()
		list := []deadline{{ID: 1, Title: title, Date: "2026-11-10", Alarms: []int{30, 7, 2}}}
		if _, _, err := b.svc.syncDeadlines(t.Context(), "ana", list); err != nil {
			t.Fatal(err)
		}
	}
	send("Caduca: ITV")
	b.want("2026-11-03 11:01", "Caduca: ITV | El mar 10 nov, todo el día (faltan 7 días). | Vencimiento de Papeles. Los datos y los avisos se cambian allí.")
	b.c.Set(at("2026-11-03 12:00"))
	send("Caduca: ITV del coche")
	b.want("2026-11-03 12:01", "")

	// Cambiado justo a su hora, antes de que saliera.
	b.c.Set(at("2026-11-08 09:00").Add(20 * time.Second))
	send("Caduca: ITV")
	if got := b.tick("2026-11-08 09:01"); !strings.Contains(got, "faltan 2 días") {
		t.Fatalf("a su hora: %q", got)
	}
	b.want("2026-11-08 09:02", "")
}

// Parado desde antes de los dos avisos de un papel: sale uno, con los días que faltan de
// verdad; caducado, ninguno.
func TestDeadlineOutage(t *testing.T) {
	for when, want := range map[string]string{
		"2026-11-03 09:31": "(faltan 7 días)", "2026-11-03 19:00": "(faltan 7 días)", "2026-11-04 08:00": "(faltan 6 días)",
		"2026-11-09 08:00": "Mañana, todo", "2026-11-10 23:59": "Hoy, todo", "2026-11-11 00:00": "",
	} {
		t.Run(when, func(t *testing.T) {
			b := newNoticesBench(t, "2026-11-01 11:00")
			if _, _, err := b.svc.syncDeadlines(t.Context(), "ana", []deadline{{ID: 1, Title: "Caduca: DNI", Date: "2026-11-10", Alarms: []int{7, 2}}}); err != nil {
				t.Fatal(err)
			}
			if got := b.tick(when); strings.Count(got, "Caduca: DNI") != min(1, len(want)) || !strings.Contains(got, want) {
				t.Fatalf("%q", got)
			}
			b.want("", "")
		})
	}
}

// «Buenos días»: si no se puede guardar, no consta como dado.
func TestSummaryFailsOnce(t *testing.T) {
	b := newNoticesBench(t, "2026-11-03 07:45")
	summaries := func() (n int) {
		t.Helper()
		b.svc.dueSummary(t.Context(), "ana")
		list, err := b.svc.store.takeNotices(t.Context(), "ana", b.c.Now())
		if err != nil {
			t.Fatal(err)
		}
		return len(list)
	}
	logs := logTo(b.svc)
	fix := apptest.NoticesFail(t, b.pool())
	if summaries() != 0 || !strings.Contains(logs.String(), "resumen de la mañana") {
		t.Fatalf("no lo dice: %s", logs)
	}
	fix()
	b.c.Set(at("2026-11-03 07:46"))
	if n := summaries(); n != 1 {
		t.Fatalf("a la segunda: %d", n)
	}
	if n := summaries(); n != 0 {
		t.Fatalf("se repite: %d", n)
	}
	b.c.Set(at("2026-11-04 07:45"))
	if n := summaries(); n != 1 {
		t.Fatalf("al día siguiente: %d", n)
	}
}

// cutAfterFirst es la base de datos, y el tiempo se acaba al guardar el primer correo.
type cutAfterFirst struct {
	conn
	cut func()
}

type cutRow struct {
	pgx.Row
	cut func()
}

func (r cutRow) Scan(dest ...any) error { defer r.cut(); return r.Row.Scan(dest...) }

func (c cutAfterFirst) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	row := c.conn.QueryRow(ctx, sql, args...)
	if strings.HasPrefix(sql, "INSERT INTO messages") {
		return cutRow{row, c.cut}
	}
	return row
}

// Si se acaba el tiempo a mitad de un lote, lo que falta se lee la vez siguiente.
func TestMailCutHalfway(t *testing.T) {
	svc := newTestService(t)
	ctx := t.Context()
	svc.store.ensureUser(ctx, "ana")
	host, port, _ := imapServer(t)
	dial := func(a mailAccount) (*imapclient.Client, error) {
		return imapclient.DialInsecure(net.JoinHostPort(host, itoa(port)), nil)
	}
	svc.mail.dial = dial
	admin, err := dial(mailAccount{})
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	if err := admin.Login("ana@example.com", "clave-app").Wait(); err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"uno", "dos", "tres"} {
		appendMail(t, admin, "INBOX", "From: luis@example.com\nSubject: "+s+"\nDate: "+time.Now().Format(time.RFC1123Z)+"\n\nHola.\n")
	}
	a := mailAccount{Owner: "ana", Kind: "imap", Address: "ana@example.com", Host: host, Port: port, Username: "ana@example.com", Secret: svc.mail.seal.seal("clave-app")}
	if a.ID, err = svc.store.addAccount(ctx, a); err != nil {
		t.Fatal(err)
	}
	short, cut := context.WithCancel(ctx)
	svc.mail.store.db = cutAfterFirst{svc.store.db, cut}
	if n, err := svc.mail.syncAccount(short, a); err == nil || n != 1 {
		t.Fatalf("cortado: %d %v", n, err)
	}
	svc.mail.store.db = svc.store.db
	accts, err := svc.store.accounts(ctx, "ana")
	if err != nil || len(accts) != 1 {
		t.Fatal(err)
	}
	if _, err := svc.mail.syncAccount(ctx, accts[0]); err != nil {
		t.Fatal(err)
	}
	if l, _ := svc.store.searchMessages(ctx, "ana", mailQuery{}); len(l) != 3 {
		t.Fatalf("se pierden: hay %d", len(l))
	}
}

// Un aviso puesto con mucha antelación (lo hacen las agendas de los móviles), y el de algo para
// dentro de más de un año, también salen.
func TestFarReminders(t *testing.T) {
	b := newNoticesBench(t, "2026-11-01 08:00")
	const day = 24 * 60
	b.add(ical.CompEvent, "Boda", "2026-12-20 12:00", 30*day, 14*day)
	b.want("2026-11-20 12:00", "Boda | El dom 20 dic a las 12:00.")
	b.want("2026-12-06 12:00", "Boda | El dom 20 dic a las 12:00.")
	b.want("2026-12-20 11:00", "")
	b.add(ical.CompEvent, "Pasaporte", "2028-03-10 10:00", day)
	b.want("2028-03-09 10:00", "Pasaporte | Mañana a las 10:00.")
	e := b.add(ical.CompEvent, "ITV", "2028-04-10 10:00", day)
	rule := "FREQ=YEARLY;INTERVAL=2"
	if _, err := b.svc.update(t.Context(), "ana", e.ID, eventInput{Repeat: &rule}); err != nil {
		t.Fatal(err)
	}
	b.want("2028-04-09 10:00", "ITV | Mañana a las 10:00.")
	b.want("2030-04-09 10:00", "ITV | Mañana a las 10:00.")
}

// A un vencimiento se le puede poner otro aviso en el calendario del móvil. Si ya ha salido hoy, cambiar el
// documento en Papeles no lo repite.
func TestDeadlineKeepsOwnReminderOnce(t *testing.T) {
	b := newNoticesBench(t, "2026-11-01 11:00")
	send := func(title string, alarms ...int) {
		t.Helper()
		if _, _, err := b.svc.syncDeadlines(t.Context(), "ana", []deadline{{ID: 1, Title: title, Date: "2026-11-04", Alarms: alarms}}); err != nil {
			t.Fatal(err)
		}
	}
	const notes = " | Vencimiento de Papeles. Los datos y los avisos se cambian allí."
	send("Caduca: DNI")
	list, err := b.svc.agenda(t.Context(), "ana", at("2026-11-04 00:00"), at("2026-11-05 00:00"))
	if err != nil || len(list) != 1 {
		t.Fatal(list, err)
	}
	// La víspera a las 8:00, puesto en el calendario del móvil.
	o, err := b.svc.store.objectByID(t.Context(), "ana", list[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	cal := mustCal(t, o.Data)
	m, _ := master(cal)
	setAlarms(m, "Caduca: DNI", []int{16 * 60}, false)
	if _, err := b.svc.store.putObject(t.Context(), o.CollID, o.Name, cal, o.ETag, false, b.c.Now()); err != nil {
		t.Fatal(err)
	}
	b.want("2026-11-03 08:00", "Caduca: DNI | Mañana, todo el día."+notes)
	b.c.Set(at("2026-11-03 11:00"))
	send("Caduca: DNI de Ana")
	b.want("2026-11-03 11:01", "")
	send("Caduca: DNI de Ana", 1) // pero el que se acaba de pedir para hoy, sí
	b.want("2026-11-03 11:02", "Caduca: DNI de Ana | Mañana, todo el día."+notes)
	send("Caduca: el DNI de Ana", 1)
	b.want("2026-11-03 11:03", "")
}
