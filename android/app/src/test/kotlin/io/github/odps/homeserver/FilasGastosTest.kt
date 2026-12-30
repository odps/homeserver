package io.github.odps.homeserver

import io.github.odps.homeserver.nucleo.GastosMes
import io.github.odps.homeserver.nucleo.GastosMovimiento
import io.github.odps.homeserver.ui.buscaGastos
import io.github.odps.homeserver.ui.centimosGastos
import io.github.odps.homeserver.ui.cobroGastos
import io.github.odps.homeserver.ui.eurosGastos
import io.github.odps.homeserver.ui.importeGastos
import io.github.odps.homeserver.ui.importeGastosVale
import io.github.odps.homeserver.ui.mandaGastos
import io.github.odps.homeserver.ui.mesGastos
import io.github.odps.homeserver.ui.pieGastos
import io.github.odps.homeserver.ui.trasApuntarGastos
import java.time.LocalDate
import java.time.YearMonth
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class FilasGastosTest {
    private val hoy = LocalDate.of(2026, 11, 9)

    @Test fun `un importe se escribe con coma o con punto`() {
        assertEquals(listOf(1240L, 1240L, 1205L, 60000L, 50L, 1200L), listOf("12,4", "12.40", "12,05", "600", ",5", "12,").map(::centimosGastos))
        assertEquals(listOf(0L, 0L, 0L), listOf("", ",", "0,00").map(::centimosGastos))
        for (no in listOf("12,345", "1.234,5", "-3", "12 €", "1234567890")) assertFalse(no, importeGastosVale(no))
        for (c in listOf(0L, 5L, 1240L, 60000L, 10_000_000_000L - 1)) {
            assertTrue(importeGastosVale(importeGastos(c)))
            assertEquals(c, centimosGastos(importeGastos(c)))
        }
    }

    @Test fun `el dinero se dice como en la web`() {
        fun e(c: Long, corto: Boolean = false) = eurosGastos(c, corto).replace('\u00a0', ' ')
        assertEquals(listOf("0,05 €", "561,24 €", "1.675,00 €", "1.234.567,89 €"), listOf(e(5), e(56124), e(167500), e(123456789)))
        assertEquals("1.675 €", e(167500, true))
        assertEquals("Ocio: te quedan 12 €", trasApuntarGastos("Ocio", 1200).replace('\u00a0', ' '))
        assertEquals("Ocio: 65,70 € por encima", trasApuntarGastos("Ocio", -6570).replace('\u00a0', ' '))
    }

    @Test fun `el mes empieza por lo que queda`() {
        fun dice(presupuesto: Long, lleva: Long, dia: LocalDate = hoy, mes: YearMonth = YearMonth.from(hoy)) =
            mandaGastos(GastosMes("$mes", gastado = lleva + 1_000, presupuesto = presupuesto, delPresupuesto = lleva), mes, dia).let { (a, b) -> a.replace('\u00a0', ' ') to b }
        assertEquals("Quedan 282 €" to "para 21 días", dice(200_000, 171_710)) // 282,90: no quedan 283
        assertEquals("Quedan 9,50 €" to "para 1 día", dice(2_000, 1_050, hoy.withDayOfMonth(29)))
        assertEquals("Quedan 282 €" to "para hoy, que acaba el mes", dice(200_000, 171_710, hoy.withDayOfMonth(30)))
        assertEquals("Te has pasado 47 €" to "y quedan 21 días", dice(12_000, 16_720))
        assertEquals("Llevas 1.928 €" to "este mes", dice(0, 191_800))
        val otro = YearMonth.of(2026, 10)
        assertEquals(listOf("Sobraron 282 €", "Te pasaste 47 €", "Gastaste 1.928 €"), listOf(200_000L to 171_710L, 12_000L to 16_720L, 0L to 191_800L).map { (p, l) -> dice(p, l, mes = otro).first })
        assertEquals("1.717,10 € de 2.000,00 € · Gastos 1.727,10 € · Ingresos 5,00 €", pieGastos(GastosMes("2026-11", 172_710, 500, 200_000, 171_710)).replace('\u00a0', ' '))
    }

    @Test fun `los dias y los meses`() {
        assertEquals("Noviembre", mesGastos(YearMonth.from(hoy), hoy))
        assertEquals("Diciembre 2025", mesGastos(YearMonth.of(2025, 12), hoy))
        assertEquals(
            listOf("Tocaba el 5 de noviembre", "Se cobra hoy", "Se cobra mañana", "En 3 días, el 12 de noviembre", "El 1 de marzo de 2027"),
            listOf("2026-11-05", "2026-11-09", "2026-11-10", "2026-11-12", "2027-03-01").map { cobroGastos(it, hoy) },
        )
    }

    @Test fun `se busca sin tildes y por cualquier dato`() {
        val todos = listOf(
            GastosMovimiento("1", "2026-11-09", 320, "Café", categoria = "Ocio", cuenta = "Efectivo"),
            GastosMovimiento("2", "2026-11-08", 900, "Taxi", nota = "al aeropuerto"),
            GastosMovimiento("3", "2026-11-08", 100, "Pan", automatica = true),
        )
        fun busca(que: String) = buscaGastos(todos, que).map { it.id }
        assertEquals(listOf("1"), busca("cafe ocio"))
        assertEquals(listOf("2"), busca(" AERO "))
        assertEquals(listOf("2"), busca("Sin categoría"))
        assertEquals(3, busca(" ").size)
        // Al tocar una categoría, solo lo suyo.
        val negocio = GastosMovimiento("4", "2026-11-08", 100, "Comida de negocio", categoria = "Comida")
        assertEquals(listOf("1", "4"), buscaGastos(todos + negocio, "Ocio").map { it.id })
        assertEquals(listOf("1"), buscaGastos(todos + negocio, "Ocio", categoria = true).map { it.id })
        assertEquals(listOf("2"), buscaGastos(todos, "Sin categoría", categoria = true).map { it.id })
    }
}
