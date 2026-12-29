package io.github.odps.homeserver.ui

import java.time.Duration
import java.time.Instant
import java.time.LocalDate
import java.time.ZoneId
import java.time.ZonedDateTime
import java.time.format.DateTimeFormatter
import java.util.Locale

private val es: Locale = Locale.forLanguageTag("es-ES")
private val larga = DateTimeFormatter.ofPattern("EEEE, d 'de' MMMM", es)
private val hora = DateTimeFormatter.ofPattern("H:mm", es)

fun String.mayuscula() = replaceFirstChar { it.titlecase(es) }

fun saludo(ahora: ZonedDateTime) = when (ahora.hour) {
    in 6..13 -> "Buenos días"
    in 14..20 -> "Buenas tardes"
    else -> "Buenas noches"
}

/** «Lunes, 28 de diciembre». */
fun diaLargo(dia: LocalDate): String = larga.format(dia).mayuscula()

/** Un día del servidor (AAAA-MM-DD). Si no se entiende, tal cual. */
fun diaLargo(dia: String): String = runCatching { diaLargo(LocalDate.parse(dia)) }.getOrDefault(dia)

fun horaDe(t: Instant, zona: ZoneId): String = hora.format(t.atZone(zona))

/** «hace 3 h», como en la web. */
fun hace(t: Instant, ahora: Instant): String {
    val d = Duration.between(t, ahora)
    return when {
        d.toMinutes() < 1 -> "ahora mismo"
        d.toHours() < 1 -> "hace ${d.toMinutes()} min"
        d.toDays() < 1 -> "hace ${d.toHours()} h"
        d.toDays() < 2 -> "ayer"
        else -> "hace ${d.toDays()} días"
    }
}

/** El día de un aviso, para agrupar. */
fun diaCercano(dia: LocalDate, hoy: LocalDate): String = when (dia) {
    hoy -> "Hoy"
    hoy.minusDays(1) -> "Ayer"
    else -> diaLargo(dia)
}

/** Cuándo vuelve un aviso pospuesto: «Vuelve mañana a las 9:00». */
fun vuelveA(t: Instant, ahora: ZonedDateTime): String {
    val z = t.atZone(ahora.zone)
    val dia = when (z.toLocalDate()) {
        ahora.toLocalDate() -> ""
        ahora.toLocalDate().plusDays(1) -> "mañana "
        else -> "el ${larga.format(z)} "
    }
    return "Vuelve $dia${aLas(z)}"
}

private fun aLas(z: ZonedDateTime) = "${if (z.hour == 1) "a la" else "a las"} ${hora.format(z)}"

/** De cuándo es lo que se ve sin red: «De esta mañana a las 6:02». */
fun deCuando(t: Instant, ahora: ZonedDateTime): String {
    val z = t.atZone(ahora.zone)
    val dia = z.toLocalDate()
    val h = z.hour
    val cuando = when (dia) {
        ahora.toLocalDate() -> when {
            h < 6 -> "esta madrugada"
            h < 14 -> "esta mañana"
            h < 21 -> "esta tarde"
            else -> "esta noche"
        }
        ahora.toLocalDate().minusDays(1) -> "ayer"
        else -> "el ${larga.format(dia)}"
    }
    return "De $cuando ${aLas(z)}".replace("De el ", "Del ")
}
