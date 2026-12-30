package io.github.odps.homeserver.nucleo

import java.time.Instant
import java.time.LocalDate
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlinx.coroutines.runBlocking
import kotlinx.coroutines.withContext
import kotlinx.coroutines.withTimeout
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.jsonArray
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.put
import mockwebserver3.MockResponse
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

private const val IBIZA = "019b5a60-3f1c-7d2a-8a51-000000000001"
private const val DE_OCTUBRE = "019b5a60-3f1c-7d2a-8a51-000000000002"
private const val ITV = "019b5a60-3f1c-7d2a-8a51-000000000007"
private const val SEGURO = "019b5a60-3f1c-7d2a-8a51-000000000008"

/** El fixture, con idempotencia y lo justo para repostar, borrar y dar por hecho. */
private class Taller(private val s: Servidor) {
    var pantalla = json.parseToJsonElement(fixture("coche/car.get")).jsonObject
    private val claves = HashMap<String, Pair<String, String>>()
    private var n = 100

    /** Claves repetidas con otro cuerpo: no puede haber ninguna. */
    @Volatile var choques = 0
    @Volatile var sePierde: (Pedido) -> Boolean = { false }
    @Volatile var dice: (Pedido) -> MockResponse? = { null }

    val repostajes get() = coche()["refuels"]!!.jsonArray.map { it.jsonObject }
    val tareas get() = coche()["tasks"]!!.jsonArray.map { it.jsonObject }
    private fun coche() = pantalla["vehicles"]!!.jsonArray[0].jsonObject

    init {
        listOf("car.get", "refuel.create", "refuel.delete", "task.done").forEach { op ->
            s.responde["coche/$op"] = { p -> if (p.token !in s.valen) null else synchronized(this) { contesta(p) } }
        }
    }

    private fun contesta(p: Pedido): MockResponse {
        if (p.op == "coche/car.get") return bien("$pantalla")
        check("nuevo-" !in "${p.cuerpo}") { "un id provisional ha llegado al servidor" }
        dice(p)?.let { return it }
        val cuerpo = p.op + p.cuerpo
        val r = claves[p.clave!!]?.let { (antes, r) -> if (antes == cuerpo) bien(r) else mal(422, "idempotency_key_reused").also { choques++ } }
            ?: haz(p)?.let { r -> bien(r).also { claves[p.clave] = cuerpo to r } }
            ?: MockResponse.Builder().code(400).addHeader("Content-Type", "application/json").body(fixture("coche/refuel.create-rechazo")).build()
        return if (sePierde(p)) MockResponse.Builder().code(502).addHeader("Content-Type", "text/html").body("<h1>502</h1>").build() else r
    }

    private fun haz(p: Pedido): String? = when (p.op) {
        "coche/refuel.create" -> {
            val (dia, km) = p.texto("day")!! to p.texto("km")!!.toInt()
            if (repostajes.any { it.texto("day")!! < dia && it.texto("km")!!.toInt() > km }) null
            else {
                val r = buildJsonObject {
                    put("id", "r-${++n}")
                    put("rev", n)
                    put("day", dia)
                    put("km", km)
                    put("liters", p.cuerpo["liters"]!!)
                    put("price", 1.439)
                    put("total_cents", p.cuerpo["total_cents"]!!)
                    put("l100", 6.1)
                }
                cambia("refuels", listOf(r) + repostajes)
                "{\"refuel\":$r}"
            }
        }
        "coche/refuel.delete" -> "{}".also { cambia("refuels", repostajes.filter { it.texto("id") != p.texto("id") }) }
        else -> if (tareas.none { it.texto("id") == p.texto("id") }) fixture("coche/task.done-ya-no-esta")
        else {
            val t = json.parseToJsonElement(fixture("coche/task.done")).jsonObject["task"]!!.jsonObject +
                mapOf("id" to JsonPrimitive(p.texto("id")), "rev" to JsonPrimitive(++n)) + (p.texto("next_day")?.let { mapOf("due_day" to JsonPrimitive(it)) }.orEmpty())
            cambia("tasks", tareas.map { if (it.texto("id") == p.texto("id")) JsonObject(t) else it })
            "{\"task\":${JsonObject(t)}}"
        }
    }

    fun cambia(campo: String, a: List<JsonElement>) {
        val coches = pantalla["vehicles"]!!.jsonArray
        pantalla = JsonObject(pantalla + ("vehicles" to JsonArray(listOf(JsonObject(coche() + (campo to JsonArray(a)))) + coches.drop(1))))
    }
}

class CocheTest {
    private val s = Servidor()
    private val m = Movil(s).apply { reloj.ahora = Instant.parse("2026-11-06T17:00:00Z") }
    private val t = Taller(s)
    private val hoy = LocalDate.parse("2026-11-06")

    @After fun cierra() = s.close()

    private val Coche.ve get() = todo.estado.value.valor!!.vehiculos[0]
    private fun apunte(km: Int = 44590, dia: LocalDate = hoy) = CocheApunte(IBIZA, dia, km, 37.2, 5353)
    private fun escritas() = s.pedidos.filter { it.op.startsWith("coche/") && it.op != "coche/car.get" }

    private suspend fun visto(): Coche = m.unido().coche.also {
        assertTrue(it.todo.refresca())
        s.pedidos.clear()
    }

    private suspend fun otra(): Coche = m.otraVez().coche.also { it.todo.loGuardado() }

    @Test fun `entiende los fixtures`() {
        fun lee(f: String) = json.decodeFromString(CocheTodo.serializer(), fixture("coche/$f"))
        val (ibiza, electrico) = lee("car.get").vehiculos
        assertEquals(43980 + 1366, ibiza.kmEl(hoy)) // 34 días a 40,17
        assertEquals(43980 + 14662, ibiza.kmEl(hoy.plusYears(3))) // un año como mucho
        assertEquals(listOf(CocheEstado.VENCIDA, CocheEstado.PRONTO, CocheEstado.BIEN, CocheEstado.BIEN), ibiza.tareas.map { it.estado(hoy) })
        assertTrue(electrico.electrico)
        assertNull(electrico.consumoMedio)
        assertEquals(0, electrico.kmEl(hoy))
        assertNull(lee("car.get-recien-anadido").gasolineras)
        assertTrue(lee("car.get-vacio").vehiculos.isEmpty())
    }

    @Test fun `sin red se ve apuntado y sale luego, con su consumo`() = runBlocking {
        val c = visto()
        m.sinRed = true
        assertEquals(CocheQueda.Espera, c.apunta(apunte()))
        val d = otra()
        val r = d.ve.repostajes[0]
        assertTrue(esProvisional(r.id) && r.id in d.porMandar.value)
        assertEquals(1.439, r.precio, 1e-9)
        assertNull(r.consumo)
        assertEquals(44590, d.ve.kmEl(hoy))
        assertEquals(5353, d.ve.meses.last().combustible)
        assertEquals(6.1, d.ve.consumoUltimo!!, 1e-9) // el de antes: el nuevo aún no se sabe
        m.reloj.ahora = m.reloj.ahora.plusSeconds(3 * 86400)
        m.sinRed = false
        assertTrue(d.casa.vaciaCola())
        assertEquals("2026-11-06", escritas().single().texto("day")) // el de cuando se apuntó
        assertEquals(6.1, d.ve.repostajes[0].consumo!!, 1e-9)
        assertEquals(5, d.ve.repostajes.size)
        assertTrue(d.porMandar.value.isEmpty())
    }

    @Test fun `con red contesta el consumo, y lo que se ve es lo del servidor`() = runBlocking {
        val c = visto()
        val r = (c.apunta(apunte()) as CocheQueda.Bien).valor!!
        assertEquals("r-101" to 6.1, r.id to r.consumo)
        assertEquals(1, s.de("coche/car.get").size)
        assertEquals(t.repostajes.map { it.texto("id") }, c.ve.repostajes.map { it.id })
    }

    @Test fun `con la respuesta perdida no se apunta dos veces, tampoco si la app muere`() = runBlocking {
        val c = visto()
        t.sePierde = { true }
        assertEquals(CocheQueda.Espera, c.apunta(apunte()))
        assertEquals(5, t.repostajes.size)
        val d = otra()
        assertEquals(5, d.ve.repostajes.size)
        t.sePierde = { false }
        assertTrue(d.todo.refresca())
        assertEquals(t.repostajes.map { it.texto("id") }, d.ve.repostajes.map { it.id })
        assertEquals(1, escritas().distinctBy { it.clave to it.cuerpo }.size)
        assertEquals(0, t.choques)
    }

    @Test fun `si la pantalla que llega ya lo trae, no se suma otra vez`() = runBlocking {
        val c = visto()
        val antes = s.responde.getValue("coche/car.get")
        withContext(Dispatchers.IO) {
            s.responde["coche/car.get"] = { p ->
                s.responde["coche/car.get"] = antes
                launch { c.apunta(apunte()) }
                runBlocking { withTimeout(20_000) { while (s.de("coche/refuel.create").isEmpty() || c.casa.pendientes.value > 0) delay(5) } }
                m.sinRed = true // y la siguiente, la que lo arreglaría, no llega
                antes(p)
            }
            assertTrue(c.todo.refresca())
        }
        assertEquals(t.repostajes.map { it.texto("id") }, c.ve.repostajes.map { it.id })
        assertEquals(0, c.ve.meses.last().combustible) // lo que dice el servidor de mentira
    }

    @Test fun `morir entre cada paso ni pierde ni duplica`() = runBlocking {
        var i = 1
        while (true) {
            val murio = Servidor().use { s ->
                val m = Movil(s).apply { reloj.ahora = m.reloj.ahora }
                val t = Taller(s)
                val c = m.unido().coche
                c.todo.refresca()
                m.sinRed = true
                c.apunta(apunte())
                c.hecho(ITV, CocheHecho(hoy, centimos = 4550))
                c.borra(DE_OCTUBRE)
                m.sinRed = false
                m.almacen.leQuedan = i
                c.casa.vaciaCola()
                val murio = m.almacen.muerto
                m.almacen.leQuedan = null
                val d = m.otraVez().coche
                d.todo.loGuardado()
                assertEquals("$i", 4, d.ve.repostajes.size)
                assertTrue("$i", d.casa.vaciaCola() && d.todo.refresca())
                assertEquals("$i", t.repostajes.map { it.texto("id") }, d.ve.repostajes.map { it.id })
                assertEquals("$i", 1, d.ve.repostajes.count { it.km == 44590 })
                assertEquals("$i", LocalDate.parse("2028-11-06"), d.ve.tareas.single { it.id == ITV }.dia)
                assertEquals("$i", 0, t.choques)
                murio
            }
            if (!murio) break
            i++
        }
        assertTrue("$i", i > 5)
    }

    @Test fun `uno rechazado se queda con su motivo, y corregido sale con otra clave`() = runBlocking {
        val c = visto()
        m.sinRed = true
        c.apunta(apunte(43000)) // en la web se ha apuntado otro mientras
        c.hecho(ITV, CocheHecho(hoy))
        m.sinRed = false
        c.casa.vaciaCola()
        assertEquals(LocalDate.parse("2028-11-06"), c.ve.tareas.single { it.id == ITV }.dia) // lo demás ha seguido
        val d = otra()
        val r = d.rechazadas.value.single()
        assertEquals("Los km no cuadran con el repostaje del 29 ago (43.320 km).", r.motivo)
        assertEquals(apunte(43000), d.apunteDe(r))
        assertEquals(4, d.ve.repostajes.size)
        assertEquals(CocheQueda.Mal(r.motivo), d.corrige(r, apunte(43001)))
        assertEquals(44590, (d.corrige(d.rechazadas.value.single(), apunte()) as CocheQueda.Bien).valor!!.km)
        assertTrue(d.rechazadas.value.isEmpty())
        assertEquals(3, s.de("coche/refuel.create").distinctBy { it.clave }.size)
    }

    @Test fun `sin el coche se dice, y no para lo demas`() = runBlocking {
        val c = visto()
        t.dice = { p -> if (p.op == "coche/refuel.create") mal(404, "not_found") else null }
        assertEquals(CocheQueda.Mal("Ese coche ya no está en tu cuenta."), c.apunta(apunte()))
        c.descarta(c.rechazadas.value.single().clave)
        assertTrue(c.casa.vaciaCola() && c.rechazadas.value.isEmpty())
    }

    @Test fun `borrar uno que no ha salido no manda nada, y corregir es borrar y apuntar`() = runBlocking {
        val c = visto()
        m.sinRed = true
        c.apunta(apunte())
        c.borra(c.ve.repostajes[0].id)
        assertEquals(43980, c.ve.ultimoKm)
        c.borra(DE_OCTUBRE)
        assertEquals(43320 to 0L, c.ve.ultimoKm to c.ve.meses.single { it.mes == "2026-10" }.combustible)
        c.apunta(apunte(43500))
        // Aunque borrar falle: sin él no cuadrarían los km.
        m.sinRed = false
        t.dice = { p -> if (p.op == "coche/refuel.delete") mal(500, "internal") else null }
        assertFalse(c.casa.vaciaCola())
        t.dice = { null }
        assertTrue(c.casa.vaciaCola())
        assertEquals(listOf("refuel.delete", "refuel.delete", "refuel.create"), escritas().map { it.op.substringAfter('/') })
        assertEquals(43500, c.ve.repostajes[0].km)
        assertTrue(c.rechazadas.value.isEmpty())
    }

    @Test fun `dar por hecho se ve, se corrige y se deshace antes de salir`() = runBlocking {
        val c = visto()
        m.sinRed = true
        assertEquals(CocheQueda.Espera, c.hecho(ITV, CocheHecho(hoy, 45400, 4550)))
        val x = c.ve.tareas.single { it.id == ITV }
        assertEquals(CocheHecho(hoy, 45400, 4550), x.hecha)
        assertEquals(CocheEstado.BIEN to null, x.estado(hoy) to x.dia)
        assertEquals(45400, c.ve.ultimoKm)
        c.hecho(ITV, CocheHecho(hoy.minusDays(1), centimos = 5000))
        c.hecho(SEGURO, CocheHecho(hoy))
        assertTrue(c.deshazHecho(SEGURO))
        assertNull(c.ve.tareas.single { it.id == SEGURO }.hecha)
        m.sinRed = false
        assertTrue(c.casa.vaciaCola())
        val p = escritas().single()
        assertEquals(listOf(ITV, "2026-11-05", null, "5000", null), listOf("id", "day", "km", "cost_cents", "next_day").map { p.texto(it) })
        assertNull(c.ve.tareas.single { it.id == ITV }.hecha)
    }

    @Test fun `la proxima se ve al momento, y repetir el hecho la pone`() = runBlocking {
        val c = visto()
        m.sinRed = true
        c.hecho(SEGURO, CocheHecho(hoy, proxima = hoy.plusYears(1)))
        val x = c.ve.tareas.single { it.id == SEGURO }
        assertEquals(hoy.plusYears(1), x.dia)
        assertEquals(listOf(CocheEstado.BIEN, CocheEstado.PRONTO, CocheEstado.VENCIDA), listOf(300L, 340L, 366L).map { x.estado(hoy.plusDays(it)) })
        m.sinRed = false
        val r = c.hecho(SEGURO, CocheHecho(hoy, proxima = hoy.plusYears(2))) as CocheQueda.Bien
        assertEquals(hoy.plusYears(2), r.valor!!.dia)
    }

    @Test fun `una tarea que ya no esta no se da por hecha en silencio`() = runBlocking {
        val c = visto()
        m.sinRed = true
        c.hecho(ITV, CocheHecho(hoy, centimos = 4550))
        t.cambia("tasks", t.tareas.filter { it.texto("id") != ITV })
        m.sinRed = false
        // La tarea de fondo, sin nadie mirando.
        m.otraVez().vaciaCola()
        val d = otra()
        val r = d.rechazadas.value.single()
        assertEquals("Esa tarea ya no está: no se ha apuntado nada." to CocheHecho(hoy, centimos = 4550), r.motivo to d.hechoDe(r))
        d.descarta(r.clave)
        assertTrue(d.rechazadas.value.isEmpty())
    }

    @Test fun `mira lo mismo que el servidor antes de apuntar`() = runBlocking {
        val v = visto().ve
        fun pegas(km: Int?, litros: Double? = null, centimos: Long? = null, dia: LocalDate = hoy) = v.pegas(dia, hoy, km, litros, centimos)
        assertTrue(pegas(44590, 37.2, 5353).isEmpty() && pegas(null).isEmpty())
        assertEquals("No cuadran con el repostaje del 3 oct (43.980 km).", pegas(43979).single().texto)
        assertEquals("No cuadran con el repostaje del 29 ago (43.320 km).", pegas(43321, dia = LocalDate.parse("2026-08-10")).single().texto)
        assertTrue(pegas(41999).single().run { impide && "42.000 km" in texto })
        assertFalse(v.copy(ultimoKm = 45000).pegas(hoy, hoy, 44590, null, null).single().impide)
        assertEquals(listOf(CocheCampo.LITROS), pegas(null, 0.0, 5353).map { it.campo })
        assertEquals("0,010 €/l no parece bien: revisa los litros y el total.", pegas(null, 53.53, 53).single().texto)
        assertEquals(listOf<Any?>(37.2, 37.2, .5, null, null, null), listOf("37,2", "37.2 ", ",5", "", "1.234,5", "a").map(::cocheNumero))
        assertEquals(5353L, cocheCentimos("53,53"))
    }

    @Test fun `lo del mes pasado, guardado, no se confunde con este`() = runBlocking {
        val c = visto()
        m.sinRed = true
        m.reloj.ahora = Instant.parse("2026-12-31T23:30:00Z") // en Madrid ya es enero
        assertEquals(LocalDate.parse("2027-01-01"), c.hoy())
        c.apunta(apunte(46000, c.hoy()))
        assertEquals(12, c.ve.meses.size)
        assertEquals(listOf(CocheMes("2026-11", otros = 635), CocheMes("2026-12"), CocheMes("2027-01", 5353)), c.ve.meses.takeLast(3))
    }

    @Test fun `con un servidor anterior espera, y al desvincular no queda nada`() = runBlocking {
        val c = visto()
        val sabe = HashMap(s.responde)
        sabe.keys.forEach { s.responde[it] = { mal(404, "not_found") } }
        assertEquals(CocheQueda.Espera, c.apunta(apunte()))
        assertFalse(c.todo.refresca())
        assertEquals(Fallo.ServidorAnterior, c.todo.estado.value.fallo)
        c.elige(IBIZA)
        assertEquals(IBIZA, otra().elegido())
        s.responde.putAll(sabe)
        assertTrue(c.casa.vaciaCola())
        c.casa.desvincula()
        c.elige(IBIZA)
        c.apunta(apunte())
        assertTrue(m.almacen.ficheros.keys.toString(), m.almacen.ficheros.isEmpty())
        assertNull(c.todo.estado.value.valor)
    }

}
