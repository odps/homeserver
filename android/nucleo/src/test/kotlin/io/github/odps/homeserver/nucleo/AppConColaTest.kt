package io.github.odps.homeserver.nucleo

import java.time.Duration
import java.util.concurrent.CountDownLatch
import kotlin.random.Random
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.cancelAndJoin
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.launch
import kotlinx.coroutines.runBlocking
import kotlinx.coroutines.withContext
import kotlinx.coroutines.withTimeout
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.JsonNull
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.decodeFromJsonElement
import kotlinx.serialization.json.put
import mockwebserver3.MockResponse
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

@Serializable
private data class Apunte(val id: String, val text: String, val done: Boolean = false, val rev: Long = 0, val note: String? = null)

@Serializable
private data class Apuntes(val items: List<Apunte> = emptyList())

/** Una app como las de verdad, en lo mínimo: el ejemplo de android/README.md. */
private class Cuaderno(casa: Homeserver) : AppConCola(casa, "prueba", sonda = "list") {
    val lista = lectura("lista", Apuntes.serializer(), ::con, vacio = Apuntes()) { pide("list", Apuntes.serializer()) }
    val fichas = familia("ficha", Apunte.serializer(), tope = 3, { a, e -> con(Apuntes(listOf(a)), e).items.firstOrNull { it.id == a.id } ?: a }) { id ->
        pide("get", Apunte.serializer(), deUna = true) { put("id", id) }
    }
    var alNo: ((Escritura, Rechazada) -> TrasElNo)? = null

    suspend fun anade(texto: String, nota: String? = null) = crea("create") {
        put("text", texto)
        put("note", nota)
    }

    suspend fun corrige(a: Apunte, texto: String, nota: String? = null) = escribe("update", a.id, Papel.CAMBIA) {
        put("id", a.id)
        put("if_rev", a.rev.takeIf { it > 0 })
        put("text", texto)
        put("note", nota)
    }

    suspend fun marca(id: String, hecha: Boolean, espera: Duration = Duration.ZERO) = escribe("mark", id, junta = "", espera = espera) {
        put("id", id)
        put("done", hecha)
    }

    suspend fun quita(id: String) = escribe("delete", id, Papel.QUITA) { put("id", id) }

    suspend fun adjunta(id: String, s: Subida) = escribe("file.add", id, sube = s) { put("doc_id", id) }

    override fun alRechazar(e: Escritura, r: Rechazada) = alNo?.invoke(e, r) ?: super.alRechazar(e, r)

    private fun con(v: Apuntes, e: Escritura): Apuntes {
        val a = (e.respuesta?.get("item") as? JsonObject)?.let { json.decodeFromJsonElement(Apunte.serializer(), it) }
        if (a != null) return v.copy(items = if (v.items.any { it.id == a.id }) v.items.map { if (it.id == a.id && it.rev <= a.rev) a else it } else v.items + a)
        fun cambia(como: (Apunte) -> Apunte) = v.copy(items = v.items.map { if (it.id == e.cosa) como(it) else it })
        return when (e.op.substringAfter('/')) {
            "create" -> v.copy(items = v.items + Apunte(e.cosa!!, e.texto("text")!!, e.si("done"), note = e.texto("note")))
            "update" -> cambia { it.copy(text = e.texto("text")!!, note = e.texto("note")) }
            "mark" -> cambia { it.copy(done = e.si("done")) }
            "delete" -> v.copy(items = v.items.filter { it.id != e.cosa })
            else -> v
        }
    }
}

private enum class Falla { NO_LLEGA, SE_PIERDE, QUINIENTOS }

/** Con idempotencia, revisiones y conflictos, como el motor de Go. */
private class Notario(private val s: Servidor) {
    val hay = mutableListOf<Apunte>()
    private val claves = HashMap<String, Pair<String, String>>()
    private var rev = 0L

    /** Claves repetidas con otro cuerpo: no puede haber ninguna. */
    @Volatile var choques = 0
    @Volatile var falla: (Pedido) -> Falla? = { null }

    init {
        listOf("list", "get", "create", "update", "mark", "delete", "file.add").forEach { op ->
            s.responde["prueba/$op"] = { p -> if (p.token !in s.valen) null else contesta(p) }
        }
    }

    val textos get() = synchronized(this) { hay.map { it.text } }
    fun pon(texto: String) = synchronized(this) { Apunte("id-${++rev}", texto, rev = rev).also { hay += it } }
    fun olvidaClaves() = synchronized(this) { claves.clear() }

    private fun a(x: Apunte) = """{"item":${json.encodeToString(Apunte.serializer(), x)}}"""

    private fun contesta(p: Pedido): MockResponse = synchronized(this) {
        val tunel = MockResponse.Builder().code(502).addHeader("Content-Type", "text/html").body("<h1>502</h1>").build()
        when (p.op) {
            "prueba/list" -> return bienSiHaCambiado(p, json.encodeToString(Apuntes.serializer(), Apuntes(hay)))
            "prueba/get" -> return hay.find { it.id == p.texto("id") }?.let { bienSiHaCambiado(p, json.encodeToString(Apunte.serializer(), it)) } ?: mal(404, "not_found")
        }
        check("nuevo-" !in p.cuerpo.toString()) { "un id provisional ha llegado al servidor" }
        check(p.cuerpo.values.none { it is JsonNull })
        val que = falla(p)
        if (que == Falla.NO_LLEGA) return tunel
        if (que == Falla.QUINIENTOS) return mal(500, "internal")
        val cuerpo = p.op + p.cuerpo + p.crudo.length
        val r = claves[p.clave!!]?.let { (antes, r) -> if (antes == cuerpo) bien(r) else mal(422, "idempotency_key_reused").also { choques++ } }
            ?: haz(p).let { (r, bien) -> if (bien == null) r!! else bien(bien).also { claves[p.clave] = cuerpo to bien } }
        if (que == Falla.SE_PIERDE) tunel else r
    }

    private fun haz(p: Pedido): Pair<MockResponse?, String?> {
        val i = hay.indexOfFirst { it.id == p.texto("id") }
        val x = hay.getOrNull(i)
        val visto = p.texto("if_rev")?.toLong()
        if (p.op == "prueba/create") {
            if (p.texto("text")!!.startsWith("mala")) return mal(400, "invalid_input", "Eso no vale.") to null
            val nuevo = pon(p.texto("text")!!).copy(done = p.texto("done") == "true", note = p.texto("note"))
            hay[hay.lastIndex] = nuevo
            return null to a(nuevo)
        }
        if (p.op == "prueba/file.add") return null to "{}"
        if (p.op == "prueba/delete" || p.op == "prueba/mark") {
            if (x == null) return if (p.op == "prueba/mark") null to "{}" else mal(404, "not_found") to null
        }
        if (x == null) return mal(404, "not_found", "No existe.") to null
        if (visto != null && visto != x.rev) {
            return MockResponse.Builder().code(409).addHeader("Content-Type", "application/json")
                .body("""{"error":{"code":"conflict","message":"Ha cambiado.","details":{"current":${json.encodeToString(Apunte.serializer(), x)}}}}""").build() to null
        }
        when (p.op) {
            "prueba/update" -> hay[i] = x.copy(text = p.texto("text")!!, note = p.texto("note"), rev = ++rev)
            "prueba/mark" -> hay[i] = x.copy(done = p.texto("done") == "true", rev = ++rev)
            else -> {
                hay.removeAt(i)
                return null to "{}"
            }
        }
        return null to a(hay[i])
    }
}

class AppConColaTest {
    private val s = Servidor()
    private val m = Movil(s)
    private val n = Notario(s)

    @After fun cierra() = s.close()

    private val Cuaderno.ve get() = lista.estado.value.valor!!.items
    private fun Cuaderno.uno(texto: String) = ve.single { it.text == texto }
    private fun escritas(s: Servidor = this.s) = s.pedidos.filter { it.op.startsWith("prueba/") && it.op !in setOf("prueba/list", "prueba/get") }
    private fun ops() = escritas().map { it.op.substringAfter('/') }

    private fun Homeserver.cuaderno() = Cuaderno(this).also { apps[it.nombre] = it }
    private suspend fun otra(m: Movil = this.m): Cuaderno = m.otraVez().cuaderno().also { it.lista.loGuardado() }

    private suspend fun conLista(vararg textos: String): Cuaderno {
        val c = m.unido().cuaderno()
        textos.forEach { n.pon(it) }
        assertTrue(c.lista.refresca())
        s.pedidos.clear()
        return c
    }

    /** Lo que se hace mientras [op] está volando. [antes]: el servidor lo hace antes de esperar. */
    private suspend fun mientras(op: String, sale: suspend () -> Unit, hace: suspend () -> Unit) = withContext(Dispatchers.IO) {
        val pedido = CountDownLatch(1)
        val sigue = CountDownLatch(1)
        val antes = s.responde.getValue(op)
        s.responde[op] = { p -> antes(p).also { pedido.countDown(); sigue.await() } }
        val j = launch { sale() }
        pedido.await()
        s.responde[op] = antes
        try {
            hace()
        } finally {
            sigue.countDown()
        }
        j.join()
    }

    /** Lo deja en la cola sin esperar a que salga lo que está volando. */
    private suspend fun Cuaderno.aLaVez(que: suspend (Cuaderno) -> Unit, ya: (Cuaderno) -> Boolean) = withContext(Dispatchers.IO) {
        val j = launch { que(this@aLaVez) }
        withTimeout(20_000) { lista.estado.first { ya(this@aLaVez) } }
        j.cancelAndJoin()
    }

    @Test fun `sin red se ve, aguanta cerrar la app y sale con el id del servidor`() = runBlocking {
        val c = conLista("a", "b")
        m.sinRed = true
        c.anade("c", "nota")
        val id = c.uno("c").id
        c.corrige(c.uno("a"), "a2")
        c.quita(c.uno("b").id)
        c.marca(id, true)
        assertEquals(listOf("a2", "c"), c.ve.map { it.text })
        val d = otra()
        assertEquals(c.ve, d.ve)
        assertEquals(setOf(id, "id-1", "id-2"), d.porMandar.value)
        assertFalse(d.lista.refresca())
        assertEquals(Fallo.SinRed, d.lista.estado.value.fallo)
        m.sinRed = false
        assertTrue(d.casa.vaciaCola())
        assertEquals(listOf("create", "mark", "update", "delete"), ops()) // lo del alta, justo detrás de ella
        assertEquals(listOf("a2" to false, "c" to true), n.hay.map { it.text to it.done })
        assertEquals(n.hay, d.ve)
        assertEquals(emptySet<String>(), d.porMandar.value)
        assertEquals(n.hay[1].id, d.marca(id, true)?.let { (it["item"] as JsonObject).texto("id") })
        // Quien aún vea el de antes lo puede usar, también tras cerrar la app.
        val e = otra()
        assertEquals(n.hay[1].id, e.idDeAhora(id))
        e.marca(id, false)
        assertFalse(n.hay[1].done)
    }

    @Test fun `lo que no ha salido se pliega sobre su alta`() = runBlocking {
        val c = conLista()
        m.sinRed = true
        c.anade("a", "nota")
        c.corrige(c.uno("a"), "a2") // sin nota
        c.anade("b")
        c.marca(c.uno("b").id, true)
        c.quita(c.uno("b").id)
        assertEquals(listOf(Apunte(c.ve[0].id, "a2")), c.ve)
        m.sinRed = false
        assertTrue(c.casa.vaciaCola())
        assertEquals(listOf("create"), ops())
        assertNull(n.hay.single().note)
    }

    @Test fun `lo de algo que ya esta en el servidor no espera a un alta que falla`() = runBlocking {
        val c = conLista("a")
        n.falla = { p -> Falla.QUINIENTOS.takeIf { p.op == "prueba/create" } }
        c.anade("b")
        c.marca(c.uno("b").id, true)
        c.marca("id-1", true)
        assertTrue(n.hay.single().done)
        assertEquals(2, c.casa.pendientes.value)
        n.falla = { null }
        assertTrue(c.casa.vaciaCola())
        assertEquals(listOf("a" to true, "b" to true), n.hay.map { it.text to it.done })
    }

    @Test fun `lo que se hace con un alta que vuela va detras de ella`() = runBlocking {
        val c = conLista("a")
        mientras("prueba/create", { c.anade("b") }) {
            c.aLaVez({ it.marca("id-1", true) }) { it.uno("a").done }
            c.aLaVez({ it.corrige(it.uno("b"), "b2") }) { it.ve.any { x -> x.text == "b2" } }
            c.aLaVez({ it.corrige(it.uno("b2"), "b3") }) { it.ve.any { x -> x.text == "b3" } }
        }
        assertTrue(c.casa.vaciaCola())
        assertEquals(listOf("create", "update", "update", "mark"), ops())
        // Cada cambio lleva la revisión que dejó el anterior: no choca consigo mismo.
        assertEquals(listOf("a" to true, "b3" to false), n.hay.map { it.text to it.done })
        assertEquals(n.hay, c.ve)
        assertEquals(0, n.choques)
        assertTrue(c.rechazadas.value.isEmpty())
    }

    @Test fun `si el alta no llega a salir, lo que se hizo mientras va dentro`() = runBlocking {
        val c = conLista()
        // Se queda pidiendo el token: la petición no ha empezado.
        for (que in listOf("quita", "corrige")) {
            m.reloj.ahora = m.reloj.ahora.plusSeconds(3600)
            val aqui = CountDownLatch(1)
            val sigue = CountDownLatch(1)
            s.responde["hub/device.challenge"] = { aqui.countDown(); sigue.await(); mal(503, "unavailable") }
            withContext(Dispatchers.IO) {
                val j = launch { c.anade(que) }
                aqui.await()
                val x = c.uno(que)
                if (que == "quita") c.aLaVez({ it.quita(x.id) }) { it.ve.isEmpty() }
                else {
                    c.aLaVez({ it.marca(x.id, true) }) { it.ve.single().done }
                    c.aLaVez({ it.corrige(x, "corregido") }) { it.ve.single().text == "corregido" }
                }
                sigue.countDown()
                j.join()
            }
            assertEquals(if (que == "quita") 0 else 2, c.casa.pendientes.value)
            assertEquals(c.ve, otra().ve)
        }
        s.responde.remove("hub/device.challenge")
        assertTrue(c.casa.vaciaCola())
        assertEquals(listOf("create", "mark"), ops())
        assertEquals(listOf("corregido" to true), n.hay.map { it.text to it.done })
    }

    @Test fun `con la respuesta perdida, ni se repite ni se ve dos veces`() = runBlocking {
        val c = conLista("a")
        n.falla = { Falla.SE_PIERDE }
        c.anade("b")
        assertEquals(listOf("a", "b"), n.textos)
        assertFalse(c.lista.refresca()) // la lista ya la trae, con otro id
        assertEquals(listOf("a", "b"), c.ve.map { it.text })
        assertEquals(Fallo.ServidorCaido, c.lista.estado.value.fallo)
        val d = otra()
        val b = d.uno("b")
        d.corrige(b, "b2")
        d.marca(b.id, true)
        n.falla = { null }
        assertTrue(d.lista.refresca())
        assertEquals(listOf("a" to false, "b2" to true), d.ve.map { it.text to it.done })
        assertEquals(n.hay, d.ve)
        assertEquals(1, escritas().filter { it.op == "prueba/create" }.distinctBy { it.clave to it.cuerpo }.size)
        assertEquals(0, n.choques)
    }

    @Test fun `una lista pedida antes no deshace lo que salio despues`() = runBlocking {
        val c = conLista("a", "b")
        mientras("prueba/list", { assertTrue(c.lista.refresca()) }) {
            c.aLaVez({ it.quita("id-1") }) { it.ve.size == 1 }
            c.aLaVez({ it.anade("c") }) { it.ve.size == 2 }
            c.aLaVez({ it.marca("id-2", true) }) { it.uno("b").done }
            withTimeout(20_000) { launch { c.casa.vaciaCola() }.let { j -> c.casa.pendientes.first { it == 0 }; j.cancelAndJoin() } }
        }
        assertEquals(n.hay, c.ve)
    }

    @Test fun `cinco quinientos lo dejan a la vista con la misma clave`() = runBlocking {
        val c = conLista("a")
        n.falla = { Falla.QUINIENTOS }
        c.anade("b")
        c.marca("id-1", true)
        repeat(5) { c.casa.vaciaCola() }
        assertEquals(0, c.casa.pendientes.value)
        assertEquals(setOf("create", "mark"), c.rechazadas.value.map { it.op }.toSet())
        assertTrue(c.rechazadas.value.all { it.enDuda && it.motivo == Fallo.ServidorCaido.texto })
        assertEquals(listOf("a" to false), c.ve.map { it.text to it.done })
        n.falla = { null }
        val d = otra()
        d.rechazadas.value.forEach { d.reintenta(it.clave) }
        assertEquals(listOf("a" to true, "b" to false), n.hay.map { it.text to it.done })
        assertEquals(2, escritas().distinctBy { it.clave }.size)
        assertEquals(n.hay, d.ve)
    }

    @Test fun `corregir uno que fallo cinco veces va detras, y quitarlo tambien`() = runBlocking {
        val c = conLista()
        for (quita in listOf(false, true)) {
            n.falla = { Falla.SE_PIERDE }
            c.anade("x")
            n.falla = { Falla.QUINIENTOS }
            repeat(5) { c.casa.vaciaCola() }
            val r = c.rechazadas.value.single()
            n.falla = { null }
            if (quita) c.quita(r.cosa) else c.corrige(Apunte(r.cosa, "x"), "y")
            assertTrue(c.rechazadas.value.isEmpty())
            assertEquals(listOf("y"), n.textos)
        }
        assertEquals(0, n.choques)
        assertTrue(c.lista.refresca())
        assertEquals(n.hay, c.ve)
    }

    @Test fun `un alta en duda de hace mucho no se repite sola`() = runBlocking {
        val c = conLista()
        n.falla = { Falla.SE_PIERDE }
        c.anade("a")
        n.falla = { null }
        m.sinRed = true
        c.marca(c.uno("a").id, true)
        m.sinRed = false
        m.reloj.ahora = m.reloj.ahora.plus(Duration.ofDays(31))
        n.olvidaClaves()
        val d = otra()
        d.casa.vaciaCola()
        assertEquals(listOf("a"), n.textos)
        val r = d.rechazadas.value.single()
        assertTrue(r.enDuda && r.codigo == "en_duda")
        // Leer ya se puede, y si llegó se ve una vez: lo otro es una pregunta.
        assertTrue(d.lista.refresca())
        assertEquals(listOf("a"), d.ve.map { it.text })
        d.descarta(r.clave)
        assertEquals(0, d.casa.pendientes.value)
        assertEquals(n.hay, d.ve)

        // O no llegó, y la persona lo manda.
        n.falla = { Falla.NO_LLEGA }
        d.anade("b")
        n.falla = { null }
        m.reloj.ahora = m.reloj.ahora.plus(Duration.ofDays(26))
        d.casa.vaciaCola()
        d.reintenta(d.rechazadas.value.single().clave)
        assertEquals(listOf("a", "b"), n.textos)
        assertEquals(n.hay, d.ve)
    }

    @Test fun `un rechazo se queda a la vista, con lo que iba detras, y se corrige`() = runBlocking {
        val c = conLista("a")
        m.sinRed = true
        c.anade("mala", "nota")
        c.marca(c.uno("mala").id, true)
        c.marca("id-1", true)
        m.sinRed = false
        c.casa.vaciaCola()
        assertTrue(n.hay.single().done)
        val d = otra()
        val r = d.rechazadas.value.single()
        assertEquals("Eso no vale." to "create", r.motivo to r.op)
        assertFalse(r.enDuda)
        assertEquals(listOf("a"), d.ve.map { it.text })
        d.reintenta(r.clave) { put("text", "buena") }
        assertEquals(listOf("a" to true, "buena" to true), n.hay.map { it.text to it.done })
        assertEquals("nota", n.hay[1].note)
        assertEquals(n.hay, d.ve)
        assertNotEquals(escritas().first { it.op == "prueba/create" }.clave, escritas().last { it.op == "prueba/create" }.clave)
        // Con el cambio de siempre también vale, y descartar se lleva lo de detrás.
        d.anade("mala")
        d.corrige(Apunte(d.rechazadas.value.single().cosa, ""), "otra")
        assertEquals(listOf("a", "buena", "otra"), n.textos)
        d.anade("mala")
        d.marca(d.rechazadas.value.single().cosa, true)
        d.descarta(d.rechazadas.value.single().clave)
        assertTrue(d.casa.vaciaCola())
        assertEquals(n.hay, d.ve)
    }

    @Test fun `un conflicto trae lo de ahora, y la app decide`() = runBlocking {
        val c = conLista("a")
        val a = c.uno("a")
        n.hay[0] = a.copy(text = "de otro", rev = 50)
        c.corrige(a, "mio")
        val r = c.rechazadas.value.single()
        assertEquals("conflict" to "de otro", r.codigo to r.actual!!.texto("text"))
        assertTrue(c.lista.refresca())
        assertEquals(listOf("de otro"), c.ve.map { it.text })
        c.alNo = { e, x -> TrasElNo.Repite(JsonObject(e.cuerpo + ("if_rev" to x.actual!!.getValue("rev")))) }
        c.corrige(a, "mio")
        assertEquals(listOf("mio"), n.textos)
        assertTrue(c.rechazadas.value.isEmpty()) // lo que se dice otra vez quita lo rechazado
        c.alNo = null
        c.quita("id-99")
        assertTrue(c.rechazadas.value.isEmpty()) // ya no estaba
        c.corrige(Apunte("id-99", ""), "x")
        assertEquals("No existe.", c.rechazadas.value.single().motivo)
    }

    @Test fun `un servidor anterior espera, y no para a las demas`() = runBlocking {
        val c = conLista("a")
        val sabe = HashMap(s.responde)
        sabe.keys.forEach { s.responde[it] = { mal(404, "not_found") } }
        assertFalse(c.lista.refresca())
        assertEquals(Fallo.ServidorAnterior, c.lista.estado.value.fallo)
        c.marca("id-1", true)
        c.anade("b")
        assertEquals(Guardado.GUARDADO, c.casa.guarda("https://prueba.example/a", "A").getOrThrow())
        assertEquals(2, c.casa.pendientes.value)
        s.responde.putAll(sabe)
        assertTrue(c.casa.vaciaCola())
        assertEquals(listOf("a" to true, "b" to false), n.hay.map { it.text to it.done })
    }

    @Test fun `lo que no ha cambiado no se baja otra vez`() = runBlocking {
        val c = conLista("pan")
        val antes = c.lista.estado.value.de!!
        m.reloj.ahora = m.reloj.ahora.plusSeconds(600)
        assertTrue(c.lista.refresca())
        assertNotEquals(null, s.de("prueba/list").last().siNoEs)
        assertEquals(antes.plusSeconds(600), c.lista.estado.value.de)
        assertNull(c.lista.estado.value.fallo)
        assertEquals(listOf("pan"), c.ve.map { it.text })
        n.pon("sal")
        assertTrue(c.lista.refresca())
        assertEquals(listOf("pan", "sal"), c.ve.map { it.text })
        // Lo que se ha hecho aquí ya no es lo que dijo el servidor: se pide entera.
        c.marca(c.uno("pan").id, true)
        s.pedidos.clear()
        assertTrue(c.lista.refresca())
        assertTrue(c.uno("pan").done)
        // Y al abrir la app, también.
        val otra = otra()
        assertTrue(otra.lista.refresca())
        assertNull(s.de("prueba/list").last().siNoEs)
    }

    @Test fun `lo que espera se puede deshacer, y si la app se cierra sale`() = runBlocking {
        val c = conLista("a")
        withContext(Dispatchers.IO) {
            val j = launch { c.marca("id-1", true, Duration.ofSeconds(50)) }
            withTimeout(20_000) { c.lista.estado.first { c.uno("a").done } }
            assertFalse(c.casa.vaciaCola())
            assertEquals(0, c.cambios.value) // aún no espera a nadie
            assertTrue(c.deshaz("mark", "id-1"))
            assertFalse(c.uno("a").done)
            assertFalse(c.deshaz("mark", "id-1"))
            j.cancelAndJoin()
            val k = launch { c.marca("id-1", true, Duration.ofSeconds(50)) }
            withTimeout(20_000) { c.lista.estado.first { c.uno("a").done } }
            k.cancelAndJoin()
        }
        assertTrue(escritas().isEmpty())
        m.reloj.ahora = m.reloj.ahora.plusSeconds(50)
        val d = otra()
        assertEquals(1, d.cambios.value)
        assertTrue(d.casa.vaciaCola())
        assertEquals(0, d.cambios.value)
        assertTrue(n.hay.single().done)
        d.marca("id-1", false, Duration.ofMillis(1)) // el reloj de prueba no anda: sale al acabar la espera
        assertFalse(n.hay.single().done)
    }

    @Test fun `dos seguidas con la misma junta son una`() = runBlocking {
        val c = conLista("a")
        m.sinRed = true
        repeat(3) { c.marca("id-1", it % 2 == 0) }
        c.corrige(c.uno("a"), "a2")
        c.marca("id-1", false)
        m.sinRed = false
        assertTrue(c.casa.vaciaCola())
        assertEquals(listOf("mark", "update", "mark"), ops())
        assertEquals(n.hay, c.ve)
    }

    @Test fun `la tarea de fondo aplica lo guardado de cada ficha`() = runBlocking {
        val c = conLista("a", "b")
        assertTrue(c.fichas["id-1"].refresca())
        m.sinRed = true
        c.marca("id-1", true)
        c.quita("id-2")
        // Otro proceso que no abre nada.
        m.sinRed = false
        assertTrue(m.otraVez().cuaderno().casa.vaciaCola())
        m.sinRed = true
        val d = otra()
        assertEquals(listOf("a" to true), d.ve.map { it.text to it.done })
        assertTrue(d.fichas["id-1"].loGuardado()!!.done)
    }

    @Test fun `una familia guarda las ultimas, y tira la que ya no esta`() = runBlocking {
        val c = conLista("a", "b", "c", "d")
        for (i in listOf(1, 2, 3, 1, 4)) assertTrue(c.fichas["id-$i"].refresca())
        val d = otra()
        assertEquals(setOf("id-1", "id-3", "id-4"), d.fichas.guardadas())
        assertEquals("a", d.fichas["id-1"].loGuardado()!!.text)
        assertNull(d.fichas["id-2"].loGuardado())
        n.hay.removeAt(0)
        assertFalse(d.fichas["id-1"].refresca())
        assertEquals(Fallo.NoEsta, d.fichas["id-1"].estado.value.fallo)
        assertNull(d.fichas["id-1"].estado.value.valor)
        d.fichas.quita(listOf("id-3"))
        assertEquals(setOf("id-1", "id-4"), otra().fichas.guardadas())
        assertNull(otra().fichas["id-1"].loGuardado())
        assertFalse(d.fichas["nuevo-1"].refresca()) // ni la pide
        assertEquals(0, s.pedidos.count { it.texto("id") == "nuevo-1" })
    }

    @Test fun `un fichero sube detras de lo que se crea, y luego se borra`() = runBlocking {
        val c = conLista("a")
        m.sinRed = true
        c.anade("b")
        c.adjunta(c.uno("b").id, Subida("dni.jpg", "image/jpeg", "foto".toByteArray()))
        c.anade("c")
        c.adjunta(c.uno("c").id, Subida("otra.jpg", "image/jpeg", "otra".toByteArray()))
        c.quita(c.uno("c").id)
        fun ficheros() = m.almacen.ficheros.filter { "-sube-" in it.key && it.value.isNotEmpty() }.keys
        assertEquals(setOf("prueba-sube-0"), ficheros())
        m.sinRed = false
        assertTrue(otra().casa.vaciaCola())
        val p = s.de("prueba/file.add").single()
        assertTrue(p.crudo, n.hay[1].id in p.crudo && "foto" in p.crudo && "dni.jpg" in p.crudo)
        assertTrue(ficheros().isEmpty())
    }

    @Test fun `si a la cuenta le quitan la app no queda nada suyo, y con un fallo de en medio si`() = runBlocking {
        val c = conLista("a", "b")
        c.fichas["id-1"].refresca()
        c.fichas["id-2"].refresca()
        s.responde["prueba/list"] = { MockResponse.Builder().code(403).addHeader("Content-Type", "text/html").body("<h1>Wifi</h1>").build() }
        assertFalse(c.lista.refresca())
        assertEquals(2, c.ve.size)
        s.responde["prueba/list"] = { mal(403, "forbidden", "Tu cuenta no tiene esta app.") }
        assertFalse(c.lista.refresca())
        assertNull(c.lista.estado.value.valor)
        assertNull(c.fichas["id-1"].estado.value.valor)
        assertEquals("Tu cuenta no tiene esta app.", c.lista.estado.value.fallo!!.texto)
        val d = otra()
        assertTrue(d.lista.estado.value.valor == null && d.fichas.guardadas().isEmpty())
        assertTrue(m.almacen.ficheros.filterKeys { it.startsWith("prueba-lista") || it.startsWith("prueba-ficha-") }.all { it.value.isEmpty() })
    }

    @Test fun `un enlace por guardar se puede descartar`() = runBlocking {
        val h = conLista().casa
        m.sinRed = true
        h.guarda("https://prueba.example/a", null)
        assertEquals("https://prueba.example/a", h.enLocal { h.leer.mias() }.single().texto("url"))
        assertTrue(h.noGuarda("https://prueba.example/a"))
        assertTrue(h.guardadas.value.isEmpty() && h.pendientes.value == 0)
        assertFalse(h.noGuarda("https://prueba.example/a"))
    }

    @Test fun `al desvincular no queda nada`() = runBlocking {
        val c = conLista("a")
        c.fichas["id-1"].refresca()
        mientras("prueba/create", { c.anade("b") }) { c.casa.desvincula() }
        assertNull(c.lista.estado.value.valor)
        assertNull(c.fichas["id-1"].estado.value.valor)
        assertTrue(m.almacen.ficheros.keys.toString(), m.almacen.ficheros.isEmpty())
        c.anade("c")
        assertTrue(m.almacen.ficheros.isEmpty() && c.porMandar.value.isEmpty())
    }

    @Test fun `morir entre cada paso ni pierde ni duplica`() = runBlocking {
        for (pierde in listOf(false, true)) {
            var i = 1
            while (muereEn(i, pierde)) i++
            assertTrue("$i", i > 10)
        }
    }

    /** Todo apuntado sin red, y muere en la escritura [cuando] mientras sale. false: no ha llegado a morir. */
    private suspend fun muereEn(cuando: Int, pierde: Boolean): Boolean = Servidor().use { s ->
        val m = Movil(s)
        var c = m.unido().cuaderno()
        val n = Notario(s)
        n.pon("a")
        assertTrue(c.lista.refresca())
        m.sinRed = true
        c.anade("b")
        c.anade("c")
        c.marca(c.uno("b").id, true)
        c.corrige(c.uno("a"), "a2")
        val quiere = listOf("a2" to false, "b" to true, "c" to false)
        val vistas = HashSet<String>()
        n.falla = { p -> Falla.SE_PIERDE.takeIf { pierde && vistas.add(p.clave!!) } }
        m.sinRed = false
        m.almacen.leQuedan = cuando
        repeat(6) { c.casa.vaciaCola() }
        val murio = m.almacen.muerto
        m.almacen.leQuedan = null
        c = otra(m)
        assertEquals("$cuando $pierde", quiere, c.ve.map { it.text to it.done }.sortedBy { it.first })
        repeat(6) { c.casa.vaciaCola() }
        assertTrue(c.lista.refresca())
        assertEquals("$cuando $pierde", quiere, n.hay.map { it.text to it.done })
        assertEquals(n.hay, c.ve)
        assertEquals(0, n.choques)
        murio
    }

    @Test fun `al azar, el movil ve siempre lo que se ha hecho y el servidor acaba igual`() = runBlocking {
        for (semilla in 1..80) Servidor().use { alAzar(semilla, it) }
    }

    private suspend fun alAzar(semilla: Int, s: Servidor) = withContext(Dispatchers.IO) {
        val r = Random(semilla)
        val azar = Random(semilla * 31)
        val m = Movil(s)
        var c = m.unido().cuaderno()
        val n = Notario(s)
        // Lo que ha hecho la persona, sin red ni colas de por medio.
        val modelo = LinkedHashMap<String, Boolean>()
        repeat(3) { modelo[n.pon("t$it").text] = false }
        assertTrue(c.lista.refresca())
        n.falla = {
            when (synchronized(azar) { azar.nextInt(10) }) {
                0, 1 -> Falla.NO_LLEGA
                2, 3 -> Falla.SE_PIERDE
                4 -> Falla.QUINIENTOS
                else -> null
            }
        }
        var i = 10
        val deFondo = ArrayList<Job>()
        val malas = HashSet<String>()
        repeat(70) { paso ->
            val x = c.ve.randomOrNull(r)
            when (r.nextInt(20)) {
                0, 1, 2 -> "t${i++}".let { modelo[it] = false; c.anade(it) }
                3 -> "mala${i++}".let { malas += it; c.anade(it) }
                4, 5, 6, 7 -> x?.let { if (it.text !in malas) modelo[it.text] = !it.done; c.marca(it.id, !it.done) }
                8, 9 -> x?.let { modelo -= it.text; malas -= it.text; c.quita(it.id) }
                10, 11, 12 -> x?.let {
                    val otro = "t${i++}"
                    malas -= it.text
                    modelo -= it.text
                    modelo[otro] = it.done
                    c.corrige(it.copy(rev = 0), otro)
                }
                13 -> m.sinRed = !m.sinRed
                14 -> deFondo += launch { c.casa.vaciaCola() }
                15, 16 -> deFondo += launch { c.lista.refresca() }
                17, 18 -> {
                    deFondo.forEach { it.cancelAndJoin() }
                    deFondo.clear()
                    if (r.nextBoolean()) {
                        m.almacen.leQuedan = r.nextInt(1, 6)
                        c.lista.refresca()
                        m.almacen.leQuedan = null
                    }
                    c = otra(m)
                }
                19 -> c.rechazadas.value.filter { it.codigo == "internal" }.forEach { c.reintenta(it.clave) }
            }
            // Lo que ha fallado cinco veces no se ve puesto, y es lo único que puede faltar.
            val v = c.ve.map { it.text to it.done }
            assertEquals("semilla $semilla, paso $paso", v.map { it.first }.distinct(), v.map { it.first })
            if (deFondo.none { it.isActive } && c.rechazadas.value.none { it.codigo == "internal" } && c.casa.enLocal { c.mias().none { it.fallos > 0 } }) {
                val sinMalas = v.filter { it.first !in malas }.toMap()
                assertEquals("semilla $semilla, paso $paso", modelo.toMap(), sinMalas)
            }
        }
        deFondo.forEach { it.cancelAndJoin() }
        m.sinRed = false
        n.falla = { null }
        val quien = "semilla $semilla"
        repeat(3) { c.rechazadas.value.filter { it.codigo == "internal" }.forEach { c.reintenta(it.clave) } }
        assertTrue("$quien ${c.casa.enLocal { c.mias() }}", c.casa.vaciaCola())
        assertTrue(quien, c.lista.refresca())
        assertEquals(quien, modelo.toMap(), n.hay.associate { it.text to it.done })
        assertEquals(quien, modelo.size, n.hay.size)
        assertEquals(quien, n.hay, c.ve)
        assertEquals(quien, malas, c.rechazadas.value.map { it.cuerpo.texto("text") }.toSet())
        assertEquals(quien, 0, n.choques)
    }
}
