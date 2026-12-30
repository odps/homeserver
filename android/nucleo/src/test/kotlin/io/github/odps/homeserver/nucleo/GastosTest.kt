package io.github.odps.homeserver.nucleo

import java.time.Duration
import java.time.LocalDate
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.cancelAndJoin
import kotlinx.coroutines.launch
import kotlinx.coroutines.runBlocking
import kotlinx.coroutines.withContext
import kotlinx.coroutines.withTimeout
import kotlinx.serialization.json.JsonNull
import mockwebserver3.MockResponse
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

private const val NOV = "2026-11"
private const val OCIO = "cat-ocio"
private const val COMIDA = "cat-comida"
private const val OTROS = "cat-otros"

/** Con revisiones, conflictos e idempotencia, y solo con los campos que admite, como el de verdad. */
private class Contable(private val s: Servidor) {
    enum class Falla { NO_LLEGA, SE_PIERDE, QUINIENTOS }

    val categorias = linkedMapOf(OCIO to GastosCategoria(OCIO, "Ocio", 12000), COMIDA to GastosCategoria(COMIDA, "Comida"), OTROS to GastosCategoria(OTROS, "Otros"))
    val movimientos = mutableListOf<GastosMovimiento>()
    val suscripciones = mutableListOf<GastosSuscripcion>()
    private val claves = HashMap<String, Pair<String, String>>()
    private var rev = 0L

    /** Claves repetidas con otro cuerpo: no puede haber ninguna. */
    @Volatile var choques = 0
    @Volatile var falla: (Pedido) -> Falla? = { null }

    init {
        listOf(
            "month.summary", "movement.list", "category.list", "subscription.list", "movement.create", "movement.update", "movement.delete",
            "subscription.create", "subscription.update", "subscription.delete", "subscription.charge",
        ).forEach { op -> s.responde["gastos/$op"] = { p -> if (p.token !in s.valen) null else contesta(p) } }
    }

    fun gasto(nombre: String, centimos: Long, dia: String = "2026-11-05", categoria: String? = OTROS, tipo: String = "expense") = synchronized(this) {
        ++rev
        GastosMovimiento("m$rev", dia, centimos, nombre, tipo, categoria, categorias[categoria]?.nombre, rev = rev).also { movimientos.add(0, it) }
    }

    fun suscripcion(nombre: String, centimos: Long, proximo: String) = synchronized(this) {
        ++rev
        GastosSuscripcion("s$rev", nombre, centimos, "monthly", proximo, 3, OTROS, "Otros", alMes = centimos, rev = rev).also { suscripciones += it }
    }

    /** Algo que cambia en otro sitio. */
    fun toca(id: String, como: (GastosSuscripcion) -> GastosSuscripcion = { it }) = synchronized(this) {
        suscripciones.replaceAll { if (it.id == id) como(it).copy(rev = ++rev) else it }
    }

    fun tocaMovimiento(id: String, como: (GastosMovimiento) -> GastosMovimiento) = synchronized(this) {
        movimientos.replaceAll { if (it.id == id) como(it).copy(rev = ++rev) else it }
    }

    fun mes(mes: String) = synchronized(this) {
        val suyos = movimientos.filter { it.mes == mes }.sortedByDescending { it.dia }
        val gastos = suyos.filter { !it.ingreso }
        val lineas = categorias.values.map { c -> GastosLinea(c.id, c.nombre, gastos.filter { it.categoriaId == c.id }.sumOf { it.centimos }, c.presupuesto) }
            .filter { l -> l.presupuesto > 0 || suyos.any { it.categoriaId == l.id } }
        GastosMes(
            mes, gastos.sumOf { it.centimos }, suyos.filter { it.ingreso }.sumOf { it.centimos }, lineas.sumOf { it.presupuesto },
            lineas.filter { it.presupuesto > 0 }.sumOf { it.gastado }, lineas, suyos,
        )
    }

    private fun de(m: GastosMovimiento) = json.encodeToString(GastosMovimiento.serializer(), m)
    private fun de(x: GastosSuscripcion) = json.encodeToString(GastosSuscripcion.serializer(), x)

    private fun contesta(p: Pedido): MockResponse = synchronized(this) {
        val tunel = MockResponse.Builder().code(502).addHeader("Content-Type", "text/html").body("<h1>502</h1>").build()
        when (p.op) {
            "gastos/month.summary" -> return bien(json.encodeToString(GastosMes.serializer(), mes(p.texto("month") ?: NOV).copy(movimientos = emptyList())))
            "gastos/movement.list" -> return bien(json.encodeToString(GastosPagina.serializer(), GastosPagina(mes(p.texto("month") ?: NOV).movimientos)))
            "gastos/category.list" -> return bien(json.encodeToString(GastosCategorias.serializer(), GastosCategorias(categorias.values.toList())))
            "gastos/subscription.list" -> return bien(json.encodeToString(GastosSuscripciones.serializer(),
                GastosSuscripciones(suscripciones.sortedBy { it.proximo }, suscripciones.sumOf { it.alMes }, suscripciones.sumOf { it.alMes } * 12)))
        }
        check("nuevo-" !in p.cuerpo.toString()) { "un id provisional ha llegado al servidor" }
        check(p.cuerpo.none { (k, v) -> v is JsonNull || k.startsWith("_") }) { "el servidor no lo admite" }
        val que = falla(p)
        if (que == Falla.NO_LLEGA) return tunel
        if (que == Falla.QUINIENTOS) return mal(500, "internal")
        val cuerpo = p.op + p.cuerpo
        val r = claves[p.clave!!]?.let { (antes, r) -> if (antes == cuerpo) bien(r) else mal(422, "idempotency_key_reused").also { choques++ } }
            ?: haz(p).let { (r, bien) -> if (bien == null) r!! else bien(bien).also { claves[p.clave] = cuerpo to bien } }
        if (que == Falla.SE_PIERDE) tunel else r
    }

    private fun no(campo: String, mensaje: String) = MockResponse.Builder().code(400).addHeader("Content-Type", "application/json")
        .body("""{"error":{"code":"invalid_input","message":"$mensaje","field":"$campo"}}""").build() to null

    private fun haz(p: Pedido): Pair<MockResponse?, String?> {
        val id = p.texto("id")
        val op = p.op.substringAfter('.')
        val deSub = "subscription" in p.op
        val hay: GastosFicha? = if (deSub) suscripciones.find { it.id == id } else movimientos.find { it.id == id }
        if (id != null && hay == null) return mal(404, "not_found", "No existe.") to null
        val (suRev, actual) = when (hay) {
            is GastosMovimiento -> hay.rev to de(hay)
            is GastosSuscripcion -> hay.rev to de(hay)
            null -> 0L to ""
        }
        check(op != "charge" || p.texto("if_rev") != null)
        if (hay != null && p.texto("if_rev")?.let { it.toLong() != suRev } == true) {
            return MockResponse.Builder().code(409).addHeader("Content-Type", "application/json")
                .body("""{"error":{"code":"conflict","message":"Ha cambiado desde que lo abriste.","details":{"current":$actual}}}""").build() to null
        }
        if (op == "delete") {
            movimientos.removeAll { it.id == id }
            suscripciones.removeAll { it.id == id }
            return null to "{}"
        }
        if (op == "charge") {
            val x = (hay as GastosSuscripcion).copy(proximo = LocalDate.parse(hay.proximo).plusMonths(1).toString(), rev = ++rev)
            suscripciones.replaceAll { if (it.id == id) x else it }
            val m = gasto(hay.nombre, hay.centimos, hay.proximo, hay.categoriaId).copy(origen = "subscription")
            movimientos[0] = m
            return null to """{"movement":${de(m)},"subscription":${de(x)}}"""
        }
        val centimos = p.texto("amount_cents")!!.toLong()
        if (centimos == 0L) return no("amount_cents", "Falta el importe.")
        val cat = p.texto("category") ?: OTROS
        if (cat !in categorias) return no("category", "Elige una categoría de la lista.")
        val suyo = id ?: "n${rev + 1}"
        if (deSub) {
            val x = GastosSuscripcion(suyo, p.texto("name")!!, centimos, p.texto("period")!!, p.texto("next")!!, p.texto("notice_days")!!.toInt(),
                cat, categorias[cat]!!.nombre, p.texto("account"), p.texto("note"), centimos, ++rev)
            if (hay == null) suscripciones += x else suscripciones.replaceAll { if (it.id == id) x else it }
            return null to """{"subscription":${de(x)}}"""
        }
        val m = GastosMovimiento(suyo, p.texto("day")!!, centimos, p.texto("concept")!!, p.texto("kind")!!, cat, categorias[cat]!!.nombre, p.texto("account"), p.texto("note"), rev = ++rev)
        if (hay == null) movimientos.add(0, m) else movimientos.replaceAll { if (it.id == id) m else it }
        val l = mes(m.mes).lineas.find { it.id == cat && it.presupuesto > 0 }
        val presupuesto = if (hay == null && l != null) ""","budget":{"category":"${l.nombre}","budget_cents":${l.presupuesto},"left_cents":${l.queda}}""" else ""
        return null to """{"movement":${de(m)}$presupuesto}"""
    }
}

class GastosTest {
    private val s = Servidor()
    private val m = Movil(s)
    private val c = Contable(s)

    @After fun cierra() = s.close()

    private fun Homeserver.suyos(espera: Duration = Duration.ofMillis(1)) = Gastos(this, espera).also { apps["gastos"] = it }
    private suspend fun otra(m: Movil = this.m): Gastos = m.otraVez().suyos().also { it.meses[NOV].loGuardado(); it.suscripciones.loGuardado() }
    private val Gastos.mes get() = meses[NOV].estado.value.valor!!
    private val Gastos.subs get() = suscripciones.estado.value.valor!!
    private fun Gastos.uno(nombre: String) = mes.movimientos.single { it.nombre == nombre }
    private fun nuevo(nombre: String, centimos: Long, dia: String = "2026-11-09", categoria: String? = null) =
        GastosMovimiento("", dia, centimos, nombre, categoriaId = categoria, categoria = c.categorias[categoria]?.nombre)

    private suspend fun listo(espera: Duration = Duration.ofMillis(1)): Gastos {
        val g = m.unido().suyos(espera)
        assertTrue(g.meses[NOV].refresca() && g.suscripciones.refresca() && g.categorias.refresca())
        s.pedidos.clear()
        return g
    }

    private fun ops() = s.pedidos.map { it.op }.filter { it.startsWith("gastos/") && !it.endsWith(".list") && !it.endsWith(".summary") }.map { it.substringAfter('/') }

    /** Lo apunta y no espera a que se acabe el rato de deshacer. */
    private suspend fun aMedias(que: suspend () -> Unit, ya: () -> Boolean, luego: suspend () -> Unit) = withContext(Dispatchers.IO) {
        val j = launch { que() }
        withTimeout(20_000) { while (!ya()) kotlinx.coroutines.delay(1) }
        luego()
        j.cancelAndJoin()
    }

    @Test fun `los ejemplos del contrato se entienden`() {
        val mes = json.decodeFromString(GastosMes.serializer(), fixture("gastos/month.summary"))
        assertEquals(listOf(56124L, 167500L, 60000L, 6975L), listOf(mes.gastado, mes.ingresado, mes.presupuesto, mes.queda))
        assertEquals(listOf("Ocio", "Mascotas"), mes.lineas.filter { it.pasada }.map { it.nombre })
        assertNull(mes.lineas.single { it.nombre == "Sin categoría" }.id)
        val lista = json.decodeFromString(GastosPagina.serializer(), fixture("gastos/movement.list")).items
        assertEquals(10, lista.size)
        assertEquals("de-ejemplo", json.decodeFromString(GastosPagina.serializer(), fixture("gastos/movement.list-sigue")).sigue)
        // Lo que hace el móvil con uno nuevo es lo que contesta el servidor.
        val entradas = json.parseToJsonElement(fixture("gastos/movement.create")).let { it as kotlinx.serialization.json.JsonObject }
        val m = json.decodeFromJsonElement(GastosMovimiento.serializer(), entradas.getValue("movement"))
        val p = json.decodeFromJsonElement(GastosPresupuesto.serializer(), entradas.getValue("budget"))
        val con = mes.copy(movimientos = lista).con(m)
        assertEquals(p.queda, con.lineas.single { it.nombre == p.categoria }.queda)
        assertEquals(m, con.movimientos.first())
        assertEquals(con, con.con(m))
        assertEquals(mes.copy(movimientos = lista), con.sin(m.id))
        val subs = json.decodeFromString(GastosSuscripciones.serializer(), fixture("gastos/subscription.list"))
        assertEquals(6 to 16220L, subs.todas.size to subs.alMes)
        for (x in subs.todas) assertEquals(x.nombre, x.alMes, kotlin.math.round(x.centimos / GASTOS_CADA.getValue(x.cada)).toLong())
        assertEquals(10, json.decodeFromString(GastosCategorias.serializer(), fixture("gastos/category.list")).todas.size)
        assertEquals(GastosMes(NOV), json.decodeFromString(GastosMes.serializer(), fixture("gastos/month.summary-vacio")))
    }

    @Test fun `sin red se ve y cuenta, aguanta cerrar la app y sale una vez`() = runBlocking {
        c.gasto("Pan", 200)
        val g = listo()
        m.sinRed = true
        assertNull(g.apunta(nuevo("Cine", 1000, categoria = OCIO)))
        g.apunta(nuevo("Algo", 500))
        assertEquals(listOf("Algo", "Cine", "Pan"), g.mes.movimientos.map { it.nombre })
        assertEquals(1700L, g.mes.gastado)
        assertEquals(1000L to 11000L, g.mes.delPresupuesto to g.mes.queda)
        assertTrue(g.uno("Algo").automatica) // cuenta en el mes, y en ninguna categoría
        assertEquals(1200L, g.mes.lineas.sumOf { it.gastado })
        val d = otra()
        assertEquals(g.mes, d.mes)
        assertEquals(2, d.porMandar.value.size)
        m.sinRed = false
        assertTrue(d.casa.vaciaCola())
        assertEquals(listOf("movement.create", "movement.create"), ops())
        assertEquals(c.mes(NOV), d.mes)
        assertEquals("Otros", d.uno("Algo").categoria)
        assertEquals(10000L, d.apunta(nuevo("Copas", 1000, categoria = OCIO))!!.queda)
        assertNull(d.apunta(nuevo("Pan", 100)))
    }

    @Test fun `con la respuesta perdida se apunta una vez, y lo de detras acaba en el`() = runBlocking {
        val g = listo()
        c.falla = { Contable.Falla.SE_PIERDE }
        g.apunta(nuevo("Cine", 1000))
        val d = otra()
        d.corrige(d.uno("Cine"), d.uno("Cine").copy(centimos = 1200))
        assertEquals(1200L, d.mes.gastado)
        c.falla = { null }
        assertTrue(d.meses[NOV].refresca())
        assertEquals(listOf("Cine" to 1200L), c.movimientos.map { it.nombre to it.centimos })
        assertEquals(c.mes(NOV), d.mes)
        assertEquals(0, c.choques)
        // Y borrarlo sin saber si llegó.
        c.falla = { Contable.Falla.SE_PIERDE }
        d.apunta(nuevo("Taxi", 900))
        d.borra(d.uno("Taxi"))
        c.falla = { null }
        assertTrue(d.casa.vaciaCola())
        assertEquals(listOf("Cine"), c.movimientos.map { it.nombre })
    }

    @Test fun `lo que no ha salido se cambia o se quita ahi mismo`() = runBlocking {
        val g = listo()
        m.sinRed = true
        g.apunta(nuevo("Cine", 1000).copy(nota = "con palomitas"))
        g.corrige(g.uno("Cine"), g.uno("Cine").copy(nombre = "Teatro", nota = null))
        g.apunta(nuevo("Taxi", 900))
        val taxi = g.uno("Taxi")
        g.borra(taxi)
        assertEquals(listOf("Teatro"), g.mes.movimientos.map { it.nombre })
        g.noBorres(taxi)
        assertEquals(1900L, g.mes.gastado)
        m.sinRed = false
        assertTrue(g.casa.vaciaCola())
        assertEquals(listOf("movement.create", "movement.create"), ops())
        assertEquals(listOf("Taxi" to null, "Teatro" to null), c.movimientos.map { it.nombre to it.nota })
    }

    @Test fun `borrar se puede deshacer un rato`() = runBlocking {
        c.gasto("Pan", 200)
        val g = listo(Duration.ofMinutes(1))
        val pan = g.uno("Pan")
        aMedias({ g.borra(pan) }, { g.mes.movimientos.isEmpty() }) {
            assertEquals(0L, g.mes.gastado)
            g.noBorres(pan)
        }
        assertEquals(c.mes(NOV), g.mes)
        assertTrue(ops().isEmpty())
        // Si ya había salido, vuelve como uno nuevo.
        val d = otra()
        d.borra(pan)
        assertTrue(c.movimientos.isEmpty())
        d.noBorres(pan)
        assertEquals(listOf("Pan"), c.movimientos.map { it.nombre })
        // Y borrar lo que ya no está no es un problema.
        assertTrue(d.meses[NOV].refresca())
        val otro = d.uno("Pan")
        c.movimientos.clear()
        d.borra(otro)
        assertTrue(d.rechazadas.value.isEmpty() && d.mes.movimientos.isEmpty())
    }

    @Test fun `al cambiar el dia pasa a su mes, y los dos cuadran`() = runBlocking {
        c.gasto("Pan", 200)
        c.gasto("Cine", 1000, "2026-10-20", OCIO)
        val g = listo()
        assertTrue(g.meses["2026-10"].refresca())
        m.sinRed = true
        g.corrige(g.uno("Pan"), g.uno("Pan").copy(dia = "2026-10-31"))
        assertEquals(0L, g.mes.gastado)
        assertEquals(listOf("Pan", "Cine"), g.meses["2026-10"].estado.value.valor!!.movimientos.map { it.nombre })
        m.sinRed = false
        assertTrue(g.casa.vaciaCola())
        assertEquals(c.mes("2026-10"), g.meses["2026-10"].estado.value.valor)
        assertTrue(g.meses[NOV].refresca())
        assertEquals(c.mes(NOV), g.mes)
    }

    @Test fun `con la categoria borrada, la elige el servidor`() = runBlocking {
        val g = listo()
        m.sinRed = true
        g.apunta(nuevo("Cine", 1000, categoria = OCIO))
        c.categorias -= OCIO
        m.sinRed = false
        assertTrue(g.casa.vaciaCola())
        assertEquals(listOf("Otros"), c.movimientos.map { it.categoria })
        assertTrue(g.rechazadas.value.isEmpty())
    }

    @Test fun `lo rechazado se queda, con lo escrito, y se corrige`() = runBlocking {
        val g = listo()
        g.apunta(nuevo("Cine", 0, categoria = OCIO))
        val d = otra()
        val r = d.rechazadas.value.single()
        assertEquals("amount_cents" to "Falta el importe.", r.campo to r.motivo)
        assertTrue(d.mes.movimientos.isEmpty())
        val mia = d.mira(r).mia as GastosMovimiento
        assertEquals(listOf("Cine", "Ocio", "2026-11-09"), listOf(mia.nombre, mia.categoria, mia.dia))
        assertFalse(d.mira(r).eligiendo || d.mira(r).soloDecirlo)
        assertTrue(d.corrige(r, mia.copy(centimos = 800)))
        assertEquals(listOf("Cine" to 800L), c.movimientos.map { it.nombre to it.centimos })
        // Un cambio, igual; y descartarlo deja lo que había.
        d.corrige(d.uno("Cine"), d.uno("Cine").copy(centimos = 0))
        assertEquals(800L, d.mes.gastado)
        val e = d.rechazadas.value.single()
        assertTrue(d.corrige(e, (d.mira(e).mia as GastosMovimiento).copy(centimos = 900)))
        assertEquals(900L, c.movimientos.single().centimos)
        assertEquals(c.mes(NOV), d.mes)
        d.corrige(d.uno("Cine"), d.uno("Cine").copy(centimos = 0))
        d.descarta(d.rechazadas.value.single().clave)
        assertEquals(c.mes(NOV), d.mes)
    }

    @Test fun `en un conflicto se elige, y lo mio es solo lo que he tocado`() = runBlocking {
        val x = c.gasto("Pan", 200)
        val g = listo()
        val visto = g.uno("Pan")
        c.tocaMovimiento(x.id) { it } // solo la revisión: se repite solo
        g.corrige(visto, visto.copy(centimos = 300))
        assertEquals(300L, c.movimientos.single().centimos)
        assertTrue(g.rechazadas.value.isEmpty())
        assertTrue(g.meses[NOV].refresca())

        val otro = g.uno("Pan")
        c.tocaMovimiento(x.id) { it.copy(nota = "de otro sitio", centimos = 350) }
        g.corrige(otro, otro.copy(nombre = "Pan de molde", centimos = 400))
        val d = otra()
        val r = d.mira(d.rechazadas.value.single())
        assertTrue(r.eligiendo)
        assertEquals(400L to 350L, r.mia!!.centimos to r.ahora!!.centimos)
        d.ponLoMio(r.r)
        val fin = c.movimientos.single()
        assertEquals(listOf("Pan de molde", 400L, "de otro sitio"), listOf(fin.nombre, fin.centimos, fin.nota))
        assertEquals(c.mes(NOV), d.mes)

        // Lo mismo en los dos sitios no es un conflicto.
        val igual = d.uno("Pan de molde")
        c.tocaMovimiento(x.id) { it.copy(centimos = 500, cuenta = "Tarjeta") }
        d.corrige(igual, igual.copy(centimos = 500))
        assertTrue(d.rechazadas.value.isEmpty())
        // Y si se ha borrado, se dice.
        c.movimientos.clear()
        d.corrige(igual, igual.copy(centimos = 1))
        assertTrue(d.mira(d.rechazadas.value.single()).soloDecirlo)
    }

    @Test fun `un cobro nunca se registra dos veces`() = runBlocking {
        val x = c.suscripcion("Gimnasio", 3500, "2026-11-05")
        val g = listo()
        m.sinRed = true
        g.cobra(g.subs.todas.single())
        g.cobra(g.subs.todas.single())
        assertTrue(g.subs.todas.single().cobrando)
        assertEquals("2026-11-05", g.subs.todas.single().proximo) // el siguiente lo dice el servidor
        // Editarla ahora devolvería la fecha a la del cobro que va a salir.
        assertFalse(g.corrige(g.subs.todas.single(), g.subs.todas.single().copy(centimos = 4000)))
        // El aviso del cobro cambia la revisión y nada más.
        c.toca(x.id)
        m.sinRed = false
        assertTrue(g.casa.vaciaCola())
        assertEquals("2026-12-05" to 1, c.suscripciones.single().proximo to c.movimientos.size)
        assertEquals("2026-12-05" to false, g.subs.todas.single().proximo to g.subs.todas.single().cobrando)
        assertEquals("subscription", g.uno("Gimnasio").origen)

        // Se registró en la web mientras aquí no había red: no se cobra otra vez.
        m.sinRed = true
        g.cobra(g.subs.todas.single())
        c.toca(x.id) { it.copy(proximo = "2027-01-05") }
        m.sinRed = false
        g.casa.vaciaCola()
        assertEquals(1, c.movimientos.size)
        val r = g.rechazadas.value.single()
        assertTrue(g.mira(r).soloDecirlo)
        g.descarta(r.clave)

        // Con la respuesta perdida, tampoco.
        assertTrue(g.suscripciones.refresca())
        c.falla = { Contable.Falla.SE_PIERDE }
        g.cobra(g.subs.todas.single())
        c.falla = { null }
        assertTrue(otra().casa.vaciaCola())
        assertEquals("2027-02-05" to 2, c.suscripciones.single().proximo to c.movimientos.size)
    }

    @Test fun `lo que se corrige de una suscripcion ya cobrada no le devuelve la fecha`() = runBlocking {
        val x = c.suscripcion("Gimnasio", 3500, "2026-11-05")
        val g = listo()
        // Un cambio rechazado, luego el cobro, y luego el cambio otra vez.
        g.corrige(g.subs.todas.single(), g.subs.todas.single().copy(centimos = 0))
        g.cobra(g.subs.todas.single())
        val r = g.rechazadas.value.single()
        assertEquals("subscription.update", r.op)
        assertTrue(g.corrige(r, (g.mira(r).mia as GastosSuscripcion).copy(centimos = 4000)))
        assertEquals("2026-12-05" to 4000L, c.suscripciones.single().let { it.proximo to it.centimos })
        // Y con el cobro hecho en otro sitio, al elegir lo mío.
        val visto = g.subs.todas.single()
        c.toca(x.id) { it.copy(proximo = "2027-01-05") }
        g.corrige(visto, visto.copy(centimos = 4500))
        g.ponLoMio(g.rechazadas.value.single())
        assertEquals("2027-01-05" to 4500L, c.suscripciones.single().let { it.proximo to it.centimos })
        assertEquals(c.suscripciones, g.subs.todas)
    }

    @Test fun `con un cambio por mandar tambien se cobra, y con el importe nuevo`() = runBlocking {
        c.suscripcion("Gimnasio", 3500, "2026-11-05")
        val g = listo()
        m.sinRed = true
        g.corrige(g.subs.todas.single(), g.subs.todas.single().copy(centimos = 4000))
        g.cobra(g.subs.todas.single())
        assertTrue(g.subs.todas.single().cobrando)
        m.sinRed = false
        assertTrue(g.casa.vaciaCola())
        assertEquals(listOf("subscription.update", "subscription.charge"), ops())
        assertEquals(listOf(4000L), c.movimientos.map { it.centimos })
        assertEquals("2026-12-05", c.suscripciones.single().proximo)
        assertEquals(c.suscripciones, g.subs.todas)
    }

    @Test fun `la hoja abierta vuelve como estaba, con su revision`() {
        val x = c.suscripcion("Gimnasio", 3500, "2026-11-05")
        val pan = c.gasto("Pan «de» molde", 200)
        assertEquals(listOf(x, pan), listOf(x, pan).map { fichaGastosDe(it.enTexto()) })
    }

    @Test fun `una suscripcion nueva se cobra al saber su id, y el cobro se deshace`() = runBlocking {
        val g = listo()
        m.sinRed = true
        g.anade(GastosSuscripcion("", "Periódico", 999, "monthly", "2026-11-09", 3))
        assertEquals(999L to 11988L, g.subs.alMes to g.subs.alAno)
        val alCrearla = g.subs.todas.single()
        g.cobra(alCrearla)
        m.sinRed = false
        assertTrue(g.casa.vaciaCola())
        g.cobra(alCrearla) // de una hoja abierta desde antes: ya está cobrada
        assertEquals(listOf("subscription.create", "subscription.charge"), ops())
        assertEquals("2026-12-09", c.suscripciones.single().proximo)
        assertEquals(c.suscripciones, g.subs.todas)

        val d = m.otraVez().suyos(Duration.ofMinutes(1))
        val x = d.suscripciones.loGuardado()!!.todas.single()
        aMedias({ d.cobra(x) }, { d.subs.todas.single().cobrando }) { assertTrue(d.noCobres(x)) }
        assertFalse(d.subs.todas.single().cobrando)
        assertEquals(1, c.movimientos.size)
        aMedias({ d.borra(x) }, { d.subs.todas.isEmpty() }) { d.noBorres(x) }
        assertEquals(c.suscripciones, d.subs.todas)
    }

    @Test fun `un mes que empieza sin red, a cero y con sus presupuestos`() = runBlocking {
        c.gasto("Pan", 200)
        c.gasto("Pan", 250)
        c.gasto("Cine", 1000, categoria = OCIO)
        val g = listo()
        m.sinRed = true
        val dic = g.meses["2026-12"]
        assertFalse(dic.refresca())
        assertNull(dic.estado.value.valor)
        g.apunta(nuevo("Teatro", 2000, "2026-12-01", OCIO))
        val v = dic.estado.value.valor!!.conPresupuestos(g.categorias.estado.value.valor!!.todas)
        assertNull(dic.estado.value.de)
        assertEquals(listOf(2000L, 12000L, 10000L), listOf(v.gastado, v.presupuesto, v.queda))
        assertEquals(1, v.lineas.size)
        val sugeridos = sugerenciasGastos(listOf(v, g.mes))
        assertEquals("Pan" to OTROS, sugeridos.first().let { it.nombre to it.categoriaId })
        assertEquals(3, sugeridos.size)
        // El que falta para las sugerencias se pide una vez.
        m.sinRed = false
        g.casa.vaciaCola()
        s.pedidos.clear()
        repeat(2) { g.trae("2026-10") }
        assertEquals(1, s.de("gastos/month.summary").count { it.texto("month") == "2026-10" })
    }

    @Test fun `una lista larga llega entera`() = runBlocking {
        val g = m.unido().suyos()
        s.responde["gastos/movement.list"] = { p -> if (p.texto("cursor") == null) bien(fixture("gastos/movement.list-sigue")) else bien(fixture("gastos/movement.list")) }
        assertTrue(g.meses[NOV].refresca())
        assertEquals(10 to false, g.mes.movimientos.size to g.mes.hayMas)
    }

    @Test fun `un servidor anterior espera, y al desvincular no queda nada`() = runBlocking {
        val g = listo()
        val sabe = HashMap(s.responde)
        sabe.keys.forEach { s.responde[it] = { mal(404, "not_found") } }
        assertFalse(g.meses["2026-09"].refresca())
        assertEquals(Fallo.ServidorAnterior, g.meses["2026-09"].estado.value.fallo)
        g.apunta(nuevo("Cine", 1000))
        assertTrue(g.rechazadas.value.isEmpty())
        s.responde.putAll(sabe)
        assertTrue(g.casa.vaciaCola())
        assertEquals(1, c.movimientos.size)
        m.sinRed = true
        g.apunta(nuevo("Taxi", 900))
        g.casa.desvincula()
        assertNull(g.meses[NOV].estado.value.valor)
        assertNull(g.suscripciones.estado.value.valor)
        assertTrue(m.almacen.ficheros.isEmpty())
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
        val m = Movil(s)
        val c = Contable(s)
        c.gasto("Pan", 200)
        c.suscripcion("Gimnasio", 3500, "2026-11-05")
        var g = m.unido().suyos()
        assertTrue(g.meses[NOV].refresca() && g.suscripciones.refresca())
        m.sinRed = true
        g.apunta(nuevo("Cine", 1000, categoria = OCIO))
        g.apunta(nuevo("Taxi", 900))
        g.cobra(g.subs.todas.single())
        g.corrige(g.uno("Pan"), g.uno("Pan").copy(centimos = 250))
        val vistas = HashSet<String>()
        c.falla = { p -> Contable.Falla.SE_PIERDE.takeIf { pierde && vistas.add(p.clave!!) } }
        m.sinRed = false
        m.almacen.leQuedan = cuando
        repeat(6) { g.casa.vaciaCola() }
        val murio = m.almacen.muerto
        m.almacen.leQuedan = null
        g = otra(m)
        val quiere = listOf("Cine" to 1000L, "Pan" to 250L, "Taxi" to 900L)
        fun sinCobro(l: List<GastosMovimiento>) = l.filter { it.nombre != "Gimnasio" }.map { it.nombre to it.centimos }.sortedBy { it.first }
        assertEquals("$cuando $pierde", quiere, sinCobro(g.mes.movimientos))
        assertEquals("$cuando $pierde", g.mes.movimientos.sumOf { it.centimos }, g.mes.gastado)
        repeat(6) { g.casa.vaciaCola() }
        assertTrue(g.meses[NOV].refresca() && g.suscripciones.refresca())
        assertEquals("$cuando $pierde", quiere, sinCobro(c.movimientos))
        assertEquals("$cuando $pierde", 4 to "2026-12-05", c.movimientos.size to c.suscripciones.single().proximo)
        assertEquals(c.mes(NOV), g.mes)
        assertNotNull(g.subs.todas.single())
        assertEquals(0, c.choques)
        murio
    }
}
