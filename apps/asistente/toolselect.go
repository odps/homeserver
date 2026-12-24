package main

import (
	"cmp"
	"regexp"
	"slices"
	"sort"
	"strings"

	"homeserver/platform/seal"
)

// maxTools es el máximo de herramientas por petición: Azure OpenAI (y la API
// de OpenAI) rechazan más de 128 con un 400.
const maxTools = 128

// appWords son palabras (sin tildes, en minúsculas; valen como comienzo de
// palabra) que hacen pensar en una app. El nombre de la app y el comienzo del
// nombre de sus herramientas («pelis_lista» → «pelis») cuentan también.
var appWords = map[string][]string{
	"agenda":   {"agenda", "evento", "cita", "reunion", "calendario", "tarea", "recuerda", "recordatorio", "avisa", "correo", "email", "mail", "contacto", "telefono", "cumple", "rutina", "hoy", "manana", "semana", "lunes", "martes", "miercoles", "jueves", "viernes", "sabado", "domingo", "resumen", "hueco", "envio", "paquete", "pedido"},
	"entreno":  {"entreno", "entrena", "gimnasio", "gym", "ejercicio", "press", "sentadilla", "peso", "kg", "rir", "cardio", "correr", "comida", "comido", "cena", "desayuno", "almuerzo", "kcal", "caloria", "proteina", "macros", "medida", "nutricion", "progres", "analisis", "volumen", "1rm", "plan"},
	"compra":   {"compra", "lista", "super", "mercadona", "leche", "huevos", "pan", "comprar"},
	"papeles":  {"papeles", "documento", "dni", "pasaporte", "carne", "nie", "tie", "itv", "seguro", "garantia", "contrato", "caduca", "vence", "renovar"},
	"libros":   {"libro", "leyendo", "novela", "autor", "capitulo", "comic", "manga", "manhwa", "biblioteca", "isbn"},
	"noticias": {"noticia", "titular", "prensa", "periodico", "actualidad"},
	"cartera":  {"cartera", "accion", "acciones", "etf", "fondo", "cripto", "bitcoin", "btc", "eth", "kraken", "binance", "degiro", "inversion", "cotiza", "bolsa"},
	"gastos":   {"gasto", "gastado", "gaste", "pague", "pagado", "ingreso", "cobro", "suscripcion", "presupuesto", "dinero", "euros", "nomina", "factura"},
	"casa":     {"casa", "luz", "electricidad", "kwh", "pvpc", "lavadora", "mantenimiento", "caldera", "filtro", "contador", "lectura", "agua", "gas", "consumo"},
	"coche":    {"coche", "vehiculo", "gasolina", "gasoil", "diesel", "repost", "gasolinera", "litros", "km", "kilometros", "taller", "aceite", "neumatico", "itv"},
	"habitos":  {"habito", "racha", "diario", "animo", "energia", "dormido", "sueno", "medita", "vasos", "hecho"},
	"leer":     {"leer", "articulo", "enlace", "link", "http", "https", "www", "guarda"},
	"series":   {"serie", "episodio", "temporada", "capitulo", "peli", "pelicula", "juego", "juegos", "estreno", "netflix", "hbo", "visto", "ver"},
	// Dossier: la búsqueda de empleo, el currículum, el perfil y sus ajustes.
	"dossier": {"dossier", "curriculum", "cv", "perfil", "empleo", "trabajo", "candidatura", "oferta", "vacante", "entrevista", "linkedin", "salario", "sueldo", "puesto", "experiencia", "aptitud", "habilidad", "certificac", "portafolio", "preaviso", "reclutador", "recruiter", "headhunter", "portal"},
}

// appOrder es el orden de las apps, de más a menos usada: en él van sus
// herramientas al modelo y, si no caben todas y no hay pistas, se reparte el
// sitio. Dossier va la última por tamaño, no por uso: con sus casi 50
// herramientas dejaría fuera a media docena de apps, y sin ella caben las demás.
// Entra en cuanto se la nombra (appWords).
var appOrder = []string{"noticias", "libros", "entreno", "agenda", "cartera", "papeles", "compra", "casa", "habitos", "series", "coche", "leer", "gastos", "dossier"}

func appRank(app string) int {
	if i := slices.Index(appOrder, app); i >= 0 {
		return i
	}
	return len(appOrder)
}

// sortTools pone las herramientas en un orden fijo: las propias, y las de cada
// app juntas según appOrder y por nombre. El proveedor las lee antes que las
// instrucciones: si bailan de un mensaje a otro, no reutiliza nada.
func sortTools(tools []tool) []tool {
	slices.SortStableFunc(tools, func(a, b tool) int {
		if (a.app == "") != (b.app == "") {
			if a.app == "" {
				return -1
			}
			return 1
		}
		return cmp.Or(cmp.Compare(appRank(a.app), appRank(b.app)), cmp.Compare(a.app, b.app),
			cmp.Compare(a.def.Function.Name, b.def.Function.Name))
	})
	return tools
}

// verbPrefixes son comienzos de herramientas en inglés que no dicen de qué
// app son (las de Dossier de upstream: «list_applications», «get_profile»…)
// y que, como claves, harían que «lista» o «seta» trajeran la app.
var verbPrefixes = map[string]bool{"get": true, "list": true, "set": true, "save": true, "search": true, "more": true, "update": true, "draft": true, "check": true, "add": true, "delete": true}

var reUsedTools = regexp.MustCompile(`\[Herramientas:([^\]\n]*)\]`)

// pickTools deja como mucho maxTools herramientas: todas las propias del
// asistente y, de las apps, primero las que pegan con lo que se habla (el
// mensaje, los últimos de la persona y las herramientas usadas hace poco) y
// luego las demás por orden, siempre la app entera o nada. Con pocas
// herramientas, todas. Las que quedan siguen en el orden en que venían.
func pickTools(tools []tool, text string, recent []string) []tool {
	if len(tools) <= maxTools {
		return tools
	}
	byApp := map[string][]tool{}
	keep := map[string]bool{"": true}
	total := 0
	var apps []string
	for _, t := range tools {
		if t.app == "" {
			total++
			continue
		}
		if _, ok := byApp[t.app]; !ok {
			apps = append(apps, t.app)
		}
		byApp[t.app] = append(byApp[t.app], t)
	}
	score := map[string]int{}
	words := seal.Words(text)
	var older []string
	for _, r := range recent {
		older = append(older, seal.Words(reUsedTools.ReplaceAllString(r, ""))...)
	}
	for _, app := range apps {
		keys := append([]string{app}, appWords[app]...)
		for _, t := range byApp[app] {
			if p, _, ok := strings.Cut(t.def.Function.Name, "_"); ok && len(p) >= 3 && !verbPrefixes[p] {
				keys = append(keys, p)
			}
		}
		score[app] = 3*matches(words, keys) + matches(older, keys)
	}
	// Lo usado en los últimos turnos sigue a mano para «bórralo», «cámbialo»…
	for _, r := range recent {
		for _, m := range reUsedTools.FindAllStringSubmatch(r, -1) {
			for _, name := range strings.Split(m[1], ",") {
				name = strings.TrimSpace(name)
				for _, app := range apps {
					if slices.ContainsFunc(byApp[app], func(t tool) bool { return t.def.Function.Name == name }) {
						score[app] += 2
					}
				}
			}
		}
	}
	sort.SliceStable(apps, func(i, j int) bool {
		if score[apps[i]] != score[apps[j]] {
			return score[apps[i]] > score[apps[j]]
		}
		return appRank(apps[i]) < appRank(apps[j])
	})
	for _, app := range apps {
		if total+len(byApp[app]) <= maxTools {
			keep[app] = true
			total += len(byApp[app])
		}
	}
	out := make([]tool, 0, total)
	for _, t := range tools {
		if keep[t.app] {
			out = append(out, t)
		}
	}
	return out
}

// matches cuenta las palabras que empiezan por alguna clave.
func matches(words, keys []string) int {
	n := 0
	for _, w := range words {
		for _, k := range keys {
			if strings.HasPrefix(w, k) {
				n++
				break
			}
		}
	}
	return n
}
