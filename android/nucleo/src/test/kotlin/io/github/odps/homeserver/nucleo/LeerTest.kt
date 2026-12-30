package io.github.odps.homeserver.nucleo

import java.time.Instant
import java.util.concurrent.CopyOnWriteArrayList
import java.util.concurrent.CountDownLatch
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.cancelAndJoin
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.launch
import kotlinx.coroutines.runBlocking
import kotlinx.coroutines.withContext
import kotlinx.coroutines.withTimeout
import mockwebserver3.MockResponse
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

/** El Leer del servidor: páginas, claves que no se repiten y marcar algo que ya no está. */
private class Estanteria(private val s: Servidor) {
    val hay = CopyOnWriteArrayList<LeerFila>() // de la más nueva a la más vieja
    private val claves = HashMap<String, Pair<String, String>>()
    private var rev = 0L

    @Volatile var choques = 0
    @Volatile var porPagina = 200

    /** Lo que contesta en vez de lo suyo. [sePierde]: después de hacerlo. */
    @Volatile var falla: (Pedido) -> MockResponse? = { null }
    @Volatile var sePierde: (Pedido) -> Boolean = { false }

    init {
        listOf("list", "get", "mark", "delete", "save").forEach { op ->
            s.responde["leer/item.$op"] = { p -> if (p.token !in s.valen) null else falla(p) ?: contesta(p).let { if (sePierde(p)) mal(502, "") else it } }
        }
    }

    fun pon(n: Int, estado: String = "ready", archivado: Boolean = false, enlace: String = "https://medio.example/$n") = synchronized(this) {
        val f = LeerFila("id-$n", ++rev, "Título $n", "Medio", enlace, estado, minutos = n, guardado = Instant.EPOCH.plusSeconds(n * 60L),
            textoDe = Instant.EPOCH.plusSeconds(n * 60L + 3).takeIf { estado == "ready" }, leido = archivado, archivado = archivado)
        hay.removeIf { it.id == f.id }
        hay.add(hay.count { it.guardado > f.guardado }, f)
    }

    fun de(id: String) = hay.find { it.id == id }
    private fun a(f: LeerFila) = """{"item":${json.encodeToString(LeerFila.serializer(), f)}}"""

    private fun contesta(p: Pedido): MockResponse = synchronized(this) {
        if (p.op == "leer/item.list") {
            val todas = hay.filter { it.archivado == (p.texto("archived") == "true") }
            val desde = p.texto("cursor")?.toInt() ?: 0
            val sigue = (desde + porPagina).takeIf { it < todas.size }?.let { ""","next_cursor":"$it"""" }.orEmpty()
            val filas = todas.drop(desde).take(porPagina).joinToString(",") { json.encodeToString(LeerFila.serializer(), it) }
            return bien("""{"items":[$filas],"unread":${hay.count { !it.archivado && !it.leido }}$sigue}""")
        }
        val x = de(p.texto("id").orEmpty())
        if (p.op == "leer/item.get") {
            return if (x == null) mal(404, "not_found") else bien("""{"item":{"id":"${x.id}","lang":"es","truncated":false,"blocks":[{"type":"p","text":"Texto de ${x.titulo}"}]}}""")
        }
        val cuerpo = p.op + p.cuerpo
        claves[p.clave!!]?.let { (antes, r) -> return if (antes == cuerpo) bien(r) else mal(422, "idempotency_key_reused").also { choques++ } }
        val r = when (p.op) {
            "leer/item.save" -> """{"state":"saved"}""".also { pon(100 + hay.size, "queued", enlace = p.texto("url")!!) }
            "leer/item.delete" -> "{}".also { hay.remove(x) }
            else -> if (x == null) "{}" else {
                val archivado = p.texto("archived")?.toBoolean()
                val y = x.copy(rev = ++rev, leido = p.texto("read")?.toBoolean() ?: (x.leido || archivado == true), archivado = archivado ?: x.archivado)
                hay[hay.indexOf(x)] = y
                a(y)
            }
        }
        claves[p.clave] = cuerpo to r
        bien(r)
    }
}

class LeerTest {
    private val s = Servidor()
    private val m = Movil(s)

    @After fun cierra() = s.close()

    private val Leer.ve get() = lista.estado.value.valor!!
    private fun List<LeerFila>.ids() = map { it.id.removePrefix("id-").toInt() }
    private fun Leer.una(id: String) = ve.filas.single { it.id == id }
    private fun escritas() = s.pedidos.filter { it.op in setOf("leer/item.mark", "leer/item.delete", "leer/item.save") }

    private suspend fun con(e: Estanteria, vararg n: Int): Leer {
        n.forEach { e.pon(it) }
        return m.unido().leer.also { assertTrue(it.lista.refresca()) }
    }

    @Test fun `entiende lo que da el servidor`() = runBlocking {
        s.responde["leer/item.list"] = { p -> if (p.token in s.valen && p.texto("archived") == "true") bien(fixture("leer/item.list-archivo")) else null }
        val l = m.unido().leer
        assertTrue(l.lista.refresca())
        assertEquals(listOf("queued", "ready", "failed", "ready"), l.ve.pendientes.map { it.estado })
        assertEquals(3, l.ve.sinLeer)
        assertEquals("Rutas en bicicleta por la sierra", l.ve.archivo.single().titulo)
        val f = l.ve.pendientes[1]
        assertEquals(24, f.minutos)
        assertTrue(l.trae(f))
        val a = l.texto(f).estado.value.valor!!
        assertTrue(a.cortado)
        assertEquals("es-ES" to "2026-10-20", a.idioma to a.publicado)
        assertEquals(listOf("p", "h2", "ul", "h3", "ol", "quote", "caption", "pre", "p"), a.bloques.map { it.tipo })
        assertEquals("Un <b> suelto y un &amp; son texto, no etiquetas.", a.bloques.last().texto)
        s.responde["leer/item.list"] = { mal(503, "unavailable") } // si no, al volver a pedirla sale la de antes
        l.archiva(f.id)
        assertEquals(2, l.ve.archivo.size)
        assertEquals(20L, l.una(f.id).rev)
        assertEquals(2, l.ve.sinLeer)
    }

    @Test fun `sin red se archiva, se marca y se deshace, y sale despues con la hora del toque`() = runBlocking {
        val e = Estanteria(s)
        val l = con(e, 3, 2, 1)
        m.sinRed = true
        l.archiva("id-3")
        val antes = l.una("id-2")
        l.archiva("id-2")
        l.comoEstaba(antes)
        l.lee("id-1", true)
        assertEquals(listOf(2, 1) to listOf(3), l.ve.pendientes.ids() to l.ve.archivo.ids())
        assertEquals(1, l.ve.sinLeer)
        // Cerrar la app no pierde nada, y se ve lo mismo.
        val d = m.otraVez().leer
        d.lista.loGuardado()
        assertEquals(l.ve, d.ve)
        assertEquals(setOf("id-1", "id-2", "id-3"), d.porMandar.value)
        val tocado = m.reloj.ahora
        m.reloj.ahora = tocado.plusSeconds(7200)
        s.pedidos.clear()
        m.sinRed = false
        assertTrue(d.lista.refresca())
        assertEquals(3, escritas().size) // lo de un mismo artículo va junto
        assertEquals(setOf(tocado.toString()), escritas().map { it.texto("at") }.toSet())
        assertEquals(listOf(true to true, false to false, true to false), e.hay.map { it.leido to it.archivado })
        assertEquals(e.hay.toList(), d.ve.filas)
        assertEquals(1, d.ve.sinLeer)
        d.aPendientes("id-3")
        assertEquals(true to false, e.de("id-3")!!.let { it.leido to it.archivado }) // vuelve, pero leído
    }

    @Test fun `con la respuesta perdida o la app muerta a medias no se hace dos veces`() = runBlocking {
        for (muere in 0..12) Servidor().use { s ->
            val m = Movil(s)
            val e = Estanteria(s)
            listOf(3, 2, 1).forEach { e.pon(it) }
            val l = m.unido().leer
            l.lista.refresca()
            m.sinRed = true
            l.archiva("id-3")
            l.lee("id-2", true)
            m.sinRed = false
            val vistas = HashSet<String>()
            e.sePierde = { p -> p.clave != null && vistas.add(p.clave) }
            m.almacen.leQuedan = muere
            repeat(4) { l.casa.vaciaCola() }
            m.almacen.leQuedan = null
            val d = m.otraVez().leer
            d.lista.loGuardado()
            assertEquals("$muere", listOf(2, 1) to listOf(3), d.ve.pendientes.ids() to d.ve.archivo.ids())
            repeat(4) { d.casa.vaciaCola() }
            assertTrue(d.lista.refresca())
            assertEquals(listOf(true to true, true to false, false to false), e.hay.map { it.leido to it.archivado })
            assertEquals(e.hay.toList(), d.ve.filas)
            assertEquals(0, e.choques)
            assertEquals(0, d.casa.pendientes.value)
        }
    }

    @Test fun `quitar se puede deshacer un rato, y luego borra`() = runBlocking {
        val e = Estanteria(s)
        val l = con(e, 2, 1)
        withContext(Dispatchers.IO) {
            val j = launch { l.quita("id-2") }
            withTimeout(20_000) { l.lista.estado.first { it.valor!!.filas.size == 1 } }
            assertEquals(1, l.ve.sinLeer)
            l.casa.vaciaCola()
            assertTrue(l.noQuita("id-2"))
            assertEquals(2, l.ve.sinLeer)
            assertFalse(l.noQuita("id-2"))
            j.cancelAndJoin()
            val k = launch { l.quita("id-2") }
            withTimeout(20_000) { l.lista.estado.first { it.valor!!.filas.size == 1 } }
            k.cancelAndJoin()
        }
        assertEquals(2, e.hay.size)
        // Se cierra la app y pasa el rato: sale.
        m.reloj.ahora = m.reloj.ahora.plusSeconds(13)
        val d = m.otraVez().leer
        assertTrue(d.lista.refresca())
        assertEquals(listOf(1), e.hay.ids())
        assertEquals(listOf(1), d.ve.filas.ids())
    }

    @Test fun `lo que se borro en otro sitio se quita sin decir nada, y un no se ve`() = runBlocking {
        val e = Estanteria(s)
        val l = con(e, 3, 2, 1)
        e.hay.removeIf { it.id == "id-3" }
        l.archiva("id-3")
        assertEquals(listOf(2, 1), l.ve.filas.ids())
        assertTrue(l.rechazadas.value.isEmpty())
        e.hay.removeIf { it.id == "id-2" }
        assertFalse(l.trae(l.una("id-2")))
        assertEquals(listOf(1), l.ve.filas.ids())
        e.falla = { p -> mal(400, "invalid_input", "No vale.").takeIf { p.op == "leer/item.mark" } }
        l.archiva("id-1")
        assertFalse(l.una("id-1").archivado)
        val r = l.rechazadas.value.single()
        assertEquals("Título 1" to "No vale.", l.nombreDe(r) to r.motivo)
        e.falla = { null }
        l.reintenta(r.clave)
        assertTrue(e.de("id-1")!!.archivado && l.rechazadas.value.isEmpty())
    }

    @Test fun `los textos se bajan solos, se leen sin red y se tiran al archivar`() = runBlocking {
        val e = Estanteria(s)
        (1..35).forEach { e.pon(it) }
        e.pon(36, "queued")
        val l = con(e)
        l.lee("id-35", true)
        l.preparaTextos()
        assertEquals((5..34).reversed().map { "id-$it" }, s.de("leer/item.get").map { it.texto("id") }) // de uno en uno, 30
        l.preparaTextos()
        assertEquals((5..34).map { "id-$it" }.toSet(), l.enElMovil())
        assertEquals(30, s.de("leer/item.get").size)
        m.sinRed = true
        val d = m.otraVez().leer
        assertFalse(d.lista.refresca())
        assertTrue(d.trae(d.una("id-20")))
        assertEquals("Texto de Título 20", d.texto(d.una("id-20")).estado.value.valor!!.bloques.single().texto)
        assertFalse(d.trae(d.una("id-35")))
        assertEquals(Fallo.SinRed, d.texto(d.una("id-35")).estado.value.fallo)
        // Hasta que no ha salido, el texto se queda: se puede deshacer sin red.
        d.archiva("id-20")
        d.preparaTextos()
        assertTrue("id-20" in d.enElMovil())
        m.sinRed = false
        e.hay.removeIf { it.id == "id-19" }
        e.hay.replaceAll { if (it.id == "id-18") it.copy(textoDe = it.textoDe!!.plusSeconds(60)) else it } // se ha bajado otra vez
        s.pedidos.clear()
        assertTrue(d.lista.refresca())
        d.preparaTextos()
        assertFalse("id-20" in d.enElMovil() || "id-19" in d.enElMovil())
        // El que ha cambiado, y los dos a los que ahora les toca.
        assertEquals(listOf("id-18", "id-4", "id-3"), s.de("leer/item.get").map { it.texto("id") })
    }

    @Test fun `un enlace por guardar sale en la lista, y si no lo quieren no se pierde`() = runBlocking {
        val e = Estanteria(s)
        val l = con(e, 1)
        m.sinRed = true
        l.casa.guarda("https://medio.example/a", "Uno")
        l.casa.guarda("https://medio.example/b", null)
        assertEquals(listOf("Uno", null), l.ve.porGuardar.map { it.titulo })
        assertTrue(l.noGuarda("https://medio.example/b"))
        assertEquals(listOf("https://medio.example/a"), l.ve.porGuardar.map { it.enlace })
        m.sinRed = false
        assertTrue(l.lista.refresca())
        assertEquals(listOf("https://medio.example/a", "https://medio.example/1"), l.ve.pendientes.map { it.enlace })
        assertTrue(l.ve.porGuardar.isEmpty())
        assertTrue(m.otraVez().leer.lista.loGuardado()!!.porGuardar.isEmpty())

        m.sinRed = true
        l.casa.guarda("https://medio.example/c", "Tres")
        m.sinRed = false
        e.falla = { p -> mal(400, "invalid_input", "Ya tienes 5000.").takeIf { p.op == "leer/item.save" } }
        val d = m.otraVez().leer
        assertTrue(d.casa.vaciaCola())
        d.lista.loGuardado()
        assertEquals("Tres" to "Ya tienes 5000.", d.rechazadas.value.single().let { d.nombreDe(it) to it.motivo })
        assertTrue(d.ve.porGuardar.isEmpty() && "https://medio.example/c" !in d.casa.guardadas.value)
        e.falla = { null }
        d.reintenta(d.rechazadas.value.single().clave)
        assertTrue(d.rechazadas.value.isEmpty())
        assertTrue(e.hay.any { it.enlace == "https://medio.example/c" })
        // A quien lo guarda con red se le dice en el momento, y no queda nada aquí.
        e.falla = { p -> mal(400, "invalid_input", "Ya tienes 5000.").takeIf { p.op == "leer/item.save" } }
        assertEquals("Ya tienes 5000.", d.casa.guarda("https://medio.example/d", null).fallo()?.texto)
        assertTrue(d.rechazadas.value.isEmpty())
    }

    @Test fun `por paginas, y si falla una se queda lo que habia`() = runBlocking {
        val e = Estanteria(s)
        e.porPagina = 2
        val l = con(e, 5, 4, 3, 2, 1)
        e.pon(6, archivado = true)
        assertEquals(listOf(5, 4), l.ve.pendientes.ids())
        assertTrue(l.ve.masPendientes)
        assertEquals(5, l.ve.sinLeer)
        assertTrue(l.mas(archivo = false))
        assertEquals(listOf(5, 4, 3, 2), l.ve.pendientes.ids())
        m.sinRed = true
        assertFalse(l.mas(archivo = false))
        assertEquals(listOf(5, 4, 3, 2), l.ve.pendientes.ids())
        m.sinRed = false
        assertTrue(l.lista.refresca())
        assertEquals(listOf(5, 4, 3, 2), l.ve.pendientes.ids())
        assertFalse(l.ve.masArchivo)
    }

    @Test fun `por donde iba se guarda solo de lo que hay, y al desvincular no queda nada`() = runBlocking {
        val e = Estanteria(s)
        val l = con(e, 2, 1)
        l.preparaTextos()
        l.quedaEn("id-2", LeerSitio(7, .4f))
        l.quedaEn("id-9", LeerSitio(1, .1f))
        val d = m.otraVez().leer
        d.lista.loGuardado()
        d.leeSitios()
        assertEquals(mapOf("id-2" to LeerSitio(7, .4f)), d.sitios.value)
        d.quedaEn("id-2", null)
        d.quedaEn("id-1", LeerSitio(3, .2f))
        assertEquals(setOf("id-1"), d.sitios.value.keys)
        d.casa.desvincula()
        d.quedaEn("id-1", LeerSitio(4, .3f))
        d.preparaTextos()
        assertNull(d.lista.estado.value.valor)
        assertTrue(m.almacen.ficheros.keys.toString(), m.almacen.ficheros.isEmpty())
        d.leeSitios()
        assertTrue(d.sitios.value.isEmpty())
    }

    @Test fun `un texto que falla no deja sin los demas, y uno que tarda no para a los que ya estan`() = runBlocking {
        val e = Estanteria(s)
        e.falla = { p -> mal(500, "internal").takeIf { p.op == "leer/item.get" && p.texto("id") == "id-3" } }
        val l = con(e, 4, 3, 2, 1)
        l.preparaTextos()
        assertEquals(setOf("id-4", "id-2", "id-1"), l.enElMovil())
        val sigue = CountDownLatch(1)
        val pedido = CountDownLatch(1)
        e.falla = { p -> null.also { if (p.op == "leer/item.get") { pedido.countDown(); sigue.await() } } }
        val d = m.otraVez().leer
        d.lista.loGuardado()
        withContext(Dispatchers.IO) {
            val lento = launch { d.trae(d.una("id-3")) }
            pedido.await()
            try {
                withTimeout(20_000) { assertTrue(d.trae(d.una("id-2"))) }
            } finally {
                sigue.countDown()
            }
            lento.join()
        }
        assertTrue("id-3" in d.enElMovil())
    }

    @Test fun `al deshacer un quitar se sabe por donde iba`() = runBlocking {
        val l = con(Estanteria(s), 2, 1)
        l.quedaEn("id-2", LeerSitio(7, .4f, 30))
        withContext(Dispatchers.IO) {
            val j = launch { l.quita("id-2") }
            withTimeout(20_000) { l.lista.estado.first { it.valor!!.filas.size == 1 } }
            l.quedaEn("id-2", LeerSitio(8, .5f, 10)) // al cerrarse el lector
            l.quedaEn("id-1", LeerSitio(1, .1f))
            assertTrue(l.noQuita("id-2"))
            j.cancelAndJoin()
        }
        assertEquals(LeerSitio(8, .5f, 10), l.sitios.value["id-2"])
    }

    @Test fun `un enlace rechazado no sale como guardado en Noticias`() = runBlocking {
        val e = Estanteria(s)
        s.responde["noticias/digest.get"] = { p -> if (p.token in s.valen) bien(fixture("noticias/digest.get")) else null }
        s.responde["leer/item.saved"] = { p -> if (p.token in s.valen) bien("""{"saved":[]}""") else null }
        val h = m.unido()
        assertTrue(h.digest(null).refresca())
        val enlace = h.digest(null).estado.value.valor!!.secciones.first().noticias.first().enlace
        m.sinRed = true
        h.guarda(enlace, null)
        m.sinRed = false
        e.falla = { p -> mal(400, "invalid_input", "Ya tienes 5000.").takeIf { p.op == "leer/item.save" } }
        h.vaciaCola()
        assertEquals(1, h.leer.rechazadas.value.size)
        assertTrue(h.digest(null).refresca())
        assertFalse(enlace in h.guardadas.value)
    }

    @Test fun `un servidor anterior no la conoce`() = runBlocking {
        val e = Estanteria(s)
        e.falla = { mal(404, "not_found") }
        val l = m.unido().leer
        assertFalse(l.lista.refresca())
        assertEquals(Fallo.ServidorAnterior, l.lista.estado.value.fallo)
        assertNull(l.lista.estado.value.valor)
    }
}
