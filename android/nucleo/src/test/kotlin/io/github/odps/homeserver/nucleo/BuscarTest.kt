package io.github.odps.homeserver.nucleo

import kotlinx.coroutines.runBlocking
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test

class BuscarTest {
    private val s = Servidor()
    private val m = Movil(s)

    @After fun cierra() = s.close()

    @Test fun `por todas las palabras, sin tildes ni mayusculas`() {
        val hay = listOf(Hallazgo("libros", "El camión de Íñigo", "Ana Ruiz"), Hallazgo("agenda", "Camión", mas = "llevar a íñigo"), Hallazgo("compra", "Leche"))
        assertEquals(listOf("libros", "agenda"), hay.busca(" CAMION  inigo ").map { it.app })
        assertEquals(listOf("libros"), hay.busca("ruiz cam").map { it.app })
        assertEquals(emptyList<Hallazgo>(), hay.busca("camión leche"))
        assertEquals(emptyList<Hallazgo>(), hay.busca("e")) // con una letra, casi todo
        assertEquals(emptyList<Hallazgo>(), hay.busca("  "))
    }

    @Test fun `en lo guardado, sin red, y nada de lo que va aparte`() = runBlocking {
        val apps = listOf("agenda", "libros", "habitos", "series", "leer", "casa", "coche", "entreno", "noticias", "papeles", "cartera", "gastos", "dossier")
        s.responde["hub/home.get"] = { p ->
            bien("""{"user":"luis","name":"Luis","apps":[${apps.joinToString(",") { """{"id":"$it","title":"$it"}""" }}],"unread":2,"web":true}""").takeIf { p.token in s.valen }
        }
        s.responde["agenda/today.get"] = { p ->
            bien(
                """{"day":"2026-11-09","days":[{"day":"2026-11-10","entries":[{"id":"1","title":"Pasaporte de Ana","day":"2026-11-10","notes":"Vencimiento de Papeles. Los datos y los avisos se cambian allí."},
                {"id":"2","title":"Ruta de Ana","day":"2026-11-10","start":"10:00","place":"Sierra"},{"id":"5","title":"Seguro de Ana","day":"2026-11-10","notes":"Otra","source":"papeles"}]}],"tasks":[{"id":"3","title":"Llamar a Ana"},{"id":"4","title":"Carné de Ana","source":"papeles"}]}""",
            ).takeIf { p.token in s.valen }
        }
        s.responde["hub/notice.list"] = { p ->
            fun aviso(id: String, app: String?, titulo: String) = """{"id":"$id","at":"2026-11-09T06:00:00Z","title":"$titulo","app":${app?.let { "\"$it\"" }}}"""
            bien("""{"notices":[${aviso("1", "gastos", "Gasto de Ana")},${aviso("2", "agenda", "Pasaporte de Ana")},${aviso("3", null, "Copia de Ana")},${aviso("4", "series", "Capítulo de Ana")}],"unread":4}""").takeIf { p.token in s.valen }
        }
        val h = m.unido()
        h.ronda({ true }) { false }
        h.avisos.refresca()
        // Como si se hubieran abierto.
        h.papeles.lista.refresca()
        h.cartera.todo.refresca()
        h.dossier.inicio.refresca()
        h.libros.biblioteca.refresca()
        m.sinRed = true
        s.pedidos.clear()
        val hay = m.otraVez().paraBuscar()
        assertTrue(s.pedidos.isEmpty())
        assertEquals(setOf("agenda", "libros", "habitos", "series", "leer", "casa", "coche", "entreno", "noticias", "avisos"), hay.map { it.app }.toSet())
        assertEquals(listOf("Llamar a Ana", "Ruta de Ana", "Copia de Ana", "Capítulo de Ana"), hay.busca("ana").filter { it.app in setOf("agenda", "avisos") }.map { it.titulo })
        assertEquals("10:00 · Sierra", hay.busca("sierra").single().detalle)
    }
}
