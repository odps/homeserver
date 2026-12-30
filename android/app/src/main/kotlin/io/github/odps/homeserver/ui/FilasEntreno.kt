package io.github.odps.homeserver.ui

import io.github.odps.homeserver.nucleo.EntrenoHoy
import io.github.odps.homeserver.nucleo.EntrenoPlan
import io.github.odps.homeserver.nucleo.EntrenoRutina
import io.github.odps.homeserver.nucleo.EntrenoSerie
import io.github.odps.homeserver.nucleo.EntrenoTipo
import java.math.BigDecimal
import java.time.Duration
import java.time.Instant
import java.time.LocalDate
import java.time.format.DateTimeFormatter
import java.util.Locale
import kotlin.math.roundToInt

// Cómo se cuenta un entreno, y qué se propone para la siguiente serie.

private val diaCorto = DateTimeFormatter.ofPattern("d MMM", Locale.forLanguageTag("es-ES"))
private val decimal = Regex("(?<=\\d)\\.(?=\\d)")

fun numEntreno(v: Double): String = BigDecimal.valueOf(v).stripTrailingZeros().toPlainString().replace('.', ',')

/** Lo que escribe la persona: «62,5». null si no es un número. */
fun leeNumEntreno(s: String): Double? = s.trim().replace(',', '.').toDoubleOrNull()?.takeIf { it.isFinite() && it >= 0 }

/** Que «75 kg» o «RIR 2» no se partan entre dos líneas. */
fun sinPartir(s: String) = s.split(" · ").joinToString(" · ") { it.replace(' ', '\u00a0') }

/** Los números del servidor van con punto: «3×6 · 62.5 kg». */
fun conComas(s: String) = s.replace(decimal, ",")

/** Lo que se está apuntando. [cantidad]: repeticiones, segundos o metros. Con [kg] a 0, sin peso. */
data class AjusteEntreno(val cantidad: Double, val kg: Double, val rir: Int?) {
    fun serie(tipo: EntrenoTipo, de: EntrenoSerie = EntrenoSerie()) = de.copy(
        repes = cantidad.roundToInt().takeIf { tipo == EntrenoTipo.REPES },
        segundos = cantidad.roundToInt().takeIf { tipo == EntrenoTipo.TIEMPO },
        metros = cantidad.takeIf { tipo == EntrenoTipo.DISTANCIA },
        kg = kg.takeIf { it > 0 }, rir = rir,
    )
}

fun EntrenoSerie.ajuste() = AjusteEntreno(segundos?.toDouble() ?: metros ?: repes?.toDouble() ?: 0.0, kg ?: 0.0, rir)

/** Cómo se midió una ya hecha: aunque la rutina pida otra cosa. */
fun EntrenoSerie.tipo(si: EntrenoTipo) = when {
    segundos != null -> EntrenoTipo.TIEMPO
    metros != null -> EntrenoTipo.DISTANCIA
    repes != null -> EntrenoTipo.REPES
    else -> si
}

/** La última que se ha hecho: [mia], si se ha apuntado aquí. Una dicha a Talia puede venir detrás sin ser de después. */
fun ultimaEntreno(hechas: List<EntrenoSerie>, mia: String?) = hechas.find { it.id == mia } ?: hechas.lastOrNull()

/** Lo previsto, con el peso de la serie anterior: si hoy se ha cambiado, se sigue con él. */
fun propuestaEntreno(p: EntrenoPlan, anterior: EntrenoSerie?) =
    p.propuesta.ajuste().run { if (anterior == null) this else copy(kg = anterior.kg ?: 0.0) }

/** De disco en disco. Por debajo de 10 kg son mancuernas, que van de una en una. */
fun masPeso(kg: Double) = kg + if (kg < 10) 1.0 else 2.5
fun menosPeso(kg: Double) = (kg - if (kg <= 10) 1.0 else 2.5).coerceAtLeast(0.0)

fun pasoEntreno(t: EntrenoTipo) = if (t == EntrenoTipo.REPES) 1.0 else 5.0
fun unidadEntreno(t: EntrenoTipo) = when (t) {
    EntrenoTipo.REPES -> "reps"
    EntrenoTipo.TIEMPO -> "s"
    EntrenoTipo.DISTANCIA -> "m"
}

/** «6 × 62,5 kg · RIR 2», «40 s», «25 m · 22 kg». */
fun textoSerie(s: EntrenoSerie, porLado: Boolean = false): String {
    val kg = s.kg?.takeIf { it > 0 }?.let { "${numEntreno(it)} kg" + if (porLado) " por lado" else "" }
    val hecho = when {
        s.segundos != null -> listOfNotNull("${s.segundos} s", kg)
        s.metros != null -> listOfNotNull("${numEntreno(s.metros!!)} m", kg)
        s.repes != null && kg != null -> listOf("${s.repes} × $kg")
        else -> listOfNotNull(s.repes?.let { "$it reps" }, kg)
    }
    return (hecho + listOfNotNull(s.rir?.let { "RIR $it" })).joinToString(" · ").ifEmpty { "Sin apuntar" }
}

/** La que se está haciendo, si no es la que toca: la elegida, o de la que ya hay algo apuntado. */
fun rutinaAhora(v: EntrenoHoy, elegida: String?, hoy: LocalDate): EntrenoRutina? {
    val toca = v.rutinaDe(hoy)
    return v.rutinas.find { it.id == elegida }
        ?: toca?.takeIf { hechasDe(it, v) > 0 }
        ?: v.rutinas.maxByOrNull { hechasDe(it, v) }?.takeIf { hechasDe(it, v) > 0 }
        ?: toca
}

/** Series hechas de las que tocan. Las de más no cuentan. */
fun hechasDe(r: EntrenoRutina, v: EntrenoHoy) = r.ejercicios.sumOf { minOf(v.hechas(it.clave).size, it.series) }
fun seriesDe(r: EntrenoRutina) = r.ejercicios.sumOf { it.series }

/** El primer ejercicio con series por hacer, empezando en [desde] y dando la vuelta. null: están todas. */
fun faltaEntreno(r: EntrenoRutina, v: EntrenoHoy, desde: Int = 0): Int? {
    val n = r.ejercicios.size
    return (0 until n).map { (desde + it) % n }.firstOrNull { i -> r.ejercicios[i].let { v.hechas(it.clave).size < it.series } }
}

/** Tres cuartos de minuto por serie y su descanso, de cinco en cinco. */
fun minutosEntreno(r: EntrenoRutina) = (r.ejercicios.sumOf { it.series * (45 + it.descanso) } / 300.0).roundToInt().coerceAtLeast(1) * 5

fun duraEntreno(de: Instant, a: Instant): String {
    val m = Duration.between(de, a).toMinutes().coerceAtLeast(0)
    return if (m < 60) "$m min" else "${m / 60} h" + if (m % 60 > 0) " ${m % 60} min" else ""
}

fun cuentaAtras(quedan: Long): String = ((quedan + 999) / 1000).coerceAtLeast(0).let { "%d:%02d".format(it / 60, it % 60) }

fun cuantasSeries(n: Int) = if (n == 1) "1 serie" else "$n series"
fun cuantosEjercicios(n: Int) = if (n == 1) "1 ejercicio" else "$n ejercicios"

/** «hoy», «ayer» o «27 oct». */
fun diaEntreno(dia: String, hoy: LocalDate): String {
    val d = runCatching { LocalDate.parse(dia) }.getOrNull() ?: return dia
    return when (d) {
        hoy -> "hoy"
        hoy.minusDays(1) -> "ayer"
        else -> diaCorto.format(d)
    }
}

/** «+0,3», «−0,6», «igual». */
fun cambioEntreno(v: Double) = if (v == 0.0) "igual" else (if (v > 0) "+" else "−") + numEntreno(kotlin.math.abs(v))

fun finDelEntreno(hechas: Int, tocaban: Int) = when {
    hechas >= tocaban -> "Todo lo que tocaba, hecho."
    hechas * 2 >= tocaban -> "Lo que se hace cuenta. El resto, otro día."
    else -> "Corto, pero hecho."
}
