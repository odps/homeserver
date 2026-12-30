package compra

import (
	"context"
	"errors"
	"math"
	"unicode/utf8"

	"homeserver/platform/app"
	"homeserver/platform/fmtes"
	"homeserver/platform/ops"
)

// Lo que usa la app del móvil (platform/ops), también sin cobertura: apunta lo que hace la
// persona y lo manda cuando puede, quizá horas después. Sin tools: el asistente tiene las
// suyas (mcp.go).

const (
	maxIDs     = maxItems // en una petición: la lista entera
	maxDaysAgo = 30       // cuánto puede tardar en llegar una compra terminada
)

type itemDTO struct {
	ID      string `json:"id"`
	Rev     int64  `json:"rev"`
	Name    string `json:"name"`
	Qty     string `json:"qty,omitempty"`
	Note    string `json:"note,omitempty"`
	Section string `json:"section" jsonschema:"la key de una de sections"`
	Done    bool   `json:"done"`
	By      string `json:"by,omitempty" jsonschema:"quién la puso, si no fue la persona: Talia o la receta"`
}

func dtoOf(it item) itemDTO {
	return itemDTO{it.UID, it.Rev, it.Name, it.Qty, it.Note, it.Section, it.Done, it.by()}
}

type (
	sectionDTO struct {
		Key   string `json:"key"`
		Label string `json:"label"`
	}
	runningDTO struct {
		Name      string `json:"name"`
		EveryDays int    `json:"every_days" jsonschema:"cada cuántos días la compra"`
		SinceDays int    `json:"since_days" jsonschema:"hace cuántos que la compró"`
	}
	usualDTO struct {
		Name  string `json:"name"`
		Times int    `json:"times" jsonschema:"cuántas veces la ha comprado"`
	}
	getOut struct {
		Items    []itemDTO    `json:"items" jsonschema:"en el orden en que se añadieron"`
		Sections []sectionDTO `json:"sections" jsonschema:"todas, en el orden de la persona"`
		Running  []runningDTO `json:"running" jsonschema:"lo que se le estará acabando"`
		Usual    []usualDTO   `json:"usual" jsonschema:"lo de siempre"`
	}
	addItemIn struct {
		Text string `json:"text,omitempty" jsonschema:"«leche, 2 kg de patatas y pan»: el servidor separa las cosas. 2000 letras y 50 cosas como mucho"`
		Name string `json:"name,omitempty" jsonschema:"en vez de text, una sola cosa tal cual (una sugerencia)"`
		Done bool   `json:"done,omitzero" jsonschema:"dejarlo todo tachado: se apuntó y se tachó sin cobertura"`
	}
	addedDTO struct {
		Item   itemDTO  `json:"item"`
		Result string   `json:"result" jsonschema:"added (nueva), merged (ya estaba: se ha juntado la cantidad) o already (ya estaba)"`
		Lost   *lostDTO `json:"lost,omitempty" jsonschema:"lo que se escribió y no se ha guardado, porque ya estaba con otra cantidad u otra nota"`
	}
	lostDTO struct {
		Qty  string `json:"qty,omitempty"`
		Note string `json:"note,omitempty"`
	}
	addItemOut struct {
		Added []addedDTO `json:"added"`
	}
	markItemsIn struct {
		IDs  []string `json:"ids" jsonschema:"400 como mucho; los que ya no están se ignoran"`
		Done bool     `json:"done" jsonschema:"cómo quedan"`
	}
	updateItemIn struct {
		ID      string `json:"id"`
		Name    string `json:"name"`
		Qty     string `json:"qty,omitempty"`
		Note    string `json:"note,omitempty"`
		Section string `json:"section"`
		ops.IfRev
	}
	updateItemOut struct {
		Item itemDTO `json:"item"`
	}
	deleteItemIn struct {
		ID string `json:"id"`
		ops.IfRev
	}
	finishListIn struct {
		IDs []string `json:"ids" jsonschema:"las compradas, 400 como mucho: estas y ninguna otra. Las que ya no están se ignoran"`
		Day string   `json:"day" jsonschema:"el día en que se compró, AAAA-MM-DD; si es futuro o de hace más de 30 días, cuenta el límite"`
	}
	finishListOut struct {
		Count int `json:"count"`
	}
)

// results: cómo se llama fuera lo que pasó con cada cosa.
var results = map[string]string{addNew: "added", addMerged: "merged", addDup: "already"}

type operations struct{ svc *service }

// describe da el OpenAPI, sin base de datos ni nada en marcha.
func describe() ([]byte, error) {
	return newOps(&app.Env{Name: "compra", Title: "Compra"}, &service{}).OpenAPI()
}

func newOps(env *app.Env, svc *service) *ops.Registry {
	const id = "019b5a60-3f1c-7d2a-8a51-0c9f6e2b7d14"
	r := ops.New(env, svc.now, nil)
	o := &operations{svc}
	ops.AddEntity(r, "item", func(ctx context.Context, c *ops.Call, ids []string) (map[string]itemDTO, error) {
		list, err := o.svc.store.in(c).byUID(ctx, c.Owner(), ids)
		out := map[string]itemDTO{}
		for _, it := range list {
			out[it.UID] = dtoOf(it)
		}
		return out, err
	})
	// Live: el orden de las secciones y lo comprado no salen en changes.
	ops.Add(r, ops.Op[ops.Empty, getOut]{ID: "list.get", Title: "Ver la lista", Kind: ops.Query, Live: true,
		Doc: "La lista entera, con las secciones y las sugerencias", Handle: o.list})
	ops.Add(r, ops.Op[addItemIn, addItemOut]{ID: "item.add", Title: "Añadir a la lista", Kind: ops.Command,
		Doc:     "Añade lo que dice un texto. Lo que ya está sin tachar no se repite: se junta la cantidad si se puede, y si no, se dice en lost",
		Example: addItemIn{Text: "Leche, 2 kg de patatas y pan"}, Handle: o.add})
	ops.Add(r, ops.Op[markItemsIn, ops.Empty]{ID: "item.mark", Title: "Tachar o destachar", Kind: ops.Command,
		Doc: "Deja así esas cosas", Example: markItemsIn{[]string{id}, true}, Handle: o.mark})
	ops.Add(r, ops.Op[updateItemIn, updateItemOut]{ID: "item.update", Title: "Cambiar una cosa", Kind: ops.Command,
		Doc:     "Cambia el nombre, la cantidad, la nota y la sección. La sección elegida se recuerda para la próxima vez",
		Example: updateItemIn{ID: id, Name: "Patatas", Qty: "2 kg", Note: "Para cocer", Section: "fruta"}, Handle: o.update})
	ops.Add(r, ops.Op[deleteItemIn, ops.Empty]{ID: "item.delete", Title: "Quitar una cosa", Kind: ops.Destructive,
		Doc: "La quita de la lista sin comprarla: no pasa al historial", Example: deleteItemIn{ID: id}, Handle: o.remove})
	ops.Add(r, ops.Op[finishListIn, finishListOut]{ID: "list.finish", Title: "Terminar la compra", Kind: ops.Command,
		Doc:     "Pasa al historial y quita de la lista exactamente esas cosas, estén o no tachadas",
		Example: finishListIn{[]string{id}, "2026-11-03"}, Handle: o.finish})
	return r
}

// in es el servicio dentro de la operación, con su transacción.
func (o *operations) in(c *ops.Call) *service {
	svc := *o.svc
	svc.store = svc.store.in(c)
	return &svc
}

func (o *operations) list(ctx context.Context, c *ops.Call, _ ops.Empty) (out getOut, err error) {
	svc := o.in(c)
	list, err := svc.store.items(ctx, c.Owner())
	if err != nil {
		return out, err
	}
	order, err := svc.store.order(ctx, c.Owner())
	if err != nil {
		return out, err
	}
	running, usual, err := svc.suggestions(ctx, c.Owner(), list)
	if err != nil {
		return out, err
	}
	for _, it := range list {
		out.Items = append(out.Items, dtoOf(it))
	}
	for _, k := range order {
		out.Sections = append(out.Sections, sectionDTO{k, sectionLabel(k)})
	}
	for _, s := range running {
		out.Running = append(out.Running, runningDTO{s.Name, int(math.Round(s.AvgDays)), s.Since})
	}
	for _, s := range usual {
		out.Usual = append(out.Usual, usualDTO{s.Name, s.Times})
	}
	return out, nil
}

func (o *operations) add(ctx context.Context, c *ops.Call, in addItemIn) (out addItemOut, err error) {
	svc := o.in(c)
	var res []addResult
	switch {
	case in.Text != "" && in.Name != "":
		return out, ops.Invalid("name", "Va «text» o «name», no los dos.")
	// La web corta lo que no cabe y se ve al momento. Lo de la app se apuntó hace rato: cortarlo
	// sería perderlo sin decirlo.
	case utf8.RuneCountInString(in.Name) > maxName:
		return out, ops.Invalid("name", "El nombre es demasiado largo: 80 letras como mucho.")
	case in.Name != "":
		res, err = svc.addName(ctx, c.Owner(), in.Name, sourceWeb)
	case utf8.RuneCountInString(in.Text) > maxAddText || len(parseAll(in.Text)) > maxParts:
		return out, ops.Invalid("text", "Es demasiado de una vez: 50 cosas y 2000 letras como mucho.")
	default:
		if why := tooMuch(in.Text); why != "" {
			return out, ops.Invalid("text", why)
		}
		res, err = svc.addText(ctx, c.Owner(), in.Text, sourceWeb)
	}
	switch {
	case errors.Is(err, errNothing):
		return out, errorsText["vacio"]
	case errors.Is(err, errFull):
		return out, errorsText["llena"]
	case err != nil:
		return out, err
	}
	ids := make([]string, len(res))
	for i, x := range res {
		ids[i] = x.Item.UID
	}
	if in.Done {
		if err := svc.store.mark(ctx, c.Owner(), ids, true); err != nil {
			return out, err
		}
	}
	// Se leen otra vez: tachar cambia el rev, y «leche, 2 leches» son dos resultados de la
	// misma cosa.
	list, err := svc.store.byUID(ctx, c.Owner(), ids)
	if err != nil {
		return out, err
	}
	now := map[string]item{}
	for _, it := range list {
		now[it.UID] = it
	}
	for _, x := range res {
		a := addedDTO{Item: dtoOf(now[x.Item.UID]), Result: results[x.Result]}
		if x.LostQty != "" || x.LostNote != "" {
			a.Lost = &lostDTO{x.LostQty, x.LostNote}
		}
		out.Added = append(out.Added, a)
	}
	return out, nil
}

func checkIDs(ids []string) error {
	if len(ids) > maxIDs {
		return ops.Invalid("ids", "Son demasiadas cosas: 400 como mucho.")
	}
	return nil
}

func (o *operations) mark(ctx context.Context, c *ops.Call, in markItemsIn) (ops.Empty, error) {
	if err := checkIDs(in.IDs); err != nil {
		return ops.Empty{}, err
	}
	return ops.Empty{}, o.in(c).store.mark(ctx, c.Owner(), in.IDs, in.Done)
}

func (o *operations) one(ctx context.Context, c *ops.Call, uid string) (item, error) {
	list, err := o.in(c).store.byUID(ctx, c.Owner(), []string{uid})
	if err != nil {
		return item{}, err
	}
	if len(list) == 0 {
		return item{}, app.ErrNotFound
	}
	return list[0], nil
}

// update y remove aceptan if_rev, pero no hace falta: la app no lo manda, porque edita sin
// cobertura sobre algo que ella misma ha tachado, y gana lo último que diga la persona.
func (o *operations) update(ctx context.Context, c *ops.Call, in updateItemIn) (out updateItemOut, err error) {
	d, err := cleanItem(in.Name, in.Qty, in.Note, in.Section)
	if err != nil {
		return out, err
	}
	it, err := o.one(ctx, c, in.ID)
	if err == nil {
		err = in.Check(it.Rev, dtoOf(it))
	}
	if err == nil {
		err = o.in(c).store.update(ctx, c.Owner(), it.ID, d.Name, d.Qty, d.Note, d.Section, c.Now)
	}
	if err == nil {
		it, err = o.one(ctx, c, in.ID)
	}
	return updateItemOut{dtoOf(it)}, err
}

func (o *operations) remove(ctx context.Context, c *ops.Call, in deleteItemIn) (ops.Empty, error) {
	it, err := o.one(ctx, c, in.ID)
	if err == nil {
		err = in.Check(it.Rev, dtoOf(it))
	}
	if err == nil {
		err = o.in(c).store.remove(ctx, c.Owner(), it.ID)
	}
	return ops.Empty{}, err
}

func (o *operations) finish(ctx context.Context, c *ops.Call, in finishListIn) (out finishListOut, err error) {
	if err := checkIDs(in.IDs); err != nil {
		return out, err
	}
	day, err := fmtes.ParseDay(in.Day)
	if err != nil {
		return out, ops.Invalid("day", "La fecha va como AAAA-MM-DD.")
	}
	// El reloj del móvil puede ir mal, y eso no es motivo para perder la compra.
	today := fmtes.Day(c.Now)
	if first := today.AddDate(0, 0, -maxDaysAgo); day.Before(first) {
		day = first
	} else if day.After(today) {
		day = today
	}
	out.Count, err = o.in(c).store.finishThese(ctx, c.Owner(), in.IDs, day)
	return out, err
}
