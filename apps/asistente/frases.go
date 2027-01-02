package asistente

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"homeserver/platform/fmtes"
	"homeserver/platform/textx"
)

// Lo que dice un botón del freno: qué se va a hacer, con palabras de persona y con todos los
// argumentos. Lo que ha escrito alguien va siempre entre «», y las suyas se cambian por “”: así un
// correo no puede poner un texto que parezca otro campo.

// frase es cómo se dice una herramienta.
type frase struct {
	uno, varios string // «Crear un evento», «Crear %d eventos»
	cambia      string // si lleva id, cuando sin él crea
	de          string // el comienzo de las consultas que dan el nombre de sus ids
	clave       string // los campos con ese nombre, si no es de los de siempre
}

const (
	deAgenda  = "agenda_ver agenda_buscar agenda_crear agenda_modificar tareas_ rutinas_"
	deDossier = "get_ list_ search_ more_ save_ draft_ check_ update_ set_ dossier_"
)

// frases son las de todas las que escriben (TestFrases): sin la suya sale el nombre de la
// herramienta, que no dice gran cosa.
var frases = sync.OnceValue(func() map[string]frase {
	return map[string]frase{
		"notas_guardar": {uno: "Guardar una nota", varios: "Guardar estas %d notas"},

		"agenda_crear_evento":    {uno: "Crear un evento en la agenda", varios: "Crear %d eventos en la agenda"},
		"agenda_modificar":       {uno: "Cambiar algo de la agenda", varios: "Cambiar %d cosas de la agenda", de: deAgenda},
		"agenda_saltar":          {uno: "Quitar un solo día de algo que se repite", varios: "Quitar %d días sueltos de lo que se repite", de: deAgenda},
		"agenda_ajustes_cambiar": {uno: "Cambiar los ajustes de la agenda", varios: "Cambiar %d veces los ajustes de la agenda"},
		"tareas_crear":           {uno: "Crear una tarea", varios: "Crear estas %d tareas"},
		"tareas_completar":       {uno: "Marcar una tarea", varios: "Marcar estas %d tareas", de: deAgenda},
		"rutinas_crear":          {uno: "Crear una rutina", varios: "Crear %d rutinas"},
		"contactos_guardar":      {uno: "Guardar un contacto nuevo", varios: "Guardar %d contactos", cambia: "Cambiar un contacto", de: "contactos_"},
		"correo_borrador":        {uno: "Dejar un borrador de correo, sin enviarlo", varios: "Dejar %d borradores de correo, sin enviarlos", de: "correo_"},
		"correo_remitente":       {uno: "Cambiar cómo se trata a un remitente", varios: "Cambiar cómo se trata a %d remitentes"},

		"cartera_apuntar":      {uno: "Apuntar una operación en la cartera", varios: "Apuntar %d operaciones en la cartera", de: "cartera_"},
		"cartera_seguimiento":  {uno: "Seguir un activo en la cartera", varios: "Seguir %d activos en la cartera", de: "cartera_"},
		"cartera_alerta_crear": {uno: "Crear una alerta de la cartera", varios: "Crear %d alertas de la cartera", de: "cartera_"},

		"casa_lectura_apuntar":     {uno: "Apuntar la lectura de un contador", varios: "Apuntar %d lecturas de contadores"},
		"casa_mantenimiento_crear": {uno: "Crear una tarea de mantenimiento de la casa", varios: "Crear %d tareas de mantenimiento de la casa"},
		"casa_mantenimiento_hecho": {uno: "Dar por hecho un mantenimiento de la casa", varios: "Dar por hechos %d mantenimientos de la casa", de: "casa_"},

		"coche_repostaje_apuntar":   {uno: "Apuntar un repostaje", varios: "Apuntar %d repostajes", de: "coche_resumen"},
		"coche_gasto_apuntar":       {uno: "Apuntar un gasto del coche", varios: "Apuntar %d gastos del coche", de: "coche_resumen"},
		"coche_mantenimiento":       {uno: "Crear una tarea de mantenimiento del coche", varios: "Crear %d tareas de mantenimiento del coche", de: "coche_resumen"},
		"coche_mantenimiento_hecho": {uno: "Dar por hecho un mantenimiento del coche", varios: "Dar por hechos %d mantenimientos del coche", de: "coche_mantenimiento"},

		"compra_anadir":   {uno: "Añadir a la lista de la compra", varios: "Añadir estas %d cosas a la lista de la compra"},
		"compra_tachar":   {uno: "Tachar algo de la lista de la compra", varios: "Tachar estas %d cosas de la lista de la compra", de: "compra_"},
		"compra_terminar": {uno: "Terminar la compra", varios: "Terminar %d veces la compra"},

		"entreno_registrar":           {uno: "Apuntar ejercicios del gimnasio", varios: "Apuntar %d veces ejercicios del gimnasio"},
		"entreno_cambiar_ejercicio":   {uno: "Cambiar un ejercicio apuntado por otro", varios: "Cambiar %d ejercicios apuntados por otros"},
		"entreno_alias":               {uno: "Aprender cómo llamas a un ejercicio", varios: "Aprender cómo llamas a %d ejercicios"},
		"entreno_cuerpo_registrar":    {uno: "Apuntar peso o medidas", varios: "Apuntar %d veces peso o medidas"},
		"entreno_molestia":            {uno: "Apuntar una molestia", varios: "Apuntar %d molestias"},
		"entreno_cardio_registrar":    {uno: "Apuntar cardio", varios: "Apuntar %d sesiones de cardio"},
		"entreno_comida_registrar":    {uno: "Apuntar lo que has comido", varios: "Apuntar %d comidas"},
		"entreno_comida_copiar":       {uno: "Copiar a hoy lo que comiste otro día", varios: "Copiar a hoy %d comidas de otros días"},
		"entreno_nutricion_objetivos": {uno: "Cambiar tus objetivos de comida", varios: "Cambiar %d veces tus objetivos de comida"},

		"gastos_apuntar":            {uno: "Apuntar un gasto o un ingreso", varios: "Apuntar %d gastos o ingresos"},
		"gastos_presupuesto":        {uno: "Cambiar presupuestos", varios: "Cambiar %d veces los presupuestos"},
		"gastos_suscripcion_crear":  {uno: "Crear una suscripción", varios: "Crear %d suscripciones"},
		"gastos_suscripcion_cobrar": {uno: "Apuntar el cobro de una suscripción", varios: "Apuntar el cobro de %d suscripciones", de: "gastos_"},

		"habitos_marcar": {uno: "Marcar un hábito", varios: "Marcar %d hábitos"},
		"habitos_crear":  {uno: "Crear un hábito", varios: "Crear %d hábitos"},
		"diario_apuntar": {uno: "Apuntar en el diario", varios: "Apuntar %d veces en el diario"},

		"hola_saludar": {uno: "Saludar", varios: "Saludar %d veces"},

		"leer_guardar": {uno: "Guardar un enlace en Guardados", varios: "Guardar estos %d enlaces en Guardados"},
		"leer_marcar":  {uno: "Cambiar un artículo guardado", varios: "Cambiar %d artículos guardados", de: "leer_"},

		"libros_anadir":          {uno: "Añadir un libro a tu biblioteca", varios: "Añadir estos %d libros a tu biblioteca", de: "libros_catalogo_buscar"},
		"libros_estado":          {uno: "Cambiar cómo llevas un libro", varios: "Cambiar cómo llevas %d libros", de: "libros_buscar libros_leyendo libros_detalle"},
		"libros_ajustes_cambiar": {uno: "Cambiar los ajustes de Libros", varios: "Cambiar %d veces los ajustes de Libros"},

		"noticias_ajustes_cambiar": {uno: "Cambiar los ajustes de Noticias", varios: "Cambiar %d veces los ajustes de Noticias"},
		"noticias_interes_anadir":  {uno: "Añadir un tema a tus noticias", varios: "Añadir estos %d temas a tus noticias"},
		"noticias_interes_cambiar": {uno: "Cambiar un tema de tus noticias", varios: "Cambiar %d temas de tus noticias", de: "noticias_ajustes_ver", clave: "nombre"},
		"noticias_feed_anadir":     {uno: "Añadir una fuente a un tema de tus noticias", varios: "Añadir %d fuentes a tus noticias", de: "noticias_ajustes_ver", clave: "nombre"},

		"papeles_guardar": {uno: "Guardar un documento nuevo en Papeles", varios: "Guardar %d documentos en Papeles", cambia: "Cambiar un documento de Papeles", de: "papeles_"},
		"papeles_renovar": {uno: "Dar por renovado un documento", varios: "Dar por renovados %d documentos", de: "papeles_"},

		"series_seguir": {uno: "Seguir una serie o cambiar cómo la llevas", varios: "Seguir %d series o cambiar cómo las llevas", de: "series_", clave: "serie nombre"},
		"series_visto":  {uno: "Marcar capítulos de una serie", varios: "Marcar capítulos %d veces", de: "series_", clave: "serie nombre"},
		"pelis_anadir":  {uno: "Apuntar una peli", varios: "Apuntar estas %d pelis"},
		"juegos_anadir": {uno: "Apuntar un juego", varios: "Apuntar estos %d juegos"},

		"save_job_scores":        {uno: "Guardar la puntuación de unas ofertas en Dossier", varios: "Guardar %d puntuaciones de ofertas en Dossier", de: deDossier},
		"save_application":       {uno: "Guardar una candidatura en Dossier, sin enviarla", varios: "Guardar %d candidaturas en Dossier, sin enviarlas", de: deDossier},
		"draft_application":      {uno: "Preparar una candidatura en Dossier, sin enviarla", varios: "Preparar %d candidaturas en Dossier, sin enviarlas", de: deDossier},
		"update_application":     {uno: "Cambiar una candidatura de Dossier", varios: "Cambiar %d candidaturas de Dossier", de: deDossier},
		"set_application_status": {uno: "Cambiar en qué punto está una candidatura", varios: "Cambiar en qué punto están %d candidaturas", de: deDossier},

		"dossier_profiles_create":             {uno: "Crear un perfil en Dossier", varios: "Crear %d perfiles en Dossier", de: deDossier},
		"dossier_profiles_rename":             {uno: "Cambiar el nombre de un perfil de Dossier", varios: "Cambiar el nombre de %d perfiles de Dossier", de: deDossier},
		"dossier_profiles_switch":             {uno: "Usar otro perfil de Dossier", varios: "Cambiar %d veces de perfil de Dossier", de: deDossier},
		"dossier_profile_basics_update":       {uno: "Cambiar tus datos en Dossier", varios: "Cambiar %d veces tus datos en Dossier", de: deDossier},
		"dossier_profile_preferences_update":  {uno: "Cambiar qué trabajo buscas en Dossier", varios: "Cambiar %d veces qué trabajo buscas en Dossier", de: deDossier},
		"dossier_profile_settings_update":     {uno: "Cambiar los ajustes de un perfil de Dossier", varios: "Cambiar %d veces los ajustes de un perfil de Dossier", de: deDossier},
		"dossier_profile_experience_save":     {uno: "Guardar un trabajo en tu perfil de Dossier", varios: "Guardar %d trabajos en tu perfil de Dossier", cambia: "Cambiar un trabajo de tu perfil de Dossier", de: deDossier},
		"dossier_profile_education_save":      {uno: "Guardar unos estudios en tu perfil de Dossier", varios: "Guardar %d estudios en tu perfil de Dossier", cambia: "Cambiar unos estudios de tu perfil de Dossier", de: deDossier},
		"dossier_profile_project_save":        {uno: "Guardar un proyecto en tu perfil de Dossier", varios: "Guardar %d proyectos en tu perfil de Dossier", cambia: "Cambiar un proyecto de tu perfil de Dossier", de: deDossier},
		"dossier_profile_skill_save":          {uno: "Guardar una habilidad en tu perfil de Dossier", varios: "Guardar %d habilidades en tu perfil de Dossier", cambia: "Cambiar una habilidad de tu perfil de Dossier", de: deDossier},
		"dossier_profile_language_save":       {uno: "Guardar un idioma en tu perfil de Dossier", varios: "Guardar %d idiomas en tu perfil de Dossier", de: deDossier},
		"dossier_profile_certification_save":  {uno: "Guardar un certificado en tu perfil de Dossier", varios: "Guardar %d certificados en tu perfil de Dossier", cambia: "Cambiar un certificado de tu perfil de Dossier", de: deDossier},
		"dossier_profile_publication_save":    {uno: "Guardar una publicación en tu perfil de Dossier", varios: "Guardar %d publicaciones en tu perfil de Dossier", cambia: "Cambiar una publicación de tu perfil de Dossier", de: deDossier},
		"dossier_profile_reference_save":      {uno: "Guardar una referencia en tu perfil de Dossier", varios: "Guardar %d referencias en tu perfil de Dossier", cambia: "Cambiar una referencia de tu perfil de Dossier", de: deDossier},
		"dossier_profile_custom_section_save": {uno: "Guardar un apartado propio en tu perfil de Dossier", varios: "Guardar %d apartados propios en tu perfil de Dossier", cambia: "Cambiar un apartado de tu perfil de Dossier", de: deDossier},
		"dossier_profile_custom_item_save":    {uno: "Guardar algo en un apartado propio de Dossier", varios: "Guardar %d cosas en apartados propios de Dossier", cambia: "Cambiar algo de un apartado propio de Dossier", de: deDossier},
		"dossier_profile_fact_save":           {uno: "Cambiar un dato de tu perfil de Dossier", varios: "Cambiar %d datos de tu perfil de Dossier", de: deDossier},
		"dossier_profile_reorder":             {uno: "Cambiar el orden de tu perfil de Dossier", varios: "Cambiar %d veces el orden de tu perfil de Dossier", de: deDossier},
		"dossier_settings_update":             {uno: "Cambiar los ajustes de Dossier", varios: "Cambiar %d veces los ajustes de Dossier", de: deDossier},
		"dossier_settings_ai_update":          {uno: "Cambiar la IA de Dossier", varios: "Cambiar %d veces la IA de Dossier", de: deDossier},
		"dossier_settings_test":               {uno: "Probar una conexión de Dossier", varios: "Probar %d conexiones de Dossier", de: deDossier},
		"dossier_settings_job_search_update":  {uno: "Cambiar cómo busca trabajo Dossier", varios: "Cambiar %d veces cómo busca trabajo Dossier", de: deDossier},
		"dossier_backup_run":                  {uno: "Hacer una copia de Dossier", varios: "Hacer %d copias de Dossier", de: deDossier},
		"dossier_agent_search_save":           {uno: "Guardar una búsqueda diaria en Dossier", varios: "Guardar %d búsquedas diarias en Dossier", cambia: "Cambiar una búsqueda diaria de Dossier", de: deDossier},
		"dossier_notification_channel_save":   {uno: "Guardar adónde manda avisos Dossier", varios: "Guardar %d sitios a los que manda avisos Dossier", cambia: "Cambiar adónde manda avisos Dossier", de: deDossier},
		"dossier_notification_channel_test":   {uno: "Mandar un aviso de prueba desde Dossier", varios: "Mandar %d avisos de prueba desde Dossier", de: deDossier},
	}
})

func fraseDe(t tool) frase {
	name := t.def.Function.Name
	if f, ok := frases()[name]; ok {
		return f
	}
	en := ""
	if t.app != "" {
		en = " en " + strings.ToUpper(t.app[:1]) + t.app[1:]
	}
	que := parteDeApp(t)
	pre, _, _ := strings.Cut(name, "_")
	return frase{uno: "Hacer un cambio" + en + ": " + que, varios: "Hacer %d cambios" + en + ": " + que, de: pre + "_"}
}

func (f frase) titulo(n int, conID bool) string {
	switch {
	case n > 1:
		return strings.Replace(f.varios, "%d", strconv.Itoa(n), 1)
	case conID && f.cambia != "":
		return f.cambia
	}
	return f.uno
}

// etiquetas dice los argumentos, en el orden en que se enseñan. Uno que no esté sale con su
// nombre. Con «herramienta.campo» manda sobre el general.
var etiquetas = sync.OnceValue(func() [][2]string {
	return [][2]string{
		{"id", ""}, {"tarea", "Tarea"}, {"serie", "Serie"}, {"tipo", "Tipo"}, {"activo", "Activo"}, {"titulo", "Título"}, {"nombre", "Nombre"}, {"texto", ""},
		{"direccion", "Remitente"}, {"como", "Pasa a ser"}, {"hecha", "Hecha"}, {"destachar", "Volver a dejarla sin tachar"},
		{"responder_a", "Responde a"}, {"para", "Para"}, {"cc", "Copia a"}, {"cuenta", "Desde la cuenta"}, {"asunto", "Asunto"}, {"correo_borrador.texto", "Texto"},
		{"desde", "Desde"}, {"a", "A"}, {"dia", "Día"}, {"fecha", "Fecha"}, {"hora", "Hora"}, {"dias", "Días"}, {"inicio", "Empieza"}, {"fin", "Acaba"}, {"vence", "Vence"}, {"hasta", "Hasta"},
		{"lugar", "Lugar"}, {"repetir", "Se repite"}, {"aviso_min", "Aviso"}, {"calendario", "Calendario"},
		{"cantidad", "Cantidad"}, {"precio", "Precio"}, {"importe", "Importe"}, {"comision", "Comisión"}, {"moneda", "Moneda"}, {"plataforma", "Plataforma"}, {"plataforma_destino", "Pasa a"},
		{"contador", "Contador"}, {"valor", "Marca"}, {"km", "Kilómetros"}, {"litros", "Litros"}, {"precio_litro", "Precio por litro"}, {"total", "Total"}, {"lleno", "Depósito lleno"}, {"coste", "Coste"}, {"vehiculo", "Vehículo"},
		{"telefonos", "Teléfonos"}, {"correos", "Correos"}, {"direcciones", "Direcciones"}, {"cumpleanos", "Cumpleaños"}, {"empresa", "Empresa"}, {"cargo", "Cargo"},
		{"titular", "Titular"}, {"numero", "Número"}, {"emisor", "Quién lo expide"}, {"emision", "Expedido"}, {"caducidad", "Caduca"}, {"nueva_caducidad", "Caduca ahora"}, {"cada_meses", "Cada cuántos meses"}, {"cada_km", "Cada cuántos kilómetros"},
		{"temporada", "Temporada"}, {"episodio", "Capítulo"}, {"desmarcar", "Quitar la marca de visto"}, {"tvmaze_id", ""}, {"anio", "Año"}, {"estado", "Estado"}, {"valoracion", "Valoración, de 1 a 5"},
		{"interes_id", "Tema"}, {"busqueda", "Se busca"}, {"url", "Enlace"}, {"etiquetas", "Etiquetas"}, {"leido", "Leído"}, {"archivado", "Archivado"}, {"favorito", "Favorito"},
		{"mundo", "Sección «En el mundo»"}, {"resumen_ia", "Resumen con IA"}, {"importantes", "Cuántas en «Lo más importante»"}, {"noticias_mundo", "Cuántas en «En el mundo»"}, {"por_seccion", "Cuántas por sección"},
		{"activar_secciones", "Secciones que se añaden"}, {"desactivar_secciones", "Secciones que se quitan"}, {"activar_medios", "Medios que se añaden"}, {"desactivar_medios", "Medios que se quitan"},
		{"anadir_subforos", "Subforos que se añaden"}, {"quitar_subforos", "Subforos que se quitan"},
		{"aviso_por_defecto_min", "Aviso de siempre"}, {"casa", "Casa"}, {"ciudad_tiempo", "Ciudad del tiempo"}, {"remitentes_ignorados", "Remitentes ignorados, solo estos"}, {"remitentes_importantes", "Remitentes importantes, solo estos"},
		{"resumen_manana", "Resumen de la mañana"}, {"resumen_hora", "Hora del resumen"}, {"resumen_con_cartera", "Resumen con la cartera"}, {"resumen_con_ia", "Resumen con IA"}, {"resumen_secciones_apps", "Otras apps en el resumen"},
		{"umbral", "Límite"}, {"cada", "Cada"}, {"unidad", "Unidad"}, {"sugerencia", "La sugerida"}, {"proxima", "La próxima"}, {"ultima", "La última"}, {"anadir", ""}, {"gasolinera", "Gasolinera"},
		{"proxima_fecha", "La próxima"}, {"proximos_km", "La próxima, a los kilómetros"}, {"ultima_fecha", "La última"}, {"ultimos_km", "La última, a los kilómetros"},
		{"ejercicio", "Ejercicio"}, {"nombres", "Solo lo escrito así"}, {"minutos", "Minutos"}, {"pulso_medio", "Pulso medio"}, {"kcal", "Kilocalorías"}, {"comida", "Comida"}, {"items", ""}, {"zona", "Zona"}, {"lado", "Lado"}, {"nivel", "Molestia, de 0 a 10"}, {"peso_kg", "Peso en kilos"}, {"grasa_pct", "Grasa, en %"}, {"medidas", "Medidas en cm"},
		{"proteina", "Proteína"}, {"animo", "Ánimo, de 1 a 5"}, {"energia", "Energía, de 1 a 5"}, {"sueno", "Horas de sueño"}, {"deshacer", "Quitar la marca"}, {"fijar", "La cantidad es el total del día"}, {"frecuencia", "Frecuencia"}, {"objetivo", "Objetivo"}, {"recordatorio", "Recordatorio"}, {"veces", "Veces por semana"},
		{"fuente", "Fuente"}, {"visibilidad", "Quién lo ve"}, {"letra", "Letra"}, {"tamano_letra", "Tamaño de la letra, en %"}, {"margenes", "Márgenes"}, {"tema_app", "Colores de la app"}, {"tema_lector", "Colores al leer"}, {"modo", "Cómo se pasa"}, {"idioma_busqueda", "Idioma al buscar"}, {"fuente_comics", "Dónde buscar cómics"},
		{"posting_id", "Oferta"}, {"paste_id", "Oferta"}, {"number", "Oferta"}, {"application_id", "Candidatura"}, {"profile", "Perfil"}, {"posting_url", "Enlace de la oferta"}, {"posting_text", "Texto de la oferta"}, {"status", "Pasa a estar"}, {"change", "Qué cambia"}, {"role", "Puesto"}, {"company", "Empresa"}, {"location", "Lugar"}, {"bullets", "Qué hiciste"},
		{"name", "Nombre"}, {"degree", "Título"}, {"school", "Centro"}, {"level", "Nivel"}, {"years", "Años"}, {"text", "Texto"}, {"title", "Título"}, {"link", "Enlace"}, {"details", "Detalles"}, {"cover_letter", "Carta"}, {"resume", "Currículum"}, {"note", "Nota"},
		{"start", "Desde"}, {"end", "Hasta"}, {"email", "Correo"}, {"phone", "Teléfono"}, {"city", "Ciudad"}, {"country", "País"}, {"address", "Dirección"}, {"headline", "Titular"}, {"summary", "Resumen"}, {"keywords", "Palabras"}, {"place", "Lugar"},
		{"notas", "Notas"}, {"nota", "Nota"}, {"avisos", "Avisos"},

		{"agenda_modificar.inicio", "Empieza o vence"}, {"contactos_guardar.telefonos", "Teléfonos, solo estos"}, {"contactos_guardar.correos", "Correos, solo estos"}, {"contactos_guardar.direcciones", "Direcciones, solo estas"},
		{"leer_marcar.etiquetas", "Etiquetas, solo estas"}, {"papeles_guardar.avisos", "Avisos, días antes"}, {"series_visto.hasta", "También todos los anteriores"},
		{"cartera_alerta_crear.dias", "Días que se miran"}, {"cartera_alerta_crear.repetir", "Avisar cada vez"}, {"entreno_cambiar_ejercicio.desde", "Estaba como"}, {"entreno_cambiar_ejercicio.a", "Pasa a ser"},
		{"entreno_comida_copiar.a", "Va a"}, {"entreno_comida_copiar.desde", "Del día"}, {"compra_anadir.texto", ""},
	}
})

// etiqueta y ordenDeCampo son lo mismo, para buscar.
var etiqueta = sync.OnceValue(func() map[string]string {
	m := map[string]string{}
	for _, e := range etiquetas() {
		m[e[0]] = e[1]
	}
	return m
})

var ordenDeCampo = sync.OnceValue(func() map[string]int {
	m := map[string]int{}
	for i, e := range etiquetas() {
		campo := e[0][strings.Index(e[0], ".")+1:]
		if _, ok := m[campo]; !ok || campo == e[0] {
			m[campo] = i
		}
	}
	return m
})

// palabras son los valores que no son de persona.
var palabras = sync.OnceValue(func() map[string]string {
	return map[string]string{
		"tema_app=system": "los del dispositivo", "tema_app=light": "claros", "tema_app=dark": "oscuros", "tema_lector=light": "claros", "tema_lector=sepia": "sepia", "tema_lector=dark": "oscuros",
		"margenes=narrow": "estrechos", "margenes=normal": "normales", "margenes=wide": "anchos", "modo=paginated": "por páginas", "modo=scrolled": "sin páginas", "letra=original": "la del libro",
		"status=DRAFT": "borrador", "status=SENT": "enviada", "status=SCREENING": "en revisión", "status=INTERVIEW": "en entrevistas", "status=OFFER": "con oferta", "status=ACCEPTED": "aceptada",
		"status=REJECTED": "descartada por la empresa", "status=DECLINED": "rechazada por ti", "status=NO_RESPONSE": "sin respuesta",
		"unidad=anios": "años", "tipo=si_no": "de sí o no", "frecuencia=semana": "varias veces por semana", "frecuencia=dias": "unos días de la semana",
	}
})

// conNombre son los argumentos que admiten un nombre o un id.
func conNombre(campo string) bool {
	return slices.Contains([]string{"profile", "copy_from", "serie", "activo", "tarea", "vehiculo", "anadir"}, campo)
}

// enPalabras cuenta una llamada. why dice por qué no se puede; vacío, sí.
func (v *vueltas) enPalabras(ctx context.Context, f frase, name string, args map[string]any) (texto, why string) {
	c := contador{v: v, ctx: ctx, f: f, tool: name}
	s := c.campos(args)
	if c.sinNombre != "" {
		return "", fmt.Sprintf(pideNombre, textx.Line(c.sinNombre, 40))
	}
	if s == "" {
		s = "Sin nada más que decir"
		if name == "compra_terminar" {
			s = "Lo tachado sale de la lista"
		}
	}
	return s, ""
}

type contador struct {
	v         *vueltas
	ctx       context.Context
	f         frase
	tool      string
	sinNombre string // el id que no se sabe de qué es
	busqueda  string // la de Dossier de la que son los números de las ofertas
}

func (c *contador) campos(args map[string]any) string {
	if id, _ := args["search_id"].(string); id != "" {
		c.busqueda = id
	}
	keys := slices.SortedFunc(maps.Keys(args), func(a, b string) int {
		pos := func(k string) int {
			if i, ok := ordenDeCampo()[k]; ok {
				return i
			}
			return len(etiquetas())
		}
		if d := pos(a) - pos(b); d != 0 {
			return d
		}
		return strings.Compare(a, b)
	})
	var out []string
	for _, k := range keys {
		if k == "id" && !given(args[k]) { // 0 es crear uno nuevo
			continue
		}
		if k == "search_id" && c.f.de == deDossier { // no dice nada: se dicen sus ofertas
			continue
		}
		label, ok := etiqueta()[c.tool+"."+k]
		if !ok {
			if label, ok = etiqueta()[k]; !ok {
				label = strings.ReplaceAll(textx.Line(k, 60), "_", " ")
			}
		}
		if label != "" {
			label += ": "
		}
		out = append(out, label+c.valor(k, args[k]))
	}
	return strings.Join(out, " · ")
}

func (c *contador) valor(campo string, v any) string {
	switch x := v.(type) {
	case nil:
		return "nada"
	case bool:
		if x {
			return "sí"
		}
		return "no"
	case json.Number:
		return c.numero(campo, x)
	case string:
		return c.escrito(campo, strings.TrimSpace(x))
	case []any:
		if len(x) == 0 {
			return "ninguno"
		}
		l := make([]string, len(x))
		for i, e := range x {
			if l[i] = c.valor(campo, e); esObjeto(e) {
				l[i] = "(" + l[i] + ")"
			}
		}
		return strings.Join(l, ", ")
	case map[string]any:
		return strings.ReplaceAll(c.campos(x), " · ", ", ")
	}
	return entreComillas(fmt.Sprint(v))
}

func esObjeto(v any) bool { _, ok := v.(map[string]any); return ok }

func (c *contador) numero(campo string, n json.Number) string {
	if esID(campo) || conNombre(campo) || campo == "number" && c.busqueda != "" {
		return c.nombre(campo, n.String())
	}
	s := n.String()
	if f, err := n.Float64(); err == nil && strings.ContainsAny(s, "eE") {
		s = strconv.FormatFloat(f, 'f', -1, 64)
	}
	if strings.HasSuffix(campo, "aviso_min") || campo == "aviso_por_defecto_min" {
		switch s {
		case "0":
			return "sin aviso"
		case "1":
			return "1 minuto antes"
		}
		return s + " minutos antes"
	}
	s = strings.Replace(s, ".", ",", 1)
	switch campo {
	case "importe", "coste", "total", "precio_litro", "amount_eur":
		if !strings.HasPrefix(c.tool, "cartera_") { // allí la moneda va aparte
			s += " €"
		}
	}
	return s
}

func (c *contador) escrito(campo, s string) string {
	if p, ok := palabras()[campo+"="+s]; ok {
		return p
	}
	switch {
	case s == "":
		return "vacío"
	case esID(campo), conNombre(campo) && esNumero(s):
		return c.nombre(campo, s)
	case campo == "repetir":
		return repeticion(s)
	case conNombre(campo):
		if n, err := c.v.nombreDeID(c.ctx, c.f, campo, s); err == nil {
			return n
		}
	}
	if f := enFecha(s); f != "" {
		return f
	}
	return entreComillas(s)
}

func (c *contador) nombre(campo, id string) string {
	var n string
	var err error
	if campo == "number" {
		n, err = c.v.nombreDeOferta(c.ctx, c.busqueda, id)
	} else {
		n, err = c.v.nombreDeID(c.ctx, c.f, campo, id)
	}
	if err != nil {
		if !errors.Is(err, errSinNombre) {
			c.v.a.log.Error("buscar un nombre", "err", toolErr(err))
		}
		c.sinNombre = id
	}
	return n
}

// entreComillas pone un texto de alguien entre «», sin que pueda cerrarlas él.
func entreComillas(s string) string {
	return comillas(strings.NewReplacer("«", "“", "»", "”").Replace(textx.Line(s, len(s))))
}

// enFecha dice en palabras una fecha de las que se pasan a las herramientas; vacío, no lo es. Lleva
// siempre el año: el botón puede leerse otro día.
func enFecha(s string) string {
	for _, f := range []string{"2006-01-02 15:04", "2006-01-02T15:04", "2006-01-02T15:04:05", time.RFC3339, time.DateOnly} {
		t, err := time.Parse(f, s)
		if err != nil {
			continue
		}
		if f == time.RFC3339 {
			t = t.In(madrid)
		}
		out := fmtes.LongDate(t, time.Time{})
		if f != time.DateOnly {
			out += t.Format(", 15:04")
		}
		return out
	}
	if t, err := time.Parse("--01-02", s); err == nil {
		return fmt.Sprintf("%d de %s", t.Day(), fmtes.Month(t))
	}
	return ""
}

var (
	cadaCuanto = map[string][2]string{"DAILY": {"todos los días", "días"}, "WEEKLY": {"todas las semanas", "semanas"}, "MONTHLY": {"todos los meses", "meses"}, "YEARLY": {"todos los años", "años"}}
	diaDeRegla = map[string]string{"MO": "lunes", "TU": "martes", "WE": "miércoles", "TH": "jueves", "FR": "viernes", "SA": "sábado", "SU": "domingo"}
)

// repeticion dice en palabras una regla de calendario. La que no se sabe decir entera, tal cual.
func repeticion(s string) string {
	raw := entreComillas(s)
	var cada [2]string
	n, end, days := "", "", ""
	for _, p := range strings.Split(strings.TrimPrefix(strings.ToUpper(s), "RRULE:"), ";") {
		k, val, _ := strings.Cut(p, "=")
		switch k {
		case "FREQ":
			cada = cadaCuanto[val]
		case "INTERVAL":
			if !esNumero(val) { // y así no cabe otro texto fuera de las comillas
				return raw
			}
			if n = val; n == "1" {
				n = ""
			}
		case "COUNT":
			if !esNumero(val) {
				return raw
			}
			end = ", " + val + " veces"
		case "UNTIL":
			t, err := time.Parse("20060102", val[:min(8, len(val))])
			if err != nil {
				return raw
			}
			end = ", hasta el " + fmtes.LongDate(t, time.Time{})
		case "BYDAY":
			var l []string
			for _, d := range strings.Split(val, ",") {
				if diaDeRegla[d] == "" {
					return raw
				}
				l = append(l, diaDeRegla[d])
			}
			days = ", " + strings.Join(l, " y ")
		default:
			return raw
		}
	}
	if cada[0] == "" {
		return raw
	}
	out := cada[0]
	if n != "" {
		out = "cada " + textx.Line(n, 5) + " " + cada[1]
	}
	return out + days + textx.Line(end, 80)
}
