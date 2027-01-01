package io.github.odps.homeserver.nucleo

import java.time.Instant
import java.util.concurrent.CountDownLatch
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.async
import kotlinx.coroutines.launch
import kotlinx.coroutines.runBlocking
import kotlinx.coroutines.withContext
import mockwebserver3.MockResponse
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

private const val DIA = "2026-11-09"
private const val LLUVIA = "https://medio-b.example/lluvias"
private const val CLIMA = "https://world.example/clima?a=1&b=2"

class DatosTest {
    private val s = Servidor()
    private val m = Movil(s)

    @After fun cierra() = s.close()

    private fun Digest.leida(enlace: String) = secciones.flatMap { it.noticias }.first { it.enlace == enlace }.leida

    @Test fun `los ejemplos del servidor se entienden`() = runBlocking {
        val h = m.unido()
        assertTrue(h.inicio.refresca() && h.avisos.refresca() && h.archivo.refresca() && h.digest(null).refresca())
        val i = h.inicio.estado.value.valor!!
        assertEquals(listOf("dossier", "noticias", "asistente", "leer", "hola"), i.apps.map { it.id })
        assertTrue(i.chat)
        assertEquals(2, i.sinLeer)
        val a = h.avisos.estado.value.valor!!
        assertEquals(Instant.parse("2026-12-26T08:00:00.500Z"), a.avisos[1].hora)
        assertEquals("/noticias/", a.avisos[0].enlace)
        assertNull(a.avisos[1].vuelve)
        assertEquals(DiaArchivo(DIA, 6, 1), h.archivo.estado.value.valor!!.dias[0])
        val d = h.digest(null).estado.value.valor!!
        assertEquals(DIA, d.dia)
        assertEquals(2, d.resumen[0].lineas.size)
        assertEquals("spain", d.secciones[0].tipo)
        assertEquals(listOf("Medio B", "Medio C"), d.secciones[0].noticias[0].otros)
        assertTrue(d.secciones[0].noticias[0].leida)
        assertEquals(6, d.total)
        assertEquals("https://prueba.example/_app/abrir?c=ejemplo", h.abreWeb(app = "dossier").getOrThrow())
    }

    @Test fun `sin red se ve lo ultimo con su hora`() = runBlocking {
        val h = m.unido()
        assertEquals(Estado<Digest>(null, null, true, null), h.digest(null).estado.value)
        h.digest(null).refresca()
        val cuando = m.reloj.ahora

        m.reloj.ahora = cuando.plusSeconds(7200)
        m.sinRed = true
        val otra = m.otraVez()
        assertFalse(otra.digest(null).refresca())
        val e = otra.digest(null).estado.value
        assertEquals(DIA, e.valor!!.dia)
        assertEquals(cuando, e.de)
        assertEquals(Fallo.SinRed, e.fallo)
        assertFalse(e.cargando)
        // Y también en el archivo, sin haberlo abierto por su día.
        otra.digest(DIA).refresca()
        assertNotNull(otra.digest(DIA).estado.value.valor)
        // El hueco se comparte cada 60 días: el de otro día no se cuela.
        otra.digest("2026-09-10").refresca()
        assertNull(otra.digest("2026-09-10").estado.value.valor)
    }

    @Test fun `marcar sin red se ve y sale al volver, aunque se cierre la app`() = runBlocking {
        val h = m.unido()
        h.digest(null).refresca()
        h.archivo.refresca()
        m.sinRed = true
        h.marca(DIA, LLUVIA, true)
        h.marca(DIA, CLIMA, true)
        h.marca(DIA, CLIMA, false) // lo último es lo que vale
        assertTrue(h.digest(null).estado.value.valor!!.leida(LLUVIA))
        assertTrue(h.digest(DIA).estado.value.valor!!.leida(LLUVIA))
        assertEquals(2, h.archivo.estado.value.valor!!.dias[0].leidas)
        assertEquals(2, h.pendientes.value)
        assertFalse(h.vaciaCola())

        val otra = m.otraVez()
        otra.digest(null).refresca()
        assertTrue(otra.digest(null).estado.value.valor!!.leida(LLUVIA))
        m.sinRed = false
        s.pedidos.clear()
        assertTrue(otra.vaciaCola())
        assertEquals(listOf(LLUVIA to "true", CLIMA to "false"), s.de("noticias/item.mark").map { it.texto("link") to it.texto("read") })
        assertEquals(0, otra.pendientes.value)
        assertTrue(m.otraVez().vaciaCola())
        assertEquals(2, s.de("noticias/item.mark").size)
    }

    @Test fun `lo que no se sabe si llego se repite con la misma clave`() = runBlocking {
        val h = m.unido()
        s.responde["leer/item.save"] = { mal(503, "unavailable") }
        assertEquals(Guardado.EN_COLA, h.guarda("https://prueba.example/a", "A").getOrThrow())
        s.responde.clear()
        assertTrue(h.vaciaCola())
        val (una, dos) = s.de("leer/item.save")
        assertEquals(una.clave, dos.clave)
        assertTrue(una.clave!!.matches(Regex("[A-Za-z0-9_-]{16,64}")))
    }

    @Test fun `la que el servidor rechaza no atasca a las demas`() = runBlocking {
        val h = m.unido()
        h.digest(null).refresca()
        m.sinRed = true
        h.marca("2026-01-01", "https://prueba.example/vieja", true)
        h.marca(DIA, LLUVIA, true)
        m.sinRed = false
        s.responde["noticias/item.mark"] = { p -> if (p.texto("day") == DIA) null else mal(404, "not_found") }
        assertTrue(h.vaciaCola())
        assertEquals(2, s.de("noticias/item.mark").size)
    }

    @Test fun `un servidor de antes de la app no tira la cola`() = runBlocking {
        // El token de antes puede seguir en memoria, o no.
        for (conToken in listOf(true, false)) {
            val h = m.unido()
            if (conToken) h.inicio.refresca()
            val nadie = { _: Pedido -> mal(404, "not_found", "Eso no existe.") }
            val todas = listOf("hub/device.challenge", "hub/device.token", "hub/home.get", "noticias/item.mark", "noticias/digest.get", "leer/item.save")
            todas.forEach { s.responde[it] = nadie }
            assertEquals(Guardado.EN_COLA, h.guarda("https://prueba.example/a", "A").getOrThrow())
            h.marca(DIA, LLUVIA, true)
            assertFalse(h.vaciaCola())
            assertEquals(2, h.pendientes.value)
            h.inicio.refresca()
            assertEquals(Fallo.ServidorCaido, h.inicio.estado.value.fallo)
            assertNotNull(h.vinculo.value)

            s.responde.clear()
            s.pedidos.clear()
            assertTrue(h.vaciaCola())
            assertEquals(listOf("leer/item.save", "noticias/item.mark"), s.pedidos.map { it.op }.filter { it.startsWith("leer") || it.endsWith("mark") })
            assertTrue(h.desvincula().isSuccess)
        }
    }

    @Test fun `un 500 al pedir el token no cuenta contra lo pendiente`() = runBlocking {
        val h = m.unido()
        s.responde["hub/device.token"] = { mal(500, "internal") }
        h.marca(DIA, LLUVIA, true)
        repeat(8) { assertFalse(h.vaciaCola()) }
        assertEquals(1, h.pendientes.value)
    }

    @Test fun `los avisos, tambien los de la segunda pagina`() = runBlocking {
        val h = m.unido()
        fun aviso(n: Int) = """{"id":"a$n","at":"2026-11-09T07:00:00Z","title":"Aviso $n","read":false}"""
        s.responde["hub/notice.list"] = { p ->
            if (p.texto("before") == "a3.1") bien("""{"notices":[${aviso(3)},${aviso(4)}],"unread":4}""")
            else bien("""{"notices":[${aviso(1)},${aviso(2)},${aviso(3)}],"next":"a3.1","unread":4}""")
        }
        assertTrue(h.avisos.refresca())
        val a = h.avisos.estado.value.valor!!
        assertEquals(listOf("a1", "a2", "a3", "a4"), a.avisos.map { it.id })
        assertEquals(4, a.sinLeer)
        assertNull(a.siguiente)
    }

    @Test fun `un no que no es del servidor no tira nada`() = runBlocking {
        val h = m.unido()
        val portal = MockResponse.Builder().code(403).addHeader("Content-Type", "text/html").body("<h1>Wifi</h1>").build()
        for (r in listOf(portal, portal.newBuilder().code(200).build(), portal.newBuilder().code(404).build(), mal(429, "rate_limited"), mal(401, "unauthenticated"))) {
            s.responde["noticias/item.mark"] = { r }
            h.marca(DIA, LLUVIA, true)
            assertFalse(h.vaciaCola())
            assertEquals(1, h.pendientes.value)
        }
    }

    @Test fun `con el servidor colgado diez marcas a la vez no son diez esperas`() = runBlocking {
        val h = m.unido()
        s.responde["noticias/item.mark"] = {
            Thread.sleep(500)
            mal(503, "unavailable")
        }
        (1..10).map { launch(Dispatchers.IO) { h.marca(DIA, "https://prueba.example/$it", true) } }.forEach { it.join() }
        assertEquals(10, h.pendientes.value)
        assertTrue(s.de("noticias/item.mark").size <= 2)
    }

    @Test fun `un 500 que no se arregla acaba dejando paso`() = runBlocking {
        val h = m.unido()
        s.responde["noticias/item.mark"] = { mal(500, "internal") }
        h.marca(DIA, LLUVIA, true)
        repeat(3) { assertFalse(h.vaciaCola()) }
        assertEquals(1, h.pendientes.value)
        assertTrue(h.vaciaCola())
        assertEquals(5, s.de("noticias/item.mark").size)
    }

    @Test fun `guardar`() = runBlocking {
        val h = m.unido()
        assertEquals(Guardado.GUARDADO, h.guarda(" https://prueba.example/a ", " Uno ").getOrThrow())
        assertEquals("Uno", s.de("leer/item.save").single().texto("title"))
        assertTrue("https://prueba.example/a" in h.guardadas.value)
        s.responde["leer/item.save"] = { bien("""{"state":"already"}""") }
        assertEquals(Guardado.YA_ESTABA, h.guarda("https://prueba.example/a", null).getOrThrow())
        s.responde["leer/item.save"] = { mal(403, "forbidden", "Tu cuenta no tiene esta app.") }
        assertEquals("Tu cuenta no tiene esta app.", h.guarda("https://prueba.example/b", null).fallo()!!.texto)
        assertFalse("https://prueba.example/b" in h.guardadas.value)
        assertEquals(0, h.pendientes.value)
        assertTrue(h.guarda("hola", null).isFailure)
        m.sinRed = true
        assertEquals(Guardado.EN_COLA, h.guarda("https://prueba.example/c", null).getOrThrow())
        assertTrue("https://prueba.example/c" in h.guardadas.value)
    }

    @Test fun `que noticias estan ya en Leer`() = runBlocking {
        val h = m.unido()
        h.digest(null).refresca()
        assertEquals(setOf("https://medio-a.example/vivienda"), h.guardadas.value)
        // Si otra vez no se puede saber, se queda como estaba.
        s.responde["leer/item.saved"] = { mal(503, "unavailable") }
        assertTrue(h.digest(null).refresca())
        assertEquals(1, h.guardadas.value.size)
        // A quien no lo tiene no se le pregunta.
        s.responde["hub/home.get"] = { bien("""{"user":"luis","name":"Luis","apps":[{"id":"noticias","title":"Noticias"}]}""") }
        h.inicio.refresca()
        s.pedidos.clear()
        h.digest(null).refresca()
        assertEquals(0, s.de("leer/item.saved").size)
    }

    @Test fun `avisos`() = runBlocking {
        val h = m.unido()
        h.inicio.refresca()
        h.avisos.refresca()
        m.sinRed = true
        h.leeAviso("aviso-3")
        h.leeAviso("aviso-3")
        assertEquals(1, h.avisos.estado.value.valor!!.sinLeer)
        assertEquals(1, h.inicio.estado.value.valor!!.sinLeer)
        h.quitaAviso("aviso-2")
        assertEquals(listOf("aviso-3"), h.avisos.estado.value.valor!!.avisos.map { it.id })
        assertEquals(0, h.inicio.estado.value.valor!!.sinLeer)
        m.sinRed = false
        // El servidor aún contesta los de antes: lo pendiente se ve encima.
        s.responde["hub/notice.read"] = { mal(503, "unavailable") }
        h.avisos.refresca()
        assertEquals(1, h.avisos.estado.value.valor!!.avisos.size)
        assertEquals(0, h.avisos.estado.value.valor!!.sinLeer)
    }

    @Test fun `leer todos dice hasta cual`() = runBlocking {
        val h = m.unido()
        h.avisos.refresca()
        h.leeTodos()
        assertEquals(0, h.avisos.estado.value.valor!!.sinLeer)
        val p = s.de("hub/notice.read").single()
        assertEquals("aviso-3" to "2026-12-26T09:00:00Z", p.texto("up_to") to p.texto("at"))
    }

    @Test fun `marcar mientras se baja no se pierde`() = runBlocking {
        val h = m.unido()
        h.digest(null).refresca()
        val pedido = CountDownLatch(1)
        val sigue = CountDownLatch(1)
        s.responde["noticias/digest.get"] = {
            pedido.countDown()
            sigue.await()
            null // el servidor contesta lo de antes de marcar
        }
        val r = async(Dispatchers.IO) { h.digest(null).refresca() }
        withContext(Dispatchers.IO) { pedido.await() }
        h.marca(DIA, LLUVIA, true)
        assertEquals(0, h.pendientes.value) // y ya ha salido
        sigue.countDown()
        assertTrue(r.await())
        assertTrue(h.digest(null).estado.value.valor!!.leida(LLUVIA))
    }

    @Test fun `lo que llega despues de desvincular no se guarda`() = runBlocking {
        val h = m.unido()
        val pedido = CountDownLatch(1)
        val sigue = CountDownLatch(1)
        s.responde["noticias/digest.get"] = {
            pedido.countDown()
            sigue.await()
            null
        }
        val r = async(Dispatchers.IO) { h.digest(null).refresca() }
        withContext(Dispatchers.IO) { pedido.await() }
        h.desvincula()
        sigue.countDown()
        assertFalse(r.await())
        assertNull(h.digest(null).estado.value.valor)
        assertTrue(m.almacen.ficheros.isEmpty())
    }

    @Test fun `que app se ve dentro de otra`() {
        fun inicio(apps: String) = json.decodeFromString(Inicio.serializer(), """{"user":"ana","name":"Ana","apps":[$apps]}""")
        val agenda = """{"id":"agenda","title":"Agenda"}"""
        val dentro = """{"id":"habitos","title":"Hábitos","inside":"agenda"}"""
        assertEquals("agenda", inicio("$agenda,$dentro").dentroDe("habitos"))
        assertNull(inicio("$agenda,$dentro").dentroDe("agenda"))
        assertNull(inicio(dentro).dentroDe("habitos")) // sin la otra, suelta
        assertNull(inicio("""$agenda,{"id":"habitos","title":"Hábitos"}""").dentroDe("habitos")) // un servidor anterior
        assertNull(inicio("""$agenda,{"id":"gastos","title":"Gastos","inside":"agenda"}""").dentroDe("gastos")) // uno más nuevo: aquí no tendría por dónde entrar
    }

    @Test fun `cancelar no deja nada cargando`() = runBlocking {
        val h = m.unido()
        val pedido = CountDownLatch(1)
        s.responde["hub/home.get"] = {
            pedido.countDown()
            Thread.sleep(1000)
            null
        }
        val j = launch(Dispatchers.IO) { h.inicio.refresca() }
        withContext(Dispatchers.IO) { pedido.await() }
        j.cancel()
        j.join()
        assertFalse(h.inicio.estado.value.cargando)
        s.responde.clear()
        assertTrue(h.inicio.refresca())
    }

    @Test fun `la tarea diaria`() = runBlocking {
        assertTrue(m.otraVez().preparaDia()) // sin cuenta no hace nada
        assertTrue(s.pedidos.isEmpty())
        val h = m.unido()
        s.responde["noticias/digest.get"] = { mal(503, "unavailable") }
        assertFalse(h.preparaDia()) // que se pruebe en un rato
        s.responde["noticias/digest.get"] = { mal(403, "forbidden") }
        assertTrue(h.preparaDia()) // sin Noticias no hay nada que esperar
        s.responde.clear()
        assertTrue(h.preparaDia())
        assertNotNull(h.digest(null).estado.value.valor)
        assertNotNull(h.inicio.estado.value.valor)
    }

    @Test fun `una cache rota es como no tenerla`() = runBlocking {
        val h = m.unido()
        h.inicio.refresca()
        m.almacen.guarda("inicio", "{".toByteArray())
        m.almacen.guarda("cola", "no".toByteArray())
        m.sinRed = true
        val otra = m.otraVez()
        otra.inicio.refresca()
        assertNull(otra.inicio.estado.value.valor)
        assertEquals(0, otra.pendientes.value)
        assertTrue(otra.vaciaCola())
    }
}
