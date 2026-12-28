package noticias

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"homeserver/platform/seal"
)

// Lo leído: lo que cada persona marca o abre desde un digest suyo. Lo de antes de hoy no
// vuelve a salir (buildDigest).

// keepDays son los días que se guardan los digests y lo leído.
const keepDays = 60

// readToken es la huella de un enlace leído.
func readToken(box *seal.Box, link string) int64 { return box.Token("leida", link) }

func (s store) readTokens(links []string) []int64 {
	out := make([]int64, len(links))
	for i, l := range links {
		out[i] = readToken(s.box, l)
	}
	return out
}

// startOfDay es la medianoche de Madrid con la que empieza el día de now.
func startOfDay(now time.Time) time.Time {
	y, m, d := now.In(madrid).Date()
	return time.Date(y, m, d, 0, 0, 0, 0, madrid)
}

// setRead marca como leídos los enlaces de una noticia o los desmarca. Vale la primera vez
// que se leyó: abrirla otra vez desde el archivo no la hace de hoy.
func (s store) setRead(ctx context.Context, user string, links []string, read bool, now time.Time) error {
	q, args := `DELETE FROM reads WHERE username = $1 AND link_token = ANY($2)`, []any{user, s.readTokens(links)}
	if read {
		q, args = `INSERT INTO reads (username, link_token, read_at) SELECT $1, t, $3 FROM unnest($2::bigint[]) t ON CONFLICT DO NOTHING`, append(args, now)
	}
	_, err := s.db.Exec(ctx, q, args...)
	return err
}

// readBefore son las huellas de lo que una persona leyó antes de ese momento.
func (s store) readBefore(ctx context.Context, user string, t time.Time) (map[int64]bool, error) {
	rows, _ := s.db.Query(ctx, `SELECT link_token FROM reads WHERE username = $1 AND read_at < $2`, user, t)
	return tokenSet(rows)
}

// readLinks dice qué noticias de un digest, por su enlace, ha leído una persona: en
// cualquiera de los medios que la cuentan, que el principal cambia al rehacer el digest.
func (s store) readLinks(ctx context.Context, user string, d digest) (map[string]bool, error) {
	read, err := s.readAll(ctx, user)
	return s.readIn(d, read), err
}

// readAll son las huellas de todo lo leído por una persona: lo de keepDays, como mucho.
func (s store) readAll(ctx context.Context, user string) (map[int64]bool, error) {
	rows, _ := s.db.Query(ctx, `SELECT link_token FROM reads WHERE username = $1`, user)
	return tokenSet(rows)
}

// readIn son las noticias de un digest, por su enlace, que están entre lo leído.
func (s store) readIn(d digest, read map[int64]bool) map[string]bool {
	out := map[string]bool{}
	if len(read) == 0 {
		return out
	}
	for _, l := range d.links() {
		if slices.ContainsFunc(s.readTokens(d.group(l)), func(t int64) bool { return read[t] }) {
			out[l] = true
		}
	}
	return out
}

func tokenSet(rows pgx.Rows) (map[int64]bool, error) {
	out := map[int64]bool{}
	var t int64
	_, err := pgx.ForEachRow(rows, []any{&t}, func() error { out[t] = true; return nil })
	return out, err
}

// links son los enlaces de un digest: ninguno sale dos veces (buildDigest).
func (d digest) links() []string {
	out := []string{}
	for _, sec := range d.Sections {
		for _, it := range sec.Items {
			out = append(out, it.Link)
		}
	}
	return out
}

// group son todos los enlaces de la noticia que sale con ese, él incluido.
func (d digest) group(link string) []string {
	if g := d.groups[link]; len(g) > 0 {
		return g
	}
	return []string{link}
}

// digestLink busca un enlace en el digest guardado de una persona, también entre los de los
// otros medios: solo se marca o se guarda lo que se le ha enseñado. sec y n dicen dónde está, para volver a él.
func (s store) digestLink(ctx context.Context, user, day, link string) (d digest, sec, n int, err error) {
	if _, err := time.Parse(time.DateOnly, day); err != nil {
		return d, 0, 0, errNotFound
	}
	if d, err = s.digest(ctx, user, day); err != nil {
		return d, 0, 0, err
	}
	sec, n, err = d.find(link)
	return d, sec, n, err
}

// find es dónde está la noticia que cuenta ese enlace, o errNotFound.
func (d digest) find(link string) (sec, n int, err error) {
	for i, x := range d.Sections {
		for j, it := range x.Items {
			if slices.Contains(d.group(it.Link), link) {
				return i, j, nil
			}
		}
	}
	return 0, 0, errNotFound
}

// known dice si una persona ha entrado alguna vez en Noticias.
func (s store) known(ctx context.Context, user string) (ok bool, err error) {
	err = s.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM prefs WHERE username = $1)`, user).Scan(&ok)
	return ok, err
}

// ownDigest es el digest de hoy tal como está guardado o, si aún no lo está, uno
// compuesto en el momento: sin resumen de IA y sin guardarlo.
func (s store) ownDigest(ctx context.Context, user string, now time.Time) (digest, error) {
	d, err := s.digest(ctx, user, now.In(madrid).Format(time.DateOnly))
	if err != nil && !errors.Is(err, errNotFound) || len(d.Sections) > 0 {
		return d, err
	}
	return s.buildDigest(ctx, user, now)
}
