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

// Lo que usa la app del móvil (platform/ops): mirar la cartera, apuntar una operación en algo que
// ya está en ella, y poner y quitar una alerta de precio. Sin tools: el asistente tiene las suyas
// (mcp.go). Aquí no se pide ningún precio: se contesta con los guardados, cada uno con su hora.
// Solo datos, nada de qué hacer con ellos; y apuntar es escribirlo, no opera en ningún sitio.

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
		Platforms  []string  `json:"platforms,omitempty" jsonschema:"dónde está, si se apuntó: de donde hay más a donde hay menos"`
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
	createOperationIn struct {
		AssetID  string  `json:"asset_id" jsonschema:"uno que ya esté en la cartera"`
		Kind     string  `json:"kind" jsonschema:"buy (compra), sell (venta), dividend (dividendo), reward (recompensa o staking) o fee (comisión suelta)"`
		Day      string  `json:"day" jsonschema:"AAAA-MM-DD, hoy como muy tarde"`
		Quantity float64 `json:"quantity,omitzero" jsonschema:"unidades: en buy, sell y reward; en fee, si se cobró en unidades"`
		Price    float64 `json:"price,omitzero" jsonschema:"de una unidad, en buy y sell. En reward puede faltar: lo que valía ese día"`
		Total    float64 `json:"total,omitzero" jsonschema:"el importe bruto de un dividend o el de una fee; en las demás, en vez de price"`
		Fee      float64 `json:"fee,omitzero" jsonschema:"la comisión de buy o sell, o la retención de un dividend"`
		Currency string  `json:"currency,omitempty" jsonschema:"la de los importes, con tres letras; si falta, la del activo"`
		Platform string  `json:"platform,omitempty"`
		Note     string  `json:"note,omitempty"`
	}
	createOperationOut struct {
		Position positionDTO `json:"position" jsonschema:"cómo queda el activo; con quantity 0, ya no se tiene"`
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

// Los traspasos se quedan en la web: hay que ver lo que hay en cada plataforma.
var operationKinds = map[string]string{"buy": opBuy, "sell": opSell, "dividend": opDividend, "reward": opReward, "fee": opFee}

// operationFields son los campos de buildOp con el nombre que tienen aquí.
var operationFields = map[string]string{"activo": "asset_id", "fecha": "day", "cantidad": "quantity", "precio": "price", "total": "total",
	"comision": "fee", "moneda": "currency"}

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
	for name, n := range p.Platforms {
		if name != "" && n > eps {
			d.Platforms = append(d.Platforms, name)
		}
	}
	slices.SortFunc(d.Platforms, func(a, b string) int {
		return cmp.Or(cmp.Compare(p.Platforms[b], p.Platforms[a]), strings.Compare(a, b))
	})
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
	ops.Add(r, ops.Op[createOperationIn, createOperationOut]{ID: "operation.create", Title: "Apuntar una operación", Kind: ops.Command,
		Doc: "Apunta en la cartera algo ya hecho en otro sitio: una compra, una venta, un dividendo, una recompensa o una comisión de un activo que ya está en ella. " +
			"Solo lo escribe: no compra, no vende ni mueve dinero. No deja apuntar que sale más de lo que había",
		Example: createOperationIn{AssetID: id, Kind: "buy", Day: "2026-11-05", Quantity: 0.5, Price: 48000, Fee: 12.5, Platform: "Kraken"}, Handle: o.createOperation})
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

func (o *operations) createOperation(ctx context.Context, c *ops.Call, in createOperationIn) (out createOperationOut, err error) {
	kind := operationKinds[in.Kind]
	if kind == "" {
		return out, ops.Invalid("kind", "Elige qué quieres apuntar.")
	}
	day, err := fmtes.ParseDay(in.Day)
	if err != nil {
		return out, ops.Invalid("day", "La fecha no es válida.")
	}
	svc, owner := o.in(c), c.Owner()
	// Con un 400, y no un 404: la app sabe así que un 404 es de un servidor que aún no tiene esto.
	id, err := svc.store.idOf(ctx, "assets", owner, in.AssetID)
	if errors.Is(err, app.ErrNotFound) {
		return out, ops.Invalid("asset_id", "Ese activo ya no está en tu cartera.")
	} else if err != nil {
		return out, err
	}
	v, err := svc.load(ctx, owner)
	if err != nil {
		return out, err
	}
	op, err := svc.buildOp(ctx, owner, v, opInput{AssetID: id, Kind: kind, Day: day, Qty: in.Quantity, Price: in.Price, Total: in.Total, Fee: in.Fee,
		Currency: in.Currency, Platform: in.Platform, Note: in.Note, Origin: "app"})
	if f := operationFields[fieldOf(err)]; f != "" {
		return out, ops.Invalid(f, err.Error())
	} else if err != nil {
		return out, err
	}
	if op.Kind == opSell || op.Kind == opFee {
		if err = v.fits(&op); err != nil {
			return out, err
		}
	}
	if _, err = svc.store.addOp(ctx, owner, op); err != nil {
		if errors.Is(err, errFull) {
			err = app.Bad("Has llegado al máximo de operaciones.")
		}
		return out, err
	}
	c.After(func() { o.svc.added(v, op.Day) })
	if v, err = svc.load(ctx, owner); err != nil {
		return out, err
	}
	return createOperationOut{positionOf(v.pf.pos(id))}, nil
}

// shown es hasta dónde se enseña una cantidad (qty): quien escriba la que ve puede pasarse en eso.
const shown = 1e-8

// fits dice si de verdad había lo que sale, contando también con lo que salió después. Si solo
// sobra el redondeo, se lo quita. La web avisa y lo deja: allí se puede apuntar sin orden.
func (v *view) fits(o *operation) error {
	last := *o
	last.ID = math.MaxInt64 // la última de su día, como cuando tenga el suyo
	extra := missing(append(slices.Clone(v.ops), last), o.AssetID) - missing(v.ops, o.AssetID)
	switch had := o.Qty - extra; {
	case extra <= eps:
		return nil
	case had > shown && extra <= shown:
		o.Qty = had
		return nil
	case had <= shown:
		return ops.Invalid("quantity", "En esa fecha no te quedaba nada. Si te falta una compra, apúntala antes.")
	default:
		return ops.Invalid("quantity", "En esa fecha te quedaban "+qty(had)+", y has puesto "+qty(o.Qty)+". Si te falta una compra, apúntala antes.")
	}
}

// missing son las unidades de un activo que salen sin haber entrado.
func missing(list []operation, assetID int64) (short float64) {
	sortOps(list)
	var have float64
	for _, o := range list {
		switch {
		case o.AssetID != assetID:
		case o.Kind == opBuy || o.Kind == opReward:
			have += o.Qty
		case o.Kind == opSell || o.Kind == opFee:
			have -= o.Qty
			short += math.Max(0, -have)
			have = math.Max(0, have)
		}
	}
	return short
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
