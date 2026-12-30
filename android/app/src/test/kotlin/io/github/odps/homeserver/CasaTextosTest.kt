package io.github.odps.homeserver

import io.github.odps.homeserver.nucleo.CasaContador
import io.github.odps.homeserver.nucleo.CasaDia
import io.github.odps.homeserver.nucleo.CasaGasto
import io.github.odps.homeserver.nucleo.CasaHora
import io.github.odps.homeserver.nucleo.CasaLectura
import io.github.odps.homeserver.nucleo.CasaTarea
import io.github.odps.homeserver.nucleo.CasaTramo
import io.github.odps.homeserver.ui.casaCada
import io.github.odps.homeserver.ui.casaCifra
import io.github.odps.homeserver.ui.casaCifras
import io.github.odps.homeserver.ui.casaCorto
import io.github.odps.homeserver.ui.casaDe
import io.github.odps.homeserver.ui.casaEscrito
import io.github.odps.homeserver.ui.casaHecha
import io.github.odps.homeserver.ui.casaHora
import io.github.odps.homeserver.ui.casaLeido
import io.github.odps.homeserver.ui.casaManana
import io.github.odps.homeserver.ui.casaPendiente
import io.github.odps.homeserver.ui.casaPlazo
import io.github.odps.homeserver.ui.casaPrecio
import io.github.odps.homeserver.ui.casaRecomienda
import io.github.odps.homeserver.ui.casaSiBastanDos
import io.github.odps.homeserver.ui.casaSinPartir
import io.github.odps.homeserver.ui.casaSinPrecios
import io.github.odps.homeserver.ui.casaValor
import io.github.odps.homeserver.ui.casaVeredicto
import io.github.odps.homeserver.ui.casaYLuego
import java.time.Instant
import java.time.LocalDate
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Test

class CasaTextosTest {
    private val hoy = LocalDate.parse("2026-11-09")
    private fun a(h: Int, m: Int = 0): Instant = hoy.atStartOfDay(java.time.ZoneId.of("Europe/Madrid")).plusHours(h.toLong()).plusMinutes(m.toLong()).toInstant()
    private fun tramo(de: Int, hasta: Int) = CasaTramo(a(de), a(hasta), .135)

    @Test
    fun `los tramos, y la medianoche son las 24`() {
        assertEquals("Mejor, de 13 a 16 h, a 0,135 €/kWh", casaManana(tramo(13, 16)))
        assertEquals("21–24" to "0–3", casaCorto(tramo(21, 24)) to casaCorto(tramo(0, 3)))
        assertEquals("Si te bastan 2 horas: de 14 a 16 h, a 0,135", casaSiBastanDos(tramo(14, 16), a(8)))
        assertEquals("23 a 24 h · -0,004 €/kWh · cara", casaHora(CasaHora(a(23), -.004, "dear")))
    }

    @Test
    fun `si es buen momento`() {
        fun nivel(h: Int) = if (h in 3..5 || h == 14 || h == 15) "cheap" else if (h >= 18) "dear" else "mid"
        val d = CasaDia(hoy, (0..23).map { CasaHora(a(it), .1, nivel(it)) }, listOf(tramo(13, 16), tramo(14, 17), tramo(21, 24), tramo(23, 24)))
        fun dice(t: Instant) = casaVeredicto(d, t) to casaYLuego(d, t, tramo(14, 17))
        assertEquals("Mejor, de 13 a 16 h" to "entonces, 0,135", dice(a(8)))
        assertEquals("Ahora es buen momento" to "de 13 a 16 h, 0,135", dice(a(4)))
        assertEquals("Ahora es buen momento" to "hasta las 16 h", dice(a(13)))
        assertEquals("Mejor, de 21 a 24 h" to "entonces, 0,135", dice(a(19)))
        assertEquals("Hoy ya no baja más" to "mañana, de 14 a 17 h, 0,135", dice(a(21, 30)))
        assertEquals("Hoy ya no baja más" to null, casaVeredicto(d, a(23, 59)) to casaYLuego(d, a(23, 59), null))
        assertEquals(listOf(true, true, false), listOf(8, 14, 21).map { casaRecomienda(d, a(it)) != null })
        assertEquals("Entre 0,100 y 0,100 · media\u00a00,100", casaCifras(d))
    }

    @Test
    fun `cuando faltan precios`() {
        assertEquals("Los de mañana salen hacia las 20:30.", casaSinPrecios(true, a(20, 29), true))
        assertEquals("Los de mañana aún no han salido.", casaSinPrecios(true, a(20, 30), false))
        assertEquals("Aún no están los precios de hoy.", casaSinPrecios(false, a(9), false))
    }

    @Test
    fun `los plazos`() {
        fun en(dias: Long) = CasaTarea("a", nombre = "Regar", cada = 3, unidad = "months", toca = hoy.plusDays(dias), pronto = 5)
        assertEquals(
            listOf("Atrasada 10 días", "Tocaba ayer", "Toca hoy", "Toca mañana", "Toca en 5 días", "Toca el 15 nov", "Toca el 13 ene 2027"),
            listOf(-10L, -1, 0, 1, 5, 6, 65).map { casaPlazo(en(it), hoy) },
        )
        assertEquals(
            listOf("Apuntado, pero ya vuelve a estar atrasada.", "Apuntado. Vuelve a tocar hoy.", "Hecho. Vuelve a tocar mañana.", "Hecho. Vuelve a tocar el 15 nov."),
            listOf(-3L, 0, 1, 6).map { casaHecha(en(it), hoy) },
        )
        assertEquals(listOf("de hoy", "de ayer", "del 1 nov"), listOf(0L, 1, 8).map { "de" + casaDe(hoy.minusDays(it), hoy) })
        assertEquals("cada 3 meses", casaCada(en(0)))
        assertEquals("cada año", casaCada(en(0).copy(cada = 1, unidad = "years")))
        assertEquals("1 atrasada · 2 para hoy", casaPendiente(listOf(-1L, 0, 0, 3).map(::en), hoy))
        assertEquals("", casaPendiente(listOf(en(2)), hoy))
    }

    @Test
    fun `lo que marca un contador`() {
        assertEquals(listOf(12555.6, 12555.6, 12555.6, 1234567.0, 98.765, 5.0), listOf("12555,6", "12.555,6", " 12555.6 ", "1.234.567", "98.765", "5,").map(::casaValor))
        for (mal in listOf("", ",", "-5", "1,2,3", "doce", "2000000000")) assertNull(mal, casaValor(mal))
        assertEquals(listOf("0,000", "0,000", "-0,001"), listOf(-0.0, -.0004, -.001).map(::casaPrecio))
        assertEquals("12.555,6" to "0,172", casaCifra(12555.6) to casaPrecio(.172))
        for (v in listOf(12555.6, 12345678.0, 0.0, 98.765)) assertEquals(v, casaValor(casaEscrito(v))!!, 0.0)
        val c = CasaContador("electricity", "kWh", CasaLectura(hoy, 12.0), CasaGasto(LocalDate.parse("2026-10-10"), hoy, 210.0, 7.0))
        assertEquals("Hoy · 7 kWh al día desde el 10 oct", casaLeido(c, hoy))
        fun alDia(v: Double) = casaLeido(c.copy(gasto = c.gasto!!.copy(alDia = v)), hoy).substringAfter("· ").substringBefore(" kWh")
        assertEquals(listOf("9,1", "0,04"), listOf(9.055, 0.041).map(::alDia))
        assertEquals("Hoy · 7 kWh al día del 10 oct al 1 nov", casaLeido(c.copy(gasto = c.gasto!!.copy(hasta = LocalDate.parse("2026-11-01"))), hoy))
        assertEquals("Aún sin lecturas", casaLeido(c.copy(ultima = null, gasto = null), hoy))
    }

    @Test
    fun `una cifra no se separa de su unidad`() =
        assertEquals("Lo mejor, de 14 a 17\u00a0h, a 0,059\u00a0€/\u2060kWh", casaSinPartir("Lo mejor, de 14 a 17 h, a 0,059 €/kWh"))
}
