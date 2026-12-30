package entreno

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// Lo que no vale se dice en su campo, también cuando lo que falla es el rango.
func TestWebErrorsInTheirField(t *testing.T) {
	e := newWebEnv(t)
	for _, c := range []struct{ path, form, field string }{
		{"/cardio", "tipo=correr&duracion=30&pulso=999", "pulso"},
		{"/cardio", "tipo=correr&duracion=30&distancia=x", "distancia"},
		{"/cardio", "tipo=correr&duracion=nada", "duracion"},
		{"/cuerpo/dia", "peso=78&m_cintura=900", "m_cintura"},
		{"/cuerpo/dia", "peso=78&grasa=x", "grasa"},
		{"/nutricion/objetivos", "kcal=2400&grasa=5000", "grasa"},
		{"/nutricion/objetivos", "kcal=x", "kcal"},
		{"/nutricion/alimento/nuevo", "nombre=Yogur&base=g&kcal=100&racion=9000", "racion"},
		{"/nutricion/alimento/nuevo", "nombre=&base=g&kcal=100", "nombre"},
	} {
		f, err := url.ParseQuery(c.form)
		if err != nil {
			t.Fatal(err)
		}
		code, _, body := e.post(c.path, "ana", f)
		if code != http.StatusOK || strings.Count(body, `id="mal-`+c.field+`"`) != 1 || strings.Count(body, `aria-describedby="mal-`+c.field+`"`) != 1 {
			t.Errorf("%s %s: %d, sin el error en %s", c.path, c.form, code, c.field)
		}
	}
}
