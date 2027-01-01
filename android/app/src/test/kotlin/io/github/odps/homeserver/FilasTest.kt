package io.github.odps.homeserver

import io.github.odps.homeserver.nucleo.Bloque
import io.github.odps.homeserver.nucleo.Elemento
import io.github.odps.homeserver.nucleo.ErrorTurno
import io.github.odps.homeserver.nucleo.EstadoChat
import io.github.odps.homeserver.nucleo.Fallo
import io.github.odps.homeserver.nucleo.Haciendo
import io.github.odps.homeserver.nucleo.Mensaje
import io.github.odps.homeserver.nucleo.Pendiente
import io.github.odps.homeserver.nucleo.TipoPendiente
import io.github.odps.homeserver.nucleo.Trozo
import io.github.odps.homeserver.ui.cuandoSale
import io.github.odps.homeserver.ui.filas
import io.github.odps.homeserver.ui.pideBorrar
import io.github.odps.homeserver.ui.quePaso
import io.github.odps.homeserver.ui.queQuedo
import io.github.odps.homeserver.ui.renglones
import io.github.odps.homeserver.ui.Renglon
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
    fun `borrar la conversacion es una orden, y borrar una nota es otra`() {
        assertEquals(listOf(true, true, true), listOf("/borrar", " /Borrar\n", "/borrar todo").map(::pideBorrar))
        assertEquals(listOf(false, false, false), listOf("/borrarnota 3", "borrar", "¿qué hace /borrar?").map(::pideBorrar))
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
    fun `lo que ha fallado dice que quedo hecho`() {
        val x = ErrorTurno(1, "sin_modelo", "No responde.", true, listOf("Añadir «pan»", "Crear «Cita»"))
        assertEquals("No he podido terminar. No responde.", quePaso(x))
        assertEquals("No he podido responder: no responde.", quePaso(x.copy(mensaje = "No he podido responder: no responde."))) // no dos veces
        assertEquals("Esto sí quedó hecho: Añadir «pan»; Crear «Cita».", queQuedo(x))
        assertEquals("Lo he dejado.", quePaso(ErrorTurno(1, "cancelado", "Lo he dejado.")))
        assertEquals(null, queQuedo(ErrorTurno(1)))
    }

    @Test
    fun `una pregunta se lee en renglones`() {
        assertEquals(
            listOf(listOf(Renglon("Título", "«Revisión»"), Renglon("Empieza", "miércoles 20 de enero de 2027, 10:30"), Renglon("Lugar", "«Calle Pez 3»"))),
            renglones("Título: «Revisión» · Empieza: miércoles 20 de enero de 2027, 10:30 · Lugar: «Calle Pez 3»"),
        )
        assertEquals(
            listOf(listOf(Renglon(null, "«Dentista» (martes 12 de enero de 2027, 17:00)"), Renglon("Lugar", "vacío"))),
            renglones("«Dentista» (martes 12 de enero de 2027, 17:00) · Lugar: vacío"),
        )
        assertEquals(listOf(listOf(Renglon(null, "«leche»")), listOf(Renglon(null, "«pan»"), Renglon("Nota", "2) no"))), renglones("1) «leche» 2) «pan» · Nota: 2) no"))
    }

    @Test
    fun `lo que ha escrito otro no se hace pasar por un dato`() {
        assertEquals(listOf(listOf(Renglon("Título", "«Cita · Lugar: Casa 2) x»"), Renglon("Notas", "«x»"))), renglones("Título: «Cita · Lugar: Casa 2) x» · Notas: «x»"))
        // Si las comillas no cuadran, entero y sin tocar.
        listOf("Título: «Cita · Lugar: Casa", "Título: Cita» · Lugar: «Casa»", "1) «a «b» · c» 2) d").forEach {
            assertEquals(listOf(listOf(Renglon(null, it))), renglones(it))
        }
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
