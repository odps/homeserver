package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"homeserver/internal/gateway"
	"homeserver/platform/app"
	"homeserver/platform/db"
	"homeserver/platform/dbtest"
	"homeserver/platform/seal"
)

// noExport es lo que no sale en «Exportar mis datos» (app.Export), y por qué: una tabla
// («app.tabla») o una columna («app.tabla.columna»). Lo que no esté ni aquí ni en el Spec de su
// app hace fallar la prueba: una tabla nueva no se puede quedar fuera sin que nadie lo decida.
var noExport = map[string]string{
	"agenda.mail_accounts.secret":       "la contraseña de aplicación: es un secreto",
	"agenda.mail_accounts.oauth_client": "de la conexión con Outlook",
	"agenda.mail_accounts.drafts":       "de la conexión",
	"agenda.mail_accounts.uidvalidity":  "de la conexión",
	"agenda.mail_accounts.last_uid":     "de la conexión",
	"agenda.mail_accounts.error":        "de la conexión",
	"agenda.objects.name":               "de CalDAV",
	"agenda.objects.next_alarm_at":      "se calcula",
	"agenda.contacts.name":              "de CardDAV",

	"asistente.asks":                "botones de confirmar, que caducan",
	"asistente.chats":               "por dónde va la conversación",
	"asistente.events":              "lo mismo que la conversación, para la página abierta",
	"asistente.kv":                  "de la app",
	"asistente.locations":           "caduca en horas",
	"asistente.pseudonyms":          "de la app: con qué nombre ve el modelo cada dato",
	"asistente.summaries":           "un resumen de la conversación, para el modelo",
	"asistente.tool_results":        "lo que contestaron las apps; dura una semana",
	"asistente.turns":               "por dónde va cada respuesta",
	"asistente.usage":               "cuánto gasta el modelo, de todos",
	"asistente.memories.state":      "solo salen los guardados",
	"asistente.memories.expires_at": "de los que aún no lo están",
	"asistente.messages.chat_id":    "el número del chat de Telegram",
	"asistente.messages.turn_id":    "de la app",
	"asistente.messages.outside":    "de la app",

	"cartera.fx":      "cambios de moneda, públicos",
	"cartera.history": "precios de mercado: se vuelven a pedir",
	"cartera.quotes":  "precios de mercado: se vuelven a pedir",
	"casa.prices":     "el precio de la luz, público",

	"coche.municipios": "público",
	"coche.prices":     "el precio de los carburantes, público",

	"gastos.owners": "solo dice que ha usado la app",

	"hilo.jobs":   "lo que se está escribiendo: dura lo que tarda",
	"hilo.drafts": "lo que lleva escrito, lo mismo",

	"libros.comic_chapters":        "de la web del cómic",
	"libros.comic_series":          "de la web del cómic; el título sale en lo que se sigue",
	"libros.progress.device_id":    "al azar",
	"libros.books.meta_checked_at": "de la app",
	"noticias.feeds":               "de la app: cómo va cada fuente, de todos",
	"noticias.items":               "titulares públicos, de todos",
	"noticias.reads":               "huellas: no se sabe de qué noticia son",
	"series.posters":               "carteles públicos",
	"series.shows.version":         "de la app",
	"hola.saludos":                 "la de prueba, retirada",
}

// deTodas son las tablas de la plataforma, y los avisos, que son copias de lo que ya sale.
var deTodas = []string{"platform_meta", "schema_migrations", "changes", "sync_floor", "idempotency", "confirmations", "notices"}

// deDentro dice si una columna es de la app por dentro: de quién es, el número de versión o una
// huella para buscar.
func deDentro(name, kind string) bool {
	switch name {
	case "owner", "username", "uid", "api_id", "rev", "etag", "feed_key", "key":
		return true
	}
	return strings.HasSuffix(name, "_token") || kind == "bigint[]"
}

type columna struct{ tabla, name, kind string }

func columnas(t *testing.T, env *app.Env) (out []columna) {
	t.Helper()
	rows, err := env.DB.Query(t.Context(), `SELECT c.relname, a.attname, format_type(a.atttypid, -1) FROM pg_class c
		JOIN pg_attribute a ON a.attrelid = c.oid AND a.attnum > 0 AND NOT a.attisdropped
		WHERE c.relkind = 'r' AND c.relnamespace = current_schema()::regnamespace ORDER BY 1, a.attnum`)
	if err != nil {
		t.Fatal(err)
	}
	out, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (c columna, err error) { return c, r.Scan(&c.tabla, &c.name, &c.kind) })
	if err != nil || len(out) == 0 {
		t.Fatal(len(out), err)
	}
	return out
}

// Con dos personas que lo tienen todo, cada una se lleva todo lo suyo, nada de la otra y ni un
// secreto. Las filas se inventan mirando la base, así que vale para cualquier app, también para
// una nueva.
func TestExports(t *testing.T) {
	if os.Getenv("TEST_DATABASE_URL") == "" { // si se saltara cada app por su lado, noExport sobraría entero
		t.Skip("sin TEST_DATABASE_URL")
	}
	usadas := map[string]bool{}
	for name, spec := range apps {
		a := spec()
		t.Run(name, func(t *testing.T) {
			// Sin apptest, que registra una opción en el proceso (TestInitIsCheap).
			box, _ := seal.Load("")
			var steps map[int]db.Step
			if a.Steps != nil {
				steps = a.Steps(box)
			}
			env := &app.Env{DB: dbtest.MigratedSteps(t, a.Migrations, steps), Box: box}
			cols, exports := columnas(t, env), map[string]app.Export{}
			for _, x := range a.Exports {
				exports[x.Table] = x
			}
			fuera := func(what string) bool { usadas[what] = noExport[what] != ""; return usadas[what] }
			for _, c := range cols {
				x, sale := exports[c.tabla]
				switch what := name + "." + c.tabla; {
				case strings.Contains(" "+strings.Join(deTodas, " ")+" ", " "+c.tabla+" "):
				case !sale:
					if !fuera(what) {
						t.Errorf("%s no se exporta: ponla en Exports o di aquí, en noExport, por qué no", what)
					}
				case strings.Contains(" "+x.Sealed+" ", " "+c.name+" "), strings.Contains(" "+strings.NewReplacer(",", " ", "(", " ").Replace(x.Columns)+" ", " "+c.name+" "):
					if c.kind == "bytea" && !strings.Contains(" "+x.Sealed+" ", " "+c.name+" ") {
						t.Errorf("%s.%s está cifrada: va en Sealed", what, c.name)
					}
				case !deDentro(c.name, c.kind) && !fuera(what+"."+c.name):
					t.Errorf("%s.%s no se exporta: ponla en Columns o di aquí por qué no", what, c.name)
				}
			}
			if a.Exports == nil {
				return
			}
			siembra(t, a, env, cols, exports)
			for n, quien := range []string{"ana", "luis"} {
				var b bytes.Buffer
				filas, ilegibles, err := a.ExportTo(t.Context(), env.DB, env.Box, quien, time.Now(), &b)
				if err != nil || ilegibles != 0 {
					t.Fatal(quien, ilegibles, err)
				}
				var out struct {
					App      string
					Datos    map[string][]map[string]any
					Filas    int
					Completo bool
					Titulo   string
				}
				if err := json.Unmarshal(b.Bytes(), &out); err != nil {
					t.Fatalf("no es JSON: %v\n%s", err, b.String())
				}
				if out.App != name || out.Filas != filas || !out.Completo || out.Titulo != a.Title || len(out.Datos) != len(a.Exports) {
					t.Errorf("%+v, %d filas", out, filas)
				}
				for _, x := range a.Exports {
					if len(out.Datos[x.Name]) != 1 {
						t.Errorf("%s: %d filas de %s, quiero 1", quien, len(out.Datos[x.Name]), x.Name)
					}
					if x.Sealed != "" && !strings.Contains(b.String(), marca(quien, x.Table)) {
						t.Errorf("%s: falta lo cifrado de %s", quien, x.Table)
					}
				}
				otra := []string{"luis", "ana"}[n]
				for _, mal := range []string{"de " + otra, "SECRETO"} {
					if strings.Contains(b.String(), mal) {
						t.Errorf("lo de %s lleva %q:\n%s", quien, mal, b.String())
					}
				}
			}
			var b bytes.Buffer
			if filas, _, err := a.ExportTo(t.Context(), env.DB, env.Box, "nadie", time.Now(), &b); err != nil || filas != 0 && name != "asistente" {
				t.Errorf("a quien no tiene nada le salen %d filas (%v)", filas, err)
			}
		})
	}
	for what := range noExport {
		if !usadas[what] {
			t.Errorf("noExport sobra: %s", what)
		}
	}
}

func marca(quien, tabla string) string {
	if tabla == sinDueno {
		quien = "quien sea"
	}
	return "marca " + tabla + " de " + quien
}

// sinDueno es la única tabla con cosas de alguien que no dice de quién: las notas de Talia. A
// quién se le dan lo dice ExportsTo, y lo mira un test de su app.
const sinDueno = "notes"

// siembra pone una fila de cada persona en cada tabla. Las de ana llevan el número 1 en todos
// sus ids, y las de luis, el 2: así casan entre sí sin saber nada de la app.
func siembra(t *testing.T, a app.App, env *app.Env, cols []columna, exports map[string]app.Export) {
	t.Helper()
	ctx := context.Background()
	conn, err := env.DB.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	hace := func(sql string, args ...any) {
		t.Helper()
		if _, err := conn.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("%v\n%s", err, sql)
		}
	}
	// Ni disparadores, ni referencias, ni las comprobaciones de cada columna: son datos de mentira.
	hace(`SET session_replication_role = replica`)
	defer hace(`RESET session_replication_role`)
	hace(`DO $$ DECLARE c record; BEGIN
		FOR c IN SELECT conrelid::regclass AS t, conname FROM pg_constraint WHERE contype = 'c' AND connamespace = current_schema()::regnamespace
		LOOP EXECUTE format('ALTER TABLE %s DROP CONSTRAINT %I', c.t, c.conname); END LOOP; END $$`)
	porTabla := map[string][]columna{}
	for _, c := range cols {
		porTabla[c.tabla] = append(porTabla[c.tabla], c)
	}
	for tabla, cs := range porTabla {
		if tabla == "platform_meta" || tabla == "schema_migrations" {
			continue
		}
		for n, quien := range []string{"ana", "luis"} {
			if tabla == sinDueno && n > 0 {
				break
			}
			var names, marks []string
			var args []any
			for _, c := range cs {
				names = append(names, pgx.Identifier{c.name}.Sanitize())
				args = append(args, valor(a, env, exports[tabla], c, n+1, quien))
				marks = append(marks, fmt.Sprintf("$%d::%s", len(args), c.kind))
			}
			hace("INSERT INTO "+pgx.Identifier{tabla}.Sanitize()+" ("+strings.Join(names, ", ")+") VALUES ("+strings.Join(marks, ", ")+")", args...)
		}
	}
}

func valor(a app.App, env *app.Env, x app.Export, c columna, n int, quien string) any {
	switch {
	case c.name == "owner", c.name == "username" && x.Table != "mail_accounts":
		return quien
	case c.name == "state" && x.Table == "memories":
		return "guardado"
	case strings.Contains(" "+x.Sealed+" ", " "+c.name+" ") && c.kind == "bytea":
		what, ok := a.Keys.Contexts[c.tabla+"."+c.name]
		if !ok {
			what = a.Name + "/" + c.tabla
		}
		if x.Text {
			return env.Box.SealString(what, marca(quien, c.tabla)+"\n\"y comillas\"")
		}
		b, _ := env.Box.SealJSON(what, map[string]string{"texto": marca(quien, c.tabla)})
		return b
	}
	switch c.kind {
	case "bytea":
		return []byte("SECRETO")
	case "boolean":
		return true
	case "date":
		return time.Date(2026, 12, n, 0, 0, 0, 0, time.UTC)
	case "timestamp with time zone":
		return time.Date(2026, 12, n, 10, 0, 0, 0, time.UTC)
	case "uuid":
		return fmt.Sprintf("00000000-0000-0000-0000-%012d", n)
	case "jsonb":
		return `{"de": "de ` + quien + `"}`
	case "text":
		return "de " + quien
	case "text[]":
		return []string{"de " + quien}
	case "bigint[]":
		return []int64{int64(n)}
	}
	return n // números
}

// La pasarela no importa platform/app: que sigan de acuerdo.
func TestExportsGateway(t *testing.T) {
	if gateway.RutaExportar != app.ExportPath || gateway.ViaExportar != app.ExportVia || gateway.FilasExportar != app.ExportRows || gateway.IlegiblesExportar != app.ExportUnreadable {
		t.Error("la pasarela y las apps no hablan de lo mismo")
	}
}
