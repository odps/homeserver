package io.github.odps.homeserver.ui

import io.github.odps.homeserver.enlaceEn
import io.github.odps.homeserver.nucleo.LeerBloque
import io.github.odps.homeserver.nucleo.LeerFila
import io.github.odps.homeserver.nucleo.quedaDeLeer
import java.text.Normalizer
import java.time.LocalDate
import java.time.format.DateTimeFormatter
import java.util.Locale

// Cómo se cuenta lo guardado para leer, y el texto en filas para el lector.

private val conAno = DateTimeFormatter.ofPattern("d 'de' MMMM 'de' yyyy", Locale.forLanguageTag("es-ES"))
private val tildes = Regex("\\p{Mn}+")

/** «1 h 5 min». */
fun duraLeer(minutos: Int): String = when {
    minutos < 60 -> "$minutos min"
    minutos % 60 == 0 -> "${minutos / 60} h"
    else -> "${minutos / 60} h ${minutos % 60} min"
}

/** Lo que falta de uno, si ya se ha visto [parte]. Al menos un minuto: si está en la lista, algo queda. */
fun quedaPorLeer(minutos: Int, parte: Float?): Int = quedaDeLeer(minutos, parte)

/** «Quedan 12 min». */
fun faltaLeer(minutos: Int) = "${if (minutos == 1 || minutos == 60) "Queda" else "Quedan"} ${duraLeer(minutos)}"

fun porLeer(n: Int) = if (n == 1) "1 por leer" else "$n por leer"

/** El día de publicación (AAAA-MM-DD). null: no se entiende, y no se dice. */
fun publicadoLeer(dia: String?): String? = dia?.let { runCatching { conAno.format(LocalDate.parse(it)) }.getOrNull() }

private fun String.llano() = Normalizer.normalize(this, Normalizer.Form.NFD).replace(tildes, "").lowercase()

/** Las que tienen todas las palabras de [busca], sin mirar tildes, y se leen en [tope] minutos. */
fun filtraLeer(filas: List<LeerFila>, busca: String, tope: Int?): List<LeerFila> {
    val palabras = busca.llano().split(' ').filter { it.isNotEmpty() }
    return filas.filter { f ->
        (tope == null || f.minutos in 1..tope) &&
            (palabras.isEmpty() || "${f.titulo} ${f.sitio} ${f.extracto.orEmpty()}".llano().let { t -> palabras.all { it in t } })
    }
}

private val sinEsquema = Regex("[\\w-]+(\\.[\\w-]+)+([/?#]\\S*)?")

/** El enlace de lo que se pega: puede venir con su titular, o «ejemplo.com/a», como se escribe a mano. */
fun enlaceEscrito(t: String) = enlaceEn(t) ?: t.trim().let { if (sinEsquema.matches(it)) "https://$it" else it }

/** Una fila del lector. [marca]: el punto o el número, si es de una lista. */
data class TrozoLeer(val tipo: String, val texto: String, val marca: String? = null)

private val TIPOS = setOf("p", "h2", "h3", "quote", "pre", "caption")

private const val LARGO = 1200
private const val ENORME = 4000

/** En trozos que se pintan de una vez: uno solo puede traer el artículo entero. Por los saltos de línea o, si no hay, por las frases. */
private fun enTrozos(t: String): List<String> {
    if (t.length <= LARGO) return listOf(t)
    val salen = ArrayList<String>()
    var i = 0
    while (t.length - i > LARGO) {
        var j = t.lastIndexOf('\n', i + LARGO)
        if (j <= i) j = t.indexOf('\n', i + LARGO)
        if (j < 0 || j - i > ENORME) {
            if (t.length - i <= ENORME) break
            j = t.lastIndexOf(". ", i + ENORME) + 1
            if (j <= i) j = t.lastIndexOf(' ', i + ENORME)
            if (j <= i) j = i + ENORME - if (t[i + ENORME - 1].isHighSurrogate()) 1 else 0
        }
        salen += t.substring(i, j)
        i = if (t[j].isWhitespace()) j + 1 else j
    }
    salen += t.substring(i)
    return salen.filter { it.isNotBlank() }
}

/** El texto en filas: una lista puede traer miles de cosas, y cada una es la suya. */
class TextoLeer(bloques: List<LeerBloque>) {
    val trozos: List<TrozoLeer> = bloques.flatMap { b ->
        val lista = b.tipo == "ul" || b.tipo == "ol"
        b.texto?.takeIf { it.isNotBlank() }?.let(::enTrozos).orEmpty().map { TrozoLeer(b.tipo.takeIf { t -> t in TIPOS } ?: "p", it) } +
            b.cosas.flatMapIndexed { i, c ->
                enTrozos(c).mapIndexed { k, t -> if (lista) TrozoLeer("li", t, if (k > 0) "" else if (b.tipo == "ol") "${i + 1}." else "•") else TrozoLeer("p", t) }
            }
    }

    // Letras hasta cada trozo.
    private val letras = trozos.runningFold(0) { n, t -> n + t.texto.length }

    /** Cuánto del texto son los [enteros] primeros trozos y esa [parte] del siguiente. */
    fun visto(enteros: Int, parte: Float = 0f): Float {
        if (enteros >= trozos.size) return 1f
        val n = enteros.coerceAtLeast(0)
        return (letras[n] + trozos[n].texto.length * parte.coerceIn(0f, 1f)) / letras.last().coerceAtLeast(1)
    }
}
