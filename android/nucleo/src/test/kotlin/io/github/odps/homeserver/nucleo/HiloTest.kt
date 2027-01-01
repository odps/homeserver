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
        h.ponTope(h.ajustes.estado.value.valor!!.suyos, 0)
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
        sinEmpezar()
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

    /** Lo mismo con otro móvil y otro servidor: para probar varios casos seguidos. */
    private suspend fun aparte(que: suspend HiloTest.() -> Unit) = HiloTest().run { try { que() } finally { cierra() } }

    private fun sinEmpezar() {
        s.responde["hilo/settings.get"] = { bien(fixture("hilo/settings.get").replace("\"started\": true", "\"started\": false")) }
    }

    @Test fun `una puerta elegida sin red y dejada o borrada no se abre`() = runBlocking {
        for (quita in listOf<suspend Hilo.(String) -> Unit>({ deja(it) }, { borra(it) })) aparte {
            val h = ana()
            m.sinRed = true
            h.elige(OTRA)
            val nueva = h.ve.preparando.single()
            assertTrue(nueva.provisional)
            h.quita(nueva.id)
            assertEquals(emptyList<HiloMadriguera>(), h.ve.preparando)
            assertEquals(3, h.ve.puertas.filas.size) // su puerta vuelve
            m.sinRed = false
            assertTrue(h.hoy.refresca())
            assertEquals(emptyList<String>(), s.pedidos.map { it.op }.filter { it == "hilo/door.choose" || it.startsWith("hilo/burrow.p") || it == "hilo/burrow.delete" })
            assertEquals(emptySet<String>(), h.porMandar.value)
        }
    }

    @Test fun `lo que se hace con una elegida que ya pudo llegar sale con su id`() = runBlocking {
        for ((op, quita) in listOf<Pair<String, suspend Hilo.(String) -> Unit>>("burrow.pause" to { deja(it) }, "burrow.delete" to { borra(it) })) aparte {
            val h = ana()
            s.responde["hilo/door.choose"] = { mal(500, "internal") } // hecho o no, no se sabe
            h.elige(OTRA)
            assertFalse(h.noAbre(OTRA))
            s.responde.remove("hilo/door.choose")
            h.quita(OTRA)
            assertEquals(id(36), s.de("hilo/$op").single().texto("id"))
            assertEquals(id(36), h.idDeAhora(OTRA))
            assertEquals(1, s.de("hilo/door.choose").map { it.clave }.distinct().size)
            assertEquals(emptyList<Rechazada>(), h.rechazadas.value)
        }
    }

    @Test fun `la misma puerta elegida dos veces es una sola`() = runBlocking {
        // Sin contestar, y tras tantos fallos que ya no sale sola.
        for (fallos in listOf(1, 5)) aparte {
            val h = ana()
            s.responde["hilo/door.choose"] = { mal(500, "internal") } // hecho o no, no se sabe
            h.elige(OTRA)
            repeat(fallos - 1) { h.hoy.refresca() }
            assertEquals(fallos == 5, h.rechazadas.value.isNotEmpty())
            m.sinRed = true
            assertNull(h.elige(OTRA))
            h.deja(OTRA)
            s.responde.remove("hilo/door.choose")
            m.sinRed = false
            assertTrue(h.hoy.refresca())
            assertEquals(1, s.de("hilo/door.choose").map { it.clave }.distinct().size)
            assertEquals(id(36), s.de("hilo/burrow.pause").single().texto("id"))
            assertEquals(emptySet<String>(), h.porMandar.value)
        }
        aparte { // y si a la segunda contesta, se va a lo que se ha abierto
            val h = ana()
            s.responde["hilo/door.choose"] = { mal(500, "internal") }
            h.elige(LISTA)
            s.responde["hilo/door.choose"] = { p -> bien(fixture(p.op).replace(id(36), id(9))) }
            contesta("today.get", "today.get-leyendo")
            h.abrePuerta(LISTA)
            assertEquals(id(8), h.abierta.value!!.paso)
        }
    }

    @Test fun `una puerta ya elegida no se ofrece otra vez en su puente`() = runBlocking {
        s.responde["hilo/step.get"] = { bien(fixture(it.op).replace("\"bridge\": {", "\"bridge\": {\"door_id\": \"$OTRA\",")).takeIf { _ -> it.token in s.valen } }
        val h = ana()
        val puerta = OTRA
        m.sinRed = true
        h.elige(puerta)
        assertEquals(null to puerta, h.ficha(SEGUNDO).lectura!!.puente.run { this.puerta to madriguera })
        assertTrue(h.noAbre(puerta))
        assertEquals(puerta to null, h.ficha(SEGUNDO).lectura!!.puente.run { this.puerta to madriguera })
    }

    @Test fun `una puerta que no se pudo abrir se puede elegir otra vez`() = runBlocking {
        val h = ana()
        s.responde["hilo/door.choose"] = { mal(409, "conflict") }
        h.elige(OTRA)
        assertEquals("door.choose", h.rechazadas.value.single().op)
        assertEquals(3, h.ve.puertas.filas.size)
        s.responde.remove("hilo/door.choose")
        assertNotNull(h.elige(OTRA))
        assertEquals(emptyList<Rechazada>(), h.rechazadas.value)
    }

    @Test fun `seguir no da por empezada una que no se ha visto`() = runBlocking {
        for ((escritura, sale) in listOf("queued" to null, "writing" to null, "ready" to null, "none" to "hilo/step.write", "failed" to "hilo/step.write")) aparte {
            val h = ana()
            m.sinRed = true
            // Cerrada, que es como llega mientras no se acaba la de antes.
            h.sigue(SEGUNDO, HiloPaso(TERCERO, n = 3, estado = "closed", escritura = escritura))
            h.abre(TERCERO) // ni aunque lo pida la pantalla: su texto no está
            m.sinRed = false
            assertTrue(h.hoy.refresca()) // al volver la red, puede estar ya escrita
            assertEquals(escritura, listOfNotNull("hilo/step.finish", sale), s.pedidos.map { it.op }.filter { it.startsWith("hilo/step.") && it != "hilo/step.get" })
            if (sale != null) assertEquals(TERCERO, s.de(sale).single().texto("id"))
        }
    }

    @Test fun `abrir una fallida no la pone en la cola`() = runBlocking {
        val h = ana()
        s.responde["hilo/step.get"] = { bien(fixture("hilo/step.get").replace("\"state\": \"ready\"", "\"state\": \"failed\"")) }
        assertTrue(h.fichas[SEGUNDO].refresca())
        h.abre(SEGUNDO)
        assertEquals(emptyList<Pedido>(), s.de("hilo/step.open"))
        assertTrue(h.ficha(SEGUNDO).paso.fallido)
    }

    @Test fun `se puede seguir cuando la siguiente esta escrita, aunque llegue cerrada`() {
        fun f(estado: String, escritura: String) = HiloFicha(HiloPaso("a"), HiloMadriguera("m"), siguiente = HiloPaso("b", estado = estado, escritura = escritura))
        assertTrue(f("closed", "ready").seSigue && f("ready", "ready").seSigue)
        assertFalse(f("closed", "writing").seSigue || f("closed", "none").seSigue || f("x", "x").copy(siguiente = null).seSigue)
    }

    @Test fun `dejada, lo que ya se escribia se acaba`() {
        val f = HiloFicha(HiloPaso("a"), HiloMadriguera("m", estado = "paused"))
        assertFalse(f.dejado(HiloPaso("b", estado = "closed", escritura = "writing")))
        assertTrue(f.dejado(HiloPaso("b", estado = "open")) && f.dejado(HiloPaso("b", estado = "failed", escritura = "failed")))
        assertFalse(f.copy(madriguera = HiloMadriguera("m", estado = "open")).dejado(HiloPaso("b", estado = "open")))
    }

    @Test fun `un tope puesto sin red no pisa el que se puso despues en otro sitio`() = runBlocking {
        val h = ana()
        m.sinRed = true
        h.ponTope(h.ajustes.estado.value.valor!!.suyos, 3000)
        h.ponTope(h.ajustes.estado.value.valor!!.suyos, 5000)
        m.sinRed = false
        s.responde["hilo/settings.update"] = { bien("""{"error":{"code":"conflict","message":"Ha cambiado.","details":{"current":{"id":"${id(35)}","rev":90,"started":true,"monthly_cap_cents":0}}}}""").newBuilder().code(409).build() }
        assertTrue(h.hoy.refresca())
        assertEquals("31" to "5000", s.de("hilo/settings.update").single().run { texto("if_rev") to texto("monthly_cap_cents") })
        val no = h.rechazadas.value.single()
        assertEquals(0L to 5000L, h.choqueDe(no))
        assertEquals(4000L, h.ve.dinero.tope) // se ve lo del servidor

        s.responde.remove("hilo/settings.update")
        h.insiste(no)
        assertEquals("90" to "5000", s.de("hilo/settings.update").last().run { texto("if_rev") to texto("monthly_cap_cents") })
        assertEquals(emptyList<Rechazada>(), h.rechazadas.value)
    }

    @Test fun `empezar sin red no cambia el tope de quien ya empezo en otro sitio`() = runBlocking {
        contesta("today.get", "today.get-nueva")
        val h = m.unido().hilo
        assertTrue(h.hoy.refresca())
        m.sinRed = true
        h.empieza(10_000)
        m.sinRed = false // y en la web ya se ha empezado, con 40 €
        s.responde.remove("hilo/today.get")
        assertTrue(h.hoy.refresca())
        assertEquals(emptyList<Pedido>(), s.de("hilo/hilo.start"))
        assertEquals(HILO_YA_EMPEZADO, h.rechazadas.value.single().codigo)
        assertEquals(4000L, h.ve.dinero.tope)
    }

    @Test fun `empezar que salio y no llego no pisa el tope puesto despues en otro sitio`() = runBlocking {
        contesta("today.get", "today.get-nueva")
        val h = m.unido().hilo
        assertTrue(h.hoy.refresca())
        sinEmpezar()
        s.responde["hilo/hilo.start"] = { mal(500, "internal") }
        h.empieza(10_000)
        assertEquals(1, s.de("hilo/hilo.start").size)
        s.responde.clear() // se ha empezado en la web, con 40 €
        h.hoy.refresca()
        assertEquals(1, s.de("hilo/hilo.start").size)
        assertEquals(HILO_YA_EMPEZADO, h.rechazadas.value.single().codigo)
        assertEquals(4000L, h.ve.dinero.tope)
    }

    @Test fun `empezar que se quedo a medias se repite con su clave`() = runBlocking {
        contesta("today.get", "today.get-nueva")
        val h = m.unido().hilo
        assertTrue(h.hoy.refresca())
        sinEmpezar()
        s.responde["hilo/hilo.start"] = { mal(500, "internal") }
        h.empieza(4000)
        s.responde.remove("hilo/hilo.start")
        s.responde.remove("hilo/settings.get") // sí que llegó
        h.hoy.refresca()
        assertTrue(s.de("hilo/hilo.start").size > 1)
        assertEquals(1, s.de("hilo/hilo.start").map { it.clave }.distinct().size)
        assertEquals(emptyList<Rechazada>(), h.rechazadas.value)
    }

    @Test fun `las lecturas de una madriguera borrada no se quedan en el movil`() = runBlocking {
        val h = ana()
        assertEquals(setOf(SEGUNDO), h.fichas.guardadas())
        m.sinRed = true
        h.borra(MADRIGUERA)
        assertEquals(emptySet<String>(), h.fichas.guardadas()) // ya, sin esperar a la red
        assertNull(h.fichas[SEGUNDO].estado.value.valor)

        aparte { // y si se borra en la web
            val otro = ana()
            assertEquals(setOf(SEGUNDO), otro.fichas.guardadas())
            s.responde["hilo/burrow.list"] = { bien("""{"items":[]}""") }
            assertTrue(otro.mapa.refresca())
            assertEquals(emptySet<String>(), otro.fichas.guardadas())
            assertEquals(Fallo.NoEsta, otro.fichas[SEGUNDO].estado.value.fallo)
            assertNull(m.otraVez().hilo.fichas[SEGUNDO].loGuardado())
        }
    }

    @Test fun `con el mapa a medias no se tira ninguna lectura`() = runBlocking {
        val h = ana()
        s.responde["hilo/burrow.list"] = { bien("""{"items":[{"id":"b2","state":"open"}],"next_cursor":"x"}""") }
        assertTrue(h.mapa.refresca())
        assertEquals(setOf(SEGUNDO), h.fichas.guardadas())
    }

    @Test fun `con el tope alcanzado se sigue mirando lo que ya esta en marcha`() {
        fun hoy(d: HiloDinero, paso: String? = null, camino: String? = null, busqueda: String = "none") = HiloHoy(
            empezado = true, dinero = d, puertas = HiloPuertas(busqueda = busqueda),
            lectura = paso?.let { HiloSitio(HiloPaso("p", estado = it, escritura = it), HiloMadriguera("m", estado = "open")) },
            preparando = listOfNotNull(camino?.let { HiloMadriguera("n", estado = "open", camino = it) }),
        )
        val parada = HiloDinero(4000, 3830, true) // quedan 1,70 €: no llega para otra lectura, y sí para un camino y unas puertas
        val seca = HiloDinero(4000, 4000, true)
        for (d in listOf(parada, seca)) {
            for (v in listOf(hoy(d, paso = "writing"), hoy(d, camino = "writing"), hoy(d, busqueda = "writing"))) assertTrue(v.seEspera && !v.parado)
            assertTrue(hoy(d, paso = "queued").parado)
            assertFalse(hoy(d, camino = "failed").seEspera)
        }
        assertTrue(hoy(parada, paso = "queued").seEspera) // puede ser una a medias, y esa se acaba
        assertFalse(hoy(seca, paso = "queued").seEspera)
        for (v in listOf(hoy(parada, camino = "queued"), hoy(parada, busqueda = "queued"))) assertTrue(v.seEspera && !v.parado)
        for (v in listOf(hoy(seca, camino = "queued"), hoy(seca, busqueda = "queued"))) assertTrue(!v.seEspera && v.parado)
        assertFalse(hoy(parada, camino = "failed").parado) // queda para probar otra vez
        assertTrue(hoy(HiloDinero(4000, 3980, true), camino = "failed").parado)
        assertTrue(HiloDinero(4000, 1240).paraAbrir)
        assertFalse(HiloDinero(4000, 3800).paraAbrir) // 2,00 €: la lectura sola cabría, y con su camino no
    }

    @Test fun `la puerta que se abre no depende de la pantalla que lo pidio`() = runBlocking {
        val h = ana()
        contesta("today.get", "today.get-leyendo")
        s.responde["hilo/door.choose"] = { p ->
            assertEquals(LISTA, h.abriendo.value)
            bien(fixture(p.op).replace(id(36), id(9)))
        }
        h.abrePuerta(LISTA)
        assertNull(h.abriendo.value)
        assertEquals(id(8), h.abierta.value!!.paso)
        h.recoge()
        assertNull(h.abierta.value)
        assertEquals(emptyList<Pedido>(), s.de("hilo/step.open")) // se apunta al enseñarla
        // Sin escribir no hay a qué ir.
        m.sinRed = true
        h.abrePuerta(OTRA)
        assertNull(h.abierta.value!!.paso)
    }
}
