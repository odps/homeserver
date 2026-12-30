package io.github.odps.homeserver.ui

import io.github.odps.homeserver.nucleo.CasaContador
import io.github.odps.homeserver.nucleo.CasaDia
import io.github.odps.homeserver.nucleo.CasaHora
import io.github.odps.homeserver.nucleo.CasaNivel
import io.github.odps.homeserver.nucleo.CasaTarea
import io.github.odps.homeserver.nucleo.CasaTramo
import io.github.odps.homeserver.nucleo.CasaZona
import java.math.BigDecimal
import java.text.DecimalFormat
import java.text.DecimalFormatSymbols
import java.time.Instant
import java.time.LocalDate
import java.util.Locale

// Cómo se cuenta la casa: precios, tramos, plazos y contadores.

// A mano: con el español de Android, «1234,5» sale sin su punto.
private fun conComa(patron: String) = DecimalFormat(patron, DecimalFormatSymbols(Locale.ROOT).apply { decimalSeparator = ','; groupingSeparator = '.' })

/** «0,172». Uno negativo de casi nada llega como «-0», y es cero. */
fun casaPrecio(p: Double): String = conComa("0.000").format(p).let { if (it == "-0,000") "0,000" else it }

/** «12.555,6». */
fun casaCifra(v: Double): String = conComa("#,##0.###").format(v)

private const val POR_KWH = "€/kWh"

/** Que una cifra y su unidad no se partan entre dos líneas. */
fun casaSinPartir(s: String) = s.replace(Regex("(?<=\\d) (?=h\\b|€)"), "\u00a0").replace("€/kWh", "€/\u2060kWh")

private fun horaDe(t: Instant) = t.atZone(CasaZona).hour

/** «13 a 16 h». Medianoche, al acabar, son las 24. */
private fun deA(desde: Instant, hasta: Instant) = "${horaDe(desde)} a ${finDe(hasta)} h"
private fun finDe(t: Instant) = horaDe(t).let { if (it == 0) 24 else it }
private fun hastaLas(t: Instant) = finDe(t).let { if (it == 1) "hasta la 1 h" else "hasta las $it h" }

fun casaTramo(t: CasaTramo) = "De ${deA(t.desde, t.hasta)}"

fun casaNivel(n: CasaNivel) = when (n) {
    CasaNivel.BARATA -> "barata"
    CasaNivel.MEDIA -> "media"
    CasaNivel.CARA -> "cara"
}

/** Lo que se lee de una barra. */
fun casaHora(h: CasaHora) = "${deA(h.desde, h.hasta)} · ${casaPrecio(h.precio)} $POR_KWH · ${casaNivel(h.nivel)}"

/** El tramo que se señala: el mejor que queda, salvo que ya haya empezado y nada suyo sea barato. */
fun casaRecomienda(d: CasaDia, ahora: Instant): CasaTramo? =
    d.tramo(ahora)?.takeIf { it.desde > ahora || d.horasDe(it).any { h -> h.nivel == CasaNivel.BARATA } }

/** ¿La pongo ya, o espero? Lo mismo que contesta la web. */
fun casaVeredicto(d: CasaDia, ahora: Instant): String {
    val t = d.tramo(ahora) ?: return "La luz, hoy"
    return when {
        casaRecomienda(d, ahora) == null -> "Hoy ya no baja más"
        t.desde <= ahora || d.enCurso(ahora)?.nivel == CasaNivel.BARATA -> "Ahora es buen momento"
        else -> "Mejor, de ${deA(t.desde, t.hasta)}"
    }
}

/** Lo que va tras el precio de ahora: hasta cuándo, o cuánto costará si se espera. */
fun casaYLuego(d: CasaDia, ahora: Instant, manana: CasaTramo?): String? {
    val t = d.tramo(ahora) ?: return null
    return when {
        casaRecomienda(d, ahora) == null -> manana?.let { "mañana, de ${deA(it.desde, it.hasta)}, ${casaPrecio(it.precio)}" }
        t.desde <= ahora -> hastaLas(t.hasta)
        d.enCurso(ahora)?.nivel == CasaNivel.BARATA -> "de ${deA(t.desde, t.hasta)}, ${casaPrecio(t.precio)}"
        else -> "entonces, ${casaPrecio(t.precio)}"
    }
}

/** Para mañana, que aún no se compara con ahora. */
fun casaManana(t: CasaTramo) = "Mejor, de ${deA(t.desde, t.hasta)}, a ${casaPrecio(t.precio)} $POR_KWH"

/** «14–17», encima de su trozo de la tira. */
fun casaCorto(t: CasaTramo) = "${horaDe(t.desde)}–${finDe(t.hasta)}"

/** El día de un vistazo. */
fun casaCifras(d: CasaDia) = "Entre ${casaPrecio(d.horas.minOf { it.precio })} y ${casaPrecio(d.horas.maxOf { it.precio })} · media\u00a0${casaPrecio(d.horas.map { it.precio }.average())}"

fun casaSiBastanDos(t: CasaTramo, ahora: Instant): String {
    val cuando = if (t.desde <= ahora) "ahora, ${hastaLas(t.hasta)}" else "de ${deA(t.desde, t.hasta)}"
    return "Si te bastan 2 horas: $cuando, a ${casaPrecio(t.precio)}"
}

/** Cuando faltan los precios de ese día. [sinRed]: no se ha podido preguntar. */
fun casaSinPrecios(manana: Boolean, ahora: Instant, sinRed: Boolean): String {
    val t = ahora.atZone(CasaZona)
    return when {
        manana && t.hour * 60 + t.minute < 20 * 60 + 30 -> "Los de mañana salen hacia las 20:30."
        sinRed -> "No están en el móvil los precios de ${if (manana) "mañana" else "hoy"}. Saldrán cuando se pueda hablar con tu servidor."
        manana -> "Los de mañana aún no han salido."
        else -> "Aún no están los precios de hoy."
    }
}

private val MESES = listOf("ene", "feb", "mar", "abr", "may", "jun", "jul", "ago", "sep", "oct", "nov", "dic")

private fun corta(d: LocalDate, hoy: LocalDate) = "${d.dayOfMonth} ${MESES[d.monthValue - 1]}" + if (d.year != hoy.year) " ${d.year}" else ""

/** «hoy», «ayer», «mañana» o «el 9 nov». */
fun casaDia(d: LocalDate, hoy: LocalDate) = when (d) {
    hoy -> "hoy"
    hoy.minusDays(1) -> "ayer"
    hoy.plusDays(1) -> "mañana"
    else -> "el ${corta(d, hoy)}"
}

/** «hoy», «ayer» o «el 9 nov», detrás de un «de». */
fun casaDe(d: LocalDate, hoy: LocalDate) = casaDia(d, hoy).let { if (it.startsWith("el ")) "l ${it.drop(3)}" else " $it" }

fun casaPlazo(t: CasaTarea, hoy: LocalDate): String {
    val n = t.faltan(hoy)
    return when {
        n == -1L -> "Tocaba ayer"
        n < 0 -> "Atrasada ${-n} días"
        n == 0L -> "Toca hoy"
        n == 1L -> "Toca mañana"
        !t.alDia(hoy) -> "Toca en $n días"
        else -> "Toca ${casaDia(t.toca, hoy)}"
    }
}

/** Lo que se dice al darla por hecha. Si se hizo hace tiempo, puede que ya toque otra vez. */
fun casaHecha(t: CasaTarea, hoy: LocalDate) = when {
    t.faltan(hoy) > 0 -> "Hecho. Vuelve a tocar ${casaDia(t.toca, hoy)}."
    t.faltan(hoy) == 0L -> "Apuntado. Vuelve a tocar hoy."
    else -> "Apuntado, pero ya vuelve a estar atrasada."
}

fun casaCada(t: CasaTarea): String {
    val (una, varias) = when (t.unidad) {
        "days" -> "día" to "días"
        "weeks" -> "semana" to "semanas"
        "months" -> "mes" to "meses"
        "years" -> "año" to "años"
        else -> return ""
    }
    return if (t.cada == 1) "cada $una" else "cada ${t.cada} $varias"
}

/** Lo que se dice arriba: «1 atrasada · 2 para hoy». */
fun casaPendiente(tareas: List<CasaTarea>, hoy: LocalDate): String {
    val atrasadas = tareas.count { it.faltan(hoy) < 0 }
    val deHoy = tareas.count { it.faltan(hoy) == 0L }
    return listOfNotNull(
        atrasadas.takeIf { it > 0 }?.let { if (it == 1) "1 atrasada" else "$it atrasadas" },
        deHoy.takeIf { it > 0 }?.let { "$it para hoy" },
    ).joinToString(" · ")
}

fun casaContador(id: String) = when (id) {
    "electricity" -> "Luz"
    "water" -> "Agua"
    "gas" -> "Gas"
    else -> id
}

/** Una media no tiene la precisión del contador. */
private fun alDiaCasa(v: Double) = conComa(if (v < 1) "0.##" else "#,##0.#").format(v)

/** «Ayer · 7 kWh al día desde el 10 oct». */
fun casaLeido(c: CasaContador, hoy: LocalDate): String {
    val u = c.ultima ?: return "Aún sin lecturas"
    val gasto = c.gasto?.let { g ->
        "${alDiaCasa(g.alDia)} ${c.unidad} al día " +
            if (g.hasta == u.dia) "desde ${casaDia(g.desde, hoy)}" else "del ${corta(g.desde, hoy)} al ${corta(g.hasta, hoy)}"
    }
    return listOfNotNull(casaDia(u.dia, hoy).mayuscula(), gasto).joinToString(" · ")
}

/**
 * Lo que marca el contador, con coma o con punto. Con las dos cosas, o con varios puntos, los puntos
 * son de los miles. null: no es un número que valga.
 */
fun casaValor(escrito: String): Double? {
    val s = escrito.filterNot { it.isWhitespace() }
    val limpio = if (',' in s || s.count { it == '.' } > 1) s.replace(".", "").replace(',', '.') else s
    if (!limpio.matches(Regex("""\d+(\.\d*)?"""))) return null
    return limpio.toDouble().takeIf { it <= 1e9 }
}

/** Para volver a escribirlo: sin puntos ni exponente. */
fun casaEscrito(v: Double): String = BigDecimal(v.toString()).stripTrailingZeros().toPlainString().replace('.', ',')
