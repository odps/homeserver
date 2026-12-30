package io.github.odps.homeserver

import io.github.odps.homeserver.nucleo.PapelesDoc
import io.github.odps.homeserver.nucleo.PapelesLista
import io.github.odps.homeserver.ui.avisosPapeles
import io.github.odps.homeserver.ui.cadaCuantoPapeles
import io.github.odps.homeserver.ui.cuandoCaducaPapeles
import io.github.odps.homeserver.ui.cuentaPapeles
import io.github.odps.homeserver.ui.fechaCortaPapeles
import io.github.odps.homeserver.ui.fechaEscritaPapeles
import io.github.odps.homeserver.ui.malaFechaPapeles
import io.github.odps.homeserver.ui.resumenPapeles
import java.time.LocalDate
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Test

class PapelesTextosTest {
    private val hoy = LocalDate.parse("2026-11-09")
    private fun dia(d: String) = LocalDate.parse(d)

    @Test
    fun `lo que falta se dice en lo que se entiende`() {
        mapOf(
            "2026-11-09" to "Caduca hoy", "2026-11-10" to "Falta 1 día", "2026-11-08" to "Hace 1 día", "2026-11-21" to "Faltan 12 días",
            "2027-02-07" to "Faltan 90 días", "2027-02-09" to "Faltan 3 meses", "2028-02-01" to "Faltan 14 meses", "2031-03-01" to "Faltan 4 años",
            "2024-10-01" to "Hace 2 años",
        ).forEach { (d, dice) -> assertEquals(d, dice, cuentaPapeles(dia(d), hoy).seguido) }
    }

    @Test
    fun `las frases`() {
        assertEquals("15 ene 2028", fechaCortaPapeles(dia("2028-01-15")))
        assertEquals("15/01/2028", fechaEscritaPapeles(dia("2028-01-15")))
        assertEquals("Caducó el 8 de noviembre de 2026", cuandoCaducaPapeles(PapelesDoc("a", caduca = dia("2026-11-08")), hoy))
        assertEquals("Caduca el 9 de noviembre de 2026", cuandoCaducaPapeles(PapelesDoc("a", caduca = hoy), hoy))
        assertEquals("No caduca", cuandoCaducaPapeles(PapelesDoc("a"), hoy))
        assertEquals(listOf("Cada mes", "Cada año", "Cada 10 años", "Cada 18 meses"), listOf(1, 12, 120, 18).map(::cadaCuantoPapeles))
        assertEquals(listOf("Sin avisos", "30 días antes", "60, 30 y 7 días antes"), listOf(listOf(), listOf(30), listOf(60, 30, 7)).map(::avisosPapeles))
    }

    @Test
    fun `el resumen cuenta lo que hay que mirar`() {
        val docs = listOf("2026-10-01", "2026-11-20", "2026-12-01", "2031-01-01", null).mapIndexed { i, d -> PapelesDoc("$i", caduca = d?.let(::dia)) }
        assertEquals("1 caducado · 2 caducan pronto", resumenPapeles(PapelesLista(docs), hoy))
        assertEquals("2 papeles", resumenPapeles(PapelesLista(docs.drop(3)), hoy))
    }

    @Test
    fun `mientras se escribe una fecha no se riñe`() {
        listOf("", "3", "31/02/20", "15/01/2028").forEach { assertNull(it, malaFechaPapeles(it)) }
        assertNotNull(malaFechaPapeles("31/02/2028"))
    }
}
