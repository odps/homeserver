package entreno

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"homeserver/platform/app"
	"homeserver/platform/httpx"
	"homeserver/platform/ui"
)

// Rutinas en la web: la lista, el formulario (sin JavaScript: siempre lleva
// 3 filas vacías y «Guardar y añadir filas» guarda y vuelve) y las
// sugerencias sacadas del historial.

const (
	maxRoutineRows = 30 // filas que se leen de un formulario
	emptyRows      = 3
	maxItemNote    = 200
)

// routineView es una rutina para enseñar.
type routineView struct {
	ID    int64
	Index int // en las sugerencias
	Name  string
	Days  string // «lunes y jueves · 18:00»
	Items []routineLine
	// En la agenda: tiene días fijos y no se ha quitado de ella.
	Agenda bool
}

type routineLine struct {
	Key, Name, Text, Note string
}

// routineForm es el formulario de una rutina.
type routineForm struct {
	ID      int64
	Name    string
	Days    []dayBox
	Hour    string // HH:MM o vacío
	Minutes string
	Agenda  bool // ponerla en la agenda (si tiene días)
	Rows    []itemRow
	Field   string // el campo que está mal
}

type dayBox struct {
	Value   int
	Label   string
	Checked bool
}

// itemRow es una fila del formulario, tal como se escribió.
type itemRow struct {
	I                                    int
	Key, Name, Sets, Min, Max, RIR, Rest string
	Note                                 string
}

// weekLabels va de lunes a domingo, con su valor (0 domingo … 6 sábado).
var weekLabels = []dayBox{{1, "lunes", false}, {2, "martes", false}, {3, "miércoles", false}, {4, "jueves", false},
	{5, "viernes", false}, {6, "sábado", false}, {0, "domingo", false}}

// weekdays va por el número del día con que se guardan las rutinas.
var weekdays = [...]string{"domingo", "lunes", "martes", "miércoles", "jueves", "viernes", "sábado"}

// daysText es «lunes, miércoles y viernes» (de lunes a domingo).
func daysText(days []int) string {
	ds := append([]int{}, days...)
	sort.Slice(ds, func(i, j int) bool { return weekOrder(ds[i]) < weekOrder(ds[j]) })
	var names []string
	for _, d := range ds {
		if d >= 0 && d <= 6 {
			names = append(names, weekdays[d])
		}
	}
	switch len(names) {
	case 0:
		return ""
	case 1:
		return names[0]
	}
	return strings.Join(names[:len(names)-1], ", ") + " y " + names[len(names)-1]
}

// restText es «45 s», «2 min» o «1 min 30 s».
func restText(sec int) string {
	switch {
	case sec < 60:
		return fmt.Sprintf("%d s", sec)
	case sec%60 == 0:
		return fmt.Sprintf("%d min", sec/60)
	}
	return fmt.Sprintf("%d min %d s", sec/60, sec%60)
}

// kindOfKey es el tipo de un ejercicio: reps, time o distance (los propios,
// por repeticiones, como en el plan).
func kindOfKey(key string) string {
	if e, ok := lookup(key); ok && e.Kind != "" {
		return e.Kind
	}
	return "reps"
}

func unitSuffix(kind string) string {
	switch kind {
	case "time":
		return " s"
	case "distance":
		return " m"
	}
	return ""
}

// itemText es «3 × 8–10 · RIR 2 · descanso 1 min 30 s».
func itemText(it routineItem) string {
	rng := strconv.Itoa(it.Min)
	if it.Max > it.Min {
		rng += "–" + strconv.Itoa(it.Max)
	}
	return fmt.Sprintf("%d × %s%s · RIR %d · descanso %s", it.Sets, rng, unitSuffix(kindOfKey(it.Key)), it.RIR, restText(it.RestSec))
}

func viewRoutine(r routine, custom map[string]string) routineView {
	v := routineView{ID: r.ID, Name: r.Name, Days: daysText(r.Days), Agenda: len(r.Days) > 0 && !r.NoAgenda}
	if len(r.Days) > 0 && r.Hour != "" {
		v.Days += " · " + r.Hour
	}
	for _, it := range r.Items {
		v.Items = append(v.Items, routineLine{Key: it.Key, Name: exerciseName(it.Key, "", custom), Text: itemText(it), Note: it.Note})
	}
	return v
}

// ---- Lista ----

func (w *web) routinesPage(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	ctx := r.Context()
	list, err := w.svc.store.routines(ctx, who.User)
	if err != nil {
		w.fail(rw, r, "rutinas", err)
		return
	}
	custom, _ := w.svc.store.customNames(ctx, who.User)
	d := pageData{Page: ui.Page{Tab: "rutinas"}}
	for _, x := range list {
		d.Routines = append(d.Routines, viewRoutine(x, custom))
	}
	w.render(rw, r, "rutinas.html", d)
}

// ---- Detectar desde el historial ----

func (w *web) detectPage(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	d := pageData{Page: ui.Page{Tab: "rutinas"}}
	if err := w.fillSuggestions(r, who, &d); err != nil {
		w.fail(rw, r, "detectar", err)
		return
	}
	w.render(rw, r, "detectar.html", d)
}

func (w *web) fillSuggestions(r *http.Request, who app.Identity, d *pageData) error {
	list, err := w.svc.detectRoutines(r.Context(), who.User, w.now())
	if err != nil {
		return err
	}
	custom, _ := w.svc.store.customNames(r.Context(), who.User)
	d.Suggest = nil
	for i, x := range list {
		v := viewRoutine(x, custom)
		v.Index = i
		d.Suggest = append(d.Suggest, v)
	}
	return nil
}

// detectSave vuelve a calcular las sugerencias (con los mismos datos salen
// igual) y guarda la n o todas.
func (w *web) detectSave(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	ctx := r.Context()
	if !httpx.Form(rw, r, 4<<10) {
		return
	}
	list, err := w.svc.detectRoutines(ctx, who.User, w.now())
	if err != nil {
		w.fail(rw, r, "detectar", err)
		return
	}
	pick := list
	all := r.PostForm.Get("todas") == "1"
	if !all {
		n, err := strconv.Atoi(r.PostForm.Get("n"))
		if err != nil || n < 0 || n >= len(list) {
			d := pageData{Page: ui.Page{Tab: "rutinas", Error: app.Bad("Esa sugerencia ya no está: mira las de ahora.")}}
			if err := w.fillSuggestions(r, who, &d); err != nil {
				w.fail(rw, r, "detectar", err)
				return
			}
			w.render(rw, r, "detectar.html", d)
			return
		}
		pick = list[n : n+1]
	}
	var id int64
	for _, x := range pick {
		if id, err = w.svc.store.saveRoutine(ctx, who.User, x); err != nil {
			if msg := routineErr(err); msg != "" {
				d := pageData{Page: ui.Page{Tab: "rutinas", Error: app.Bad("No se ha podido guardar: " + msg)}}
				if err := w.fillSuggestions(r, who, &d); err != nil {
					w.fail(rw, r, "detectar", err)
					return
				}
				w.render(rw, r, "detectar.html", d)
				return
			}
			w.fail(rw, r, "detectar", err)
			return
		}
	}
	w.svc.syncAgendaQuiet(ctx, who.User)
	if all || id == 0 {
		httpx.Back(rw, r, "/rutinas", "detectadas")
		return
	}
	httpx.Back(rw, r, fmt.Sprintf("/rutina/%d", id), "guardada")
}

// routineErr es el mensaje para la persona si el error es de validación
// («» si es interno).
func routineErr(err error) string {
	msg, _ := userMsg(err)
	return msg
}

// ---- Formulario ----

func (w *web) routineNew(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	w.renderRoutineForm(rw, r, who, pageData{Page: ui.Page{Tab: "rutinas"}}, formOf(routine{}))
}

func (w *web) routineEdit(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	id := pathID(r)
	if id <= 0 {
		w.NotFound(rw, r)
		return
	}
	x, err := w.svc.store.routine(r.Context(), who.User, id)
	if errors.Is(err, errNotFound) {
		w.NotFound(rw, r)
		return
	}
	if err != nil {
		w.fail(rw, r, "rutina", err)
		return
	}
	f := formOf(x)
	w.renderRoutineForm(rw, r, who, pageData{Page: ui.Page{Tab: "rutinas"}}, f)
}

// formOf prepara el formulario de una rutina, con las filas vacías al final.
func formOf(x routine) routineForm {
	f := routineForm{ID: x.ID, Name: x.Name, Hour: x.Hour, Agenda: !x.NoAgenda}
	if x.Minutes > 0 {
		f.Minutes = strconv.Itoa(x.Minutes)
	}
	for _, b := range weekLabels {
		b.Checked = containsInt(x.Days, b.Value)
		f.Days = append(f.Days, b)
	}
	for _, it := range x.Items {
		f.Rows = append(f.Rows, itemRow{Key: it.Key, Sets: strconv.Itoa(it.Sets), Min: strconv.Itoa(it.Min), Max: strconv.Itoa(it.Max),
			RIR: strconv.Itoa(it.RIR), Rest: strconv.Itoa(it.RestSec), Note: it.Note})
	}
	return f
}

func (w *web) renderRoutineForm(rw http.ResponseWriter, r *http.Request, who app.Identity, d pageData, f routineForm) {
	custom, err := w.svc.store.customNames(r.Context(), who.User)
	if err != nil {
		w.fail(rw, r, "rutina", err)
		return
	}
	f.fill(custom)
	d.Form, d.Groups = &f, append(customGroup(custom), catalogGroups()...)
	w.render(rw, r, "rutina.html", d)
}

// fill numera las filas, les pone el nombre y añade las vacías.
func (f *routineForm) fill(custom map[string]string) {
	f.Rows = append(slices.Clone(f.Rows), make([]itemRow, emptyRows)...)
	for i := range f.Rows {
		row := &f.Rows[i]
		if row.I = i; row.Name == "" && row.Key != "" {
			row.Name = exerciseName(row.Key, "", custom)
		}
	}
}

// routineSave guarda el formulario (id 0 = nueva).
func (w *web) routineSave(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	ctx := r.Context()
	var id int64
	if r.PathValue("id") != "0" {
		if id = pathID(r); id <= 0 {
			w.NotFound(rw, r)
			return
		}
		if _, err := w.svc.store.routine(ctx, who.User, id); errors.Is(err, errNotFound) {
			w.NotFound(rw, r)
			return
		} else if err != nil {
			w.fail(rw, r, "rutina", err)
			return
		}
	}
	if !httpx.Form(rw, r, 64<<10) {
		return
	}
	custom, err := w.svc.store.customNames(ctx, who.User)
	if err != nil {
		w.fail(rw, r, "rutina", err)
		return
	}
	names, err := w.svc.store.matcherFor(ctx, who.User)
	if err != nil {
		w.fail(rw, r, "rutina", err)
		return
	}
	x, f, msg := readRoutineForm(r, id, custom, names)
	d := pageData{Page: ui.Page{Tab: "rutinas"}}
	if msg == "" {
		id, err = w.svc.store.saveRoutine(ctx, who.User, x)
		switch {
		case errors.Is(err, errNotFound):
			w.NotFound(rw, r)
			return
		case err != nil:
			if msg = routineErr(err); msg == "" {
				w.fail(rw, r, "rutina", err)
				return
			}
		default:
			w.svc.syncAgendaQuiet(ctx, who.User)
			if r.PostForm.Get("accion") == "filas" {
				httpx.Back(rw, r, fmt.Sprintf("/rutina/%d", id), "guardada")
				return
			}
			httpx.Back(rw, r, "/rutinas", "guardada")
			return
		}
	}
	d.Error, d.Field = app.Bad(msg), f.Field
	w.renderRoutineForm(rw, r, who, d, f)
}

// keyOfName es el ejercicio que se llama así («» si ninguno): los de la persona, sus nombres
// y los del catálogo, y los del catálogo ampliado.
func keyOfName(name string, custom map[string]string, names *matcher) string {
	for k, n := range custom {
		if fold(n) == fold(name) {
			return k
		}
	}
	if k, ok := names.exact(name); ok {
		return k
	}
	for _, e := range allExercises() {
		if fold(e.Name) == fold(name) {
			return e.Key
		}
	}
	return ""
}

// readRoutineForm lee y valida el formulario. Devuelve la rutina, el
// formulario tal como vino (para volver a enseñarlo) y el error para la
// persona («» si está bien).
func readRoutineForm(r *http.Request, id int64, custom map[string]string, names *matcher) (routine, routineForm, string) {
	pf := r.PostForm
	x := routine{ID: id, Name: strings.TrimSpace(pf.Get("nombre")), Hour: strings.TrimSpace(pf.Get("hora")), NoAgenda: pf.Get("agenda") != "1"}
	f := routineForm{ID: id, Name: x.Name, Hour: x.Hour, Minutes: strings.TrimSpace(pf.Get("minutos")), Agenda: !x.NoAgenda}
	msg := ""
	// bad se queda con el primer fallo y su campo.
	bad := func(field, m string) {
		if msg == "" {
			msg, f.Field = m, field
		}
	}
	if f.Minutes != "" {
		m, err := strconv.Atoi(f.Minutes)
		if err != nil || m < 15 || m > 300 {
			bad("minutos", "La duración va en minutos, de 15 a 300.")
		}
		x.Minutes = m
	}
	if x.Hour != "" {
		if _, err := time.Parse("15:04", x.Hour); err != nil {
			bad("hora", "La hora va en formato HH:MM, por ejemplo 18:30.")
		}
	}
	for _, v := range pf["dia"] {
		if d, err := strconv.Atoi(v); err == nil && d >= 0 && d <= 6 && !containsInt(x.Days, d) {
			x.Days = append(x.Days, d)
		}
	}
	for _, b := range weekLabels {
		b.Checked = containsInt(x.Days, b.Value)
		f.Days = append(f.Days, b)
	}
	n, _ := strconv.Atoi(pf.Get("filas"))
	n = clamp(n, 0, maxRoutineRows)
	for i := range n {
		get := func(p string) string { return strings.TrimSpace(pf.Get(fmt.Sprintf("%s_%d", p, i))) }
		row := itemRow{Key: get("k"), Sets: get("s"), Min: get("mn"), Max: get("mx"), RIR: get("r"), Rest: get("d"), Note: get("n")}
		// Se escribe el nombre; la clave solo dice cuál era, por si dos se llaman igual.
		if pf.Has(fmt.Sprintf("e_%d", i)) {
			if row.Name = get("e"); row.Name == "" || row.Name != exerciseName(row.Key, "", custom) {
				row.Key = keyOfName(row.Name, custom, names)
			}
		}
		if (row.Key == "" && row.Name == "") || get("quitar") == "1" {
			continue
		}
		f.Rows = append(f.Rows, row)
		at := func(p string) string { return fmt.Sprintf("%s_%d", p, len(f.Rows)-1) } // su sitio al volver a salir
		if row.Key == "" {
			bad(at("e"), fmt.Sprintf("No conozco «%s»: elige uno de la lista.", row.Name))
			continue
		}
		if _, ok := lookup(row.Key); !ok && custom[row.Key] == "" {
			bad(at("e"), "Ese ejercicio no existe: elige uno de la lista.")
			continue
		}
		it := routineItem{Key: row.Key, Note: row.Note}
		wrong := ""
		num := func(p, s string, def int) int {
			if s == "" {
				return def
			}
			v, err := strconv.Atoi(s)
			if err != nil || v < 0 {
				wrong = p
			}
			return v
		}
		it.Sets = num("s", row.Sets, 3)
		it.Min = num("mn", row.Min, 8)
		it.Max = num("mx", row.Max, max(it.Min, 1)+2)
		it.RIR = num("r", row.RIR, 2)
		it.RestSec = num("d", row.Rest, 90)
		if wrong != "" {
			bad(at(wrong), fmt.Sprintf("Revisa los números de «%s»: series, rango, RIR y descanso van en números enteros.", exerciseName(row.Key, "", custom)))
		}
		if utf8.RuneCountInString(it.Note) > maxItemNote {
			bad(at("n"), "Las notas de los ejercicios van cortas (200 letras como mucho).")
		}
		if it.Max < it.Min {
			it.Min, it.Max = it.Max, it.Min
		}
		x.Items = append(x.Items, it)
	}
	switch {
	case msg != "":
	case x.Name == "":
		bad("nombre", "Ponle un nombre a la rutina.")
	case utf8.RuneCountInString(x.Name) > 60:
		bad("nombre", "El nombre es demasiado largo (60 letras como mucho).")
	case len(x.Items) == 0:
		bad("e_0", "Añade al menos un ejercicio.")
	case len(x.Items) > 20:
		bad("", "Como mucho 20 ejercicios por rutina.")
	}
	return x, f, msg
}

func (w *web) routineDelete(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	id := pathID(r)
	if id <= 0 {
		w.NotFound(rw, r)
		return
	}
	err := w.svc.store.deleteRoutine(r.Context(), who.User, id)
	if errors.Is(err, errNotFound) {
		w.NotFound(rw, r)
		return
	}
	if err != nil {
		w.fail(rw, r, "borrar rutina", err)
		return
	}
	w.svc.syncAgendaQuiet(r.Context(), who.User)
	httpx.Back(rw, r, "/rutinas", "rutina-borrada")
}
