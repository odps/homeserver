package fmtes

import (
	"math"
	"strings"
	"testing"
	"time"

	"homeserver/platform/hora"
)

func TestNumbers(t *testing.T) {
	for _, c := range [][2]string{
		{Num(1234567.891, 2), "1.234.567,89"}, {Num(-1234.5, 2), "−1.234,50"}, {Num(999, 0), "999"}, {Num(1000, 0), "1.000"}, {Num(0, 0), "0"},
		{Num(-0.001, 2), "0,00"}, {Num(-0.04, 1), "0,0"}, {Num(math.NaN(), 2), "—"}, {Num(math.Inf(-1), 2), "—"},
		{Trim(2.50, 2), "2,5"}, {Trim(8, 2), "8"}, {Trim(100, 0), "100"}, {Trim(0.0125, 8), "0,0125"}, {Trim(1200, 2), "1.200"},
		{Signed(3.14, 1), "+3,1"}, {Signed(-2, 1), "−2,0"}, {Signed(0, 1), "0,0"}, {Signed(0.04, 1), "0,0"}, {Signed(0.004, 2), "0,00"}, {Signed(0.006, 2), "+0,01"},
		{Signed(math.Inf(1), 1), "—"},
		{Euros(-1234.5), "−1.234,50 €"}, {EurosRound(12345.6), "12.346 €"}, {EurosRound(999.5), "999,50 €"}, {EurosRound(-1500), "−1.500 €"},
		{Pct(104.4), "104 %"}, {Pct(62.5), "63 %"}, {Pct(72.7), "73 %"}, {Pct(-0.4), "0 %"}, {Pct(math.NaN()), "— %"},
		{SignedPct(12.4), "+12 %"}, {SignedPct(-8), "−8 %"}, {SignedPct(0.4), "0 %"},
		{Input(1234.5, 2), "1234,5"}, {Input(0, 2), ""}, {Input(1200, 2), "1200"},
		{Plural(1, "día", "días"), "1 día"}, {Plural(0, "día", "días"), "0 días"}, {Plural(3, "día", "días"), "3 días"},
	} {
		if c[0] != c[1] {
			t.Errorf("sale %q, quiero %q", c[0], c[1])
		}
	}
}

func TestParse(t *testing.T) {
	// Lo que ya leían las apps.
	both := map[string]float64{"1.234,56": 1234.56, "1234.56": 1234.56, "0,00012": 0.00012, "70 000": 70000, "1.234.567": 1234567, "1,234.5": 1234.5,
		"12 €": 12, "-3,5": -3.5, "0.05": 0.05, "12,50": 12.5, "12.5": 12.5, "0,99": 0.99, "7 €": 7, "1,459": 1.459, "12345": 12345, "12 345,6": 12345.6,
		"0.125": 0.125, " 2.25 ": 2.25, "1.2345": 1.2345, "1.234,5": 1234.5,
		// Y otras maneras de escribir lo mismo.
		"€ 12": 12, "€12,5": 12.5, "1\u00a0200\u00a0€": 1200, "1\u202f200,5": 1200.5, "−3,5": -3.5, "- 3": -3, "+4": 4, "-12 €": -12, ",5": 0.5, ".5": 0.5, "5,": 5,
		"0": 0, "-0": 0, "007": 7, "1,234,567.8": 1234567.8, "000.125": 0.125, "12345.678": 12345.678}
	for in, want := range both {
		for name, parse := range map[string]func(string) (float64, error){"ParseNum": ParseNum, "ParseMoney": ParseMoney} {
			if v, err := parse(in); err != nil || v != want || math.Signbit(v) != (want < 0) {
				t.Errorf("%s(%q) = %v %v, quiero %v", name, in, v, err, want)
			}
		}
	}
	// Un punto y tres cifras: en un importe son miles.
	for in, want := range map[string][2]float64{"1.200": {1.2, 1200}, "70.000 €": {70, 70000}, "-1.500": {-1.5, -1500}, "12.345": {12.345, 12345}, "100.000": {100, 100000}} {
		n, err1 := ParseNum(in)
		m, err2 := ParseMoney(in)
		if n != want[0] || m != want[1] || err1 != nil || err2 != nil {
			t.Errorf("%q: %v y %v, quiero %v", in, n, m, want)
		}
	}
	// Lo que no se entiende, no se adivina.
	for _, in := range []string{"", " ", "€", "-", ".", ",", "abc", "12a", "1e5", "0x10", "inf", "NaN", "1_000", "--5", "5-", "+-5", "12€50", "12 50", "1 2", "1.23.45", "1.2.3",
		"1.2,3", "1,2,3", "1,234,567", "1.234.56", "1234.567,8", "0.123.456", "1 234.567,8", "1,234 5", "1.234,5,6", "1..5", "1.,5", "12 %", "$5", "€€5", "٣",
		"1.234.", "3 \n000,1.", strings.Repeat("9", 400)} {
		for name, parse := range map[string]func(string) (float64, error){"ParseNum": ParseNum, "ParseMoney": ParseMoney} {
			if v, err := parse(in); err != ErrNumber || v != 0 {
				t.Errorf("%s(%q) = %v %v", name, in, v, err)
			}
		}
	}
	if v, err := Optional("  ", ParseMoney); v != 0 || err != nil {
		t.Errorf("vacío: %v %v", v, err)
	}
	if v, err := Optional("1.200", ParseMoney); v != 1200 || err != nil {
		t.Errorf("opcional: %v %v", v, err)
	}
	if _, err := Optional("x", ParseNum); err != ErrNumber {
		t.Errorf("opcional y mal: %v", err)
	}
}

// Lo que escribe el paquete, lo lee.
func FuzzRoundTrip(f *testing.F) {
	for _, c := range []int64{0, 1, -1, 99, 100, -123456, 100000, 120000, 99999999} {
		f.Add(c)
	}
	f.Fuzz(func(t *testing.T, cents int64) {
		v := float64(cents%1e12) / 100
		for _, s := range []string{Euros(v), Num(v, 2), Trim(v, 2), Input(v, 2)} {
			if s == "" && v == 0 {
				continue
			}
			if got, err := ParseMoney(s); err != nil || math.Abs(got-v) > 0.001 {
				t.Errorf("%v se escribe %q y se lee %v %v", v, s, got, err)
			}
		}
	})
}

func day(s string) time.Time {
	d, err := ParseDay(s)
	if err != nil {
		panic(err)
	}
	return d
}

func TestDays(t *testing.T) {
	// A las 23:30 UTC ya es el día siguiente en Madrid, y en verano desde las 22:00.
	for in, want := range map[string]string{"2026-11-03T22:59:59Z": "2026-11-03", "2026-11-03T23:00:00Z": "2026-11-04", "2026-07-03T22:00:00Z": "2026-07-04", "2026-12-31T23:30:00Z": "2027-01-01"} {
		at, _ := time.Parse(time.RFC3339, in)
		if d := Day(at); ISODay(d) != want || d.Location() != time.UTC || d.Hour() != 0 {
			t.Errorf("Day(%s) = %v", in, d)
		}
	}
	for _, in := range []string{"", "3/11/2026", "2026-02-30", "2026-11-3", "2026-11-03T10:00"} {
		if _, err := ParseDay(in); err == nil {
			t.Errorf("acepta el día %q", in)
		}
	}
	// Con los dos cambios de hora de por medio.
	if n := DaysBetween(day("2026-03-01"), day("2026-11-01")); n != 245 {
		t.Errorf("DaysBetween = %d", n)
	}
	if n := DaysBetween(day("2026-11-03"), day("2026-11-01")); n != -2 {
		t.Errorf("DaysBetween hacia atrás = %d", n)
	}
	if n := DaysBetween(time.Date(2026, 3, 29, 0, 0, 0, 0, hora.Madrid), time.Date(2026, 3, 30, 0, 0, 0, 0, hora.Madrid)); n != 1 {
		t.Errorf("DaysBetween el día que cambia la hora = %d", n)
	}
	for _, c := range []struct {
		from      string
		n, anchor int
		want      string
	}{
		{"2026-01-31", 1, 0, "2026-02-28"}, {"2026-02-28", 1, 31, "2026-03-31"}, {"2028-01-31", 1, 31, "2028-02-29"}, {"2026-02-28", 1, 0, "2026-03-28"},
		{"2026-11-30", 3, 0, "2027-02-28"}, {"2026-03-31", -1, 0, "2026-02-28"}, {"2026-01-15", -13, 0, "2024-12-15"}, {"2024-02-29", 12, 0, "2025-02-28"}, {"2026-05-10", 0, 0, "2026-05-10"},
	} {
		if got := ISODay(AddMonths(day(c.from), c.n, c.anchor)); got != c.want {
			t.Errorf("%s + %d (%d) = %s, quiero %s", c.from, c.n, c.anchor, got, c.want)
		}
	}
	if got := AddMonths(time.Date(2026, 1, 31, 0, 0, 0, 0, hora.Madrid), 2, 0); got.Format(time.RFC3339) != "2026-03-31T00:00:00+02:00" {
		t.Errorf("en Madrid: %v", got)
	}
}

func TestDates(t *testing.T) {
	today := day("2026-11-09")
	now := time.Date(2026, 11, 9, 12, 0, 0, 0, hora.Madrid)
	for _, c := range [][2]string{
		{ShortDate(day("2026-11-03"), today), "3 nov"}, {ShortDate(day("2025-09-30"), today), "30 sep 2025"},
		{LongDate(today, today), "lunes 9 de noviembre"}, {LongDate(day("2027-01-02"), today), "sábado 2 de enero de 2027"},
		{Weekday(day("2026-11-11")), "miércoles"}, {WeekdayShort(day("2026-11-11")), "mié"}, {WeekdayShort(day("2026-11-14")), "sáb"}, {Month(today), "noviembre"},
		{InDays(0), "hoy"}, {InDays(1), "mañana"}, {InDays(-1), "ayer"}, {InDays(5), "en 5 días"}, {InDays(-2), "hace 2 días"},
		{Ago(time.Time{}, now), "nunca"}, {Ago(now, now), "ahora mismo"}, {Ago(now.Add(time.Hour), now), "ahora mismo"}, {Ago(now.Add(-4*time.Minute), now), "hace 4 min"},
		{Ago(now.Add(-23*time.Hour), now), "hace 23 h"}, {Ago(time.Date(2026, 11, 7, 20, 5, 0, 0, time.UTC), now), "el 7 nov a las 21:05"},
	} {
		if c[0] != c[1] {
			t.Errorf("sale %q, quiero %q", c[0], c[1])
		}
	}
}
