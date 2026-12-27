package gastos

import (
	"encoding/json"
	"math"
	"strconv"

	"homeserver/platform/app"
	"homeserver/platform/fmtes"
)

// Dentro de la app, el dinero son céntimos enteros: sumar no pierde ninguno. En euros solo
// se lee lo que escribe la persona, se enseña y se guarda (además, para la versión
// anterior).

const (
	maxAmount    = 1e10 // céntimos de un movimiento o de un presupuesto: 100 millones de euros
	maxSubAmount = 1e9  // y de un cobro
)

// cents pasa euros a céntimos, y la mitad sube. Lo que no cabe se queda en un número enorme
// de su signo, que no pasa ninguna comprobación: convertido sin más daría la vuelta. Lo que no
// es un número, 0.
func cents(euros float64) int64 {
	const most = 1e15
	v := math.Round(euros * 100)
	switch {
	case math.IsNaN(v):
		return 0
	case v > most:
		return most
	case v < -most:
		return -most
	}
	return int64(v)
}

func toEuros(c int64) float64 { return float64(c) / 100 }

// amount lee un importe escrito en un formulario; el signo da igual, y vacío es 0.
func amount(s, bad string) (int64, error) {
	v, err := fmtes.Optional(s, fmtes.ParseMoney)
	if err != nil {
		return 0, app.Bad(bad)
	}
	return cents(math.Abs(v)), nil
}

// euros es «1.234,56 €».
func euros(c int64) string { return fmtes.Euros(toEuros(c)) }

// meanEuros es euros para una media (lo que cuesta algo al mes), que lleva partes de céntimo.
func meanEuros(c float64) string { return fmtes.Euros(c / 100) }

// roundEuros es euros sin céntimos si es grande.
func roundEuros(c int64) string { return fmtes.EurosRound(toEuros(c)) }

// signedEuros pone el signo delante también a lo positivo: «+12,30 €».
func signedEuros(c int64) string { return fmtes.Signed(toEuros(c), 2) + " €" }

// inputEuros es para un campo de un formulario: «1234,5»; el 0, vacío.
func inputEuros(c int64) string { return fmtes.Input(toEuros(c), 2) }

// ---- Lo guardado ----

// Cada importe se guarda dos veces: en euros, que es lo único que lee la versión anterior
// (por si hay que volver a ella), y en céntimos, que es el que vale. Lo que guardó ella solo
// lleva los euros, y también lo que cambie si se vuelve: escribe el JSON entero con lo que
// conoce, así que no queda un importe viejo al lado de uno nuevo. Cuando ya no se pueda
// volver, sobran los euros. Nadie más sabe de esto: el resto de la app usa Cents y Budget.

type storedAmount struct {
	Euros float64 `json:"importe"`
	Cents *int64  `json:"importe_cents"`
}

type storedBudget struct {
	Euros float64 `json:"presupuesto,omitempty"`
	Cents *int64  `json:"presupuesto_cents,omitempty"` // sin presupuesto, ninguno de los dos
}

func stored(c *int64, inEuros float64) int64 {
	if c != nil {
		return *c
	}
	// Con sus dos decimales, como lo enseña y lo vuelve a guardar la versión anterior: si alguno
	// llevara medio céntimo (2,675), que aquí no salga uno más.
	v, _ := strconv.ParseFloat(strconv.FormatFloat(inEuros, 'f', 2, 64), 64)
	return cents(v)
}

// Los mismos datos sin sus métodos: si no, se llamarían a sí mismos.
type (
	plainMov movData
	plainSub subData
	plainCat catData
)

func (d movData) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		plainMov
		storedAmount
	}{plainMov(d), storedAmount{toEuros(d.Cents), &d.Cents}})
}

func (d *movData) UnmarshalJSON(b []byte) error {
	var v struct {
		plainMov
		storedAmount
	}
	err := json.Unmarshal(b, &v)
	*d = movData(v.plainMov)
	d.Cents = stored(v.storedAmount.Cents, v.Euros)
	return err
}

func (d subData) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		plainSub
		storedAmount
	}{plainSub(d), storedAmount{toEuros(d.Cents), &d.Cents}})
}

func (d *subData) UnmarshalJSON(b []byte) error {
	var v struct {
		plainSub
		storedAmount
	}
	err := json.Unmarshal(b, &v)
	*d = subData(v.plainSub)
	d.Cents = stored(v.storedAmount.Cents, v.Euros)
	return err
}

func (d catData) MarshalJSON() ([]byte, error) {
	v := struct {
		plainCat
		storedBudget
	}{plainCat: plainCat(d)}
	if d.Budget != 0 {
		v.storedBudget = storedBudget{toEuros(d.Budget), &d.Budget}
	}
	return json.Marshal(v)
}

func (d *catData) UnmarshalJSON(b []byte) error {
	var v struct {
		plainCat
		storedBudget
	}
	err := json.Unmarshal(b, &v)
	*d = catData(v.plainCat)
	d.Budget = stored(v.storedBudget.Cents, v.Euros)
	return err
}
