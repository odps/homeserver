package io.github.odps.homeserver

import io.github.odps.homeserver.nucleo.Habito
import io.github.odps.homeserver.nucleo.HabitoDatos
import io.github.odps.homeserver.nucleo.HabitosCada
import io.github.odps.homeserver.nucleo.HabitosDiario
import io.github.odps.homeserver.nucleo.HabitosMarca
import io.github.odps.homeserver.nucleo.HabitosPantalla
import io.github.odps.homeserver.nucleo.HabitosTipo
import io.github.odps.homeserver.ui.AcentoHabitos
import io.github.odps.homeserver.ui.CampoHabito
import io.github.odps.homeserver.ui.CuadroHabito
import io.github.odps.homeserver.ui.FilaHabito
import io.github.odps.homeserver.ui.aHoraHabitos
import io.github.odps.homeserver.ui.aNumeroHabitos
import io.github.odps.homeserver.ui.cadaHabito
import io.github.odps.homeserver.ui.deHoy
import io.github.odps.homeserver.ui.dibujoHabito
import io.github.odps.homeserver.ui.fallaHabito
import io.github.odps.homeserver.ui.filasHabitos
import io.github.odps.homeserver.ui.numeroHabitos
import io.github.odps.homeserver.ui.pieHabito
import io.github.odps.homeserver.ui.semanaHabito
import io.github.odps.homeserver.ui.sobreHabito
import java.io.File
import java.time.LocalDate
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Test

class FilasHabitosTest {
    private val hoy = LocalDate.parse("2026-11-12") // jueves
    private fun marcas(vararg cuantas: Double) = cuantas.mapIndexed { i, n -> HabitosMarca(hoy.minusDays(i.toLong()), n) }
    private val agua = Habito("1", nombre = "Beber agua", emoji = "💧", tipo = HabitosTipo.CANTIDAD, objetivo = 8.0, unidad = "vasos", marcas = marcas(2.5))
    private val leer = Habito("2", nombre = "Leer", marcas = marcas(1.0, 1.0))
    private val ingles = Habito("3", nombre = "Inglés", cada = HabitosCada.DIAS, dias = listOf(1, 5))
    private val correr = Habito("4", nombre = "Correr", cada = HabitosCada.SEMANA, veces = 3, marcas = marcas(0.0, 1.0))

    @Test
    fun `los numeros van y vuelven`() {
        assertEquals(listOf("8", "2,5", "0", "0,3", "10000"), listOf(8.0, 2.5, 0.0, .1 + .2, 10_000.0).map(::numeroHabitos))
        assertEquals(listOf(8.0, 2.5, 2.25, 0.0), listOf("8", "2,5", " 2.25 ", "0").map(::aNumeroHabitos))
        listOf("", "-1", "1e3", "NaN", "1,2,3", "x").forEach { assertNull(it, aNumeroHabitos(it)) }
        assertEquals(listOf("21:30", "21:30", "09:05", "09:00", "21:00"), listOf("21:30", "2130", "9.05", "9", "21").map(::aHoraHabitos))
        listOf("", "24", "21:60", "21:3", "x").forEach { assertNull(it, aHoraHabitos(it)) }
    }

    @Test
    fun `como se cuenta`() {
        assertEquals("2,5 de 8 vasos", pieHabito(agua, hoy, hoy))
        assertEquals("", pieHabito(leer, hoy, hoy))
        assertEquals("Cada día · racha de 2 días", sobreHabito(leer, hoy))
        assertEquals("L y V", sobreHabito(ingles, hoy))
        assertEquals("L y V", pieHabito(ingles, hoy, hoy))
        assertEquals("1 de 3 esta semana", pieHabito(correr, hoy, hoy))
        assertEquals("1 de 3 esta semana", pieHabito(correr, hoy.minusDays(1), hoy))
        assertEquals("0 de 3 esa semana", pieHabito(correr, hoy.minusDays(7), hoy))
        assertEquals("Los lunes", cadaHabito(ingles.datos.copy(dias = listOf(1))))
        assertEquals("Ningún día", cadaHabito(ingles.datos.copy(dias = emptyList())))
        assertEquals(listOf("💧", "L", "C"), listOf(agua, leer, leer.copy(nombre = "🏃 correr")).map(::dibujoHabito))
        assertEquals("L, X y D", cadaHabito(ingles.datos.copy(dias = listOf(7, 1, 3))))
    }

    @Test
    fun `los cuadros de la semana`() {
        fun cuadros(h: Habito, dia: LocalDate = hoy) = semanaHabito(h, dia, hoy).joinToString("") {
            when (it) { CuadroHabito.HECHO -> "#"; CuadroHabito.A_MEDIAS -> "/"; CuadroHabito.PENDIENTE -> "!"; CuadroHabito.SIN_HACER -> "o"; CuadroHabito.NO_TOCA -> "." }
        }
        assertEquals("ooo/...", cuadros(agua)) // jueves
        assertEquals("oo##...", cuadros(leer))
        assertEquals("ooo!...", cuadros(leer.copy(marcas = emptyList())))
        assertEquals("..o!...", cuadros(leer.copy(marcas = emptyList(), desde = hoy.minusDays(1))))
        assertEquals("o......", cuadros(ingles)) // hoy no toca, y mañana aún no ha llegado
        assertEquals("..#!...", cuadros(correr))
        assertEquals("ooooooo", cuadros(leer, hoy.minusDays(7)))
    }

    @Test
    fun `el widget lleva los que tocan, hechos o no, y nada del diario`() {
        val v = HabitosPantalla(hoy, listOf(agua, leer, ingles, correr, leer.copy(id = "5", desde = hoy.plusDays(1))), listOf(HabitosDiario(hoy, 1, nota = "un secreto", etiquetas = listOf("otro"))))
        val filas = filasHabitos(v, hoy)
        assertEquals(listOf(FilaHabito("1", "💧 Beber agua", "2,5 de 8 vasos", false), FilaHabito("2", "Leer", null, true), FilaHabito("4", "Correr", null, false)), filas)
        assertFalse("secreto" in v.toString() || "otro" in v.toString())
        // Al pasar la medianoche, sin nada nuevo del servidor.
        assertEquals(listOf(false, false, false, false, false), filasHabitos(v, hoy.plusDays(1)).map { it.hecho })
    }

    @Test
    fun `en el dia de Agenda salen los que tocan, y la cuenta es la de Habitos`() {
        val v = HabitosPantalla(hoy, listOf(agua, leer, ingles, correr))
        assertEquals(listOf("1", "2", "4"), v.deHoy(hoy).map { it.id })
        assertEquals(1 to 2, v.cuenta(hoy)) // correr puede esperar a otro día
        assertEquals(emptyList<Habito>(), HabitosPantalla(hoy, listOf(ingles)).deHoy(hoy))
    }

    @Test
    fun `lo que no vale se dice antes de mandarlo`() {
        val d = HabitoDatos("Leer", tipo = HabitosTipo.SI_NO, cada = HabitosCada.DIA)
        fun falla(x: HabitoDatos) = fallaHabito(x, listOf("Beber  Agua", "Inglés"))?.first
        assertNull(falla(d.copy(emoji = "💧")))
        assertEquals(CampoHabito.NOMBRE, falla(d.copy(nombre = " ·· ")))
        assertEquals(CampoHabito.NOMBRE, falla(d.copy(nombre = "beber agua ")))
        assertEquals(CampoHabito.NOMBRE, falla(d.copy(nombre = "INGLES")))
        listOf("ab", "1", "👨‍👩‍👧‍👦").forEach { assertEquals(it, CampoHabito.EMOJI, falla(d.copy(emoji = it))) }
        assertEquals(CampoHabito.OBJETIVO, falla(d.copy(tipo = HabitosTipo.CANTIDAD)))
        assertEquals(CampoHabito.OBJETIVO, falla(d.copy(tipo = HabitosTipo.CANTIDAD, objetivo = 0.0)))
        assertEquals(CampoHabito.DIAS, falla(d.copy(cada = HabitosCada.DIAS)))
    }

    @Test
    fun `el color del widget es el de la app`() {
        fun de(carpeta: String) = Regex("""<color name="habitos">#(\w{6})<""").find(File(System.getProperty("raiz")!!, "android/app/src/main/res/$carpeta/habitos.xml").readText())!!.groupValues[1]
        fun hex(c: androidx.compose.ui.graphics.Color) = "%06x".format(c.value.toLong() ushr 32 and 0xffffff)
        assertEquals(listOf(hex(AcentoHabitos.claro), hex(AcentoHabitos.oscuro)), listOf(de("values"), de("values-night")))
    }
}
