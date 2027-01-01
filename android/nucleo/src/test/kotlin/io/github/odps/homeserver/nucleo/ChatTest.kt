package io.github.odps.homeserver.nucleo

import java.time.Instant
import java.util.concurrent.CopyOnWriteArrayList
import java.util.concurrent.CountDownLatch
import java.util.concurrent.TimeUnit
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.async
import kotlinx.coroutines.cancelAndJoin
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.launch
import kotlinx.coroutines.runBlocking
import kotlinx.coroutines.withContext
import kotlinx.coroutines.withTimeout
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.jsonPrimitive
import kotlinx.serialization.json.long
import mockwebserver3.MockResponse
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

private const val GET = "asistente/chat.get"
private const val SEND = "asistente/chat.send"
private const val ATTACH = "asistente/chat.attach"
private const val CLEAR = "asistente/chat.clear"

/** El chat del servidor, en pequeño: compara lo que trae la app con lo que hay, y espera a que cambie. */
private class Charla(private val s: Servidor) {
    private val candado = Any()
    private var seq = 10L
    private var haciendo: String? = null
    private var items = listOf<String>()
    private var mas: Long? = null
    private var ultimo = 100L
    val dichos = CopyOnWriteArrayList<String>()

    init {
        s.responde[GET] = ::pagina
        s.responde[CLEAR] = ::borra
        s.responde[SEND] = { p -> bien("""{"turn":${dice(p.texto("id")!!, p.texto("text") ?: "opción ${p.texto("option")}")}}""") }
    }

    /** Llega algo de la persona. Repetirlo no lo pone dos veces. */
    fun dice(id: String, texto: String): Long = synchronized(candado) {
        if (items.none { id in it }) {
            dichos += texto
            pon(mensaje(++ultimo, "persona", texto, id), """{"espera":$ultimo}""")
        }
        ultimo
    }

    fun contesta(texto: String) = synchronized(candado) {
        items = items.filter { "espera" !in it }
        haciendo = null
        pon(mensaje(++ultimo, "talia", texto))
    }

    fun pon(vararg e: String) = synchronized(candado) {
        items = items + e
        seq++
    }

    fun haz(que: String) = synchronized(candado) {
        haciendo = """{"turn":$ultimo,"text":"$que"}"""
    }

    /** chat.clear. */
    fun borra(p: Pedido): MockResponse = synchronized(candado) {
        if (items.any { "espera" in it }) return mal(409, "ocupada", "Espera a que conteste, o páralo, y vuelve a probar.")
        if (p.texto("keep") == "true") items = items + RAYA else items = emptyList()
        mas = null
        bien("""{"seq":${++seq}}""")
    }

    fun pagina(mas: Long?, vararg e: String) = synchronized(candado) {
        this.mas = mas
        items = e.toList()
        seq++
    }

    private fun pagina(p: Pedido): MockResponse {
        val suyo = p.cuerpo["seq"]?.jsonPrimitive?.long
        fun igual() = synchronized(candado) { suyo == seq && (p.cuerpo["doing"] as? JsonObject)?.toString() == haciendo }
        val hasta = System.nanoTime() + 1_200_000_000
        while (igual() && System.nanoTime() < hasta) Thread.sleep(20)
        return synchronized(candado) {
            val doing = haciendo?.let { ""","doing":$it""" }.orEmpty()
            val cuerpo = if (suyo == seq) "" else ""","items":[${items.joinToString(",")}]""" + mas?.let { ""","more":$it""" }.orEmpty()
            bien("""{"seq":$seq$doing$cuerpo}""")
        }
    }
}

private fun mensaje(id: Long, de: String, texto: String, cliente: String? = null) =
    """{"mensaje":{"id":$id,"turno":$id,"de":"$de","via":"web","cuando":"2026-11-09T08:00:00+01:00","texto":[{"b":"p","t":[{"v":"$texto"}]}]""" +
        cliente?.let { ""","id_cliente":"$it"""" }.orEmpty() + "}}"

private const val RAYA = """{"raya":"Conversación nueva"}"""

private fun dia(d: String) = """{"dia":"$d"}"""

private fun EstadoChat.textos() = elementos.mapNotNull { e -> e.dia ?: e.mensaje?.let { m -> m.texto.joinToString("") { b -> b.t.joinToString("") { it.v } } } }

class ChatTest {
    private val s = Servidor()
    private val m = Movil(s)

    @After fun cierra() = s.close()

    private fun prueba(hace: suspend CoroutineScope.() -> Unit) = runBlocking { withTimeout(30_000) { hace() } }

    private suspend fun Chat.hasta(que: (EstadoChat) -> Boolean) = withTimeout(14_000) { estado.first(que) }

    /** Con el chat a la vista mientras dura [hace]. */
    private suspend fun CoroutineScope.mirando(c: Chat, hace: suspend () -> Unit) {
        val vista = launch(Dispatchers.Default) { c.sigue() }
        try {
            hace()
        } finally {
            vista.cancelAndJoin()
        }
    }

    @Test fun `los ejemplos del servidor se entienden`() = prueba {
        val c = m.unido().chat
        s.responde[GET] = { p -> bien(fixture(if ("seq" in p.cuerpo) "asistente/chat.get-haciendo" else "asistente/chat.get")) }
        mirando(c) {
            val e = c.hasta { it.haciendo?.texto != null }
            assertEquals("Mirando la agenda…", e.haciendo!!.texto)
            assertTrue(e.enMarcha && e.elementos.last().espera == 45L)
            assertEquals(emptyList<Bloque>(), e.elementos.first { it.mensaje?.id == 105L }.mensaje!!.texto)
            assertTrue(e.elementos.none { it == Elemento() })
        }
        assertEquals("""{"turn":45}""", s.de(GET)[1].cuerpo["doing"].toString())
        assertEquals("25", s.de(GET)[1].texto("wait"))
        assertTrue(c.pulsa("m:o:1").getOrThrow().texto[0].t[0].v.isNotEmpty())
        assertTrue(c.contesta("00000000-0000-4000-8000-000000000062", true).isSuccess)
        assertTrue(c.para(45).isSuccess && c.reintenta(44).isSuccess)

        // Lo que contestan al mandar: si no se entendiera, seguiría en la cola.
        c.escribe("hola")
        c.manda(Adjunto(TipoAdjunto.VOZ, ByteArray(9)))
        c.ubicacion(1.5, 2.5)
        mirando(c) { c.hasta { it.pendientes.isEmpty() } }
        assertEquals(1, s.de(ATTACH).size)
        assertTrue(c.empieza(borra = true).isSuccess)

        fun lee(f: String) = entiende(PaginaChat.serializer(), fixture("asistente/$f"))
        assertNull(lee("chat.get-igual").elementos)
        assertTrue(lee("chat.get-vacio").let { it.elementos!!.isEmpty() && it.falta != null })
        assertEquals(0, lee("chat.get-opciones").elementos!!.last().mensaje!!.opciones[0].n)
    }

    @Test fun `lo escrito sin red sale en orden y no se ve dos veces`() = prueba {
        val charla = Charla(s)
        val h = m.unido()
        m.sinRed = true
        assertTrue(h.chat.escribe(" uno ").isSuccess && h.chat.escribe("dos").isSuccess)
        assertTrue(h.chat.estado.value.enMarcha)

        m.reloj.ahora = m.reloj.ahora.plusSeconds(90)
        val c = m.otraVez().chat // y aunque se cierre la app
        val malos = CopyOnWriteArrayList<String>()
        val mira = launch(Dispatchers.Default) {
            var antes = emptyList<String>()
            c.estado.collect { e ->
                val todo = e.textos() + e.pendientes.map { it.texto }
                if (todo.distinct() != todo || !todo.containsAll(antes)) malos += todo.toString()
                antes = todo
            }
        }
        mirando(c) {
            c.hasta { it.fallo == Fallo.SinRed && it.pendientes.map { p -> p.texto } == listOf("uno", "dos") }
            m.sinRed = false
            c.hayRed()
            c.hasta { it.pendientes.isEmpty() && it.textos() == listOf("uno", "dos") }
            c.escribe("tres")
            c.hasta { it.pendientes.isEmpty() && it.textos() == listOf("uno", "dos", "tres") }
        }
        mira.cancelAndJoin()
        assertEquals(emptyList<String>(), malos.toList())
        assertEquals(listOf("uno", "dos", "tres"), charla.dichos.toList())
        assertEquals("90", s.de(SEND)[0].texto("ago"))
    }

    @Test fun `si se pierde la respuesta se repite con el mismo id`() = prueba {
        val charla = Charla(s)
        val c = m.unido().chat
        // Ha llegado, pero la app no lo sabe ni puede verlo en la página.
        val buena = s.responde[GET]!!
        s.responde[GET] = { p -> if (s.de(SEND).size < 2) mal(503, "unavailable") else buena(p) }
        s.responde[SEND] = { p ->
            charla.dice(p.texto("id")!!, p.texto("text")!!)
            if (s.de(SEND).size == 1) mal(503, "interno") else bien("""{"turn":1}""")
        }
        c.escribe("hola")
        mirando(c) { c.hasta { it.pendientes.isEmpty() && it.textos() == listOf("hola") } }
        assertEquals(2, s.de(SEND).size)
        assertEquals(1, s.de(SEND).map { it.texto("id") }.distinct().size)
        assertEquals(listOf("hola"), charla.dichos.toList())
    }

    @Test fun `un rechazo se queda a la vista y no para a los de detras`() = prueba {
        val charla = Charla(s)
        val c = m.unido().chat
        val bueno = s.responde[SEND]!!
        s.responde[SEND] = { p -> if (p.texto("text") == "malo") mal(413, "demasiado_largo", "Es demasiado largo.") else bueno(p) }
        c.escribe("malo")
        c.escribe("bueno")
        mirando(c) {
            val p = c.hasta { it.textos() == listOf("bueno") && it.pendientes.size == 1 }.pendientes.single()
            assertEquals(EstadoPendiente.RECHAZADO to "Es demasiado largo.", p.estado to p.motivo)
            s.responde[SEND] = bueno
            assertTrue(c.reenvia(p.id).isSuccess)
            c.hasta { it.pendientes.isEmpty() && it.textos() == listOf("bueno", "malo") }
        }
        val ids = s.de(SEND).filter { it.texto("text") == "malo" }.map { it.texto("id") }
        assertNotEquals(ids[0], ids[1])
        assertEquals(listOf("bueno", "malo"), charla.dichos.toList())
    }

    @Test fun `con la cola del servidor llena espera, aunque sea un 409`() = prueba {
        Charla(s)
        val c = m.unido().chat
        val bueno = s.responde[SEND]!!
        s.responde[SEND] = { p -> if (s.de(SEND).size == 1) mal(409, "cola_llena") else bueno(p) }
        c.escribe("hola")
        mirando(c) { c.hasta { it.textos() == listOf("hola") && it.pendientes.isEmpty() } }
    }

    @Test fun `un servidor sin chat no tira la cola`() = prueba {
        val c = m.unido().chat
        listOf(GET, SEND).forEach { s.responde[it] = { mal(404, "not_found", "Eso no existe.") } }
        c.escribe("hola")
        mirando(c) { c.hasta { it.fallo == Fallo.ServidorAnterior && s.de(SEND).isNotEmpty() && it.pendientes.single().estado == EstadoPendiente.EN_COLA } }
    }

    @Test fun `una orden deja de estar pendiente al llegar a su seq`() = prueba {
        val charla = Charla(s)
        val c = m.unido().chat
        s.responde[SEND] = { bien("""{"seq":11}""") }
        mirando(c) {
            c.hasta { it.de != null }
            c.escribe("/ayuda")
            withTimeout(5_000) { while ("\"hecha\":true" !in m.almacen.lee("chat-cola")!!.decodeToString()) delay(10) }
            assertEquals(EstadoPendiente.SUBIENDO, c.estado.value.pendientes.single().estado)
            charla.pon("""{"orden":{"seq":11,"pide":"/ayuda","texto":[],"cuando":"2026-11-09T08:00:00Z"}}""")
            assertTrue(c.hasta { it.elementos.singleOrNull()?.orden?.seq == 11L }.pendientes.isEmpty())
        }
    }

    @Test fun `un fichero va aparte y se borra al salir o al descartarlo`() = prueba {
        val charla = Charla(s)
        val c = m.unido().chat
        assertTrue(c.manda(Adjunto(TipoAdjunto.PDF, "%PDF-luz".toByteArray(), "luz.pdf", "¿Cuánto es?")).isSuccess)
        assertEquals("%PDF-luz", m.almacen.lee("chat-fichero-0")!!.decodeToString())
        s.responde[ATTACH] = { mal(422, "no_se_lee", "Eso no es un PDF.") }
        mirando(c) {
            val id = c.hasta { it.pendientes.single().estado == EstadoPendiente.RECHAZADO }.pendientes.single().id
            assertEquals("%PDF-luz", m.almacen.lee("chat-fichero-0")!!.decodeToString())
            s.responde[ATTACH] = { p ->
                bien("""{"turn":${charla.dice(Regex("[0-9a-f-]{36}").find(p.crudo.substringAfter("id_cliente"))!!.value, "luz")}}""")
            }
            c.reenvia(id)
            c.hasta { it.pendientes.isEmpty() && it.textos() == listOf("luz") }
            assertNull(m.almacen.lee("chat-fichero-0"))
            val f = s.de(ATTACH).last().crudo
            val campos = Regex("""name="(\w+)"""").findAll(f).map { it.groupValues[1] }.toList()
            assertEquals(listOf("id_cliente", "tipo", "texto", "fichero"), campos)
            assertTrue("%PDF-luz" in f && "luz.pdf" in f)

            s.responde[ATTACH] = { mal(422, "no_se_lee") }
            c.manda(Adjunto(TipoAdjunto.FOTO, ByteArray(9)))
            c.descarta(c.hasta { it.pendientes.singleOrNull()?.motivo != null }.pendientes.single().id)
            assertTrue(c.estado.value.pendientes.isEmpty())
            assertNull(m.almacen.lee("chat-fichero-0"))
        }
    }

    @Test fun `si no cabe se dice, y no queda nada a medias`() = prueba {
        val h = m.unido()
        val c = h.chat
        assertTrue(c.escribe("a".repeat(8001)).isFailure && c.escribe(" \n").isFailure)
        assertTrue(c.manda(Adjunto(TipoAdjunto.PDF, ByteArray(5 * 1024 * 1024 + 1))).isFailure)
        repeat(4) { assertTrue(c.manda(Adjunto(TipoAdjunto.FOTO, ByteArray(10 shl 20))).isSuccess) }
        assertTrue(c.manda(Adjunto(TipoAdjunto.FOTO, ByteArray(1))).fallo() is Fallo.Rechazado)
        repeat(16) { assertTrue(c.escribe("$it").isSuccess) }
        assertTrue(c.escribe("de mas").fallo() is Fallo.Rechazado)
        assertEquals(20, c.estado.value.pendientes.size)
        h.desvincula()
        assertTrue(m.almacen.ficheros.isEmpty())

        val otro = m.unido().chat
        m.almacen.lleno = "chat-cola"
        assertTrue(otro.manda(Adjunto(TipoAdjunto.FOTO, ByteArray(9))).fallo()!!.texto.startsWith("No se ha podido guardar"))
        assertNull(m.almacen.lee("chat-fichero-0"))
        assertTrue(otro.estado.value.pendientes.isEmpty())
    }

    @Test fun `al desvincular a medias no queda nada`() = prueba {
        Charla(s)
        val h = m.unido()
        val entra = CountDownLatch(1)
        val suelta = CountDownLatch(1)
        s.responde[ATTACH] = {
            entra.countDown()
            suelta.await(5, TimeUnit.SECONDS)
            bien("""{"turn":1}""")
        }
        h.chat.manda(Adjunto(TipoAdjunto.FOTO, ByteArray(9)))
        h.chat.escribe("detras")
        mirando(h.chat) {
            assertTrue(withContext(Dispatchers.IO) { entra.await(5, TimeUnit.SECONDS) })
            h.desvincula()
            suelta.countDown()
            assertEquals(EstadoChat(), h.chat.estado.value)
            assertTrue(h.chat.escribe("nada").fallo() == Fallo.Desvinculado)
        }
        assertEquals(EstadoChat(), h.chat.estado.value)
        assertTrue(m.almacen.ficheros.isEmpty())
        assertEquals(0, s.de(SEND).size)
    }

    @Test fun `una ubicacion vieja no se manda`() = prueba {
        Charla(s)
        val c = m.unido().chat
        c.ubicacion(1.5, 2.5)
        m.reloj.ahora = m.reloj.ahora.plusSeconds(601)
        mirando(c) { assertTrue("vieja" in c.hasta { it.pendientes.single().motivo != null }.pendientes.single().motivo!!) }
        assertEquals(0, s.de("asistente/chat.location").size)
        c.ubicacion(1.5, 2.5)
        mirando(c) { c.hasta { it.pendientes.size == 1 } }
        assertEquals("1.5", s.de("asistente/chat.location").single().texto("lat"))
    }

    @Test fun `una opcion pulsada dos veces es una`() = prueba {
        val charla = Charla(s)
        charla.pon(mensaje(7, "talia", "¿Lo apunto?").dropLast(2) + ""","opciones":[{"n":0,"texto":"Sí"}]}}""")
        val c = m.unido().chat
        mirando(c) {
            c.hasta { it.elementos.isNotEmpty() }
            assertTrue(c.elige(7, 1).isFailure)
            m.sinRed = true
            assertTrue(c.elige(7, 0).isSuccess && c.elige(7, 0).isSuccess)
            assertEquals("Sí", c.estado.value.pendientes.single().texto)
            m.sinRed = false
            c.hayRed()
            c.hasta { it.pendientes.isEmpty() }
        }
        assertEquals("7" to "0", s.de(SEND).single().let { it.texto("message") to it.texto("option") })
    }

    @Test fun `lo de antes se queda arriba aunque la pagina se mueva`() = prueba {
        val charla = Charla(s)
        charla.pagina(3, dia("lunes"), mensaje(3, "persona", "c"), dia("martes"), mensaje(4, "talia", "d"))
        val c = m.unido().chat
        mirando(c) {
            c.hasta { it.antes == 3L }
            val bueno = s.responde[GET]!!
            s.responde[GET] = { p ->
                if (p.texto("before") == null) bueno(p) else {
                    assertEquals("3", p.texto("before"))
                    bien("""{"seq":0,"items":[${dia("domingo")},${mensaje(1, "persona", "a")},${dia("lunes")},${mensaje(2, "talia", "b")}],"more":1}""")
                }
            }
            assertTrue(c.lote(3).isSuccess && c.lote(3).isSuccess)
            assertEquals(listOf("domingo", "a", "lunes", "b", "c", "martes", "d"), c.estado.value.textos())
            assertEquals(1L, c.estado.value.antes)
            charla.pagina(4, dia("martes"), mensaje(4, "talia", "d"), mensaje(5, "persona", "e"))
            val e = c.hasta { "e" in it.textos() }
            assertEquals(listOf("domingo", "a", "lunes", "b", "c", "martes", "d", "e"), e.textos())
            assertEquals(1L, e.antes)
            // Otra conversación: lo de antes ya no pega con ella.
            charla.pagina(50, dia("jueves"), mensaje(50, "persona", "z"))
            assertEquals(50L to listOf("jueves", "z"), c.hasta { "z" in it.textos() }.let { it.antes to it.textos() })
        }
        m.sinRed = true
        val otra = m.otraVez().chat
        mirando(otra) { assertEquals(listOf("jueves", "z"), otra.hasta { it.de != null }.textos()) }
    }

    @Test fun `al reintentar se vuelve a pedir la pagina sin esperar`() = prueba {
        Charla(s)
        val c = m.unido().chat
        mirando(c) {
            c.hasta { it.de != null }
            val antes = s.de(GET).count { "seq" !in it.cuerpo }
            c.reintenta(3)
            withTimeout(1_000) { while (s.de(GET).count { "seq" !in it.cuerpo } == antes) delay(10) }
        }
    }

    @Test fun `en segundo plano espera a la respuesta y la da una vez`() = prueba {
        val charla = Charla(s)
        val c = m.unido().chat
        charla.contesta("lo de antes")
        mirando(c) { c.hasta { it.de != null } }
        c.escribe("¿y hoy?")
        val r = async(Dispatchers.Default) { c.esperaRespuesta() }
        c.hasta { it.pendientes.isEmpty() }
        charla.haz("Mirando la agenda…")
        c.hasta { it.haciendo?.texto == "Mirando la agenda…" }
        assertTrue(r.isActive)
        charla.contesta("Nada.")
        assertEquals(Respuesta("Nada."), r.await())
        assertEquals(Respuesta(null), c.esperaRespuesta())
        assertEquals(Respuesta(null), m.otraVez().chat.esperaRespuesta())
    }

    @Test fun `una pregunta sin contestar se da una vez, y lo que se mira no se da`() = prueba {
        val charla = Charla(s)
        val c = m.unido().chat
        fun pregunta(id: String, caduca: String) =
            """{"pregunta":{"id":"$id","turno":1,"titulo":"Crear evento","texto":"Taller","caduca":"$caduca","estado":"pendiente"}}"""
        charla.pon(mensaje(5, "talia", "Confírmalo."), pregunta("a", "2026-11-09T07:10:00Z"), pregunta("b", "2026-11-09T06:00:00Z"))
        assertEquals(Respuesta("Toca para leer lo que te pregunta.", pregunta = true), c.esperaRespuesta())
        assertEquals(Respuesta(null), c.esperaRespuesta())
        c.escribe("otra")
        val r = async(Dispatchers.Default) { c.esperaRespuesta() }
        c.hasta { it.pendientes.isEmpty() }
        mirando(c) {
            charla.contesta("Vista.")
            c.hasta { "Vista." in it.textos() }
        }
        assertEquals(Respuesta(null), r.await())
    }

    @Test fun `sin red el segundo plano lo dice enseguida`() = prueba {
        val c = m.unido().chat
        m.sinRed = true
        c.escribe("hola")
        assertEquals(Respuesta(null, quedan = true), withTimeout(5_000) { c.esperaRespuesta() })
    }

    @Test fun `al volver la red no espera mas`() = prueba {
        Charla(s)
        val c = m.unido().chat
        m.sinRed = true
        c.escribe("hola")
        mirando(c) {
            c.hasta { it.fallo == Fallo.SinRed }
            delay(2_500) // ha fallado dos veces: la siguiente es dentro de 4 segundos
            m.sinRed = false
            c.hayRed()
            withTimeout(1_500) { c.estado.first { it.pendientes.isEmpty() && it.textos() == listOf("hola") } }
        }
    }

    @Test fun `si algo no sale por la red se dice sin esperar a la espera larga`() = prueba {
        val c = m.unido().chat
        s.responde[GET] = { p ->
            if ("seq" !in p.cuerpo) bien("""{"seq":1,"items":[]}""")
            else bien("""{"seq":1}""").newBuilder().headersDelay(9, TimeUnit.SECONDS).build()
        }
        mirando(c) {
            withTimeout(5_000) { while (s.de(GET).size < 2) delay(20) }
            m.sinRed = true
            c.escribe("hola")
            withTimeout(3_000) { c.estado.first { it.fallo == Fallo.SinRed } }
        }
        assertEquals(EstadoPendiente.EN_COLA, c.estado.value.pendientes.single().estado)
    }

    @Test fun `la espera larga aguanta mas que las demas`() = prueba {
        val c = m.unido().chat
        // OkHttp corta a los 10 segundos sin datos si nadie le dice otra cosa.
        s.responde[GET] = { p ->
            if ("seq" !in p.cuerpo) bien("""{"seq":1,"items":[]}""")
            else bien("""{"seq":2,"items":[${mensaje(1, "talia", "tarde")}]}""").newBuilder().headersDelay(11, TimeUnit.SECONDS).build()
        }
        mirando(c) { assertNull(c.hasta { it.fallo != null || "tarde" in it.textos() }.fallo) }
        assertFalse(c.estado.value.enMarcha)
        assertEquals(Instant.parse("2026-11-09T07:00:00Z"), c.estado.value.de)
    }

    @Test fun `lo que no pasa se aparta solo si el servidor contesta`() = prueba {
        val charla = Charla(s)
        val c = m.unido().chat
        s.responde[ATTACH] = { mal(503, "unavailable") }
        mirando(c) {
            c.hasta { it.de != null } // antes de la primera página no se sabe si contesta, y no cuenta
            c.manda(Adjunto(TipoAdjunto.PDF, ByteArray(9)))
            c.escribe("detras")
            // La espera crece: 2, 4, 8 y 16 segundos. Que vuelva la red la salta.
            val aprisa = launch { while (true) { delay(1_000); c.hayRed() } } // también vuelve a pedir la página: que le dé tiempo
            val e = c.hasta { it.textos() == listOf("detras") && it.pendientes.size == 1 }
            aprisa.cancelAndJoin()
            assertEquals(EstadoPendiente.RECHAZADO, e.pendientes.single().estado)
        }
        assertEquals(5, s.de(ATTACH).size)
        assertEquals(listOf("detras"), charla.dichos.toList())

        // Con todo caído no es culpa de nada de lo que espera.
        val bueno = s.responde[GET]!!
        listOf(GET, SEND).forEach { s.responde[it] = { mal(503, "unavailable") } }
        c.descarta(c.estado.value.pendientes.single().id)
        c.escribe("espera")
        repeat(8) { mirando(c) { val n = s.de(SEND).size; withTimeout(3_000) { while (s.de(SEND).size == n || c.estado.value.fallo == null) delay(10) } } }
        assertEquals(EstadoPendiente.EN_COLA, c.estado.value.pendientes.single().estado)
        s.responde[GET] = bueno
    }

    @Test fun `lo que se confirma llega aunque se cierre la pantalla`() = prueba {
        val c = m.unido().chat
        s.valen.clear() // hay que entrar otra vez: tres idas y vueltas antes de la respuesta
        s.responde["hub/device.challenge"] = { Thread.sleep(300); null }
        val llegan = CopyOnWriteArrayList<String>()
        listOf("answer", "action").forEach { op -> s.responde["asistente/chat.$op"] = { p -> if (p.token in s.valen) llegan += op; null } }
        listOf<suspend () -> Unit>({ c.contesta("a", true) }, { c.pulsa("m:t") }).forEach { pulsa ->
            val fila = launch(Dispatchers.Default) { pulsa() }
            delay(100)
            fila.cancelAndJoin()
            s.valen.clear()
        }
        assertEquals(listOf("answer", "action"), llegan.toList())
    }

    @Test fun `borrar no deja nada aqui, menos lo que se esta escribiendo`() = prueba {
        val charla = Charla(s)
        charla.pagina(3, mensaje(3, "talia", "secreto"))
        val h = m.unido()
        val c = h.chat
        c.guardaBorrador("a medias")
        mirando(c) {
            c.hasta { "secreto" in it.textos() }
            assertTrue("secreto" in m.almacen.lee("chat-pagina")!!.decodeToString())
            assertTrue(c.empieza(borra = true).isSuccess)
            val e = c.estado.value
            assertTrue(e.elementos.isEmpty() && e.antes == null && e.de != null && !e.enMarcha && !e.vaciando)
            assertEquals("false", s.de(CLEAR).single().texto("keep"))
            assertTrue(m.almacen.ficheros.values.none { "secreto" in it.decodeToString() })
            c.escribe("hola")
            c.hasta { it.pendientes.isEmpty() && it.textos() == listOf("hola") }
        }
        assertEquals("a medias", m.otraVez().chat.borrador())
        m.sinRed = true
        val otra = m.otraVez().chat
        mirando(otra) { assertEquals(listOf("hola"), otra.hasta { it.de != null }.textos()) }
    }

    @Test fun `una pagina pedida antes de borrar no devuelve lo borrado`() = prueba {
        val vieja = """{"seq":9,"items":[${mensaje(3, "talia", "secreto")}],"more":3}"""
        val seBorra = CountDownLatch(1)
        fun vacia() = s.de(CLEAR).isNotEmpty() && seBorra.count == 0L
        s.responde[CLEAR] = { bien("""{"seq":20}""") }
        // La espera larga y el lote de antes contestan cuando el móvil ya está borrando lo suyo.
        s.responde[GET] = { p ->
            if (p.texto("before") == null && "seq" !in p.cuerpo) bien(if (vacia()) """{"seq":20,"items":[]}""" else vieja)
            else if (p.texto("seq") == "20") bien("""{"seq":20}""")
            else {
                seBorra.await(10, TimeUnit.SECONDS)
                bien(vieja.replace("\"seq\":9", "\"seq\":10"))
            }
        }
        val c = m.unido().chat
        mirando(c) {
            c.hasta { it.antes == 3L }
            withTimeout(5_000) { while (s.de(GET).none { "seq" in it.cuerpo }) delay(10) }
            val lote = launch(Dispatchers.Default) { c.lote(3) }
            withTimeout(5_000) { while (s.de(GET).none { "before" in it.cuerpo }) delay(10) }
            m.almacen.alGuardar = {
                if (it == "chat-pagina" && seBorra.count > 0) {
                    seBorra.countDown()
                    Thread.sleep(400) // que lleguen, y esperen al candado
                }
            }
            val vistos = CopyOnWriteArrayList<EstadoChat>()
            val mira = launch(Dispatchers.Default) { c.estado.collect { vistos += it } }
            assertTrue(c.empieza(borra = true).isSuccess)
            lote.join()
            delay(300)
            mira.cancelAndJoin()
            assertEquals(0L, seBorra.count)
            assertTrue(vistos.dropWhile { it.elementos.isNotEmpty() }.let { l -> l.isNotEmpty() && l.all { it.elementos.isEmpty() } })
            assertTrue(m.almacen.ficheros.values.none { "secreto" in it.decodeToString() })
        }
    }

    @Test fun `empezar sin borrar lo deja todo a la vista`() = prueba {
        val charla = Charla(s)
        charla.pon(mensaje(3, "talia", "lo de antes"))
        val c = m.unido().chat
        mirando(c) {
            c.hasta { "lo de antes" in it.textos() }
            assertTrue(c.empieza(borra = false).isSuccess)
            assertEquals(listOf("lo de antes"), c.estado.value.textos())
            c.hasta { it.elementos.last().raya == "Conversación nueva" }
        }
        assertEquals("true", s.de(CLEAR).single().texto("keep"))
    }

    @Test fun `con algo a medias o sin red no se borra, y se dice`() = prueba {
        val charla = Charla(s)
        charla.pon(mensaje(3, "talia", "secreto"))
        val c = m.unido().chat
        suspend fun no(que: String) {
            assertTrue(c.empieza(borra = true).fallo()!!.texto.startsWith(que))
            assertTrue("secreto" in c.estado.value.textos() && !c.estado.value.vaciando)
            assertTrue("secreto" in m.almacen.lee("chat-pagina")!!.decodeToString())
        }
        mirando(c) {
            c.hasta { "secreto" in it.textos() }
            m.sinRed = true
            no("No hay conexión")
            c.escribe("sin salir")
            m.sinRed = false
        }
        no("Hay algo sin mandar")
        assertEquals(0, s.de(CLEAR).size) // ni ha salido, ni se ha quedado para luego
        mirando(c) {
            c.hasta { it.pendientes.isEmpty() && it.elementos.any { e -> e.espera != null } }
            no("Espera a que conteste")
            charla.contesta("Ya.")
            c.hasta { !it.enMarcha }
            s.responde[CLEAR] = { mal(404, "not_found", "Eso no existe.") }
            no("Tu servidor aún no sabe borrar la conversación.")
            // Lo que no ha querido el servidor tampoco se pierde: es de la persona.
            s.responde[SEND] = { mal(413, "demasiado_largo") }
            c.escribe("rechazado")
            c.hasta { it.pendientes.singleOrNull()?.motivo != null }
            no("Hay algo sin mandar")
        }
        assertEquals("rechazado", c.estado.value.pendientes.single().texto)
    }

    @Test fun `lo que se escribe mientras se borra es de la conversacion nueva`() = prueba {
        val charla = Charla(s)
        charla.pon(mensaje(3, "talia", "secreto"))
        val c = m.unido().chat
        val entra = CountDownLatch(1)
        val suelta = CountDownLatch(1)
        s.responde[CLEAR] = { p ->
            entra.countDown()
            suelta.await(5, TimeUnit.SECONDS)
            charla.borra(p)
        }
        mirando(c) {
            c.hasta { "secreto" in it.textos() }
            val borra = async(Dispatchers.Default) { c.empieza(borra = true) }
            assertTrue(withContext(Dispatchers.IO) { entra.await(5, TimeUnit.SECONDS) })
            assertTrue(c.estado.value.vaciando && c.empieza(borra = true).isFailure)
            c.escribe("hola")
            delay(300)
            assertEquals(0, s.de(SEND).size)
            suelta.countDown()
            assertTrue(borra.await().isSuccess)
            assertEquals(listOf("hola"), c.hasta { it.pendientes.isEmpty() }.textos())
        }
        assertEquals(1, s.de(CLEAR).size)
        assertEquals(listOf("hola"), charla.dichos.toList())
    }

    @Test fun `lo que se deja a medio escribir sigue ahi al volver, y en un solo sitio`() = prueba {
        val h = m.unido()
        assertNull(h.chat.borrador())
        val antes = m.almacen.ficheros.keys.toSet()
        h.chat.guardaBorrador("Mañana ")
        h.chat.guardaBorrador("Mañana a las 5\n¿")
        assertEquals("Mañana a las 5\n¿", m.otraVez().chat.borrador())
        assertEquals(1, (m.almacen.ficheros.keys - antes).size)
        // No es un mensaje: ni está por mandar ni ha salido.
        assertTrue(!h.chat.estado.value.enMarcha && s.pedidos.isEmpty())
        h.chat.guardaBorrador(" \n")
        assertNull(m.otraVez().chat.borrador())
        assertTrue(m.almacen.ficheros.values.none { "Mañana" in it.decodeToString() })
    }

    @Test fun `lo que lleva una semana a medias se borra, y al desvincular tambien`() = prueba {
        val h = m.unido()
        h.chat.guardaBorrador("a medias")
        m.reloj.ahora += java.time.Duration.ofDays(6)
        assertFalse(h.chat.caducaBorrador())
        assertEquals("a medias", h.chat.borrador())
        m.reloj.ahora += java.time.Duration.ofDays(1)
        assertNull(h.chat.borrador())
        assertTrue(h.chat.caducaBorrador())
        assertFalse(h.chat.caducaBorrador())
        assertTrue(m.almacen.ficheros.values.none { "a medias" in it.decodeToString() })
        h.chat.guardaBorrador("otra cosa")
        h.desvincula()
        h.chat.guardaBorrador("tarde") // la última letra, con la cuenta ya fuera
        assertTrue(m.almacen.ficheros.keys.toString(), m.almacen.ficheros.isEmpty())
    }

    @Test fun `al unirse no queda nada de otra cuenta`() = prueba {
        val charla = Charla(s)
        charla.pon(mensaje(7, "talia", "secreto"))
        val antes = m.unido()
        mirando(antes.chat) { antes.chat.hasta { "secreto" in it.textos() } }
        m.sinRed = true
        antes.chat.escribe("de la otra cuenta")
        antes.marca("2026-11-09", "https://ejemplo.example/a", true)
        m.sinRed = false
        m.almacen.ficheros.remove("vinculo") // se cerró la app a mitad de borrar

        charla.pagina(null)
        val h = m.unido()
        assertEquals(setOf("vinculo"), m.almacen.ficheros.filterValues { it.isNotEmpty() }.keys)
        assertTrue(h.vaciaCola())
        mirando(h.chat) { assertEquals(emptyList<String>(), h.chat.hasta { it.de != null }.textos()) }
        assertEquals(0, s.de(SEND).size + s.de("noticias/item.mark").size)
    }

    @Test fun `una pregunta caduca con la hora del servidor, y fuera del chat no se dice`() = prueba {
        val c = m.unido().chat
        // El móvil va once minutos adelantado, y se pregunta algo que dura diez.
        val suya = java.util.Date(System.currentTimeMillis() - 11 * 60_000)
        s.responde[GET] = {
            val p = """{"pregunta":{"id":"a","turno":1,"titulo":"Apuntar gasto","texto":"Farmacia, 23,40 €","caduca":"2026-11-09T06:59:00Z","estado":"pendiente"}}"""
            bien("""{"seq":1,"items":[$p]}""").newBuilder().setHeader("Date", okhttp3.Headers.Builder().set("Date", suya).build()["Date"]!!).build()
        }
        assertEquals(Respuesta("Toca para leer lo que te pregunta.", pregunta = true), c.esperaRespuesta())
        val p = c.estado.value.elementos.single().pregunta!!
        assertTrue(p.sinContestar(m.reloj.instant()))
        // Con margen: la cabecera va en segundos, y la respuesta puede tardar.
        assertFalse(p.sinContestar(m.reloj.instant().plusSeconds(660)))
    }

    @Test fun `si la cola no se deja leer un momento no se tiran sus ficheros`() = prueba {
        m.unido().chat.manda(Adjunto(TipoAdjunto.FOTO, ByteArray(9)))
        m.sinRed = true
        m.almacen.ilegible = "chat-cola"
        val c = m.otraVez().chat
        mirando(c) { c.hasta { it.fallo == Fallo.SinRed } }
        assertNull(m.almacen.ilegible)
        assertEquals(9, m.almacen.lee("chat-fichero-0")!!.size)
    }

    @Test fun `sin sitio en el disco lo mandado se repite, no se pierde`() = prueba {
        val charla = Charla(s)
        val c = m.unido().chat
        fun llega(p: Pedido) = bien("""{"turn":${charla.dice(Regex("[0-9a-f-]{36}").find(p.crudo.substringAfter("id_cliente"))!!.value, "foto")}}""")
        c.manda(Adjunto(TipoAdjunto.FOTO, ByteArray(9)))
        s.responde[ATTACH] = { p -> llega(p).also { m.almacen.lleno = "chat-cola" } }
        mirando(c) { c.hasta { it.textos() == listOf("foto") && it.pendientes.isEmpty() } }

        m.almacen.lleno = null
        val bueno = s.responde[GET]!!
        s.responde[GET] = { mal(503, "unavailable") } // la página no dice aún que ya está
        s.responde[ATTACH] = ::llega
        val otra = m.otraVez().chat
        mirando(otra) {
            withTimeout(5_000) { while (s.de(ATTACH).size < 2) delay(10) }
            assertTrue(otra.estado.value.pendientes.none { it.motivo != null })
            s.responde[GET] = bueno
            otra.hasta { it.pendientes.isEmpty() }
        }
        assertEquals(listOf("foto"), charla.dichos.toList())
    }

    @Test fun `en segundo plano no insiste si no hay a quien`() = prueba {
        val c = m.unido().chat
        c.escribe("hola")
        s.responde[SEND] = { mal(503, "unavailable") }
        s.responde[GET] = { mal(503, "unavailable") }
        assertEquals(Respuesta(null, quedan = true), withTimeout(12_000) { c.esperaRespuesta() })
        // Sin chat en el servidor, o de otra cuenta: volver a llamar no arregla nada, y no se pierde lo escrito.
        listOf(mal(404, "not_found"), mal(403, "sin_permiso")).forEach { no ->
            listOf(GET, SEND).forEach { op -> s.responde[op] = { if (op == SEND) mal(503, "unavailable") else no } }
            assertEquals(Respuesta(null), withTimeout(2_000) { c.esperaRespuesta() })
            assertEquals("hola", c.estado.value.pendientes.single().texto)
        }
        val charla = Charla(s)
        s.responde[SEND] = { p -> charla.dice(p.texto("id")!!, p.texto("text")!!).let { charla.contesta("Hola."); bien("""{"turn":$it}""") } }
        assertEquals(Respuesta("Hola."), c.esperaRespuesta())
    }
}
