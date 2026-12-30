package io.github.odps.homeserver.ui

import io.github.odps.homeserver.nucleo.AgendaCumple
import io.github.odps.homeserver.nucleo.AgendaEnvio
import io.github.odps.homeserver.nucleo.AgendaFila
import io.github.odps.homeserver.nucleo.AgendaNo
import io.github.odps.homeserver.nucleo.AgendaSuceso
import io.github.odps.homeserver.nucleo.AgendaTarea
import io.github.odps.homeserver.nucleo.AgendaUnDia
import java.time.DayOfWeek
import java.time.LocalDate
import java.time.LocalDateTime
import java.time.LocalTime
import java.time.YearMonth
import java.time.format.DateTimeFormatter
import java.time.temporal.ChronoUnit
import java.time.temporal.TemporalAdjusters
import java.util.Locale

// Cómo se cuenta la agenda.

private val es: Locale = Locale.forLanguageTag("es-ES")
private val conDia = DateTimeFormatter.ofPattern("EEEE d", es)
private val conMes = DateTimeFormatter.ofPattern("EEEE d 'de' MMMM", es)
private val breve = DateTimeFormatter.ofPattern("EEE d MMM", es)
private val semanaYDia = DateTimeFormatter.ofPattern("EEE d", es)
private val diaYMes = DateTimeFormatter.ofPattern("d MMM", es)
private val soloSemana = DateTimeFormatter.ofPattern("EEEE", es)
private val soloMes = DateTimeFormatter.ofPattern("MMMM", es)
private val mesYAno = DateTimeFormatter.ofPattern("MMMM yyyy", es)

/** «8:00», de «08:00». */
fun horaAgenda(h: String) = h.removePrefix("0")

fun aLasAgenda(h: String) = horaAgenda(h).let { if (it.startsWith("1:")) "a la $it" else "a las $it" }

/** «hoy», «mañana», «el jueves 5» o, si es de otro mes, «el lunes 7 de diciembre». */
fun diaAgenda(dia: LocalDate, hoy: LocalDate): String = when (ChronoUnit.DAYS.between(hoy, dia)) {
    0L -> "hoy"
    1L -> "mañana"
    -1L -> "ayer"
    else -> "el " + (if (YearMonth.from(dia) == YearMonth.from(hoy)) conDia else conMes).format(dia)
}

/** «jue 12 nov», para una píldora. */
fun diaBreveAgenda(dia: LocalDate): String = breve.format(dia).replace(".", "")

fun semanaAgenda(dia: LocalDate): String = soloSemana.format(dia).mayuscula()

fun mesAgenda(mes: YearMonth, hoy: LocalDate): String = (if (mes.year == hoy.year) soloMes else mesYAno).format(mes).mayuscula()

/** Entera en su línea: «en 1 h 36 / min» no se lee. */
fun faltaAgenda(desde: LocalDateTime, hasta: LocalDateTime): String {
    // Por arriba: a las 9:59 y pico falta 1 minuto, y no 0.
    val m = (ChronoUnit.SECONDS.between(desde, hasta) + 59) / 60
    return when {
        m < 60 -> "en\u00a0$m\u00a0min"
        m % 60 == 0L -> "en\u00a0${m / 60}\u00a0h"
        else -> "en\u00a0${m / 60}\u00a0h\u00a0${m % 60}\u00a0min"
    }
}

/** Debajo de lo que viene: «A las 17:00, en 2 h 10 min». */
fun vieneAgenda(f: AgendaFila, dia: LocalDate, ahora: LocalDateTime): String {
    val h = f.hora!!
    val hoy = ahora.toLocalDate()
    return if (dia == hoy) "${aLasAgenda(h)}, ${faltaAgenda(ahora, dia.atTime(LocalTime.parse(h)))}".mayuscula()
    else "${diaAgenda(dia, hoy)} ${aLasAgenda(h)}".mayuscula()
}

/** Debajo del título, en su día. */
fun pieAgenda(f: AgendaFila.Suceso): String {
    val s = f.suceso
    val hasta = f.hasta
    val dias = s.ultimo?.takeIf { s.empieza == null }?.let { ChronoUnit.DAYS.between(LocalDate.parse(s.dia), LocalDate.parse(it)) + 1 }
    return listOfNotNull(
        when {
            dias != null -> "Día ${ChronoUnit.DAYS.between(LocalDate.parse(s.dia), f.dia) + 1} de $dias"
            hasta != null && (f.hora == null || s.rutina) -> "Hasta ${aLasAgenda(hasta).removePrefix("a ")}"
            f.hora == null && s.empieza != null -> "Todo el día"
            else -> null
        },
        s.lugar?.takeIf { !s.rutina }, s.repite?.takeIf { s.esTarea },
    ).joinToString(" · ")
}

/** Lo que está pasando: «Ahora, hasta las 17:45» o, si no acaba hoy, «Ahora, hasta el viernes 6 a las 14:00». */
fun pasaAgenda(s: AgendaSuceso, hoy: LocalDate): String {
    val a = s.acaba ?: return "Ahora"
    val dia = s.ultimo?.let(LocalDate::parse)?.takeIf { it > hoy } ?: return "Ahora, hasta ${aLasAgenda(a).removePrefix("a ")}"
    return "Ahora, hasta ${diaAgenda(dia, hoy)} ${aLasAgenda(a)}"
}

/** «Pasa a mañana», «Pasa al jueves 5». */
fun pasaAAgenda(dia: LocalDate, hoy: LocalDate) = "Pasa a ${diaAgenda(dia, hoy)}".replace("a el ", "al ")

/** Por qué no ha podido ser. En un choque, también para cuándo es ahora: puede ser lo único distinto. */
fun motivoAgenda(no: AgendaNo, hoy: LocalDate): String {
    no.otro?.let { return "${no.motivo} ${cuandoAgenda(it)}." }
    val otra = no.otra?.takeIf { !it.hecha } ?: return no.motivo
    return "${no.motivo} ${paraAgenda(otra, hoy) ?: "Sin fecha"}."
}

/** En su ficha: «Martes 3 de noviembre, de 22:00 a 1:00». */
fun cuandoAgenda(s: AgendaSuceso): String {
    val dia = LocalDate.parse(s.dia)
    val ultimo = s.ultimo?.let(LocalDate::parse)
    val de = s.empieza
    val a = s.acaba
    return when {
        de == null && ultimo != null -> "Del ${conMes.format(dia)} al ${conMes.format(ultimo)}"
        de == null -> "${conMes.format(dia)}, todo el día"
        a == null -> "${conMes.format(dia)}, ${aLasAgenda(de)}"
        // Uno que acaba de madrugada es de esa noche.
        ultimo != null && (ultimo > dia.plusDays(1) || a > de) -> "Del ${conMes.format(dia)} ${aLasAgenda(de)} al ${conMes.format(ultimo)} ${aLasAgenda(a)}"
        else -> "${conMes.format(dia)}, de ${horaAgenda(de)} a ${horaAgenda(a)}"
    }.mayuscula()
}

/** De una que ya se ha pasado. */
fun eraParaAgenda(t: AgendaTarea, hoy: LocalDate): String {
    val dia = LocalDate.parse(t.dia)
    val h = t.hora
    return when {
        dia == hoy && h != null -> "Era para ${aLasAgenda(h).removePrefix("a ")}"
        else -> "Era para ${diaAgenda(dia, hoy)}"
    }
}

/** Lo mismo, en la columna de las horas: «ayer», «vie 30» o, si es de otro año o hace mucho, «30 oct». */
fun vencioAgenda(t: AgendaTarea, hoy: LocalDate): String {
    val dia = LocalDate.parse(t.dia)
    val hace = ChronoUnit.DAYS.between(dia, hoy)
    return when {
        hace == 0L -> horaAgenda(t.hora.orEmpty())
        hace == 1L -> "ayer"
        hace < 28 -> semanaYDia.format(dia).replace(".", "")
        else -> diaYMes.format(dia).replace(".", "")
    }
}

fun vencidasAgenda(n: Int) = if (n == 1) "1 vencida" else if (n == 0) "Vencidas" else "$n vencidas"

/** Debajo de una tarea que no está bajo su día. */
fun paraAgenda(t: AgendaTarea, hoy: LocalDate): String? {
    val dia = t.dia?.let(LocalDate::parse) ?: return null
    return listOfNotNull(diaAgenda(dia, hoy), t.hora?.let(::aLasAgenda)).joinToString(" ").mayuscula()
}

fun cumpleAgenda(c: AgendaCumple) = c.edad?.let { "${c.nombre} cumple $it" } ?: "Cumpleaños de ${c.nombre}"

fun envioAgenda(e: AgendaEnvio, hoy: LocalDate): String {
    val estado = when (e.estado) {
        "ordered" -> "Pedido"
        "out_for_delivery" -> "En reparto"
        "problem" -> "Con una incidencia"
        "pickup" -> "Para recoger"
        else -> "En camino"
    }
    val llega = e.llega?.let { runCatching { LocalDate.parse(it) }.getOrNull() }?.takeIf { it >= hoy && e.estado != "pickup" }
    return listOfNotNull(estado, e.transportista.takeIf { e.tienda != null }, llega?.let { "llega ${diaAgenda(it, hoy)}" }).joinToString(" · ")
}

/** El lunes que viene. */
fun semanaQueViene(hoy: LocalDate): LocalDate = hoy.with(TemporalAdjusters.next(DayOfWeek.MONDAY))

/** Los días que vienen: los que tienen algo, uno a uno, y los libres seguidos, juntos. */
sealed interface TramoAgenda {
    data class Dia(val dia: AgendaUnDia) : TramoAgenda
    data class Libres(val de: LocalDate, val a: LocalDate) : TramoAgenda
}

fun tramosAgenda(dias: List<AgendaUnDia>): List<TramoAgenda> = dias.fold(emptyList()) { l, d ->
    val u = l.lastOrNull()
    when {
        !d.vacio -> l + TramoAgenda.Dia(d)
        u is TramoAgenda.Libres && u.a.plusDays(1) == d.dia -> l.dropLast(1) + u.copy(a = d.dia)
        else -> l + TramoAgenda.Libres(d.dia, d.dia)
    }
}

fun libresAgenda(t: TramoAgenda.Libres): String {
    val (de, a) = listOf(t.de, t.a).map { semanaYDia.format(it).replace(".", "") }
    return when (ChronoUnit.DAYS.between(t.de, t.a)) {
        0L -> "$de: nada"
        1L -> "$de y $a: nada"
        else -> "Del $de al $a: nada"
    }.mayuscula()
}

/** Para TalkBack, en el mes. */
fun celdaAgenda(d: AgendaUnDia, hoy: LocalDate): String {
    val n = d.filas.size + d.cumples.size
    return listOfNotNull("hoy".takeIf { d.dia == hoy }, conMes.format(d.dia), if (n == 0) "nada" else if (n == 1) "1 cosa" else "$n cosas").joinToString(", ")
}
