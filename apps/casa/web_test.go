package casa

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"homeserver/platform/app"
	"homeserver/platform/apptest"
	"homeserver/platform/fmtes"
)

// samplePrices son los precios de ejemplo de hoy (los reales del fixture) y
// de mañana (inventados).
func samplePrices(t *testing.T) (dayPrices, dayPrices) {
	days, err := parsePVPC(fixtureReply(t))
	if err != nil {
		t.Fatal(err)
	}
	today := dayPrices{Day: day0("2026-11-09"), Hours: days[day0("2026-11-09")], Fetched: testNow().Add(-3 * time.Hour)}
	tomorrow := dayPrices{Day: day0("2026-11-10")}
	for i, p := range tomorrowPrices {
		tomorrow.Hours = append(tomorrow.Hours, hourPrice{T: at("2026-11-10", i, 0), P: p})
	}
	return today, tomorrow
}

// sampleTasks son tareas genéricas en todos los estados.
func sampleTasks() []task {
	today := fmtes.Day(testNow())
	mk := func(id int64, name string, every int, unit string, last string, note string) task {
		t := task{ID: id, taskData: taskData{Name: name, Every: every, Unit: unit, Note: note}}
		if last != "" {
			t.Last = day0(last)
			t.Done = []time.Time{t.Last, t.Last.AddDate(-1, 0, 0)}
			t.Due = t.next(t.Last)
		} else {
			t.Due = today
		}
		return t
	}
	list := []task{
		mk(1, "Revisión de la caldera", 1, unitYears, "2025-10-20", "La hace un técnico autorizado; guarda el justificante."),
		mk(2, "Limpiar el filtro de la campana", 2, unitMonths, "2026-09-09", ""),
		mk(3, "Limpiar los filtros del aire acondicionado con un nombre largo para ver cómo se parte en el móvil", 3, unitMonths, "2026-08-14", ""),
		mk(4, "Purgar los radiadores", 1, unitYears, "", ""),
		mk(5, "Limpiar el filtro del lavavajillas", 1, unitMonths, "2026-11-01", ""),
	}
	list[0].Template = "caldera"
	sortTasks(list)
	return list
}

func sampleReadings() []reading {
	var out []reading
	v := 10200.0
	d := day0("2025-11-01")
	for i := 0; i < 13; i++ {
		out = append(out, reading{ID: int64(i + 1), Day: d, readingData: readingData{Meter: meterPower, Value: v}})
		v += 180 + float64(i%4)*45
		d = addMonths(d, 1)
	}
	out[3].Note = "lectura de la factura"
	return out
}

// samplePage es una página con datos de ejemplo.
type samplePage struct {
	file, tmpl string
	data       pageData
}

// get la pide como lo haría la pasarela.
func (p samplePage) get(w *web) string {
	r := httptest.NewRequest("GET", "/", nil)
	if p.data.Confirm {
		r.URL.RawQuery = "borrar=1"
	}
	r.Header.Set("X-Auth-User", "ana")
	r.Header.Set("X-Auth-Name", "Ana")
	r.Header.Set("X-Forwarded-Prefix", "/casa")
	rec := httptest.NewRecorder()
	w.render(rec, r, p.tmpl, p.data)
	return rec.Body.String()
}

// samplePages son todas las páginas y sus casos límite, sin base de datos, con lo que
// tiene que decir cada una y lo que no.
func samplePages(t *testing.T) (w *web, cases []samplePage, wants, nots map[string][]string) {
	t.Helper()
	c := apptest.NewClock(testNow())
	r := newREE(defaultREE)
	r.now = c.Now
	r.st = sourceStatus{OK: testNow().Add(-3 * time.Hour)}
	w, err := newWeb(&app.Env{Log: slog.New(slog.DiscardHandler), Mux: http.NewServeMux()}, &service{ree: r, log: slog.New(slog.DiscardHandler), now: c.Now})
	if err != nil {
		t.Fatal(err)
	}
	today, tomorrow := samplePrices(t)
	now := testNow()

	luzAt := func(at time.Time, today, tomorrow dayPrices, list []task) pageData {
		c := apptest.NewClock(at)
		return (&web{svc: &service{ree: r, now: c.Now}}).luzData(analyze(today, at), analyze(tomorrow, at), list)
	}
	luz := luzAt(now, today, tomorrow, sampleTasks())
	luzSolo := luzAt(now, today, dayPrices{}, sampleTasks()[4:])
	luzTarde := luzAt(at("2026-11-09", 18, 10), today, dayPrices{}, nil)
	luzNoche := luzAt(at("2026-11-09", 23, 10), today, tomorrow, nil)
	luzBuena := luzAt(at("2026-11-09", 14, 10), today, dayPrices{}, nil)
	r2 := newREE(defaultREE)
	r2.now = c.Now
	r2.st = sourceStatus{Err: "error 502", ErrAt: testNow().Add(-time.Minute), Until: testNow().Add(4 * time.Minute)}
	luzVacia := (&web{svc: &service{ree: r2, now: c.Now}}).luzData(nil, nil, nil)

	tasksData := func(list []task, f *taskForm, msg string) pageData {
		if f == nil {
			f = &taskForm{Every: "3", Unit: unitMonths}
		}
		d := pageData{Tab: "mantenimiento", Title: "Mantenimiento", TForm: *f, Units: unitOptions(f.Unit), Error: app.Bad(msg)}
		have := map[string]bool{}
		for _, tk := range list {
			row := taskRowOf(tk, fmtes.Day(now))
			d.Tasks = append(d.Tasks, row)
			switch row.State {
			case stLate:
				d.Late++
			case stToday:
				d.Due++
			}
			have[tk.Template] = true
		}
		for _, s := range suggestions[:4] {
			if !have[s.Key] {
				d.Suggest = append(d.Suggest, s)
			}
		}
		return d
	}
	tasks := sampleTasks()
	ficha := func(tk task, confirm bool, msg string) pageData {
		v := &taskView{taskRow: taskRowOf(tk, fmtes.Day(now))}
		for _, d := range tk.Done {
			v.Done = append(v.Done, longDate(d))
		}
		f := taskForm{Name: tk.Name, Every: "1", Unit: tk.Unit, Last: dayValue(tk.Last), Due: dayValue(tk.Due), Note: tk.Note}
		return pageData{Tab: "mantenimiento", Title: tk.Name, Task: v, TForm: f, Units: unitOptions(tk.Unit), Confirm: confirm, Error: app.Bad(msg)}
	}

	readings := func(meter string, list []reading, f *readingForm, msg string) pageData {
		if f == nil {
			f = &readingForm{Meter: meter, Day: fmtes.ISODay(fmtes.Day(now))}
		}
		d := pageData{Tab: "lecturas", Title: "Lecturas", RForm: *f, Error: app.Bad(msg)}
		for _, m := range meters {
			d.MeterTabs = append(d.MeterTabs, meterTab{Key: m.Key, Label: m.Label, On: m.Key == meter})
		}
		d.Meter = meterSummaryOf(meterOf(list, meter, settingsData{}.unit(meter), fmtes.Day(now)), fmtes.Day(now))
		return d
	}
	ficha1 := func(list []reading, i int, confirm bool) pageData {
		d := readingPageOf(list[i], meterOf(list, list[i].Meter, "kWh", fmtes.Day(now)), fmtes.Day(now))
		d.Confirm = confirm
		return d
	}
	sustituir := readings(meterPower, sampleReadings(), &readingForm{Meter: meterPower, Day: "2026-11-01", Value: "1"}, "")
	all := sampleReadings()
	sustituir.Doubt = doubtViewOf(doubtOf(reading{Day: day0("2026-11-01"), readingData: readingData{Meter: meterPower, Value: 1}}, all), "kWh", fmtes.Day(now))
	agua := []reading{
		{ID: 20, Day: day0("2026-09-01"), readingData: readingData{Meter: meterWater, Value: 512.3}},
		{ID: 21, Day: day0("2026-10-01"), readingData: readingData{Meter: meterWater, Value: 8.1, Note: "contador nuevo"}},
		{ID: 22, Day: day0("2026-11-01"), readingData: readingData{Meter: meterWater, Value: 14.6}},
	}

	cases = []samplePage{
		{"luz", "luz.html", luz},
		{"luz-sin-manana", "luz.html", luzSolo},
		{"luz-tarde", "luz.html", luzTarde},
		{"luz-noche", "luz.html", luzNoche},
		{"luz-buena", "luz.html", luzBuena},
		{"luz-vacia", "luz.html", luzVacia},
		{"mantenimiento", "mantenimiento.html", tasksData(tasks, nil, "")},
		{"mantenimiento-vacio", "mantenimiento.html", tasksData(nil, nil, "")},
		{"mantenimiento-error", "mantenimiento.html", tasksData(tasks, &taskForm{Name: "Algo", Every: "tres", Unit: unitWeeks}, "Cada cuánto va con un número entero: cada 3 meses.")},
		{"tarea", "tarea.html", ficha(tasks[0], false, "")},
		{"tarea-borrar", "tarea.html", ficha(tasks[1], true, "")},
		{"lecturas", "lecturas.html", readings(meterPower, sampleReadings(), nil, "")},
		{"lecturas-agua", "lecturas.html", readings(meterWater, agua, nil, "")},
		{"lecturas-vacio", "lecturas.html", readings(meterGas, nil, &readingForm{Meter: meterGas, Day: "2026-11-09", Value: "doce"}, "La lectura es un número: lo que marca el contador.")},
		{"lecturas-sustituir", "lecturas.html", sustituir},
		{"lectura", "lectura.html", ficha1(all, 3, false)},
		{"lectura-borrar", "lectura.html", ficha1(all, 3, true)},
		{"ajustes", "ajustes.html", pageData{Tab: "mantenimiento", Title: "Avisos", Settings: settingsFormOf(settingsData{}), Flash: "Guardado."}},
		{"ajustes-error", "ajustes.html", pageData{Tab: "mantenimiento", Title: "Avisos", Settings: settingsForm{Low: true, LowBelow: "0,3", HighAbove: "0,2", GasUnit: "kWh"}, Error: app.Bad("El umbral de «muy barata» tiene que ser menor que el de «muy cara».")}},
	}
	wants = map[string][]string{
		"luz": {"Mejor, de 13 a 16 h", "Ahora 0,203 €/kWh, media · entonces, 0,135", "<dd>0,087</dd><dd>a las 14 h</dd>", "Si te bastan 2 horas: de ",
			"Mañana, de 12 a 15 h", `class="franja"`, ">13–16</text>", `class="barata"`, `class="media ahora"`, "Todas las horas", "consultado hace 3 h",
			"Toca en casa", "Revisión de la caldera", "Atrasada 20 días", `name="desde" value="luz"`, "Mantenimiento (1)"},
		"luz-sin-manana": {"salen hacia las 20:30", "Nada por ahora. Lo siguiente, «Limpiar el filtro del lavavajillas»: toca el 1 dic."},
		"luz-tarde":      {"Mejor, de 21 a 24 h", "Ahora 0,", "cara · entonces", "Aún no hay nada apuntado"},
		"luz-noche":      {"Hoy ya no baja más", "mañana, de 12 a 15 h, 0,"},
		"luz-buena":      {"Ahora es buen momento", "Ahora 0,087 €/kWh, barata · hasta las 17 h"},
		"luz-vacia":      {"Aún no están los precios de hoy", "Red Eléctrica falla: error 502", "se vuelve a intentar en 5 min"},
		"mantenimiento": {"1 atrasada y 2 para hoy", "Revisión de la caldera", "Atrasada 20 días", "Toca hoy", "Toca en 5 días", "Toca el 1 dic", `action="/casa/tarea/4/hecho"`,
			`name="desde" value="lista"`, "Sugerencias", `name="clave" value="aire"`, `href="/casa/ajustes"`},
		"mantenimiento-vacio": {"Aún no hay tareas", `name="clave" value="caldera"`, "cada año", " open"},
		"mantenimiento-error": {"número entero", `value="tres" inputmode="numeric" pattern="[0-9]*" required aria-invalid="true"`, `<option value="semanas" selected>`, " open"},
		"tarea":               {"Revisión de la caldera", "Hecha hoy", `action="/casa/tarea/1/hecho"`, "Últimas veces", "guarda el justificante", `value="2025-10-20"`, "Borrar…"},
		"tarea-borrar":        {"¿Borrar «Limpiar el filtro de la campana»?", `name="confirmar" value="1"`},
		"lecturas":            {"Desde la anterior", "De media, el último año", `<rect class="uso"`, "lectura de la factura", "La primera", `aria-current="true">Luz`, `href="/casa/lectura/13"`, "La última, "},
		"lecturas-agua":       {"m³", "¿contador nuevo?", "contador nuevo", "0,21 m³"},
		"lecturas-vacio":      {"Con dos lecturas de Gas", "La lectura es un número", `value="doce"`, `name="contador" value="gas"`, `id="mal-valor"`},
		"lecturas-sustituir":  {"Ya hay una lectura del 1 nov: 13.", "Es menos que la anterior: ", " de ahora se pierden", " por 1</button>", `name="valor" value="1"`, `name="conforme" value="13=`},
		"lectura":             {"lectura de la factura", "al día)", `name="conforme" value="4=`, "¿Está mal o sobra?", `action="/casa/lecturas/nueva"`},
		"lectura-borrar":      {"¿Borrar la lectura de ", `action="/casa/lectura/4/borrar"`},
		"ajustes":             {`name="mantenimiento" value="1" checked`, `value="0,100"`, `value="0,250"`, `<option value="m³" selected>`},
		"ajustes-error":       {"tiene que ser menor", `name="barata" value="1" checked`, `<option value="kWh" selected>`, `id="mal-barata_hasta"`},
	}
	nots = map[string][]string{
		"luz":            {"Red Eléctrica falla"},
		"luz-sin-manana": {"Mañana, de"},
		"luz-noche":      {"salen hacia", ">23–24</text>"},
		"mantenimiento":  {`name="clave" value="caldera"`, "Telegram"},
		"ajustes":        {`name="barata" value="1" checked`, "Telegram"},
		"lecturas":       {"/borrar", `id="duda"`},
		"lecturas-vacio": {"La última, "},
		"lectura":        {`action="/casa/lectura/4/borrar"`},
	}
	return w, cases, wants, nots
}

func TestWebRender(t *testing.T) {
	w, cases, wants, nots := samplePages(t)
	for _, p := range cases {
		t.Run(p.file, func(t *testing.T) {
			out := p.get(w)
			for _, bad := range []string{"Error 500", "ZgotmplZ", "<no value>", "style=", "<script", "NaN", "Inf", "%!"} {
				if strings.Contains(out, bad) {
					t.Errorf("%s contiene %q", p.file, bad)
				}
			}
			if regexp.MustCompile(`\son[a-z]+=`).MatchString(out) {
				t.Errorf("%s tiene un manejador de eventos", p.file)
			}
			if !strings.Contains(out, `aria-current="page"`) {
				t.Errorf("%s: falta la pestaña activa", p.file)
			}
			for _, want := range wants[p.file] {
				if !strings.Contains(out, want) {
					t.Errorf("%s: falta %q", p.file, want)
				}
			}
			for _, not := range nots[p.file] {
				if strings.Contains(out, not) {
					t.Errorf("%s: sobra %q", p.file, not)
				}
			}
		})
	}
}

// TestSee enseña la app en un navegador (apptest.See), vacía, y en /ver/<caso>, las
// páginas de ejemplo.
func TestSee(t *testing.T) {
	e := newTestApp(t)
	w, cases, _, _ := samplePages(t)
	for _, p := range cases {
		e.env.Mux.HandleFunc("GET /ver/"+p.file, func(rw http.ResponseWriter, _ *http.Request) { io.WriteString(rw, p.get(w)) })
	}
	apptest.See(t, "/casa", "Ana", e.env.Mux)
}
