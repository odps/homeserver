package io.github.odps.homeserver.nucleo

import java.time.DayOfWeek
import java.time.Instant
import java.time.LocalDate
import java.time.ZoneId
import java.time.temporal.TemporalAdjusters
import java.util.concurrent.CompletableFuture
import java.util.concurrent.CountDownLatch
import java.util.concurrent.TimeUnit
import kotlin.random.Random
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlinx.coroutines.runBlocking
import kotlinx.coroutines.withContext
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonNull
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.put
import mockwebserver3.MockResponse
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

private val MADRID = ZoneId.of("Europe/Madrid")
private val HOY = LocalDate.parse("2026-11-12") // jueves, como en los ejemplos
private val AYER = HOY.minusDays(1)

private enum class Mal { NO_LLEGA, SE_PIERDE, QUINIENTOS }

/** Los hábitos en el servidor: idempotencia, `at`, `note_was`, revisiones y rachas, como en apps/habitos. */
private class Rutina(private val s: Servidor, private val reloj: RelojDePrueba) {
    class Suyo(val id: String, var campos: JsonObject, var rev: Long, val creado: LocalDate, val marcas: MutableMap<LocalDate, Double> = HashMap(), val horas: MutableMap<LocalDate, Instant> = HashMap()) {
        val nombre get() = campos.texto("name")!!
        val semanal get() = campos.texto("freq") == "weekly"
        val meta get() = if (campos.texto("kind") == "amount") campos.texto("target")!!.toDouble() else 1.0
        fun hecho(d: LocalDate) = (marcas[d] ?: 0.0) >= meta
        fun toca(d: LocalDate) = campos.texto("freq") != "weekdays" || (campos["weekdays"] as JsonArray).any { (it as JsonPrimitive).content == "${d.dayOfWeek.value}" }
    }

    val hay = mutableListOf<Suyo>()
    val diario = HashMap<LocalDate, JsonObject>()
    private val claves = HashMap<String, Pair<String, String>>()
    private var rev = 0L

    /** Claves repetidas con otro cuerpo: no puede haber ninguna. */
    @Volatile var choques = 0
    @Volatile var falla: (Pedido) -> Mal? = { null }
    private val hoy get() = reloj.ahora.atZone(MADRID).toLocalDate()

    init {
        listOf("today.get", "habit.create", "habit.update", "mark.set", "entry.set").forEach { op ->
            s.responde["habitos/$op"] = { p -> if (p.token !in s.valen) null else contesta(p) }
        }
    }

    fun pon(nombre: String, resto: String = """"kind":"yes_no","freq":"daily"""", creado: LocalDate = HOY.minusDays(40)) = synchronized(this) {
        Suyo("id-${++rev}", json.parseToJsonElement("""{"name":"$nombre",$resto}""").jsonObject, rev, creado).also { hay += it }
    }

    /** Como en apps/habitos/rachas.go: del principio a hoy. */
    fun rachas(h: Suyo): Pair<Int, Int> {
        var va = 0
        var mejor = 0
        val desde = minOf(h.creado, h.marcas.keys.minOrNull() ?: h.creado)
        fun lunes(d: LocalDate) = d.with(TemporalAdjusters.previousOrSame(DayOfWeek.MONDAY))
        var d = if (h.semanal) lunes(desde) else desde
        while (d <= hoy) {
            val hecho = if (h.semanal) (0L..6).count { d.plusDays(it) <= hoy && h.hecho(d.plusDays(it)) } >= h.campos.texto("times")!!.toInt() else h.hecho(d)
            if (h.semanal || h.toca(d)) {
                if (hecho) mejor = maxOf(mejor, ++va) else if (d != if (h.semanal) lunes(hoy) else hoy) va = 0
            }
            d = d.plusDays(if (h.semanal) 7 else 1)
        }
        return va to mejor
    }

    private fun a(h: Suyo) = buildJsonObject {
        h.campos.forEach { (k, v) -> put(k, v) }
        put("id", h.id)
        put("rev", h.rev)
        if (h.campos.texto("kind") == "amount") put("step", 1)
        put("start", "${minOf(h.creado, h.marcas.keys.minOrNull() ?: h.creado)}")
        val (va, mejor) = rachas(h)
        put("streak", va)
        put("best", mejor)
        put("marks", JsonArray(h.marcas.filter { it.key > hoy.minusDays(14) }.toSortedMap().map { (d, n) -> buildJsonObject { put("day", "$d"); put("amount", n) } }))
    }

    /** Como lo ve el móvil recién pedido. */
    fun visto(h: Suyo) = json.decodeFromJsonElement(Habito.serializer(), a(h)).recibido(hoy)

    private fun contesta(p: Pedido): MockResponse = synchronized(this) {
        if (p.op == "habitos/today.get") return bien(buildJsonObject {
            put("today", "$hoy")
            put("from", "${hoy.minusDays(13)}")
            put("habits", JsonArray(hay.filter { "archived" !in it.campos }.map(::a)))
            put("entries", JsonArray(diario.toSortedMap().values.toList()))
        }.toString())
        check("nuevo-" !in p.cuerpo.toString()) { "un id provisional ha llegado al servidor" }
        check(p.cuerpo.values.none { it is JsonNull })
        val tunel = MockResponse.Builder().code(502).addHeader("Content-Type", "text/html").body("<h1>502</h1>").build()
        val que = falla(p)
        if (que == Mal.NO_LLEGA) return tunel
        if (que == Mal.QUINIENTOS) return mal(500, "internal")
        val cuerpo = p.op + p.cuerpo
        val r = claves[p.clave!!]?.let { (antes, r) -> if (antes == cuerpo) bien(r) else mal(422, "idempotency_key_reused").also { choques++ } }
            ?: haz(p).let { x -> if (x is MockResponse) x else bien(x.toString()).also { claves[p.clave] = cuerpo to x.toString() } }
        if (que == Mal.SE_PIERDE) tunel else r
    }

    private fun haz(p: Pedido): Any {
        fun campos() = JsonObject(p.cuerpo - "id" - "if_rev")
        fun repetido(id: String?) = hay.any { it.id != id && it.nombre.equals(p.texto("name"), ignoreCase = true) }
        val yaHay = mal(400, "invalid_input", "Ya tienes un hábito con ese nombre.")
        fun uno(h: Suyo) = JsonObject(mapOf("habit" to a(h)))
        when (p.op) {
            "habitos/habit.create" -> {
                if (repetido(null)) return yaHay
                return uno(Suyo("id-${++rev}", campos(), rev, hoy).also { hay += it })
            }
            "habitos/habit.update" -> {
                val h = hay.find { it.id == p.texto("id") } ?: return mal(404, "not_found", "No existe.")
                val visto = p.texto("if_rev")?.toLong()
                if (visto != null && visto != h.rev) return MockResponse.Builder().code(409).addHeader("Content-Type", "application/json")
                    .body("""{"error":{"code":"conflict","message":"Ha cambiado desde que lo abriste.","details":{"current":${a(h)}}}}""").build()
                if (repetido(h.id)) return yaHay
                h.campos = campos()
                h.rev = ++rev
                return uno(h)
            }
            "habitos/mark.set" -> {
                val h = hay.find { it.id == p.texto("habit_id") } ?: return JsonObject(emptyMap())
                val d = LocalDate.parse(p.texto("day"))
                val at = Instant.parse(p.texto("at"))
                if ((h.horas[d] ?: Instant.MIN) <= at) {
                    val n = p.texto("amount")!!.toDouble()
                    if (n > 0) h.marcas[d] = n else h.marcas -= d
                    if (n > 0) h.horas[d] = at else h.horas -= d
                }
                return uno(h)
            }
            else -> {
                val d = LocalDate.parse(p.texto("day"))
                val e = HashMap<String, JsonElement>(diario[d] ?: mapOf("day" to JsonPrimitive("$d")))
                (p.cuerpo - "day" - "note_was" - "note").forEach { (k, v) ->
                    if ((v as? JsonPrimitive)?.content in setOf("0", "-1.0") || v is JsonArray && v.isEmpty()) e -= k else e[k] = v
                }
                p.texto("note")?.let { mia ->
                    val esta = (e["note"] as? JsonPrimitive)?.content.orEmpty()
                    val queda = if (esta.isEmpty() || esta == p.texto("note_was")) mia else if (mia.isEmpty() || mia == esta) esta else "$esta\n\n$mia"
                    if (queda.length > 4000) return mal(400, "invalid_input", "La nota es demasiado larga.")
                    if (queda.isEmpty()) e -= "note" else e["note"] = JsonPrimitive(queda)
                }
                if (e.size == 1) diario -= d else diario[d] = JsonObject(e)
                return JsonObject(diario[d]?.let { mapOf("entry" to it) }.orEmpty())
            }
        }
    }
}

class HabitosTest {
    private val s = Servidor()
    private val m = Movil(s).apply { reloj.ahora = Instant.parse("2026-11-12T09:00:00Z") }

    @After fun cierra() = s.close()

    private val Habitos.ve get() = pantalla.estado.value.valor!!
    private fun Habitos.uno(nombre: String) = ve.habitos.single { it.nombre == nombre }
    private fun de(op: String) = s.de("habitos/$op")
    private suspend fun otra(m: Movil = this.m) = m.otraVez().habitos.also { it.pantalla.loGuardado() }

    private suspend fun Rutina.abre(m: Movil = this@HabitosTest.m): Habitos = m.unido().habitos.also { assertTrue(it.pantalla.refresca()) }

    private val siNo = HabitoDatos("Leer", tipo = HabitosTipo.SI_NO, cada = HabitosCada.DIA)

    @Test fun `el ejemplo del servidor se entiende, y las cuentas salen iguales`() = runBlocking {
        val h = m.unido().habitos
        assertTrue(h.pantalla.refresca())
        assertEquals(HOY, h.hoy)
        val v = h.ve
        val dadas = (json.parseToJsonElement(fixture("habitos/today.get")).jsonObject["habits"] as JsonArray).map { it.jsonObject }
        assertEquals(dadas.map { it.texto("streak") }, v.habitos.map { "${it.racha(HOY)}" })
        assertEquals(dadas.map { it.texto("week_done") }, v.habitos.map { "${it.hechosEnSemana(HOY)}" })
        assertEquals(dadas.map { it.texto("week_total") }, v.habitos.map { "${it.porSemana}" })
        // Repasar inglés no toca los jueves, y correr puede esperar: quedan mañana y el finde.
        assertEquals(listOf(true, true, true, false, true), v.habitos.map { it.toca(HOY) })
        assertEquals(0 to 3, v.cuenta(HOY))
        assertEquals(listOf(3, 6.0, listOf("casa")), v.diario(HOY).run { listOf(energia, sueno, etiquetas) })
        assertEquals(HabitosDiario(HOY.minusDays(5)), v.diario(HOY.minusDays(5)))
        // Lo que se manda es lo que dice el ejemplo.
        s.pedidos.clear()
        h.toca("019b5a60-0000-7000-8000-000000000001", HOY)
        assertEquals("""{"habit_id":"019b5a60-0000-7000-8000-000000000001","day":"2026-11-12","amount":4.0,"at":"2026-11-12T09:00:00Z"}""", de("mark.set").single().cuerpo.toString())
        s.responde["habitos/today.get"] = { p -> if (p.token !in s.valen) null else bien(fixture("habitos/today.get-vacia")) }
        assertTrue(h.pantalla.refresca())
        assertEquals(0 to 0, h.ve.cuenta(HOY))
    }

    @Test fun `uno semanal solo cuenta como pendiente cuando ya no puede esperar`() {
        val n = Rutina(s, m.reloj)
        val suyo = n.pon("Correr", """"kind":"yes_no","freq":"weekly","times":3""")
        suyo.marcas[HOY.minusDays(3)] = 1.0 // lunes
        fun cuenta(d: LocalDate) = HabitosPantalla(HOY, listOf(n.visto(suyo))).cuenta(d)
        assertEquals(0 to 0, cuenta(HOY)) // faltan dos, y quedan cuatro días
        assertEquals(0 to 0, cuenta(HOY.plusDays(1)))
        assertEquals(0 to 1, cuenta(HOY.plusDays(2)))
        assertEquals(1 to 1, cuenta(HOY.minusDays(3)))
        assertEquals(0 to 1, cuenta(HOY.minusDays(4))) // el domingo pasado, y no llegó
        assertEquals(0 to 0, cuenta(HOY.minusDays(11))) // el otro: de esa semana no están todas las marcas
    }

    @Test fun `el dia es el de Madrid`() = runBlocking {
        val h = m.unido().habitos
        m.reloj.ahora = Instant.parse("2026-11-11T23:30:00Z")
        assertEquals(HOY, h.hoy)
    }

    @Test fun `sin red se marca, aguanta cerrar la app y sale una vez con la hora del ultimo toque`() = runBlocking {
        val n = Rutina(s, m.reloj)
        val leer = n.pon("Leer").id
        val agua = n.pon("Agua", """"kind":"amount","target":8,"unit":"vasos","freq":"daily"""").id
        val h = n.abre()
        m.sinRed = true
        h.toca(leer, HOY)
        repeat(3) { h.toca(agua, HOY) }
        h.toca(leer, AYER)
        m.reloj.ahora = m.reloj.ahora.plusSeconds(60)
        h.toca(leer, HOY)
        h.toca(leer, HOY)
        val d = otra()
        assertEquals(h.ve, d.ve)
        assertTrue(d.uno("Leer").hecho(HOY))
        assertEquals(3.0, d.uno("Agua").cantidad(HOY), 0.0)
        assertEquals(2, d.uno("Leer").racha(HOY))
        assertFalse(d.pantalla.refresca())
        m.sinRed = false
        assertTrue(d.casa.vaciaCola())
        assertEquals(listOf(leer to "2026-11-12", agua to "2026-11-12", leer to "2026-11-11"), de("mark.set").map { it.texto("habit_id") to it.texto("day") })
        assertEquals("2026-11-12T09:01:00Z", de("mark.set")[0].texto("at"))
        assertEquals(mapOf(HOY to 1.0, AYER to 1.0), n.hay[0].marcas)
        assertEquals(2, d.uno("Leer").racha(HOY))
    }

    @Test fun `dos toques muy seguidos suman dos`() = runBlocking {
        val n = Rutina(s, m.reloj)
        val agua = n.pon("Agua", """"kind":"amount","target":8,"freq":"daily"""").id
        val h = n.abre()
        withContext(Dispatchers.IO) { repeat(10) { launch { h.toca(agua, HOY) } } }
        assertTrue(h.casa.vaciaCola())
        assertEquals(10.0, n.hay[0].marcas[HOY]!!, 0.0) // pasarse vale
        h.pon(agua, HOY, 2.5)
        assertEquals(2.5, h.uno("Agua").cantidad(HOY), 0.0)
        h.pon(agua, HOY, 0.0)
        assertNull(n.hay[0].marcas[HOY])
    }

    @Test fun `avisa en cuanto esta en el disco, sin esperar a la red`() = runBlocking {
        val n = Rutina(s, m.reloj)
        val leer = n.pon("Leer").id
        val h = n.abre()
        val sigue = CountDownLatch(1)
        val como = s.responde.getValue("habitos/mark.set")
        s.responde["habitos/mark.set"] = { p -> sigue.await(); como(p) }
        val enDisco = CompletableFuture<Boolean>()
        withContext(Dispatchers.IO) {
            val j = launch { h.toca(leer, HOY) { enDisco.complete("mark.set" in m.almacen.lee("cola")!!.decodeToString()) } }
            assertTrue(enDisco.get(20, TimeUnit.SECONDS)) // y el servidor aún no ha contestado
            assertTrue(j.isActive)
            sigue.countDown()
            j.join()
        }
        assertTrue(n.hay[0].hecho(HOY))
    }

    @Test fun `una marca de antes no pisa la que se puso despues en la web`() = runBlocking {
        val n = Rutina(s, m.reloj)
        val agua = n.pon("Agua", """"kind":"amount","target":8,"freq":"daily"""")
        val h = n.abre()
        m.sinRed = true
        h.pon(agua.id, HOY, 3.0)
        agua.marcas[HOY] = 5.0
        agua.horas[HOY] = m.reloj.ahora.plusSeconds(3600)
        m.sinRed = false
        assertTrue(h.casa.vaciaCola())
        assertEquals(5.0, h.uno("Agua").cantidad(HOY), 0.0)
    }

    @Test fun `con la respuesta perdida se repite igual, y lo de despues va detras`() = runBlocking {
        val n = Rutina(s, m.reloj)
        val leer = n.pon("Leer").id
        val h = n.abre()
        n.falla = { Mal.SE_PIERDE }
        h.toca(leer, HOY)
        h.toca(leer, HOY)
        assertFalse(h.uno("Leer").hecho(HOY))
        n.falla = { null }
        assertTrue(otra().casa.vaciaCola())
        assertEquals(listOf("1.0", "0.0"), de("mark.set").distinctBy { it.clave }.map { it.texto("amount") })
        assertEquals(0, n.choques)
        assertNull(n.hay[0].marcas[HOY])
    }

    @Test fun `uno borrado o archivado en la web se va sin decir nada`() = runBlocking {
        val n = Rutina(s, m.reloj)
        val a = n.pon("a")
        val b = n.pon("b")
        val h = n.abre()
        m.sinRed = true
        h.toca(a.id, HOY)
        h.toca(b.id, HOY)
        n.hay.remove(a)
        b.campos = JsonObject(b.campos + ("archived" to JsonPrimitive(true)))
        m.sinRed = false
        assertTrue(h.casa.vaciaCola())
        assertEquals(emptyList<Habito>(), h.ve.habitos)
        assertTrue(h.rechazadas.value.isEmpty())
    }

    @Test fun `la racha sin red es la que dira el servidor`() {
        val r = Random(7)
        repeat(400) { vez ->
            val hoy = HOY.plusDays(vez % 7L)
            fun es(dia: LocalDate) {
                m.reloj.ahora = dia.atTime(12, 0).atZone(MADRID).toInstant()
            }
            es(hoy)
            val n = Rutina(s, m.reloj)
            val como = listOf(""""kind":"yes_no","freq":"daily"""", """"kind":"yes_no","freq":"weekdays","weekdays":[1,3,5]""", """"kind":"yes_no","freq":"weekly","times":${1 + vez % 4}""")[vez % 3]
            val creado = hoy.minusDays(r.nextLong(0, 40))
            val suyo = n.pon("x", como, creado)
            val falla = r.nextInt(2, 12)
            generateSequence(creado) { it.plusDays(1) }.takeWhile { it <= hoy }.forEach { if (r.nextInt(falla) != 0) suyo.marcas[it] = 1.0 }
            val uno = n.visto(suyo)
            assertEquals("$vez", n.rachas(suyo).first, uno.racha(hoy))
            // Marca o desmarca algo, y a lo mejor pasan unos días sin red.
            val dia = maxOf(hoy.minusDays(r.nextLong(0, 3)), uno.desde)
            val si = !suyo.hecho(dia)
            if (si) suyo.marcas[dia] = 1.0 else suyo.marcas -= dia
            val despues = hoy.plusDays(r.nextLong(0, 4))
            es(despues)
            val sabe = uno.con(dia, if (si) 1.0 else 0.0).racha(despues)
            val buena = n.rachas(suyo).first
            // Si al marcar se une con lo de antes de los 14 días, eso no se puede saber: nunca dice de más.
            if (!si || creado >= hoy.minusDays(7)) assertEquals("$vez", buena, sabe) else assertTrue("$vez: $sabe, $buena", sabe <= buena)
        }
    }

    @Test fun `un habito creado sin red se ve y se marca, y sus marcas llegan con el id de verdad`() = runBlocking {
        val n = Rutina(s, m.reloj)
        val h = n.abre()
        m.sinRed = true
        h.nuevo(siNo.copy(emoji = " 📖 ", dias = listOf(1), unidad = "x"))
        val id = h.uno("Leer").id
        assertTrue(esProvisional(id))
        h.toca(id, HOY)
        h.cambia(id, 0, siNo.copy(nombre = "Leer más", tipo = HabitosTipo.CANTIDAD, objetivo = 20.0, unidad = "min"))
        h.toca(id, AYER)
        assertEquals(5.0, h.uno("Leer más").cantidad(AYER), 0.0)
        assertEquals(AYER, h.uno("Leer más").desde)
        m.sinRed = false
        val d = otra()
        assertTrue(d.casa.vaciaCola())
        assertEquals("""{"name":"Leer más","kind":"amount","target":20.0,"unit":"min","freq":"daily"}""", de("habit.create").single().cuerpo.toString())
        assertEquals(mapOf(HOY to 1.0, AYER to 5.0), n.hay.single().marcas)
        // Quien aún vea el de antes lo puede usar, y se junta con lo que haya de ese día.
        d.pon(id, HOY, 20.0)
        assertTrue(d.uno("Leer más").hecho(HOY))
        assertEquals(n.hay.single().id, d.uno("Leer más").id)
    }

    @Test fun `un nombre repetido se corrige sin perder las marcas`() = runBlocking {
        val n = Rutina(s, m.reloj)
        n.pon("Leer")
        val h = n.abre()
        m.sinRed = true
        h.nuevo(siNo.copy(nombre = "leer"))
        h.toca(h.uno("leer").id, HOY)
        m.sinRed = false
        h.casa.vaciaCola()
        assertEquals(listOf("Leer"), h.ve.habitos.map { it.nombre })
        val d = otra()
        val no = d.no(d.rechazadas.value.single()) as HabitosNo.DeHabito
        assertEquals("Ya tienes un hábito con ese nombre." to "leer", no.motivo to no.datos.nombre)
        d.cambia(no.id, no.rev, no.datos.copy(nombre = "Leer en inglés"))
        assertTrue(d.rechazadas.value.isEmpty())
        assertEquals(mapOf(HOY to 1.0), n.hay.single { it.nombre == "Leer en inglés" }.marcas)
    }

    @Test fun `si ha cambiado en otro sitio pregunta, aunque antes salga una marca`() = runBlocking {
        val n = Rutina(s, m.reloj)
        val suyo = n.pon("Leer")
        val h = n.abre()
        val visto = h.uno("Leer")
        suspend fun choca(nombre: String): HabitosNo.DeHabito {
            m.sinRed = true
            h.toca(visto.id, HOY) // su respuesta trae ya la revisión nueva
            h.cambia(visto.id, h.uno(suyo.nombre).rev, siNo.copy(nombre = nombre))
            h.cambia(visto.id, 99, siNo.copy(nombre = "$nombre 2")) // los dos son uno, con la primera
            suyo.campos = JsonObject(suyo.campos + ("name" to JsonPrimitive("de otro")))
            suyo.rev += 100
            m.sinRed = false
            h.casa.vaciaCola()
            return h.no(h.rechazadas.value.single()) as HabitosNo.DeHabito
        }
        val no = choca("mío")
        assertEquals("de otro" to "mío 2", no.ahora!!.nombre to no.datos.nombre)
        assertEquals("de otro", h.uno("de otro").nombre)
        h.dejaLoMio(no)
        assertEquals("mío 2", suyo.nombre)
        assertEquals("mío 2", h.uno("mío 2").nombre)
        h.descarta(choca("otro mío").clave)
        assertEquals("de otro", suyo.nombre)
        assertTrue(h.rechazadas.value.isEmpty())
        // Dos cambios seguidos con el primero volando no chocan consigo mismos.
        n.falla = { Mal.SE_PIERDE }
        h.cambia(suyo.id, h.uno("de otro").rev, siNo.copy(nombre = "uno"))
        h.cambia(suyo.id, h.uno("uno").rev, siNo.copy(nombre = "dos"))
        n.falla = { null }
        assertTrue(h.casa.vaciaCola())
        assertEquals("dos", suyo.nombre)
        n.hay.clear()
        h.cambia(suyo.id, 0, siNo)
        assertEquals("Ya no está: se habrá borrado en otro sitio.", h.no(h.rechazadas.value.single())!!.motivo)
    }

    @Test fun `el diario manda solo lo tocado, y quita`() = runBlocking {
        val n = Rutina(s, m.reloj)
        n.diario[HOY] = json.parseToJsonElement("""{"day":"$HOY","note":"De la web","energy":2}""").jsonObject
        val h = n.abre()
        m.sinRed = true
        h.animo(HOY, 5)
        h.animo(HOY, 4)
        h.etiquetas(HOY, listOf("casa"))
        h.sueno(HOY, 7.5)
        val quiere = HabitosDiario(HOY, 4, 2, 7.5, "De la web", listOf("casa"))
        assertEquals(quiere, h.ve.diario(HOY))
        m.sinRed = false
        val d = otra()
        assertTrue(d.casa.vaciaCola())
        assertEquals(3, de("entry.set").size)
        assertEquals("""{"day":"$HOY","mood":4}""", de("entry.set")[0].cuerpo.toString())
        assertEquals(quiere, d.ve.diario(HOY))
        assertTrue(d.pantalla.refresca())
        assertEquals(quiere, d.ve.diario(HOY))
        d.animo(HOY, null)
        d.energia(HOY, null)
        d.sueno(HOY, null)
        d.etiquetas(HOY, emptyList())
        d.nota(HOY, "", "De la web")
        assertTrue(n.diario.isEmpty())
        assertEquals(HabitosDiario(HOY), d.ve.diario(HOY))
        assertTrue(d.ve.diario.isEmpty())
    }

    @Test fun `la nota no pisa la de otro sitio, y juntas pueden no caber`() = runBlocking {
        val n = Rutina(s, m.reloj)
        val h = n.abre()
        m.sinRed = true
        h.nota(HOY, "uno", "")
        h.nota(HOY, "uno y dos", "uno") // va con el note_was del primero
        n.diario[HOY] = json.parseToJsonElement("""{"day":"$HOY","note":"web"}""").jsonObject
        m.sinRed = false
        assertTrue(h.casa.vaciaCola())
        assertEquals("web\n\nuno y dos", h.ve.diario(HOY).nota)

        // Ya ha salido una, sin respuesta: la siguiente lleva la que se mandó.
        n.falla = { Mal.SE_PIERDE }
        h.nota(AYER, "a", "")
        h.nota(AYER, "b", "a")
        n.falla = { null }
        assertTrue(h.casa.vaciaCola())
        assertEquals("b", h.ve.diario(AYER).nota)

        m.sinRed = true
        val larga = "x".repeat(3999)
        h.nota(HOY, larga, "")
        h.animo(HOY, 3)
        m.sinRed = false
        h.casa.vaciaCola()
        val d = otra()
        val no = d.no(d.rechazadas.value.single()) as HabitosNo.DelDiario
        assertEquals(larga to HOY, no.nota to no.dia)
        assertEquals(HabitosDiario(HOY, 3, nota = "web\n\nuno y dos"), d.ve.diario(HOY)) // el ánimo sí ha salido
        d.nota(HOY, larga, "web\n\nuno y dos")
        assertTrue(d.rechazadas.value.isEmpty())
        assertEquals(larga, d.ve.diario(HOY).nota)
    }

    @Test fun `si la nota no cabe, la persona elige, y no vuelve una que ya se ha cambiado`() = runBlocking {
        val n = Rutina(s, m.reloj)
        val h = n.abre()
        val web = "w".repeat(3000)
        val mia = "x".repeat(3000)
        n.diario[HOY] = json.parseToJsonElement("""{"day":"$HOY","note":"$web"}""").jsonObject
        h.nota(HOY, mia, "")
        suspend fun no() = h.no(h.rechazadas.value.single()) as HabitosNo.DelDiario
        h.reintenta(no().clave) // tal cual, vuelve a no caber
        assertTrue(h.pantalla.refresca())
        assertEquals(mia to web, no().nota to h.ve.diario(HOY).nota)
        h.dejaMiNota(no(), web)
        assertEquals(mia, h.ve.diario(HOY).nota)
        assertTrue(h.rechazadas.value.isEmpty())

        // Se sigue escribiendo con la primera volando, y a esa le dicen que no.
        n.diario[HOY] = json.parseToJsonElement("""{"day":"$HOY","note":"$web"}""").jsonObject
        val pedido = CountDownLatch(1)
        val sigue = CountDownLatch(1)
        val como = s.responde.getValue("habitos/entry.set")
        s.responde["habitos/entry.set"] = { p -> pedido.countDown(); sigue.await(); como(p) }
        val corta = "corta"
        withContext(Dispatchers.IO) {
            val una = launch { h.nota(HOY, mia + "y", mia) }
            pedido.await()
            val otra = launch { h.nota(HOY, corta, mia + "y") }
            while (corta !in m.almacen.lee("cola")!!.decodeToString()) delay(5)
            sigue.countDown()
            una.join()
            otra.join()
        }
        assertTrue(h.casa.vaciaCola())
        assertEquals("$web\n\n$corta", h.ve.diario(HOY).nota)
        assertTrue(h.rechazadas.value.isEmpty())
    }

    @Test fun `cinco quinientos lo dejan a la vista, y no para a los demas`() = runBlocking {
        val n = Rutina(s, m.reloj)
        val a = n.pon("a")
        val b = n.pon("b")
        val h = n.abre()
        n.falla = { p -> Mal.QUINIENTOS.takeIf { p.texto("habit_id") == a.id } }
        h.toca(a.id, HOY)
        h.toca(b.id, HOY)
        assertTrue(b.hecho(HOY))
        repeat(5) { h.casa.vaciaCola() }
        assertEquals(HabitosNo.DeMarca(h.rechazadas.value.single().clave, Fallo.ServidorCaido.texto, a.id, HOY), h.no(h.rechazadas.value.single()))
        assertFalse(h.uno("a").hecho(HOY))
        n.falla = { null }
        h.toca(a.id, HOY) // tocarla otra vez también vale
        assertTrue(a.hecho(HOY) && h.rechazadas.value.isEmpty())
    }

    @Test fun `con un servidor anterior espera`() = runBlocking {
        listOf("today.get", "mark.set").forEach { s.responde["habitos/$it"] = { mal(404, "not_found") } }
        val h = m.unido().habitos
        assertFalse(h.pantalla.refresca())
        assertEquals(Fallo.ServidorAnterior, h.pantalla.estado.value.fallo)
        assertNull(h.pantalla.estado.value.de)
    }

    @Test fun `al desvincular no queda nada, tampoco lo que estaba volando`() = runBlocking {
        val n = Rutina(s, m.reloj)
        val leer = n.pon("Leer").id
        val h = n.abre()
        val pedido = CountDownLatch(1)
        val sigue = CountDownLatch(1)
        val como = s.responde.getValue("habitos/mark.set")
        s.responde["habitos/mark.set"] = { p -> como(p).also { pedido.countDown(); sigue.await() } }
        withContext(Dispatchers.IO) {
            val j = launch { h.toca(leer, HOY) }
            pedido.await()
            h.casa.desvincula()
            assertNull(h.pantalla.estado.value.valor)
            sigue.countDown()
            j.join()
        }
        assertNull(h.pantalla.estado.value.valor)
        h.toca(leer, HOY)
        h.nota(HOY, "x", "")
        assertTrue(m.almacen.ficheros.keys.toString(), m.almacen.ficheros.isEmpty())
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
        val m = Movil(s).apply { reloj.ahora = this@HabitosTest.m.reloj.ahora }
        val n = Rutina(s, m.reloj)
        val a = n.pon("a")
        var h = n.abre(m)
        m.sinRed = true
        h.nuevo(siNo)
        h.toca(h.uno("Leer").id, HOY)
        h.toca(a.id, HOY)
        h.cambia(a.id, a.rev, siNo.copy(nombre = "a2"))
        h.nota(HOY, "hola", "")
        val vistas = HashSet<String>()
        n.falla = { p -> Mal.SE_PIERDE.takeIf { pierde && synchronized(vistas) { vistas.add(p.clave!!) } } }
        m.sinRed = false
        m.almacen.leQuedan = cuando
        repeat(6) { h.casa.vaciaCola() }
        val murio = m.almacen.muerto
        m.almacen.leQuedan = null
        h = otra(m)
        fun mira(quien: String) {
            assertEquals(quien, listOf("a2" to true, "Leer" to true), h.ve.habitos.map { it.nombre to it.hecho(HOY) })
            assertEquals(quien, "hola", h.ve.diario(HOY).nota)
        }
        mira("$cuando $pierde, al abrir")
        repeat(6) { h.casa.vaciaCola() }
        assertTrue(h.pantalla.refresca())
        mira("$cuando $pierde, al final")
        assertEquals(listOf("a2" to 1, "Leer" to 1), n.hay.map { it.nombre to it.marcas.size })
        assertEquals(0, n.choques)
        assertEquals(0, h.casa.pendientes.value)
        murio
    }

    @Test fun `el dia cambia a medianoche en Madrid, tambien al cambiar la hora`() = runBlocking {
        val h = m.unido().habitos
        listOf(
            "2026-11-12T09:00:00Z" to "2026-11-12T23:00:00Z",
            "2026-11-12T23:00:00Z" to "2026-11-13T23:00:00Z", // en punto, ya es la siguiente
            "2026-10-24T22:30:00Z" to "2026-10-25T23:00:00Z", // el día de 25 horas
            "2027-03-27T23:30:00Z" to "2027-03-28T22:00:00Z", // el de 23
        ).forEach { (ahora, medianoche) ->
            m.reloj.ahora = Instant.parse(ahora)
            assertEquals(ahora, Instant.parse(medianoche), h.cambiaDeDia)
        }
    }

    @Test fun `la medianoche pasa sin red`() = runBlocking {
        val n = Rutina(s, m.reloj)
        val leer = n.pon("Leer")
        leer.marcas[AYER] = 1.0
        leer.marcas[HOY.minusDays(2)] = 1.0
        val h = n.abre()
        assertEquals(2, h.uno("Leer").racha(h.hoy))
        m.reloj.ahora = m.reloj.ahora.plusSeconds(24 * 3600)
        assertEquals(0, h.uno("Leer").racha(h.hoy)) // ayer se quedó sin hacer
        m.sinRed = true
        h.toca(leer.id, HOY)
        assertEquals(3, h.uno("Leer").racha(h.hoy))
        h.toca(leer.id, h.hoy)
        assertEquals(4, h.uno("Leer").racha(h.hoy))
        assertEquals(4, h.uno("Leer").mejor(h.hoy))
        m.sinRed = false
        assertTrue(h.casa.vaciaCola())
        assertEquals(4, h.uno("Leer").racha(h.hoy))
    }
}
