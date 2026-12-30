package cartera

import (
	"cmp"
	"context"
	"errors"
	"math"
	"slices"
	"strings"
	"time"

	"homeserver/platform/app"
	"homeserver/platform/fmtes"
	"homeserver/platform/ops"
)

// Lo que usa la app del móvil (platform/ops): mirar la cartera, y poner y quitar una alerta de
// precio. Sin tools: el asistente tiene las suyas (mcp.go). Aquí no se pide ningún precio: se
// contesta con los guardados, cada uno con su hora. Solo datos, nada de qué hacer con ellos.

const (
	chartDays = 90
	maxPrice  = 1e12 // como al apuntar una operación
	maxCents  = 1 << 53
)

type (
	positionDTO struct {
		AssetID    string    `json:"asset_id"`
		Symbol     string    `json:"symbol"`
		Name       string    `json:"name"`
		Quantity   float64   `json:"quantity"`
		Currency   string    `json:"currency" jsonschema:"la de price"`
		Price      float64   `json:"price,omitzero" jsonschema:"de una unidad; falta si no se sabe"`
		PriceAt    time.Time `json:"price_at,omitzero" jsonschema:"de cuándo es el precio"`
		PriceFrom  string    `json:"price_from,omitempty" jsonschema:"market (su fuente), manual (puesto a mano), close (el último cierre guardado) u operation (el de su última operación)"`
		ValueCents *int64    `json:"value_cents,omitempty" jsonschema:"en euros; falta si no hay precio"`
		DayPct     float64   `json:"day_pct,omitzero" jsonschema:"lo de hoy; falta si no ha cambiado o no se sabe"`
		GainCents  *int64    `json:"gain_cents,omitempty" jsonschema:"frente a lo que costó, en euros"`
		GainPct    *float64  `json:"gain_pct,omitempty"`
	}
	watchedDTO struct {
		AssetID   string    `json:"asset_id"`
		Symbol    string    `json:"symbol"`
		Name      string    `json:"name"`
		Currency  string    `json:"currency"`
		Price     float64   `json:"price,omitzero"`
		PriceAt   time.Time `json:"price_at,omitzero"`
		PriceFrom string    `json:"price_from,omitempty"`
		DayPct    float64   `json:"day_pct,omitzero"`
	}
	alertDTO struct {
		ID         string    `json:"id"`
		Rev        int64     `json:"rev"`
		AssetID    string    `json:"asset_id,omitempty" jsonschema:"falta si es de toda la cartera"`
		Symbol     string    `json:"symbol,omitempty"`
		Text       string    `json:"text" jsonschema:"qué vigila, ya escrito"`
		Active     bool      `json:"active"`
		FiredAt    time.Time `json:"fired_at,omitzero" jsonschema:"la última vez que saltó"`
		LastNotice string    `json:"last_notice,omitempty" jsonschema:"lo que dijo entonces"`
	}
	chartPointDTO struct {
		Day        string `json:"day"`
		ValueCents int64  `json:"value_cents"`
		CostCents  int64  `json:"cost_cents" jsonschema:"lo que había costado lo que tenía ese día"`
	}
	portfolioDTO struct {
		ValueCents     int64           `json:"value_cents"`
		CostCents      int64           `json:"cost_cents" jsonschema:"lo que costó lo que tiene"`
		DayCents       int64           `json:"day_cents,omitzero" jsonschema:"lo de hoy; falta si no ha cambiado o no se sabe"`
		DayPct         float64         `json:"day_pct,omitzero"`
		GainCents      int64           `json:"gain_cents" jsonschema:"la ganancia de lo que tiene, sin vender"`
		GainPct        float64         `json:"gain_pct"`
		TotalGainCents int64           `json:"total_gain_cents" jsonschema:"además, lo ya vendido, dividendos y recompensas, menos comisiones"`
		Positions      []positionDTO   `json:"positions" jsonschema:"de mayor a menor valor"`
		Watched        []watchedDTO    `json:"watched" jsonschema:"por símbolo; puede estar también en positions"`
		Alerts         []alertDTO      `json:"alerts" jsonschema:"de la más antigua a la más nueva"`
		Chart          []chartPointDTO `json:"chart" jsonschema:"un punto por día, los últimos 90 días"`
		Warnings       []string        `json:"warnings" jsonschema:"por qué el total puede no estar completo"`
	}
	createAlertIn struct {
		AssetID string  `json:"asset_id"`
		Kind    string  `json:"kind" jsonschema:"above (por encima) o below (por debajo)"`
		Price   float64 `json:"price" jsonschema:"en la moneda del activo"`
		Repeat  bool    `json:"repeat,omitzero" jsonschema:"avisar cada vez que vuelva a cruzarlo; si no, una vez"`
	}
	createAlertOut struct {
		Alert alertDTO `json:"alert"`
	}
	deleteAlertIn struct {
		ID string `json:"id"`
	}
)

var alertKinds = map[string]string{"above": alertAbove, "below": alertBelow}

// cents pasa euros a céntimos. Lo desorbitado se queda en el límite: convertido sin más,
// podría salir cualquier número.
func cents(v float64) int64 {
	return int64(math.Round(math.Max(-maxCents, math.Min(maxCents, v*100))))
}

// pct2 redondea un porcentaje, con el mismo límite: un infinito no se puede escribir en JSON, y
// la pantalla entera sería un error. El 0 que se suma quita el signo a un «-0».
func pct2(v float64) float64 { return r2(math.Max(-maxCents, math.Min(maxCents, v))) + 0 }

func priceFrom(p *position) string {
	switch p.PriceFrom {
	case "":
		return ""
	case "manual":
		return "manual"
	case "historico":
		return "close"
	case "operacion":
		return "operation"
	}
	return "market"
}

func apiTime(t time.Time) time.Time {
	if t.IsZero() {
		return t
	}
	return t.UTC().Truncate(time.Second)
}

func positionOf(p *position) positionDTO {
	d := positionDTO{AssetID: p.Asset.UID, Symbol: p.Asset.Symbol, Name: p.Asset.Name, Quantity: p.Qty, Currency: cmp.Or(p.Quote.Currency, p.Asset.Currency),
		Price: p.Price, PriceAt: apiTime(p.Quote.At), PriceFrom: priceFrom(p), DayPct: pct2(p.DayPct)}
	if p.Priced {
		d.ValueCents, d.GainCents, d.GainPct = new(cents(p.Value)), new(cents(p.Unrealized)), new(pct2(p.UnrealPct))
	}
	return d
}

func watchedOf(p *position, now time.Time) watchedDTO {
	var day float64
	if p.Asset.Kind == "cripto" || fmtes.Day(p.Quote.At).Equal(fmtes.Day(now)) {
		day = p.Quote.change() // como en las posiciones: el domingo, lo del viernes no es «hoy»
	}
	return watchedDTO{AssetID: p.Asset.UID, Symbol: p.Asset.Symbol, Name: p.Asset.Name, Currency: cmp.Or(p.Quote.Currency, p.Asset.Currency),
		Price: p.Price, PriceAt: apiTime(p.Quote.At), PriceFrom: priceFrom(p), DayPct: pct2(day)}
}

func alertDTOs(v *view, list []alert) []alertDTO {
	out := []alertDTO{}
	for i, x := range alertsOut(v, list) {
		a := list[i]
		d := alertDTO{ID: a.UID, Rev: a.Rev, Text: x.Descripcion, Active: a.Active, FiredAt: apiTime(a.Fired), LastNotice: a.Last}
		if on, ok := v.asset(a.AssetID); ok {
			d.AssetID, d.Symbol = on.UID, on.Symbol
		}
		out = append(out, d)
	}
	return out
}

type operations struct{ svc *service }

// describe da el OpenAPI, sin base de datos ni nada en marcha.
func describe() ([]byte, error) {
	return newOps(&app.Env{Name: "cartera", Title: "Cartera"}, &service{now: time.Now}).OpenAPI()
}

func newOps(env *app.Env, svc *service) *ops.Registry {
	const id = "019b5a60-3f1c-7d2a-8a51-0c9f6e2b7d14"
	r := ops.New(env, svc.now, nil)
	svc.store.write = r.Write // un solo cerrojo por persona: el del motor
	o := &operations{svc}
	// Live: los precios y las operaciones no salen en changes.
	ops.Add(r, ops.Op[ops.Empty, portfolioDTO]{ID: "portfolio.get", Title: "Ver la cartera", Kind: ops.Query, Live: true,
		Doc: "La pantalla entera: lo que vale, lo de hoy, la ganancia, las posiciones, lo que sigue, sus alertas y el valor de los últimos 90 días. " +
			"Con los últimos precios guardados, cada uno con su hora: no va a buscar otros", Handle: o.get})
	ops.Add(r, ops.Op[createAlertIn, createAlertOut]{ID: "alert.create", Title: "Crear una alerta de precio", Kind: ops.Command,
		Doc:     "Avisa cuando el precio de un activo suyo pase de ese o baje de él. Si con el precio guardado ya se cumple, salta al crearla",
		Example: createAlertIn{AssetID: id, Kind: "above", Price: 70000}, Handle: o.createAlert})
	ops.Add(r, ops.Op[deleteAlertIn, ops.Empty]{ID: "alert.delete", Title: "Quitar una alerta", Kind: ops.Destructive,
		Doc: "Quita una alerta, de la clase que sea. Si ya no está, no pasa nada", Example: deleteAlertIn{id}, Handle: o.deleteAlert})
	return r
}

// in es el servicio dentro de la operación: solo para leer lo guardado y mirar las alertas.
func (o *operations) in(c *ops.Call) *service {
	return &service{store: o.svc.store.in(c.Tx), log: o.svc.log, now: func() time.Time { return c.Now }}
}

func (o *operations) get(ctx context.Context, c *ops.Call, _ ops.Empty) (out portfolioDTO, err error) {
	svc := o.in(c)
	v, err := svc.load(ctx, c.Owner())
	if err != nil {
		return out, err
	}
	alerts, err := svc.store.alerts(ctx, c.Owner())
	if err != nil {
		return out, err
	}
	pf := v.pf
	out = portfolioDTO{ValueCents: cents(pf.Value), CostCents: cents(pf.Cost), DayCents: cents(pf.DayChange), DayPct: pct2(pf.DayPct),
		GainCents: cents(pf.Unrealized), GainPct: pct2(pf.UnrealPct), TotalGainCents: cents(pf.Total),
		Positions: []positionDTO{}, Watched: []watchedDTO{}, Alerts: alertDTOs(v, alerts), Chart: []chartPointDTO{}, Warnings: append([]string{}, pf.Warnings...)}
	for _, p := range pf.Positions {
		if p.Qty > eps {
			out.Positions = append(out.Positions, positionOf(p))
		}
		if p.Asset.Watch {
			out.Watched = append(out.Watched, watchedOf(p, v.now))
		}
	}
	slices.SortStableFunc(out.Watched, func(a, b watchedDTO) int {
		return strings.Compare(strings.ToLower(a.Symbol), strings.ToLower(b.Symbol))
	})
	for _, p := range v.series(fmtes.Day(v.now).Add(-chartDays * dayUnit)) {
		out.Chart = append(out.Chart, chartPointDTO{fmtes.ISODay(p.Day), cents(p.Value), cents(p.Cost)})
	}
	return out, nil
}

func (o *operations) createAlert(ctx context.Context, c *ops.Call, in createAlertIn) (out createAlertOut, err error) {
	a := alert{alertData: alertData{Kind: alertKinds[in.Kind], Threshold: in.Price, Repeat: in.Repeat}}
	switch {
	case a.Kind == "":
		return out, ops.Invalid("kind", "Elige si avisa por encima o por debajo.")
	case in.Price <= 0 || in.Price > maxPrice:
		return out, ops.Invalid("price", "Pon un precio mayor que cero.")
	}
	svc, owner := o.in(c), c.Owner()
	if a.AssetID, err = svc.store.idOf(ctx, "assets", owner, in.AssetID); err != nil {
		return out, err
	}
	if err = checkAlert(&a); err != nil {
		return out, err
	}
	if a.ID, err = svc.store.addAlert(ctx, owner, a); err != nil {
		if errors.Is(err, errFull) {
			err = app.Bad("Has llegado al máximo de alertas.")
		}
		return out, err
	}
	// Como en la web, por si ya se cumple: no pide nada, mira lo guardado.
	if _, err = svc.checkAlerts(ctx, owner); err != nil {
		return out, err
	}
	v, err := svc.load(ctx, owner)
	if err != nil {
		return out, err
	}
	list, err := svc.store.alerts(ctx, owner) // otra vez: al saltar cambia
	if err != nil {
		return out, err
	}
	mine := slices.DeleteFunc(list, func(x alert) bool { return x.ID != a.ID })
	if len(mine) != 1 {
		return out, app.ErrNotFound
	}
	return createAlertOut{alertDTOs(v, mine)[0]}, nil
}

func (o *operations) deleteAlert(ctx context.Context, c *ops.Call, in deleteAlertIn) (ops.Empty, error) {
	st := o.svc.store.in(c.Tx)
	id, err := st.idOf(ctx, "alerts", c.Owner(), in.ID)
	if err == nil {
		err = st.deleteAlert(ctx, c.Owner(), id)
	}
	if errors.Is(err, app.ErrNotFound) {
		err = nil // ya no está, que es lo que se pedía
	}
	return ops.Empty{}, err
}
