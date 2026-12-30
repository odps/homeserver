package io.github.odps.homeserver.nucleo

import java.time.LocalDate
import java.time.LocalDateTime
import java.time.LocalTime
import java.time.YearMonth
import java.time.ZoneId
import java.time.temporal.ChronoUnit

// Cómo se coloca cada cosa en su día. Todo con la hora de Madrid del móvil, y no con el «hoy» que trajera el servidor.

val AGENDA_ZONA: ZoneId = ZoneId.of("Europe/Madrid")
const val AGENDA_DIAS = 14L

/** Una línea de un día. */
sealed interface AgendaFila {
    /** No se repite en una pantalla. */
    val clave: String

    /** Cuándo empieza; null, todo el día. */
    val hora: String?
    val titulo: String

    data class Suceso(override val clave: String, val suceso: AgendaSuceso, val dia: LocalDate) : AgendaFila {
        /** En los días siguientes al primero ya había empezado. */
        override val hora get() = suceso.empieza?.takeIf { suceso.dia == dia.toString() }
        override val titulo get() = suceso.titulo

        /** Si acaba ese día. */
        val hasta get() = suceso.acaba?.takeIf { (suceso.ultimo ?: suceso.dia) == dia.toString() }

        /** Si ya ha acabado. */
        fun paso(ahora: LocalDateTime): Boolean = suceso.fin() <= ahora
    }

    data class Tarea(override val clave: String, val tarea: AgendaTarea) : AgendaFila {
        override val hora get() = tarea.hora
        override val titulo get() = tarea.titulo
    }
}

class AgendaUnDia(
    val dia: LocalDate,
    val cumples: List<AgendaCumple>,
    /** Lo de todo el día, primero, y lo demás por su hora. */
    val filas: List<AgendaFila>,
) {
    val vacio get() = cumples.isEmpty() && filas.isEmpty()
}

fun AgendaTarea.vencida(ahora: LocalDateTime): Boolean {
    val d = dia ?: return false
    val hoy = ahora.toLocalDate().toString()
    return d < hoy || d == hoy && hora != null && hora < ahora.toLocalTime().toString()
}

/** Al mover el comienzo, el fin va detrás: dura lo mismo. */
fun finAgenda(empezaba: LocalTime, acababa: LocalTime, empieza: LocalTime): LocalTime = acababa.plusMinutes(ChronoUnit.MINUTES.between(empezaba, empieza))

/** Cuándo acaba. Sin duración, cuando empieza. */
private fun AgendaSuceso.fin(): LocalDateTime {
    val ultimoDia = LocalDate.parse(ultimo ?: dia)
    val a = acaba ?: empieza
    // A las 00:00 es del día siguiente, que no sale en `last_day`.
    return if (a == null || acaba == "00:00") ultimoDia.plusDays(1).atStartOfDay() else ultimoDia.atTime(LocalTime.parse(a))
}

/** [base]: lo que se sabe de ese día. [tareas]: las que se ven, de cualquier día. */
fun agendaDe(dia: LocalDate, base: AgendaDia?, tareas: List<AgendaTarea>): AgendaUnDia {
    val d = dia.toString()
    val claves = HashMap<String, Int>()
    // Las veces de una serie comparten id, y una cambiada puede caer encima de otra.
    fun unica(clave: String) = (claves.merge(clave, 1, Int::plus)!!).let { if (it == 1) clave else "$clave $it" }
    val filas = base?.sucesos.orEmpty().map { AgendaFila.Suceso(unica("$d ${it.id} ${it.dia} ${it.empieza.orEmpty()}"), it, dia) } +
        tareas.filter { it.dia == d }.map { AgendaFila.Tarea("$d t ${it.id}", it) }
    return AgendaUnDia(dia, base?.cumples.orEmpty(), filas.sortedBy { it.hora.orEmpty() })
}

/**
 * De hoy en adelante, los días de los que se sabe algo: con lo guardado de hace una semana son menos.
 * Hoy está siempre. [tareas]: sin las vencidas, que van aparte.
 */
fun agendaDias(v: AgendaHoy, hoy: LocalDate, tareas: List<AgendaTarea>): List<AgendaUnDia> {
    val hay = v.dias.associateBy { it.dia }
    return (0 until AGENDA_DIAS).map { hoy.plusDays(it) }.filter { it == hoy || it.toString() in hay }.map { agendaDe(it, hay[it.toString()], tareas) }
}

/** Todos los de [mes]. Los que no hayan llegado, con lo que se sepa por [hoy]. */
fun agendaMes(mes: YearMonth, v: AgendaMes?, hoy: AgendaHoy?, tareas: List<AgendaTarea>): List<AgendaUnDia> {
    val hay = (hoy?.dias.orEmpty() + v?.dias.orEmpty()).associateBy { it.dia }
    val suyas = tareas.filter { it.dia?.startsWith(mes.toString()) == true }
    return (1..mes.lengthOfMonth()).map { mes.atDay(it) }.map { agendaDe(it, hay[it.toString()], suyas) }
}

/** Lo que está pasando y lo primero que viene después. Las rutinas no cuentan: ya se saben. */
class AgendaAhora(val pasa: AgendaSuceso?, val viene: AgendaFila?, val dia: LocalDate?)

fun agendaAhora(dias: List<AgendaUnDia>, ahora: LocalDateTime): AgendaAhora {
    val hoy = ahora.toLocalDate()
    val pasa = dias.firstOrNull { it.dia == hoy }?.filas.orEmpty().filterIsInstance<AgendaFila.Suceso>().map { it.suceso }
        .filter { !it.rutina && !it.esTarea && it.empieza != null && LocalDate.parse(it.dia).atTime(LocalTime.parse(it.empieza)) <= ahora && it.fin() > ahora }
        .maxByOrNull { "${it.dia} ${it.empieza}" }
    dias.forEach { d ->
        d.filas.firstOrNull { f ->
            f.hora != null && d.dia.atTime(LocalTime.parse(f.hora)) > ahora &&
                when (f) {
                    is AgendaFila.Suceso -> !f.suceso.rutina
                    is AgendaFila.Tarea -> !f.tarea.hecha
                }
        }?.let { return AgendaAhora(pasa, it, d.dia) }
    }
    return AgendaAhora(pasa, null, null)
}
