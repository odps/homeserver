package asistente

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func en(s string) time.Time {
	t, err := time.ParseInLocation("2006-01-02 15:04", s, madrid)
	if err != nil {
		panic(err)
	}
	return t
}

// Cada expresión, con el día que tiene que salir: «desde[..hasta][|otra]»; «-», ninguna.
func TestFechas(t *testing.T) {
	const mar = "2026-11-03 21:14" // martes
	for _, tc := range []struct{ ref, texto, want string }{
		{mar, "qué tengo hoy", "2026-11-03"}, {mar, "ayer comí arroz", "2026-11-02"}, {mar, "anteayer", "2026-11-01"},
		{mar, "apúntame dentista mañana a las 6", "2026-11-04"}, {mar, "mñn voy al gym", "2026-11-04"}, {mar, "pasado mañana", "2026-11-05"},
		{mar, "a las 9 de la mañana", "-"}, {mar, "por la mañana", "-"}, {mar, "mañana por la mañana", "2026-11-04"}, {mar, "esta mañana he corrido", "2026-11-03"}, {mar, "anoche cené pizza", "2026-11-02"},
		{mar, "el jueves tengo médico", "2026-11-05"}, {mar, "el próximo jueves", "2026-11-05"}, {mar, "el jueves que viene", "2026-11-05"}, {mar, "el martes", "2026-11-10"},
		{mar, "el jueves fui al cine", "2026-10-29"}, {mar, "cuánto gasté el sábado", "2026-10-31"}, {mar, "que pague el jueves", "2026-11-05"}, {mar, "el jueves pasado", "2026-10-29"},
		{mar, "compraré pan el jueves", "2026-11-05"}, {mar, "he quedado el jueves con Ana", "2026-11-05"},
		{mar, "el jueves de la semana que viene", "2026-11-12"}, {mar, "el lunes de esta semana", "2026-11-02"}, {mar, "el savado", "2026-11-07"},
		{mar, "los jueves voy a clase", "-"}, {mar, "cada lunes", "-"},
		{mar, "este finde", "2026-11-07..2026-11-08"}, {mar, "el finde que viene", "2026-11-07..2026-11-08"}, {mar, "el fin de semana pasado", "2026-10-31..2026-11-01"},
		{"2026-11-06 10:00", "el finde que viene", "2026-11-07..2026-11-08|2026-11-14"}, {"2026-11-07 10:00", "el finde que viene", "2026-11-14..2026-11-15"}, {"2026-11-08 10:00", "este finde", "2026-11-07..2026-11-08"},
		{mar, "dentro de tres semanas", "2026-11-24"}, {mar, "en 10 días", "2026-11-13"}, {mar, "dentro de un par de días", "2026-11-05"}, {mar, "dos días después", "2026-11-05"},
		{"2027-01-31 12:00", "dentro de un mes", "2027-02-28"}, {"2028-02-29 12:00", "dentro de un año", "2029-02-28"}, {mar, "dentro de quince días", "2026-11-17"},
		{mar, "hace dos jueves", "2026-10-22"}, {"2026-11-05 12:00", "hace dos jueves", "2026-10-22"}, {mar, "hace tres semanas", "2026-10-13"}, {mar, "hace 3 días", "2026-10-31"}, {mar, "hace frío", "-"},
		{mar, "el segundo martes después de Reyes", "2027-01-19"}, {mar, "el martes después de Reyes", "2027-01-12"}, {mar, "el viernes antes de Navidad", "2026-12-18"}, {mar, "dos días antes de Navidad", "2026-12-23"},
		{mar, "el primer lunes de enero", "2027-01-04"}, {mar, "el último viernes de mes", "2026-11-27"}, {mar, "el tercer miércoles de octubre del año que viene", "2027-10-20"},
		{mar, "a primeros de mes", "2026-11-01..2026-11-05"}, {"2026-11-20 10:00", "a primeros de mes", "2026-12-01..2026-12-05"}, {mar, "a finales de febrero", "2027-02-24..2027-02-28"}, {mar, "a mediados del mes que viene", "2026-12-13..2026-12-17"},
		{mar, "el 31", "2026-12-31"}, {mar, "el día 5", "2026-11-05"}, {mar, "el 5 de marzo", "2027-03-05"}, {mar, "el 29 de febrero", "2028-02-29"}, {mar, "el jueves 5", "2026-11-05"}, {mar, "del 3 al 7 de marzo", "2027-03-03..2027-03-07"},
		{mar, "el 3 de la lista", "-"}, {mar, "he corrido 5 km en 28 minutos", "-"}, {mar, "vi el 2x03", "-"}, {mar, "gasté el 20%", "-"}, {mar, "el 6/11", "2026-11-06"},
		{mar, "la semana que viene", "2026-11-09..2026-11-15"}, {mar, "esta semana", "2026-11-02..2026-11-08"}, {mar, "la semana pasada", "2026-10-26..2026-11-01"}, {mar, "el mes que viene", "2026-12-01..2026-12-31"}, {mar, "en marzo", "2027-03-01..2027-03-31"},
		{mar, "en Semana Santa", "2027-03-21..2027-03-28"}, {mar, "el Viernes Santo", "2027-03-26"}, {mar, "el black friday", "2026-11-27"}, {mar, "en nochevieja", "2026-12-31"}, {mar, "en año nuevo", "2027-01-01"},
		// Madrugada del miércoles 4.
		{"2026-11-04 00:30", "mañana tengo dentista", "2026-11-04|2026-11-05"}, {"2026-11-04 00:30", "pasado mañana", "2026-11-05|2026-11-06"}, {"2026-11-04 00:30", "mañana jueves", "2026-11-05"},
		{"2026-11-04 00:30", "hoy he hecho pierna", "2026-11-03|2026-11-04"}, {"2026-11-04 00:30", "qué tengo hoy", "2026-11-04"}, {"2026-11-05 00:30", "el jueves", "2026-11-05|2026-11-12"}, {"2026-11-05 12:00", "el jueves", "2026-11-12"},
		// Fin de año, y sin contar de 24 en 24 horas al cambiar la hora.
		{"2026-12-31 23:50", "mañana", "2027-01-01"}, {"2027-03-27 23:30", "mañana", "2027-03-28"}, {"2027-10-30 23:30", "dentro de dos días", "2027-11-01"},
	} {
		var got []string
		for _, f := range fechasEn(tc.texto, en(tc.ref)) {
			s := f.Desde.Format("2006-01-02")
			if !f.Hasta.Equal(f.Desde) {
				s += ".." + f.Hasta.Format("2006-01-02")
			}
			if !f.Otra.IsZero() {
				s += "|" + f.Otra.Format("2006-01-02")
			}
			if f.Desde.Hour() != 0 || !strings.Contains(tc.texto, f.Frase) {
				t.Errorf("%q: %+v", tc.texto, f)
			}
			got = append(got, s)
		}
		if g := strings.Join(got, " "); g != strings.TrimPrefix(tc.want, "-") {
			t.Errorf("%s %q: %q, quiero %q", tc.ref, tc.texto, g, tc.want)
		}
	}
}

func TestFechasConHora(t *testing.T) {
	for _, tc := range []struct{ ref, texto, want, nota string }{
		{"2026-11-03 21:14", "avísame en media hora", "2026-11-03 21:44 +0100", ""},
		{"2027-03-28 01:30", "dentro de 3 horas", "2027-03-28 05:30 +0200", ""}, // duran lo que duran
		{"2027-03-27 12:00", "mañana a las 02:30", "2027-03-28 03:30 +0200", "no existen"},
		{"2027-10-30 12:00", "mañana a las 02:30", "2027-10-31 02:30 +0200", "dos veces"},
	} {
		f := fechasEn(tc.texto, en(tc.ref))
		if len(f) != 1 || !f[0].ConHora || f[0].Desde.Format("2006-01-02 15:04 -0700") != tc.want || !strings.Contains(f[0].Nota, tc.nota) {
			t.Errorf("%q: %+v", tc.texto, f)
		}
	}
}

// Lo escrito hace rato cuenta desde cuando se escribió, y se dice.
func TestPresenteTiempo(t *testing.T) {
	now := presenteTiempo("mañana dentista", en("2026-11-03 21:14"), en("2026-11-03 21:15"))
	if !strings.HasPrefix(now, "Ahora es martes 3 de noviembre de 2026, 21:14") || !strings.Contains(now, "«mañana» = miércoles 2026-11-04.") || !strings.Contains(now, "hoy martes 2026-11-03, miércoles 2026-11-04") ||
		!strings.Contains(now, "martes 2026-10-27, ") || !strings.HasSuffix(now, "martes 2026-11-17.") || strings.Contains(now, "dos lecturas") {
		t.Error(now)
	}
	late := presenteTiempo("mañana dentista", en("2026-11-03 21:14"), en("2026-11-04 08:00"))
	if !strings.Contains(late, "Lo escribió el martes 3 de noviembre de 2026, 21:14; ahora son las 08:00 del miércoles 2026-11-04") || !strings.Contains(late, "«mañana» = miércoles 2026-11-04") {
		t.Error(late)
	}
	if night := presenteTiempo("mañana dentista", en("2026-11-04 00:30"), en("2026-11-04 00:30")); !strings.Contains(night, "miércoles 2026-11-04, o jueves 2026-11-05") || !strings.Contains(night, notaDosLecturas) {
		t.Error(night)
	}
}

func TestFechasTool(t *testing.T) {
	a := quietAgent()
	ctx := conTurno(context.Background(), &enTurno{turno: turno{entrada: entrada{Dicho: en("2026-11-03 21:14")}}})
	run := a.fechasTool().run
	out, err := run(ctx, json.RawMessage(`{"expresion":"el segundo martes después de Reyes"}`))
	if err != nil || !strings.Contains(out, `"desde":"2027-01-19"`) || !strings.Contains(out, `"dias_desde_entonces":77`) {
		t.Errorf("%s %v", out, err)
	}
	if out, err = run(ctx, json.RawMessage(`{"expresion":"dentro de tres semanas","desde":"2027-01-01"}`)); err != nil || !strings.Contains(out, `"desde":"2027-01-22"`) {
		t.Errorf("%s %v", out, err)
	}
	if out, err = run(ctx, json.RawMessage(`{"expresion":"cuando las ranas críen pelo"}`)); err == nil {
		t.Errorf("se inventa: %s", out)
	}
}
