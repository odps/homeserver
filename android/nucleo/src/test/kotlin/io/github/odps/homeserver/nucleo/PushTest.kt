package io.github.odps.homeserver.nucleo

import java.time.Instant
import java.util.concurrent.CopyOnWriteArrayList
import java.util.concurrent.CountDownLatch
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.async
import kotlinx.coroutines.awaitAll
import kotlinx.coroutines.runBlocking
import kotlinx.coroutines.withContext
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class PushTest {
    private val s = Servidor()
    private val m = Movil(s)
    private val destino = DestinoPush("https://push.example/abc", "clave", "secreto")
    private val puestas = CopyOnWriteArrayList<String>()
    private val quitadas = CopyOnWriteArrayList<String>()

    // La bandeja del servidor: id, hora, leído.
    private val bandeja = CopyOnWriteArrayList<Triple<String, Instant, Boolean>>()

    @After fun cierra() = s.close()

    private fun aviso(id: String, hora: Instant = m.reloj.ahora, leido: Boolean = false) = Triple(id, hora, leido)

    private fun lista() = bien(bandeja.joinToString(",", """{"notices":[""", """],"unread":${bandeja.count { !it.third }}}""") { (id, hora, leido) ->
        """{"id":"$id","at":"$hora","title":"Aviso","read":$leido,"silent":false,"actions":["done","snooze"]}"""
    })

    /** Unido y con el push activado. */
    private suspend fun activo(): Homeserver = m.unido().also {
        s.responde["hub/notice.list"] = { lista() }
        assertTrue(it.activaPush(destino).isSuccess)
        s.pedidos.clear()
    }

    private suspend fun Homeserver.repaso(): Result<Unit> {
        puestas.clear()
        quitadas.clear()
        return repasa { r ->
            puestas += r.nuevos.map { it.id }
            quitadas += r.quitar
        }
    }

    private fun Homeserver.aviso(id: String) = avisos.estado.value.valor!!.avisos.first { it.id == id }

    // ---- Hecho y posponer ----

    @Test fun `los ejemplos del servidor traen lo nuevo`() = runBlocking {
        val h = m.unido()
        h.avisos.refresca()
        assertFalse(h.aviso("aviso-3").run { admiteHecho || admitePosponer || silencioso })
        assertTrue(h.aviso("aviso-2").run { admiteHecho && admitePosponer && silencioso })
        assertEquals(Instant.parse("2026-12-26T17:30:00Z"), entiende(Aviso.serializer(), fixture("hub/notice.get")).vuelve)
        assertTrue(h.hechoAviso("aviso-2").isSuccess && h.pospon("aviso-2", m.reloj.ahora).isSuccess)
        assertEquals(0, h.pendientes.value)
    }

    @Test fun `hecho y posponer sin red se ven, y salen despues`() = runBlocking {
        val h = m.unido()
        h.inicio.refresca()
        h.avisos.refresca()
        m.sinRed = true
        val hasta = Instant.parse("2026-12-26T17:30:00.123Z")
        assertTrue(h.pospon("aviso-2", hasta).isSuccess)
        assertEquals(Instant.parse("2026-12-26T17:30:00Z"), h.aviso("aviso-2").vuelve)
        assertTrue(h.aviso("aviso-2").leido)
        assertEquals(1, h.inicio.estado.value.valor!!.sinLeer)
        h.leeTodos() // no lo cancela
        assertNotNull(h.aviso("aviso-2").vuelve)
        assertTrue(h.hechoAviso("aviso-2").isSuccess)
        assertNull(h.aviso("aviso-2").vuelve)
        assertFalse(h.aviso("aviso-2").admiteHecho)
        assertEquals(0, h.avisos.estado.value.valor!!.sinLeer)

        m.sinRed = false
        s.pedidos.clear()
        val otra = m.otraVez()
        assertTrue(otra.vaciaCola())
        val p = s.pedidos.filter { it.op.startsWith("hub/notice") }
        assertEquals(listOf("hub/notice.snooze", "hub/notice.read", "hub/notice.done"), p.map { it.op })
        assertEquals("2026-12-26T17:30:00Z", p[0].texto("until"))
        assertEquals("aviso-2", p[2].texto("id"))
    }

    @Test fun `un hecho rechazado lo dice, no atasca y el aviso vuelve`() = runBlocking {
        val h = m.unido()
        h.avisos.refresca()
        s.responde["hub/notice.done"] = { mal(409, "conflict", "Este aviso no se puede dar por hecho.") }
        assertEquals("Este aviso no se puede dar por hecho.", h.hechoAviso("aviso-2").fallo()!!.texto)
        assertFalse(h.aviso("aviso-2").leido)
        assertEquals(0, h.pendientes.value)
        // Si la app no contesta, el servidor da 503: espera, y se sigue viendo hecho.
        s.responde["hub/notice.done"] = { mal(503, "unavailable") }
        assertTrue(h.hechoAviso("aviso-2").isSuccess)
        assertTrue(h.aviso("aviso-2").leido)
        assertEquals(1, h.pendientes.value)
    }

    @Test fun `una app que no responde no para lo de las demas`() = runBlocking {
        val h = m.unido()
        fun uno(id: String, app: String) = """{"id":"$id","at":"${m.reloj.ahora}","title":"A","app":"$app","read":false,"actions":["done","snooze"]}"""
        s.responde["hub/notice.list"] = { bien("""{"notices":[${uno("a", "habitos")},${uno("b", "habitos")},${uno("c", "agenda")}],"unread":3}""") }
        h.avisos.refresca()
        s.responde["hub/notice.done"] = { p -> if (p.texto("id") == "c") null else mal(503, "unavailable") }
        h.hechoAviso("a")
        h.hechoAviso("b")
        h.quitaAviso("a") // detrás de su «Hecho», o se perdería
        h.pospon("c", m.reloj.ahora.plusSeconds(3600))
        h.hechoAviso("c")
        assertEquals(Guardado.GUARDADO, h.guarda("https://prueba.example/a", "A").getOrThrow())
        assertEquals(3, h.pendientes.value)
        assertFalse(h.vaciaCola())
        fun que() = s.pedidos.filter { it.op.startsWith("hub/notice") && !it.op.endsWith("list") }.map { it.op.removePrefix("hub/notice.") + " " + it.texto("id") }
        assertEquals(listOf("snooze c", "done c"), que().filter { it != "done a" })

        s.responde.remove("hub/notice.done")
        s.pedidos.clear()
        assertTrue(h.vaciaCola())
        assertEquals(listOf("done a", "done b", "delete a"), que())

        // Con un 500, igual, hasta que se da por perdida.
        s.responde["noticias/item.mark"] = { mal(500, "internal") }
        h.marca("2026-11-09", "https://prueba.example/n", true)
        assertEquals(Guardado.GUARDADO, h.guarda("https://prueba.example/b", "B").getOrThrow())
        assertEquals(1, h.pendientes.value)
    }

    @Test fun `un pospuesto que ya ha vuelto se ve, aunque se perdiera la respuesta`() = runBlocking {
        val h = activo()
        bandeja += aviso("a")
        h.repaso()
        s.responde["hub/notice.snooze"] = { mal(503, "unavailable") }
        val hasta = m.reloj.ahora.plusSeconds(3600)
        h.pospon("a", hasta)
        h.repaso()
        assertEquals(listOf("a"), quitadas)
        m.reloj.ahora = hasta.plusSeconds(30)
        bandeja[0] = aviso("a")
        h.repaso()
        assertEquals(listOf("a"), puestas)
    }

    // ---- Activar ----

    @Test fun `al activar no salta lo atrasado, y lo que llegue despues si`() = runBlocking {
        val h = m.unido()
        s.responde["hub/notice.list"] = { lista() }
        bandeja += aviso("viejo")
        assertTrue(h.repaso().isSuccess) // sin activar, nada
        assertEquals(emptyList<String>(), puestas + s.pedidos.map { it.op })
        // Uno llega justo mientras se activa.
        s.responde["hub/push.set"] = {
            bandeja += aviso("justo")
            null
        }
        assertFalse(h.pushActivo.value)
        assertTrue(h.activaPush(destino).isSuccess)
        assertTrue(h.pushActivo.value)
        val p = s.de("hub/push.set").single()
        assertEquals(listOf("https://push.example/abc", "clave", "secreto"), listOf("endpoint", "p256dh", "auth").map { p.texto(it) })
        h.repaso()
        assertEquals(listOf("justo"), puestas)
        // Otro destino, o el mismo otra vez, no se come lo que aún no ha salido.
        bandeja += aviso("otro")
        s.responde.remove("hub/push.set")
        assertTrue(h.activaPush(destino.copy(endpoint = "https://push.example/def")).isSuccess)
        h.repaso()
        assertEquals(listOf("otro"), puestas)
    }

    @Test fun `si no se puede activar o apagar, se queda como estaba`() = runBlocking {
        val h = m.unido()
        s.responde["hub/push.set"] = { mal(503, "unavailable") }
        assertTrue(h.activaPush(destino).isFailure)
        assertFalse(h.pushActivo.value)
        m.sinRed = true
        assertEquals(Fallo.SinRed, h.activaPush(destino).fallo())
        m.sinRed = false
        s.responde.clear()
        assertTrue(h.activaPush(destino).isSuccess)
        m.sinRed = true
        assertEquals(Fallo.SinRed, h.apagaPush().fallo())
        assertTrue(h.pushActivo.value && m.otraVez().pushActivo.value)
        m.sinRed = false
        assertTrue(h.apagaPush().isSuccess)
        assertEquals(1, s.de("hub/push.unset").size)
        assertFalse(h.pushActivo.value || m.otraVez().pushActivo.value)
    }

    @Test fun `renovar no toca lo ensenado, y no deshace lo que se quito en la web`() = runBlocking {
        val h = activo()
        bandeja += aviso("a")
        h.repaso()
        bandeja += aviso("b")
        assertTrue(h.renuevaPush(destino).isSuccess)
        assertEquals("true", s.de("hub/push.set").single().texto("renew"))
        h.repaso()
        assertEquals(listOf("b"), puestas)

        s.responde["hub/push.set"] = { mal(503, "unavailable") }
        assertEquals(Fallo.ServidorCaido, h.renuevaPush(destino).fallo())
        assertTrue(h.pushActivo.value)
        s.responde["hub/push.set"] = { mal(409, "push_off", "Los has quitado.") }
        assertEquals(Fallo.AvisosQuitados, h.renuevaPush(destino).fallo())
        assertFalse(h.pushActivo.value || m.otraVez().pushActivo.value)

        s.responde.remove("hub/push.set")
        s.pedidos.clear()
        assertTrue(h.activaPush(destino).isSuccess && h.pushActivo.value)
        assertNull(s.de("hub/push.set").single().texto("renew"))
    }

    @Test fun `la clave y la prueba`() = runBlocking {
        val h = activo()
        assertTrue(h.clavePush().getOrThrow().startsWith("BP4z"))
        assertTrue(h.pruebaPush().isSuccess)
        s.responde["hub/push.test"] = { mal(429, "rate_limited") }
        assertEquals(Fallo.Limite, h.pruebaPush().fallo())
        assertTrue(h.pushActivo.value)
        // El servidor ya no lo tiene: aquí tampoco se dice que sí.
        s.responde["hub/push.test"] = { mal(409, "push_off", "No está activado.") }
        assertEquals("No está activado.", h.pruebaPush().fallo()!!.texto)
        assertFalse(h.pushActivo.value)
    }

    @Test fun `un servidor anterior se dice, y no cuesta la cuenta`() = runBlocking {
        val h = activo()
        listOf("push.key", "push.set", "push.unset", "push.test").forEach { op ->
            s.responde["hub/$op"] = { mal(404, "not_found", "Eso no existe.") }
        }
        assertEquals(Fallo.ServidorAnterior, h.clavePush().fallo())
        assertEquals(Fallo.ServidorAnterior, h.pruebaPush().fallo())
        assertEquals(Fallo.ServidorAnterior, h.activaPush(destino).fallo())
        assertTrue(h.apagaPush().isSuccess) // ese no manda ninguno
        assertFalse(h.pushActivo.value)
        // Uno de antes de la app no contesta ni al reto: no se sabe, y se prueba luego.
        s.responde["hub/device.challenge"] = { mal(404, "not_found") }
        assertEquals(Fallo.ServidorCaido, h.clavePush().fallo())
        assertNotNull(h.vinculo.value)
    }

    @Test fun `el destino no se cuela en un log`() = assertEquals("DestinoPush", destino.toString())

    // ---- Repasar ----

    @Test fun `un aviso no sale dos veces, ni con dos repasos a la vez ni al abrir de nuevo`() = runBlocking {
        val h = activo()
        bandeja += aviso("a")
        val veces = CopyOnWriteArrayList<String>()
        (1..8).map { async(Dispatchers.IO) { h.repasa { r -> veces += r.nuevos.map { it.id } } } }.awaitAll()
        assertEquals(listOf("a"), veces)
        m.otraVez().repaso()
        assertEquals(emptyList<String>(), puestas)
    }

    @Test fun `lo que no se ha llegado a pintar sale la proxima vez`() = runBlocking {
        val h = activo()
        bandeja += aviso("a")
        assertTrue(runCatching { h.repasa { error("no") } }.isFailure)
        s.responde["hub/notice.list"] = { mal(503, "unavailable") }
        assertEquals(Fallo.ServidorCaido, h.repaso().fallo())
        s.responde["hub/notice.list"] = { lista() }
        h.repaso()
        assertEquals(listOf("a"), puestas)
    }

    @Test fun `no vale una lista pedida antes de que llegara el aviso`() = runBlocking {
        val h = activo()
        val pedido = CountDownLatch(1)
        val sigue = CountDownLatch(1)
        s.responde["hub/notice.list"] = {
            val vieja = lista()
            pedido.countDown()
            sigue.await()
            vieja
        }
        val mirando = async(Dispatchers.IO) { h.avisos.refresca() }
        withContext(Dispatchers.IO) { pedido.await() }
        bandeja += aviso("a")
        s.responde["hub/notice.list"] = { lista() }
        val repaso = async(Dispatchers.IO) { h.repaso() }
        Thread.sleep(200) // que se ponga a la cola
        sigue.countDown()
        assertTrue(mirando.await() && repaso.await().isSuccess)
        assertEquals(listOf("a"), puestas)
    }

    @Test fun `la notificacion se quita con hecho y vuelve si el servidor lo rechaza`() = runBlocking {
        val h = activo()
        bandeja += aviso("a")
        bandeja += aviso("b")
        h.repaso()
        assertEquals(listOf("a", "b"), puestas)
        s.responde["hub/notice.done"] = { mal(503, "unavailable") }
        h.hechoAviso("a")
        h.repaso()
        assertEquals(listOf("a"), quitadas)
        assertEquals(emptyList<String>(), puestas)
        // Más tarde, con la app cerrada, resulta que no.
        s.responde["hub/notice.done"] = { mal(409, "conflict") }
        val otra = m.otraVez()
        assertFalse(otra.tocaRepasar)
        assertTrue(otra.vaciaCola())
        assertTrue(otra.tocaRepasar)
        otra.repaso()
        assertFalse(otra.tocaRepasar)
        assertEquals(listOf("a"), puestas)
        assertEquals(emptyList<String>(), quitadas)
        otra.repaso()
        assertEquals(emptyList<String>(), puestas)
        // Y también si el no llega a mitad de un repaso.
        assertTrue(otra.repasa { assertTrue(otra.hechoAviso("a").isFailure) }.isSuccess && otra.tocaRepasar)
        otra.repaso()
        assertEquals(listOf("a"), puestas)
    }

    @Test fun `al desvincular no queda nada`() = runBlocking {
        val h = activo()
        bandeja += aviso("a")
        h.repaso()
        assertTrue(h.desvincula().isSuccess)
        assertFalse(h.pushActivo.value)
        assertTrue(m.almacen.ficheros.isEmpty())
        assertEquals(Fallo.Desvinculado, h.repaso().fallo())
        // Y si se quita desde otro sitio mientras tanto, tampoco se apunta nada.
        val otra = m.unido()
        assertTrue(otra.activaPush(destino).isSuccess)
        bandeja += aviso("b")
        assertEquals(Fallo.Desvinculado, otra.repasa { otra.desvincula() }.fallo())
        assertTrue(m.almacen.ficheros.isEmpty())
    }
}
