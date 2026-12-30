package io.github.odps.homeserver.ui

import io.github.odps.homeserver.nucleo.SeriesCapitulo
import io.github.odps.homeserver.nucleo.SeriesFila
import io.github.odps.homeserver.nucleo.SeriesMarca
import io.github.odps.homeserver.nucleo.SeriesZona
import java.text.Normalizer
import java.time.Instant
import java.time.LocalDate

// Cómo se cuentan las series. Los días y las horas, de Madrid, como en la web.

fun porVerSeries(n: Int) = when (n) {
    0 -> "Al día"
    1 -> "1 capítulo por ver"
    else -> "$n capítulos por ver"
}

fun quedanSeries(n: Int) = if (n == 1) "Solo te queda este" else "Te quedan $n"

/** «3×04», para la vista; el [SeriesCapitulo.codigo] se lee mejor en voz alta. */
val SeriesCapitulo.aLaVista get() = codigo.replace('x', '×')

/** TVmaze pone «TBA» cuando aún no tiene nombre. */
val SeriesCapitulo.titulo get() = nombre?.takeIf { it.isNotBlank() && it != "TBA" }

fun estrenoDe(c: SeriesCapitulo) = when {
    c.numero != 1 -> null
    c.temporada == 1 -> "Estreno de la serie"
    else -> "Estreno de la temporada ${c.temporada}"
}

/** «hoy a las 21:00», «mañana», «el viernes 15 de enero». null: no se sabe. */
fun cuandoSale(c: SeriesCapitulo, ahora: Instant): String? {
    val dia = c.dia?.let { runCatching { LocalDate.parse(it) }.getOrNull() } ?: return null
    val cual = when (val d = cercaDe(dia, ahora)) {
        "Hoy", "Mañana", "Ayer" -> d.lowercase()
        else -> "el ${d.replaceFirstChar { it.lowercase() }.replace(", ", " ")}"
    }
    return cual + c.hora?.let { " ${if (horaDe(it, SeriesZona).startsWith("1:")) "a la" else "a las"} ${horaDe(it, SeriesZona)}" }.orEmpty()
}

/** Un día de «Próximos»: «Hoy», «Mañana», «Viernes, 15 de enero». */
fun diaDeEstreno(dia: String, ahora: Instant) = runCatching { cercaDe(LocalDate.parse(dia), ahora) }.getOrDefault(dia)

private fun cercaDe(dia: LocalDate, ahora: Instant): String {
    val hoy = ahora.atZone(SeriesZona).toLocalDate()
    return if (dia == hoy.plusDays(1)) "Mañana" else diaCercano(dia, hoy).let { if (dia.year == hoy.year || dia == hoy.minusDays(1)) it else "$it de ${dia.year}" }
}

/** Qué se espera de una que va al día. */
fun loSiguiente(s: SeriesFila, ahora: Instant): String {
    val c = s.proximo(ahora) ?: return if (s.acabada) "Vista entera" else "Aún no hay fecha"
    return listOfNotNull(c.aLaVista, cuandoSale(c, ahora)).joinToString(", ")
}

/** El estado de la serie, no el de la persona. */
fun emisionDe(s: SeriesFila) = when (s.emision) {
    "running" -> "En emisión"
    "ended" -> "Ya ha acabado"
    "undecided" -> "Sin confirmar si sigue"
    "development" -> "En desarrollo"
    else -> null
}

fun vaPor(s: SeriesFila, ahora: Instant): String {
    val quedan = s.quedan(ahora)
    return when {
        s.vistos == 0 -> if (quedan == 1) "1 capítulo" else "$quedan capítulos".takeIf { quedan > 0 } ?: loSiguiente(s, ahora)
        quedan > 0 -> "${s.vistos} de ${s.vistos + quedan} vistos"
        else -> loSiguiente(s, ahora)
    }
}

/** Lo que se dice al marcar, junto a «Deshacer». */
fun dichoAlMarcar(m: SeriesMarca) = dicho(m, if (!m.visto) "sin ver" else if (m.capitulos.size == 1) "visto" else "vistos")

/** Si luego el servidor no ha querido: que no se quede dicho «visto». */
fun dichoAlFallar(m: SeriesMarca) = dicho(m, "no se ha guardado")

private fun dicho(m: SeriesMarca, como: String): String {
    val n = m.capitulos.size
    val cuales = if (n == 1) m.capitulos[0].codigo else "$n capítulos"
    val nombre = m.serie.nombre.let { if (it.length > 32) it.take(31).trimEnd() + "…" else it }
    return "$nombre: $cuales, $como"
}

/** Sin tildes ni mayúsculas: para buscar por el nombre. */
fun llanoSeries(s: String) = Normalizer.normalize(s.trim().lowercase(), Normalizer.Form.NFD).replace(Regex("\\p{Mn}+"), "")
