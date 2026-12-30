package coche

import (
	"cmp"
	"context"
	"errors"
	"math"
	"time"

	"homeserver/platform/app"
	"homeserver/platform/fmtes"
	"homeserver/platform/ops"
)

// Lo que usa la app del móvil (platform/ops): su pantalla entera, apuntar un repostaje, quitar
// uno mal apuntado y dar por hecha una tarea. Sin tools: el asistente tiene las suyas (mcp.go).
// Aquí no se pide nada fuera: las gasolineras son las del municipio elegido en la web, con los
// precios ya guardados.

const (
	recentRefuels = 10
	cheapStations = 5
	maxOdometer   = 5000000
)

type (
	refuelDTO struct {
		ID         string  `json:"id"`
		Rev        int64   `json:"rev"`
		Day        string  `json:"day"`
		Km         int     `json:"km"`
		Liters     float64 `json:"liters" jsonschema:"o kWh, según unit"`
		Price      float64 `json:"price" jsonschema:"euros por litro o kWh"`
		TotalCents int64   `json:"total_cents"`
		Partial    bool    `json:"partial,omitzero" jsonschema:"no llenó el depósito"`
		Station    string  `json:"station,omitempty"`
		L100       float64 `json:"l100,omitzero" jsonschema:"consumo cada 100 km del tramo que cierra; falta si no cierra ninguno"`
	}
	taskDTO struct {
		ID       string `json:"id"`
		Rev      int64  `json:"rev"`
		Kind     string `json:"kind" jsonschema:"oil, inspection (la ITV), tyres, brakes, filters, timing_belt, service (la revisión) u other"`
		Name     string `json:"name"`
		DueDay   string `json:"due_day,omitempty"`
		DueKm    int    `json:"due_km,omitzero"`
		SoonFrom string `json:"soon_from,omitempty" jsonschema:"desde qué día toca pronto; por km, estimado"`
		OverFrom string `json:"over_from,omitempty" jsonschema:"desde qué día ha vencido; por km, estimado"`
		OneOff   bool   `json:"one_off,omitzero" jsonschema:"no tiene cada cuánto toca: al darla por hecha se queda sin próxima si no se manda next_day"`
	}
	monthDTO struct {
		Month      string `json:"month" jsonschema:"AAAA-MM"`
		FuelCents  int64  `json:"fuel_cents"`
		OtherCents int64  `json:"other_cents" jsonschema:"taller, seguro, parking…"`
	}
	vehicleDTO struct {
		ID        string      `json:"id"`
		Rev       int64       `json:"rev"`
		Name      string      `json:"name"`
		Unit      string      `json:"unit" jsonschema:"l, o kWh en un eléctrico"`
		StartKm   int         `json:"start_km" jsonschema:"los que tenía al añadirlo"`
		LastKm    int         `json:"last_km" jsonschema:"los últimos apuntados"`
		LastKmDay string      `json:"last_km_day"`
		KmPerDay  float64     `json:"km_per_day,omitzero" jsonschema:"a qué ritmo va, para estimar los de hoy; falta si no se sabe"`
		AvgL100   float64     `json:"avg_l100,omitzero" jsonschema:"consumo medio cada 100 km; falta hasta tener dos llenados"`
		LastL100  float64     `json:"last_l100,omitzero"`
		Months    []monthDTO  `json:"months" jsonschema:"los 12 últimos, del más antiguo al actual"`
		Refuels   []refuelDTO `json:"refuels" jsonschema:"los 10 últimos, del más nuevo al más antiguo"`
		Tasks     []taskDTO   `json:"tasks" jsonschema:"lo que toca, lo más urgente primero"`
	}
	stationDTO struct {
		Name    string  `json:"name"`
		Address string  `json:"address"`
		Price   float64 `json:"price" jsonschema:"euros por litro"`
	}
	stationsDTO struct {
		Town      string       `json:"town" jsonschema:"el municipio elegido en la web"`
		Fuel      string       `json:"fuel" jsonschema:"el carburante, ya escrito"`
		UpdatedAt time.Time    `json:"updated_at" jsonschema:"de cuándo son los precios"`
		Items     []stationDTO `json:"items" jsonschema:"de la más barata a la más cara, 5 como mucho"`
	}
	carOut struct {
		Vehicles []vehicleDTO `json:"vehicles"`
		Stations *stationsDTO `json:"stations,omitempty" jsonschema:"falta si no hay precios o solo tiene eléctricos"`
	}
	newRefuelIn struct {
		VehicleID  string  `json:"vehicle_id"`
		Day        string  `json:"day" jsonschema:"AAAA-MM-DD; uno futuro cuenta como hoy"`
		Km         int     `json:"km" jsonschema:"los del cuentakilómetros"`
		Liters     float64 `json:"liters" jsonschema:"o kWh, en un eléctrico"`
		TotalCents int64   `json:"total_cents"`
		Partial    bool    `json:"partial,omitzero" jsonschema:"no llenó el depósito"`
	}
	newRefuelOut struct {
		Refuel refuelDTO `json:"refuel"`
	}
	idIn struct {
		ID string `json:"id"`
	}
	taskDoneIn struct {
		ID        string `json:"id"`
		Day       string `json:"day" jsonschema:"cuándo se hizo, AAAA-MM-DD; uno futuro cuenta como hoy"`
		Km        int    `json:"km,omitzero" jsonschema:"si falta, los estimados de ese día"`
		CostCents int64  `json:"cost_cents,omitzero"`
		NextDay   string `json:"next_day,omitempty" jsonschema:"la próxima, si se sabe; si no, sale de cada cuánto toca"`
	}
	taskDoneOut struct {
		Task *taskDTO `json:"task,omitempty" jsonschema:"falta si la tarea ya no está: no se ha apuntado nada"`
	}
)

// taskKindsOut son los tipos de tarea (taskKinds) como salen por la API.
var taskKindsOut = map[string]string{"aceite": "oil", "itv": "inspection", "neumaticos": "tyres", "frenos": "brakes", "filtros": "filters",
	"distribucion": "timing_belt", "revision": "service"}

type operations struct{ svc *service }

// describe da el OpenAPI, sin base de datos ni nada en marcha.
func describe() ([]byte, error) {
	return newOps(&app.Env{Name: "coche", Title: "Coche"}, &service{now: time.Now}).OpenAPI()
}

func newOps(env *app.Env, svc *service) *ops.Registry {
	const id = "019b5a60-3f1c-7d2a-8a51-0c9f6e2b7d14"
	r := ops.New(env, svc.now, nil)
	svc.store.write = r.Write // un solo cerrojo por persona: el del motor
	o := &operations{svc}
	// Live: los gastos, los precios y el día que es no salen en changes.
	ops.Add(r, ops.Op[ops.Empty, carOut]{ID: "car.get", Title: "Ver el coche", Kind: ops.Query, Live: true,
		Doc: "La pantalla entera, de todos sus vehículos: consumo, gasto por meses, últimos repostajes, lo que toca y las gasolineras más baratas " +
			"de su municipio, con los últimos precios guardados", Handle: o.get})
	ops.Add(r, ops.Op[newRefuelIn, newRefuelOut]{ID: "refuel.create", Title: "Apuntar un repostaje", Kind: ops.Command,
		Doc:     "Apunta un repostaje, o una carga en un eléctrico. Los km tienen que cuadrar con los demás",
		Example: newRefuelIn{VehicleID: id, Day: "2026-11-05", Km: 13100, Liters: 35.5, TotalCents: 5108}, Handle: o.addRefuel})
	ops.Add(r, ops.Op[idIn, ops.Empty]{ID: "refuel.delete", Title: "Borrar un repostaje", Kind: ops.Destructive,
		Doc: "Borra un repostaje. Si ya no está, no pasa nada", Example: idIn{id}, Handle: o.deleteRefuel})
	ops.Add(r, ops.Op[taskDoneIn, taskDoneOut]{ID: "task.done", Title: "Dar por hecha una tarea", Kind: ops.Command,
		Doc:     "Se hizo ese día: la tarea cuenta desde ahí y queda su gasto. Repetirlo con el mismo día cambia lo que se mande y no apunta otro gasto",
		Example: taskDoneIn{ID: id, Day: "2026-11-05", Km: 13100, CostCents: 4550, NextDay: "2028-11-05"}, Handle: o.done})
	return r
}

// in es el servicio dentro de la operación.
func (o *operations) in(c *ops.Call) *service { return o.svc.with(o.svc.store.in(c.Tx)) }

func cents(v float64) int64 { return int64(math.Round(v * 100)) }

// dayIn lee una fecha. Una futura es el reloj del móvil, que va adelantado: cuenta como hoy.
func (s *service) dayIn(field, text string) (time.Time, error) {
	d, err := fmtes.ParseDay(text)
	if err != nil {
		return d, ops.Invalid(field, "La fecha no es válida.")
	}
	if today := s.today(); d.After(today) {
		return today, nil
	}
	return d, nil
}

// ---- La pantalla ----

func refuelDTOs(st *vstats) []refuelDTO {
	used := map[int64]float64{}
	for _, sg := range st.Segments {
		used[sg.ToID] = sg.L100
	}
	out := []refuelDTO{}
	for _, x := range st.Refuels {
		out = append(out, refuelDTO{ID: x.UID, Rev: x.Rev, Day: fmtes.ISODay(x.Day), Km: x.Km, Liters: x.Liters, Price: x.Price,
			TotalCents: cents(x.Total), Partial: !x.Full, Station: x.Station, L100: r1(used[x.ID])})
	}
	return out
}

// taskOf pone desde qué día toca pronto y desde cuál ha vencido, para que el móvil lo sepa sin
// red cuando pasen los días. Por km, al ritmo de siempre.
func taskOf(t taskState, perDay float64, today time.Time) taskDTO {
	d := taskDTO{ID: t.UID, Rev: t.Rev, Kind: cmp.Or(taskKindsOut[t.Kind], "other"), Name: t.Name, DueKm: t.DueKm,
		OneOff: t.EveryKm == 0 && t.EveryMonths == 0}
	var soon, over time.Time
	if t.hasDay() {
		d.DueDay = fmtes.ISODay(t.DueDay)
		soon, over = t.DueDay.AddDate(0, 0, -soonDays), t.DueDay.AddDate(0, 0, 1)
	}
	if t.hasKm() {
		soon, over = earlier(soon, reach(t.KmLeft-soonKm, perDay, today)), earlier(over, reach(t.KmLeft, perDay, today))
	}
	if !soon.IsZero() {
		d.SoonFrom = fmtes.ISODay(soon)
	}
	if !over.IsZero() {
		d.OverFrom = fmtes.ISODay(over)
	}
	return d
}

// reach es el día en que se habrán hecho esos km; cero, si no se sabe.
func reach(km int, perDay float64, today time.Time) time.Time {
	if km <= 0 {
		return today
	}
	days := math.Ceil(float64(km) / perDay)
	if perDay <= 0 || days > 3650 {
		return time.Time{}
	}
	return today.AddDate(0, 0, int(days))
}

func earlier(a, b time.Time) time.Time {
	if a.IsZero() || !b.IsZero() && b.Before(a) {
		return b
	}
	return a
}

func vehicleOf(st *vstats, today time.Time) vehicleDTO {
	v := st.Vehicle
	d := vehicleDTO{ID: v.UID, Rev: v.Rev, Name: v.Name, Unit: v.unit(), StartKm: v.StartKm, LastKm: st.LastKm, LastKmDay: fmtes.ISODay(st.LastKmDay),
		KmPerDay: r2(st.KmPerDay), AvgL100: r1(st.AvgL100), LastL100: r1(st.LastL100), Months: []monthDTO{}, Refuels: []refuelDTO{}, Tasks: []taskDTO{}}
	for _, m := range st.Months {
		d.Months = append(d.Months, monthDTO{m.Month.Format("2006-01"), cents(m.Fuel), cents(m.Other)})
	}
	all := refuelDTOs(st)
	for i := len(all) - 1; i >= 0 && len(d.Refuels) < recentRefuels; i-- {
		d.Refuels = append(d.Refuels, all[i])
	}
	for _, t := range st.Tasks {
		d.Tasks = append(d.Tasks, taskOf(t, st.KmPerDay, today))
	}
	return d
}

func (o *operations) get(ctx context.Context, c *ops.Call, _ ops.Empty) (carOut, error) {
	svc := o.in(c)
	out := carOut{Vehicles: []vehicleDTO{}}
	all, err := svc.loadAll(ctx, c.Owner())
	if err != nil {
		return out, err
	}
	burns := false
	for _, st := range all {
		out.Vehicles = append(out.Vehicles, vehicleOf(st, svc.today()))
		burns = burns || st.Vehicle.Fuel != "electrico"
	}
	if !burns {
		return out, nil
	}
	g, err := svc.gas(ctx, c.Owner(), nil, "", cheapStations, false)
	if err != nil || len(g.Best) == 0 {
		return out, err
	}
	at := g.Prices.Updated
	if at.IsZero() {
		at = g.Prices.Fetched
	}
	out.Stations = &stationsDTO{Town: g.Settings.Municipio.Name, Fuel: productLabel(g.Product), UpdatedAt: at.UTC().Truncate(time.Second)}
	for _, x := range g.Best {
		out.Stations.Items = append(out.Stations.Items, stationDTO{x.Brand, x.Address, x.Price})
	}
	return out, nil
}

// ---- Apuntar ----

func (o *operations) addRefuel(ctx context.Context, c *ops.Call, in newRefuelIn) (out newRefuelOut, err error) {
	svc := o.in(c)
	day, err := svc.dayIn("day", in.Day)
	if err != nil {
		return out, err
	}
	if in.Km > maxOdometer {
		return out, ops.Invalid("km", "Los km no son válidos.")
	}
	vid, err := svc.store.idOf(ctx, "vehicles", c.Owner(), in.VehicleID)
	if err != nil {
		return out, err
	}
	r, err := svc.addRefuel(ctx, c.Owner(), refuelInput{VehicleID: vid, Day: day, Km: in.Km, Liters: in.Liters, Total: float64(in.TotalCents) / 100,
		Full: !in.Partial, Origin: "app"})
	if err != nil {
		return out, err
	}
	st, err := svc.load(ctx, c.Owner(), vid) // otra vez: con él, ya hay consumo
	if err != nil {
		return out, err
	}
	for i, d := range refuelDTOs(st) {
		if st.Refuels[i].ID == r.ID {
			out.Refuel = d
		}
	}
	return out, nil
}

func (o *operations) deleteRefuel(ctx context.Context, c *ops.Call, in idIn) (ops.Empty, error) {
	st := o.svc.store.in(c.Tx)
	id, err := st.idOf(ctx, "refuels", c.Owner(), in.ID)
	if err == nil {
		err = st.deleteRefuel(ctx, c.Owner(), id)
	}
	if errors.Is(err, app.ErrNotFound) {
		err = nil // ya no está, que es lo que se pedía
	}
	return ops.Empty{}, err
}

// done es el «hecho» de la web, pero se puede repetir y puede llegar tarde: lo del mismo día es
// el mismo, y uno anterior al último solo deja su gasto.
func (o *operations) done(ctx context.Context, c *ops.Call, in taskDoneIn) (out taskDoneOut, err error) {
	svc, owner := o.in(c), c.Owner()
	d := doneInput{Km: in.Km, Cost: float64(in.CostCents) / 100, Origin: "app"}
	if d.Day, err = svc.dayIn("day", in.Day); err != nil {
		return out, err
	}
	if in.NextDay != "" {
		if d.NextDay, err = fmtes.ParseDay(in.NextDay); err != nil || d.NextDay.Year() > 2200 {
			return out, ops.Invalid("next_day", "La fecha no es válida.")
		}
	}
	id, err := svc.store.idOf(ctx, "maintenance", owner, in.ID)
	if errors.Is(err, app.ErrNotFound) {
		return out, nil
	}
	if err != nil {
		return out, err
	}
	old, err := svc.store.task(ctx, owner, id)
	if err != nil {
		return out, err
	}
	st, err := svc.load(ctx, owner, old.VehicleID)
	if err != nil {
		return out, err
	}
	same := old.LastDay.Equal(d.Day)
	var paid *expense // el gasto que ya dejó
	for i, e := range st.Expenses {
		if e.TaskID == id && e.Day.Equal(d.Day) {
			paid = &st.Expenses[i]
		}
	}
	if d.Km == 0 && paid != nil {
		d.Km = paid.Km
	}
	if d.Km == 0 && same {
		d.Km = old.LastKm
	}
	t, e, err := svc.buildDone(st, old, d)
	if err != nil {
		return out, err
	}
	switch {
	case old.LastDay.After(d.Day):
		t = old
	case same: // lo que no se manda se queda, y de lo avisado no se avisa otra vez
		t.Notified = old.Notified
		if in.NextDay == "" && old.NextDay.After(d.Day) {
			t.NextDay = old.NextDay
		}
		if old.NextKm > t.LastKm {
			t.NextKm = old.NextKm
		}
	}
	if paid == nil {
		_, err = svc.store.taskDone(ctx, owner, t, e)
	} else {
		paid.Km = e.Km
		if in.CostCents != 0 {
			paid.Amount = e.Amount
		}
		if err = svc.store.updateTask(ctx, owner, t); err == nil {
			err = svc.store.updateExpense(ctx, owner, *paid)
		}
	}
	if err != nil {
		return out, err
	}
	if _, err = svc.checkDue(ctx, owner); err != nil {
		return out, err
	}
	if st, err = svc.load(ctx, owner, old.VehicleID); err != nil {
		return out, err
	}
	if now, ok := st.task(id); ok {
		dto := taskOf(now, st.KmPerDay, svc.today())
		out.Task = &dto
	}
	return out, nil
}
