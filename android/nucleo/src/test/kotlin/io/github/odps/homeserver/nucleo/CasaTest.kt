package io.github.odps.homeserver.nucleo

import java.time.Duration
import java.time.Instant
import java.time.LocalDate
import java.util.concurrent.CountDownLatch
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.cancelAndJoin
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.launch
import kotlinx.coroutines.runBlocking
import kotlinx.coroutines.withContext
import kotlinx.coroutines.withTimeout
import kotlinx.serialization.json.JsonArray
import mockwebserver3.MockResponse
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

private const val CALDERA = "019b5a60-0000-7000-8000-000000000001"
private const val REGAR = "019b5a60-0000-7000-8000-000000000003"
private val HOY = LocalDate.parse("2026-11-09")

private const val CHOCA = """{"error":{"code":"conflict","message":"Ya hay otra lectura de ese día.","details":{"current":"""

/** Las tareas y los contadores de verdad, en pequeño: la misma clave no se hace dos veces. */
private class Portero(private val s: Servidor) {
    var hay = json.decodeFromString(CasaHoy.serializer(), fixture("casa/today.get"))
    val historial = mutableListOf<Pair<String, LocalDate>>()
    val lecturas = LinkedHashMap<Pair<String, LocalDate>, Double>()
    private val claves = HashMap<String, Pair<String, String>>()
    @Volatile var choques = 0
    @Volatile var sePierde: (Pedido) -> Boolean = { false }

    init {
        listOf("today.get", "task.done", "reading.set").forEach { op ->
            s.responde["casa/$op"] = { p -> if (p.token !in s.valen) null else synchronized(this) { contesta(p) } }
        }
    }

    private fun contesta(p: Pedido): MockResponse {
        if (p.op == "casa/today.get") return bien(json.encodeToString(CasaHoy.serializer(), hay))
        val cuerpo = p.op + p.cuerpo
        val antes = claves[p.clave!!]
        val r = when {
            antes == null -> haz(p).also { claves[p.clave] = cuerpo to it }
            antes.first == cuerpo -> antes.second
            else -> return mal(422, "idempotency_key_reused").also { choques++ }
        }
        return if (sePierde(p)) MockResponse.Builder().code(502).body("<h1>502</h1>").build() else if (r.startsWith(CHOCA)) MockResponse.Builder().code(409).addHeader("Content-Type", "application/json").body(r).build() else bien(r)
    }

    private fun haz(p: Pedido): String {
        val dia = LocalDate.parse(p.texto("day"))
        if (p.op == "casa/task.done") {
            val t = hay.tareas.find { it.id == p.texto("id") } ?: return "{}"
            historial += t.id to dia
            val ultima = maxOf(dia, t.ultima ?: dia)
            val queda = t.copy(rev = t.rev + 1, ultima = ultima, toca = ultima.plusDays(100))
            hay = hay.copy(tareas = hay.tareas.map { if (it.id == t.id) queda else it }.sortedBy { it.toca })
            return """{"task":${json.encodeToString(CasaTarea.serializer(), queda)}}"""
        }
        val cual = p.texto("meter")!!
        val valor = p.texto("value")!!.toDouble()
        val hayYa = lecturas[cual to dia]
        val vistas = (p.cuerpo["seen"] as? JsonArray)?.map { "$it".toDouble() }
        if (vistas != null && hayYa != null && hayYa != valor && hayYa !in vistas) return CHOCA + """{"day":"$dia","value":$hayYa}}}}"""
        lecturas[cual to dia] = p.texto("value")!!.toDouble()
        val suyas = lecturas.filterKeys { it.first == cual }.entries.sortedBy { it.key.second }
        val antes = hay.contadores.first { it.id == cual }
        val c = antes.copy(ultima = suyas.last().let { CasaLectura(it.key.second, it.value) }, gasto = null, lecturas = suyas.map { CasaLectura(it.key.second, it.value) }.takeIf { antes.lecturas != null })
        hay = hay.copy(contadores = hay.contadores.map { if (it.id == cual) c else it })
        return """{"meter":${json.encodeToString(CasaContador.serializer(), c)}}"""
    }
}

class CasaTest {
    private val s = Servidor()
    private val m = Movil(s)

    @After fun cierra() = s.close()

    private fun lee(caso: String) = json.decodeFromString(CasaHoy.serializer(), fixture("casa/$caso"))
    private val Casa.ve get() = hoy.estado.value.valor!!
    private fun Casa.tarea(id: String) = ve.tareas.single { it.id == id }
    private fun Casa.contador(id: String) = ve.contadores.single { it.id == id }
    private suspend fun abierta(m: Movil = this.m): Casa = m.otraVez().casa.also { it.hoy.loGuardado() }
    private suspend fun bajada(): Casa = m.unido().casa.also {
        assertTrue(it.hoy.refresca())
        s.pedidos.clear()
    }

    private suspend fun Casa.yaHecha(id: String, dia: LocalDate = HOY) = hecha(id, dia, Duration.ZERO)

    @Test fun `el precio de ahora y el tramo salen de lo guardado, segun la hora`() {
        val d = lee("today.get").dia(HOY)!!
        fun a(hora: String) = Instant.parse("2026-11-09T$hora:00Z") // en Madrid, una más
        assertEquals(.172 to CasaNivel.MEDIA, d.enCurso(Instant.parse("2026-11-08T23:59:00Z"))!!.let { it.precio to it.nivel })
        assertEquals(CasaNivel.CARA, d.enCurso(a("09:59"))!!.nivel)
        assertEquals("2026-11-09T12:00:00Z" to 3, d.tramo(a("08:00"))!!.let { "${it.desde}" to it.horas })
        assertEquals("2026-11-09T12:00:00Z", "${d.tramo(a("12:59"))!!.desde}") // ha empezado, y su primera hora no ha acabado
        assertEquals("2026-11-09T13:00:00Z", "${d.tramo(a("13:00"))!!.desde}")
        assertEquals(1, d.tramo(a("21:30"))!!.horas)
        // El de 2 horas lo calcula el móvil.
        assertEquals(CasaTramo(a("13:00"), a("15:00"), .113), d.deDosHoras(a("08:00"))!!.let { it.copy(precio = Math.round(it.precio * 1000) / 1000.0) })
        assertEquals(a("14:00"), d.deDosHoras(a("14:20"))!!.desde)
        assertEquals(a("21:00"), d.deDosHoras(a("21:59"))!!.desde)
        assertNull(d.deDosHoras(a("22:00")))
        assertEquals(3, d.horasDe(d.mejores[0]).size)
    }

    @Test fun `pasada la medianoche, el manana guardado ya es hoy, y se sabe que falta`() {
        val v = lee("today.get")
        fun falta(t: String) = v.falta(Instant.parse(t))
        assertNull(falta("2026-11-09T22:59:00Z"))
        assertNull(falta("2026-11-09T23:00:00Z")) // las 0 del 10 en Madrid
        assertNull(falta("2026-11-10T19:29:00Z"))
        assertEquals(LocalDate.parse("2026-11-11"), falta("2026-11-10T19:30:00Z"))
        assertEquals(LocalDate.parse("2026-11-11"), falta("2026-11-10T23:00:00Z"))
        assertEquals(HOY, lee("today.get-vacio").falta(Instant.parse("2026-11-09T21:00:00Z")))
    }

    @Test fun `el dia que se atrasa la hora tiene 25, y el precio puede ser negativo`() {
        val v = lee("today.get-25-horas")
        val d = v.dias.single()
        assertEquals(25, d.horas.size)
        assertTrue(d.horas[0].precio < 0)
        assertEquals(listOf(2, 2), d.horas.map { it.desde.atZone(CasaZona).hour }.filter { it == 2 })
        assertEquals(.11, d.enCurso(Instant.parse("2026-10-25T00:30:00Z"))!!.precio, 0.0)
        assertEquals(.1, d.enCurso(Instant.parse("2026-10-25T01:30:00Z"))!!.precio, 0.0)
        assertEquals(Instant.parse("2026-10-25T11:00:00Z"), d.deDosHoras(Instant.parse("2026-10-24T22:00:00Z"))!!.desde)
    }

    @Test fun `como va una tarea`() {
        val t = lee("today.get").tareas
        assertEquals(listOf(-10L, 0L, 2L, 112L), t.map { it.faltan(HOY) })
        assertEquals(listOf(false, false, false, true), t.map { it.alDia(HOY) })
        assertTrue(t[2].alDia(HOY.minusDays(2)))
        val luz = lee("today.get").contadores[0]
        assertEquals(12555.6, luz.deEseDia(HOY)!!.valor, 0.0)
        assertNull(luz.deEseDia(HOY.minusDays(1)))
        assertEquals(12345.6, luz.noCuadra(HOY, 12.0)!!.valor, 0.0) // con la de antes, que la de hoy es la que se cambia
        assertEquals(12555.6, luz.noCuadra(HOY.minusDays(1), 99999.0)!!.valor, 0.0) // más que la siguiente
        assertNull(luz.noCuadra(HOY.minusDays(1), 12400.0))
        assertNull(lee("today.get-vacio").contadores[0].noCuadra(HOY, 0.0))
    }

    @Test fun `las respuestas de verdad quedan puestas`() = runBlocking {
        val c = bajada()
        // Lo de ahora del servidor de mentira no cambia: así se ve lo que contesta cada una.
        assertEquals(LocalDate.parse("2027-11-08"), c.yaHecha(CALDERA, HOY.minusDays(1))!!.toca)
        assertEquals("""{"id":"$CALDERA","day":"2026-11-08"}""", s.de("casa/task.done").single().cuerpo.toString())
        c.apunta("electricity", HOY, 12555.6)
        assertEquals("""{"meter":"electricity","day":"2026-11-09","value":12555.6,"seen":[]}""", s.de("casa/reading.set").single().cuerpo.toString())
        assertTrue(c.porMandar.value.isEmpty() && c.rechazadas.value.isEmpty())
        // Sin volver a pedir, lo contestado ya está en lo guardado.
        s.responde["casa/today.get"] = { mal(503, "unavailable") }
        c.apunta("electricity", LocalDate.parse("2026-10-10"), 12345.6)
        c.yaHecha(CALDERA, HOY.minusDays(1))
        val d = abierta()
        assertEquals(CALDERA, d.ve.tareas.last().id)
        assertEquals(7.0, d.contador("electricity").gasto!!.alDia, 0.0)
        assertEquals(98.765, d.contador("gas").ultima!!.valor, 0.0)
    }

    @Test fun `sin red se ve, aguanta cerrar la app y sale solo, una vez`() = runBlocking {
        val p = Portero(s)
        bajada()
        m.sinRed = true
        val c = abierta()
        assertFalse(c.hoy.refresca())
        assertEquals(Fallo.SinRed, c.hoy.estado.value.fallo)
        assertEquals(4, c.ve.tareas.size)
        assertNull(c.yaHecha(CALDERA))
        c.apunta("water", HOY.minusDays(1), 320.0)
        c.apunta("water", HOY, 3215.0)
        c.apunta("water", HOY, 321.5) // el mismo día, corregida: es una
        c.apunta("gas", LocalDate.parse("2026-10-01"), 90.0) // de antes: no es la última
        val d = abierta()
        assertEquals(setOf(CALDERA, "water", "gas"), d.porMandar.value)
        assertEquals(LocalDate.parse("2026-10-30"), d.tarea(CALDERA).toca) // la próxima la dice el servidor
        assertEquals(CasaLectura(HOY, 321.5), d.contador("water").ultima)
        assertEquals(98.765, d.contador("gas").ultima!!.valor, 0.0)
        m.sinRed = false
        m.reloj.ahora = m.reloj.ahora.plus(Duration.ofDays(2)) // el día es el de entonces
        assertTrue(d.hoy.refresca())
        assertTrue(d.casa.vaciaCola())
        assertEquals(listOf(CALDERA to HOY), p.historial)
        assertEquals(listOf(320.0, 321.5, 90.0), p.lecturas.values.toList())
        assertTrue(d.porMandar.value.isEmpty())
        assertEquals(p.hay, d.ve)
        assertEquals(p.hay, abierta().ve)
    }

    @Test fun `una lectura que ya habia no se pisa sin decirlo`() = runBlocking {
        val p = Portero(s)
        val c = bajada()
        p.lecturas["water" to HOY] = 300.0 // desde la web, y aquí no se sabe
        c.apunta("water", HOY, 321.5)
        assertEquals(300.0, p.lecturas["water" to HOY]!!, 0.0)
        val r = abierta().rechazadas.value.single()
        assertEquals(CasaLectura(HOY, 300.0) to CasaLectura(HOY, 321.5), c.laQueHay(r) to c.lectura(r))
        p.lecturas["water" to HOY] = 301.0 // y mientras se pregunta, otra vez
        c.sustituye(r)
        assertEquals(301.0, c.laQueHay(c.rechazadas.value.single())!!.valor, 0.0)
        c.sustituye(c.rechazadas.value.single())
        assertTrue(c.rechazadas.value.isEmpty())
        assertEquals(321.5, p.lecturas["water" to HOY]!!, 0.0)
        // La que se ve se pierde solo si se dice, y las de uno mismo no chocan aunque se pierda la respuesta.
        p.sePierde = { true }
        c.apunta("water", HOY, 322.0, vista = 321.5)
        c.apunta("water", HOY, 323.0)
        p.sePierde = { false }
        val d = abierta()
        assertEquals(323.0, d.contador("water").deEseDia(HOY)!!.valor, 0.0)
        assertTrue(d.casa.vaciaCola())
        assertTrue(d.rechazadas.value.isEmpty())
        assertEquals(323.0, p.lecturas["water" to HOY]!!, 0.0)
    }

    @Test fun `a un servidor anterior no se le dice lo que se ha visto`() = runBlocking {
        val p = Portero(s)
        p.hay = p.hay.copy(contadores = p.hay.contadores.map { it.copy(lecturas = null) })
        val c = bajada()
        assertEquals(12555.6, c.contador("electricity").deEseDia(HOY)!!.valor, 0.0)
        c.apunta("electricity", HOY, 12556.0, vista = 12555.6)
        assertEquals("""{"meter":"electricity","day":"2026-11-09","value":12556.0}""", s.de("casa/reading.set").single().cuerpo.toString())
        assertNull(c.contador("electricity").lecturas)
    }

    @Test fun `con la respuesta perdida se repite con la misma clave`() = runBlocking {
        val p = Portero(s)
        val c = bajada()
        p.sePierde = { true }
        c.yaHecha(REGAR)
        c.apunta("electricity", HOY.plusDays(1), 12600.0)
        assertEquals(setOf(REGAR, "electricity"), c.porMandar.value)
        p.sePierde = { false }
        val d = abierta()
        assertTrue(d.casa.vaciaCola())
        assertEquals(listOf(REGAR to HOY), p.historial)
        assertEquals(1, s.de("casa/task.done").distinctBy { it.clave }.size)
        assertEquals(0, p.choques)
        assertTrue(d.hoy.refresca())
        assertEquals(p.hay, d.ve)
    }

    @Test fun `un hecho se puede deshacer mientras espera, y si la app se cierra sale`() = runBlocking {
        val p = Portero(s)
        val c = bajada()
        withContext(Dispatchers.IO) {
            suspend fun apunta() = launch { c.hecha(REGAR, HOY, Duration.ofSeconds(50)) }
                .also { withTimeout(20_000) { c.porMandar.first { REGAR in it } } }
            val j = apunta()
            assertFalse(c.casa.vaciaCola())
            assertTrue(c.noHecha(REGAR))
            assertTrue(c.porMandar.value.isEmpty())
            assertFalse(c.noHecha(REGAR))
            j.cancelAndJoin()
            apunta().cancelAndJoin()
        }
        assertTrue(p.historial.isEmpty())
        m.reloj.ahora = m.reloj.ahora.plusSeconds(50)
        assertTrue(abierta().casa.vaciaCola())
        assertEquals(listOf(REGAR to HOY), p.historial)
    }

    @Test fun `una tarea borrada en otro sitio se va sin decir nada`() = runBlocking {
        val p = Portero(s)
        val c = bajada()
        p.hay = p.hay.copy(tareas = p.hay.tareas.filter { it.id != REGAR })
        assertNull(c.yaHecha(REGAR))
        assertEquals(3, c.ve.tareas.size)
        assertTrue(c.rechazadas.value.isEmpty() && c.porMandar.value.isEmpty())
        assertEquals(3, abierta().ve.tareas.size)
    }

    @Test fun `una respuesta que no se entiende ni rompe nada ni se repite`() = runBlocking {
        Portero(s)
        val c = bajada()
        s.responde["casa/task.done"] = { bien("""{"task":{"id":"$REGAR","due":"pronto"}}""") }
        s.responde["casa/reading.set"] = { bien("""{"meter":{"meter":"gas"}}""") }
        assertNull(c.yaHecha(REGAR))
        c.apunta("gas", HOY, 100.5)
        assertTrue(c.porMandar.value.isEmpty() && c.rechazadas.value.isEmpty())
        assertEquals(1 to 1, s.de("casa/task.done").size to s.de("casa/reading.set").size)
        assertEquals(4, c.ve.tareas.size)
    }

    @Test fun `un rechazo se queda a la vista y no se ve puesto, y se corrige`() = runBlocking {
        val p = Portero(s)
        val c = bajada()
        val deVerdad = s.responde.getValue("casa/reading.set")
        s.responde["casa/reading.set"] = { mal(400, "invalid_input", "La lectura es lo que marca el contador: un número positivo.") }
        c.apunta("gas", HOY, 2e9)
        c.yaHecha(REGAR) // no la para
        assertEquals(1, p.historial.size)
        val d = abierta()
        val r = d.rechazadas.value.single()
        assertEquals("gas" to CasaLectura(HOY, 2e9), r.cosa to d.lectura(r))
        assertTrue(r.motivo.startsWith("La lectura es"))
        assertEquals(98.765, d.contador("gas").ultima!!.valor, 0.0)
        s.responde["casa/reading.set"] = deVerdad
        d.apunta("gas", HOY, 100.5)
        assertTrue(d.rechazadas.value.isEmpty())
        assertEquals(100.5, p.lecturas.values.single(), 0.0)
        assertNotEquals(s.de("casa/reading.set").first().clave, s.de("casa/reading.set").last().clave)
        assertEquals(100.5, d.contador("gas").ultima!!.valor, 0.0)
    }

    @Test fun `lo que se pidio antes de escribir no deshace lo escrito`() = runBlocking {
        val p = Portero(s)
        val c = bajada()
        val viejo = s.responde.getValue("casa/today.get")
        val pedido = CountDownLatch(1)
        val sigue = CountDownLatch(1)
        s.responde["casa/today.get"] = { x -> viejo(x).also { pedido.countDown(); sigue.await() } }
        withContext(Dispatchers.IO) {
            val lee = launch { c.hoy.refresca() }
            pedido.await()
            s.responde["casa/today.get"] = viejo
            val escribe = launch { c.apunta("water", HOY, 5.0) }
            withTimeout(20_000) { while (p.lecturas.isEmpty() || c.porMandar.value.isNotEmpty()) kotlinx.coroutines.delay(5) }
            sigue.countDown()
            lee.join()
            escribe.join()
        }
        assertEquals(5.0, c.contador("water").ultima!!.valor, 0.0)
    }

    @Test fun `morir en cualquier paso ni pierde ni repite`() = runBlocking {
        var i = 1
        while (muereEn(i)) i++
        assertTrue("$i", i > 5)
    }

    private suspend fun muereEn(cuando: Int): Boolean = Servidor().use { s ->
        val m = Movil(s)
        val p = Portero(s)
        val c = m.unido().casa
        assertTrue(c.hoy.refresca())
        m.sinRed = true
        c.yaHecha(CALDERA)
        c.apunta("water", HOY, 321.5)
        m.sinRed = false
        val vistas = HashSet<String>()
        p.sePierde = { vistas.add(it.clave!!) }
        m.almacen.leQuedan = cuando
        repeat(4) { c.casa.vaciaCola() }
        val murio = m.almacen.muerto
        m.almacen.leQuedan = null
        val d = abierta(m)
        assertEquals("$cuando", 321.5, d.contador("water").ultima!!.valor, 0.0)
        repeat(4) { d.casa.vaciaCola() }
        assertTrue(d.hoy.refresca())
        assertEquals("$cuando", listOf(CALDERA to HOY), p.historial)
        assertEquals("$cuando", p.hay, d.ve)
        assertEquals(0, p.choques)
        murio
    }

    @Test fun `un servidor anterior se dice, y al desvincular no queda nada`() = runBlocking {
        val c = m.unido().casa
        s.responde["casa/today.get"] = { mal(404, "not_found") }
        assertFalse(c.hoy.refresca())
        assertEquals(Fallo.ServidorAnterior, c.hoy.estado.value.fallo)
        s.responde.remove("casa/today.get")
        assertTrue(c.hoy.refresca())
        m.sinRed = true
        c.yaHecha(REGAR)
        c.casa.desvincula()
        assertNull(c.hoy.estado.value.valor)
        assertTrue(c.porMandar.value.isEmpty() && m.almacen.ficheros.isEmpty())
    }
}
