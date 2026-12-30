package cartera

import (
	"errors"
	"slices"
	"strings"

	"homeserver/platform/app"
)

// Apuntar, según el tipo de operación: cada uno pide lo suyo, y lo que casi nunca se
// cambia va plegado. Lo que se guarda es lo mismo en todos.

// fieldBad es lo que hay que corregir y en qué campo de la página. Para la API y Talia es
// un app.Bad como los demás.
type fieldBad struct {
	app.Bad
	Field string
}

func (e fieldBad) Unwrap() error { return e.Bad }

func badField(field, msg string) error { return fieldBad{app.Bad(msg), field} }

// fieldOf es el campo del que habla un error, si lo dice.
func fieldOf(err error) string {
	var e fieldBad
	errors.As(err, &e)
	return e.Field
}

// opField es un campo del formulario de una operación.
type opField struct {
	Name, Label, Help, Value string
	Type                     string // fecha, hora, texto; vacío, un número
	Max                      int
	List                     bool // propone las plataformas conocidas
}

// opKindForm es lo que pide un tipo: lo primero a la vista y lo demás en «Más datos».
type opKindForm struct {
	Help       string
	Main, More []opField
}

var (
	fDay  = opField{Name: "fecha", Label: "Fecha", Type: "date"}
	fTime = opField{Name: "hora", Label: "Hora", Help: "ordena las del mismo día", Type: "time"}
	fQty  = opField{Name: "cantidad", Label: "Cantidad", Help: "unidades"}
	fPx   = opField{Name: "precio", Label: "Precio por unidad"}
	fTot  = opField{Name: "total", Label: "Importe total", Help: "si no sabes el precio"}
	fFee  = opField{Name: "comision", Label: "Comisión"}
	fCur  = opField{Name: "moneda", Label: "Moneda", Help: "vacía, la del activo", Type: "text", Max: 3}
	fPlat = opField{Name: "plataforma", Label: "Plataforma", Type: "text", Max: 40, List: true}
	fTo   = opField{Name: "destino", Label: "Hasta", Type: "text", Max: 40, List: true}
	fNote = opField{Name: "nota", Label: "Nota", Type: "text", Max: 300}
)

// as es el mismo campo con otro nombre a la vista.
func (f opField) as(label, help string) opField { f.Label, f.Help = label, help; return f }

var opForms = map[string]opKindForm{
	opBuy:  {"", []opField{fQty, fPx, fFee}, []opField{fDay, fTime, fTot, fCur, fPlat, fNote}},
	opSell: {"", []opField{fQty, fPx, fFee}, []opField{fDay, fTime, fTot, fCur, fPlat, fNote}},
	opDividend: {"", []opField{fTot.as("Importe bruto", ""), fFee.as("Retención", "y comisión, si la hay"), fDay},
		[]opField{fTime, fCur, fPlat, fNote}},
	opReward: {"Sin precio, vale lo que valía ese día si la app tiene el histórico.", []opField{fQty.as("Cantidad", "la recibida"), fPx.as("Precio por unidad", "opcional"), fDay},
		[]opField{fTime, fTot, fCur, fPlat, fNote}},
	opTransfer: {"Un traspaso no cambia lo que te costó.", []opField{fQty, fPlat.as("Desde", ""), fTo}, []opField{fDay, fTime, fFee, fCur, fNote}},
	opFee: {"Si se cobró en unidades del activo (la red al sacar una cripto), pon la cantidad en vez del importe.",
		[]opField{fTot.as("Importe", ""), fQty, fDay}, []opField{fTime, fCur, fPlat, fNote}},
}

// lay reparte los campos según el tipo. Lo que ya tiene un valor sale siempre, aunque el
// tipo no lo pida: guardar no debe cambiar nada sin que se vea.
func (f *opForm) lay(bad, today string) {
	values := map[string]string{"fecha": f.Day, "hora": f.Time, "cantidad": f.Qty, "precio": f.Price, "total": f.Total, "comision": f.Fee,
		"moneda": f.Currency, "plataforma": f.Platform, "destino": f.To, "nota": f.Note}
	form := opForms[f.Kind]
	f.Help, f.Main, f.More = form.Help, slices.Clone(form.Main), slices.Clone(form.More)
	shown := map[string]bool{}
	for _, x := range slices.Concat(f.Main, f.More) {
		shown[x.Name] = true
	}
	for _, x := range []opField{fQty, fPx, fTot, fFee, fTo} {
		if !shown[x.Name] && values[x.Name] != "" {
			f.More = append(f.More, x)
		}
	}
	for i := range f.Main {
		f.Main[i].Value = values[f.Main[i].Name]
	}
	f.Open = f.ID != 0
	for i := range f.More {
		x := &f.More[i]
		x.Value = values[x.Name]
		f.Open = f.Open || x.Name == bad || x.Name == "total" && bad == "precio" || x.Value != "" && !slices.Contains([]string{"moneda", "plataforma"}, x.Name) && (x.Name != "fecha" || x.Value != today)
	}
}

// opTab es un tipo de operación para elegir.
type opTab struct {
	Key, Label string
	On         bool
}

func opTabs(sel string) []opTab {
	var out []opTab
	for _, k := range opKinds {
		label, _, _ := strings.Cut(k.Label, " ") // «Recompensa o staking», «Traspaso entre plataformas»
		out = append(out, opTab{k.Key, label, k.Key == sel})
	}
	return out
}

func validOpKind(k string) bool { _, ok := opForms[k]; return ok }
