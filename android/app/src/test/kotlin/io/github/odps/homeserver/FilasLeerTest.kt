package io.github.odps.homeserver

import io.github.odps.homeserver.nucleo.LeerBloque
import io.github.odps.homeserver.nucleo.LeerFila
import io.github.odps.homeserver.ui.TextoLeer
import io.github.odps.homeserver.ui.duraLeer
import io.github.odps.homeserver.ui.enlaceEscrito
import io.github.odps.homeserver.ui.faltaLeer
import io.github.odps.homeserver.ui.filtraLeer
import io.github.odps.homeserver.ui.publicadoLeer
import io.github.odps.homeserver.ui.quedaPorLeer
import java.time.Instant
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class FilasLeerTest {
    private fun fila(id: String, titulo: String, minutos: Int, extracto: String? = null) =
        LeerFila(id, titulo = titulo, sitio = "Medio", minutos = minutos, extracto = extracto, guardado = Instant.EPOCH)

    @Test
    fun `lo que se pega puede traer mas que el enlace`() {
        assertEquals("https://medio.example/a", enlaceEscrito("Un titular https://medio.example/a."))
        assertEquals("https://medio.example/a?b=1", enlaceEscrito(" medio.example/a?b=1 "))
        assertEquals("no es un enlace", enlaceEscrito("no es un enlace")) // el servidor no llega a verlo
    }

    @Test
    fun `lo que se tarda, y lo que falta`() {
        assertEquals(listOf("5 min", "1 h", "1 h 5 min"), listOf(5, 60, 65).map(::duraLeer))
        assertEquals(listOf(24, 15, 1, 0), listOf(quedaPorLeer(24, null), quedaPorLeer(24, .4f), quedaPorLeer(24, 1f), quedaPorLeer(0, .4f)))
        assertEquals(listOf("Queda 1 min", "Quedan 2 min", "Queda 1 h"), listOf(1, 2, 60).map(::faltaLeer))
        assertEquals("20 de octubre de 2026", publicadoLeer("2026-10-20"))
        assertNull(publicadoLeer("ayer"))
    }

    @Test
    fun `se busca sin tildes y por el rato que se tiene`() {
        val filas = listOf(fila("a", "Pan sin amasar", 1), fila("b", "Huertos", 24, "Más árboles en la ciudad"), fila("c", "Sin texto aún", 0))
        assertEquals(listOf("b"), filtraLeer(filas, " arboles MEDIO ", null).map { it.id })
        assertEquals(listOf("a"), filtraLeer(filas, "", 5).map { it.id })
        assertEquals(3, filtraLeer(filas, " ", null).size)
    }

    @Test
    fun `cada cosa de una lista es una fila, y lo que no se conoce es un parrafo`() {
        val t = TextoLeer(listOf(LeerBloque("p", "1234567890"), LeerBloque("ol", cosas = listOf("12345", "1234")), LeerBloque("tabla", "x", listOf("y")), LeerBloque("p", " ")))
        assertEquals(listOf("p" to null, "li" to "1.", "li" to "2.", "p" to null, "p" to null), t.trozos.map { it.tipo to it.marca })
        assertEquals(listOf(0f, 10 / 21f, 1f), listOf(t.visto(0), t.visto(1), t.visto(5)))
        assertEquals(12.5f / 21, t.visto(1, .5f), .001f)
        assertEquals(1f, TextoLeer(emptyList()).visto(0))
    }

    @Test
    fun `un parrafo con el articulo entero va en trozos, sin perder nada`() {
        val parrafos = List(300) { "Párrafo $it. " + "palabra ".repeat(60).trim() }
        val conSaltos = TextoLeer(listOf(LeerBloque("p", parrafos.joinToString("\n")))).trozos.map { it.texto }
        assertEquals(parrafos, conSaltos.flatMap { it.split('\n') })
        assertTrue(conSaltos.all { it.length <= 1200 })
        for (seguido in listOf(parrafos.joinToString(". "), "palabra ".repeat(9000).trim(), "😀".repeat(9000))) {
            val t = TextoLeer(listOf(LeerBloque("ul", cosas = listOf(seguido)))).trozos
            assertTrue(t.all { it.texto.length <= 4000 && !it.texto.first().isLowSurrogate() })
            assertEquals(seguido.filterNot { it.isWhitespace() }, t.joinToString("") { it.texto }.filterNot { it.isWhitespace() })
            assertEquals(1, t.count { it.marca == "•" })
        }
        assertEquals(2000, TextoLeer(listOf(LeerBloque("p", "a".repeat(2000)))).trozos.single().texto.length) // uno normal, aunque largo, entero
    }
}
