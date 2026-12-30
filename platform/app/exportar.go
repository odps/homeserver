package app

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"homeserver/platform/seal"
)

// «Exportar mis datos»: cada app dice en su Spec qué tablas son de la persona (Export) y
// aquí se escriben, abiertas, en un JSON. La pasarela los pide de uno en uno y los mete en un
// ZIP (internal/gateway/exportar.go). Nada pasa por el disco ni se tiene entero en memoria.

// Export es una tabla de la que cada persona se lleva sus filas. Qué sale se escribe columna a
// columna: una nueva no sale sola, y TestExports (cmd/hs) falla hasta que alguien decide.
type Export struct {
	Name    string // como sale en el JSON, en español
	Table   string
	Columns string // en SQL, de la tabla «t»; vacío, ninguna en claro
	// Sealed son las columnas cifradas, separadas por espacios. El contexto sale de Keys. La que
	// se llama sealed sale como «datos», y las demás, con su nombre.
	Sealed string
	Text   bool   // lo cifrado es un texto suelto, no JSON
	Where  string // cuáles son suyas; vacío, "t.owner = $1"
}

const (
	// ExportPath es la ruta de la app que lo da. Solo contesta a la pasarela.
	ExportPath = "/_exportar"
	// ExportVia es el Via con el que firma la pasarela esa petición, después de pedir el
	// segundo factor. Lo que llega de una persona por el proxy trae otro, así que nadie se
	// salta esa pregunta pidiendo la ruta a mano.
	ExportVia = "exportar"
	// ExportRows y ExportUnreadable van detrás del cuerpo: cuántas filas son y cuántas no se han
	// podido descifrar. Sin ellas, el JSON se ha cortado.
	ExportRows       = "Hs-Filas"
	ExportUnreadable = "Hs-Ilegibles"

	// exportTime es para leer toda una tabla al ritmo al que descarga la persona.
	exportTime = 30 * time.Minute
)

// ExportTo escribe el JSON de una persona. Con un error, lo escrito está a medias.
func (a App) ExportTo(ctx context.Context, db *pgxpool.Pool, box *seal.Box, user string, now time.Time, w io.Writer) (rows, unreadable int, err error) {
	// Una sola foto de la base: que un gasto no salga sin su categoría.
	tx, err := db.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return 0, 0, err
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	if _, err := tx.Exec(ctx, `SET LOCAL statement_timeout = `+strconv.FormatInt(exportTime.Milliseconds(), 10)); err != nil {
		return 0, 0, err
	}
	out := bufio.NewWriterSize(w, 32<<10)
	head, _ := json.Marshal(a.Title)
	fmt.Fprintf(out, `{"app":%q,"titulo":%s,"exportado":%q,"datos":{`, a.Name, head, now.UTC().Format(time.RFC3339))
	for i, t := range a.Exports {
		if i > 0 {
			out.WriteByte(',')
		}
		fmt.Fprintf(out, "\n%q:[", t.Name)
		n, bad, err := a.exportTable(ctx, tx, box, t, user, out)
		if err != nil {
			return rows, unreadable, fmt.Errorf("exportar %s: %w", t.Table, err)
		}
		rows, unreadable = rows+n, unreadable+bad
		out.WriteByte(']')
	}
	fmt.Fprintf(out, "},\n\"filas\":%d,\"ilegibles\":%d,\"completo\":true}\n", rows, unreadable)
	return rows, unreadable, out.Flush()
}

func (a App) exportTable(ctx context.Context, tx pgx.Tx, box *seal.Box, t Export, user string, out *bufio.Writer) (n, unreadable int, err error) {
	sealed := strings.Fields(t.Sealed)
	rows, err := tx.Query(ctx, a.exportSQL(t, sealed), user)
	if err != nil {
		return 0, 0, err
	}
	defer rows.Close()
	var plain string
	values := make([][]byte, len(sealed))
	into := []any{&plain}
	for i := range values {
		into = append(into, &values[i])
	}
	for rows.Next() {
		if err := rows.Scan(into...); err != nil {
			return n, unreadable, err
		}
		if n > 0 {
			out.WriteByte(',')
		}
		n++
		out.WriteByte('\n')
		out.WriteString(strings.TrimSuffix(plain, "}"))
		sep, bad := len(plain) > len("{}"), false
		for i, col := range sealed {
			if sep {
				out.WriteByte(',')
			}
			sep = true
			name := strings.TrimSuffix(col, "_sealed")
			if name == "sealed" {
				name = "datos"
			}
			fmt.Fprintf(out, "%q:", name)
			value, ok := a.exportOpen(box, t, col, values[i])
			bad = bad || !ok
			out.Write(value)
		}
		if bad { // una fila dañada no puede impedir llevarse las demás
			unreadable++
			out.WriteString(`,"ilegible":true`)
		}
		if err := out.WriteByte('}'); err != nil { // se ha ido quien descargaba
			return n, unreadable, err
		}
	}
	return n, unreadable, rows.Err()
}

// exportSQL no lleva nada de fuera: todo sale del Spec.
func (a App) exportSQL(t Export, sealed []string) string {
	sql := `SELECT '{}'`
	if t.Columns != "" {
		sql = `SELECT (SELECT row_to_json(r)::text FROM (SELECT ` + t.Columns + `) r)`
	}
	for _, col := range sealed {
		sql += ", t." + col
	}
	where := t.Where
	if where == "" {
		where = "t.owner = $1"
	}
	return sql + " FROM " + t.Table + " t WHERE " + where
}

func (a App) exportOpen(box *seal.Box, t Export, col string, value []byte) (out []byte, ok bool) {
	null := []byte("null")
	if value == nil {
		return null, true
	}
	if box == nil || a.Keys == nil {
		return null, false
	}
	what, declared := a.Keys.Contexts[t.Table+"."+col]
	if !declared {
		what = a.Name + "/" + t.Table
	}
	plain, err := box.Open(what, value)
	if err != nil {
		return null, false
	}
	if t.Text {
		plain, _ = json.Marshal(string(plain))
	}
	if !json.Valid(plain) { // tal cual, estropearía el JSON entero
		return null, false
	}
	return plain, true
}

// export atiende ExportPath.
func (e *Env) export(a App) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		who := User(r)
		if !who.IsUser() || who.Via != ExportVia || r.Header.Get("X-Forwarded-Prefix") != "" {
			http.NotFound(w, r)
			return
		}
		if e.ExportsTo != nil && !e.ExportsTo(who.User) {
			http.Error(w, "no hay nada de esa cuenta", http.StatusForbidden)
			return
		}
		h := w.Header()
		h.Set("Trailer", ExportRows+", "+ExportUnreadable)
		h.Set("Content-Type", "application/json")
		h.Set("Cache-Control", "no-store")
		rows, unreadable, err := a.ExportTo(r.Context(), e.DB, e.Box, who.User, time.Now(), w)
		if err != nil {
			if r.Context().Err() == nil {
				e.Log.Error("exportar los datos de una persona", "err", Cause(err))
			}
			panic(http.ErrAbortHandler) // cortada: que a medias no parezca entera
		}
		if unreadable > 0 {
			e.Log.Error("al exportar hay filas que no se pueden descifrar", "filas", unreadable)
		}
		h.Set(ExportRows, strconv.Itoa(rows))
		h.Set(ExportUnreadable, strconv.Itoa(unreadable))
	}
}
