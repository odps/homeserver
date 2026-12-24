package main

import (
	"bytes"
	"errors"
	"maps"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/emersion/go-vcard"
)

// Contactos en vCard, con el mismo criterio que los eventos: se guarda la
// tarjeta tal cual (con su foto y lo que traiga del móvil) y se derivan los
// campos para buscar y mostrar.

type labeled struct {
	Label string `json:"etiqueta,omitempty"`
	Value string `json:"valor"`
	Maps  string `json:"mapa,omitempty"` // direcciones: enlace a Google Maps
}

type contact struct {
	ID        int64     `json:"id"`
	Name      string    `json:"nombre"`
	Org       string    `json:"empresa,omitempty"`
	Role      string    `json:"cargo,omitempty"`
	Emails    []labeled `json:"correos,omitempty"`
	Phones    []labeled `json:"telefonos,omitempty"`
	Addresses []labeled `json:"direcciones,omitempty"`
	Birthday  string    `json:"cumpleanos,omitempty"` // 1990-05-17 o --05-17
	Notes     string    `json:"notas,omitempty"`
	Updated   time.Time `json:"-"`
}

// quoteParams pone comillas a los parámetros que las necesitan (la etiqueta
// de una dirección con «;» o «:»). El codificador de go-vcard no lo hace, y al
// volver a leer la tarjeta se perdería el campo entero.
func quoteParams(c vcard.Card) vcard.Card {
	out := make(vcard.Card, len(c))
	for k, fields := range c {
		out[k] = slices.Clone(fields)
		for i, f := range fields {
			for name, values := range f.Params {
				for j, v := range values {
					if !strings.ContainsAny(v, ";:") || strings.HasPrefix(v, `"`) {
						continue
					}
					if out[k][i] == f {
						cp := *f
						cp.Params = maps.Clone(f.Params)
						out[k][i] = &cp
					}
					l := slices.Clone(out[k][i].Params[name])
					l[j] = `"` + strings.ReplaceAll(v, `"`, "'") + `"`
					out[k][i].Params[name] = l
				}
			}
		}
	}
	return out
}

func encodeCard(c vcard.Card) (string, error) {
	var buf bytes.Buffer
	if err := vcard.NewEncoder(&buf).Encode(quoteParams(c)); err != nil {
		return "", err
	}
	return buf.String(), nil
}

func decodeCard(data string) (vcard.Card, error) {
	return vcard.NewDecoder(strings.NewReader(data)).Decode()
}

var typeNames = map[string]string{
	"home": "casa", "work": "trabajo", "cell": "móvil", "mobile": "móvil", "voice": "", "pref": "",
	"internet": "", "fax": "fax", "other": "otro", "main": "principal",
}

func label(f *vcard.Field) string {
	var out []string
	for _, t := range f.Params.Types() {
		if n, ok := typeNames[strings.ToLower(t)]; ok {
			if n != "" {
				out = append(out, n)
			}
		} else if !strings.HasPrefix(strings.ToLower(t), "x-") {
			out = append(out, strings.ToLower(t))
		}
	}
	return strings.Join(out, ", ")
}

func addressText(a *vcard.Address) string {
	if l := a.Params.Get("LABEL"); l != "" {
		return strings.Join(strings.Fields(strings.ReplaceAll(l, "\n", ", ")), " ")
	}
	var parts []string
	for _, p := range []string{a.ExtendedAddress, a.StreetAddress, strings.TrimSpace(a.PostalCode + " " + a.Locality), a.Region, a.Country} {
		if p = strings.TrimSpace(strings.ReplaceAll(p, "\n", ", ")); p != "" { // en una línea, como la edita el formulario
			parts = append(parts, p)
		}
	}
	return strings.Join(parts, ", ")
}

// mapsLink abre la dirección en Google Maps (sin clave: es un enlace normal).
func mapsLink(place string) string {
	if strings.TrimSpace(place) == "" {
		return ""
	}
	return "https://www.google.com/maps/search/?api=1&query=" + url.QueryEscape(place)
}

// routeLink abre en Google Maps la ruta hasta el destino (desde donde estés,
// si no hay origen).
func routeLink(from, to string) string {
	if strings.TrimSpace(to) == "" {
		return ""
	}
	v := url.Values{"api": {"1"}, "destination": {to}}
	if strings.TrimSpace(from) != "" {
		v.Set("origin", from)
	}
	return "https://www.google.com/maps/dir/?" + v.Encode()
}

func cardName(c vcard.Card) string {
	if fn := strings.TrimSpace(c.PreferredValue(vcard.FieldFormattedName)); fn != "" {
		return fn
	}
	if n := c.Name(); n != nil {
		return strings.TrimSpace(strings.Join(strings.Fields(n.GivenName+" "+n.AdditionalName+" "+n.FamilyName), " "))
	}
	if org := c.Value(vcard.FieldOrganization); org != "" {
		return strings.ReplaceAll(org, ";", " ")
	}
	return c.Value(vcard.FieldEmail)
}

func viewContact(id int64, c vcard.Card) contact {
	out := contact{ID: id, Name: cardName(c), Role: c.Value(vcard.FieldTitle), Notes: c.Value(vcard.FieldNote)}
	out.Org = strings.Trim(strings.ReplaceAll(c.Value(vcard.FieldOrganization), ";", ", "), ", ")
	for _, f := range c[vcard.FieldEmail] {
		out.Emails = append(out.Emails, labeled{Label: label(f), Value: f.Value})
	}
	for _, f := range c[vcard.FieldTelephone] {
		out.Phones = append(out.Phones, labeled{Label: label(f), Value: strings.TrimPrefix(f.Value, "tel:")})
	}
	for _, a := range c.Addresses() {
		if t := addressText(a); t != "" {
			out.Addresses = append(out.Addresses, labeled{Label: label(a.Field), Value: t, Maps: mapsLink(t)})
		}
	}
	out.Birthday = normalBirthday(c.Value(vcard.FieldBirthday))
	return out
}

// normalBirthday deja el cumpleaños como 1990-05-17 o --05-17 (sin año).
func normalBirthday(v string) string {
	v = strings.TrimSpace(v)
	if v == "" {
		return ""
	}
	if i := strings.IndexAny(v, "T"); i > 0 {
		v = v[:i]
	}
	if strings.HasPrefix(v, "--") {
		v = strings.TrimPrefix(v, "--")
		v = strings.ReplaceAll(v, "-", "")
		if len(v) == 4 {
			return "--" + v[:2] + "-" + v[2:]
		}
		return ""
	}
	v = strings.ReplaceAll(v, "-", "")
	if len(v) == 8 {
		return v[:4] + "-" + v[4:6] + "-" + v[6:]
	}
	return ""
}

// birthdayKey es MM-DD, para buscar los cumpleaños de un día.
func birthdayKey(b string) string {
	if len(b) >= 5 {
		return b[len(b)-5:]
	}
	return ""
}

func contactSearch(c contact) string {
	parts := []string{c.Name, c.Org, c.Role, c.Notes}
	for _, l := range [][]labeled{c.Emails, c.Phones, c.Addresses} {
		for _, v := range l {
			parts = append(parts, v.Value, strings.ReplaceAll(v.Value, " ", ""))
		}
	}
	// Se busca por huellas de palabras (enteras o por su comienzo): el
	// teléfono va también en cifras seguidas y sin el prefijo del país.
	for _, v := range c.Phones {
		d := strings.Map(func(r rune) rune {
			if r >= '0' && r <= '9' {
				return r
			}
			return -1
		}, v.Value)
		parts = append(parts, d)
		if len(d) > 9 {
			parts = append(parts, d[len(d)-9:])
		}
	}
	return fold(strings.Join(parts, " "))
}

// contactInput son los datos que se cambian desde la app o el asistente; lo
// demás de la tarjeta (foto, etiquetas, campos del móvil) se conserva, y lo que
// llega igual que se enseña no se reescribe. Las listas nil no se tocan;
// vacías, se borran.
type contactInput struct {
	Name      *string
	Org       *string
	Role      *string
	Emails    []string
	Phones    []string
	Addresses []string
	Birthday  *string
	Notes     *string
}

func newCard() vcard.Card {
	c := vcard.Card{}
	c.SetValue(vcard.FieldVersion, "3.0")
	c.SetValue(vcard.FieldUID, newUID())
	c.SetValue(vcard.FieldProductID, prodID)
	return c
}

func applyContact(c vcard.Card, in contactInput, now time.Time) error {
	cur := viewContact(0, c)
	if in.Name != nil {
		name := oneSpace(*in.Name)
		if name == "" {
			return errors.New("falta el nombre")
		}
		// El nombre por partes (segundo nombre, tratamiento) solo se rehace si
		// ha cambiado.
		if name != oneSpace(cur.Name) || c.Value(vcard.FieldFormattedName) == "" {
			if f := c.Preferred(vcard.FieldFormattedName); f != nil {
				f.Value = name
			} else {
				c.SetValue(vcard.FieldFormattedName, name)
			}
			if name != oneSpace(cur.Name) || c.Name() == nil {
				given, family, _ := strings.Cut(name, " ")
				c.SetName(&vcard.Name{GivenName: given, FamilyName: family})
			}
		}
	}
	if strings.TrimSpace(c.Value(vcard.FieldFormattedName)) == "" {
		return errors.New("falta el nombre")
	}
	set := func(field string, v *string, shown string) {
		if v == nil {
			return
		}
		if s := cleanText(*v); s != cleanText(shown) {
			setFirst(c, field, s)
		}
	}
	set(vcard.FieldOrganization, in.Org, cur.Org)
	set(vcard.FieldTitle, in.Role, cur.Role)
	set(vcard.FieldNote, in.Notes, cur.Notes)
	if in.Birthday != nil && strings.TrimSpace(*in.Birthday) != cur.Birthday {
		b := normalBirthday(*in.Birthday)
		if strings.TrimSpace(*in.Birthday) != "" && b == "" {
			return errors.New("cumpleaños no válido: usa 1990-05-17 o --05-17")
		}
		if b == "" {
			delete(c, vcard.FieldBirthday)
		} else if b != cur.Birthday {
			c.SetValue(vcard.FieldBirthday, b)
		}
	}
	setList(c, vcard.FieldEmail, in.Emails, func(f *vcard.Field) string { return f.Value },
		func(f *vcard.Field, v string) { f.Value = v })
	setList(c, vcard.FieldTelephone, in.Phones, func(f *vcard.Field) string { return strings.TrimPrefix(f.Value, "tel:") },
		func(f *vcard.Field, v string) {
			if strings.HasPrefix(f.Value, "tel:") {
				v = "tel:" + v
			}
			f.Value = v
		})
	setList(c, vcard.FieldAddress, in.Addresses, func(f *vcard.Field) string { return addressText(addressOf(f)) },
		func(f *vcard.Field, v string) {
			delete(f.Params, "LABEL") // era el texto de la dirección vieja
			f.Value = ";;" + strings.ReplaceAll(v, ";", ",") + ";;;;"
		})
	c.SetRevision(now.UTC())
	return nil
}

func oneSpace(s string) string { return strings.Join(strings.Fields(s), " ") }

func addressOf(f *vcard.Field) *vcard.Address {
	return vcard.Card{vcard.FieldAddress: {f}}.Address()
}

// setFirst cambia el primer valor de un campo (el que se enseña) y deja sus
// parámetros y los demás valores; vacío, lo quita.
func setFirst(c vcard.Card, field, v string) {
	l := c[field]
	switch {
	case v == "" && len(l) <= 1:
		delete(c, field)
	case v == "":
		c[field] = l[1:]
	case len(l) == 0:
		c.SetValue(field, v)
	default:
		l[0].Value = v
	}
}

// setList deja una lista de la tarjeta (correos, teléfonos, direcciones) como
// dice values, en ese orden. Los que siguen conservan su campo tal cual (tipo,
// preferido, etiqueta propia); si hay tantos como antes, el que no coincide es
// el de su sitio corregido y conserva también el tipo.
func setList(c vcard.Card, field string, values []string, shown func(*vcard.Field) string, change func(*vcard.Field, string)) {
	if values == nil {
		return
	}
	var want []string
	for _, v := range values {
		if v = oneSpace(v); v != "" {
			want = append(want, v)
		}
	}
	var old, out []*vcard.Field
	for _, f := range c[field] {
		if oneSpace(shown(f)) == "" {
			out = append(out, f) // no se enseña: no se ha podido quitar
		} else {
			old = append(old, f)
		}
	}
	used := make([]bool, len(old))
	got := make([]*vcard.Field, len(want))
	for i, v := range want {
		for j, f := range old {
			if !used[j] && oneSpace(shown(f)) == v {
				got[i], used[j] = f, true
				break
			}
		}
	}
	for i, v := range want {
		if got[i] != nil {
			continue
		}
		if len(want) == len(old) && !used[i] {
			got[i], used[i] = old[i], true
		} else {
			got[i] = &vcard.Field{Params: vcard.Params{}}
		}
		change(got[i], v)
	}
	if out = append(got, out...); len(out) == 0 {
		delete(c, field)
	} else {
		c[field] = out
	}
}
