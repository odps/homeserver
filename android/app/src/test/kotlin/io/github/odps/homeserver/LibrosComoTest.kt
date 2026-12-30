package io.github.odps.homeserver

import io.github.odps.homeserver.ui.Claro
import io.github.odps.homeserver.ui.LibrosComo
import io.github.odps.homeserver.ui.Oscuro
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class LibrosComoTest {
    @Test
    fun `sin elegir nada el lector va como la app, y lo elegido manda`() {
        val dia = LibrosComo(null, noche = false, letra = 100)
        val noche = LibrosComo(null, noche = true, letra = 100)
        assertEquals(listOf(Claro.paper, Claro.ink, Oscuro.paper, Oscuro.ink), listOf(dia.fondo, dia.tinta, noche.fondo, noche.tinta))
        assertFalse(dia.oscuro || dia.impone)
        assertTrue(noche.oscuro && noche.impone)
        assertFalse(LibrosComo("claro", noche = true, letra = 100).oscuro)
        assertTrue(LibrosComo("sepia", noche = false, letra = 100).impone)
    }
}
