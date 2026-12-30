package io.github.odps.homeserver.nucleo

import java.io.File
import java.time.Duration
import java.time.Instant
import java.util.concurrent.CountDownLatch
import kotlin.random.Random
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.coroutines.runBlocking
import kotlinx.coroutines.withContext
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.long
import mockwebserver3.MockResponse
import org.junit.After
import org.junit.Assert.assertArrayEquals
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.rules.TemporaryFolder

private enum class Averiada { NO_LLEGA, SE_PIERDE }

/** Las series de una persona, como en apps/series: con claves, y con el estado que cambia solo al marcar. */
private class Videoclub(private val s: Servidor, private val reloj: RelojDePrueba) {
    class Suya(val id: String, var estado: String, val acabada: Boolean, val capitulos: MutableList<SeriesCapitulo>, var rev: Long = 1)

    val hay = mutableListOf<Suya>()
    private val claves = HashMap<String, Pair<String, String>>()
    private var rev = 1L
    @Volatile var choques = 0
    @Volatile var falla: (Pedido) -> Averiada? = { null }

    init {
        listOf("show.list", "show.get", "show.mark", "show.state").forEach { op -> s.responde["series/$op"] = { p -> if (p.token !in s.valen) null else contesta(p) } }
    }

    /** [n] capítulos, uno por semana; los [salidos] primeros ya han salido. */
    fun pon(id: String, n: Int, salidos: Int, estado: String = "watching", acabada: Boolean = false, vistos: Int = 0) = synchronized(this) {
        val base = hay.size * 1000L
        val hoy = reloj.ahora.atZone(SeriesZona).toLocalDate()
        hay += Suya(id, estado, acabada, MutableList(n) { i ->
            SeriesCapitulo(base + i + 1, i / 10 + 1, i % 10 + 1, "C$i", hoy.plusWeeks(i - salidos + 1L).toString(), visto = i < vistos)
        })
    }

    fun una(id: String) = synchronized(this) { hay.single { it.id == id } }
    fun vistos(id: String) = una(id).capitulos.filter { it.visto }.map { it.numero + (it.temporada - 1) * 10 }

    private fun fila(x: Suya) = SeriesFila(
        x.id, x.rev, "Serie ${x.id}", x.estado, if (x.acabada) "ended" else "running", vistos = x.capitulos.count { it.visto },
        emitidos = x.capitulos.count { it.haSalido(reloj.ahora) }, quedaban = x.capitulos.count { !it.visto && it.haSalido(reloj.ahora) },
        siguientes = x.capitulos.filter { !it.visto }.take(10),
    )

    fun fila(id: String) = synchronized(this) { fila(una(id)) }

    private fun contesta(p: Pedido): MockResponse = synchronized(this) {
        val x = hay.find { it.id == p.texto("id") }
        when (p.op) {
            "series/show.list" -> return bien(json.encodeToString(SeriesLista.serializer(), SeriesLista(hay.map(::fila))))
            "series/show.get" -> return if (x == null) mal(404, "not_found") else bien(json.encodeToString(SeriesFicha.serializer(), SeriesFicha(fila(x), x.capitulos)))
        }
        val que = falla(p)
        val tunel = MockResponse.Builder().code(502).addHeader("Content-Type", "text/html").body("<h1>502</h1>").build()
        if (que == Averiada.NO_LLEGA) return tunel
        val cuerpo = p.op + p.cuerpo
        val r = claves[p.clave!!]?.let { (antes, r) -> if (antes == cuerpo) bien(r) else mal(422, "idempotency_key_reused").also { choques++ } }
            ?: haz(p, x).also { claves[p.clave] = cuerpo to it }.let(::bien)
        if (que == Averiada.SE_PIERDE) tunel else r
    }

    private fun haz(p: Pedido, x: Suya?): String {
        if (x == null) return "{}"
        if (p.op == "series/show.state") x.estado = p.texto("state")!!
        else {
            val ids = (p.cuerpo["episode_ids"] as JsonArray).map { (it as JsonPrimitive).long }
            check(ids.size in 1..3000)
            val visto = p.texto("watched") == "true"
            x.capitulos.replaceAll { if (it.id in ids) it.copy(visto = visto) else it }
            if (visto) {
                if (x.acabada && x.capitulos.all { it.visto } && x.estado != "abandoned") x.estado = "done"
                else if (x.estado == "pending") x.estado = "watching"
            }
        }
        x.rev = ++rev
        return """{"show":${json.encodeToString(SeriesFila.serializer(), fila(x))}}"""
    }
}

class SeriesTest {
    @get:Rule val temporal = TemporaryFolder()
    private val s = Servidor()
    private val m = Movil(s)
    private val v = Videoclub(s, m.reloj)

    @After fun cierra() = s.close()

    private val Series.filas get() = lista.estado.value.valor!!.series
    private fun Series.fila(id: String = "a") = filas.single { it.id == id }
    private fun Series.leToca(id: String = "a") = fila(id).teToca(m.reloj.ahora)?.codigo
    private fun Series.quedan(id: String = "a") = fila(id).quedan(m.reloj.ahora)

    /** «Visto» en la fila de Ahora. */
    private suspend fun Series.visto(id: String = "a"): SeriesMarca {
        val f = fila(id)
        return SeriesMarca(f, listOf(f.teToca(m.reloj.ahora)!!)).also { marca(it) }
    }

    private fun escritas() = s.pedidos.filter { it.op == "series/show.mark" || it.op == "series/show.state" }
    private suspend fun otra() = m.otraVez().series.also { it.lista.loGuardado() }
    private suspend fun unida() = m.unido().series.also {
        assertTrue(it.lista.refresca())
        s.pedidos.clear()
    }

    private fun <T> lee(forma: kotlinx.serialization.KSerializer<T>, cual: String) = json.decodeFromString(forma, fixture("series/$cual"))

    @Test fun `los ejemplos se entienden, y la hora decide`() {
        val l = lee(SeriesLista.serializer(), "show.list")
        assertEquals(listOf("pending", "watching", "watching"), l.series.map { it.estado })
        val lunes = l.ahora(Instant.parse("2026-11-09T07:00:00Z"))
        assertEquals(listOf("2x02" to 1), lunes.teToca.map { it.capitulo!!.codigo to it.quedan })
        assertEquals(listOf("Otra Serie Inventada"), lunes.alDia.map { it.nombre })
        assertEquals(listOf("2026-11-09" to 2, "2026-11-12" to 1, "2027-01-15" to 1), lunes.proximos.map { (d, x) -> d to x.size })
        // Sin volver a pedirla: sale otro a su hora, y a medianoche en Madrid el que no tiene hora.
        assertEquals(1, l.ahora(Instant.parse("2026-11-12T01:59:59Z")).teToca.single().quedan)
        assertEquals(2, l.ahora(Instant.parse("2026-11-12T02:00:00Z")).teToca.single().quedan)
        assertEquals(1, l.ahora(Instant.parse("2027-01-14T22:59:59Z")).teToca.size)
        val enero = l.ahora(Instant.parse("2027-01-14T23:00:00Z"))
        assertEquals(listOf("3x01", "2x02"), enero.teToca.map { it.capitulo!!.codigo }) // la más reciente, arriba
        assertEquals(setOf("2027-01-15"), enero.proximos.keys)
        assertEquals(0, lee(SeriesLista.serializer(), "show.list-vacia").series.size)

        val f = lee(SeriesFicha.serializer(), "show.get")
        assertEquals(4, f.fila.vistos)
        assertEquals("2x02", f.fila.teToca(Instant.parse("2026-11-09T07:00:00Z"))!!.codigo)
        assertEquals(listOf(50102L, 50103L), f.hasta(f.capitulos[5], Instant.parse("2026-12-09T07:00:00Z")).map { it.id })
        assertFalse(f.capitulos.last().haSalido(Instant.MAX.minusSeconds(1_000_000))) // sin fecha
        assertNull(lee(SeriesFicha.serializer(), "show.get-minima").serie.resumen)
    }

    @Test fun `sin red pasa al siguiente, aguanta cerrar la app y sale en orden`() = runBlocking {
        v.pon("a", 6, salidos = 4)
        v.pon("b", 3, salidos = 3, estado = "pending")
        val c = unida()
        m.sinRed = true
        c.visto()
        c.visto()
        c.visto("b")
        c.estado("b", SeriesEstado.PAUSA)
        c.estado("b", SeriesEstado.ABANDONADA)
        val d = otra()
        for (x in listOf(c, d)) {
            assertEquals("1x03" to 2, x.leToca() to x.quedan())
            assertEquals("abandoned" to 1, x.fila("b").let { it.estado to it.vistos })
            assertEquals(setOf("a", "b"), x.porMandar.value)
        }
        // Mientras tanto ha salido otro.
        m.reloj.ahora = m.reloj.ahora.plus(Duration.ofDays(7))
        assertEquals(3, d.quedan())
        m.sinRed = false
        assertTrue(d.casa.vaciaCola())
        assertEquals(listOf("show.mark", "show.mark", "show.mark", "show.state"), escritas().map { it.op.substringAfter('/') })
        assertEquals(listOf(1, 2), v.vistos("a"))
        assertEquals("abandoned", v.una("b").estado)
        assertEquals(listOf(v.fila("a"), v.fila("b")), d.filas)
    }

    @Test fun `una larga, sin red, sigue contando aunque se acaben los diez`() = runBlocking {
        v.pon("a", 30, salidos = 25)
        val c = unida()
        assertEquals(25, c.quedan())
        m.sinRed = true
        repeat(9) { c.visto() }
        assertEquals("1x10" to 16, c.leToca() to c.quedan())
        c.visto()
        val fila = c.lista.estado.value.valor!!.ahora(m.reloj.ahora).teToca.single()
        assertNull(fila.capitulo)
        assertEquals(15, fila.quedan)
        m.sinRed = false
        assertTrue(c.casa.vaciaCola())
        assertEquals("2x01" to 15, c.leToca() to c.quedan())
    }

    @Test fun `deshacer antes de que salga no manda nada`() = runBlocking {
        v.pon("a", 5, salidos = 4)
        val c = unida()
        val antes = c.filas
        m.sinRed = true
        val uno = c.visto()
        val dos = c.visto()
        c.deshaz(dos)
        assertEquals("1x02", c.leToca())
        c.deshaz(uno)
        assertEquals(antes, c.filas)
        assertEquals(0, c.casa.pendientes.value)
        m.sinRed = false
        assertTrue(c.casa.vaciaCola())
        assertTrue(escritas().isEmpty())
    }

    @Test fun `deshacer lo que ya ha salido devuelve tambien el estado`() = runBlocking {
        v.pon("a", 3, salidos = 3, acabada = true, vistos = 2)
        v.pon("b", 3, salidos = 3, estado = "pending")
        val c = unida()
        val a = c.visto("a")
        val b = c.visto("b")
        assertEquals("done" to "watching", v.una("a").estado to v.una("b").estado)
        assertEquals("done", c.fila("a").estado)
        c.deshaz(a)
        c.deshaz(b)
        assertEquals("watching" to "pending", v.una("a").estado to v.una("b").estado)
        assertEquals(listOf(1, 2) to emptyList<Int>(), v.vistos("a") to v.vistos("b"))
        assertEquals("1x03", c.leToca("a"))
        assertEquals(listOf(v.fila("a"), v.fila("b")), c.filas)
        // Lo que ha cambiado la persona entre medias no se toca.
        val otra = c.visto("a").also { c.estado("a", SeriesEstado.PAUSA) }
        c.deshaz(otra)
        assertEquals("paused", v.una("a").estado)
    }

    @Test fun `deshacer con la respuesta perdida o sin red despues`() = runBlocking {
        v.pon("a", 3, salidos = 3, acabada = true, vistos = 2)
        val c = unida()
        v.falla = { Averiada.SE_PIERDE }
        val marca = c.visto()
        m.sinRed = true
        c.deshaz(marca)
        assertEquals("1x03" to 1, c.leToca() to c.quedan())
        v.falla = { null }
        m.sinRed = false
        assertTrue(c.casa.vaciaCola())
        assertEquals("watching" to listOf(1, 2), v.una("a").estado to v.vistos("a"))
        assertEquals(listOf(v.fila("a")), c.filas)
        assertEquals(0, v.choques)

        // Ha salido bien, y al deshacerlo ya no hay red: vuelve a la fila.
        val otra = c.visto()
        assertEquals("done", c.fila().estado)
        m.sinRed = true
        c.deshaz(otra)
        assertEquals("1x03" to "watching", c.leToca() to c.fila().estado)
        m.sinRed = false
        assertTrue(c.casa.vaciaCola())
        assertEquals(listOf(v.fila("a")), c.filas)
    }

    @Test fun `deshacer mientras vuela`() = runBlocking {
        v.pon("a", 3, salidos = 3, acabada = true, vistos = 2)
        val c = unida()
        val normal = s.responde.getValue("series/show.mark")
        val llega = CountDownLatch(1)
        val sigue = CountDownLatch(1)
        s.responde["series/show.mark"] = { p -> normal(p).also { llega.countDown(); sigue.await() } }
        val marca = SeriesMarca(c.fila(), listOf(c.fila().siguientes[0]))
        withContext(Dispatchers.IO) {
            val a = launch { c.marca(marca) }
            llega.await()
            s.responde["series/show.mark"] = normal
            val b = launch { c.deshaz(marca) }
            while (c.leToca() != "1x03") Thread.sleep(2)
            sigue.countDown()
            a.join()
            b.join()
        }
        assertTrue(c.casa.vaciaCola())
        assertEquals("watching" to listOf(1, 2), v.una("a").estado to v.vistos("a"))
        assertEquals(listOf(v.fila("a")), c.filas)
    }

    @Test fun `la ficha se marca por trozos, sin red, y se queda marcada`() = runBlocking {
        v.pon("a", 14, salidos = 12, vistos = 1)
        val c = unida()
        val ficha = c.fichas["a"]
        assertTrue(ficha.refresca())
        val f = ficha.estado.value.valor!!
        m.sinRed = true
        val hasta = SeriesMarca(f.fila, f.hasta(f.capitulos[4], m.reloj.ahora))
        assertEquals(4, hasta.capitulos.size)
        c.marca(hasta)
        assertEquals("1x06" to 7, ficha.estado.value.valor!!.fila.let { it.teToca(m.reloj.ahora)!!.codigo to it.quedan(m.reloj.ahora) })
        assertEquals("1x06" to 7, c.leToca() to c.quedan())
        c.marca(SeriesMarca(f.fila, listOf(f.capitulos[0]), visto = false))
        assertEquals("1x01" to 8, c.leToca() to c.quedan())
        // Otro proceso las manda sin abrir la ficha, y ya sin red sigue puesto.
        m.sinRed = false
        assertTrue(m.otraVez().vaciaCola())
        assertEquals(listOf(2, 3, 4, 5), v.vistos("a"))
        m.sinRed = true
        val d = otra()
        assertEquals(v.una("a").capitulos.toList(), d.fichas["a"].loGuardado()!!.capitulos)
        // «Deshacer» solo quita los que puso.
        m.sinRed = false
        d.deshaz(hasta)
        assertEquals(emptyList<Int>(), v.vistos("a"))
    }

    @Test fun `hasta aqui, sin red, cuenta tambien los que no caben en la fila`() = runBlocking {
        v.pon("a", 30, salidos = 25)
        val c = unida()
        val ficha = c.fichas["a"].also { it.refresca() }.estado.value.valor!!
        m.sinRed = true
        c.marca(SeriesMarca(ficha.fila, ficha.hasta(ficha.capitulos[14], m.reloj.ahora)))
        assertEquals(10 to 15, c.quedan() to c.fila().vistos)
        val resto = c.fichas["a"].estado.value.valor!!
        c.marca(SeriesMarca(resto.fila, resto.hasta(ficha.capitulos[24], m.reloj.ahora)))
        assertEquals(0 to 25, c.quedan() to c.fila().vistos)
        assertEquals(listOf("a"), c.lista.estado.value.valor!!.ahora(m.reloj.ahora).alDia.map { it.id })
        m.sinRed = false
        assertTrue(c.casa.vaciaCola())
        assertEquals(v.fila("a"), c.fila())
    }

    @Test fun `lo desmarcado sin red vuelve a la fila tambien tras cerrar la app`() = runBlocking {
        v.pon("a", 5, salidos = 4, vistos = 4)
        val c = unida()
        val f = c.fichas["a"].also { it.refresca() }.estado.value.valor!!
        m.sinRed = true
        c.marca(SeriesMarca(f.fila, listOf(f.capitulos[3]), visto = false))
        for (x in listOf(c, otra())) assertEquals("1x04" to 1, x.leToca() to x.quedan())
    }

    @Test fun `deshacer y morir esperando a la red no la deja en terminada`() = runBlocking {
        v.pon("a", 3, salidos = 3, acabada = true, vistos = 2)
        val c = unida()
        val marca = c.visto()
        assertEquals("done", v.una("a").estado)
        val normal = s.responde.getValue("series/show.mark")
        val llega = CountDownLatch(1)
        val sigue = CountDownLatch(1)
        s.responde["series/show.mark"] = { p -> normal(p).also { llega.countDown(); sigue.await() } }
        withContext(Dispatchers.IO) {
            val a = launch { c.deshaz(marca) }
            llega.await()
            // Aún no ha contestado, y las dos cosas están ya en el disco.
            while (c.casa.pendientes.value != 2) Thread.sleep(2)
            s.responde["series/show.mark"] = normal
            assertEquals("watching", otra().fila().estado)
            sigue.countDown()
            a.join()
        }
        assertTrue(c.casa.vaciaCola())
        assertEquals("watching", v.una("a").estado)
        assertEquals(v.fila("a"), c.fila())
    }

    @Test fun `deshacer no toca el estado que puso la persona, ni al volver a marcar`() = runBlocking {
        v.pon("a", 3, salidos = 3, acabada = true, vistos = 2)
        v.pon("b", 3, salidos = 3, estado = "pending", vistos = 1)
        val c = unida()
        v.falla = { Averiada.SE_PIERDE }
        val marca = c.visto()
        m.sinRed = true
        c.estado("a", SeriesEstado.PAUSA)
        c.deshaz(marca)
        v.falla = { null }
        m.sinRed = false
        assertTrue(c.casa.vaciaCola())
        assertEquals("paused" to listOf(1, 2), v.una("a").estado to v.vistos("a"))
        // Al revés: se desmarca uno de una que quiere ver, y deshacerlo no la pone en «Viendo».
        val quita = SeriesMarca(c.fila("b"), listOf(v.una("b").capitulos[0]), visto = false)
        c.marca(quita)
        c.deshaz(quita)
        assertEquals("pending" to listOf(1), v.una("b").estado to v.vistos("b"))
    }

    @Test fun `deshacer lo que esta saliendo no se lleva un rechazo de antes`() = runBlocking {
        v.pon("a", 4, salidos = 4)
        val c = unida()
        val normal = s.responde.getValue("series/show.mark")
        s.responde["series/show.mark"] = { p -> if (p.token !in s.valen) null else mal(400, "invalid_input") }
        c.visto()
        assertEquals(1, c.rechazadas.value.size)
        s.responde["series/show.mark"] = normal
        v.falla = { Averiada.SE_PIERDE }
        val marca = SeriesMarca(c.fila(), listOf(c.fila().siguientes[1])).also { c.marca(it) }
        c.deshaz(marca)
        v.falla = { null }
        assertTrue(c.casa.vaciaCola())
        assertEquals(emptyList<Int>(), v.vistos("a"))
        assertEquals(1, c.rechazadas.value.size)
    }

    @Test fun `la que se abandona sin red sale de lo proximo`() {
        val l = lee(SeriesLista.serializer(), "show.list")
        val sin = l.copy(series = l.series.map { it.copy(estado = "abandoned") })
        assertTrue(sin.ahora(Instant.parse("2026-11-09T07:00:00Z")).proximos.isEmpty())
    }

    @Test fun `con la respuesta perdida no se hace dos veces`() = runBlocking {
        v.pon("a", 4, salidos = 4)
        val c = unida()
        v.falla = { Averiada.SE_PIERDE }
        c.visto()
        assertEquals("1x02" to 3, c.leToca() to c.quedan())
        v.falla = { null }
        val d = otra()
        assertTrue(d.lista.refresca())
        assertEquals("1x02" to 3, d.leToca() to d.quedan())
        assertEquals(1, escritas().map { it.clave }.distinct().size)
        assertEquals(listOf(1), v.vistos("a"))
    }

    @Test fun `morir entre cada paso no pierde ni repite nada`() = runBlocking {
        v.pon("a", 40, salidos = 40)
        var c = unida()
        c.fichas["a"].refresca()
        for (paso in 1..8) {
            val antes = v.vistos("a").size
            m.almacen.leQuedan = paso
            c.visto()
            m.almacen.leQuedan = null
            c = otra()
            assertTrue(c.lista.refresca())
            assertEquals("paso $paso", antes + 1, v.vistos("a").size)
            assertEquals("paso $paso", v.fila("a"), c.fila())
        }
        assertEquals((1..8).toList(), v.vistos("a"))
        assertEquals(0, v.choques)
    }

    @Test fun `la que ya no sigue se quita`() = runBlocking {
        v.pon("a", 4, salidos = 4)
        v.pon("b", 4, salidos = 4)
        val c = unida()
        assertTrue(c.fichas["a"].refresca())
        m.sinRed = true
        c.visto()
        c.estado("a", SeriesEstado.PAUSA)
        v.hay.removeAt(0)
        m.sinRed = false
        c.casa.vaciaCola()
        assertEquals(listOf("b"), c.filas.map { it.id })
        assertTrue(c.rechazadas.value.isEmpty() && c.porMandar.value.isEmpty())
        assertFalse(c.fichas["a"].refresca())
        assertEquals(Fallo.NoEsta, c.fichas["a"].estado.value.fallo)
        assertNull(c.fichas["a"].estado.value.valor)
    }

    @Test fun `un no se queda a la vista, y la fila vuelve a como estaba`() = runBlocking {
        v.pon("a", 4, salidos = 4)
        val c = unida()
        val antes = c.fila()
        s.responde["series/show.state"] = { p -> if (p.token !in s.valen) null else mal(400, "invalid_input", "Ese estado no es válido.") }
        c.estado("a", SeriesEstado.PAUSA)
        val r = otra().rechazadas.value.single()
        assertEquals("Ese estado no es válido." to "a", r.motivo to r.cosa)
        assertEquals(antes, c.fila())
        c.descarta(r.clave)
        assertTrue(c.rechazadas.value.isEmpty())
    }

    @Test fun `con un servidor anterior espera`() = runBlocking {
        v.pon("a", 4, salidos = 4)
        val c = unida()
        val sabe = HashMap(s.responde)
        sabe.keys.forEach { s.responde[it] = { mal(404, "not_found") } }
        c.visto()
        assertFalse(c.lista.refresca())
        assertEquals(Fallo.ServidorAnterior, c.lista.estado.value.fallo)
        assertEquals(1, c.casa.pendientes.value)
        s.responde.putAll(sabe)
        assertTrue(c.casa.vaciaCola())
        assertEquals(listOf(1), v.vistos("a"))
    }

    @Test fun `el cartel se pide una vez, hasta que cambia, y se va al desvincular`() = runBlocking {
        m.carpeta = File(temporal.root, "ficheros")
        v.pon("a", 4, salidos = 4)
        val c = unida()
        val foto = byteArrayOf(-1, -40, 7, 7)
        val ruta = "series/file/poster/a"
        s.responde[ruta] = { MockResponse.Builder().code(200).addHeader("Content-Type", "image/jpeg").body(okio.Buffer().write(foto)).build() }
        val f = c.fila()
        assertNull(c.cartel(f).getOrThrow())
        repeat(2) { assertArrayEquals(foto, c.cartel(f.copy(cartel = "x1")).getOrThrow()) }
        m.sinRed = true
        assertArrayEquals(foto, otra().cartel(f.copy(cartel = "x1")).getOrThrow())
        m.sinRed = false
        assertEquals(1, s.de(ruta).size)
        assertArrayEquals(foto, c.cartel(f.copy(cartel = "x2")).getOrThrow())
        assertEquals(2, s.de(ruta).size)
        s.responde[ruta] = { mal(429, "rate_limited") }
        assertEquals(Fallo.Limite, c.cartel(f.copy(cartel = "x3")).fallo())
        s.responde[ruta] = { mal(404, "not_found") }
        assertNull(c.cartel(f.copy(cartel = "x3")).getOrThrow())

        m.sinRed = true
        c.visto()
        m.sinRed = false
        c.casa.desvincula()
        assertNull(c.lista.estado.value.valor)
        assertTrue(c.porMandar.value.isEmpty())
        assertTrue(m.almacen.ficheros.keys.none { it.startsWith("series") } && m.carpeta!!.list().isNullOrEmpty())
    }

    @Test fun `al azar acaba como lo dejo la persona`() = runBlocking { for (semilla in 1..40) alAzar(semilla) }

    private suspend fun alAzar(semilla: Int) {
        val r = Random(semilla)
        val id = "s$semilla"
        v.falla = { null }
        m.sinRed = false
        synchronized(v) { v.hay.clear() }
        v.pon(id, 12, salidos = 12, estado = "pending", acabada = true)
        var c = if (m.almacen.lee("vinculo") == null) unida() else otra()
        assertTrue(c.lista.refresca() && c.fichas[id].refresca())
        val vistos = HashSet<Long>()
        val hechas = ArrayList<SeriesMarca>()
        v.falla = { if (r.nextInt(4) == 0) Averiada.entries.random(r) else null }
        repeat(40) {
            when (r.nextInt(8)) {
                0, 1, 2 -> c.fila(id).teToca(m.reloj.ahora)?.let { x ->
                    val marca = SeriesMarca(c.fila(id), listOf(x))
                    c.marca(marca)
                    vistos += x.id
                    hechas += marca
                }
                3 -> c.fichas[id].loGuardado()!!.let { f ->
                    val x = f.capitulos.random(r)
                    c.marca(SeriesMarca(f.fila, listOf(x), !x.visto))
                    if (x.visto) vistos -= x.id else vistos += x.id
                    hechas.clear()
                }
                4 -> hechas.removeLastOrNull()?.let { h ->
                    c.deshaz(h)
                    vistos -= h.capitulos.map { it.id }.toSet()
                }
                5 -> m.sinRed = !m.sinRed
                6 -> c.lista.refresca()
                7 -> {
                    c = otra()
                    c.fichas[id].loGuardado()
                    hechas.clear()
                }
            }
            assertEquals("semilla $semilla", vistos, c.fichas[id].loGuardado()!!.capitulos.filter { it.visto }.map { it.id }.toSet())
        }
        m.sinRed = false
        v.falla = { null }
        assertTrue("semilla $semilla", c.casa.vaciaCola())
        assertTrue(c.lista.refresca())
        assertEquals("semilla $semilla", vistos, v.una(id).capitulos.filter { it.visto }.map { it.id }.toSet())
        assertEquals("semilla $semilla", v.fila(id), c.fila(id))
        assertEquals(0, v.choques)
    }
}
