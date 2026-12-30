package io.github.odps.homeserver.nucleo

import java.time.Duration
import java.time.LocalDate
import java.time.LocalDateTime
import java.time.LocalTime
import java.time.YearMonth
import java.util.concurrent.CountDownLatch
import kotlin.random.Random
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.cancelAndJoin
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.launch
import kotlinx.coroutines.runBlocking
import kotlinx.coroutines.withContext
import kotlinx.coroutines.withTimeout
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put
import mockwebserver3.MockResponse
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

private enum class Tropiezo { NO_LLEGA, SE_PIERDE, QUINIENTOS }

/** La agenda del servidor, con sus reglas: contratos y apps/agenda/ops.go. */
private class Secretaria(private val s: Servidor) {
    val tareas = mutableListOf<AgendaTarea>()
    val eventos = mutableListOf<AgendaSuceso>()
    /** Las que ahora se repiten. */
    val series = HashSet<String>()
    private val claves = HashMap<String, Pair<String, String>>()
    private var rev = 0L

    @Volatile var choques = 0
    @Volatile var falla: (Pedido) -> Tropiezo? = { null }

    init {
        listOf("today.get", "month.get", "event.create", "event.update", "event.delete", "task.create", "task.update", "task.move", "task.done", "task.delete").forEach { op ->
            s.responde["agenda/$op"] = { p -> if (p.token !in s.valen) null else contesta(p) }
        }
    }

    val pendientes get() = synchronized(this) { tareas.filter { !it.hecha } }
    fun pon(titulo: String, dia: String? = null, hora: String? = null, notas: String? = null) = synchronized(this) {
        AgendaTarea("id-${++rev}", rev, titulo, dia, hora, notas = notas, ruta = "/agenda/evento/$rev").also { tareas += it }
    }

    fun evento(titulo: String, dia: String, de: String? = null, a: String? = null, ultimo: String? = null, notas: String? = null, cortadas: Boolean = false) = synchronized(this) {
        AgendaSuceso("ev-${++rev}", rev, titulo = titulo, dia = dia, ultimo = ultimo, empieza = de, acaba = a, notas = notas, cortadas = cortadas, ruta = "/agenda/evento/$rev").also { eventos += it }
    }

    private fun dias(desde: LocalDate, cuantos: Long) = (0 until cuantos).map { desde.plusDays(it).toString() }
        .map { d -> AgendaDia(d, sucesos = eventos.filter { d >= it.dia && d <= (it.ultimo ?: it.dia) }) }

    private fun contesta(p: Pedido): MockResponse = synchronized(this) {
        if (p.op == "agenda/today.get") {
            return bien(json.encodeToString(AgendaHoy.serializer(), AgendaHoy("2026-11-09", dias(LocalDate.parse("2026-11-09"), 14), tareas.filter { !it.hecha }.sortedWith(porFecha))))
        }
        if (p.op == "agenda/month.get") {
            val m = YearMonth.parse(p.texto("month"))
            return bien(json.encodeToString(AgendaMes.serializer(), AgendaMes("$m", dias(m.atDay(1), m.lengthOfMonth().toLong()))))
        }
        if (p.clave == null) return mal(400, "invalid_input", "Falta la clave.")
        check("nuevo-" !in p.cuerpo.toString()) { "un id provisional ha llegado al servidor" }
        val tunel = MockResponse.Builder().code(502).addHeader("Content-Type", "text/html").body("<h1>502</h1>").build()
        val que = falla(p)
        if (que == Tropiezo.NO_LLEGA) return tunel
        if (que == Tropiezo.QUINIENTOS) return mal(500, "internal")
        val cuerpo = p.op + p.cuerpo
        val r = claves[p.clave]?.let { (antes, r) -> if (antes == cuerpo) bien(r) else mal(422, "idempotency_key_reused").also { choques++ } }
            ?: haz(p).let { (r, bien) -> if (bien == null) r!! else bien(bien).also { claves[p.clave] = cuerpo to bien } }
        if (que == Tropiezo.SE_PIERDE) tunel else r
    }

    private fun a(t: AgendaTarea) = """{"task":${json.encodeToString(AgendaTarea.serializer(), t)}}"""
    private fun noVale(campo: String, porque: String) = MockResponse.Builder().code(400).addHeader("Content-Type", "application/json")
        .body("""{"error":{"code":"invalid_input","message":"$porque","field":"$campo","request_id":"abc"}}""").build()

    private fun haz(p: Pedido): Pair<MockResponse?, String?> {
        val titulo = p.texto("title")
        if (titulo != null && (titulo.isBlank() || titulo.startsWith("mala"))) return noVale("title", "Falta el título.") to null
        if (p.op.startsWith("agenda/event.")) return evento(p)
        if (p.op == "agenda/task.create") return null to a(pon(titulo!!, p.texto("day"), p.texto("time"), p.texto("notes")?.ifEmpty { null }))
        val i = tareas.indexOfFirst { it.id == p.texto("id") }
        val t = tareas.getOrNull(i)
        if (t == null) return if (p.op == "agenda/task.done" || p.op == "agenda/task.delete") null to "{}" else mal(404, "not_found", "No existe.") to null
        if (t.id in series) return noVale("id", "Esta tarea se repite: se cambia en la web.") to null
        val visto = p.texto("if_rev")?.toLong()
        if (visto != null && visto != t.rev) {
            return MockResponse.Builder().code(409).addHeader("Content-Type", "application/json")
                .body("""{"error":{"code":"conflict","message":"Ha cambiado.","details":{"current":${json.encodeToString(AgendaTarea.serializer(), t)}}}}""").build() to null
        }
        if (p.op == "agenda/task.delete") {
            tareas.removeAt(i)
            return null to "{}"
        }
        val n = when (p.op) {
            "agenda/task.done" -> t.copy(hecha = p.texto("done") == "true")
            "agenda/task.move" -> t.copy(dia = p.texto("day")!!, hora = p.texto("time"))
            else -> t.copy(titulo = titulo!!, dia = p.texto("day"), hora = p.texto("time"), notas = if ("notes" in p.cuerpo) p.texto("notes")!!.ifEmpty { null } else t.notas)
        }
        if (n != t) tareas[i] = n.copy(rev = ++rev)
        return null to a(tareas[i])
    }

    private fun choca(que: String) = MockResponse.Builder().code(409).addHeader("Content-Type", "application/json")
        .body("""{"error":{"code":"conflict","message":"Ha cambiado.","details":{"current":$que}}}""").build()

    private fun evento(p: Pedido): Pair<MockResponse?, String?> {
        fun a(e: AgendaSuceso) = """{"event":${json.encodeToString(AgendaSuceso.serializer(), e)}}"""
        check(p.cuerpo.keys.none { it.startsWith("_") })
        val nuevo = p.op == "agenda/event.create"
        val i = eventos.indexOfFirst { it.id == p.texto("id") }
        val e = eventos.getOrNull(i)
        if (!nuevo) {
            if (e == null) return if (p.op == "agenda/event.delete") null to "{}" else mal(404, "not_found", "No existe.") to null
            if (e.id in series) return noVale("id", "Este evento se repite: se cambia en la web.") to null
            val visto = p.texto("if_rev")?.toLong()
            if (visto != null && visto != e.rev) return choca(json.encodeToString(AgendaSuceso.serializer(), e)) to null
            if (p.op == "agenda/event.delete") {
                eventos.removeAt(i)
                return null to "{}"
            }
        }
        val (d, de, a) = Triple(p.texto("day")!!, p.texto("start"), p.texto("end"))
        val fin = a ?: de?.takeIf { nuevo }?.let { LocalTime.parse(it).plusHours(1).toString() }
        val otroDia = de != null && fin != null && fin <= de && fin != "00:00"
        val n = (e ?: AgendaSuceso("ev-${rev + 1}", titulo = "", dia = "", ruta = "/agenda/evento/${rev + 1}")).copy(
            titulo = p.texto("title")!!, dia = d, ultimo = p.texto("last_day") ?: if (otroDia) LocalDate.parse(d).plusDays(1).toString() else null,
            empieza = de, acaba = fin, lugar = p.texto("place"), notas = if ("notes" in p.cuerpo) p.texto("notes")!!.ifEmpty { null } else e?.notas,
        )
        if (nuevo) eventos += n.copy(rev = ++rev) else if (n != e) eventos[i] = n.copy(rev = ++rev)
        return null to a(if (nuevo) eventos.last() else eventos[i])
    }
}

class AgendaTest {
    private val s = Servidor()
    private val m = Movil(s)
    private val n = Secretaria(s)
    private val lunes = LocalDate.parse("2026-11-09")
    private val diez = LocalTime.of(10, 0)

    @After fun cierra() = s.close()

    private val Agenda.ve get() = hoy.estado.value.valor!!.tareas.filter { !it.hecha }
    private fun Agenda.una(titulo: String) = hoy.estado.value.valor!!.tareas.single { it.titulo == titulo }
    private fun ops() = s.pedidos.filter { it.op.startsWith("agenda/") && !it.op.endsWith(".get") }.map { it.op.substringAfter('/') }
    private suspend fun otra(m: Movil = this.m): Agenda = m.otraVez().agenda.also {
        it.margen = Duration.ZERO
        it.hoy.loGuardado()
    }

    private suspend fun alDia(): Agenda = m.unido().agenda.also {
        it.margen = Duration.ZERO
        assertTrue(it.hoy.refresca())
        s.pedidos.clear()
    }

    private inline fun <reified T> formaDe(f: String, que: kotlinx.serialization.KSerializer<T>): T = json.decodeFromString(que, fixture("agenda/$f"))

    @Test fun `entiende lo que contesta el servidor`() {
        val h = formaDe("today.get", AgendaHoy.serializer())
        assertEquals(14, h.dias.size)
        assertEquals(listOf("Lucía Ejemplo" to 36, "Marcos" to null), h.dias[3].cumples.map { it.nombre to it.edad })
        assertEquals(listOf("2026-10-30", "2026-11-02", null), h.tareas.map { it.dia })
        assertEquals(listOf("out_for_delivery", "ordered"), h.envios.map { it.estado })
        assertTrue(h.dias[2].sucesos.single { it.titulo == "Viaje a Lisboa" }.cortadas)
        assertEquals(30, formaDe("month.get", AgendaMes.serializer()).dias.size)
        assertTrue(formaDe("today.get-vacio", AgendaHoy.serializer()).dias.all { it.sucesos.isEmpty() })
    }

    @Test fun `cada cosa en su dia, sin dos claves iguales`() {
        val v = formaDe("today.get", AgendaHoy.serializer())
        val ahora = LocalDateTime.parse("2026-11-02T11:00")
        val dias = agendaDias(v, ahora.toLocalDate(), v.tareas.filter { !it.vencida(ahora) })
        val claves = dias.flatMap { it.filas }.map { it.clave }
        assertEquals(claves.distinct(), claves)
        // La cena del 3 acaba el 4: ese día va arriba, y sin hora de empezar.
        val cena = dias[2].filas.first() as AgendaFila.Suceso
        assertEquals(Triple("Cena", null, "01:00"), Triple(cena.titulo, cena.hora, cena.hasta))
        // El domingo están los dos turnos de noche.
        assertEquals(listOf(null, "22:00"), dias[6].filas.map { it.hora })
        assertEquals(listOf("Pagar el seguro", "Llamar al taller"), v.tareas.filter { it.vencida(ahora) }.map { it.titulo })

        // Dos veces de una serie en el mismo sitio.
        val dos = v.dias[0].copy(sucesos = v.dias[0].sucesos + v.dias[0].sucesos)
        assertEquals(4, agendaDe(ahora.toLocalDate(), dos, emptyList()).filas.map { it.clave }.distinct().size)
    }

    @Test fun `lo que pasa ahora y lo que viene, sin las rutinas`() {
        val v = formaDe("today.get", AgendaHoy.serializer())
        fun a(t: String) = LocalDateTime.parse(t).let { agendaAhora(agendaDias(v, it.toLocalDate(), v.tareas), it) }
        assertEquals("Llamar al taller", a("2026-11-02T09:00").viene!!.titulo)
        assertEquals("Dentista", a("2026-11-02T11:00").viene!!.titulo)
        a("2026-11-02T17:10").let { assertEquals("Dentista" to "Sacar la basura", it.pasa!!.titulo to it.viene!!.titulo) }
        assertNull(a("2026-11-02T17:45").pasa)
        assertEquals("Cena", a("2026-11-04T00:30").pasa!!.titulo) // empezó ayer
        assertNull(a("2026-11-12T12:00").viene)
    }

    @Test fun `lo guardado de otro dia se cuenta desde el hoy del movil`() {
        val v = formaDe("today.get", AgendaHoy.serializer())
        val dias = agendaDias(v, LocalDate.parse("2026-11-13"), emptyList())
        assertEquals(listOf(13, 14, 15), dias.map { it.dia.dayOfMonth })
        assertEquals(listOf(true), agendaDias(v, LocalDate.parse("2026-12-20"), emptyList()).map { it.vacio })
        val mes = agendaMes(YearMonth.parse("2026-11"), null, v, v.tareas)
        assertEquals(30, mes.size)
        assertEquals(3, mes[1].filas.size) // sin el mes, lo que se sepa por hoy
        assertTrue(mes[29].vacio)
    }

    @Test fun `sin red se apunta todo, y luego sale`() = runBlocking {
        n.pon("a", "2026-11-09", "10:00")
        n.pon("b", notas = "larga")
        n.pon("c")
        val c = alDia()
        m.sinRed = true
        c.anade(AgendaEscrito(" nueva "))
        c.mueve(c.una("nueva"), lunes.plusDays(1), diez) // va dentro del alta
        c.hecha(c.una("a"))
        c.cambia(c.una("b"), AgendaEscrito("b2", lunes, null, ""))
        c.mueve(c.una("b2"), lunes.plusDays(2), null)
        c.quita(c.una("c"))
        c.creaEvento(AgendaEscrito("Cena", lunes, LocalTime.of(22, 0), acaba = LocalTime.of(1, 0), lugar = "Casa"))
        val d = otra()
        assertEquals(listOf("nueva" to "2026-11-10", "b2" to "2026-11-11"), d.ve.map { it.titulo to it.dia })
        assertEquals(listOf("Cena"), d.hoy.estado.value.valor!!.dias[1].sucesos.map { it.titulo }) // pasa de medianoche
        assertFalse(d.hoy.refresca())
        m.sinRed = false
        assertTrue(d.casa.vaciaCola())
        assertEquals(listOf("task.create", "task.done", "task.update", "task.move", "task.delete", "event.create"), ops())
        assertEquals(0, n.choques)
        assertTrue(d.rechazadas.value.isEmpty()) // el segundo cambio de «b» no choca con el primero
        assertEquals(n.pendientes.sortedWith(porFecha), d.ve)
        assertNull(n.tareas.single { it.titulo == "b2" }.notas)
        assertTrue(d.hoy.refresca())
        assertEquals(n.pendientes.sortedWith(porFecha), d.ve)
        assertEquals(n.eventos, d.hoy.estado.value.valor!!.dias[0].sucesos)
    }

    @Test fun `un evento sale igual antes y despues de contestar, tambien en el mes`() = runBlocking {
        val c = alDia()
        assertTrue(c.meses["2026-11"].refresca())
        for ((de, a) in listOf("10:00" to null, "23:00" to null, "23:30" to null, "22:00" to "00:00", "22:00" to "06:00", null to null)) {
            m.sinRed = true
            c.creaEvento(AgendaEscrito("x", lunes, de?.let(LocalTime::parse), acaba = a?.let(LocalTime::parse)))
            fun ve() = listOf(c.hoy.estado.value.valor!!.dias, c.meses["2026-11"].estado.value.valor!!.dias)
                .map { l -> l.flatMap { x -> x.sucesos.filter { it.titulo == "x" }.map { x.dia to it.copy(id = "", rev = 0, ruta = "") } } }
            val antes = ve()
            assertEquals(antes[0], antes[1])
            m.sinRed = false
            assertTrue(c.casa.vaciaCola())
            assertEquals("$de $a", antes, ve())
            n.eventos.clear()
            assertTrue(c.hoy.refresca() && c.meses["2026-11"].refresca())
        }
        // Sin haber visto nunca un mes, lo apuntado se ve.
        m.sinRed = true
        c.creaEvento(AgendaEscrito("y", LocalDate.parse("2027-02-03"), diez))
        assertFalse(c.meses["2027-02"].refresca())
        val e = c.meses["2027-02"].estado.value.valor!!.dias.single().sucesos.single()
        c.quitaEvento(e)
        assertEquals(0, c.casa.pendientes.value)
    }

    private fun Agenda.evento(titulo: String) = hoy.estado.value.valor!!.dias.firstNotNullOf { d -> d.sucesos.find { it.titulo == titulo } }
    private fun Agenda.eventos() = hoy.estado.value.valor!!.dias.flatMap { d -> d.sucesos.map { d.dia to it.titulo } }

    @Test fun `un evento se cambia sin red, y luego sale`() = runBlocking {
        n.evento("cena", "2026-11-10", "22:00", "01:00", "2026-11-11", notas = "nota")
        n.evento("viaje", "2026-11-12", ultimo = "2026-11-14", notas = "larga…", cortadas = true)
        n.evento("curso", "2026-11-16", "09:00", "14:00", "2026-11-18")
        val c = alDia()
        assertTrue(c.meses["2026-11"].refresca())
        val curso = c.evento("curso")
        assertEquals(listOf(null, "2026-11-14", "2026-11-18"), listOf("cena", "viaje", "curso").map { c.evento(it).escrito().ultimo?.toString() })
        m.sinRed = true
        c.cambiaEvento(c.evento("cena"), c.evento("cena").escrito().copy(titulo = "cena2", dia = lunes.plusDays(5)))
        c.cambiaEvento(c.evento("cena2"), c.evento("cena2").escrito().copy(hora = diez, acaba = LocalTime.NOON, lugar = " Casa ")) // las dos, una
        c.cambiaEvento(c.evento("viaje"), c.evento("viaje").escrito().copy(ultimo = null))
        c.cambiaEvento(curso, curso.escrito().copy(notas = "traer portátil"))
        c.quitaEvento(c.evento("curso"))
        val d = otra()
        assertEquals(listOf("2026-11-12" to "viaje", "2026-11-14" to "cena2"), d.eventos())
        assertFalse(d.hoy.refresca())
        val sinRed = d.evento("cena2") to d.evento("viaje")
        m.sinRed = false
        assertTrue(d.casa.vaciaCola())
        assertEquals(listOf("event.update", "event.update", "event.update", "event.delete"), ops())
        assertEquals(listOf(null, null), s.pedidos.filter { it.op == "agenda/event.update" }.take(2).map { it.texto("notes") }) // no han cambiado
        assertEquals(0, n.choques)
        assertTrue(d.rechazadas.value.isEmpty())
        assertEquals(sinRed, (d.evento("cena2").copy(rev = sinRed.first.rev)) to d.evento("viaje").copy(rev = sinRed.second.rev))
        assertEquals(n.eventos.toSet(), setOf(d.evento("cena2"), d.evento("viaje")))
        assertEquals("nota" to "Casa", d.evento("cena2").let { it.notas to it.lugar })
        // También en el mes, y al volver a pedirlo todo es lo mismo.
        assertEquals(d.eventos(), d.meses["2026-11"].also { it.loGuardado() }.estado.value.valor!!.dias.flatMap { x -> x.sucesos.map { x.dia to it.titulo } })
        val antes = d.eventos()
        assertTrue(d.hoy.refresca())
        assertEquals(antes, d.eventos())
    }

    @Test fun `lo que se cambia de un evento que no ha salido va dentro de el, y nada que un servidor anterior no entienda`() = runBlocking {
        val c = alDia()
        m.sinRed = true
        c.creaEvento(AgendaEscrito("a", lunes, diez))
        c.cambiaEvento(c.evento("a"), c.evento("a").escrito().copy(titulo = "b", hora = LocalTime.of(23, 30), acaba = null))
        c.creaEvento(AgendaEscrito("c", lunes))
        c.quitaEvento(c.evento("c"))
        assertEquals("00:30", c.evento("b").acaba)
        m.sinRed = false
        assertTrue(c.casa.vaciaCola())
        assertEquals(setOf("title", "day", "start", "end"), s.pedidos.single { it.op == "agenda/event.create" }.cuerpo.keys)
        assertEquals(listOf("event.create"), ops())
        assertEquals(n.eventos.single(), c.evento("b"))
    }

    @Test fun `un evento, con la respuesta perdida`() = runBlocking {
        n.evento("a", "2026-11-10", "10:00", "11:00")
        n.evento("b", "2026-11-10")
        val c = alDia()
        n.falla = { Tropiezo.SE_PIERDE }
        c.cambiaEvento(c.evento("a"), c.evento("a").escrito().copy(titulo = "a2"))
        c.quitaEvento(c.evento("b"))
        val d = otra()
        d.cambiaEvento(d.evento("a2"), d.evento("a2").escrito().copy(titulo = "a3")) // detrás de la que no se sabe
        n.falla = { null }
        assertTrue(d.hoy.refresca())
        assertEquals(listOf("a3"), n.eventos.map { it.titulo })
        assertEquals(n.eventos, listOf(d.evento("a3")))
        assertTrue(d.rechazadas.value.isEmpty())
        assertEquals(0, n.choques)
    }

    @Test fun `borrar un evento se deshace`() = runBlocking {
        n.evento("a", "2026-11-10", notas = "nota", ultimo = "2026-11-11")
        val c = alDia()
        c.margen = Duration.ofSeconds(50)
        val a = c.evento("a")
        withContext(Dispatchers.IO) {
            val j = launch { c.quitaEvento(a) }
            withTimeout(20_000) { c.hoy.estado.first { c.eventos().isEmpty() } }
            c.devuelveEvento(a)
            j.cancelAndJoin()
        }
        assertTrue(ops().isEmpty())
        assertEquals(a, c.evento("a"))
        // Si ya ha salido, es otro igual.
        c.margen = Duration.ZERO
        c.quitaEvento(a)
        assertTrue(n.eventos.isEmpty())
        c.devuelveEvento(a)
        assertEquals(a, n.eventos.single().copy(id = a.id, rev = a.rev, ruta = a.ruta))
    }

    @Test fun `si un evento ha cambiado o se ha borrado en otro sitio, decide la persona`() = runBlocking {
        n.evento("a", "2026-11-10", "10:00", "11:00", notas = "una\ndos")
        val c = alDia()
        val a = c.evento("a")
        n.eventos[0] = a.copy(empieza = "12:00", acaba = "13:00", rev = 50)
        c.cambiaEvento(a, a.escrito().copy(titulo = "mio"))
        val no = c.cuenta(c.rechazadas.value.single())
        assertEquals(Triple(AgendaNo.Clase.CHOCA, "mio", "12:00"), Triple(no.clase, no.titulo, no.otro!!.empieza))
        assertEquals("a", c.evento("a").titulo)
        c.laMia(no)
        assertEquals(listOf("mio" to "10:00"), n.eventos.map { it.titulo to it.empieza })
        // Borrar tampoco se lleva lo que otro acaba de cambiar.
        val mio = c.evento("mio")
        n.eventos[0] = mio.copy(rev = 60)
        c.quitaEvento(mio)
        c.cuenta(c.rechazadas.value.single()).let { assertEquals(AgendaNo.Clase.CHOCA to "mio", it.clase to it.titulo); c.laMia(it) }
        assertTrue(n.eventos.isEmpty() && c.eventos().isEmpty())
        // Borrado allí: aquí sigue entero para crearlo otra vez, también con la app cerrada.
        n.eventos += a.copy(rev = 70)
        assertTrue(c.hoy.refresca())
        m.sinRed = true
        c.cambiaEvento(c.evento("a"), a.escrito().copy(titulo = "a2"))
        n.eventos.clear()
        m.sinRed = false
        val d = otra()
        assertTrue(d.hoy.refresca())
        val ido = d.cuenta(d.rechazadas.value.single())
        assertEquals(AgendaNo.Clase.BORRADA to a.escrito().copy(titulo = "a2"), ido.clase to ido.escrito)
        d.recrea(ido, ido.escrito)
        assertEquals(listOf("a2" to "una\ndos"), n.eventos.map { it.titulo to it.notas })
        assertTrue(d.rechazadas.value.isEmpty() && n.tareas.isEmpty())
        // Y el que ahora se repite, a la web.
        n.series += n.eventos.single().id
        d.quitaEvento(d.evento("a2"))
        assertEquals(AgendaNo.Clase.A_LA_WEB, d.cuenta(d.rechazadas.value.single()).clase)
    }

    @Test fun `un vencimiento se cambia en Papeles`() {
        fun evento(mas: String) = entiende(AgendaSuceso.serializer(), """{"id":"1","title":"Caduca: DNI","day":"2026-11-10"$mas}""")
        // Con un servidor anterior trae rev, y se sabe por las notas.
        val viejo = evento(""","rev":3,"notes":"Vencimiento de Papeles. Los datos y los avisos se cambian allí."""")
        assertTrue(viejo.esDePapeles && !viejo.cambiable)
        val nuevo = evento(""","source":"papeles"""")
        assertTrue(nuevo.esDePapeles && !nuevo.cambiable)
        assertTrue(agendaSuceso(nuevo.enTexto()).esDePapeles) // la ficha se guarda entera
        val otro = evento(""","rev":3,"notes":"Mirar el Vencimiento de Papeles."""")
        assertTrue(!otro.esDePapeles && otro.cambiable)
    }

    /** El servidor de antes: no sabe cambiar ni borrar eventos, y no da su rev. Lo que devuelve lo actualiza. */
    private fun anterior(): () -> Unit {
        val sabe = listOf("today.get", "event.update", "event.delete").associate { "agenda/$it" to s.responde.getValue("agenda/$it") }
        listOf("event.update", "event.delete").forEach { s.responde["agenda/$it"] = { mal(404, "not_found", "No existe.") } }
        s.responde["agenda/today.get"] = { p ->
            val eventos = n.eventos.toList()
            n.eventos.replaceAll { it.copy(rev = 0) }
            sabe.getValue("agenda/today.get")(p).also { n.eventos.clear(); n.eventos += eventos }
        }
        return { s.responde.putAll(sabe) }
    }

    @Test fun `con un servidor que no sabe cambiar ni borrar eventos, espera, y sale solo al actualizarlo`() = runBlocking {
        n.evento("a", "2026-11-10", "10:00", "11:00", notas = "nota")
        n.evento("b", "2026-11-10")
        n.pon("t")
        var c = alDia()
        m.sinRed = true
        c.cambiaEvento(c.evento("a"), c.evento("a").escrito().copy(titulo = "a2"))
        c.quitaEvento(c.evento("b"))
        val actualiza = anterior()
        m.sinRed = false
        c = otra()
        assertTrue(c.hoy.refresca())
        assertFalse(c.casa.vaciaCola())
        assertTrue(c.rechazadas.value.isEmpty())
        assertEquals(setOf("ev-1", "ev-2"), c.porMandar.value)
        assertEquals(listOf("a2"), c.eventos().map { it.second })
        // Lo demás de la agenda sigue saliendo.
        c.hecha(c.una("t"))
        assertTrue(n.tareas.single().hecha)
        actualiza()
        c = otra()
        assertTrue(c.hoy.refresca())
        assertTrue(c.casa.vaciaCola())
        assertEquals(listOf("a2" to "nota"), n.eventos.map { it.titulo to it.notas })
        assertEquals(n.eventos.single(), c.evento("a2"))
        assertTrue(c.rechazadas.value.isEmpty() && c.porMandar.value.isEmpty())
        // Uno que un servidor así no da por cambiable.
        n.eventos[0] = n.eventos[0].copy(rev = 0)
        assertTrue(c.hoy.refresca())
        assertFalse(c.evento("a2").cambiable)
    }

    @Test fun `uno recien creado en un servidor de antes se cambia cuando sepa, y no se crea dos veces`() = runBlocking {
        val c = alDia()
        val actualiza = anterior()
        n.falla = { if (it.op == "agenda/event.create") Tropiezo.SE_PIERDE else null }
        c.creaEvento(AgendaEscrito("b", lunes, diez))
        c.cambiaEvento(c.evento("b"), AgendaEscrito("b2", lunes, diez))
        n.falla = { null }
        assertTrue(c.hoy.refresca())
        assertEquals(listOf("b"), n.eventos.map { it.titulo })
        assertEquals(listOf("b2"), c.eventos().map { it.second })
        assertTrue(c.rechazadas.value.isEmpty())
        actualiza()
        assertTrue(c.casa.vaciaCola())
        assertEquals(listOf("b2"), n.eventos.map { it.titulo })
    }

    /** Como lo dejaba la app publicada: sin preguntar si el servidor sabía. */
    private fun rechazadosDeAntes(vararg cuales: AgendaSuceso) {
        val cola = Cola(m.almacen)
        cola.cambia(cuales.flatMap { e ->
            val visto = json.encodeToJsonElement(AgendaSuceso.serializer(), e)
            listOf("event.update" to Papel.CAMBIA, "event.delete" to Papel.QUITA).map { (op, papel) ->
                val cuerpo = buildJsonObject {
                    put("id", e.id)
                    put("if_rev", e.rev)
                    if (papel == Papel.CAMBIA) {
                        put("title", e.titulo + " cambiado")
                        put("day", e.dia)
                    }
                    put("_visto", visto)
                }
                Escritura("agenda/$op", cuerpo, tema = "$op ${e.id}", id = "$op ${e.id}", cosa = e.id, papel = papel, fallos = 1, motivo = "No existe.", no = No("not_found"))
            }
        })
    }

    @Test fun `lo que ya se rechazo con la app de antes no se ofrece crear otra vez, este el evento o no`() = runBlocking {
        val a = n.evento("a", "2026-11-10")
        val lejos = n.evento("lejos", "2027-05-10") // no está en la lista
        alDia()
        rechazadosDeAntes(a, lejos)
        val c = otra()
        assertTrue(c.hoy.refresca())
        val noes = c.rechazadas.value.map(c::cuenta)
        assertEquals(List(4) { AgendaNo.Clase.FALLO }, noes.map { it.clase })
        assertEquals(listOf("a cambiado", "a", "lejos cambiado", "lejos"), noes.map { it.titulo })
        assertEquals(listOf("a", "lejos"), n.eventos.map { it.titulo }) // sin tocarlo, nada
        noes.filter { it.op == "event.update" }.forEach { c.reintenta(it.clave) }
        assertEquals(listOf("a cambiado", "lejos cambiado"), n.eventos.map { it.titulo })
        noes.filter { it.op == "event.delete" }.forEach { c.reintenta(it.clave) }
        assertTrue(n.eventos.isEmpty() && c.rechazadas.value.isEmpty())
        assertTrue("event.create" !in ops())
    }

    @Test fun `lo rechazado de antes, si de verdad se ha borrado, se puede crear otra vez`() = runBlocking {
        val a = n.evento("a", "2026-11-10", notas = "nota")
        val c0 = alDia()
        assertTrue(c0.meses["2026-11"].refresca())
        rechazadosDeAntes(a)
        n.eventos.clear()
        val c = otra()
        c.meses["2026-11"].loGuardado() // un mes que ya no se mira aún lo enseña
        c.rechazadas.value.map(c::cuenta).forEach { c.reintenta(it.clave) }
        val no = c.cuenta(c.rechazadas.value.single())
        assertEquals(AgendaNo.Clase.BORRADA to "a cambiado", no.clase to no.titulo)
        c.recrea(no, no.escrito)
        assertEquals(listOf("a cambiado" to "nota"), n.eventos.map { it.titulo to it.notas })
    }

    @Test fun `al mover el comienzo, dura lo mismo`() {
        assertEquals(LocalTime.of(12, 45), finAgenda(diez, LocalTime.of(10, 45), LocalTime.NOON))
        assertEquals(LocalTime.of(0, 30), finAgenda(LocalTime.of(22, 0), LocalTime.of(23, 0), LocalTime.of(23, 30)))
    }

    @Test fun `dar por hecha se deshace antes de que salga, y despues tambien`() = runBlocking {
        n.pon("a")
        val c = alDia()
        c.margen = Duration.ofSeconds(50)
        withContext(Dispatchers.IO) {
            val j = launch { c.hecha(c.una("a")) }
            withTimeout(20_000) { c.hoy.estado.first { c.una("a").hecha } }
            assertEquals(setOf("id-1"), c.enMargen.value)
            assertFalse(c.casa.vaciaCola())
            assertTrue(ops().isEmpty())
            c.reabre(c.una("a"))
            assertFalse(c.una("a").hecha)
            assertEquals("false", s.pedidos.single { it.op == "agenda/task.done" }.texto("done"))
            j.cancelAndJoin()
        }
        assertTrue(c.enMargen.value.isEmpty())
        c.margen = Duration.ZERO
        val a = c.una("a")
        c.hecha(a)
        assertTrue(n.tareas.single().hecha)
        assertTrue(c.ve.isEmpty())
        // Ya no está en la lista, y sin red se ve otra vez.
        m.sinRed = true
        c.reabre(a)
        assertEquals(listOf("a"), c.ve.map { it.titulo })
        assertEquals(listOf("a"), otra().ve.map { it.titulo })
        m.sinRed = false
        assertTrue(c.casa.vaciaCola())
        assertEquals(n.pendientes, c.ve)
        assertFalse(n.tareas.single().hecha)
    }

    @Test fun `quitar y posponer se deshacen`() = runBlocking {
        n.pon("a", notas = "nota")
        val c = alDia()
        c.margen = Duration.ofSeconds(50)
        withContext(Dispatchers.IO) {
            val a = c.una("a")
            val j = launch { c.quita(a) }
            withTimeout(20_000) { c.hoy.estado.first { c.ve.isEmpty() } }
            c.devuelve(a)
            j.cancelAndJoin()
        }
        assertTrue(ops().isEmpty())
        val a = c.una("a")
        c.mueve(a, lunes, diez)
        assertEquals("2026-11-09" to "10:00", n.tareas.single().let { it.dia to it.hora })
        c.comoEstaba(a) // sin fecha, y con la revisión de ahora
        assertEquals(a.copy(rev = n.tareas.single().rev), n.tareas.single())
        assertTrue(c.rechazadas.value.isEmpty())
        // Sin haber salido, quitarla no manda nada: devolverla es apuntarla otra vez.
        m.sinRed = true
        c.margen = Duration.ZERO
        c.anade(AgendaEscrito("b", lunes))
        val b = c.una("b")
        c.quita(b)
        c.devuelve(b)
        assertEquals(listOf("b", "a"), c.ve.map { it.titulo })
    }

    @Test fun `con la respuesta perdida no se apunta dos veces`() = runBlocking {
        val c = alDia()
        n.falla = { Tropiezo.SE_PIERDE }
        c.anade(AgendaEscrito("a", lunes))
        c.creaEvento(AgendaEscrito("e", lunes, diez))
        val d = otra()
        d.cambia(d.una("a"), AgendaEscrito("a2", lunes, diez))
        assertEquals(listOf("a2"), d.ve.map { it.titulo })
        n.falla = { null }
        assertTrue(d.hoy.refresca())
        assertEquals(listOf("a2" to "10:00"), n.tareas.map { it.titulo to it.hora })
        assertEquals(n.pendientes, d.ve)
        assertEquals(n.eventos, d.hoy.estado.value.valor!!.dias[0].sucesos)
        assertEquals(0, n.choques)
    }

    @Test fun `si ha cambiado en otro sitio, decide la persona`() = runBlocking {
        n.pon("a")
        val c = alDia()
        val a = c.una("a")
        n.tareas[0] = a.copy(titulo = "de otro", rev = 50)
        c.cambia(a, AgendaEscrito("mia"))
        val no = c.cuenta(c.rechazadas.value.single())
        assertEquals(AgendaNo.Clase.CHOCA to "mia", no.clase to no.titulo)
        assertTrue(no.motivo, "«de otro»" in no.motivo)
        assertEquals(listOf("de otro"), c.ve.map { it.titulo })
        c.laMia(no)
        assertEquals(listOf("mia"), n.tareas.map { it.titulo })
        assertTrue(c.rechazadas.value.isEmpty())
        // Si la han hecho en otro sitio, se dice.
        n.tareas[0] = n.tareas[0].copy(hecha = true, rev = 55)
        c.cambia(c.una("mia"), AgendaEscrito("mia2"))
        val hecha = c.cuenta(c.rechazadas.value.single())
        assertTrue(hecha.motivo, "hecha" in hecha.motivo)
        c.descarta(hecha.clave)
        n.tareas[0] = n.tareas[0].copy(hecha = false)
        assertTrue(c.hoy.refresca())
        // Quitar tampoco se lleva lo que otro acaba de cambiar.
        val mia = c.una("mia")
        n.tareas[0] = mia.copy(rev = 60)
        c.quita(mia)
        assertEquals("mia", c.cuenta(c.rechazadas.value.single()).titulo)
        c.laMia(c.cuenta(c.rechazadas.value.single()))
        assertTrue(n.tareas.isEmpty() && c.ve.isEmpty())
    }

    @Test fun `lo que sale con la hoja abierta no choca con ella`() = runBlocking {
        n.pon("a")
        val c = alDia()
        m.sinRed = true
        c.mueve(c.una("a"), lunes, diez)
        val abierta = c.una("a")
        m.sinRed = false
        assertTrue(c.casa.vaciaCola())
        c.cambia(abierta, AgendaEscrito("a2", lunes, diez))
        assertTrue(c.rechazadas.value.isEmpty())
        assertEquals(listOf("a2"), n.tareas.map { it.titulo })
    }

    @Test fun `la que se ha borrado en otro sitio se puede crear otra vez`() = runBlocking {
        n.pon("a")
        n.pon("b")
        val c = alDia()
        n.tareas.removeAt(1)
        c.hecha(c.una("b")) // esta no cuenta nada
        assertTrue(c.rechazadas.value.isEmpty())
        m.sinRed = true
        val d = otra()
        d.mueve(d.una("a"), lunes, diez)
        n.tareas.clear()
        m.sinRed = false
        d.casa.vaciaCola()
        // Con la app cerrada y la lista ya sin ella, sigue sabiendo cuál era.
        val e = otra()
        assertTrue(e.hoy.refresca())
        val no = e.cuenta(e.rechazadas.value.single())
        assertEquals(AgendaNo.Clase.BORRADA to "a", no.clase to no.titulo)
        e.recrea(no, no.escrito)
        assertEquals(listOf(Triple("a", "2026-11-09", "10:00")), n.tareas.map { Triple(it.titulo, it.dia, it.hora) })
        assertTrue(e.rechazadas.value.isEmpty())
        assertEquals(n.pendientes, e.ve)
    }

    @Test fun `si sale sin abrir la agenda, la borrada conserva titulo y notas`() = runBlocking {
        n.pon("a", notas = "una\ndos")
        val c = alDia()
        m.sinRed = true
        c.mueve(c.una("a"), lunes, diez)
        n.tareas.clear()
        m.sinRed = false
        val d = m.otraVez().agenda // la manda el trabajo de fondo: nadie ha leído lo guardado
        d.casa.vaciaCola()
        assertTrue(d.hoy.refresca())
        val no = d.cuenta(d.rechazadas.value.single())
        assertEquals("a" to AgendaEscrito("a", lunes, diez, "una\ndos"), no.titulo to no.escrito)
        d.recrea(no, no.escrito)
        assertEquals(listOf("una\ndos"), n.tareas.map { it.notas })
    }

    @Test fun `lo abierto en una hoja vuelve entero`() {
        val v = formaDe("today.get", AgendaHoy.serializer())
        v.tareas.forEach { assertEquals(it, agendaTarea(it.enTexto())) }
        v.dias.flatMap { it.sucesos }.forEach { assertEquals(it, agendaSuceso(it.enTexto())) }
    }

    @Test fun `la que ahora se repite va a la web, y un alta mala se corrige`() = runBlocking {
        n.pon("a")
        val c = alDia()
        n.series += "id-1"
        c.hecha(c.una("a"))
        val no = c.cuenta(c.rechazadas.value.single())
        assertEquals(Triple(AgendaNo.Clase.A_LA_WEB, "a", "/agenda/evento/1"), Triple(no.clase, no.titulo, no.ruta))
        c.descarta(no.clave)
        c.anade(AgendaEscrito("mala", lunes, diez))
        c.creaEvento(AgendaEscrito("mala", lunes, diez, acaba = LocalTime.NOON, lugar = "Casa"))
        val (t, e) = c.rechazadas.value.map(c::cuenta)
        assertEquals(AgendaEscrito("mala", lunes, diez), t.escrito)
        assertEquals(AgendaEscrito("mala", lunes, diez, acaba = LocalTime.NOON, lugar = "Casa"), e.escrito)
        assertTrue(t.clase == AgendaNo.Clase.ALTA && e.clase == AgendaNo.Clase.ALTA)
        c.corrige(t, t.escrito.copy(titulo = "buena", dia = null))
        c.corrige(e, e.escrito.copy(titulo = "bueno", hora = null))
        assertEquals("buena" to null, n.tareas.last().let { it.titulo to it.dia })
        assertEquals(Triple("bueno", null, "Casa"), n.eventos.single().let { Triple(it.titulo, it.empieza, it.lugar) })
        assertTrue(c.rechazadas.value.isEmpty())
    }

    @Test fun `las notas cortadas no se mandan, y las que no cambian tampoco`() = runBlocking {
        n.pon("a", notas = "igual")
        n.pon("b", notas = "principio…")
        n.tareas[1] = n.tareas[1].copy(cortadas = true)
        val c = alDia()
        c.cambia(c.una("a"), AgendaEscrito("a2", notas = "igual "))
        c.cambia(c.una("b"), AgendaEscrito("b2", notas = "otra"))
        assertTrue(s.pedidos.filter { it.op == "agenda/task.update" }.none { "notes" in it.cuerpo })
        assertEquals(listOf("igual", "principio…"), c.ve.map { it.notas })
    }

    @Test fun `con un servidor anterior no se pierde lo apuntado`() = runBlocking {
        val c = m.unido().agenda
        val sabe = HashMap(s.responde)
        sabe.keys.forEach { s.responde[it] = { mal(404, "not_found") } }
        assertFalse(c.hoy.refresca())
        assertEquals(Fallo.ServidorAnterior, c.hoy.estado.value.fallo)
        c.anade(AgendaEscrito("a"))
        assertEquals(listOf("a"), c.ve.map { it.titulo })
        s.responde.putAll(sabe)
        assertTrue(c.hoy.refresca())
        assertEquals(n.pendientes, c.ve)
    }

    @Test fun `al desvincular a medias no queda nada`() = runBlocking {
        n.pon("a")
        val c = alDia()
        assertTrue(c.meses["2026-11"].refresca())
        val pedido = CountDownLatch(1)
        val sigue = CountDownLatch(1)
        val antes = s.responde.getValue("agenda/task.create")
        s.responde["agenda/task.create"] = { p -> antes(p).also { pedido.countDown(); sigue.await() } }
        withContext(Dispatchers.IO) {
            val j = launch { c.anade(AgendaEscrito("b")) }
            pedido.await()
            c.casa.desvincula()
            sigue.countDown()
            j.join()
        }
        assertNull(c.hoy.estado.value.valor)
        assertNull(c.meses["2026-11"].estado.value.valor)
        assertTrue(m.almacen.ficheros.keys.toString(), m.almacen.ficheros.isEmpty())
    }

    @Test fun `al azar, con cortes y cierres, acaban iguales`() = runBlocking {
        for (semilla in 1..40) Servidor().use { alAzar(semilla, it) }
    }

    private suspend fun alAzar(semilla: Int, s: Servidor) {
        val r = Random(semilla)
        val azar = Random(semilla * 31)
        val m = Movil(s)
        m.unido()
        val n = Secretaria(s)
        repeat(3) { n.pon("t$it") }
        var c = otra(m)
        assertTrue(c.hoy.refresca())
        n.falla = { synchronized(azar) { listOf(Tropiezo.NO_LLEGA, Tropiezo.SE_PIERDE, null, null).random(azar) } }
        val modelo = LinkedHashMap<String, String?>() // lo que ha hecho la persona: título y día
        c.ve.forEach { modelo[it.titulo] = null }
        var i = 10
        val quien = "semilla $semilla"
        repeat(50) { paso ->
            val x = c.ve.randomOrNull(r)
            when (r.nextInt(12)) {
                0, 1 -> "t${i++}".let { modelo[it] = null; c.anade(AgendaEscrito(it)) }
                2, 3 -> x?.let { modelo -= it.titulo; c.hecha(it) }
                4 -> x?.let { c.hecha(it); c.reabre(it) }
                5, 6 -> x?.let { val d = lunes.plusDays(r.nextLong(20)); modelo[it.titulo] = "$d"; c.mueve(it, d, null) }
                7 -> x?.let { modelo["t$i"] = modelo.remove(it.titulo); c.cambia(it, AgendaEscrito("t${i++}", it.dia?.let(LocalDate::parse))) }
                8 -> x?.let { modelo -= it.titulo; c.quita(it) }
                9 -> m.sinRed = !m.sinRed
                10 -> c.hoy.refresca()
                11 -> {
                    m.almacen.leQuedan = r.nextInt(1, 6)
                    c.hoy.refresca()
                    m.almacen.leQuedan = null
                    c = otra(m)
                }
            }
            assertEquals("$quien, paso $paso", modelo.toMap(), c.ve.associate { it.titulo to it.dia })
            assertEquals("$quien, paso $paso", modelo.size, c.ve.size)
        }
        m.sinRed = false
        n.falla = { null }
        assertTrue(quien, c.hoy.refresca())
        assertTrue(quien, c.casa.vaciaCola())
        assertTrue(quien, c.hoy.refresca())
        assertEquals(quien, emptyList<String>(), c.rechazadas.value.map { it.op + it.motivo })
        assertEquals(quien, modelo.toMap(), n.pendientes.associate { it.titulo to it.dia })
        assertEquals(quien, n.pendientes.sortedWith(porFecha), c.ve)
        assertEquals(quien, 0, n.choques)
    }
}
