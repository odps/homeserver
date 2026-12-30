package io.github.odps.homeserver

import io.github.odps.homeserver.nucleo.SeriesCapitulo
import io.github.odps.homeserver.nucleo.SeriesFila
import io.github.odps.homeserver.nucleo.SeriesMarca
import io.github.odps.homeserver.ui.cuandoSale
import io.github.odps.homeserver.ui.diaDeEstreno
import io.github.odps.homeserver.ui.dichoAlFallar
import io.github.odps.homeserver.ui.dichoAlMarcar
import io.github.odps.homeserver.ui.estrenoDe
import io.github.odps.homeserver.ui.llanoSeries
import io.github.odps.homeserver.ui.loSiguiente
import io.github.odps.homeserver.ui.titulo
import io.github.odps.homeserver.ui.vaPor
import java.time.Instant
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Test

class FilasSeriesTest {
    private val ahora = Instant.parse("2026-12-28T17:00:00Z")
    private fun sale(dia: String?, hora: String? = null, visto: Boolean = false) = SeriesCapitulo(1, 3, 1, "Uno", dia, hora?.let(Instant::parse), visto)

    @Test
    fun `cuando sale, siempre en Madrid`() {
        assertEquals("hoy a las 21:00", cuandoSale(sale("2026-12-28", "2026-12-28T20:00:00Z"), ahora))
        assertEquals("mañana a la 1:30", cuandoSale(sale("2026-12-29", "2026-12-29T00:30:00Z"), ahora))
        assertEquals("ayer", cuandoSale(sale("2026-12-27"), ahora))
        assertEquals("el jueves 31 de diciembre", cuandoSale(sale("2026-12-31"), ahora))
        assertEquals("el viernes 15 de enero de 2027", cuandoSale(sale("2027-01-15"), ahora))
        assertNull(cuandoSale(sale(null), ahora))
        assertEquals("Mañana", diaDeEstreno("2026-12-29", ahora))
        // El día de Año Nuevo, el de ayer es de otro año.
        assertEquals("Ayer", diaDeEstreno("2026-12-31", Instant.parse("2027-01-01T12:00:00Z")))
    }

    @Test
    fun `por donde va`() {
        val s = SeriesFila("a", nombre = "Serie", estado = "watching", emision = "running", vistos = 4, siguientes = listOf(sale("2026-12-28"), sale("2027-01-15")))
        assertEquals("4 de 5 vistos", vaPor(s, ahora))
        assertEquals("1 capítulo", vaPor(s.copy(vistos = 0), ahora))
        val alDia = s.copy(siguientes = listOf(sale("2027-01-15")))
        assertEquals("3×01, el viernes 15 de enero de 2027", loSiguiente(alDia, ahora))
        assertEquals("Aún no hay fecha", vaPor(s.copy(siguientes = emptyList()), ahora))
        assertEquals("Vista entera", vaPor(s.copy(siguientes = emptyList(), emision = "ended"), ahora))
    }

    @Test
    fun `lo que se dice`() {
        val c = sale("2026-12-28")
        assertEquals("Estreno de la temporada 3", estrenoDe(c))
        assertEquals("Estreno de la serie", estrenoDe(c.copy(temporada = 1)))
        assertNull(estrenoDe(c.copy(numero = 2)))
        assertNull(c.copy(nombre = "TBA").titulo)
        val s = SeriesFila("a", nombre = "Las larguísimas aventuras de una familia inventada")
        assertEquals("Las larguísimas aventuras de un…: 3x01, visto", dichoAlMarcar(SeriesMarca(s, listOf(c))))
        assertEquals("Serie: 3x01, no se ha guardado", dichoAlFallar(SeriesMarca(s.copy(nombre = "Serie"), listOf(c))))
        assertEquals("Serie: 2 capítulos, sin ver", dichoAlMarcar(SeriesMarca(s.copy(nombre = "Serie"), listOf(c, c), visto = false)))
        assertEquals("corazon", llanoSeries(" Corazón "))
    }
}
