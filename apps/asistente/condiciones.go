package asistente

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"homeserver/platform/fmtes"
	"homeserver/platform/seal"
)

// Los encargos con condiciones: «si el viernes no llueve y tengo la tarde libre, apúntame…». El
// modelo consulta bien y luego apunta igual, sin fijarse en que las seis caen en medio de otra
// cosa. Aquí se le hace decir cada condición con su dato antes de dejarle escribir, y las horas
// las compara el programa.

const toolCondiciones = "condiciones"

type estadoCondicion int

const (
	condSinMirar estadoCondicion = iota
	condCumplen
	condFalla
)

// condiciones es lo que se sabe de ellas en un turno.
type condiciones struct {
	hay     bool
	estado  estadoCondicion
	fallan  []string
	avisado bool            // ya se le ha frenado una vez por la que falla
	dias    map[string]dia  // los que ha mirado en agenda_huecos
	choques map[string]bool // las llamadas ya frenadas por la hora
}

type dia struct {
	franja tramo
	minimo time.Duration
	libres []tramo
}

// tramo son dos horas «HH:MM», que se comparan como texto.
type tramo struct{ desde, hasta string }

// preguntaSi son las palabras tras las que un «si» no pone una condición: «mira si tengo leche».
var preguntaSi = conjunto(`mira mirar dime ver sabes saber comprueba comprobar preguntar pregunta se`)

// cortesias llevan un «si» que no pone ninguna condición.
var cortesias = []string{"si no te importa", "si te parece bien", "si te parece", "si puede ser", "si puedes", "si quieres", "si no es molestia", "por si acaso", "que si no"}

// pideCondicion dice si lo que pide depende de algo que hay que mirar.
func pideCondicion(text string) bool {
	ws := seal.Words(text)
	flat := " " + strings.Join(ws, " ") + " "
	for _, p := range cortesias {
		flat = strings.ReplaceAll(flat, " "+p+" ", " ")
	}
	ws = strings.Fields(flat)
	if slices.ContainsFunc([]string{"si no", "solo si", "a menos que", "en caso de", "salvo que", "siempre que", "excepto si", "que no llueva", "este libre", "tenga libre",
		"la primera que", "el primero que", "el primer hueco", "el primer dia"}, func(p string) bool { return strings.Contains(flat, " "+p+" ") }) {
		return true
	}
	if !condicion(text, ws) {
		return false
	}
	for i, w := range ws {
		// «Apunta que si no llamo me cobran», «preguntar a Ana si viene»: es lo que hay que apuntar.
		if w == "si" && i+1 < len(ws) && (i == 0 || !preguntaSi[ws[i-1]] && ws[i-1] != "que" && !slices.Contains(ws[:i], "preguntar") && !slices.Contains(ws[:i], "preguntarle")) {
			return true
		}
	}
	return false
}

// notaCondiciones va en el presente de estos mensajes.
const notaCondiciones = "\nDepende de condiciones: míralas todas y, antes de apuntar, añadir o cambiar nada, llama a condiciones con el dato de cada una."

func condicionesTool() tool {
	return newTool(toolCondiciones, "Antes de escribir algo que depende de condiciones, di cada una con el dato que has leído y si se cumple. Solo cuando el PRESENTE lo pida.",
		object([]string{"condiciones"}, map[string]map[string]any{"condiciones": {"type": "array", "description": "Todas, también las que se dan por sabidas (que la hora esté libre, que ese día no llueva).", "items": map[string]any{
			"type": "object", "required": []string{"que", "dato", "se_cumple"}, "properties": map[string]any{
				"que":       str("La condición, con su día y su hora: «viernes 6 a las 18:00 libre»."),
				"dato":      str("Lo que ha dicho la herramienta: «libre de 15:00 a 17:00 y de 20:00 a 21:00», «lluvia 80 %»."),
				"se_cumple": map[string]any{"type": "boolean", "description": "Según ese dato. Una hora está libre solo si cabe entera en un hueco."},
			}}}}), nil)
}

// comprueba es la herramienta condiciones.
func (k *condiciones) comprueba(args string) string {
	var in struct {
		Condiciones []struct {
			Que, Dato string
			SeCumple  bool `json:"se_cumple"`
		}
	}
	if err := json.Unmarshal([]byte(args), &in); err != nil || len(in.Condiciones) == 0 {
		return `{"error":"Di cada condición con «que», «dato» y «se_cumple»."}`
	}
	k.estado, k.fallan = condCumplen, nil
	for _, c := range in.Condiciones {
		if !c.SeCumple {
			k.estado = condFalla
			k.fallan = append(k.fallan, cutClean(c.Que, 100))
		}
	}
	if k.estado == condCumplen {
		return `{"ok":true,"ahora":"Se cumplen: haz todo lo que pedía para este caso."}`
	}
	return toJSON(map[string]any{"fallan": k.fallan, "ahora": "No hagas nada de lo que dependía de ello, tampoco lo que parezca suelto. Haz solo lo que pidió para ese caso (el «si no»). Si buscaba el primero que valiera, prueba con el siguiente y vuelve a llamar a condiciones. Al contestar, di qué condición ha fallado y con qué dato."})
}

// frena dice por qué no se hace todavía una llamada que escribe en una app; vacío, se hace.
func (k *condiciones) frena(name, args string) string {
	switch {
	case k.hay && k.estado == condSinMirar:
		return "No se ha hecho. Lo que pide depende de condiciones: llama antes a condiciones con cada una y su dato, y después repite solo lo que toque."
	case k.hay && k.estado == condFalla && !k.avisado:
		return "No se ha hecho. Has dicho que falla esto: " + strings.Join(k.fallan, "; ") + ". Lo que dependía de ello no se hace, y en «si pasa esto, apunta A y añade B», B también depende. Repite la llamada solo si es lo que pidió para el caso contrario."
	}
	if name != "agenda_crear_evento" || k.choques[args] {
		return ""
	}
	free, clash := k.choca(args)
	if !clash {
		return ""
	}
	if k.choques == nil {
		k.choques = map[string]bool{}
	}
	k.choques[args] = true
	return "No se ha creado: a esa hora no está libre. Los huecos de ese día son: " + free + ". Si lo pidió solo si estaba libre, no lo apuntes a esa hora. Si lo quiere aunque choque, repite la llamada."
}

// miraHoras se llama con lo que quiere escribir de una vez: si el evento choca, la condición
// falla para todo, también para lo que iba delante.
func (k *condiciones) miraHoras(calls []toolCall) {
	if !k.hay || k.estado != condCumplen {
		return
	}
	for _, c := range calls {
		if c.Function.Name != "agenda_crear_evento" || k.choques[c.Function.Arguments] {
			continue
		}
		if free, clash := k.choca(c.Function.Arguments); clash {
			k.estado, k.avisado, k.fallan = condFalla, false, []string{"a esa hora no está libre (huecos: " + free + ")"}
			return
		}
	}
}

// apuntaHuecos guarda lo que ha contestado agenda_huecos.
func (k *condiciones) apuntaHuecos(args, out string, hoy time.Time) {
	var in struct {
		Desde, Hasta, Franja string
		Minimo               int `json:"min_minutos"`
	}
	var got struct {
		Huecos []struct{ Dia, Desde, Hasta string }
	}
	if json.Unmarshal([]byte(args), &in) != nil || json.Unmarshal([]byte(out), &got) != nil {
		return
	}
	const day = "2006-01-02"
	from, err := time.Parse(day, in.Desde)
	if err != nil {
		from, _ = time.Parse(day, hoy.In(madrid).Format(day))
	}
	to, err := time.Parse(day, in.Hasta)
	if err != nil {
		to = from
	}
	d := dia{franja: tramo{"08:00", "22:00"}, minimo: 30 * time.Minute}
	if a, b, ok := strings.Cut(strings.ReplaceAll(in.Franja, " ", ""), "-"); ok && len(a) == 5 && len(b) == 5 {
		d.franja = tramo{a, b}
	}
	if in.Minimo > 0 {
		d.minimo = time.Duration(in.Minimo) * time.Minute
	}
	found, read := map[string]dia{}, 0
	for i := 0; i < 62 && !from.After(to); i, from = i+1, from.AddDate(0, 0, 1) {
		one := d
		for _, h := range got.Huecos {
			if h.Dia == etiquetaDia(from) || h.Dia == from.Format(day) {
				one.libres = append(one.libres, tramo{h.Desde, h.Hasta})
				read++
			}
		}
		found[from.Format(day)] = one
	}
	if read != len(got.Huecos) { // un día que no se sabe leer no es un día ocupado
		return
	}
	if k.dias == nil {
		k.dias = map[string]dia{}
	}
	maps.Copy(k.dias, found)
}

// etiquetaDia es como dice los días la agenda: «vie 6 nov» (dayLabel). Las dos tienen un test con el
// mismo ejemplo: si allí cambia, aquí también.
func etiquetaDia(t time.Time) string {
	return fmt.Sprintf("%s %d %s", fmtes.WeekdayShort(t), t.Day(), fmtes.MonthShort(t))
}

// choca dice si un evento cae fuera de los huecos que se han mirado ese día, y cuáles son.
func (k *condiciones) choca(args string) (free string, clash bool) {
	var in struct{ Inicio, Fin string }
	if json.Unmarshal([]byte(args), &in) != nil {
		return "", false
	}
	const at = "2006-01-02 15:04"
	start, err := time.Parse(at, strings.Replace(in.Inicio, "T", " ", 1))
	if err != nil {
		return "", false
	}
	end, err := time.Parse(at, strings.Replace(in.Fin, "T", " ", 1))
	if err != nil {
		end = start.Add(time.Hour)
	}
	d, seen := k.dias[start.Format("2006-01-02")]
	h := tramo{start.Format("15:04"), end.Format("15:04")}
	// De lo que no se ha mirado no se sabe: otra franja, otro día o un hueco más corto. Pero si
	// buscaba un rato de tres horas, un día sin ninguno no vale, aunque apunte solo una.
	if !seen || end.YearDay() != start.YearDay() || h.desde < d.franja.desde || h.hasta > d.franja.hasta || end.Sub(start) < d.minimo && !k.hay {
		return "", false
	}
	var out []string
	for _, f := range d.libres {
		if f.desde <= h.desde && h.hasta <= f.hasta {
			return "", false
		}
		out = append(out, "de "+f.desde+" a "+f.hasta)
	}
	if len(out) == 0 {
		return fmt.Sprintf("ninguno de %d minutos", int(d.minimo.Minutes())), true
	}
	return strings.Join(out, ", "), true
}
