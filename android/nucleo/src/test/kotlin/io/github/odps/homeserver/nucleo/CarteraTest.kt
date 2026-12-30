package io.github.odps.homeserver.nucleo

import java.time.Instant
import java.time.LocalDate
import java.time.ZonedDateTime
import java.util.concurrent.CountDownLatch
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.cancelAndJoin
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.launch
import kotlinx.coroutines.runBlocking
import kotlinx.coroutines.withContext
import kotlinx.coroutines.withTimeout
import kotlinx.serialization.json.JsonArray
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

private const val CREA = "cartera/alert.create"
private const val QUITA = "cartera/alert.delete"
private const val APUNTA = "cartera/operation.create"
private const val VE = "cartera/portfolio.get"
private const val BTC = "019b5a60-3f1c-7d2a-8a51-000000000002"
private val UNA = CarteraOperacion(BTC, CarteraClase.COMPRA, "2026-11-05", "EUR", cantidad = 0.0025, precio = 50000.0, comision = 0.5, plataforma = "Kraken")
private const val ETH = "019b5a60-3f1c-7d2a-8a51-000000000004"
private const val DE_BTC = "019b5a60-3f1c-7d2a-8a51-000000000001"

private enum class Corte { NO_LLEGA, SE_PIERDE, QUINIENTOS }

/** Las alertas de una cartera, con idempotencia; lo demás es el fixture. */
private class Vigia(private val s: Servidor) {
    val alertas = mutableListOf<JsonObject>()
    private val claves = HashMap<String, Pair<String, String>>()
    @Volatile var choques = 0
    @Volatile var corta: (Pedido) -> Corte? = { null }

    init {
        listOf(VE, CREA, QUITA).forEach { op -> s.responde[op] = { p -> if (p.token !in s.valen) null else contesta(p) } }
    }

    val ids get() = synchronized(this) { alertas.map { it.texto("id")!! } }

    private fun contesta(p: Pedido): MockResponse = synchronized(this) {
        if (p.op == VE) {
            val v = json.parseToJsonElement(fixture(VE)).jsonObject
            return bien(JsonObject(v + ("alerts" to JsonArray(alertas))).toString())
        }
        check("nuevo-" !in p.cuerpo.toString()) { "un id provisional ha llegado al servidor" }
        val tunel = MockResponse.Builder().code(502).addHeader("Content-Type", "text/html").body("<h1>502</h1>").build()
        when (val que = corta(p)) {
            Corte.NO_LLEGA -> return tunel
            Corte.QUINIENTOS -> return mal(500, "internal")
            else -> {
                val cuerpo = p.op + p.cuerpo
                val r = claves[p.clave!!]?.let { (antes, r) -> if (antes == cuerpo) bien(r) else mal(422, "idempotency_key_reused").also { choques++ } }
                    ?: haz(p)?.let { r -> bien(r).also { claves[p.clave] = cuerpo to r } } ?: mal(404, "not_found", "No existe.")
                return if (que == Corte.SE_PIERDE) tunel else r
            }
        }
    }

    private fun haz(p: Pedido): String? {
        if (p.op == QUITA) {
            alertas.removeAll { it.texto("id") == p.texto("id") }
            return "{}"
        }
        if (p.texto("asset_id") !in setOf(BTC, ETH)) return null
        val a = buildJsonObject {
            put("id", "id-${claves.size}")
            put("rev", claves.size)
            put("asset_id", p.texto("asset_id"))
            put("text", "${p.texto("kind")} ${p.texto("price")} ${p.texto("repeat")}")
            put("active", true)
        }
        alertas += a
        return JsonObject(mapOf("alert" to a)).toString()
    }
}

class CarteraTest {
    private val s = Servidor()
    private val m = Movil(s)
    private val g = Vigia(s)

    @After fun cierra() = s.close()

    private val Cartera.ve get() = todo.estado.value.valor!!
    private suspend fun otra(m: Movil = this.m) = m.otraVez().cartera.also { it.todo.loGuardado() }
    private suspend fun abierta() = m.unido().cartera.also {
        assertTrue(it.todo.refresca())
        s.pedidos.clear()
    }

    private fun enMadrid(t: String) = ZonedDateTime.ofInstant(Instant.parse(t), CARTERA_ZONA)
    private fun lisa(t: String?) = t?.replace('\u00a0', ' ')

    @Test fun `se entiende todo lo del contrato`() = runBlocking {
        s.responde[VE] = { p -> if (p.token !in s.valen) null else bien(fixture(VE)) }
        val c = abierta()
        val v = c.ve
        assertEquals(552960L to 3894L, v.vale to v.delDia)
        assertEquals(6 to 3, v.posiciones.size to v.seguidos.size)
        assertEquals(LocalDate.of(2026, 11, 6), v.dia)
        assertEquals(0.0125, v.activo(BTC)!!.cantidad!!, 0.0) // la posición, no la que se sigue
        assertNull(v.activo(ETH)!!.cantidad)
        assertNull(v.seguidos.last().precio)
        assertNull(v.posiciones[1].delDiaPct) // falta: no es un 0
        assertEquals("ETH ha bajado de 2.050 €: ahora 2.000 € (−4,8 % hoy)", v.alertas.last().dijo!!.substringAfter(' '))
        assertNull(v.alertas[1].simbolo)
        assertEquals("2026-10-28" to 185325L, v.grafica.first().let { it.dia to it.costo })
        assertEquals(1, v.avisos.size)
        // Se abre con lo mismo, sin red y tras cerrar la app.
        m.sinRed = true
        assertEquals(v, otra().ve)

        // «En total» cuenta también lo vendido: es la cifra de la web, y no la de lo que se tiene.
        val conVentas = CarteraTodo(vale = 4_238_040, gana = 609_871, ganaEnTotal = 643_510)
        assertEquals("+17,7\u00a0%", carteraPct(conVentas.ganaEnTotalPct!!))
        assertEquals(null, conVentas.copy(ganaEnTotal = null).ganaEnTotalPct)
        assertEquals(4499L, json.decodeFromString(CarteraTodo.serializer(), fixture(VE)).ganaEnTotal)
        val vacia = json.decodeFromString(CarteraTodo.serializer(), fixture("cartera/portfolio.get-vacia"))
        assertTrue(vacia.posiciones.isEmpty() && vacia.masReciente == null && vacia.delDia == null)
    }

    @Test fun `una alerta sin red se ve, aguanta cerrar la app y sale una vez`() = runBlocking {
        val c = abierta()
        m.sinRed = true
        assertNull(c.avisame(BTC, porEncima = true, 70000.0, cadaVez = false))
        c.avisame(ETH, porEncima = false, 0.00001234, cadaVez = true)
        val d = otra()
        assertEquals(listOf("BTC por encima de 70.000 € (una vez)", "ETH por debajo de 0,00001234 € (cada vez)"), d.ve.alertas.map { lisa(it.texto) })
        assertTrue(d.ve.alertas.all { esProvisional(it.id) && it.encendida })
        m.sinRed = false
        assertTrue(d.casa.vaciaCola())
        assertEquals(g.ids, d.ve.alertas.map { it.id })
        val (uno, dos) = s.de(CREA)
        assertEquals(buildJsonObject { put("asset_id", BTC); put("kind", "above"); put("price", 70000.0) }, uno.cuerpo)
        assertEquals("below" to JsonPrimitive(true), dos.texto("kind") to dos.cuerpo["repeat"])
        assertEquals(0.00001234, dos.texto("price")!!.toDouble(), 0.0)
        assertTrue(d.todo.refresca())
        assertEquals(g.ids, d.ve.alertas.map { it.id })
    }

    @Test fun `ponerla y quitarla sin red no manda nada, y dos iguales son dos`() = runBlocking {
        val c = abierta()
        m.sinRed = true
        repeat(3) { c.avisame(BTC, true, 70000.0, false) }
        c.quita(c.ve.alertas[1].id)
        m.sinRed = false
        assertTrue(c.casa.vaciaCola())
        assertEquals(2, s.de(CREA).distinctBy { it.clave }.size)
        assertTrue(s.de(QUITA).isEmpty())
        assertEquals(2, c.ve.alertas.size)
        // Sin red también, una que ya está allí; y otra vez, aunque la hayan quitado en la web.
        m.sinRed = true
        c.quita(g.ids[0])
        assertEquals(listOf(g.ids[1]), otra().ve.alertas.map { it.id })
        g.alertas.removeAt(0)
        m.sinRed = false
        assertTrue(c.casa.vaciaCola())
        assertTrue(c.rechazadas.value.isEmpty())
        assertEquals(g.ids, c.ve.alertas.map { it.id })
    }

    @Test fun `quitarla mientras se crea va detras, con su id`() = runBlocking {
        val c = abierta()
        withContext(Dispatchers.IO) {
            val pedido = CountDownLatch(1)
            val sigue = CountDownLatch(1)
            val antes = s.responde.getValue(CREA)
            s.responde[CREA] = { p -> antes(p).also { pedido.countDown(); sigue.await() } }
            val alta = launch { c.avisame(BTC, true, 70000.0, false) }
            pedido.await()
            try {
                val quita = launch { c.quita(c.ve.alertas.single().id) }
                withTimeout(20_000) { c.todo.estado.first { it.valor!!.alertas.isEmpty() } }
                quita.cancelAndJoin()
            } finally {
                sigue.countDown()
            }
            alta.join()
        }
        assertTrue(c.casa.vaciaCola())
        assertEquals("id-0", s.de(QUITA).last().texto("id"))
        assertTrue(g.alertas.isEmpty() && c.ve.alertas.isEmpty())
    }

    @Test fun `si llega mientras se pregunta si quitarla, vale el id de antes`() = runBlocking {
        val c = abierta()
        m.sinRed = true
        c.avisame(BTC, true, 70000.0, false)
        val deAntes = c.ve.alertas.single().id
        m.sinRed = false
        assertTrue(c.casa.vaciaCola())
        otra().let { d -> // también tras cerrar la app
            d.quita(deAntes)
            assertEquals("id-0", s.de(QUITA).single().texto("id"))
            assertTrue(g.alertas.isEmpty() && d.ve.alertas.isEmpty())
        }
    }

    @Test fun `con la respuesta perdida no se crea otra ni se ve dos veces`() = runBlocking {
        val c = abierta()
        g.corta = { Corte.SE_PIERDE }
        assertNull(c.avisame(BTC, true, 70000.0, false))
        assertFalse(c.todo.refresca())
        assertEquals(1, c.ve.alertas.size)
        val d = otra()
        assertEquals(1, d.ve.alertas.size)
        g.corta = { null }
        assertTrue(d.todo.refresca())
        assertEquals(g.ids, d.ve.alertas.map { it.id })
        assertEquals(1, g.ids.size)
        assertEquals(1, s.de(CREA).distinctBy { it.clave to it.cuerpo }.size)
    }

    @Test fun `morir entre cada paso ni pierde ni duplica`() = runBlocking {
        for (pierde in listOf(false, true)) {
            var i = 1
            while (muereEn(i, pierde)) i++
            assertTrue("$i", i > 5)
        }
    }

    private suspend fun muereEn(cuando: Int, pierde: Boolean): Boolean = Servidor().use { s ->
        val m = Movil(s)
        val g = Vigia(s)
        val vieja = json.parseToJsonElement(fixture(CREA)).jsonObject.getValue("alert").jsonObject
        g.alertas += vieja
        var c = m.unido().cartera
        assertTrue(c.todo.refresca())
        m.sinRed = true
        c.avisame(BTC, true, 70000.0, false)
        c.quita(DE_BTC)
        c.avisame(ETH, false, 1500.0, true)
        val vistas = HashSet<String>()
        g.corta = { p -> Corte.SE_PIERDE.takeIf { pierde && vistas.add(p.clave!!) } }
        m.sinRed = false
        m.almacen.leQuedan = cuando
        repeat(4) { c.casa.vaciaCola() }
        val murio = m.almacen.muerto
        m.almacen.leQuedan = null
        c = otra(m)
        assertEquals("$cuando $pierde", 2, c.ve.alertas.size)
        repeat(4) { c.casa.vaciaCola() }
        assertTrue(c.todo.refresca())
        assertEquals("$cuando $pierde", listOf("above 70000.0 null", "below 1500.0 true"), g.alertas.map { it.texto("text") })
        assertEquals(g.ids, c.ve.alertas.map { it.id })
        assertEquals(0, g.choques)
        murio
    }

    @Test fun `lo que no quiere el servidor se dice, y se puede repetir o descartar`() = runBlocking {
        val c = abierta()
        s.responde[CREA] = { p -> if (p.token !in s.valen) null else MockResponse.Builder().code(400).addHeader("Content-Type", "application/json").body(fixture("cartera/alert.create-rechazo")).build() }
        assertNull(c.avisame(BTC, true, 70000.0, true))
        val d = otra()
        val r = d.rechazadas.value.single()
        assertEquals("Pon un precio mayor que cero." to "price", r.motivo to r.campo)
        assertEquals("BTC por encima de 70.000 € (cada vez)", lisa(d.texto(r)))
        assertTrue(d.ve.alertas.isEmpty()) // no vigila nada: no se ve como si lo hiciera
        s.responde[CREA] = { p -> if (p.token !in s.valen) null else bien(fixture("cartera/alert.create")) }
        d.reintenta(r.clave)
        assertEquals(DE_BTC, d.ve.alertas.single().id)

        // El activo se ha borrado en la web.
        s.responde[CREA] = { p -> if (p.token !in s.valen) null else mal(404, "not_found", "No existe.") }
        d.avisame(ETH, true, 9.0, false)
        val x = d.rechazadas.value.single()
        assertEquals(Cartera.NO_ESTA, x.codigo)
        assertTrue(x.motivo, "ya no está" in x.motivo)
        d.descarta(x.clave)
        assertTrue(d.rechazadas.value.isEmpty() && d.casa.pendientes.value == 0)
    }

    @Test fun `si falla una y otra vez, quitarla vuelve a verse y lo dice`() = runBlocking {
        g.alertas += json.parseToJsonElement(fixture(CREA)).jsonObject.getValue("alert").jsonObject
        val c = abierta()
        g.corta = { Corte.QUINIENTOS }
        c.quita(DE_BTC)
        repeat(5) { c.casa.vaciaCola() }
        val r = c.rechazadas.value.single()
        assertEquals("Borrar: BTC por encima de 55.000 € (cada vez)", c.texto(r))
        assertEquals(DE_BTC, c.ve.alertas.single().id)
        g.corta = { null }
        c.reintenta(r.clave)
        assertTrue(g.alertas.isEmpty() && c.ve.alertas.isEmpty())
    }

    @Test fun `si ya se cumple, lo sabe quien la ha puesto`() = runBlocking {
        val c = abierta()
        s.responde[CREA] = { p -> if (p.token !in s.valen) null else bien(fixture("cartera/alert.create-ya-se-cumple")) }
        val a = c.avisame(ETH, false, 2050.0, false)!!
        assertEquals(Instant.parse("2026-11-06T11:04:00Z") to false, a.salto to a.encendida)
        assertEquals("Saltó hoy a las 12:04", carteraEstado(a, enMadrid("2026-11-06T20:00:00Z")))
        assertEquals("Vigilando · saltó ayer a las 12:04", carteraEstado(a.copy(encendida = true), enMadrid("2026-11-07T20:00:00Z")))
        assertEquals("Sin enviar: aún no vigila nada", carteraEstado(CarteraAlerta("nuevo-1", encendida = true), enMadrid("2026-11-07T20:00:00Z")))
    }

    @Test fun `con un servidor anterior se dice, y al desvincular no queda nada`() = runBlocking {
        val c = m.unido().cartera
        val sabe = HashMap(s.responde)
        sabe.keys.forEach { s.responde[it] = { mal(404, "not_found") } }
        assertFalse(c.todo.refresca())
        assertEquals(Fallo.ServidorAnterior, c.todo.estado.value.fallo)
        s.responde.putAll(sabe)
        assertTrue(c.todo.refresca())
        m.sinRed = true
        c.avisame(BTC, true, 70000.0, false)
        c.casa.desvincula()
        assertNull(c.todo.estado.value.valor)
        assertTrue(m.almacen.ficheros.keys.toString(), m.almacen.ficheros.isEmpty())
        assertTrue(c.porMandar.value.isEmpty())
    }

    /** Apunta con idempotencia; [no]: lo que rechaza, con su respuesta. */
    private fun apunta(hechas: MutableList<JsonObject>, corta: (Pedido) -> Corte? = { null }, no: (Pedido) -> String? = { null }) {
        val claves = HashMap<String, JsonObject>()
        s.responde[APUNTA] = { p ->
            check("nuevo-" !in p.cuerpo.toString()) { "un id provisional ha llegado al servidor" }
            val que = corta(p)
            val rechazo = no(p)
            if (p.token !in s.valen) null
            else if (que == Corte.NO_LLEGA) MockResponse.Builder().code(502).body("<h1>502</h1>").build()
            else if (rechazo != null) MockResponse.Builder().code(400).addHeader("Content-Type", "application/json").body(fixture("cartera/$rechazo")).build()
            else {
                val antes = claves.putIfAbsent(p.clave!!, p.cuerpo)
                check(antes == null || antes == p.cuerpo) { "la misma clave con otra cosa" }
                if (antes == null) hechas += p.cuerpo
                if (que == Corte.SE_PIERDE) MockResponse.Builder().code(502).body("<h1>502</h1>").build() else bien(fixture(APUNTA))
            }
        }
    }

    @Test fun `lo apuntado sin red se ve sin contar, aguanta cerrar la app y sale una vez`() = runBlocking {
        val c = abierta()
        val hechas = mutableListOf<JsonObject>()
        var corte: Corte? = null
        apunta(hechas, { corte })
        m.sinRed = true
        assertEquals(CarteraApuntada.POR_MANDAR, c.apunta(UNA))
        val d = otra()
        val x = d.ve.apuntes.single()
        assertEquals(Triple(UNA, "BTC", false), Triple(x.operacion, x.simbolo, x.servidorAnterior))
        assertEquals(552960L to 0.0125, d.ve.vale to d.ve.activo(BTC)!!.cantidad) // lo del servidor no se toca
        assertEquals(1, d.cambios.value)
        // Llega, pero se pierde la respuesta: se repite igual.
        m.sinRed = false
        corte = Corte.SE_PIERDE
        d.casa.vaciaCola()
        assertFalse(d.quitaApunte(x.id)) // puede estar ya allí
        corte = null
        assertTrue(otra().let { e -> e.casa.vaciaCola() && e.ve.apuntes.isEmpty() })
        assertEquals(
            buildJsonObject {
                put("asset_id", BTC); put("kind", "buy"); put("day", "2026-11-05"); put("currency", "EUR")
                put("quantity", 0.0025); put("price", 50000.0); put("fee", 0.5); put("platform", "Kraken")
            },
            hechas.single(),
        )
        assertEquals(1, s.de(APUNTA).distinctBy { it.clave }.size)
    }

    @Test fun `apuntado, se ve como queda aunque la cartera no vuelva a llegar`() = runBlocking {
        val c = abierta()
        apunta(mutableListOf())
        s.responde[VE] = { mal(500, "internal") }
        assertEquals(CarteraApuntada.HECHA, c.apunta(UNA))
        assertEquals(0.015, c.ve.activo(BTC)!!.cantidad!!, 1e-9)
        assertEquals(listOf("Kraken"), c.ve.activo(BTC)!!.plataformas)
        assertTrue(c.ve.apuntes.isEmpty() && c.ve.posiciones.size == 6)
        // Y si ya no queda nada, deja de estar.
        s.responde[APUNTA] = { bien(fixture(APUNTA).replace("0.015000000000000001", "0")) }
        c.apunta(UNA.copy(clase = CarteraClase.VENTA))
        assertEquals(5, c.ve.posiciones.size)
    }

    @Test fun `quitarlo antes de que salga no manda nada`() = runBlocking {
        val c = abierta()
        val hechas = mutableListOf<JsonObject>()
        apunta(hechas)
        m.sinRed = true
        c.apunta(UNA)
        c.apunta(UNA) // dos iguales son dos
        assertTrue(c.quitaApunte(c.ve.apuntes[0].id))
        m.sinRed = false
        assertTrue(c.casa.vaciaCola())
        assertEquals(1, hechas.size)
    }

    @Test fun `vender de mas lo dice el servidor, y se corrige sin escribirlo otra vez`() = runBlocking {
        val c = abierta()
        val hechas = mutableListOf<JsonObject>()
        apunta(hechas) { p -> "operation.create-de-mas".takeIf { p.texto("quantity")!!.toDouble() > 1 } }
        val venta = CarteraOperacion(BTC, CarteraClase.VENTA, "2026-11-06", "EUR", cantidad = 1.5, precio = 50000.0, nota = "x")
        assertEquals(CarteraApuntada.RECHAZADA, c.apunta(venta))
        val d = otra()
        val r = d.rechazadas.value.single()
        assertEquals("En esa fecha te quedaban 0,015, y has puesto 1,5. Si te falta una compra, apúntala antes." to "quantity", r.motivo to r.campo)
        assertEquals("Venta de 1,5 BTC a 50.000 €", lisa(d.texto(r)))
        assertEquals(venta, d.operacion(r))
        assertTrue(d.ve.apuntes.isEmpty())
        assertEquals(CarteraApuntada.HECHA, d.corrige(r, venta.copy(cantidad = 0.01, nota = null)))
        assertEquals(listOf("0.01", null), hechas.single().let { listOf(it.texto("quantity"), it.texto("note")) })
        assertTrue(d.rechazadas.value.isEmpty())

        // El activo se ha borrado en la web: no es lo mismo que un servidor que no sabe.
        apunta(hechas) { "operation.create-sin-activo" }
        assertEquals(CarteraApuntada.RECHAZADA, d.apunta(UNA))
        assertEquals(Cartera.SU_ACTIVO, d.rechazadas.value.single().campo)
    }

    @Test fun `una venta va detras de la compra que aun no ha salido`() = runBlocking {
        val c = abierta()
        val hechas = mutableListOf<JsonObject>()
        val venta = UNA.copy(clase = CarteraClase.VENTA)
        s.responde[APUNTA] = { mal(500, "internal") }
        c.apunta(UNA)
        c.apunta(venta)
        c.apunta(venta.copy(activo = ETH)) // la de otro no espera
        assertEquals(listOf("buy", "sell"), s.de(APUNTA).map { it.texto("kind") }.distinct())
        assertTrue(s.de(APUNTA).filter { it.texto("kind") == "sell" }.all { it.texto("asset_id") == ETH })
        apunta(hechas)
        assertTrue(c.casa.vaciaCola())
        assertEquals(listOf("buy", "sell"), hechas.filter { it.texto("asset_id") == BTC }.map { it.texto("kind") })
    }

    @Test fun `con un servidor que no sabe apuntar espera, se dice, y las alertas salen`() = runBlocking {
        val c = abierta()
        s.responde[APUNTA] = { mal(404, "not_found", "No existe.") }
        assertEquals(CarteraApuntada.SERVIDOR_ANTERIOR, c.apunta(UNA))
        val d = otra()
        assertTrue(d.ve.apuntes.single().servidorAnterior && d.rechazadas.value.isEmpty())
        assertTrue(d.avisame(BTC, true, 70000.0, false) != null)
        assertTrue(d.todo.refresca()) // y se sigue mirando
        assertEquals(UNA, d.ve.apuntes.single().operacion)
        // No ha llegado a hacerse: se puede quitar.
        d.apunta(UNA.copy(cantidad = 9.0))
        assertTrue(d.quitaApunte(d.ve.apuntes[1].id))
        // Se actualiza.
        val hechas = mutableListOf<JsonObject>()
        apunta(hechas)
        assertTrue(d.casa.vaciaCola())
        assertEquals("0.0025", hechas.single().texto("quantity"))
        assertTrue(d.ve.apuntes.isEmpty())
    }

    @Test fun `lo apuntado se dice entero, y lo que falta tambien`() {
        fun dice(o: CarteraOperacion) = lisa(carteraApunte(o, "BTC"))
        val nada = CarteraOperacion(BTC, CarteraClase.COMPRA, "2026-11-05", "USD")
        assertEquals("Compra de 0,0025 BTC a 50.000 €", dice(UNA))
        assertEquals("Venta de 1.234.567,123456789 BTC por 1.000.000 $ en total", dice(nada.copy(clase = CarteraClase.VENTA, cantidad = 1234567.123456789, total = 1e6)))
        assertEquals("Dividendo de BTC: 12,40 $", dice(nada.copy(clase = CarteraClase.DIVIDENDO, total = 12.4)))
        assertEquals("Recompensa de 0,5 BTC", dice(nada.copy(clase = CarteraClase.RECOMPENSA, cantidad = .5)))
        assertEquals("Comisión de 0,0001 BTC", dice(nada.copy(clase = CarteraClase.COMISION, cantidad = .0001)))
        assertEquals("Compra de un activo", lisa(carteraApunte(nada, null)))
        assertEquals(listOf("Falta la cantidad.", "Falta el precio.", null), listOf(nada, nada.copy(cantidad = 1.0), nada.copy(cantidad = 1.0, total = 3.0)).map(::carteraFalta))
        assertEquals(
            listOf("Falta el importe.", "Falta la cantidad.", "Falta el importe, o las unidades que se cobraron."),
            listOf(CarteraClase.DIVIDENDO, CarteraClase.RECOMPENSA, CarteraClase.COMISION).map { carteraFalta(nada.copy(clase = it)) },
        )
        // En unidades, un solo punto es el decimal, como en la web; en dinero, son miles.
        assertEquals(listOf(1.5, 1500.0, 1234567.0, 0.25, null, null), listOf("1.500", "1.500,0", "1.234.567", "0,25", "0", "diez").map(::carteraLeeCantidad))
        // Lo que se vuelve a escribir es lo mismo, por pequeño o grande que sea.
        for (v in listOf(0.123456789, 0.00000001, 150000.0, 1500.0, 999999999.99)) assertEquals(v, carteraLeeCantidad(carteraEscribe(v))!!, 0.0)
        assertEquals(listOf("1500", "0,00000001", ""), listOf(1500.0, 0.00000001, null).map(::carteraEscribe))
        assertEquals(listOf("0,22452901", "0,123456789", "812,4417"), listOf(0.22452900999999997, 0.123456789, 812.4417).map(::carteraTodo))
    }

    @Test fun `una alerta dice su precio entero, y un cambio cabe en una linea`() {
        fun dice(p: Double) = lisa(carteraAlerta(CarteraActivo("a", "BTC", moneda = "EUR"), true, p, false))
        assertEquals(
            listOf("BTC por encima de 45.000,5 € (una vez)", "BTC por encima de 45.000 € (una vez)", "BTC por encima de 0,00001234 € (una vez)"),
            listOf(45000.5, 45000.0, .00001234).map(::dice),
        )
        assertEquals(listOf("−294 €", "+6.435 €", "−2,94 €", "0,00 €"), listOf(-29400L, 643512, -294, 0).map { lisa(carteraCambio(it)) })
    }

    @Test fun `los numeros, como en la web`() {
        assertEquals(listOf("5.529,60 €", "0,05 €", "−1.234.567,89 €", "0,00 €"), listOf(552960L, 5, -123456789, 0).map { lisa(carteraEuros(it)) })
        assertEquals(listOf("+38,94 €", "−1,15 €", "0,00 €"), listOf(3894L, -115, 0).map { lisa(carteraEuros(it, signo = true)) })
        assertEquals(listOf("+0,7 %", "−38,3 %", "0,0 %", "0,0 %"), listOf(0.71, -38.3, 0.0, -0.04).map { lisa(carteraPct(it)) })
        assertEquals(
            listOf("50.120 €", "2.050 €", "80,50 $", "0,1234 £", "0,00001234 €", "15,00 SEK"),
            listOf(50120.0 to "EUR", 2050.0 to "EUR", 80.5 to "USD", 0.1234 to "GBP", 0.00001234 to "EUR", 15.0 to "SEK").map { (v, m) -> lisa(carteraPrecio(v, m)) },
        )
        assertEquals("1.234,56 €", lisa(carteraPrecioExacto(1234.56, "EUR")))
        assertEquals(listOf("0,0125", "150.000", "100,5"), listOf(0.0125, 150000.0, 100.5).map(::carteraCantidad))
    }

    /** Los casos de platform/fmtes, que es quien lo lee en la web. */
    @Test fun `un precio se lee como lo escribe la gente`() {
        mapOf(
            "70.000" to 70000.0, "70.000 €" to 70000.0, "1.234,56" to 1234.56, "1,234.56" to 1234.56, "0,00001234" to 0.00001234, "0.125" to 0.125,
            "1234.567" to 1234.567, "70 000" to 70000.0, "1.234.567" to 1234567.0, "12,5" to 12.5, "1,234" to 1.234, "5." to 5.0, ",5" to .5, "0.500" to .5,
        ).forEach { (t, v) -> assertEquals(t, v, carteraLeePrecio(t)) }
        listOf("", " ", ".", "abc", "1e5", "-5", "0", "0,00", "12 50", "1.23.45", "1.2,3", "1,234,567", "1234.567,8", "0.123.456", "1..5", "٣", "9".repeat(20))
            .forEach { assertNull(it, carteraLeePrecio(it)) }
    }

    @Test fun `hoy solo es hoy`() {
        val v = json.decodeFromString(CarteraTodo.serializer(), fixture(VE)) // viernes 6, a las 12:00
        fun precios(t: String) = carteraPreciosDe(v, enMadrid(t))
        assertEquals("Precios de las 12:00", precios("2026-11-06T20:00:00Z"))
        assertEquals("Precios de ayer a las 12:00", precios("2026-11-06T23:00:00Z")) // en Madrid ya es sábado
        assertEquals("Precios del viernes a las 12:00", precios("2026-11-09T07:00:00Z"))
        assertEquals("Precios del 6 de noviembre a las 12:00", precios("2026-11-13T12:00:00Z"))
        assertEquals("el 6 de noviembre de 2026", carteraDia(v.dia!!, enMadrid("2027-01-02T12:00:00Z")))
        // Quien esté en otro huso ve lo mismo.
        assertEquals("ayer", carteraDia(v.dia!!, ZonedDateTime.parse("2026-11-06T18:30:00-05:00[America/Bogota]")))

        val ahora = enMadrid("2026-11-09T07:00:00Z")
        fun de(origen: String) = carteraDeDonde(v.activo(BTC)!!.copy(origen = origen), ahora)
        assertEquals("Precio del viernes a las 12:00", de("market"))
        assertEquals("Puesto a mano, del viernes a las 12:00", de("manual"))
        assertEquals("Último cierre guardado, del viernes", de("close"))
        assertEquals("El de tu última operación", carteraDeDonde(v.posiciones[4], ahora))
        assertNull(carteraDeDonde(v.seguidos.last(), ahora))
        val cierre = v.copy(posiciones = listOf(v.posiciones[0].copy(origen = "close")), seguidos = emptyList())
        assertEquals("Precios del cierre del viernes", carteraPreciosDe(cierre, ahora))
        assertNull(carteraPreciosDe(CarteraTodo(), ahora))
    }

    @Test fun `la grafica va por dias, y plana no es un precipicio`() {
        val v = json.decodeFromString(CarteraTodo.serializer(), fixture(VE))
        val t = carteraTrazo(v.grafica.reversed())!!
        assertEquals(LocalDate.of(2026, 10, 28) to LocalDate.of(2026, 11, 6), t.desde to t.hasta)
        assertEquals(552960L to 185325L, t.alto to t.bajo)
        assertEquals(0f to 1f, t.vale.last() to t.costo.first())
        assertEquals(1f / 9, t.x[1], 1e-6f)
        fun dia(d: Int, c: Long) = CarteraPunto("2026-11-0$d", c, c)
        // Falta un día: su hueco se nota.
        assertEquals(listOf(0f, 1f / 3, 1f), carteraTrazo(listOf(dia(1, 0), dia(2, 5), dia(4, 9)))!!.x)
        for (c in listOf(0L, 100_000L)) assertTrue(carteraTrazo(listOf(dia(1, c), dia(2, c)))!!.vale.all { it == .5f })
        assertNull(carteraTrazo(listOf(dia(1, 5))))
        assertNull(carteraTrazo(emptyList()))
        assertEquals(listOf("999,50 €", "12.346 €"), listOf(99950L, 1234560).map { lisa(carteraEscala(it)) })
    }
}
