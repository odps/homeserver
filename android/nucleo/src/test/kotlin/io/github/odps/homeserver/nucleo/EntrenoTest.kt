package io.github.odps.homeserver.nucleo

import java.time.Instant
import java.time.LocalDate
import java.time.OffsetDateTime
import java.util.concurrent.CountDownLatch
import kotlin.random.Random
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.coroutines.runBlocking
import kotlinx.coroutines.withContext
import kotlinx.coroutines.withTimeout
import kotlinx.coroutines.flow.first
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.buildJsonArray
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.put
import mockwebserver3.MockResponse
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

private const val BANCA = "bench_press"
private const val MILITAR = "overhead_press"
private val HOY = LocalDate.parse("2026-11-03")

/** El contrato de un plan, con algo que esta app aún no conoce. */
private const val PLAN = """{"day":"2026-11-03","week":[{"day":"2026-11-03","routine_id":"a"}],
"plan":{"name":"Ciclo de otoño","week":3,"weeks":6,"phase":"Carga","starts":"2026-10-19","state":"running","nuevo":1},
"notes_for_you":[{"kind":"jump","text":"Press de banca: 60 % más que lo normal.","exercise":"bench_press"},{"kind":"nuevo","text":"Algo."}],
"routines":[
 {"id":"a","name":"Torso","days":[2],"in_plan":true,"mobility":[{"id":"cat_cow","name":"Gato y camello","amount":"8 veces"}],"items":[
  {"exercise":"bench_press","name":"Press de banca con barra","kind":"reps","sets":3,"target":{"reps":6,"kg":60,"rir":2},"goal":"3×6 · 60 kg · RIR 2","advice":"","stalled":false,"rest_s":120,"group":"1"},
  {"exercise":"side_plank","name":"Plancha lateral","kind":"time","sets":3,"target":{"seconds":30},"goal":"3×30 s por lado","advice":"","stalled":false,"rest_s":60,"group":"1","each_side":true},
  {"exercise":"overhead_press","name":"Press militar","kind":"reps","sets":2,"target":{"reps":8},"goal":"2×8","advice":"","stalled":false,"rest_s":90}]},
 {"id":"b","name":"Pierna","days":[5],"in_plan":true,"optional":true,"items":[]},
 {"id":"c","name":"Otra","days":[],"in_plan":true,"items":null},
 {"id":"d","name":"La de antes","days":[3],"items":[]}],
"session":{"day":"2026-11-03","started_at":"2026-11-03T19:00:00+01:00","exercises":[
 {"exercise":"bench_press","name":"Press de banca con barra","kind":"reps","per_side":false,"sets":[
  {"id":"00000001","reps":10,"kg":20,"type":"ramp"},{"id":"00000002","reps":5,"kg":40,"type":"ramp"},{"id":"00000003","reps":6,"kg":60,"type":"work"}]},
 {"exercise":"overhead_press","name":"Press militar","kind":"reps","per_side":false,"sets":[{"id":"00000004","reps":8,"type":"otra"}]}]}}"""

/** Como el servidor: cada serie por su id, idempotencia, y la sesión sale de las series. */
private class Gimnasio(private val s: Servidor, private val reloj: RelojDePrueba) {
    class Suya(val ejercicio: String, val at: Instant, var como: JsonObject)

    val series = LinkedHashMap<String, Suya>()
    var acaba: String? = null
    var peso: Double? = null
    private val claves = HashMap<String, Pair<String, String>>()

    /** Claves repetidas con otro cuerpo: no puede haber ninguna. */
    @Volatile var choques = 0
    @Volatile var noLlega: (Pedido) -> Boolean = { false }
    @Volatile var sePierde: (Pedido) -> Boolean = { false }

    init {
        listOf("today.get", "set.save", "set.delete", "session.finish", "weight.save").forEach { op ->
            s.responde["entreno/$op"] = { p -> if (p.token !in s.valen) null else contesta(p) }
        }
    }

    private fun dia(t: Instant) = "${t.atZone(ZonaEntreno).toLocalDate()}"

    private fun sesion(dia: String): JsonObject? {
        val suyas = series.filter { dia(it.value.at) == dia }
        if (suyas.isEmpty()) return null
        return buildJsonObject {
            put("day", dia)
            put("started_at", "${suyas.values.minOf { it.at }}")
            acaba?.let { put("finished_at", it) }
            put("exercises", buildJsonArray {
                suyas.entries.groupBy { it.value.ejercicio }.forEach { (k, x) ->
                    add(buildJsonObject {
                        put("exercise", k)
                        put("name", k)
                        put("kind", "reps")
                        put("sets", JsonArray(x.map { it.value.como }))
                    })
                }
            })
        }
    }

    private fun contesta(p: Pedido): MockResponse = synchronized(this) {
        val tunel = MockResponse.Builder().code(502).addHeader("Content-Type", "text/html").body("<h1>502</h1>").build()
        if (noLlega(p)) return tunel
        if (p.op == "entreno/today.get") {
            val base = json.parseToJsonElement(fixture("entreno/today.get")).jsonObject
            val dia = dia(reloj.ahora)
            return bien("${JsonObject(base - "session" + ("day" to JsonPrimitive(dia)) + listOfNotNull(sesion(dia)?.let { "session" to it }))}")
        }
        val cuerpo = p.op + p.cuerpo
        val r = claves[p.clave!!]?.let { (antes, r) -> if (antes == cuerpo) bien(r) else mal(422, "idempotency_key_reused").also { choques++ } }
            ?: haz(p)?.let { r -> bien(r).also { claves[p.clave] = cuerpo to r } }
            ?: mal(400, "invalid_input", "Pon cuántas has hecho.")
        if (sePierde(p)) tunel else r
    }

    private fun haz(p: Pedido): String? {
        when (p.op) {
            "entreno/set.save" -> {
                val set = p.cuerpo["set"]!!.jsonObject
                val id = set.texto("id")!!
                check(id.matches(Regex("[0-9a-f]{8,32}"))) { id }
                check(set.keys.all { it in setOf("id", "reps", "seconds", "meters", "kg", "rir", "type") }) { "$set" }
                if (listOf("reps", "seconds", "meters").none { it in set }) return null
                val esta = series[id]
                if (esta != null) esta.como = set else series[id] = Suya(p.texto("exercise")!!, OffsetDateTime.parse(p.texto("at")!!).toInstant(), set)
                return """{"day":"${dia(series[id]!!.at)}","set":$set}"""
            }
            "entreno/set.delete" -> series -= p.texto("set_id")!!
            "entreno/session.finish" -> {
                if (sesion(p.texto("day")!!) != null) acaba = p.texto("at")
                return sesion(p.texto("day")!!)?.let { """{"session":$it}""" } ?: "{}"
            }
            "entreno/weight.save" -> {
                peso = p.texto("kg")!!.toDouble()
                return """{"weight":{"day":"${p.texto("day")}","kg":$peso,"avg7":78.6}}"""
            }
        }
        return "{}"
    }

    fun hechas(ejercicio: String) = synchronized(this) { series.values.filter { it.ejercicio == ejercicio }.map { "${it.como.texto("reps")}x${it.como.texto("kg")}" } }
}

class EntrenoTest {
    private val s = Servidor()
    private val m = Movil(s).apply { reloj.ahora = Instant.parse("2026-11-03T18:00:00Z") }
    private val g = Gimnasio(s, m.reloj)

    @After fun cierra() = s.close()

    private fun rep(n: Int, kg: Double? = 60.0) = EntrenoSerie(repes = n, kg = kg)
    private val Entreno.ve get() = hoy.estado.value.valor!!
    private fun Entreno.hechas(ejercicio: String) = ve.hechas(ejercicio).map { "${it.repes}x${it.kg}" }
    private fun escritas(s: Servidor = this.s) = s.pedidos.filter { it.op.startsWith("entreno/") && it.op != "entreno/today.get" }

    private suspend fun abierto(m: Movil = this.m): Entreno = m.unido().entreno.also {
        assertTrue(it.hoy.refresca())
        m.s.pedidos.clear()
    }

    private suspend fun otra(m: Movil = this.m) = m.otraVez().entreno.also { it.hoy.loGuardado() }

    @Test fun `entiende lo que contesta el servidor`() = runBlocking {
        listOf("today.get", "progress.get").forEach { op -> s.responde["entreno/$op"] = { p -> if (p.token !in s.valen) null else bien(fixture(p.op)) } }
        val e = m.unido().entreno
        assertTrue(e.hoy.refresca())
        val v = e.ve
        assertEquals("Empuje", v.rutinaDe(HOY)!!.nombre)
        assertEquals("Pierna larga de los sábados, también con cadena posterior", v.rutinaDe(LocalDate.parse("2026-11-07"))!!.nombre)
        assertEquals("Empuje", v.rutinaDe(LocalDate.parse("2026-11-20"))!!.nombre) // un viernes que no llega en la semana
        assertEquals("Empuje", v.rutinaDe(LocalDate.parse("2026-11-19"))!!.nombre) // sin ninguna, la primera
        val plan = v.rutinas[0].ejercicios
        assertEquals(listOf(EntrenoTipo.REPES, EntrenoTipo.REPES, EntrenoTipo.REPES, EntrenoTipo.TIEMPO, EntrenoTipo.DISTANCIA), plan.map { it.tipo })
        assertEquals(EntrenoSerie(metros = 25.0, kg = 22.0, rir = 2), plan[4].propuesta)
        assertEquals("3×8 · 60 kg · RIR 2", plan[0].ultima!!.texto)
        assertNull(plan[2].ultima)
        assertEquals(2, v.hechas(BANCA).size) // apuntado dos veces: cuentan las dos
        assertNull(v.en(HOY.plusDays(1)).sesion)
        assertEquals(78.4, v.peso!!.kg, 0.0)
        assertTrue(e.progreso.refresca())
        assertEquals(12, e.progreso.estado.value.valor!!.semanas.size)
        assertEquals(72.8, e.progreso.estado.value.valor!!.records.single().antes, 0.0)
        s.responde["entreno/today.get"] = { bien(fixture("entreno/today.get-vacio")) }
        assertTrue(e.hoy.refresca())
        assertNull(e.ve.rutinaDe(HOY))
    }

    @Test fun `entiende un plan por semanas, y sin el todo sigue igual`() = runBlocking {
        s.responde["entreno/today.get"] = { p -> if (p.token !in s.valen) null else bien(PLAN) }
        val e = m.unido().entreno
        assertTrue(e.hoy.refresca())
        val v = e.ve
        assertEquals(EntrenoCiclo("Ciclo de otoño", 3, 6, "Carga", "2026-10-19", "running"), v.ciclo)
        assertEquals(v.ciclo, v.en(HOY).ciclo)
        assertEquals(listOf("a", "b", "c"), v.delPlan.map { it.id })
        val a = v.rutinas[0]
        assertEquals(listOf("1", "1", null), a.ejercicios.map { it.pareja })
        assertTrue(a.ejercicios[1].cadaLado)
        assertNull(a.ejercicios[1].propuesta.rir)
        assertEquals("Gato y camello", a.movilidad.single().nombre)
        assertTrue(v.rutinas[1].opcional)
        assertEquals(listOf("jump" to BANCA, "nuevo" to null), v.avisos.map { it.que to it.ejercicio })
        assertEquals(3 to 1, v.hechas(BANCA).size to v.van(BANCA)) // dos son de aproximación
        assertEquals(2, v.sesion!!.series)
        assertEquals("otra", v.hechas(MILITAR).single().clase) // una que no se conoce cuenta, y se guarda tal cual
        s.responde["entreno/today.get"] = { bien(fixture("entreno/today.get")) }
        assertTrue(e.hoy.refresca())
        assertNull(e.ve.ciclo)
        assertEquals(emptyList<EntrenoRutina>(), e.ve.delPlan)
        assertEquals(emptyList<EntrenoAviso>(), e.ve.avisos)
    }

    @Test fun `lo que toca sale del plan, y un dia sin nada es lo que viene`() {
        fun r(id: String, dias: List<Int> = emptyList(), plan: Boolean = true, n: Int = 1) =
            EntrenoRutina(id, id, dias, List(n) { EntrenoPlan("$id$it", id, series = 3) }, enPlan = plan)
        val semana = (0..6L).map { EntrenoDia("${HOY.plusDays(it)}", mapOf(0L to "b", 2L to "c")[it]) }
        val v = EntrenoHoy("$HOY", semana, listOf(r("vacia", n = 0), r("a", listOf(1)), r("b"), r("c"), r("vieja", listOf(3, 2), plan = false)), ciclo = EntrenoCiclo("x"))
        fun toca(dias: Long, de: EntrenoHoy = v) = de.rutinaDe(HOY.plusDays(dias))?.id
        assertEquals("b", toca(0))
        assertEquals("c", toca(1)) // el miércoles es de «vieja», que no es del plan
        assertEquals("c", toca(2))
        assertEquals("a", toca(6 + 7)) // un lunes que ya no llega en la semana
        assertEquals("a", toca(3)) // y uno sin día, la primera que lleve algo
        val sinPlan = v.copy(ciclo = null)
        assertEquals("vieja", toca(1, sinPlan))
        // Un plan del que esta semana no toca nada: lo de siempre.
        assertEquals("vieja", toca(1, v.copy(semana = emptyList(), rutinas = listOf(r("vacia", n = 0), r("vieja", listOf(3), plan = false)))))
    }

    @Test fun `antes de empezar y en los dias de descanso, lo que toca es lo que viene`() {
        fun r(id: String, dia: Int, opcional: Boolean = false) = EntrenoRutina(id, id, listOf(dia), listOf(EntrenoPlan(id, id, series = 3)), enPlan = true, opcional = opcional)
        val rutinas = listOf(r("extra", 6, opcional = true), r("torso", 1), r("pierna", 3))
        val sabado = LocalDate.parse("2026-10-31")
        /** [hoyVa]: un servidor anterior pone hoy la siguiente, aunque no toque. */
        fun v(hoy: LocalDate, hoyVa: String?, luego: Map<Long, String>, c: EntrenoCiclo) =
            EntrenoHoy("$hoy", (0..6L).map { EntrenoDia("${hoy.plusDays(it)}", if (it == 0L) hoyVa else luego[it]) }, rutinas, ciclo = c)
        fun EntrenoHoy.toca(hoy: LocalDate) = en(hoy).run { semana.find { it.dia == "$hoy" }?.rutina to rutinaDe(hoy)?.id }
        val espera = EntrenoCiclo("x", 1, 6, empieza = "2026-11-02", estado = EntrenoCiclo.EN_ESPERA)
        val marcha = espera.copy(estado = EntrenoCiclo.EN_MARCHA)
        listOf("torso", null).forEach { va ->
            val antes = v(sabado, va, mapOf(2L to "torso", 4L to "pierna"), espera)
            assertEquals(null to "torso", antes.toca(sabado))
            assertEquals(null to "torso", antes.toca(sabado.plusDays(1))) // sin red, al día siguiente
            assertEquals("torso" to "torso", antes.toca(sabado.plusDays(2)))
            // Empieza dentro de más de una semana: la primera, y no la del día de la semana en que se mira.
            val lejos = v(sabado.plusDays(4), va, emptyMap(), espera.copy(empieza = "2026-11-16"))
            assertEquals(null to "torso", lejos.toca(sabado.plusDays(4)))
            assertEquals(null to "torso", lejos.toca(sabado.plusDays(7)))
        }
        listOf("pierna", null).forEach { va -> assertEquals(null to "pierna", v(HOY, va, mapOf(1L to "pierna"), marcha).toca(HOY)) }
        val lunes = HOY.minusDays(1)
        assertEquals("torso" to "torso", v(lunes, "torso", mapOf(2L to "pierna"), marcha).toca(lunes))
        // Empezada en un día de descanso, es la de hoy.
        val hecha = EntrenoSesion("$HOY", Instant.EPOCH, ejercicios = listOf(EntrenoEjercicio("pierna", "pierna", series = listOf(rep(6)))))
        assertEquals("pierna" to "pierna", v(HOY, "pierna", emptyMap(), marcha).copy(sesion = hecha).toca(HOY))
        // Sin días, cualquiera vale; y sin plan no se toca nada.
        val sinDias = v(HOY, "pierna", emptyMap(), marcha).let { x -> x.copy(rutinas = x.rutinas.map { it.copy(dias = emptyList()) }) }
        assertEquals("pierna" to "pierna", sinDias.toca(HOY))
        assertEquals("pierna" to "pierna", v(HOY, "pierna", emptyMap(), marcha).copy(ciclo = null).toca(HOY))
    }

    @Test fun `los avisos y las molestias de otro dia no salen, tampoco tras apuntar sin red`() = runBlocking {
        val codo = "Apuntaste molestia en el codo: 6 de 10, hoy."
        val sinSesion = PLAN.substringBefore(",\n\"session\"").replace(""""rest_s":120""", """"rest_s":120,"pain":"$codo"""") + "}"
        s.responde["entreno/today.get"] = { p -> if (p.token !in s.valen) null else bien(sinSesion) }
        val e = abierto()
        fun EntrenoHoy.dicen() = avisos.size to rutinas.flatMap { it.ejercicios }.mapNotNull { it.molestia }
        assertEquals(2 to listOf(codo), e.ve.en(HOY).dicen())
        val nada = 0 to emptyList<String>()
        assertEquals(nada, e.ve.en(HOY.plusDays(1)).dicen())
        m.sinRed = true
        m.reloj.ahora = m.reloj.ahora.plusSeconds(24 * 3600)
        e.apunta(BANCA, rep(6))
        assertEquals(listOf("6x60.0"), e.hechas(BANCA))
        assertEquals(nada, e.ve.en(HOY.plusDays(1)).dicen())
    }

    @Test fun `la semana del plan se sabe tambien sin red`() {
        val c = EntrenoCiclo("x", 2, 4, "Base", "2027-03-22", "running") // el 28 cambia la hora
        fun en(dia: String, de: EntrenoCiclo = c) = de.en(LocalDate.parse(dia)).run { listOf(semana, estado, fase, atrasada) }
        assertEquals(listOf(2, "running", "Base", null), en("2027-03-29"))
        assertEquals(listOf(2, "running", "Base", null), en("2027-04-04"))
        assertEquals(listOf(3, "running", "", 2), en("2027-04-05"))
        assertEquals(listOf(4, "done", "", 2), en("2027-04-19"))
        val antes = EntrenoCiclo("x", 1, 4, "Base", "2027-03-22", "waiting")
        assertEquals(listOf(1, "waiting", "Base", null), en("2027-03-21", antes))
        assertEquals(listOf(1, "running", "Base", null), en("2027-03-22", antes)) // ya ha empezado, y es la misma
        val ultima = EntrenoCiclo("x", 4, 4, "Descarga", "2027-03-22", "running")
        assertEquals(listOf(4, "done", "Descarga", 4), en("2027-04-19", ultima))
        assertEquals(listOf(4, "done", "", null), en("2027-04-19", EntrenoCiclo("x", 5, 4, "", "2027-03-22", "done")))
        listOf(c, antes, ultima).forEach { x -> LocalDate.parse("2027-04-06").let { assertEquals(x.en(it), x.en(it).en(it)) } }
        assertEquals(c.copy(empieza = ""), c.copy(empieza = "").en(HOY)) // sin comienzo, lo que diga el servidor
        assertEquals(1, c.copy(semanas = 0).en(HOY).semana)
    }

    @Test fun `una serie pasa a ser de aproximacion, tambien sin red`() = runBlocking {
        val e = abierto()
        m.sinRed = true
        e.apunta(BANCA, rep(10, 20.0))
        e.apunta(BANCA, rep(6))
        e.corrige(BANCA, e.ve.hechas(BANCA)[0].copy(clase = EntrenoSerie.APROXIMACION))
        val d = otra()
        assertEquals(2 to 1, d.ve.hechas(BANCA).size to d.ve.van(BANCA))
        m.sinRed = false
        assertTrue(d.casa.vaciaCola())
        assertEquals(listOf("ramp", null), g.series.values.map { it.como.texto("type") }) // lo no dicho no se manda
        assertTrue(d.hoy.refresca())
        assertEquals(1, d.ve.van(BANCA))
        d.corrige(BANCA, d.ve.hechas(BANCA)[0].copy(clase = EntrenoSerie.TRABAJO))
        assertTrue(d.casa.vaciaCola())
        assertEquals(listOf("work", null), g.series.values.map { it.como.texto("type") })
        assertEquals(2, d.ve.van(BANCA))
        assertEquals(0, g.choques)
    }

    @Test fun `un entreno entero sin red, y luego sale en orden`() = runBlocking {
        val e = abierto()
        m.sinRed = true
        e.apunta(BANCA, rep(6))
        m.reloj.ahora = m.reloj.ahora.plusSeconds(180)
        e.apunta(BANCA, rep(5))
        e.apunta(MILITAR, rep(8, null))
        e.corrige(BANCA, e.ve.hechas(BANCA)[0].copy(repes = 7, kg = null)) // en el alta, con la hora de entonces
        e.quita(e.ve.hechas(MILITAR).single().id) // ni sale
        m.reloj.ahora = m.reloj.ahora.plusSeconds(1200)
        e.termina(e.ve.sesion!!.dia)
        e.pesa(78.0)
        e.pesa(77.9)
        val d = otra()
        assertEquals(e.ve, d.ve)
        assertEquals(listOf("7xnull", "5x60.0"), d.hechas(BANCA))
        assertEquals("Press de banca con barra", d.ve.sesion!!.ejercicios.single().nombre)
        assertEquals(Instant.parse("2026-11-03T18:00:00Z") to Instant.parse("2026-11-03T18:23:00Z"), d.ve.sesion!!.empieza to d.ve.sesion!!.acaba)
        assertEquals(77.9, d.ve.peso!!.kg, 0.0)
        assertFalse(d.hoy.refresca())
        assertEquals(Fallo.SinRed, d.hoy.estado.value.fallo)
        m.sinRed = false
        assertTrue(d.casa.vaciaCola())
        assertEquals(listOf("set.save", "set.save", "session.finish", "weight.save"), escritas().map { it.op.substringAfter('/') })
        assertEquals(listOf("7xnull", "5x60.0"), g.hechas(BANCA))
        assertEquals("2026-11-03T18:00:00Z", escritas()[0].texto("at"))
        assertEquals("2026-11-03T18:23:00Z", g.acaba)
        assertEquals(77.9, g.peso!!, 0.0)
        assertEquals(78.6, d.ve.peso!!.media!!, 0.0)
        assertTrue(d.hoy.refresca())
        assertEquals(listOf("7xnull", "5x60.0"), d.hechas(BANCA))
        assertEquals(Instant.parse("2026-11-03T18:23:00Z"), d.ve.sesion!!.acaba)
    }

    @Test fun `una sesion libre entera sin red, matando la app`() = runBlocking {
        s.responde["entreno/exercises.get"] = { p -> if (p.token !in s.valen) null else bien(fixture("entreno/exercises.get")) }
        var e = abierto()
        assertTrue(e.traeCatalogo())
        assertTrue(e.traeCatalogo()) // el mismo día, una vez
        assertEquals(1, s.de("entreno/exercises.get").size)
        m.sinRed = true
        e = otra()
        assertNull(e.mesa.value)
        assertTrue(e.traeCatalogo())
        // Dos de nombre parecido: cada serie, al suyo.
        val (plano, inclinado) = e.catalogo.loGuardado()!!.ejercicios.filter { "mancuernas" in it.nombre }.map { it.plan() }
        e.prepara("2026-11-03") { it.copy(rutina = "libre", anadidos = listOf(plano, inclinado)) }
        e.apunta(inclinado.clave, rep(10, 14.0), nombre = inclinado.nombre, tipo = inclinado.tipo)
        e = otra()
        e.prepara("2026-11-03")
        assertEquals("libre" to listOf(plano, inclinado), e.mesa.value!!.run { rutina to anadidos })
        e.apunta(plano.clave, rep(8, 20.0), nombre = plano.nombre, tipo = plano.tipo)
        e.apunta("hollow_hold", EntrenoSerie(segundos = 40), nombre = "Hollow hold", tipo = EntrenoTipo.TIEMPO)
        e = otra()
        assertEquals(
            listOf("Press inclinado con mancuernas" to EntrenoTipo.REPES, "Press de banca con mancuernas" to EntrenoTipo.REPES),
            e.ve.sesion!!.ejercicios.take(2).map { it.nombre to it.tipo },
        )
        assertEquals(EntrenoTipo.TIEMPO, e.ve.sesion!!.ejercicios.last().tipo)
        e.corrige(plano.clave, e.ve.hechas(plano.clave).single().copy(repes = 7))
        assertEquals(plano.nombre, e.ve.sesion!!.ejercicios[1].nombre)
        e.termina("2026-11-03")
        m.sinRed = false
        assertTrue(e.casa.vaciaCola())
        assertEquals(listOf("10x14.0"), g.hechas("incline_dumbbell_press"))
        assertEquals(listOf("7x20.0"), g.hechas("dumbbell_bench_press"))
        assertTrue(escritas().filter { it.op == "entreno/set.save" }.all { it.cuerpo.keys == setOf("exercise", "at", "set") })
        assertNotNull(g.acaba)
        // Otro día se empieza de nuevo, y el catálogo no se ha vuelto a pedir por apuntar.
        assertEquals(1, s.de("entreno/exercises.get").size)
        e.prepara("2026-11-04")
        assertEquals(EntrenoMesa("2026-11-04"), e.mesa.value)
    }

    @Test fun `el calentamiento se marca sin red, aguanta que maten la app y no va al servidor`() = runBlocking {
        val hoy = json.parseToJsonElement(
            """{"day":"2026-11-03","routines":[{"id":"e","name":"Empuje","warmup":[
            {"id":"easy_cardio","name":"Bici, remo o cinta","amount":"5 min","how":"Suave: que puedas hablar."},{"id":"x1","name":"Lo mío","amount":""}],
            "items":[{"exercise":"$BANCA","name":"Press de banca","sets":3,"ramp":[{"reps":10,"kg":20},{"reps":6,"kg":37.5}]},{"exercise":"$MILITAR","name":"Press militar","sets":2}]},
            {"id":"t","name":"Tirón","warmup":null,"items":[]}]}""",
        )
        s.responde["entreno/today.get"] = { p -> if (p.token !in s.valen) null else bien("$hoy") }
        var e = abierto()
        val r = e.ve.rutinas[0]
        assertEquals(listOf(EntrenoPaso("easy_cardio", "Bici, remo o cinta", "5 min", "Suave: que puedas hablar."), EntrenoPaso("x1", "Lo mío")), r.calentamiento)
        assertEquals(listOf(listOf(rep(10, 20.0), rep(6, 37.5)), emptyList()), r.ejercicios.map { it.aproximacion })
        assertTrue(e.ve.rutinas[1].calentamiento.isEmpty())
        m.sinRed = true
        e.prepara("2026-11-03") { it.copy(rutina = "e") }
        listOf("easy_cardio", "x1").forEach { x -> e.prepara("2026-11-03") { it.copy(calentado = it.calentado + x) } }
        e.prepara("2026-11-03") { it.copy(calentado = it.calentado - "x1") }
        e = otra()
        assertEquals(r, e.ve.rutinas[0])
        e.prepara("2026-11-03")
        assertEquals(EntrenoMesa("2026-11-03", "e", calentado = setOf("easy_cardio")), e.mesa.value)
        assertNull(e.ve.sesion)
        m.sinRed = false
        assertTrue(e.casa.vaciaCola())
        assertTrue(escritas().isEmpty())
        // Ni otro día, ni en otra cuenta.
        e.prepara("2026-11-04")
        assertTrue(e.mesa.value!!.calentado.isEmpty())
        e.prepara("2026-11-04") { it.copy(calentado = setOf("x1")) }
        e.casa.desvincula()
        e = m.unido().entreno
        e.prepara("2026-11-04")
        assertEquals(EntrenoMesa("2026-11-04"), e.mesa.value)
    }

    @Test fun `lo elegido con la version de antes vale`() = runBlocking {
        val e = abierto()
        m.almacen.guarda("entreno-mesa", """{"dia":"2026-11-03","rutina":"e"}""".toByteArray())
        e.prepara("2026-11-03")
        assertEquals(EntrenoMesa("2026-11-03", "e"), e.mesa.value)
    }

    @Test fun `con un servidor sin catalogo se sigue entrenando`() = runBlocking {
        s.responde["entreno/exercises.get"] = { p -> if (p.token !in s.valen) null else mal(404, "not_found") }
        val e = abierto()
        assertFalse(e.traeCatalogo())
        assertEquals(Fallo.ServidorAnterior, e.catalogo.estado.value.fallo)
        e.apunta(BANCA, rep(6))
        assertEquals(listOf("6x60.0"), g.hechas(BANCA))
    }

    @Test fun `con la respuesta perdida, corregir y quitar van detras y no se repite nada`() = runBlocking {
        val e = abierto()
        g.sePierde = { true }
        e.apunta(BANCA, rep(6))
        e.apunta(MILITAR, rep(6))
        assertEquals(1, g.series.size)
        val d = otra()
        d.corrige(BANCA, d.ve.hechas(BANCA).single().copy(repes = 4))
        d.quita(d.ve.hechas(MILITAR).single().id)
        assertEquals(listOf("4x60.0"), d.hechas(BANCA))
        g.sePierde = { false }
        assertTrue(d.casa.vaciaCola())
        assertEquals(listOf("4x60.0"), g.hechas(BANCA))
        assertEquals(1, g.series.size)
        assertEquals(0, g.choques)
        assertTrue(d.hoy.refresca())
        assertEquals(listOf("4x60.0"), d.hechas(BANCA))
        assertTrue(d.ve.hechas(MILITAR).isEmpty())
    }

    @Test fun `una serie quitada puede volver, a su sitio`() = runBlocking {
        val e = abierto()
        e.apunta(BANCA, rep(6))
        e.apunta(BANCA, rep(5))
        val una = e.ve.hechas(BANCA)[0]
        e.quita(una.id)
        assertEquals(listOf("5x60.0"), g.hechas(BANCA))
        m.reloj.ahora = m.reloj.ahora.plusSeconds(24 * 3600) // ya es otro día
        e.corrige(BANCA, una)
        assertEquals(setOf("5x60.0", "6x60.0"), g.hechas(BANCA).toSet())
        assertEquals("2026-11-03T18:00:00Z", escritas().last().texto("at"))
        // Y sin red, después de quitar una que ni había salido.
        m.sinRed = true
        e.apunta(BANCA, rep(9))
        val otra = e.ve.hechas(BANCA).last()
        e.quita(otra.id)
        e.corrige(BANCA, otra)
        m.sinRed = false
        assertTrue(e.casa.vaciaCola())
        assertEquals("9x60.0", g.hechas(BANCA).last())
    }

    @Test fun `lo que ya ha salido se sigue viendo aunque lo guardado sea de ayer`() = runBlocking {
        abierto().apunta(BANCA, rep(3))
        m.reloj.ahora = m.reloj.ahora.plusSeconds(24 * 3600)
        g.noLlega = { it.op == "entreno/today.get" }
        val e = otra()
        assertNull(e.ve.en(HOY.plusDays(1)).sesion)
        e.apunta(BANCA, rep(6))
        e.apunta(BANCA, rep(5))
        assertEquals(0, e.casa.pendientes.value)
        for (x in listOf(e, otra())) {
            assertEquals(listOf("6x60.0", "5x60.0"), x.hechas(BANCA))
            assertNotNull(x.ve.en(HOY.plusDays(1)).sesion)
        }
    }

    @Test fun `lo de ayer que sale hoy no se mezcla con lo de hoy`() = runBlocking {
        val e = abierto()
        m.sinRed = true
        e.apunta(BANCA, rep(6))
        e.termina("2026-11-03")
        m.reloj.ahora = m.reloj.ahora.plusSeconds(24 * 3600)
        e.apunta(BANCA, rep(5))
        assertEquals(listOf("5x60.0"), e.hechas(BANCA))
        assertNull(e.ve.sesion!!.acaba)
        m.sinRed = false
        assertTrue(e.hoy.refresca())
        assertEquals(listOf("6x60.0", "5x60.0"), g.hechas(BANCA))
        assertEquals(listOf("5x60.0"), e.hechas(BANCA))
    }

    @Test fun `una serie rechazada queda a la vista y se corrige`() = runBlocking {
        val e = abierto()
        e.apunta(BANCA, EntrenoSerie(kg = 60.0))
        e.apunta(BANCA, rep(5))
        assertEquals(listOf("5x60.0"), g.hechas(BANCA)) // no para a la siguiente
        assertEquals(listOf("5x60.0"), e.hechas(BANCA))
        val r = otra().rechazadas.value.single()
        assertEquals("Pon cuántas has hecho.", r.motivo)
        val (clave, serie) = r.serieEntreno()!!
        assertEquals(BANCA to 60.0, clave to serie.kg)
        e.corrige(clave, serie.copy(repes = 6))
        assertTrue(e.rechazadas.value.isEmpty())
        assertEquals(setOf("6x60.0", "5x60.0"), g.hechas(BANCA).toSet())
        // Una corrección que no vale: se ve lo que hay en el servidor, y se puede descartar.
        e.corrige(BANCA, e.ve.hechas(BANCA).first { it.repes == 5 }.copy(repes = null))
        assertEquals(setOf("6x60.0", "5x60.0"), e.hechas(BANCA).toSet())
        e.descarta(e.rechazadas.value.single().clave)
        assertTrue(e.rechazadas.value.isEmpty() && e.casa.vaciaCola())
    }

    @Test fun `terminar espera a las series que fallan`() = runBlocking {
        val e = abierto()
        m.sinRed = true
        e.apunta(BANCA, rep(6))
        e.termina("2026-11-03")
        m.sinRed = false
        val antes = s.responde.getValue("entreno/set.save")
        s.responde["entreno/set.save"] = { mal(500, "internal") }
        assertFalse(e.casa.vaciaCola())
        assertEquals(listOf("entreno/set.save"), escritas().map { it.op }.distinct())
        s.responde["entreno/set.save"] = antes
        assertTrue(e.casa.vaciaCola())
        assertNotNull(g.acaba)
    }

    @Test fun `lo que se pide mientras se apunta no lo borra`() = runBlocking {
        val e = abierto()
        val pedido = CountDownLatch(1)
        val sigue = CountDownLatch(1)
        val antes = s.responde.getValue("entreno/today.get")
        s.responde["entreno/today.get"] = { p -> antes(p).also { pedido.countDown(); sigue.await() } }
        withContext(Dispatchers.IO) {
            val j = launch { e.hoy.refresca() }
            pedido.await()
            s.responde["entreno/today.get"] = antes
            val k = launch { e.apunta(BANCA, rep(6)) }
            withTimeout(20_000) { e.casa.pendientes.first { it == 0 && g.series.isNotEmpty() } }
            sigue.countDown()
            j.join()
            k.join()
        }
        assertEquals(listOf("6x60.0"), e.hechas(BANCA))
    }

    @Test fun `una serie en duda se sigue viendo aunque lo que llegue no la traiga`() = runBlocking {
        val e = abierto()
        g.noLlega = { it.op == "entreno/set.save" }
        e.apunta(BANCA, rep(6))
        assertTrue(e.hoy.refresca())
        assertEquals(listOf("6x60.0"), e.hechas(BANCA))
        g.noLlega = { false }
        g.sePierde = { it.op == "entreno/set.save" }
        assertTrue(e.hoy.refresca()) // y si la trae, no sale dos veces
        assertEquals(listOf("6x60.0"), e.hechas(BANCA))
    }

    @Test fun `con un servidor anterior se dice`() = runBlocking {
        s.responde["entreno/today.get"] = { p -> if (p.token !in s.valen) null else mal(404, "not_found") }
        val e = m.unido().entreno
        assertFalse(e.hoy.refresca())
        assertEquals(Fallo.ServidorAnterior, e.hoy.estado.value.fallo)
    }

    @Test fun `el descanso sigue al volver, aunque Android haya quitado su notificacion`() = runBlocking {
        val e = m.unido().entreno
        assertNull(e.descansoGuardado())
        val d = EntrenoDescanso(m.reloj.millis() + 90_000, 90, "Press banca · serie 2 de 3")
        e.guardaDescanso(d)
        m.reloj.ahora = m.reloj.ahora.plusSeconds(60)
        assertEquals(d, m.otraVez().entreno.descansoGuardado())
        // Con «+30 s» vale el último.
        val mas = d.copy(fin = d.fin + 30_000, segundos = 120)
        e.guardaDescanso(mas)
        m.reloj.ahora = m.reloj.ahora.plusSeconds(30)
        assertEquals(mas, m.otraVez().entreno.descansoGuardado())
        // Ya ha acabado, o han atrasado el reloj.
        m.reloj.ahora = m.reloj.ahora.plusSeconds(30)
        assertNull(m.otraVez().entreno.descansoGuardado())
        m.reloj.ahora = m.reloj.ahora.minusSeconds(3600)
        assertNull(m.otraVez().entreno.descansoGuardado())
        e.guardaDescanso(EntrenoDescanso(m.reloj.millis() + 90_000, 90, "x"))
        e.guardaDescanso(null)
        assertNull(m.otraVez().entreno.descansoGuardado())
        e.guardaDescanso(EntrenoDescanso(m.reloj.millis() + 90_000, 90, "x"))
        e.casa.desvincula()
        e.guardaDescanso(d)
        assertTrue(m.almacen.ficheros.keys.toString(), m.almacen.ficheros.isEmpty())
    }

    @Test fun `al desvincular no queda nada`() = runBlocking {
        val e = abierto()
        m.sinRed = true
        e.apunta(BANCA, rep(6))
        e.prepara("2026-11-03") { it.copy(rutina = "libre") }
        e.casa.desvincula()
        assertNull(e.hoy.estado.value.valor)
        assertTrue(m.almacen.ficheros.keys.toString(), m.almacen.ficheros.isEmpty())
        e.apunta(BANCA, rep(6))
        assertTrue(m.almacen.ficheros.isEmpty() && e.porMandar.value.isEmpty())
    }

    @Test fun `morir entre cada paso ni pierde ni duplica`() = runBlocking {
        for (pierde in listOf(false, true)) {
            var i = 1
            while (muereEn(i, pierde)) i++
            assertTrue("$i", i > 8)
        }
    }

    /** Un entreno sin red, y la app muere en la escritura [cuando] mientras sale. false: no ha llegado a morir. */
    private suspend fun muereEn(cuando: Int, pierde: Boolean): Boolean = Servidor().use { s ->
        val m = Movil(s).apply { reloj.ahora = Instant.parse("2026-11-03T18:00:00Z") }
        val g = Gimnasio(s, m.reloj)
        var e = abierto(m)
        e.apunta(BANCA, rep(1))
        m.sinRed = true
        e.apunta(BANCA, rep(2))
        e.apunta(BANCA, rep(3))
        e.corrige(BANCA, e.ve.hechas(BANCA)[0].copy(repes = 10))
        e.quita(e.ve.hechas(BANCA)[2].id)
        e.apunta(MILITAR, rep(4))
        e.termina("2026-11-03")
        val quiere = listOf("10x60.0", "2x60.0", "4x60.0")
        val vistas = HashSet<String>()
        g.sePierde = { p -> pierde && vistas.add(p.clave!!) }
        m.sinRed = false
        m.almacen.leQuedan = cuando
        repeat(6) { e.casa.vaciaCola() }
        val murio = m.almacen.muerto
        m.almacen.leQuedan = null
        e = otra(m)
        assertEquals("$cuando $pierde", quiere, e.hechas(BANCA) + e.hechas(MILITAR))
        repeat(6) { e.casa.vaciaCola() }
        assertTrue(e.hoy.refresca())
        assertEquals("$cuando $pierde", quiere, g.hechas(BANCA) + g.hechas(MILITAR))
        assertEquals("$cuando $pierde", quiere, e.hechas(BANCA) + e.hechas(MILITAR))
        assertNotNull(e.ve.sesion!!.acaba)
        assertEquals(0, g.choques)
        murio
    }

    @Test fun `al azar, el movil ve lo que se ha hecho y el servidor acaba igual`() = runBlocking {
        for (semilla in 1..40) Servidor().use { alAzar(semilla, it) }
    }

    private suspend fun alAzar(semilla: Int, s: Servidor) {
        val r = Random(semilla)
        val azar = Random(semilla * 31)
        val m = Movil(s).apply { reloj.ahora = Instant.parse("2026-11-03T18:00:00Z") }
        val g = Gimnasio(s, m.reloj)
        var e = abierto(m)
        val modelo = HashMap<String, Int>() // id → repeticiones
        val quitadas = ArrayList<EntrenoSerie>()
        g.noLlega = { synchronized(azar) { azar.nextInt(4) == 0 } }
        g.sePierde = { synchronized(azar) { azar.nextInt(4) == 0 } }
        fun ve() = (e.ve.hechas(BANCA) + e.ve.hechas(MILITAR)).associate { it.id to it.repes!! }
        repeat(50) { paso ->
            val x = e.ve.hechas(BANCA).randomOrNull(r)
            when (r.nextInt(12)) {
                0, 1, 2 -> {
                    val antes = ve().keys
                    e.apunta(BANCA, rep(paso + 1))
                    modelo[(ve().keys - antes).single()] = paso + 1
                }
                3, 4 -> x?.let { modelo[it.id] = paso + 1; e.corrige(BANCA, it.copy(repes = paso + 1)) }
                5 -> x?.let { modelo -= it.id; quitadas += it; e.quita(it.id) }
                6 -> quitadas.removeLastOrNull()?.let { modelo[it.id] = it.repes!!; e.corrige(BANCA, it) }
                7 -> m.sinRed = !m.sinRed
                8 -> e.hoy.refresca()
                9 -> e = otra(m)
                10 -> e.casa.vaciaCola()
                11 -> {
                    m.almacen.leQuedan = r.nextInt(1, 4)
                    e.casa.vaciaCola()
                    m.almacen.leQuedan = null
                    e = otra(m)
                }
            }
            assertEquals("semilla $semilla, paso $paso", modelo, ve())
        }
        m.sinRed = false
        g.noLlega = { false }
        g.sePierde = { false }
        assertTrue("$semilla", e.casa.vaciaCola())
        assertTrue("$semilla", e.hoy.refresca())
        assertEquals("semilla $semilla", modelo, g.series.mapValues { it.value.como.texto("reps")!!.toInt() })
        assertEquals("semilla $semilla", modelo, ve())
        assertEquals("semilla $semilla", 0, g.choques)
    }
}
