package io.github.odps.homeserver.ui

import io.github.odps.homeserver.nucleo.PapelesDoc
import io.github.odps.homeserver.nucleo.PapelesEstado
import io.github.odps.homeserver.nucleo.PapelesLista
import io.github.odps.homeserver.nucleo.en
import io.github.odps.homeserver.nucleo.estado
import io.github.odps.homeserver.nucleo.faltan
import java.text.NumberFormat
import java.time.LocalDate
import java.time.Period
import java.time.format.DateTimeFormatter
import java.util.Locale
import kotlin.math.abs

private val es: Locale = Locale.forLanguageTag("es-ES")
private val larga = DateTimeFormatter.ofPattern("d 'de' MMMM 'de' uuuu", es)
private val deEscribir = DateTimeFormatter.ofPattern("dd/MM/uuuu", es)
private val meses = "ene feb mar abr may jun jul ago sep oct nov dic".split(' ')

/** «15 de enero de 2028». */
fun fechaLargaPapeles(d: LocalDate): String = larga.format(d)

/** «15 ene 2028». A mano: cada Android abrevia los meses a su manera. */
fun fechaCortaPapeles(d: LocalDate) = "${d.dayOfMonth} ${meses[d.monthValue - 1]} ${d.year}"

/** Como se escribe en su campo. */
fun fechaEscritaPapeles(d: LocalDate): String = deEscribir.format(d)

private fun cuantos(n: Int, uno: String, varios: String) = if (n == 1) uno else varios

/** Lo que falta o lo que hace, en grande: «Faltan · 12 · días». */
data class CuentaPapeles(val antes: String, val cifra: String, val unidad: String) {
    val seguido get() = listOf(antes, cifra, unidad).filter { it.isNotEmpty() }.joinToString(" ")
}

/** En días mientras se cuentan; después, los meses o los años enteros. */
fun cuentaPapeles(caduca: LocalDate, hoy: LocalDate): CuentaPapeles {
    val dias = PapelesDoc("", caduca = caduca).faltan(hoy)!!
    if (dias == 0L) return CuentaPapeles("Caduca", "hoy", "")
    val entre = if (dias < 0) Period.between(caduca, hoy) else Period.between(hoy, caduca)
    val (n, que) = when {
        abs(dias) <= 90 -> abs(dias).toInt() to cuantos(abs(dias).toInt(), "día", "días")
        entre.years < 2 -> entre.toTotalMonths().toInt() to "meses"
        else -> entre.years to "años"
    }
    return CuentaPapeles(if (dias < 0) "Hace" else cuantos(n, "Falta", "Faltan"), "$n", que)
}

/** «1 caducado · 2 caducan pronto». */
fun resumenPapeles(l: PapelesLista, hoy: LocalDate): String {
    val mal = l.en(PapelesEstado.CADUCADO, hoy).size
    val pronto = l.en(PapelesEstado.PRONTO, hoy).size
    return listOfNotNull(
        "$mal ${cuantos(mal, "caducado", "caducados")}".takeIf { mal > 0 },
        "$pronto ${cuantos(pronto, "caduca", "caducan")} pronto".takeIf { pronto > 0 },
    ).ifEmpty { listOf("${l.docs.size} ${cuantos(l.docs.size, "papel", "papeles")}") }.joinToString(" · ")
}

/** «Caduca el…» o «Caducó el…». */
fun cuandoCaducaPapeles(d: PapelesDoc, hoy: LocalDate): String {
    val dia = d.caduca ?: return "No caduca"
    return "${if (d.estado(hoy, 0) == PapelesEstado.CADUCADO) "Caducó" else "Caduca"} el ${fechaLargaPapeles(dia)}"
}

/** De una fecha que se puso aquí y ha cambiado también en otro sitio. */
fun choquePapeles(hay: LocalDate?, mia: LocalDate): String =
    "${if (hay == null) "En otro sitio le han quitado la caducidad" else "Se ha renovado en otro sitio hasta el ${fechaLargaPapeles(hay)}"}. Tú pusiste el ${fechaLargaPapeles(mia)}."

/** «Cada año», «Cada 18 meses». */
fun cadaCuantoPapeles(meses: Int): String = when {
    meses == 1 -> "Cada mes"
    meses == 12 -> "Cada año"
    meses % 12 == 0 -> "Cada ${meses / 12} años"
    else -> "Cada $meses meses"
}

/** «60, 30 y 7 días antes». */
fun avisosPapeles(dias: List<Int>): String = when (dias.size) {
    0 -> "Sin avisos"
    1 -> "${dias[0]} ${cuantos(dias[0], "día", "días")} antes"
    else -> "${dias.dropLast(1).joinToString(", ")} y ${dias.last()} días antes"
}

fun eurosPapeles(centimos: Long): String = NumberFormat.getCurrencyInstance(es).apply {
    currency = java.util.Currency.getInstance("EUR")
    if (centimos % 100 == 0L) maximumFractionDigits = 0
}.format(centimos / 100.0)

fun ficherosPapeles(n: Int) = "$n ${cuantos(n, "archivo", "archivos")}"
