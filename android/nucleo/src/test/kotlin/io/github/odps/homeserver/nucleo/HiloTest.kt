package io.github.odps.homeserver.nucleo

import java.time.Instant
import kotlinx.coroutines.runBlocking
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

private fun id(n: Int) = "019b5a60-0000-7000-8000-%012d".format(n)

// Los de los ejemplos: la madriguera de ana, sus tres primeros pasos, su repaso y sus puertas.
private val MADRIGUERA = id(4)
private val PRIMERO = id(2)
private val SEGUNDO = id(3)
private val TERCERO = id(28)
private val REPASO = id(1)
private val LISTA = id(5)
private val OTRA = id(6)

class HiloTest {
    private val s = Servidor()
    private val m = Movil(s).also { it.reloj.ahora = Instant.parse("2026-11-09T11:00:00Z") }

    @After fun cierra() = s.close()

    private val Hilo.ve get() = hoy.estado.value.valor!!
    private val Hilo.suMapa get() = mapa.estado.value.valor!!
    private fun Hilo.ficha(id: String) = fichas[id].estado.value.valor!!
    private fun Hilo.paso(id: String) = suMapa.filas.single().pasos.single { it.id == id }

    /** Lo de ana, ya bajado. */
    private suspend fun ana(): Hilo = m.unido().hilo.also {
        assertTrue(it.hoy.refresca())
        it.prepara()
        assertTrue(it.mapa.refresca())
        assertTrue(it.ajustes.refresca())
    }

    private fun contesta(op: String, ejemplo: String) {
        s.responde["hilo/$op"] = { p -> if (p.token in s.valen) bien(fixture("hilo/$ejemplo")) else null }
    }

    private suspend fun Hilo.hoyDe(quien: String): HiloHoy {
        contesta("today.get", "today.get-$quien")
        assertTrue(hoy.refresca())
        return ve
    }

    @Test fun `entiende lo que da el servidor`() = runBlocking {
        val h = ana()
        val v = h.ve
        assertTrue(v.empezado && v.leida)
        assertEquals(SEGUNDO to 2, v.lectura!!.paso.id to v.lectura.paso.n)
        assertTrue(v.lectura.paso.lista && !v.lectura.paso.abierta)
        assertEquals("¿Qué es el tiempo?", v.lectura.madriguera.grande)
        assertEquals(listOf(true, false, false), v.puertas.filas.map { it.lista })
        assertTrue(v.puertas.sePuedenPedir && !v.puertas.buscando && !v.llenas)
        assertEquals(HiloDinero(4000, 1240), v.dinero)
        assertEquals(PRIMERO, v.repaso!!.paso)

        val l = h.ficha(SEGUNDO).lectura!!
        assertEquals("El Sol te da el día, no la hora", l.titulo)
        assertEquals(1, l.previa.buena)
        assertTrue(l.apartados.size > 2 && l.apartados.all { a -> a.titulo.isNotEmpty() && a.parrafos.all { it.texto.isNotEmpty() } })
        assertTrue(l.objecion.parrafos.isNotEmpty() && l.prueba.isNotEmpty() && l.palabras.isNotEmpty() && l.antes.isNotEmpty())
        assertTrue(l.fuentes.any { it.contraste } && l.fuentes.any { !it.contraste } && l.contrastada)
        assertEquals(TERCERO, h.ficha(SEGUNDO).siguiente!!.id)

        assertEquals(listOf("read", "ready", "closed"), h.suMapa.filas.single().pasos.take(3).map { it.estado })
        assertEquals(listOf(2), h.paso(TERCERO).antes)
        assertEquals(SEGUNDO, h.suMapa.filas.single().siguiente!!.id)
        assertEquals(3, h.suMapa.ideas)
        assertEquals(4000L, h.ajustes.estado.value.valor!!.suyos.anterior)
    }

    @Test fun `entiende cada manera de estar hoy`() = runBlocking {
        val h = m.unido().hilo
        assertFalse(h.hoyDe("nueva").empezado)
        assertTrue(h.hoyDe("leyendo").run { !lectura!!.paso.abierta && otras.single().paso.abierta })
        assertTrue(h.hoyDe("escribiendo").lectura!!.paso.seEscribe)
        assertTrue(h.hoyDe("tope").run { dinero.alcanzado && manda == HiloManda.ESPERAR && !lectura!!.paso.seEscribe })
        assertEquals("writing", h.hoyDe("camino").preparando.single().camino)
        assertTrue(h.hoyDe("puerta").puertas.filas.first().lista)
        assertEquals(3, h.hoyDe("elegir").puertas.filas.size)
        val como = listOf(
            "leyendo" to HiloManda.LEER, "escribiendo" to HiloManda.ESPERAR, "fallo" to HiloManda.FALLO, "pedir" to HiloManda.PEDIR, "camino" to HiloManda.CAMINO, "sincamino" to HiloManda.SIN_CAMINO,
            "puerta" to HiloManda.PUERTA, "elegir" to HiloManda.ELEGIR, "buscando" to HiloManda.BUSCANDO, "sinpuertas" to HiloManda.SIN_PUERTAS, "nada" to HiloManda.NADA,
        )
        assertEquals(como, como.map { (quien, _) -> quien to h.hoyDe(quien).manda })
    }

    @Test fun `la de hoy se lee sin red una vez bajada`() = runBlocking {
        s.responde["hub/home.get"] = { p -> bien(fixture(p.op).replaceFirst("\"id\": \"dossier\"", "\"id\": \"hilo\"")).takeIf { p.token in s.valen } }
        assertTrue(m.unido().preparaDia())
        assertEquals(1, s.de("hilo/step.get").size) // sin abrir la app
        m.sinRed = true
        val h = m.otraVez().hilo
        assertNotNull(h.hoy.loGuardado())
        assertFalse(h.fichas[SEGUNDO].refresca())
        assertEquals("El Sol te da el día, no la hora", h.ficha(SEGUNDO).lectura!!.titulo)
        assertEquals(Fallo.SinRed, h.fichas[SEGUNDO].estado.value.fallo)
    }

    @Test fun `sin red se acaba una y se sigue por donde toca`() = runBlocking {
        ana()
        m.sinRed = true
        val h = m.otraVez().hilo
        listOf(h.hoy, h.mapa, h.fichas[SEGUNDO]).forEach { it.loGuardado() }
        h.abre(SEGUNDO)
        assertTrue(h.ve.lectura!!.paso.abierta)
        h.acaba(SEGUNDO, HiloOpinion.PERDIDA)
        h.acaba(SEGUNDO, HiloOpinion.GUSTO) // se lo piensa mejor
        assertEquals(TERCERO to "open", h.ve.lectura!!.paso.run { id to estado })
        assertTrue(h.ficha(SEGUNDO).paso.leido)
        assertEquals("liked", h.paso(SEGUNDO).opinion)
        assertEquals("open" to emptyList<Int>(), h.paso(TERCERO).run { estado to antes })
        assertEquals(6, h.suMapa.ideas)

        m.sinRed = false
        contesta("today.get", "today.get-pedir")
        assertTrue(h.hoy.refresca())
        assertEquals(listOf("hilo/step.open", "hilo/step.finish"), s.pedidos.filter { it.op == "hilo/step.open" || it.op == "hilo/step.finish" }.map { it.op })
        assertEquals("liked", s.de("hilo/step.finish").single().texto("opinion"))
        assertEquals(emptySet<String>(), h.porMandar.value)
        assertTrue(h.ficha(SEGUNDO).paso.leido)
    }

    @Test fun `leida una, la que esperaba a otra mas sigue cerrada`() {
        val pasos = listOf(HiloPaso("a", n = 1, estado = "ready", escritura = "ready"), HiloPaso("b", n = 2, estado = "closed", escritura = "ready", antes = listOf(1)), HiloPaso("c", n = 3, estado = "closed", antes = listOf(1, 2)))
        val v = HiloMadriguera("m", estado = "open", pasos = pasos).conPaso("a") { it.acabado(null) }
        assertEquals(listOf("read", "ready", "closed"), v.pasos.map { it.estado })
        assertEquals(listOf(2), v.pasos[2].antes)
        val fin = v.conPaso("b") { it.acabado(null) }.also { assertTrue(it.abierta) }.conPaso("c") { it.acabado("known") }
        assertTrue(fin.entera)
        assertNull(fin.siguiente)
    }

    @Test fun `contestar y elegir se ven al momento`() = runBlocking {
        val h = ana()
        m.sinRed = true
        h.contesta(REPASO, true)
        assertNull(h.ve.repaso)
        assertNull(h.elige(OTRA))
        assertEquals("¿Por qué el queso huele a pies?" to "queued", h.ve.preparando.single().run { pregunta to camino })
        assertEquals(2, h.ve.puertas.filas.size)
        h.ponTope(id(35), 0)
        assertTrue(h.ve.dinero.alcanzado)
        assertEquals(0L to 4000L, h.ajustes.estado.value.valor!!.run { dinero.tope to suyos.anterior })

        m.sinRed = false
        contesta("today.get", "today.get-camino")
        s.responde["hilo/settings.get"] = { mal(503, "unavailable") }
        assertTrue(h.hoy.refresca())
        assertEquals("true", s.de("hilo/review.answer").single().texto("remembered"))
        assertEquals(listOf("0"), s.de("hilo/settings.update").map { it.texto("monthly_cap_cents") })
        assertEquals(2500L, h.ajustes.estado.value.valor!!.dinero.tope) // manda lo que contesta él
        assertEquals(1, h.ve.preparando.size)
    }

    @Test fun `de una puerta escrita sale su madriguera, y ya no se ofrece`() = runBlocking {
        val h = ana()
        s.responde["hilo/today.get"] = { mal(503, "unavailable") }
        val nueva = h.elige(LISTA)!!
        assertEquals("ready" to "open", nueva.camino to nueva.estado)
        assertTrue(h.ve.puertas.filas.none { it.id == LISTA })
        assertEquals(emptyList<HiloMadriguera>(), h.ve.preparando) // la trae la próxima vez, con su paso
        assertEquals(SEGUNDO, h.ve.lectura!!.paso.id)
    }

    @Test fun `dejar, volver y borrar`() = runBlocking {
        val h = ana()
        m.sinRed = true
        h.deja(MADRIGUERA)
        assertNull(h.ve.lectura)
        assertTrue(h.suMapa.filas.single().dejada && h.ficha(SEGUNDO).madriguera.dejada)
        h.vuelve(MADRIGUERA)
        assertTrue(h.suMapa.filas.single().abierta)
        h.borra(MADRIGUERA)
        assertEquals(emptyList<HiloMadriguera>(), h.suMapa.filas)
        m.sinRed = false
        s.responde["hilo/burrow.list"] = { bien("""{"items":[]}""") }
        assertTrue(h.mapa.refresca())
        assertEquals(1, s.de("hilo/burrow.delete").size)
        assertEquals(emptyList<HiloMadriguera>(), h.suMapa.filas)
    }

    @Test fun `lo que no quiere el servidor`() = runBlocking {
        val h = ana()
        s.responde["hilo/step.open"] = { mal(409, "conflict") }
        s.responde["hilo/review.answer"] = { mal(409, "conflict") }
        s.responde["hilo/burrow.pause"] = { mal(404, "not_found") }
        h.abre(SEGUNDO)
        h.contesta(REPASO, false)
        h.deja(MADRIGUERA)
        assertEquals(emptyList<Rechazada>(), h.rechazadas.value) // no hay nada que contar
        s.responde["hilo/step.finish"] = { bien(fixture("hilo/step.finish-cerrada")).newBuilder().code(409).build() }
        h.acaba(SEGUNDO)
        assertEquals("Este paso necesita algo que aún no has leído.", h.rechazadas.value.single().motivo)
        assertTrue(h.paso(SEGUNDO).lista) // vuelve a como estaba
    }

    @Test fun `las puertas que se pidieron ayer no se cambian hoy`() = runBlocking {
        val h = ana()
        m.sinRed = true
        h.otrasPuertas()
        assertTrue(h.ve.puertas.buscando && h.ve.puertas.filas.isEmpty())
        m.reloj.ahora = Instant.parse("2026-11-10T08:00:00Z")
        m.sinRed = false
        s.responde["hilo/door.refresh"] = { bien(fixture("hilo/door.refresh-ayer")).newBuilder().code(409).build() }
        assertTrue(h.hoy.refresca())
        assertEquals("2026-11-09", s.de("hilo/door.refresh").single().texto("day"))
        assertEquals(emptyList<Rechazada>(), h.rechazadas.value)
        assertEquals(3, h.ve.puertas.filas.size)
    }

    @Test fun `empezar`() = runBlocking {
        contesta("today.get", "today.get-nueva")
        val h = m.unido().hilo
        assertTrue(h.hoy.refresca())
        s.responde["hilo/today.get"] = { mal(503, "unavailable") }
        h.empieza(4000)
        assertEquals("4000", s.de("hilo/hilo.start").single().texto("monthly_cap_cents"))
        assertTrue(h.ve.empezado && h.ve.puertas.buscando)
    }

    @Test fun `el mapa sigue por donde iba`() = runBlocking {
        s.responde["hilo/burrow.list"] = { p ->
            if (p.token !in s.valen) null
            else if (p.texto("cursor") == null) bien("""{"items":[{"id":"b2","state":"open"}],"next_cursor":"x"}""") else bien("""{"items":[{"id":"b1","state":"done"}]}""")
        }
        val h = m.unido().hilo
        assertTrue(h.mapa.refresca())
        assertTrue(h.suMapa.hayMas)
        assertTrue(h.mas())
        assertEquals(listOf("b2", "b1") to false, h.suMapa.filas.map { it.id } to h.suMapa.hayMas)
    }
}
