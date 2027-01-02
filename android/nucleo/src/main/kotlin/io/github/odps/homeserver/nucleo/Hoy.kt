package io.github.odps.homeserver.nucleo

import java.time.Instant
import java.time.LocalDate
import java.time.ZoneId
import java.time.ZonedDateTime
import java.time.format.DateTimeFormatter
import kotlin.math.roundToInt

// La franja «Hoy» del inicio, con lo que hay guardado en el móvil: vale sin red. Los textos y el orden son los de
// internal/gateway/hoy.go; si cambian allí, aquí también.
//
// No entran Cartera, Papeles, Gastos ni Dossier: el inicio se ve de pasada, y con gente al lado.

private val MADRID = ZoneId.of("Europe/Madrid")
private val HORA = DateTimeFormatter.ofPattern("HH:mm")
private const val MAX_LINEAS = 3

/** [cuando]: vacío, si la línea es una sola frase. [de]: cuándo dijo el servidor eso. */
data class LineaHoy(val app: String, val cuando: String, val texto: String, val mal: Boolean = false, val de: Instant)

/**
 * [apps]: las de la cuenta. Lo que no tiene fecha propia, como lo que toca entrenar, solo sale si es de hoy.
 * [soloHoras]: ni títulos ni nombres, solo qué hay.
 */
fun lineasDeHoy(
    agenda: Estado<AgendaHoy>, entreno: Estado<EntrenoHoy>, habitos: Estado<HabitosPantalla>, libros: Estado<LibrosInicio>, apps: Set<String>, ahora: Instant,
    soloHoras: Boolean = false,
): List<LineaHoy> {
    val t = ahora.atZone(MADRID)
    // Sin fecha: el servidor no ha dicho nada, y lo que se ve es solo lo apuntado aquí. Es de ahora.
    fun <T> lee(app: String, e: Estado<T>, como: (T, (String, String, Boolean) -> LineaHoy) -> List<LineaHoy>): List<LineaHoy> =
        e.valor?.takeIf { app in apps }?.let { v -> como(v) { cuando, texto, mal -> LineaHoy(app, cuando, texto, mal, e.de ?: ahora) } }.orEmpty()

    val deAgenda = lee("agenda", agenda) { v, linea -> listOfNotNull(cita(v, t, soloHoras, linea), vencidas(v, t, soloHoras, linea)) }
    val deEntreno = lee("entreno", entreno) { v, linea -> listOfNotNull(rutina(v, t.toLocalDate(), soloHoras, linea)) }
    val deHabitos = lee("habitos", habitos) { v, linea -> listOfNotNull(faltan(v, t.toLocalDate(), soloHoras, linea)) }
    val deLibros = lee("libros", libros) { v, linea -> listOfNotNull(libro(v, soloHoras, linea)) }
    return (deAgenda + deEntreno + deHabitos + deLibros).take(MAX_LINEAS)
}

/**
 * De cuándo es lo más viejo que se ve, si no es de hoy: hay que decirlo. Un libro no caduca, y por dónde se va no
 * dice que sea de hoy.
 */
fun List<LineaHoy>.deOtroDia(ahora: Instant): Instant? {
    fun dia(i: Instant) = i.atZone(MADRID).toLocalDate()
    return filter { it.app != "libros" }.minOfOrNull { it.de }?.takeIf { dia(it) < dia(ahora) }
}

/** Gana lo que aún no ha empezado hoy; después, lo que está pasando, lo de todo el día y lo de mañana. */
private enum class Rango { LUEGO, AHORA, TODO_EL_DIA, MANANA_CON_HORA, MANANA }

/** Lo siguiente, que es una cita o una tarea con hora. Lo de todos los días (el trabajo) no es noticia. */
private fun cita(v: AgendaHoy, t: ZonedDateTime, soloHoras: Boolean, linea: (String, String, Boolean) -> LineaHoy): LineaHoy? {
    val (hoy, manana, hora) = Triple("${t.toLocalDate()}", "${t.toLocalDate().plusDays(1)}", HORA.format(t))
    val hay = ArrayList<Triple<Rango, String, String>>()
    v.dias.forEach { d ->
        d.sucesos.forEach { e ->
            val empieza = e.empieza.orEmpty()
            val acaba = e.acaba.orEmpty().let { if (it == "00:00") "24:00" else it } // acaba con el día
            val rango = when {
                e.rutina || e.titulo.isEmpty() || e.esDePapeles -> null
                d.dia == hoy && empieza.isEmpty() -> Rango.TODO_EL_DIA
                d.dia == hoy && e.dia == hoy && empieza >= hora -> Rango.LUEGO
                d.dia == hoy && (e.ultimo.orEmpty() > hoy || acaba > hora) -> Rango.AHORA
                d.dia == manana && e.dia == manana -> if (empieza.isEmpty()) Rango.MANANA else Rango.MANANA_CON_HORA
                else -> null
            }
            if (rango != null) hay += Triple(rango, empieza, if (!soloHoras) e.titulo else if (e.esTarea) "Una tarea" else "Una cita")
        }
    }
    v.tareas.filter { !it.hecha && !it.esDePapeles && it.dia == hoy && it.titulo.isNotEmpty() }.forEach { x ->
        val h = x.hora.orEmpty()
        val titulo = if (soloHoras) "Una tarea" else x.titulo
        if (h.isEmpty()) hay += Triple(Rango.TODO_EL_DIA, "", titulo) else if (h >= hora) hay += Triple(Rango.LUEGO, h, titulo)
    }
    val (rango, h, titulo) = hay.minWithOrNull(compareBy({ it.first }, { it.second })) ?: return null
    val corta = h.removePrefix("0")
    return when (rango) {
        Rango.LUEGO -> linea(corta, titulo, false)
        Rango.AHORA -> linea("ahora", titulo, false)
        Rango.TODO_EL_DIA -> linea("hoy", titulo, false)
        Rango.MANANA_CON_HORA -> linea("mañana", "$titulo, ${if (corta.startsWith("1:")) "a la" else "a las"} $corta", false)
        Rango.MANANA -> linea("mañana", titulo, false)
    }
}

private fun vencidas(v: AgendaHoy, t: ZonedDateTime, soloHoras: Boolean, linea: (String, String, Boolean) -> LineaHoy): LineaHoy? {
    val hay = v.tareas.filter { !it.hecha && !it.esDePapeles && it.titulo.isNotEmpty() && it.vencida(t.toLocalDateTime().withSecond(0).withNano(0)) }
    return when (hay.size) {
        0 -> null
        1 -> if (soloHoras) linea("", "Una tarea vencida", true) else linea("vencida", hay[0].titulo, true)
        else -> linea("", "${hay.size} tareas vencidas", true)
    }
}

private fun rutina(v: EntrenoHoy, hoy: LocalDate, soloHoras: Boolean, linea: (String, String, Boolean) -> LineaHoy): LineaHoy? {
    if (v.dia != "$hoy") return null
    if (v.sesion != null) return if (v.sesion.acaba != null) null else linea("ahora", "Entreno a medias", false)
    val toca = v.en(hoy).semana.find { it.dia == "$hoy" }?.rutina ?: return null
    return v.rutinas.find { it.id == toca }?.nombre?.ifEmpty { null }?.let { linea("hoy", if (soloHoras) "Toca entrenar" else "Toca $it", false) }
}

/** De los de tantas veces por semana, solo el que ya no puede esperar a otro día. */
private fun faltan(v: HabitosPantalla, hoy: LocalDate, soloHoras: Boolean, linea: (String, String, Boolean) -> LineaHoy): LineaHoy? {
    if (v.hoy != hoy) return null
    val tocan = v.habitos.filter { !it.archivado && it.nombre.isNotEmpty() && it.toca(hoy) && !it.puedeEsperar(hoy) }
    val faltan = tocan.filter { !it.hecho(hoy) }.map { it.nombre }
    val texto = when (faltan.size) {
        0 -> return null
        1 if soloHoras -> "Falta un hábito"
        1 -> "Falta ${faltan[0]}"
        else if soloHoras -> "Faltan ${faltan.size} hábitos"
        2 -> "Faltan ${faltan[0]} y ${faltan[1]}"
        else -> "Faltan ${faltan[0]}, ${faltan[1]} y ${faltan.size - 2} más"
    }
    return linea("${tocan.size - faltan.size} de ${tocan.size}", texto, false)
}

/** El último que se ha leído, si está empezado. */
private fun libro(v: LibrosInicio, soloHoras: Boolean, linea: (String, String, Boolean) -> LineaHoy): LineaHoy? {
    val l = aMedias(v, null).firstOrNull()?.takeIf { it.titulo.isNotEmpty() } ?: return null
    val cuanto = ((l.sitio?.parte ?: return null) * 100).roundToInt()
    return if (cuanto in 1..99) linea("$cuanto %", if (soloHoras) "Un libro a medias" else l.titulo, false) else null
}
