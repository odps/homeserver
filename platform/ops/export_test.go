package ops

import (
	"reflect"

	"homeserver/platform/app"
)

// Lo que miran los tests, que van en otro paquete: apptest usa este.

const (
	MaxKeys   = maxKeys
	KeepKeys  = keepKeys
	MaxAsk    = maxAsk
	MaxCents  = maxCents
	AgentSize = agentLimit
)

var (
	EtagMatches = etagMatches
	Canonical   = canonical
	TrimKeys    = trimKeys
	Statuses    = statuses
)

// SetVersion hace como que el programa se ha actualizado.
func (r *Registry) SetVersion(v string) { r.version = v }

// ParseSince lee un since y lo vuelve a escribir.
func ParseSince(s string) (string, error) {
	x, err := parseSince(s)
	return x.String(), err
}

// ReadBody lee un cuerpo como la entrada de una operación, y dice cómo queda.
func ReadBody[In any](body []byte, agent bool) (in In, raw []byte, err error) {
	raw, err = shapeOf(typeOf[In]()).read(body, &in, agent)
	return in, raw, err
}

// ForAgent escribe un resultado como lo ve el modelo.
func ForAgent[Out any](v Out) (string, error) {
	b, err := encode(v)
	if err == nil {
		b, err = shapeOf(typeOf[Out]()).forAgent(b)
	}
	return string(b), err
}

func typeOf[T any]() reflect.Type { return reflect.TypeFor[T]() }

// CallFor es una llamada como las del motor, sin transacción.
func CallFor(r *Registry, user, op string) *Call {
	return &Call{Who: app.Identity{User: user}, reg: r, op: op}
}
