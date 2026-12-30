package io.github.odps.homeserver.nucleo

import java.time.Duration
import java.util.concurrent.CountDownLatch
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.launch
import kotlinx.coroutines.runBlocking
import kotlinx.coroutines.withTimeout
import mockwebserver3.MockResponse
import okio.Buffer
import org.junit.After
import org.junit.Assert.assertArrayEquals
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

/** Dossier tras la pasarela: guarda los estados y no toca uno que ya no es el que se vio. */
private class Despacho(private val s: Servidor) {
    /** En su orden. Las que están en [porValidar] no salen en la lista. */
    val estados = linkedMapOf("uno" to "interview", "dos" to "draft", "tres" to "draft")
    val porValidar = mutableSetOf("tres")
    val historial = mutableListOf<String>()

    @Volatile var pierde = false

    init {
        listOf("home.get", "application.get", "application.mark").forEach { op ->
            s.responde["dossier/$op"] = { p -> if (p.token !in s.valen) null else synchronized(this) { contesta(op, p) } }
        }
    }

    private fun contesta(op: String, p: Pedido): MockResponse {
        val id = p.texto("id")
        val esta = estados[id]
        return when (op) {
            "home.get" -> bien(
                """{"applications":[${(estados - porValidar).entries.joinToString(",") { (i, e) -> """{"id":"$i","title":"T $i","role":"P $i","company":"E","location":"","status":"$e","updated":"2026-12-20"}""" }}],
                "more":false,"offers":[${porValidar.joinToString(",") { """{"id":"$it","title":"P $it","company":"E","score":7,"verdict":"Encaja.","warnings":[],"stage":"ready","closed":false,"apply_url":"","questions":0}""" }}]}""",
            )
            "application.get" -> if (esta == null) mal(404, "not_found") else bien("""{"application":{"id":"$id","title":"T $id","status":"$esta","requirements":[],"documents":["resume"]}}""")
            else -> {
                val a = p.texto("status")!!
                val r = when (esta) {
                    null -> bien("""{"application":null}""")
                    a, p.texto("from") -> {
                        if (esta != a) historial += "$id $a"
                        estados[id!!] = a
                        porValidar -= id
                        bien("""{"application":{"id":"$id","status":"$a"}}""")
                    }
                    else -> mal(409, "conflict", "Ha cambiado en otro sitio.")
                }
                if (pierde) MockResponse.Builder().code(502).addHeader("Content-Type", "text/html").body("<h1>502</h1>").build() else r
            }
        }
    }
}

class DossierTest {
    private val s = Servidor()
    private val m = Movil(s)

    @After fun cierra() = s.close()

    private val Dossier.ve get() = inicio.estado.value.valor!!
    private fun Dossier.estado(id: String) = ve.candidaturas.find { it.id == id }?.estado
    private suspend fun abierto() = m.unido().dossier.also { assertTrue(it.inicio.refresca()) }
    private suspend fun otra() = m.otraVez().dossier.also { it.inicio.loGuardado() }
    private fun marcas() = s.de("dossier/application.mark").map { "${it.texto("id")} ${it.texto("from")} ${it.texto("status")}" }

    @Test fun `se entienden los ejemplos del servidor`() = runBlocking {
        val d = m.unido().dossier
        assertTrue(d.inicio.refresca())
        assertEquals(listOf("cmuno" to "interview", "cmdos" to "no_response"), d.ve.candidaturas.map { it.id to it.estado })
        val (a, b) = d.ve.ofertas!!
        assertEquals(DossierOferta("cmtres", "Ilustradora", "Otra S. A.", 7, "Encaja casi todo, salvo el idioma.", listOf("Es una agencia"), "needs-you", false, "2027-01-10", "https://empleo.example/3", 2), a)
        assertNull(b.nota) // «sin nota» no es un cero
        assertTrue(b.cerrada)

        s.responde["dossier/application.get"] = { bien(fixture(if (it.texto("id") == "cmdos") "dossier/application.get-minima" else "dossier/application.get")) }
        val f = d.fichas["cmuno"].also { assertTrue(it.refresca()) }.estado.value.valor!!
        assertEquals(listOf("covered" to true, "gap" to false), f.pide.map { it.resultado to it.imprescindible })
        assertEquals(listOf("resume"), f.documentos)
        assertTrue(d.fichas["cmdos"].refresca())

        // Esta vez han fallado las ofertas: se queda con las de antes, y lo dice.
        assertFalse(d.ve.sinOfertas)
        s.responde["dossier/home.get"] = { bien(fixture("dossier/home.get-fallan-las-ofertas")) }
        assertTrue(d.inicio.refresca())
        assertTrue(d.ve.sinOfertas)
        assertEquals(listOf(a, b), d.ve.ofertas)

        // Un Dossier que aún no da las ofertas no es lo mismo que no tener ninguna.
        s.responde["dossier/home.get"] = { bien(fixture("dossier/home.get-sin-ofertas")) }
        assertTrue(d.inicio.refresca())
        assertNull(d.ve.ofertas)
    }

    @Test fun `sin red se ve lo ultimo, y dos cambios salen como uno`() = runBlocking {
        val x = Despacho(s)
        val d = abierto()
        assertTrue(d.fichas["uno"].refresca())
        m.sinRed = true
        val e = otra()
        assertEquals(d.ve, e.ve)
        assertEquals("interview", e.fichas["uno"].loGuardado()!!.estado)
        e.marca("uno", "interview", "offer")
        e.marca("uno", "offer", "accepted")
        assertEquals("accepted", e.estado("uno"))
        assertEquals("accepted", e.fichas["uno"].loGuardado()!!.estado)
        val f = otra()
        assertEquals("accepted", f.estado("uno"))
        assertEquals(setOf("uno"), f.porMandar.value)
        m.sinRed = false
        assertTrue(f.casa.vaciaCola())
        assertEquals(listOf("uno interview accepted"), marcas())
        assertEquals("accepted", x.estados["uno"])
        assertEquals("accepted", f.estado("uno"))
    }

    @Test fun `una por validar que se marca pasa a las candidaturas`() = runBlocking {
        Despacho(s)
        val d = abierto()
        m.sinRed = true
        d.marca("tres", "draft", "sent")
        fun comprueba(d: Dossier) {
            assertEquals(emptyList<DossierOferta>(), d.ve.ofertas)
            assertEquals("P tres" to "sent", d.ve.candidaturas.single { it.id == "tres" }.let { it.puesto to it.estado })
        }
        comprueba(d)
        comprueba(otra())
        m.sinRed = false
        assertTrue(d.casa.vaciaCola())
        comprueba(d)
    }

    @Test fun `con la respuesta perdida o la app muerta a medias, se apunta una vez`() = runBlocking {
        // En cada punto: cuántas veces llega a escribir en el disco antes de morir.
        for (quedan in listOf(null, 1, 2, 3)) {
            Servidor().use { s ->
                val m = Movil(s)
                val x = Despacho(s)
                val d = m.unido().dossier
                assertTrue(d.inicio.refresca())
                if (quedan == null) x.pierde = true else m.almacen.leQuedan = quedan
                d.marca("dos", "draft", "sent")
                x.pierde = false
                m.almacen.leQuedan = null
                val e = m.otraVez().dossier
                e.inicio.loGuardado()
                assertEquals("$quedan", "sent", e.estado("dos"))
                assertTrue("$quedan", e.casa.vaciaCola())
                assertEquals("$quedan", listOf("dos sent"), x.historial)
                assertTrue(e.rechazadas.value.isEmpty())
                assertTrue(e.inicio.refresca())
                assertEquals("sent", e.estado("dos"))
            }
        }
    }

    @Test fun `si la cambiaron en otro sitio gana lo que hay, y se dice hasta que se ve`() = runBlocking {
        val x = Despacho(s)
        val d = abierto()
        m.sinRed = true
        d.marca("uno", "interview", "offer")
        x.estados["uno"] = "rejected"
        m.sinRed = false
        d.casa.vaciaCola()
        assertEquals("rejected", d.estado("uno")) // sin que nadie lo pida
        val r = otra().rechazadas.value.single()
        assertEquals("conflict" to "uno", r.codigo to r.cosa)
        d.casa.vaciaCola()
        assertEquals(1, marcas().size)
        d.entendido("uno")
        assertTrue(d.rechazadas.value.isEmpty())
        assertTrue(otra().rechazadas.value.isEmpty())
    }

    @Test fun `si ya no existe se quita, y no es un fallo`() = runBlocking {
        val x = Despacho(s)
        val d = abierto()
        x.estados -= "uno"
        d.marca("uno", "interview", "offer")
        assertNull(d.estado("uno"))
        assertTrue(d.rechazadas.value.isEmpty())
        assertNull(otra().estado("uno"))
        assertFalse(d.fichas["uno"].refresca())
        assertEquals(Fallo.NoEsta, d.fichas["uno"].estado.value.fallo)
    }

    @Test fun `mientras se puede deshacer no sale nada`() = runBlocking {
        val x = Despacho(s)
        val d = abierto()
        val j = launch(Dispatchers.IO) { d.marca("dos", "draft", "sent", Duration.ofSeconds(30)) }
        withTimeout(20_000) { d.inicio.estado.first { d.estado("dos") == "sent" } }
        d.casa.vaciaCola()
        assertTrue(d.noMarques("dos", "draft"))
        assertEquals("draft", d.estado("dos"))
        j.cancel()
        d.marca("dos", "draft", "declined")
        assertFalse(d.noMarques("dos", "draft"))
        assertEquals(listOf("dos declined"), x.historial)
    }

    @Test fun `deshacer el segundo cambio no se lleva el primero, que esperaba sin red`() = runBlocking {
        val x = Despacho(s)
        val d = abierto()
        m.sinRed = true
        d.marca("dos", "draft", "sent")
        val j = launch(Dispatchers.IO) { d.marca("dos", "sent", "rejected", Duration.ofSeconds(30)) }
        withTimeout(20_000) { d.inicio.estado.first { d.estado("dos") == "rejected" } }
        assertTrue(d.noMarques("dos", "sent"))
        j.cancel()
        assertEquals("sent", d.estado("dos"))
        assertEquals("sent", otra().estado("dos"))
        m.sinRed = false
        assertTrue(d.casa.vaciaCola())
        assertEquals(listOf("dos draft sent"), marcas())
        assertEquals("sent", x.estados["dos"])
    }

    @Test fun `un 403 que no es del servidor no borra nada`() = runBlocking {
        Despacho(s)
        val d = abierto()
        d.fichas["uno"].refresca()
        listOf("home.get", "application.get").forEach { op ->
            s.responde["dossier/$op"] = { MockResponse.Builder().code(403).addHeader("Content-Type", "text/html").body("<h1>Entra en el wifi</h1>").build() }
        }
        assertFalse(d.inicio.refresca())
        assertFalse(d.fichas["uno"].refresca())
        assertEquals(Fallo.ServidorCaido, d.inicio.estado.value.fallo)
        val e = otra()
        assertEquals("interview", e.estado("uno"))
        assertEquals("interview", e.fichas["uno"].loGuardado()!!.estado)
    }

    @Test fun `con Dossier apagado se queda por mandar, y sin permiso no queda nada`() = runBlocking {
        val x = Despacho(s)
        val d = abierto()
        d.fichas["uno"].refresca()
        val normal = s.responde.toMap()
        listOf("home.get", "application.mark").forEach { op -> s.responde["dossier/$op"] = { mal(503, "unavailable") } }
        d.marca("uno", "interview", "offer")
        assertEquals("offer", d.estado("uno"))
        assertFalse(d.inicio.refresca())
        s.responde.putAll(normal)
        assertTrue(d.casa.vaciaCola())
        assertEquals("offer", x.estados["uno"])

        listOf("home.get", "application.get", "application.mark").forEach { op -> s.responde["dossier/$op"] = { mal(403, "forbidden") } }
        d.marca("uno", "offer", "accepted")
        assertTrue(d.rechazadas.value.isEmpty())
        assertFalse(d.inicio.refresca())
        assertEquals(Fallo.NoEsta, d.inicio.estado.value.fallo)
        val e = m.otraVez().dossier
        assertNull(e.inicio.loGuardado())
        assertNull(e.fichas["uno"].loGuardado())
    }

    @Test fun `el PDF se ve entero, no toca el disco y se puede dejar a medias`() = runBlocking {
        val d = abierto()
        val disco = m.almacen.ficheros.keys.toSet()
        val datos = "%PDF-1.7 de mentira".toByteArray()
        s.responde["dossier/application.pdf"] = {
            if (it.texto("doc") == "letter") mal(404, "not_found")
            else MockResponse.Builder().code(200).addHeader("Content-Type", "application/pdf").body(Buffer().write(datos)).build()
        }
        d.abrePdf("cmuno", "resume")
        assertArrayEquals(datos, d.pdf.value!!.datos)
        assertEquals(disco, m.almacen.ficheros.keys.toSet())
        d.abrePdf("cmuno", "letter")
        assertNull(d.pdf.value!!.datos)
        assertEquals(Fallo.NoEsta, d.pdf.value!!.fallo)

        val aqui = CountDownLatch(1)
        val sigue = CountDownLatch(1)
        s.responde["dossier/application.pdf"] = { aqui.countDown(); sigue.await(); mal(503, "unavailable") }
        val j = launch(Dispatchers.IO) { d.abrePdf("cmuno", "resume") }
        aqui.await()
        d.cierraPdf()
        withTimeout(20_000) { j.join() }
        assertNull(d.pdf.value)
        sigue.countDown()
    }

    @Test fun `al desvincular no queda nada`() = runBlocking {
        Despacho(s)
        val d = abierto()
        d.fichas["uno"].refresca()
        m.sinRed = true
        d.marca("uno", "interview", "offer")
        d.casa.desvincula()
        assertNull(d.inicio.estado.value.valor)
        assertNull(d.fichas["uno"].estado.value.valor)
        assertTrue(d.porMandar.value.isEmpty())
        assertTrue(m.almacen.ficheros.isEmpty())
    }
}
