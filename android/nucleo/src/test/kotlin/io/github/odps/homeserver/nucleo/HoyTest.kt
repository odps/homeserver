package io.github.odps.homeserver.nucleo

import java.time.Duration
import java.time.Instant
import java.time.LocalDateTime
import java.time.ZoneId
import java.util.concurrent.atomic.AtomicInteger
import kotlinx.coroutines.runBlocking
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

private val TODAS = setOf("agenda", "entreno", "habitos", "libros")

private const val AGENDA = """{"day":"2026-03-10","days":[
 {"day":"2026-03-10","entries":[
  {"id":"1","title":"Trabajo","day":"2026-03-10","start":"08:00","end":"15:00","routine":true},
  {"id":"2","title":"Dentista","day":"2026-03-10","start":"17:00","end":"18:00"},
  {"id":"3","title":"Vacaciones","day":"2026-03-09","last_day":"2026-03-12"}]},
 {"day":"2026-03-11","entries":[{"id":"4","title":"Taller","day":"2026-03-11","start":"13:15"}]}],
 "tasks":[{"id":"a","title":"Renovar el carné","day":"2026-03-01"},{"id":"b","title":"Sin fecha"},{"id":"c","title":"Hecha","day":"2026-03-01","done":true}]}"""

private const val HABITOS = """{"today":"2026-03-10","habits":[
 {"id":"1","name":"Leer","kind":"yes_no","freq":"daily","marks":[{"day":"2026-03-10","amount":1}]},
 {"id":"2","name":"Agua","kind":"amount","target":8,"freq":"daily","marks":[{"day":"2026-03-10","amount":3}]},
 {"id":"3","name":"Lunes","kind":"yes_no","freq":"weekdays","weekdays":[1]},
 {"id":"4","name":"Correr","kind":"yes_no","freq":"weekly","times":3},
 {"id":"5","name":"Diario","kind":"yes_no","freq":"weekly","times":7},
 {"id":"6","name":"Viejo","archived":true,"freq":"daily"}]}"""

private const val RUTINA = """{"day":"2026-03-10","week":[{"day":"2026-03-10","routine_id":"r2"},{"day":"2026-03-11","routine_id":"r1"}],"routines":[{"id":"r1","name":"Pierna"},{"id":"r2","name":"Torso"}]}"""

class HoyTest {
    private val s = Servidor()
    private val m = Movil(s)

    @After fun cierra() = s.close()

    private fun a(hora: String, dia: String = "2026-03-10"): Instant = LocalDateTime.parse("${dia}T$hora").atZone(ZoneId.of("Europe/Madrid")).toInstant()
    private fun <T> nada() = Estado<T>(null, null, cargando = false, fallo = null)
    private fun <T> de(v: T?, cuando: Instant) = Estado(v, cuando, cargando = false, fallo = null)

    private fun lineas(
        ahora: Instant, agenda: String? = null, entreno: String? = null, habitos: String? = null, libros: String? = null, cuando: Instant = ahora, apps: Set<String> = TODAS, soloHoras: Boolean = false,
    ) = lineasDeHoy(
        agenda?.let { de(entiende(AgendaHoy.serializer(), it), cuando) } ?: nada(),
        entreno?.let { de(entiende(EntrenoHoy.serializer(), it), cuando) } ?: nada(),
        habitos?.let { h -> de(entiende(HabitosPantalla.serializer(), h).let { v -> v.copy(habitos = v.habitos.map { it.recibido(v.hoy) }) }, cuando) } ?: nada(),
        libros?.let { de(entiende(LibrosInicio.serializer(), it), cuando) } ?: nada(), apps, ahora, soloHoras,
    )

    private fun List<LineaHoy>.dichas() = map { "${it.cuando}|${it.texto}${if (it.mal) "|mal" else ""}" }

    /** Los mismos casos que TestLineasDeHoy, en internal/gateway/hoy_test.go. Allí, «2 tareas vencidas» va en dos trozos. */
    @Test fun `dice lo mismo que la web`() {
        val vencida = "vencida|Renovar el carné|mal"
        fun agenda(hora: String, que: String = AGENDA) = lineas(a(hora), agenda = que).dichas()
        assertEquals(listOf("17:00|Dentista", vencida), agenda("09:00"))
        assertEquals(listOf("ahora|Dentista", vencida), agenda("17:30"))
        assertEquals(listOf("hoy|Vacaciones", vencida), agenda("19:00"))
        assertEquals(listOf("mañana|Taller, a las 13:15", vencida), agenda("19:00", AGENDA.replace("\"last_day\":\"2026-03-12\"", "\"start\":\"10:00\",\"end\":\"11:00\"")))
        assertEquals(
            listOf("9:30|c", "|2 tareas vencidas|mal"),
            agenda("09:00", """{"tasks":[{"id":"1","title":"a","day":"2026-03-10","time":"08:30"},{"id":"2","title":"b","day":"2026-03-09"},{"id":"3","title":"c","day":"2026-03-10","time":"09:30"}]}"""),
        )
        assertEquals(emptyList<String>(), agenda("09:00", """{"day":"2026-03-10","days":[],"tasks":[]}"""))

        fun entreno(que: String) = lineas(a("09:00"), entreno = que).dichas()
        assertEquals(listOf("hoy|Toca Torso"), entreno(RUTINA))
        assertEquals(listOf("ahora|Entreno a medias"), entreno("""{"day":"2026-03-10","session":{"day":"2026-03-10","started_at":"2026-03-10T08:00:00Z"}}"""))
        assertEquals(emptyList<String>(), entreno(RUTINA.dropLast(1) + ""","session":{"day":"2026-03-10","started_at":"2026-03-10T07:00:00Z","finished_at":"2026-03-10T08:00:00Z"}}"""))
        assertEquals(emptyList<String>(), entreno("""{"day":"2026-03-10","week":[{"day":"2026-03-10"}],"routines":[{"id":"r1","name":"Pierna"}]}"""))

        assertEquals(listOf("1 de 3|Faltan Agua y Diario"), lineas(a("09:00"), habitos = HABITOS).dichas())
        assertEquals(listOf("42 %|La isla"), lineas(a("09:00"), libros = libro(0.42)).dichas())
        assertEquals(emptyList<String>(), lineas(a("09:00"), libros = libro(1.0)).dichas())
        assertEquals(emptyList<String>(), lineas(a("09:00"), libros = """{"reading":[{"id":"1","title":"La isla"}]}""").dichas())
    }

    @Test fun `de un plan solo se dice lo que toca hoy`() {
        fun plan(estado: String, dia: Int, rutina: String = ""","routine_id":"r"""") = lineas(
            a("09:00"), // martes
            entreno = """{"day":"2026-03-10","week":[{"day":"2026-03-10"$rutina},{"day":"2026-03-12","routine_id":"r"}],"plan":{"name":"x","weeks":6,"starts":"${if (estado == "waiting") "2026-03-12" else "2026-03-02"}","state":"$estado"},
            "routines":[{"id":"r","name":"Torso","days":[$dia],"in_plan":true,"items":[{"exercise":"a","name":"A","sets":3}]}]}""",
        ).dichas()
        assertEquals(listOf("hoy|Toca Torso"), plan("running", 2))
        assertEquals(emptyList<String>(), plan("running", 4)) // de un servidor anterior: hoy se descansa
        assertEquals(emptyList<String>(), plan("waiting", 2))
        assertEquals(emptyList<String>(), plan("running", 4, rutina = ""))
    }

    private fun libro(parte: Double) = """{"reading":[{"id":"1","title":"La isla","progress":{"location":"x","fraction":$parte,"at":"2026-03-09T08:00:00Z"}}]}"""

    @Test fun `tres como mucho, por su orden, y solo las de la cuenta`() {
        val ahora = a("09:00")
        fun todo(apps: Set<String>) = lineas(ahora, AGENDA, RUTINA, HABITOS, libro(0.42), apps = apps).map { it.app }
        assertEquals(listOf("agenda", "agenda", "entreno"), todo(TODAS))
        assertEquals(listOf("entreno", "habitos", "libros"), todo(TODAS - "agenda"))
        assertEquals(emptyList<String>(), todo(emptySet()))
    }

    @Test fun `lo de ayer no se dice como si fuera de hoy`() {
        val ahora = a("09:00", "2026-03-11")
        val ayer = a("21:30")
        // Lo que tocaba ayer, y lo que faltaba, no se sabe si toca hoy.
        assertEquals(emptyList<LineaHoy>(), lineas(ahora, entreno = RUTINA, habitos = HABITOS, cuando = ayer))
        // Lo de la agenda lleva su día: el dentista ya fue, y el taller era para hoy. Pero se dice de cuándo es.
        val l = lineas(ahora, agenda = AGENDA, libros = libro(0.42), cuando = ayer)
        assertEquals(listOf("13:15|Taller", "vencida|Renovar el carné|mal", "42 %|La isla"), l.dichas())
        assertEquals(ayer, l.deOtroDia(ahora))
        assertNull(lineas(ahora, agenda = AGENDA, cuando = ahora.minusSeconds(3600)).deOtroDia(ahora))
        assertNull(lineas(ahora, libros = libro(0.42), cuando = ayer).deOtroDia(ahora)) // por dónde va no caduca
        // Con la agenda de hace un mes no queda nada que decir de hoy, menos lo vencido.
        assertEquals(listOf("vencida|Renovar el carné|mal"), lineas(a("09:00", "2026-04-20"), agenda = AGENDA, cuando = ayer).dichas())
    }

    @Test fun `un documento no sale por la agenda`() {
        val papel = """{"day":"2026-03-10","days":[{"day":"2026-03-10","entries":[{"id":"1","title":"Caduca: DNI","day":"2026-03-10","notes":"Vencimiento de Papeles. Los datos y los avisos se cambian allí."}]}]}"""
        assertEquals(emptyList<LineaHoy>(), lineas(a("09:00"), agenda = papel))
        // Con las notas cambiadas, lo dice el servidor. Y vale también para una tarea.
        val marcado = """{"day":"2026-03-10","days":[{"day":"2026-03-10","entries":[{"id":"1","title":"Caduca: DNI","day":"2026-03-10","notes":"Otra cosa","source":"papeles"}]}],
            "tasks":[{"id":"2","title":"Renovar el DNI","day":"2026-03-10","source":"papeles"},{"id":"3","title":"Pedir cita para el DNI","day":"2026-03-01","source":"papeles"}]}"""
        assertEquals(emptyList<LineaHoy>(), lineas(a("09:00"), agenda = marcado))
        assertEquals(2, lineas(a("09:00"), agenda = marcado.replace("papeles", "otra")).size)
    }

    @Test fun `solo las horas no dice ni titulos ni nombres`() {
        fun solo(hora: String, agenda: String? = null, entreno: String? = null, habitos: String? = null, libros: String? = null) = lineas(a(hora), agenda, entreno, habitos, libros, soloHoras = true).dichas()
        assertEquals(listOf("17:00|Una cita", "|Una tarea vencida|mal"), solo("09:00", AGENDA))
        assertEquals("ahora|Una cita", solo("17:30", AGENDA).first())
        assertEquals("hoy|Una cita", solo("19:00", AGENDA).first())
        val tareas = """{"tasks":[{"id":"1","title":"a","day":"2026-03-10","time":"08:30"},{"id":"2","title":"b","day":"2026-03-09"},{"id":"3","title":"c","day":"2026-03-10","time":"09:30"}]}"""
        assertEquals(listOf("9:30|Una tarea", "|2 tareas vencidas|mal"), solo("09:00", tareas))
        assertEquals(listOf("mañana|Una cita, a las 13:15"), solo("09:00", """{"days":[{"day":"2026-03-11","entries":[{"id":"4","title":"Taller","day":"2026-03-11","start":"13:15"}]}]}"""))
        assertEquals(listOf("hoy|Toca entrenar", "1 de 3|Faltan 2 hábitos", "42 %|Un libro a medias"), solo("09:00", entreno = RUTINA, habitos = HABITOS, libros = libro(0.42)))
        assertEquals(listOf("0 de 1|Falta un hábito"), solo("09:00", habitos = """{"today":"2026-03-10","habits":[{"id":"2","name":"Agua","kind":"yes_no","freq":"daily"}]}"""))
    }

    private fun con(vararg apps: String) = """{"user":"luis","name":"Luis","apps":[${apps.joinToString(",") { """{"id":"$it","title":"$it"}""" }}],"unread":0,"web":true}"""

    @Test fun `lo de hoy se ve sin red, y con una app caida sale lo de las otras`() = runBlocking {
        s.responde["hub/home.get"] = { p -> bien(con("agenda", "entreno", "libros", "gastos", "papeles")).takeIf { p.token in s.valen } }
        s.responde["entreno/today.get"] = { mal(503, "unavailable") }
        val h = m.unido()
        h.refrescaHoy()
        assertNotNull(h.agenda.hoy.estado.value.valor)
        assertNotNull(h.libros.inicio.estado.value.valor)
        assertNull(h.entreno.hoy.estado.value.valor)
        assertTrue(s.de("habitos/today.get").isEmpty()) // no es de la cuenta
        val cuantas = s.de("agenda/today.get").size
        h.refrescaHoy() // al volver de otra pantalla
        assertEquals(cuantas, s.de("agenda/today.get").size)
        h.refrescaHoy(ya = true)
        assertEquals(cuantas + 1, s.de("agenda/today.get").size)

        m.sinRed = true
        val cuando = m.reloj.ahora
        m.reloj.ahora += Duration.ofMinutes(5)
        val otra = m.otraVez()
        otra.refrescaHoy()
        assertEquals(cuando, otra.agenda.hoy.estado.value.de)
        assertEquals(Fallo.SinRed, otra.agenda.hoy.estado.value.fallo)
    }

    @Test fun `de fondo se baja lo de cada app, y no lo que no toca`() = runBlocking {
        val dentro = AtomicInteger()
        val tope = AtomicInteger()
        s.responde["hub/home.get"] = { p -> bien(con("agenda", "entreno", "habitos", "libros", "casa", "coche", "series", "gastos", "papeles", "cartera", "dossier")).takeIf { p.token in s.valen } }
        listOf("agenda/today.get", "entreno/today.get", "habitos/today.get", "libros/library.get", "casa/today.get", "coche/car.get").forEach { op ->
            s.responde[op] = {
                tope.accumulateAndGet(dentro.incrementAndGet(), ::maxOf)
                Thread.sleep(40)
                dentro.decrementAndGet()
                null
            }
        }
        val h = m.unido()
        assertTrue(h.ronda({ true }) { error("contesta") })
        assertEquals(m.reloj.ahora, h.fondo)
        assertTrue(tope.get() <= 2)
        assertEquals(
            setOf("agenda", "casa", "coche", "entreno", "habitos", "libros", "series"),
            s.pedidos.map { it.op.substringBefore('/') }.toSet() - "hub",
        )
        // La segunda vez no ha cambiado nada, y es de ahora.
        m.reloj.ahora += Duration.ofHours(6)
        s.pedidos.clear()
        h.ronda({ true }) { error("contesta") }
        assertNotNull(s.de("agenda/today.get").single().siNoEs)
        assertEquals(m.reloj.ahora, h.agenda.hoy.estado.value.de)
    }

    @Test fun `el servidor caido se dice una vez, a las doce horas`() = runBlocking {
        val h = m.unido()
        val dichos = ArrayList<Instant>()
        val desde = m.reloj.ahora
        assertTrue(h.ronda({ true }, dichos::add))
        s.responde["hub/home.get"] = { mockwebserver3.MockResponse.Builder().code(502).addHeader("Content-Type", "text/html").body("túnel").build() }
        s.responde["hub/device.challenge"] = s.responde["hub/home.get"]!!
        suspend fun alas(horas: Long, n: Homeserver = h, internet: Boolean = true): Boolean {
            m.reloj.ahora = desde + Duration.ofHours(horas)
            return n.ronda({ internet }, dichos::add)
        }
        assertFalse(alas(6))
        assertFalse(alas(7))
        assertEquals(emptyList<Instant>(), dichos)
        alas(13, internet = false) // lo que falta es Internet
        assertEquals(emptyList<Instant>(), dichos)
        alas(13, m.otraVez()) // y cerrando la app
        assertEquals(listOf(desde), dichos)
        val otra = m.otraVez()
        assertEquals(desde, otra.sinContestar.value)
        alas(20, otra)
        assertEquals(1, dichos.size)

        // Vuelve: se quita, y la siguiente caída se cuenta desde cero.
        s.responde.clear()
        assertTrue(alas(21, otra))
        assertNull(otra.sinContestar.value)
        assertEquals(desde + Duration.ofHours(21), otra.contesto)
    }

    @Test fun `tras dias sin red, el primer fallo no es que se haya caido`() = runBlocking {
        val h = m.unido()
        h.ronda({ true }) { error("contesta") }
        val desde = m.reloj.ahora
        m.sinRed = true
        m.reloj.ahora = desde + Duration.ofDays(3)
        assertFalse(h.ronda({ true }) { error("aún no") })
        m.reloj.ahora += Duration.ofHours(1)
        var dicho: Instant? = null
        h.ronda({ true }) { false } // no se ha podido enseñar: que se diga cuando se pueda
        h.ronda({ true }) { dicho = it; true }
        assertEquals(desde, dicho)
    }

    @Test fun `una app caida, o un no, es que el servidor contesta`() = runBlocking {
        val h = m.unido()
        s.responde["hub/home.get"] = { mal(500, "internal") }
        repeat(4) {
            m.reloj.ahora += Duration.ofHours(6)
            assertTrue(h.ronda({ true }) { error("contesta") })
        }
    }

    @Test fun `al desvincular no queda nada`() = runBlocking {
        s.responde["hub/home.get"] = { p -> bien(con("agenda", "libros")).takeIf { p.token in s.valen } }
        val h = m.unido()
        h.ronda({ true }) { false }
        assertTrue(h.paraBuscar().isNotEmpty())
        h.desvincula()
        assertTrue(m.almacen.ficheros.isEmpty())
        assertNull(h.contesto)
        assertNull(h.fondo)
        assertEquals(emptyList<Hallazgo>(), h.paraBuscar())
        assertTrue(h.ronda({ true }) { error("sin cuenta") })
    }
}
