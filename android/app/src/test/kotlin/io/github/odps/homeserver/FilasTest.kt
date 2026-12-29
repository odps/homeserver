package io.github.odps.homeserver

import io.github.odps.homeserver.nucleo.Bloque
import io.github.odps.homeserver.nucleo.Elemento
import io.github.odps.homeserver.nucleo.EstadoChat
import io.github.odps.homeserver.nucleo.Fallo
import io.github.odps.homeserver.nucleo.Haciendo
import io.github.odps.homeserver.nucleo.Mensaje
import io.github.odps.homeserver.nucleo.Pendiente
import io.github.odps.homeserver.nucleo.TipoPendiente
import io.github.odps.homeserver.nucleo.Trozo
import io.github.odps.homeserver.ui.cuandoSale
import io.github.odps.homeserver.ui.filas
import io.github.odps.homeserver.ui.seguido
import java.time.Instant
import org.junit.Assert.assertEquals
import org.junit.Test

class FilasTest {
    private fun mensaje(id: Long, de: String, cliente: String? = null) =
        Elemento(mensaje = Mensaje(id, 1, de, "web", Instant.EPOCH, listOf(Bloque("p", listOf(Trozo("hola")))), cliente = cliente))

    private fun claves(e: EstadoChat) = filas(e).map { it.clave }

    @Test
    fun `lo mio se llama igual antes y despues de llegar`() {
        val antes = claves(EstadoChat(listOf(mensaje(1, "talia")), listOf(Pendiente("x", "hola", TipoPendiente.TEXTO))))
        assertEquals(listOf("m1", "cx"), antes)
        assertEquals(antes, claves(EstadoChat(listOf(mensaje(1, "talia"), mensaje(2, "persona", "x")))))
    }

    @Test
    fun `un dia repetido no repite clave y lo que no se conoce no se pinta`() {
        val dia = Elemento(dia = "martes 3")
        val c = claves(EstadoChat(listOf(Elemento(raya = "Conversación nueva"), dia, mensaje(1, "persona"), Elemento(), dia, mensaje(2, "talia"))))
        assertEquals(listOf("rm1", "dm1", "m1", "dm2", "m2"), c)
        // Lo de antes que se baja no le cambia el nombre a lo que ya estaba.
        assertEquals(c, claves(EstadoChat(listOf(mensaje(0, "talia"), Elemento(raya = "Conversación nueva"), dia, mensaje(1, "persona"), dia, mensaje(2, "talia")))).drop(1))
    }

    @Test
    fun `solo el turno que se contesta dice que hace`() {
        val e = EstadoChat(listOf(Elemento(espera = 4), Elemento(espera = 5)), haciendo = Haciendo(4, "Mirando la agenda…"))
        assertEquals(listOf("Mirando la agenda…", "En cola…"), filas(e).map { it.espera })
        assertEquals(listOf("Pensando…", "Pensando…"), filas(e.copy(haciendo = null)).map { it.espera })
    }

    @Test
    fun `en voz alta solo lo que no es mio`() {
        assertEquals(listOf(null, "Talia: hola"), filas(EstadoChat(listOf(mensaje(1, "persona"), mensaje(2, "talia")))).map { it.dicho })
        assertEquals("Dos cosas:\n• pan", seguido(listOf(Bloque("p", listOf(Trozo("Dos "), Trozo("cosas:", n = true))), Bloque("li", listOf(Trozo("pan"))))))
    }

    @Test
    fun `lo que espera dice por que`() {
        assertEquals("Saldrá en cuanto haya conexión", cuandoSale(Fallo.SinRed))
        assertEquals("Saldrá en cuanto tu servidor responda", cuandoSale(Fallo.ServidorCaido))
        assertEquals("En cola", cuandoSale(null))
    }

    @Test
    fun `si no se puede grabar en memoria se graba en un fichero`() {
        val probadas = ArrayList<Boolean>()
        fun van(vararg cuales: Boolean) = { m: Boolean -> probadas += m; m in cuales.toList() }
        assertEquals(true, dondeGraba(true, van(true, false)))
        assertEquals(false, dondeGraba(true, van(false)))
        assertEquals(null, dondeGraba(true, van()))
        assertEquals(false, dondeGraba(false, van(true, false)))
        assertEquals(listOf(true, true, false, true, false, false), probadas)
    }

    @Test
    fun `la foto se reduce y nunca se agranda`() {
        assertEquals(2048 to 1536, cabe(4000, 3000, 2048))
        assertEquals(1 to 2048, cabe(1, 9000, 2048))
        assertEquals(800 to 600, cabe(800, 600, 2048))
    }
}
