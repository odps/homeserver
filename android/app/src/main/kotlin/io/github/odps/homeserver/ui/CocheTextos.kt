package io.github.odps.homeserver.ui

import io.github.odps.homeserver.nucleo.CocheApunte
import io.github.odps.homeserver.nucleo.CocheEstado
import io.github.odps.homeserver.nucleo.CocheGasolineras
import io.github.odps.homeserver.nucleo.CocheMes
import io.github.odps.homeserver.nucleo.CocheQueda
import io.github.odps.homeserver.nucleo.CocheRepostaje
import io.github.odps.homeserver.nucleo.CocheTarea
import io.github.odps.homeserver.nucleo.CocheVehiculo
import io.github.odps.homeserver.nucleo.cocheCifra
import io.github.odps.homeserver.nucleo.cocheDia
import io.github.odps.homeserver.nucleo.cocheHoy
import io.github.odps.homeserver.nucleo.cochePrecio
import java.time.LocalDate
import java.time.YearMonth
import java.time.format.TextStyle
import java.time.temporal.ChronoUnit.DAYS
import java.util.Locale

// Cómo se cuenta el coche.

fun cocheEuros(centimos: Long) = "${cocheCifra(centimos / 100.0, 2)} €"

private fun dias(n: Long) = when {
    n == 0L -> "hoy"
    n == 1L -> "mañana"
    n == -1L -> "ayer"
    n < 0 -> "hace ${-n} días"
    n <= 60 -> "en $n días"
    n < 730 -> "en ${Math.round(n / 30.44)} meses"
    else -> "en ${Math.round(n / 365.25)} años"
}

/** Con fecha y con km, si manda lo segundo. */
private fun aprietanLosKm(t: CocheTarea, hoy: LocalDate) = t.dia != null && t.km != null && when (t.estado(hoy)) {
    CocheEstado.VENCIDA -> t.dia!! >= hoy
    CocheEstado.PRONTO -> t.dia!! > hoy.plusDays(30)
    CocheEstado.BIEN -> false
}

/** Al lado de su nombre, solo la que aprieta: «Venció hace 5 días», «En 9 días», «Faltan ≈ 1.600 km». */
fun cocheEnCorto(t: CocheTarea, kmHoy: Int, hoy: LocalDate): String {
    t.hecha?.let { return "Hecho · por mandar" }
    val dia = t.dia?.takeIf { !aprietanLosKm(t, hoy) }
    val km = t.km
    return when {
        dia != null -> DAYS.between(hoy, dia).let { n -> (if (n < 0) "Venció ${dias(n)}" else if (n < 2) "Vence ${dias(n)}" else dias(n)).mayuscula() }
        km == null -> "Sin fecha"
        km > kmHoy -> "Faltan ≈ ${cocheCifra(km - kmHoy)} km"
        else -> "Tocaba a los ${cocheCifra(km)} km"
    }
}

/** Cuándo toca, una línea por cada forma de vencer: primero la que aprieta, que es la que va en color. Los km de hoy son estimados. */
fun cocheCuando(t: CocheTarea, kmHoy: Int, hoy: LocalDate): List<String> {
    t.hecha?.let { h ->
        return listOf("Hecho${if (h.dia == hoy) "" else " el ${cocheDia(h.dia, hoy)}"} · por mandar", t.dia?.let { "La próxima, el ${cocheDia(it, hoy)}" }).filterNotNull()
    }
    return listOfNotNull(
        t.dia?.let {
            val n = DAYS.between(hoy, it)
            when (n) {
                0L, 1L -> "Vence ${dias(n)}"
                else -> "${if (n < 0) "Venció el" else "El"} ${cocheDia(it, hoy)}, ${dias(n)}"
            }
        },
        t.km?.let { if (it > kmHoy) "A los ${cocheCifra(it)} km, faltan ≈ ${cocheCifra(it - kmHoy)}" else "Tocaba a los ${cocheCifra(it)} km" },
    ).let { if (aprietanLosKm(t, hoy)) it.reversed() else it }.ifEmpty { listOf("Sin fecha") }
}

/** De dónde salen los km de hoy. */
fun cocheDeDonde(c: CocheVehiculo, hoy: LocalDate): String {
    val cuando = if (c.ultimoDia >= hoy) "hoy" else "el ${cocheDia(c.ultimoDia, hoy)}"
    val alDia = c.kmAlDia
    return if (alDia == null || c.ultimoDia >= hoy) "Apuntados $cuando" else "Estimados: unos ${cocheCifra(alDia)} al día desde los ${cocheCifra(c.ultimoKm)} apuntados $cuando"
}

/** Que no se separen el ≈ de su cifra, ni un número de lo que cuenta: «20 dic», «5 días». */
fun cocheSinPartir(s: String) = s.replace(Regex("≈ |(?<=\\d) (?=\\p{L})")) { it.value.replace(' ', '\u00a0') }

fun cocheLinea(r: CocheRepostaje, unidad: String) = "${cocheCifra(r.litros, 2)} $unidad · ${cocheCifra(r.precio, 3)} €/$unidad"

/** Lo que se dice al apuntar un repostaje. */
fun cocheHaSalido(q: CocheQueda<CocheRepostaje>, a: CocheApunte, unidad: String): String {
    val precio = "${cocheCifra(cochePrecio(a.centimos, a.litros), 3)} €/$unidad"
    return when (q) {
        is CocheQueda.Bien -> q.valor?.consumo?.let { "${cocheCifra(it, 1)} $unidad/100 km · $precio" } ?: "Apuntado: $precio"
        CocheQueda.Espera -> "Apuntado: $precio. El consumo, en cuanto llegue a tu servidor."
        is CocheQueda.Mal -> "No se ha guardado: ${q.motivo}"
    }
}

/** Y al dar algo por hecho. */
fun cocheHechaDicho(q: CocheQueda<CocheTarea>, nombre: String, hoy: LocalDate) = when (q) {
    is CocheQueda.Bien -> q.valor?.let { t ->
        val cuando = listOfNotNull(t.dia?.let { "el ${cocheDia(it, hoy)}" }, t.km?.let { "a los ${cocheCifra(it)} km" }).joinToString(" o ")
        if (cuando.isEmpty()) "$nombre: hecho, y sin próxima fecha." else "$nombre: hecho. La próxima, $cuando."
    } ?: "$nombre: hecho."
    CocheQueda.Espera -> "$nombre: hecho. Se manda solo en cuanto se pueda."
    is CocheQueda.Mal -> "No se ha guardado: ${q.motivo}"
}

private val es: Locale = Locale.forLanguageTag("es-ES")

/** «Noviembre», y con el año si no es el de hoy. */
fun cocheMes(m: CocheMes, hoy: LocalDate): String = runCatching {
    val y = YearMonth.parse(m.mes)
    if (y == YearMonth.from(hoy)) "Este mes" else y.month.getDisplayName(TextStyle.FULL, es).mayuscula() + if (y.year == hoy.year) "" else " de ${y.year}"
}.getOrDefault(m.mes)

fun cocheInicial(m: CocheMes): String = m.mes.substringAfter('-').toIntOrNull()?.let { "EFMAMJJASOND".getOrNull(it - 1) }?.toString().orEmpty()

/** Los precios pueden ser de hace días: se dice siempre. true: hay que fijarse. */
fun cocheDeCuando(g: CocheGasolineras, hoy: LocalDate): Pair<String, Boolean> {
    val dia = cocheHoy(g.de)
    return when (DAYS.between(dia, hoy)) {
        in Long.MIN_VALUE..0L -> "Precios de hoy" to false
        1L -> "Precios de ayer" to false
        else -> "Precios del ${cocheDia(dia, hoy)}, ${dias(DAYS.between(hoy, dia))}: pueden haber cambiado" to true
    }
}
