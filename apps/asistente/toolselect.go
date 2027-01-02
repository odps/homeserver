package asistente

import (
	"cmp"
	"slices"
	"strings"

	"homeserver/platform/seal"
)

// maxTools es el máximo de herramientas por petición: Azure OpenAI (y la API
// de OpenAI) rechazan más de 128 con un 400.
const maxTools = 128

// Las herramientas de una app van juntas o no van. Para elegir, Agenda son dos grupos (su
// correo pesa tanto como ella) y las propias de lugares, tiempo y transporte, otro. Es solo
// eso: de tool.app dependen los permisos y los enlaces a la web, y no cambia.
const (
	grupoCorreo  = "correo"
	grupoLugares = "lugares"
)

var deLugares = map[string]bool{"lugares_cerca": true, "mi_ubicacion": true, "como_llegar": true, "tiempo": true,
	"bus_llegadas": true, "metro_llegadas": true, "paradas_cerca": true}

func grupoDe(t tool) string {
	name := t.def.Function.Name
	if t.app == "" {
		if deLugares[name] {
			return grupoLugares
		}
		return ""
	}
	if t.app == "agenda" {
		if p, _, _ := strings.Cut(name, "_"); p == "correo" || p == "contactos" || p == "envios" {
			return grupoCorreo
		}
	}
	return t.app
}

// appWords son palabras (sin tildes, en minúsculas; valen como comienzo de
// palabra) que hacen pensar en un grupo. El nombre de la app y el comienzo del
// nombre de sus herramientas («pelis_lista» → «pelis») cuentan también.
var appWords = map[string][]string{
	"agenda":     {"agenda", "evento", "cita", "reunion", "calendario", "tarea", "recuerdame", "recordatorio", "avisa", "cumple", "rutina", "hoy", "manana", "semana", "lunes", "martes", "miercoles", "jueves", "viernes", "sabado", "domingo", "finde", "resumen", "hueco", "libre", "quedar", "quedado", "dentista", "medico"},
	grupoCorreo:  {"correo", "email", "mail", "gmail", "bandeja", "remitente", "contacto", "telefono", "direccion", "llamar", "envio", "paquete", "pedido"},
	grupoLugares: {"cerca", "ubicacion", "llue", "llov", "lluv", "tiempo", "temperatura", "calor", "frio", "paraguas", "bus", "autobus", "metro", "tranvia", "parada", "farmacia", "restaurante", "llegar"},
	"entreno":    {"entreno", "entrena", "gimnasio", "gym", "ejercicio", "press", "sentadilla", "peso", "kg", "rir", "cardio", "correr", "corrido", "comi", "huevo", "arroz", "cena", "desayuno", "almuerzo", "kcal", "caloria", "proteina", "macros", "medida", "nutricion", "progres", "analisis", "volumen", "1rm", "plan", "molest", "duele"},
	"compra":     {"compra", "lista", "super", "mercadona", "leche", "huevos", "pan", "comprar"},
	"papeles":    {"papeles", "documento", "dni", "pasaporte", "carne", "nie", "tie", "itv", "seguro", "garantia", "contrato", "caduca", "vence", "renovar"},
	"libros":     {"libro", "leyendo", "novela", "autor", "capitulo", "comic", "manga", "manhwa", "biblioteca", "isbn"},
	"noticias":   {"noticia", "titular", "prensa", "periodico", "actualidad"},
	"cartera":    {"cartera", "accion", "acciones", "etf", "fondo", "cripto", "bitcoin", "btc", "eth", "kraken", "binance", "degiro", "inversion", "cotiza", "bolsa"},
	"gastos":     {"gast", "pague", "pagado", "pagar", "costado", "cobrado", "gasolina", "ingreso", "cobro", "suscripcion", "presupuesto", "dinero", "euros", "nomina", "factura"},
	"casa":       {"casa", "luz", "electricidad", "kwh", "pvpc", "lavadora", "mantenimiento", "caldera", "filtro", "contador", "lectura", "agua", "gas", "consumo"},
	"coche":      {"coche", "vehiculo", "gasolina", "gasoil", "diesel", "repost", "gasolinera", "litros", "km", "kilometros", "taller", "aceite", "neumatico", "itv"},
	"habitos":    {"habito", "racha", "diario", "animo", "energia", "dormido", "sueno", "medita", "vasos", "hecho"},
	"leer":       {"leer", "articulo", "enlace", "link", "http", "https", "www", "guarda"},
	"series":     {"serie", "episodio", "temporada", "capitulo", "peli", "pelicula", "juego", "juegos", "estreno", "netflix", "hbo", "visto", "ver"},
	"hilo":       {"hilo", "madriguera", "puerta", "leido", "repaso"},
	// Dossier: la búsqueda de empleo, el currículum, el perfil y sus ajustes.
	"dossier": {"dossier", "curriculum", "cv", "perfil", "empleo", "trabajo", "candidatura", "oferta", "vacante", "entrevista", "linkedin", "salario", "sueldo", "puesto", "experiencia", "aptitud", "habilidad", "certificac", "portafolio", "preaviso", "reclutador", "recruiter", "headhunter", "portal"},
}

// appOrder es el orden de los grupos, de más a menos usado: en él van al modelo cuando caben
// todos, y desempata cuando un mensaje nombra varios.
var appOrder = []string{"noticias", "libros", "entreno", "agenda", grupoCorreo, grupoLugares, "cartera", "papeles", "compra", "gastos", "casa", "habitos", "series", "coche", "leer", "hilo", "dossier"}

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

var reUsedTools = lazyRe(`\[Herramientas:([^\]\n]*)\]`)

const (
	// pocasTools son las que se mandan todas, sin elegir.
	pocasTools = 60
	// abreSolas son los grupos que abre un mensaje por lo que dice. Con cuatro, en «he gastado
	// 43 en el súper, tacha la leche y recuérdame llamar al seguro» se quedaba fuera Gastos, y
	// el modelo decía que lo había apuntado.
	abreSolas = 6
)

// seleccion son las herramientas de un turno: la base, que va siempre y en el mismo orden, y
// las de los grupos abiertos, en el orden en que se abrieron. Lo que se abre va al final: el
// proveedor cobra menos por el comienzo que se repite.
type seleccion struct {
	base     []tool
	grupos   map[string][]tool
	abiertos []string
	usados   map[string]bool // los que se han usado en esta charla: no se cierran
	todas    bool            // caben todas: no se elige
}

func newSeleccion(tools []tool) *seleccion {
	s := &seleccion{grupos: map[string][]tool{}, usados: map[string]bool{}, todas: len(tools) <= pocasTools}
	for _, t := range tools {
		if g := grupoDe(t); g != "" {
			s.grupos[g] = append(s.grupos[g], t)
		} else if s.todas && t.def.Function.Name == toolApps {
			continue // no hay nada que abrir
		} else {
			s.base = append(s.base, t)
		}
	}
	if s.todas {
		for g := range s.grupos {
			s.abiertos = append(s.abiertos, g)
		}
		slices.SortFunc(s.abiertos, porOrden)
	}
	return s
}

func porOrden(a, b string) int {
	return cmp.Or(cmp.Compare(appRank(a), appRank(b)), cmp.Compare(a, b))
}

// abre pone un grupo al final, entero. Si no cabe, cierra el más antiguo que no se haya usado.
func (s *seleccion) abre(g string) bool {
	if slices.Contains(s.abiertos, g) {
		return true
	}
	if len(s.grupos[g]) == 0 || len(s.base)+len(s.grupos[g]) > maxTools {
		return false
	}
	for len(s.lista())+len(s.grupos[g]) > maxTools {
		i := max(0, slices.IndexFunc(s.abiertos, func(o string) bool { return !s.usados[o] }))
		s.abiertos = slices.Delete(s.abiertos, i, i+1)
	}
	s.abiertos = append(s.abiertos, g)
	return true
}

func (s *seleccion) lista() []tool {
	out := slices.Clone(s.base)
	for _, g := range s.abiertos {
		out = append(out, s.grupos[g]...)
	}
	return out
}

// busca da una herramienta aunque su grupo no esté abierto.
func (s *seleccion) busca(name string) (tool, bool) {
	for _, list := range s.grupos {
		if i := slices.IndexFunc(list, func(t tool) bool { return t.def.Function.Name == name }); i >= 0 {
			return list[i], true
		}
	}
	return tool{}, false
}

// nombra dice qué grupos nombra un texto, del que más al que menos.
func (s *seleccion) nombra(text string) []string {
	words := seal.Words(text)
	score := map[string]int{}
	var out []string
	for g, tools := range s.grupos {
		keys := append([]string{g}, appWords[g]...)
		if g != grupoLugares && g != grupoCorreo {
			for _, t := range tools {
				if p, _, ok := strings.Cut(t.def.Function.Name, "_"); ok && len(p) >= 3 && !verbPrefixes[p] {
					keys = append(keys, p)
				}
			}
		}
		if score[g] = matches(words, keys); score[g] > 0 {
			out = append(out, g)
		}
	}
	slices.SortFunc(out, func(a, b string) int { return cmp.Or(cmp.Compare(score[b], score[a]), porOrden(a, b)) })
	return out
}

// abrePorTexto abre los que nombra un mensaje de la persona.
func (s *seleccion) abrePorTexto(text string) {
	if s.todas {
		return
	}
	gs := s.nombra(text)
	for _, g := range gs[:min(len(gs), abreSolas)] {
		s.abre(g)
	}
}

// abrePorMarca abre los de las herramientas que usó una respuesta: siguen a mano para
// «bórralo» o «cámbialo».
func (s *seleccion) abrePorMarca(answer string) {
	for _, name := range nombresDeMarca(answer) {
		if t, ok := s.busca(name); ok {
			s.usados[grupoDe(t)] = true
			s.abre(grupoDe(t))
		}
	}
}

// nombresDeMarca son las herramientas de la marca del historial (toolsMark).
func nombresDeMarca(answer string) []string {
	m := reUsedTools().FindAllStringSubmatch(answer, -1)
	if len(m) == 0 {
		return nil
	}
	var out []string
	for _, n := range strings.Split(m[len(m)-1][1], ",") {
		if n = strings.TrimSpace(n); n != "" {
			out = append(out, n)
		}
	}
	return out
}

// matches cuenta las palabras que empiezan por alguna clave. Las de tres letras o menos, solo
// enteras: «gas» no es «gastado», ni «tie», «tiene».
func matches(words, keys []string) int {
	n := 0
	for _, w := range words {
		for _, k := range keys {
			if w == k || len(k) > 3 && strings.HasPrefix(w, k) {
				n++
				break
			}
		}
	}
	return n
}

// soloLee son las que solo consultan: se pueden pedir varias a la vez y repetir sin miedo. La
// que no esté aquí, escribe (TestReadOrWrite pide que se diga de cada una).
var soloLee = conjunto(`notas_buscar web_leer web_buscar lugares_cerca mi_ubicacion como_llegar tiempo bus_llegadas metro_llegadas paradas_cerca
	memoria_buscar fechas_calcular resultados_ver
	agenda_ver agenda_buscar agenda_resumen agenda_huecos agenda_ajustes_ver tareas_ver rutinas_ver contactos_buscar mapa_ruta correo_buscar correo_leer envios_ver
	cartera_resumen cartera_activo cartera_operaciones cartera_precio cartera_alertas
	casa_luz casa_mantenimiento casa_consumos coche_resumen coche_gasolineras compra_lista
	entreno_ultimas entreno_historial entreno_hoy entreno_rutinas entreno_ficha entreno_catalogo entreno_analisis entreno_cuerpo entreno_cardio entreno_nutricion entreno_alimentos_buscar
	gastos_lista gastos_resumen gastos_suscripciones habitos_hoy habitos_estadisticas diario_ver hilo_hoy hola_listar
	leer_lista leer_buscar leer_articulo libros_leyendo libros_buscar libros_catalogo_buscar libros_detalle libros_ajustes_ver libros_series
	noticias_hoy noticias_buscar noticias_ajustes_ver papeles_lista papeles_ver series_buscar series_pendientes series_estrenos pelis_lista juegos_lista
	get_profile list_applications get_application get_posting search_jobs more_jobs check_draft dossier_account_info dossier_account_export dossier_profiles_list dossier_profile_get
	dossier_settings_get dossier_queue_list dossier_agent_searches_list dossier_notifications_list`)

func conjunto(names string) map[string]bool {
	m := map[string]bool{}
	for _, n := range strings.Fields(names) {
		m[n] = true
	}
	return m
}
