package io.github.odps.homeserver.nucleo

import java.time.LocalDate
import java.util.concurrent.CountDownLatch
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.coroutines.runBlocking
import kotlinx.coroutines.withContext
import kotlinx.serialization.json.JsonNull
import mockwebserver3.MockResponse
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

/** Guarda papeles como el de verdad: claves que no se repiten, y ficheros con el id que les pone el móvil. */
private class PapelesArchivero(private val s: Servidor) {
    class Doc(val id: String, var rev: Int, val titulo: String, var caduca: String?, val numero: String?, val ficheros: LinkedHashMap<String, String> = LinkedHashMap())

    val docs = mutableListOf<Doc>()
    private val claves = HashMap<String, Pair<String, String>>()
    private var rev = 0

    @Volatile var choques = 0

    /** «se pierde» la respuesta, «no llega», o un código de error. */
    @Volatile var falla: (Pedido) -> String? = { null }

    init {
        listOf("doc.list", "doc.get", "doc.number", "doc.create", "doc.renew", "file.add").forEach { op ->
            s.responde["papeles/$op"] = { p -> if (p.token !in s.valen) null else contesta(p) }
        }
    }

    fun pon(titulo: String, caduca: String? = null, numero: String? = null) = synchronized(this) { Doc("id-${++rev}", rev, titulo, caduca, numero).also { docs += it } }

    private fun json(d: Doc, ficha: Boolean = true) = buildString {
        append("""{"id":"${d.id}","rev":${d.rev},"type":"itv","title":"${d.titulo}","file_count":${d.ficheros.size}""")
        d.caduca?.let { append(""","expires":"$it"""") }
        if (ficha) append(""","alerts":[],"has_number":${d.numero != null},"files":[${d.ficheros.keys.joinToString(",") { """{"id":"$it","name":"x.jpg","kind":"image","size":4,"thumb":true}""" }}]""")
        append("}")
    }

    private fun contesta(p: Pedido): MockResponse = synchronized(this) {
        val tunel = MockResponse.Builder().code(502).addHeader("Content-Type", "text/html").body("<h1>502</h1>").build()
        check("nuevo-" !in p.cuerpo.toString() + p.crudo) { "un id provisional ha llegado al servidor" }
        check(p.cuerpo.values.none { it is JsonNull })
        val d = docs.find { it.id == (p.texto("id") ?: p.campo("doc_id")) }
        when (p.op) {
            "papeles/doc.list" -> return bien("""{"docs":[${docs.joinToString(",") { json(it, ficha = false) }}],"types":[{"key":"itv","label":"ITV","alerts":[30]}],"soon_days":90}""")
            "papeles/doc.get" -> return if (d == null) mal(404, "not_found") else bien("""{"doc":${json(d)}}""")
            "papeles/doc.number" -> return if (d == null) mal(404, "not_found") else bien("""{"number":"${d.numero.orEmpty()}"}""")
        }
        val que = falla(p)
        if (que == "no llega") return tunel
        if (que == "500") return mal(500, "internal")
        val r = if (p.op == "papeles/file.add") {
            // Su clave es el id del fichero, y no la cabecera.
            if (d == null) return mal(404, "not_found", "No existe.")
            val id = p.campo("id")!!
            if (d.ficheros.size == 10 && id !in d.ficheros) return mal(400, "invalid_input", "Este documento ya tiene 10 archivos.")
            if (id !in d.ficheros) d.ficheros[id] = p.campo("file")!!
            json(d)
        } else {
            val cuerpo = p.op + p.cuerpo
            val antes = claves[p.clave!!]
            if (antes != null && antes.first != cuerpo) return mal(422, "idempotency_key_reused").also { choques++ }
            antes?.second ?: (haz(p, d) ?: return if (d == null && p.op.endsWith("renew")) mal(404, "not_found") else mal(400, "invalid_input", "Eso no vale."))
                .also { claves[p.clave] = cuerpo to it }
        }
        if (que == "se pierde") tunel else bien("""{"doc":$r}""")
    }

    private fun haz(p: Pedido, d: Doc?): String? {
        if (p.op == "papeles/doc.create") {
            if (p.texto("title")!!.startsWith("mala")) return null
            return json(pon(p.texto("title")!!, p.texto("expires"), p.texto("number")))
        }
        if (d == null || p.texto("expires")!! < "2000") return null
        d.caduca = p.texto("expires")
        d.rev = ++rev
        return json(d)
    }

    /** Un campo del formulario. */
    private fun Pedido.campo(cual: String) = Regex("name=\"$cual\".*?\r\n\r\n(.*?)\r\n--", RegexOption.DOT_MATCHES_ALL).find(crudo)?.groupValues?.get(1)
}

class PapelesTest {
    private val s = Servidor()
    private val m = Movil(s)
    private val a = PapelesArchivero(s)
    private val hoy = LocalDate.parse("2026-11-09")

    @After fun cierra() = s.close()

    private val Papeles.ve get() = lista.estado.value.valor!!.docs
    private suspend fun conLista(): Papeles = m.unido().papeles.also {
        assertTrue(it.lista.refresca())
        s.pedidos.clear()
    }

    private suspend fun otra(): Papeles = m.otraVez().papeles.also { it.lista.loGuardado() }
    private fun fotos(n: Int, de: String = "foto") = (1..n).map { Subida("Foto $it.jpg", "image/jpeg", "$de $it".toByteArray()) }
    private fun porSubir() = m.almacen.ficheros.count { "-sube-" in it.key && it.value.isNotEmpty() }
    private fun ops() = s.pedidos.map { it.op.substringAfter('/') }.filter { it in setOf("doc.create", "doc.renew", "file.add") }
    private fun enElDisco(que: String) = m.almacen.ficheros.any { que in it.value.decodeToString() }

    @Test fun `la lista y la ficha del contrato`() = runBlocking {
        s.responde.keys.filter { it.startsWith("papeles/") }.forEach { s.responde.remove(it) }
        val p = m.unido().papeles
        assertTrue(p.lista.refresca())
        val l = p.lista.estado.value.valor!!
        assertEquals(listOf("ITV"), l.en(PapelesEstado.CADUCADO, hoy).map { it.titulo })
        assertEquals(listOf("Seguro del coche"), l.en(PapelesEstado.PRONTO, hoy).map { it.titulo })
        assertEquals(LocalDate.parse("2027-11-20"), l.en(PapelesEstado.PRONTO, hoy).single().siguiente)
        assertEquals(l.docs.toSet(), l.porFecha().toSet())
        val id = l.docs[0].id
        assertTrue(p.fichas[id].refresca())
        val d = p.fichas[id].estado.value.valor!!
        assertEquals(listOf(false, true), d.ficheros.map { it.esPdf })
        assertEquals(listOf(60f / 90, null), d.ficheros.map { it.proporcion })
        assertEquals(LocalDate.parse("2021-03-01"), d.emitido)
        assertEquals("12345678Z", p.numero(id).getOrThrow())
        assertFalse("el número no se guarda", enElDisco("12345678Z"))
        assertFalse(d.toString(), "12345678Z" in d.toString())
        // Renovar contesta otra ficha, que no pisa esta.
        s.responde["papeles/doc.list"] = { mal(503, "unavailable") } // la de siempre no lo trae
        p.renueva(l.docs[2].id, LocalDate.parse("2027-11-20"), d.caduca) // la de la ficha del contrato, que es la que contesta siempre
        assertEquals(LocalDate.parse("2027-11-20"), p.ve.single { it.tipo == "seguro_coche" }.caduca)
        assertEquals(d, p.fichas[id].estado.value.valor)
    }

    @Test fun `lo que falta se cuenta aqui, y cambia a medianoche`() {
        val l = PapelesLista(
            listOf("2026-11-08", "2026-11-09", "2027-02-07", "2027-02-08", null).mapIndexed { i, d -> PapelesDoc("$i", caduca = d?.let(LocalDate::parse), tipo = "raro", titulo = "Título $i") },
            listOf(PapelesTipo("dni", "DNI"), PapelesTipo("otro", "Otro")),
        )
        fun de(e: PapelesEstado, dia: LocalDate = hoy) = l.en(e, dia).map { it.id }
        assertEquals(listOf("0"), de(PapelesEstado.CADUCADO))
        assertEquals(listOf("1", "2"), de(PapelesEstado.PRONTO))
        assertEquals(listOf("3"), de(PapelesEstado.VIGENTE))
        assertEquals(listOf("4"), de(PapelesEstado.SIN_CADUCIDAD))
        assertEquals(listOf("0", "1"), de(PapelesEstado.CADUCADO, hoy.plusDays(1)))
        assertEquals(-1L, l.docs[0].faltan(hoy))
        // Un tipo que no se conoce es «Otro», y lo que no caduca va al final.
        assertEquals("Otro", l.tipo("raro").nombre)
        assertEquals(listOf("0", "1", "2", "3", "4"), l.porFecha().map { it.id })
        assertEquals(listOf("3"), l.porFecha(" titulo OTRO 3").map { it.id })
        assertTrue(l.porFecha("dni").isEmpty())
        // Lo que se puede arreglar a tiempo, delante; de lo caducado, lo último.
        assertEquals(listOf("2", "3", "1", "0"), l.pendientes(hoy.plusDays(2)).map { it.id })
    }

    @Test fun `las fechas, como vienen en el papel`() {
        val dia = LocalDate.parse("2031-03-01")
        listOf("01 03 2031", "1/3/2031", "01032031", " 1-3-31 ", "1.3.2031").forEach { assertEquals(it, dia, fechaPapeles(it)) }
        listOf("", "31/2/2031", "2031", "1/3", "1/13/2031", "1/3/1800", "010320", "mañana").forEach { assertNull(it, fechaPapeles(it)) }
    }

    @Test fun `sin red se añade con sus fotos, aguanta cerrar la app y sube en orden una vez`() = runBlocking {
        a.pon("Vieja", "2026-10-01")
        val p = conLista()
        m.sinRed = true
        assertTrue(p.anade(PapelesNuevo("itv", "ITV", "Ana", "X-99", LocalDate.parse("2028-01-15"), 24), fotos(3)).isSuccess)
        val nuevo = p.ve.last()
        assertEquals(listOf("ITV", 3, 24), listOf(nuevo.titulo, nuevo.cuantos, nuevo.meses))
        assertEquals("X-99", p.numero(nuevo.id).getOrThrow())
        // Otra más, y la fecha corregida: va dentro del alta.
        assertTrue(p.sube(nuevo.id, listOf(Subida("a.pdf", "application/pdf", "%PDF-".toByteArray()))).isSuccess)
        p.renueva(nuevo.id, LocalDate.parse("2028-02-15"), null)
        p.renueva("id-1", LocalDate.parse("2027-10-01"), LocalDate.parse("2026-10-01"))
        assertEquals(4, porSubir())

        val q = otra()
        assertEquals(p.ve, q.ve)
        val f = q.fichas[nuevo.id].also { it.loGuardado() }.estado.value.valor!!
        assertEquals(listOf(false, false, false, true), f.ficheros.map { it.esPdf })
        assertEquals("foto 2", q.contenido(f.ficheros[1]).getOrThrow().decodeToString())
        assertEquals(Fallo.SinRed, q.numero("id-1").fallo())
        m.sinRed = false
        assertTrue(q.lista.refresca())
        assertEquals(0, m.otraVez().also { it.vaciaCola() }.pendientes.value)
        assertEquals(listOf("doc.create", "file.add", "file.add", "file.add", "file.add", "doc.renew"), ops())
        assertEquals(listOf("2027-10-01", "2028-02-15"), a.docs.map { it.caduca })
        assertEquals(f.ficheros.map { it.id }, a.docs[1].ficheros.keys.toList())
        assertEquals(listOf("foto 1", "foto 2", "foto 3", "%PDF-"), a.docs[1].ficheros.values.toList())
        assertEquals(0, porSubir())
        assertFalse("ni el número ni las fotos se quedan", enElDisco("X-99") || enElDisco("foto 1"))
        assertEquals(4, q.ve.last().cuantos)
        assertEquals(a.docs[1].id, q.idDeAhora(nuevo.id))
        // Con el id de antes también se puede seguir.
        assertTrue(q.sube(nuevo.id, fotos(1, "otra")).isSuccess)
        assertTrue(q.casa.vaciaCola())
        assertEquals(5, a.docs[1].ficheros.size)
    }

    @Test fun `con la respuesta perdida, ni el documento ni las fotos salen dos veces`() = runBlocking {
        val p = conLista()
        val vistas = HashSet<String>()
        a.falla = { "se pierde".takeIf { _ -> vistas.add(it.op + it.crudo.length + it.cuerpo) } }
        assertTrue(p.anade(PapelesNuevo("itv", "ITV"), fotos(2)).isSuccess)
        repeat(6) { p.casa.vaciaCola() }
        assertEquals(0, p.casa.pendientes.value)
        assertTrue(p.lista.refresca())
        assertEquals(listOf("ITV"), a.docs.map { it.titulo })
        assertEquals(2, a.docs.single().ficheros.size)
        assertEquals(listOf("ITV" to 2), p.ve.map { it.titulo to it.cuantos })
        assertEquals(0, a.choques)
    }

    @Test fun `morir entre cada paso ni pierde ni duplica`() = runBlocking {
        var i = 1
        while (muereEn(i)) i++
        assertTrue("$i", i > 8)
    }

    /** Muere en la escritura a disco [cuando], desde que se pulsa «Guardar». false: no ha llegado a morir. */
    private suspend fun muereEn(cuando: Int): Boolean = Servidor().use { s ->
        val m = Movil(s)
        val a = PapelesArchivero(s)
        val p = m.unido().papeles
        assertTrue(p.lista.refresca())
        m.almacen.leQuedan = cuando
        p.anade(PapelesNuevo("itv", "ITV", numero = "X-99"), fotos(2))
        p.casa.vaciaCola()
        val murio = m.almacen.muerto
        m.almacen.leQuedan = null
        val q = m.otraVez().papeles
        repeat(4) { q.casa.vaciaCola() }
        assertTrue(q.lista.refresca())
        // Si muere antes de apuntarlo no hay nada; después, está entero.
        if (cuando > 2) assertEquals("$cuando", listOf("ITV" to listOf("foto 1", "foto 2")), a.docs.map { it.titulo to it.ficheros.values.toList() })
        else assertTrue("$cuando", a.docs.isEmpty())
        assertEquals("$cuando", a.docs.map { it.titulo to it.ficheros.size }, q.ve.map { it.titulo to it.cuantos })
        assertEquals(0, a.choques)
        murio
    }

    @Test fun `sin sitio en el movil no se guarda a medias`() = runBlocking {
        val p = conLista()
        m.sinRed = true
        m.almacen.lleno = "papeles-sube-1"
        assertTrue(p.anade(PapelesNuevo("itv", "ITV"), fotos(3)).fallo() is Fallo.Rechazado)
        assertTrue(p.ve.isEmpty() && p.casa.pendientes.value == 0)
        assertEquals(0, porSubir())
    }

    @Test fun `un rechazo se corrige, y sus fotos esperan`() = runBlocking {
        val p = conLista()
        val n = PapelesNuevo("itv", "mala", "Ana", "X-99", LocalDate.parse("2028-01-15"), 12)
        p.anade(n, fotos(2))
        p.casa.vaciaCola()
        val q = otra()
        val r = q.rechazadas.value.single()
        assertEquals("Eso no vale.", r.motivo)
        assertEquals(n, q.nuevoDe(r))
        assertEquals(2, porSubir())
        q.corrige(r.clave, n.copy(titulo = "buena", numero = null))
        assertEquals(listOf("buena"), a.docs.map { it.titulo })
        assertNull(a.docs.single().numero)
        assertEquals(2, a.docs.single().ficheros.size)
        assertTrue(q.rechazadas.value.isEmpty())
        // Descartarlo se lleva las fotos.
        q.anade(n, fotos(2))
        q.casa.vaciaCola()
        q.descarta(q.rechazadas.value.single().clave)
        assertEquals(0, porSubir())
        assertFalse(enElDisco("X-99"))
    }

    @Test fun `lo de uno que se ha borrado en otro sitio se dice, y no para lo demas`() = runBlocking {
        val otro = a.pon("Otro")
        val doc = a.pon("Se borra")
        val p = conLista()
        assertTrue(p.fichas[doc.id].refresca())
        m.sinRed = true
        p.renueva(doc.id, LocalDate.parse("2028-01-15"), null)
        p.sube(doc.id, fotos(1))
        p.sube(otro.id, fotos(1))
        a.docs -= doc
        m.sinRed = false
        p.casa.vaciaCola()
        assertEquals(1, otro.ficheros.size)
        assertEquals(setOf("doc.renew", "file.add"), p.rechazadas.value.map { it.op }.toSet())
        assertTrue(p.rechazadas.value.all { it.codigo == "not_found" && "borrado" in it.motivo })
        assertEquals(listOf("Otro"), p.ve.map { it.titulo }) // se ha vuelto a pedir
        assertFalse(p.fichas[doc.id].refresca())
        assertEquals(Fallo.NoEsta, p.fichas[doc.id].estado.value.fallo)
        p.rechazadas.value.forEach { p.descarta(it.clave) }
        assertEquals(0, porSubir())
    }

    @Test fun `renovar sin red no pisa lo renovado en la web`() = runBlocking {
        val d = a.pon("ITV", "2026-11-20")
        val p = conLista()
        val (vieja, mia, suya) = listOf("2026-11-20", "2027-11-20", "2028-11-20").map(LocalDate::parse)
        fun enLaWeb(f: LocalDate) {
            d.caduca = "$f"
            d.rev += 10
        }
        m.sinRed = true
        p.renueva(d.id, mia.minusDays(1), vieja)
        p.renueva(d.id, mia, mia.minusDays(1)) // las dos son una, y cuenta lo que se veía al principio
        enLaWeb(suya)
        m.sinRed = false
        p.casa.vaciaCola()
        assertEquals("$suya", d.caduca)
        assertTrue(ops().isEmpty())
        val r = p.rechazadas.value.single()
        assertEquals(suya to mia, p.choqueDe(r))
        assertEquals(suya, p.ve.single().caduca) // se ha vuelto a pedir
        // Si cambia otra vez antes de elegir, se pregunta otra vez.
        enLaWeb(suya.plusDays(1))
        p.laMia(r)
        assertEquals(suya.plusDays(1) to mia, p.choqueDe(p.rechazadas.value.single()))
        p.laMia(p.rechazadas.value.single())
        assertEquals("$mia", d.caduca)
        assertTrue(p.rechazadas.value.isEmpty())
        // Con la respuesta perdida, la que hay es la mía: no es un choque.
        a.falla = { "se pierde".takeIf { _ -> it.op == "papeles/doc.renew" } }
        p.renueva(d.id, suya, mia)
        assertEquals("$suya", d.caduca)
        a.falla = { null }
        assertTrue(p.casa.vaciaCola())
        assertTrue(p.rechazadas.value.isEmpty())
        assertEquals(0, a.choques)
        // Ni si en la web han puesto la misma.
        m.sinRed = true
        p.renueva(d.id, mia, suya)
        enLaWeb(mia)
        m.sinRed = false
        assertTrue(p.casa.vaciaCola())
        assertTrue(p.rechazadas.value.isEmpty())
    }

    @Test fun `una fecha que no vale se queda a la vista hasta que se pone otra`() = runBlocking {
        val d = a.pon("ITV", "2026-11-20")
        val p = conLista()
        p.renueva(d.id, LocalDate.parse("1999-01-01"), LocalDate.parse("2026-11-20"))
        assertEquals("Eso no vale.", p.rechazadas.value.single().motivo)
        assertEquals(LocalDate.parse("2026-11-20"), p.ve.single().caduca)
        p.renueva(d.id, LocalDate.parse("2028-11-20"), LocalDate.parse("2026-11-20"))
        assertTrue(p.rechazadas.value.isEmpty())
        assertEquals("2028-11-20", d.caduca)
    }

    @Test fun `una foto que falla no para a las demas ni a lo de otro`() = runBlocking {
        val d = a.pon("ITV")
        val e = a.pon("DNI")
        val p = conLista()
        a.falla = { "500".takeIf { _ -> it.op == "papeles/file.add" && "foto 1" in it.crudo } }
        p.sube(d.id, fotos(2))
        p.casa.vaciaCola()
        p.renueva(e.id, LocalDate.parse("2030-01-01"), null)
        assertEquals("2030-01-01", e.caduca)
        repeat(5) { p.casa.vaciaCola() }
        assertEquals(listOf("foto 2"), d.ficheros.values.toList())
        a.falla = { null }
        p.reintenta(p.rechazadas.value.single().clave)
        assertEquals(setOf("foto 1", "foto 2"), d.ficheros.values.toSet())
    }

    @Test fun `los ficheros se ven en memoria, y al desvincular no queda nada`() = runBlocking {
        val d = a.pon("ITV", numero = "X-99")
        d.ficheros["f1"] = "foto"
        s.responde["papeles/file/full/f1"] = { MockResponse.Builder().code(200).addHeader("Content-Type", "image/jpeg").body("una foto").build() }
        s.responde["papeles/file/thumb/f1"] = { mal(404, "not_found") }
        val p = conLista()
        assertTrue(p.fichas[d.id].refresca())
        val f = p.fichas[d.id].estado.value.valor!!.ficheros.single()
        assertEquals("una foto", p.contenido(f).getOrThrow().decodeToString())
        assertEquals(Fallo.NoEsta, p.contenido(f, mini = true).fallo())
        assertFalse(enElDisco("una foto"))
        // Se desvincula con una foto a medio subir.
        withContext(Dispatchers.IO) {
            val pedido = CountDownLatch(1)
            val sigue = CountDownLatch(1)
            s.responde["papeles/file.add"] = { pedido.countDown(); sigue.await(); bien(fixture("papeles/file.add")) }
            assertTrue(p.sube(d.id, fotos(1)).isSuccess)
            val j = launch { p.casa.vaciaCola() }
            pedido.await()
            p.casa.desvincula()
            sigue.countDown()
            j.join()
        }
        assertTrue(m.almacen.ficheros.keys.toString(), m.almacen.ficheros.isEmpty())
        assertNull(p.lista.estado.value.valor)
        assertNull(p.fichas[d.id].estado.value.valor)
        assertEquals(Fallo.Desvinculado, p.anade(PapelesNuevo("itv", "ITV"), fotos(1)).fallo())
        assertNotNull(p.numero(d.id).fallo())
        assertTrue(m.almacen.ficheros.isEmpty())
    }

    @Test fun `lo que esta a medio añadir aguanta que muera la app, y se va al guardarlo`() = runBlocking {
        val p = conLista()
        suspend fun Papeles.hay(para: String = "") = borrador(para)?.let { b -> b.para to b.ficheros.map { it.datos.decodeToString() } }
        p.guardaBorrador(PapelesBorrador("", listOf("itv", "si"), fotos(2)))
        // Los que ya están no se escriben otra vez.
        p.guardaBorrador(PapelesBorrador("", listOf("itv", "si"), fotos(2, "otra") + fotos(1, "nueva")), ya = 2)
        val q = otra()
        assertEquals("" to listOf("foto 1", "foto 2", "nueva 1"), q.hay())
        assertEquals(listOf("itv", "si"), q.borrador()!!.datos)
        // Con menos, no queda nada de los que sobran.
        q.guardaBorrador(PapelesBorrador("", listOf("itv", ""), fotos(1)), ya = 1)
        assertFalse(enElDisco("foto 2") || enElDisco("nueva"))
        // Guardar otra cosa no lo toca; guardarlo, sí, sin esperar a la pantalla.
        val d = a.pon("DNI")
        assertTrue(q.lista.refresca())
        assertTrue(q.sube(d.id, fotos(1, "dni")).isSuccess)
        assertEquals("" to listOf("foto 1"), q.hay())
        assertTrue(q.anade(PapelesNuevo("itv", "ITV"), fotos(1)).isSuccess)
        assertNull(otra().hay())
        assertTrue(q.casa.vaciaCola())
        assertFalse(enElDisco("foto 1"))

        // De un documento que aún no había salido: vuelve con el id que tiene ahora.
        m.sinRed = true
        q.anade(PapelesNuevo("itv", "Otra"))
        val nuevo = q.ve.single { it.titulo == "Otra" }.id
        q.guardaBorrador(PapelesBorrador(nuevo, emptyList(), fotos(1)))
        m.sinRed = false
        assertTrue(q.casa.vaciaCola())
        assertEquals(a.docs.last().id to listOf("foto 1"), otra().hay(a.docs.last().id))
        // A la semana se borra solo.
        m.reloj.ahora = m.reloj.ahora.plusSeconds(8 * 24 * 3600)
        assertNull(q.borrador()) // también los de otros documentos
        assertFalse(enElDisco("foto 1"))
        q.guardaBorrador(PapelesBorrador(a.docs.last().id, emptyList(), fotos(1)))
        q.guardaBorrador(PapelesBorrador("", emptyList(), fotos(1)))
        q.casa.desvincula()
        assertTrue(m.almacen.ficheros.isEmpty())
        q.guardaBorrador(PapelesBorrador("", emptyList(), fotos(1)))
        assertTrue(m.almacen.ficheros.isEmpty())
    }

    @Test fun `cada documento tiene su borrador, y uno no pisa el de otro`() = runBlocking {
        val p = conLista()
        val d = a.pon("DNI")
        suspend fun Papeles.fotosDe(para: String) = borrador(para)?.ficheros?.map { it.datos.decodeToString() }
        p.guardaBorrador(PapelesBorrador(d.id, listOf("", ""), fotos(2, "dni")))
        p.guardaBorrador(PapelesBorrador("", listOf("itv", ""), fotos(1, "itv")))
        val q = otra()
        assertEquals(listOf("dni 1", "dni 2"), q.fotosDe(d.id))
        assertEquals(listOf("itv 1"), q.fotosDe(""))
        assertNull(q.borrador("otro"))
        // Quitar uno, o guardarlo, deja el otro.
        q.olvidaBorrador("")
        assertNull(otra().fotosDe(""))
        assertEquals(listOf("dni 1", "dni 2"), otra().fotosDe(d.id))
        q.guardaBorrador(PapelesBorrador("", listOf("itv", ""), fotos(1, "itv")))
        assertTrue(q.lista.refresca())
        assertTrue(q.sube(d.id, fotos(2, "dni")).isSuccess)
        assertNull(q.fotosDe(d.id))
        assertEquals(listOf("itv 1"), q.fotosDe(""))

        // Hay un tope: se va el que lleva más sin tocarse. Si vuelve, se guarda entero aunque crea que ya estaba.
        for (i in 1..5) {
            m.reloj.ahora = m.reloj.ahora.plusSeconds(60)
            q.guardaBorrador(PapelesBorrador("doc-$i", emptyList(), fotos(1, "de $i,")))
        }
        assertNull(q.fotosDe(""))
        assertFalse(enElDisco("itv 1"))
        assertEquals((1..5).map { listOf("de $it, 1") }, (1..5).map { q.fotosDe("doc-$it") })
        q.guardaBorrador(PapelesBorrador("", listOf("itv", ""), fotos(2, "itv")), ya = 1)
        assertEquals(listOf("itv 1", "itv 2"), q.fotosDe(""))
        assertNull(q.fotosDe("doc-1"))
    }

    @Test fun `el borrador que dejo la app anterior se lee, y su sitio vale`() = runBlocking {
        val p = conLista()
        m.almacen.guarda("papeles-borrador-0", "vieja".toByteArray())
        m.almacen.guarda(
            "papeles-borrador",
            """{"para":"","datos":["itv",""],"ficheros":[{"en":"papeles-borrador-0","nombre":"Foto 1.jpg","tipo":"image/jpeg"}],"de":${m.reloj.ahora.toEpochMilli()}}""".toByteArray(),
        )
        assertEquals(listOf("vieja"), p.borrador()!!.ficheros.map { it.datos.decodeToString() })
        p.guardaBorrador(PapelesBorrador("doc-1", emptyList(), fotos(1)))
        assertEquals(listOf("vieja"), p.borrador()!!.ficheros.map { it.datos.decodeToString() })
        p.olvidaBorrador()
        assertFalse(enElDisco("vieja"))
        assertTrue(enElDisco("foto 1"))
    }

    @Test fun `una ficha abierta hace tiempo no desmiente a la lista`() = runBlocking {
        val d = a.pon("ITV", "2026-11-20", numero = "X-99")
        val p = conLista()
        assertTrue(p.fichas[d.id].refresca())
        d.caduca = "2028-11-20" // renovado en la web
        d.rev = 9
        assertTrue(p.lista.refresca())
        m.sinRed = true
        val q = otra()
        val vieja = q.fichas[d.id].loGuardado()!!
        val junta = vieja.conFila(q.ve.single())
        assertEquals(LocalDate.parse("2028-11-20"), junta.caduca)
        assertTrue(junta.tieneNumero)
        // Y lo que se cambie aquí, encima de las dos.
        q.renueva(d.id, LocalDate.parse("2030-11-20"), null)
        assertEquals(LocalDate.parse("2030-11-20"), q.fichas[d.id].loGuardado()!!.conFila(q.ve.single()).caduca)
    }

    @Test fun `con un servidor anterior lo apuntado espera`() = runBlocking {
        val p = conLista()
        val sabe = HashMap(s.responde)
        sabe.keys.forEach { s.responde[it] = { mal(404, "not_found") } }
        assertFalse(p.lista.refresca())
        assertEquals(Fallo.ServidorAnterior, p.lista.estado.value.fallo)
        p.anade(PapelesNuevo("itv", "ITV"), fotos(1))
        p.casa.vaciaCola()
        assertTrue(p.rechazadas.value.isEmpty())
        s.responde.putAll(sabe)
        assertTrue(p.casa.vaciaCola())
        assertEquals(1, a.docs.single().ficheros.size)
    }
}
