package io.github.odps.homeserver.nucleo

import java.time.Instant
import java.util.concurrent.CountDownLatch
import kotlin.random.Random
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.cancelAndJoin
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.launch
import kotlinx.coroutines.runBlocking
import kotlinx.coroutines.withContext
import kotlinx.coroutines.withTimeout
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class CompraTest {
    private val s = Servidor()
    private val m = Movil(s)

    @After fun cierra() = s.close()

    private val Compra.ve get() = estado.value.valor!!
    private val Lista.cosas get() = secciones.flatMap { it.cosas }
    private val Lista.nombres get() = cosas.map { it.nombre }
    private fun Compra.cosa(nombre: String) = ve.cosas.single { it.nombre == nombre }
    private fun Compra.mia(texto: String) = ve.porMandar.single { it.texto == texto }
    private fun Pedido.ids() = cuerpo["ids"].toString()
    private fun compras() = s.pedidos.filter { it.op.startsWith("compra/") && it.op != "compra/list.get" }

    /** Unido, con la lista ya bajada. */
    private suspend fun conLista(vararg cosas: String): Pair<Homeserver, Super> {
        val h = m.unido()
        val super_ = Super(s)
        cosas.forEach { super_.pon(it) }
        assertTrue(h.compra.refresca())
        s.pedidos.clear()
        return h to super_
    }

    /** Lo que se hace mientras el servidor aún no ha contestado a [op]. */
    private suspend fun mientras(op: String, sale: suspend () -> Unit, hace: suspend (alaVez: CoroutineScope) -> Unit) = withContext(Dispatchers.IO) {
        val pedido = CountDownLatch(1)
        val sigue = CountDownLatch(1)
        val antes = s.responde.getValue(op)
        s.responde[op] = { p ->
            antes(p).also {
                pedido.countDown()
                sigue.await()
            }
        }
        val j = launch { sale() }
        pedido.await()
        val otras = CoroutineScope(coroutineContext + Job())
        try {
            hace(otras)
        } finally {
            s.responde[op] = antes
            sigue.countDown()
        }
        j.join()
        otras.coroutineContext[Job]!!.let { it.children.forEach { hijo -> hijo.join() }; it.cancel() }
    }

    @Test fun `los ejemplos del servidor se entienden`() = runBlocking {
        val h = m.unido()
        assertTrue(h.compra.refresca())
        val l = h.compra.ve
        assertEquals(listOf("Fruta y verdura", "Panadería", "Lácteos y huevos"), l.secciones.take(3).map { it.nombre })
        assertEquals(15, l.secciones.size)
        assertEquals(listOf("Leche", "huevos", "yogures"), l.secciones[2].cosas.map { it.nombre })
        assertEquals("x4" to "Talia", h.compra.cosa("yogures").run { cantidad to de })
        assertEquals("De papel, de las blancas", h.compra.cosa("Servilletas").nota)
        assertEquals(8 to 2, l.faltan to l.enElCarro)
        assertTrue(l.seAcaba.isNotEmpty() && l.deSiempre.isNotEmpty())
        assertTrue(l.seAcaba[0].run { cada > 0 && hace > 0 } && l.deSiempre[0].veces > 0)

        s.responde[Op.ANADE] = { bien(fixture("compra/item.add-junta")) }
        s.responde["compra/list.get"] = { bien(fixture("compra/list.get-vacia")) }
        h.compra.anade("patatas, leche, tomates")
        assertEquals(l.nombres, h.compra.ve.nombres)
        h.compra.marca(h.compra.cosa("pan").id, true)
        val p = h.compra.cosa("pan")
        h.compra.cambia(p.id, "Pan", null, " ", "otros")
        h.compra.quita(h.compra.cosa("lejía").id)
        assertEquals(3, h.compra.termina())
        assertEquals(0, h.pendientes.value)
        assertFalse(p.nombre in h.compra.ve.nombres)
        assertTrue(h.compra.refresca())
        assertEquals(0 to 15, h.compra.ve.run { cosas.size to secciones.size })
        s.responde[Op.ANADE] = { mal(400, "invalid_input", "No he entendido nada que añadir.") }
        h.compra.anade("...")
        assertEquals("No he entendido nada que añadir.", h.compra.mia("...").motivo)
    }

    @Test fun `todo sin red se ve, aguanta cerrar la app y sale en orden`() = runBlocking {
        val (h, super_) = conLista("arroz", "pan", "sal")
        m.sinRed = true
        h.compra.anade(" leche, huevos ")
        assertEquals(listOf(PorMandar(h.compra.mia("leche, huevos").id, "leche, huevos")), h.compra.ve.porMandar)
        h.compra.marca(h.compra.cosa("pan").id, true)
        h.compra.cambia(h.compra.cosa("arroz").id, "Arroz integral", "2 kg", null, "fruta")
        h.compra.quita(h.compra.cosa("sal").id)
        h.compra.anadeNombre("Café")
        assertTrue(h.compra.ve.deSiempre.isEmpty())

        val otra = m.otraVez()
        assertEquals(h.compra.ve, otra.compra.loGuardado())
        assertFalse(otra.compra.refresca())
        val l = otra.compra.ve
        assertEquals(h.compra.ve, l)
        assertEquals(Fallo.SinRed, otra.compra.estado.value.fallo)
        assertEquals(listOf("Arroz integral"), l.secciones[0].cosas.map { it.nombre })
        assertEquals("2 kg", l.secciones[0].cosas[0].cantidad)
        assertTrue(otra.compra.cosa("pan").hecha)
        assertEquals(listOf("leche, huevos", "Café"), l.porMandar.map { it.texto })
        assertEquals(3 to 1, l.faltan to l.enElCarro)
        assertTrue(compras().isEmpty())

        m.sinRed = false
        assertTrue(otra.vaciaCola())
        assertEquals(listOf(Op.TACHA, Op.CAMBIA, Op.QUITA, Op.ANADE, Op.ANADE), compras().map { it.op }) // lo de la lista, delante
        assertEquals("Café", compras().last().texto("name"))
        assertEquals(listOf("Arroz integral", "pan", "leche", "huevos", "Café"), super_.nombres())
        assertTrue(otra.compra.ve.porMandar.isEmpty())
        val sinPedir = otra.compra.ve.cosas.map { it.nombre to it.hecha }.toSet()
        otra.compra.refresca()
        assertEquals(sinPedir, otra.compra.ve.cosas.map { it.nombre to it.hecha }.toSet())
    }

    @Test fun `lo que no ha salido se tacha, se corrige y se quita en su sitio`() = runBlocking {
        val (h, super_) = conLista()
        m.sinRed = true
        h.compra.anade("leche")
        h.compra.anade("pan")
        h.compra.anade("sal")
        val leche = h.compra.mia("leche").id
        h.compra.marca(leche, true)
        h.compra.corrige(leche, "leche, huevos")
        assertEquals(PorMandar(leche, "leche, huevos", hecha = true), h.compra.ve.porMandar[0])
        h.compra.quita(h.compra.mia("pan").id)
        h.compra.marca(h.compra.mia("sal").id, true)
        h.compra.marca(h.compra.mia("sal").id, false)
        assertEquals(2, h.pendientes.value)
        m.sinRed = false
        assertTrue(h.vaciaCola())
        assertEquals(listOf("leche, huevos" to "true", "sal" to "false"), compras().map { it.texto("text") to it.texto("done") })
        assertEquals(listOf(true, true, false), super_.cosas.map { it.hecha })
    }

    @Test fun `terminar con algo que aun no ha salido`() = runBlocking {
        val (h, super_) = conLista("pan", "sal")
        m.sinRed = true
        m.reloj.ahora = Instant.parse("2026-11-09T23:30:00Z") // en Madrid ya es mañana
        h.compra.marca(h.compra.cosa("pan").id, true)
        h.compra.anade("leche, huevos")
        h.compra.marca(h.compra.mia("leche, huevos").id, true)
        h.compra.anade("agua")
        assertEquals(2, h.compra.termina())
        assertEquals(listOf("sal"), h.compra.ve.nombres)
        assertEquals(listOf("agua"), h.compra.ve.porMandar.map { it.texto })
        assertEquals(0, h.compra.termina())
        h.compra.marca(h.compra.cosa("sal").id, true)
        m.sinRed = false
        assertTrue(m.otraVez().vaciaCola())
        assertEquals(listOf("pan", "leche", "huevos"), super_.historial)
        assertEquals(listOf("sal" to true, "agua" to false), super_.cosas.map { it.nombre to it.hecha })
        assertEquals(listOf("2026-11-10", "2026-11-10"), s.de(Op.TERMINA).map { it.texto("day") })
        assertEquals(1, s.de(Op.TACHA).count { it.ids().contains(super_.cosas[0].id) })
    }

    @Test fun `lo que se hace con un alta que esta volando va detras`() = runBlocking {
        val (h, super_) = conLista("pan")
        mientras(Op.ANADE, { h.compra.anade("leche, huevos") }) { aLaVez ->
            val id = h.compra.mia("leche, huevos").id
            aLaVez.launch { h.compra.marca(id, true) }
            h.compra.estado.espera { it.porMandar.single().hecha }
            aLaVez.launch { h.compra.termina() }
            h.compra.estado.espera { it.porMandar.isEmpty() }
        }
        assertTrue(h.vaciaCola())
        assertEquals(listOf(Op.ANADE, Op.TACHA, Op.TERMINA), compras().map { it.op })
        assertEquals(null, compras()[0].texto("done"))
        assertEquals(listOf("leche", "huevos"), super_.historial)
        assertEquals(listOf("pan"), h.compra.ve.nombres)
        assertEquals(0, super_.choques)
    }

    @Test fun `corregir y quitar lo que esta volando`() = runBlocking {
        val (h, super_) = conLista("sal")
        mientras(Op.ANADE, { h.compra.anade("leche, sal") }) { aLaVez ->
            val id = h.compra.mia("leche, sal").id
            aLaVez.launch { h.compra.marca(id, true) }
            h.compra.estado.espera { it.porMandar.single().hecha }
            aLaVez.launch { h.compra.corrige(id, "leche fresca") }
            h.compra.estado.espera { it.porMandar.single().texto == "leche fresca" }
        }
        assertTrue(h.vaciaCola())
        // La sal ya estaba: no la puso esto.
        assertEquals(listOf("sal" to true, "leche fresca" to true), super_.cosas.map { it.nombre to it.hecha })
        assertEquals(super_.nombres(), h.compra.ve.nombres)
        mientras(Op.ANADE, { h.compra.anade("agua") }) { aLaVez ->
            aLaVez.launch { h.compra.quita(h.compra.mia("agua").id) }
            h.compra.estado.espera { it.porMandar.isEmpty() }
        }
        assertTrue(h.vaciaCola())
        assertEquals(super_.nombres(), h.compra.ve.nombres)
        assertFalse("agua" in super_.nombres())
        assertEquals(0, super_.choques)
    }

    @Test fun `tocar algo que se acaba de contestar vale igual`() = runBlocking {
        val (h, super_) = conLista()
        m.sinRed = true
        h.compra.anade("leche, huevos")
        h.compra.anade("pan")
        h.compra.anade("sal")
        val (leche, pan, sal) = h.compra.ve.porMandar.map { it.id }
        m.sinRed = false
        assertTrue(h.vaciaCola())
        // El widget aún enseña lo de antes, y la app ha muerto entre medias.
        val otra = m.otraVez()
        otra.compra.refresca()
        otra.compra.marca(leche, true)
        otra.compra.quita(pan)
        otra.compra.corrige(sal, "sal gorda")
        assertEquals(listOf("leche" to true, "huevos" to true, "sal gorda" to false), super_.cosas.map { it.nombre to it.hecha })
        assertEquals(super_.nombres(), otra.compra.ve.nombres)
    }

    @Test fun `si se pierde la respuesta de un alta no se repite`() = runBlocking {
        val (h, super_) = conLista("pan")
        super_.estropea = { Super.Estropicio.SE_PIERDE }
        h.compra.anade("leche, huevos")
        assertEquals(1, h.pendientes.value)
        // Puede haber llegado: lo de ahora va detrás, también tras cerrar la app.
        val otra = m.otraVez()
        otra.compra.refresca()
        otra.compra.marca(otra.compra.mia("leche, huevos").id, true)
        super_.estropea = { null }
        super_.cosas.removeAll { it.nombre == "huevos" } // y otro ha quitado uno
        assertTrue(otra.vaciaCola())
        val altas = s.de(Op.ANADE)
        assertEquals(1, altas.distinctBy { it.clave to it.cuerpo }.size)
        assertEquals(listOf("pan" to false, "leche" to true), super_.cosas.map { it.nombre to it.hecha })
        assertEquals(listOf("pan", "leche"), otra.compra.ve.nombres)
        assertEquals(0, super_.choques)
    }

    @Test fun `una lista vieja que llega tarde no deshace nada`() = runBlocking {
        val (h, super_) = conLista("pan", "sal", "agua")
        val (pan, sal, agua) = h.compra.ve.cosas.map { it.id }
        mientras("compra/list.get", { assertTrue(h.compra.refresca()) }) {
            h.compra.marca(pan, true)
            h.compra.termina()
            h.compra.quita(sal)
            h.compra.anade("leche")
            h.compra.marca(h.compra.cosa("leche").id, true)
            h.compra.cambia(agua, "agua con gas", null, null, "otros")
            assertEquals(0, h.pendientes.value) // y ya ha salido
        }
        assertEquals(listOf("agua con gas" to false, "leche" to true), h.compra.ve.cosas.map { it.nombre to it.hecha })
        assertEquals(super_.nombres(), h.compra.ve.nombres)
    }

    @Test fun `un alta rechazada se queda con su motivo y no para lo de detras`() = runBlocking {
        val (h, super_) = conLista("pan")
        m.sinRed = true
        h.compra.anade("mala")
        h.compra.marca(h.compra.mia("mala").id, true)
        h.compra.marca(h.compra.cosa("pan").id, true)
        assertEquals(2, h.compra.termina())
        h.compra.anade("leche")
        m.sinRed = false
        assertTrue(h.vaciaCola())
        assertEquals(0, h.pendientes.value)
        assertEquals(listOf("pan"), super_.historial)
        assertEquals(listOf("leche"), super_.nombres())
        val otra = m.otraVez()
        otra.compra.refresca()
        val mala = otra.compra.ve.porMandar.single()
        assertEquals("mala" to true, mala.texto to mala.hecha)
        assertEquals("No he entendido nada que añadir.", mala.motivo)
        assertEquals(1 to 0, otra.compra.ve.run { faltan to enElCarro })
        assertEquals(1, s.de(Op.ANADE).count { it.texto("text") == "mala" }) // no insiste sola
        assertEquals(0, otra.compra.termina())

        otra.compra.reintenta(mala.id)
        assertEquals(2, s.de(Op.ANADE).count { it.texto("text") == "mala" })
        assertNotNull(otra.compra.mia("mala").motivo)
        otra.compra.marca(mala.id, false)
        otra.compra.corrige(mala.id, "buena")
        assertEquals(listOf("leche", "buena"), otra.compra.ve.nombres)
        otra.compra.anade("mala")
        otra.compra.quita(otra.compra.mia("mala").id)
        assertTrue(otra.compra.ve.porMandar.isEmpty())
        assertEquals(listOf("leche" to false, "buena" to false), super_.cosas.map { it.nombre to it.hecha })
        assertEquals(0, super_.choques)
    }

    @Test fun `lo que se hizo con un alta mientras volaba no se pierde si se rechaza`() = runBlocking {
        val (h, _) = conLista()
        mientras(Op.ANADE, { h.compra.anade("mala") }) { aLaVez ->
            aLaVez.launch { h.compra.marca(h.compra.mia("mala").id, true) }
            h.compra.estado.espera { it.porMandar.single().hecha }
        }
        assertTrue(h.vaciaCola())
        assertTrue(h.compra.mia("mala").run { hecha && motivo != null })
        assertEquals(0, s.de(Op.TACHA).size)
        mientras(Op.ANADE, { h.compra.anade("mala2") }) { aLaVez ->
            aLaVez.launch { h.compra.quita(h.compra.mia("mala2").id) }
            h.compra.estado.espera { it.porMandar.size == 1 }
        }
        assertTrue(h.vaciaCola())
        assertEquals(listOf("mala"), h.compra.ve.porMandar.map { it.texto })
    }

    @Test fun `cinco quinientos seguidos dejan el alta a la vista`() = runBlocking {
        val (h, super_) = conLista("pan")
        val bien = s.responde.getValue(Op.ANADE)
        for (r in listOf(mal(500, "internal"), bien("""{"added":3}"""))) {
            s.responde[Op.ANADE] = { r }
            h.compra.anade("leche")
            h.compra.marca(h.compra.cosa("pan").id, true)
            assertEquals(Guardado.GUARDADO, h.guarda("https://prueba.example/a", "A").getOrThrow()) // las demás apps salen
            repeat(5) { h.vaciaCola() }
            assertEquals(0, h.pendientes.value)
            assertEquals(Fallo.ServidorCaido.texto, h.compra.mia("leche").motivo)
            assertTrue(super_.cosas.single().hecha)
            s.pedidos.clear()
            assertTrue(h.vaciaCola())
            assertTrue(compras().isEmpty())
            h.compra.quita(h.compra.mia("leche").id)
        }
        s.responde[Op.ANADE] = { mal(500, "internal") }
        h.compra.anade("leche")
        repeat(5) { h.vaciaCola() }
        s.responde[Op.ANADE] = bien
        h.compra.reintenta(h.compra.mia("leche").id)
        assertEquals(1, s.de(Op.ANADE).distinctBy { it.clave }.size)
        assertEquals(listOf("pan", "leche"), h.compra.ve.nombres)
    }

    @Test fun `lo recien apuntado no se va con lo que ya habia del mismo nombre`() = runBlocking {
        val (h, super_) = conLista("patatas", "leche", "pan")
        val (patatas, leche, pan) = h.compra.ve.cosas.map { it.id }
        m.sinRed = true
        h.compra.anade("patatas")
        h.compra.quita(patatas)
        h.compra.anade("leche")
        h.compra.marca(leche, true)
        assertEquals(1, h.compra.termina())
        h.compra.anade("pan")
        h.compra.cambia(pan, "pan", null, "de pueblo", "otros")
        m.sinRed = false
        assertTrue(m.otraVez().vaciaCola())
        assertEquals(listOf("leche"), super_.historial)
        assertEquals(listOf("pan", "patatas", "leche"), super_.nombres())
        assertEquals(Op.CAMBIA, compras().filter { it.op != Op.TERMINA && it.op != Op.TACHA && it.op != Op.QUITA }.first().op)
    }

    @Test fun `apuntar dos veces lo mismo y quitar una deja la otra`() = runBlocking {
        val (h, super_) = conLista()
        super_.estropea = { Super.Estropicio.SE_PIERDE }
        h.compra.anade("leche")
        h.compra.anade("leche")
        h.compra.quita(h.compra.ve.porMandar.first().id)
        super_.estropea = { null }
        assertTrue(h.vaciaCola())
        assertEquals(listOf("leche"), super_.nombres())
        assertEquals(listOf("leche"), h.compra.ve.nombres)
    }

    @Test fun `lo recien apuntado no se pierde con lo antiguo aunque ya se hubieran juntado`() = runBlocking {
        val (h, super_) = conLista("patatas", "leche", "pan", "sal")
        val (patatas, leche, pan, sal) = h.compra.ve.cosas.map { it.id }
        super_.estropea = { Super.Estropicio.SE_PIERDE.takeIf { _ -> it.op == Op.ANADE } }
        h.compra.anade("patatas") // ha llegado, junto con las de antes, y no se sabe
        h.compra.quita(patatas)
        super_.estropea = { null }
        val otra = m.otraVez()
        assertTrue(otra.vaciaCola())
        assertEquals(listOf("leche", "pan", "sal", "patatas"), super_.nombres())
        assertEquals(super_.nombres(), otra.compra.ve.nombres)

        // Varias de una vez: solo la que se fue. Lo comprado y lo que pasa a ser otra cosa también se la llevan.
        super_.estropea = { Super.Estropicio.SE_PIERDE.takeIf { _ -> it.op == Op.ANADE } }
        otra.compra.anade("leche, huevos")
        otra.compra.anade("pan")
        otra.compra.anade("sal")
        val suya = otra.compra.mia("leche, huevos").id
        otra.compra.marca(leche, true)
        assertEquals(1, otra.compra.termina())
        otra.compra.cambia(pan, "pan de molde", null, null, "otros")
        otra.compra.cambia(sal, "sal", null, "gorda", "otros") // sigue siendo sal: ya está
        otra.compra.marca(suya, true) // vale para las dos
        super_.estropea = { null }
        assertTrue(otra.vaciaCola())
        assertEquals(listOf("leche"), super_.historial)
        assertEquals(
            mapOf("pan de molde" to false, "sal" to false, "patatas" to false, "huevos" to true, "leche" to true, "pan" to false),
            super_.cosas.associate { it.nombre to it.hecha },
        )
        assertTrue(otra.compra.refresca())
        assertEquals(super_.cosas.map { it.id to it.hecha }, otra.compra.ve.cosas.map { it.id to it.hecha })
        otra.compra.quita(suya) // quien aún la vea por mandar
        assertEquals(setOf("pan de molde", "sal", "patatas", "pan"), super_.nombres().toSet())
        assertEquals(0, super_.choques)
    }

    @Test fun `quitar lo antiguo y tambien lo que esta en duda no deja nada`() = runBlocking {
        val (h, super_) = conLista("patatas")
        super_.estropea = { Super.Estropicio.SE_PIERDE.takeIf { _ -> it.op == Op.ANADE } }
        h.compra.anade("patatas")
        h.compra.quita(h.compra.ve.cosas.single().id)
        h.compra.quita(h.compra.mia("patatas").id)
        super_.estropea = { null }
        assertTrue(h.vaciaCola())
        assertTrue(super_.nombres().isEmpty() && h.compra.ve.cosas.isEmpty() && h.compra.ve.porMandar.isEmpty())
    }

    /** Mientras se intenta conectar, y al final no sale ni una letra. */
    private suspend fun sinLlegarASalir(sale: suspend () -> Unit, hace: suspend (alaVez: CoroutineScope) -> Unit) = withContext(Dispatchers.IO) {
        val pedido = CountDownLatch(1)
        val sigue = CountDownLatch(1)
        m.alPedir = {
            pedido.countDown()
            sigue.await()
            throw java.net.UnknownHostException("prueba.example")
        }
        val j = launch { sale() }
        pedido.await()
        val otras = CoroutineScope(coroutineContext + Job())
        try {
            hace(otras)
        } finally {
            m.sinRed = true
            m.alPedir = {}
            sigue.countDown()
        }
        j.join()
        otras.coroutineContext[Job]!!.let { it.children.forEach { hijo -> hijo.join() }; it.cancel() }
        m.sinRed = false
    }

    @Test fun `lo que se hace con un alta que no llega a salir va dentro de ella`() = runBlocking {
        val (h, super_) = conLista()
        sinLlegarASalir({ h.compra.anade("patatas") }) { aLaVez ->
            aLaVez.launch { h.compra.quita(h.compra.mia("patatas").id) }
            h.compra.estado.espera { it.porMandar.isEmpty() }
        }
        assertTrue(h.vaciaCola())
        assertTrue(compras().isEmpty())
        sinLlegarASalir({ h.compra.anade("leche") }) { aLaVez ->
            aLaVez.launch { h.compra.marca(h.compra.mia("leche").id, true) }
            h.compra.estado.espera { it.porMandar.single().hecha }
        }
        m.sinRed = true
        h.compra.corrige(h.compra.mia("leche").id, "leche entera")
        assertTrue(h.compra.mia("leche entera").hecha)
        m.sinRed = false
        assertTrue(h.vaciaCola())
        assertEquals(listOf(Op.ANADE), compras().map { it.op })
        assertEquals(listOf("leche entera" to true), super_.cosas.map { it.nombre to it.hecha })
    }

    @Test fun `corregir algo tachado que acaba de llegar lo deja tachado`() = runBlocking {
        val (h, super_) = conLista()
        m.sinRed = true
        h.compra.anade("leche")
        val id = h.compra.mia("leche").id
        h.compra.marca(id, true)
        m.sinRed = false
        assertTrue(h.vaciaCola())
        h.compra.corrige(id, "leche entera")
        assertEquals(listOf("leche entera" to true), super_.cosas.map { it.nombre to it.hecha })
    }

    @Test fun `con un alta en duda no se ve la misma cosa dos veces`() = runBlocking {
        val (h, super_) = conLista("pan")
        super_.estropea = { Super.Estropicio.SE_PIERDE }
        h.compra.anade("leche")
        assertFalse(h.compra.refresca())
        assertEquals(listOf("pan"), h.compra.ve.nombres)
        assertEquals(listOf("leche"), h.compra.ve.porMandar.map { it.texto })
        super_.estropea = { null }
        assertTrue(h.compra.refresca())
        assertEquals(listOf("pan", "leche"), h.compra.ve.nombres)
        assertTrue(h.compra.ve.porMandar.isEmpty())
        // Y lo que ha quitado otro, con un alta en duda, no la deja sin salir.
        super_.estropea = { Super.Estropicio.SE_PIERDE.takeIf { _ -> it.op == Op.ANADE } }
        h.compra.anade("sal")
        val pan = super_.cosas.removeAt(0).id
        h.compra.cambia(pan, "pan de molde", null, null, "otros")
        super_.estropea = { null }
        assertTrue(h.vaciaCola())
        assertEquals(listOf("leche", "sal"), h.compra.ve.nombres)
    }

    @Test fun `un alta que llego y luego falla cinco veces conserva su clave aunque se tache`() = runBlocking {
        val (h, super_) = conLista()
        super_.estropea = { Super.Estropicio.SE_PIERDE }
        h.compra.anade("patatas")
        val bien = s.responde.getValue(Op.ANADE)
        s.responde[Op.ANADE] = { mal(500, "internal") }
        h.compra.marca(h.compra.mia("patatas").id, true)
        repeat(5) { h.vaciaCola() }
        assertEquals(0, h.pendientes.value)
        assertTrue(h.compra.mia("patatas").run { hecha && motivo != null })
        assertTrue(h.vaciaCola())
        assertTrue(s.de(Op.TACHA).isEmpty()) // espera con ella
        s.responde[Op.ANADE] = bien
        super_.estropea = { null }
        super_.cosas.clear() // y ya se ha comprado
        val otra = m.otraVez()
        otra.compra.loGuardado()
        otra.compra.reintenta(otra.compra.mia("patatas").id)
        assertEquals(1, s.de(Op.ANADE).distinctBy { it.clave to it.cuerpo }.size)
        assertTrue(super_.nombres().isEmpty())
        assertTrue(otra.compra.ve.run { cosas.isEmpty() && porMandar.isEmpty() })
    }

    @Test fun `un alta en duda de hace un mes no se repite sola`() = runBlocking {
        val (h, super_) = conLista()
        super_.estropea = { Super.Estropicio.SE_PIERDE }
        h.compra.anade("leche")
        super_.estropea = { null }
        val antes = s.de(Op.ANADE).size
        m.reloj.ahora = m.reloj.ahora.plusSeconds(26 * 24 * 3600)
        val otra = m.otraVez()
        assertTrue(otra.compra.refresca())
        assertEquals(antes, s.de(Op.ANADE).size)
        assertEquals(listOf("leche"), otra.compra.ve.nombres)
        assertNotNull(otra.compra.mia("leche").motivo)
        otra.compra.quita(otra.compra.mia("leche").id)
        assertEquals(listOf("leche"), super_.nombres())
        assertTrue(otra.compra.ve.porMandar.isEmpty())
    }

    @Test fun `lo que se quito y manda la tarea de fondo tampoco vuelve`() = runBlocking {
        val (h, _) = conLista("pan", "sal")
        m.sinRed = true
        m.almacen.lleno = "compra" // muere entre escribir la cola y la lista
        h.compra.quita(h.compra.cosa("pan").id)
        m.almacen.lleno = null
        m.sinRed = false
        assertTrue(m.otraVez().vaciaCola()) // sin haber mirado la lista
        m.sinRed = true
        assertEquals(listOf("sal"), m.otraVez().compra.loGuardado()!!.nombres)
    }

    @Test fun `lo que no se ha podido juntar se dice hasta que se entera`() = runBlocking {
        val h = m.unido()
        assertTrue(h.compra.refresca())
        s.responde[Op.ANADE] = { bien(fixture("compra/item.add-ya-estaba")) }
        h.compra.anade("3 bolsas de patatas, pan (integral)")
        assertTrue(h.compra.refresca())
        val otra = m.otraVez()
        val v = otra.compra.loGuardado()!!
        assertEquals(listOf("3 bolsas" to null, null to "integral"), v.sinJuntar.map { it.cantidad to it.nota })
        assertEquals(listOf("patatas", "pan"), v.sinJuntar.map { x -> v.cosas.single { it.id == x.cosa }.nombre })
        otra.compra.entendido(v.sinJuntar[0].cosa)
        assertEquals(listOf("integral"), otra.compra.ve.sinJuntar.map { it.nota })
        val pan = otra.compra.cosa("pan")
        otra.compra.cambia(pan.id, "pan", null, "integral", pan.seccion)
        assertTrue(m.otraVez().compra.loGuardado()!!.sinJuntar.isEmpty())
    }

    @Test fun `al azar, con nombres repetidos, lo que se ve es lo que queda`() = runBlocking {
        for (semilla in 1..40) Servidor().use { s ->
            val r = Random(semilla)
            val m = Movil(s)
            val h = m.unido()
            val super_ = Super(s)
            val nombres = listOf("leche", "pan", "sal", "patatas")
            nombres.take(3).forEach { super_.pon(it) }
            assertTrue(h.compra.refresca())
            repeat(4) { vuelta ->
                m.sinRed = true
                repeat(12) {
                    val c = h.compra
                    val cosa = c.ve.cosas.randomOrNull(r)
                    val mia = c.ve.porMandar.randomOrNull(r)
                    when (r.nextInt(8)) {
                        0, 1, 2 -> c.anade(nombres.random(r))
                        3 -> cosa?.let { c.marca(it.id, !it.hecha) }
                        4 -> cosa?.let { c.quita(it.id) }
                        5 -> mia?.let { c.quita(it.id) }
                        6 -> mia?.let { c.corrige(it.id, nombres.random(r)) }
                        7 -> c.termina()
                    }
                }
                val seVe = h.compra.ve.run { this.nombres + porMandar.map { it.texto } }.toSet()
                m.sinRed = false
                assertTrue(h.vaciaCola())
                assertEquals("semilla $semilla, vuelta $vuelta", seVe, super_.nombres().toSet())
                assertEquals("semilla $semilla, vuelta $vuelta", super_.nombres(), h.compra.ve.nombres)
            }
        }
    }

    @Test fun `lo demas que se rechaza se tira y se ve lo que hay`() = runBlocking {
        val (h, super_) = conLista("pan", "sal")
        val (pan, sal) = h.compra.ve.cosas.map { it.id }
        super_.cosas.removeAll { it.nombre == "sal" } // lo ha quitado otro
        h.compra.cambia(sal, "sal gorda", null, null, "otros")
        h.compra.quita(sal)
        assertEquals(listOf("pan"), h.compra.ve.nombres)
        s.responde[Op.TACHA] = { mal(400, "invalid_input") }
        h.compra.marca(pan, true)
        assertFalse(h.compra.cosa("pan").hecha)
        assertEquals(0, h.pendientes.value)
    }

    @Test fun `el mismo tema no cambia el resultado`() = runBlocking {
        val (h, super_) = conLista("leche", "pan", "sal")
        val (leche, pan, sal) = h.compra.ve.cosas.map { it.id }
        m.sinRed = true
        // Tachar, terminar y destachar desde algo que aún la enseña: se compró.
        h.compra.marca(pan, true)
        h.compra.termina()
        h.compra.marca(pan, false)
        // Editar y quitar.
        h.compra.cambia(sal, "sal gorda", null, null, "otros")
        h.compra.quita(sal)
        // Tachar, apuntar otra igual, y dudar: siguen siendo dos.
        h.compra.marca(leche, true)
        h.compra.anade("leche")
        h.compra.marca(leche, false)
        h.compra.marca(leche, true)
        m.sinRed = false
        assertTrue(h.vaciaCola())
        assertEquals(listOf("pan"), super_.historial)
        assertEquals(listOf("leche" to true, "leche" to false), super_.cosas.map { it.nombre to it.hecha })
        assertEquals(super_.cosas.map { it.id to it.hecha }, h.compra.ve.cosas.map { it.id to it.hecha })
    }

    @Test fun `la cola que dejo la version anterior se lee`() = runBlocking {
        val (h, super_) = conLista("pan")
        m.almacen.guarda("cola", """[
            {"op":"noticias/item.mark","cuerpo":{"day":"2026-11-09","link":"https://medio-b.example/lluvias","read":true},"tema":"marca 2026-11-09 https://medio-b.example/lluvias","id":"5f0c4d8e-0000-4000-8000-000000000001","fallos":2},
            {"op":"hub/notice.done","cuerpo":{"id":"aviso-2"},"tema":"hecho aviso-2","id":"5f0c4d8e-0000-4000-8000-000000000002","app":"habitos"},
            {"op":"leer/item.save","cuerpo":{"url":"https://prueba.example/a"},"tema":"guarda https://prueba.example/a","id":"5f0c4d8e-0000-4000-8000-000000000003"}]""".toByteArray())
        m.sinRed = true
        val otra = m.otraVez()
        otra.compra.marca(h.compra.cosa("pan").id, true)
        assertEquals(4, otra.pendientes.value)
        m.sinRed = false
        assertTrue(otra.vaciaCola())
        assertEquals(listOf("noticias/item.mark", "hub/notice.done", "leer/item.save", Op.TACHA), s.pedidos.map { it.op }.filter { "device" !in it })
        assertEquals("5f0c4d8e-0000-4000-8000-000000000001", s.de("noticias/item.mark").single().clave)
        assertTrue(super_.cosas.single().hecha)
    }

    @Test fun `un servidor que no la conoce`() = runBlocking {
        val (h, super_) = conLista("pan", "sal")
        val sabe = HashMap(s.responde)
        sabe.keys.forEach { s.responde[it] = { mal(404, "not_found", "Eso no existe.") } }
        assertFalse(h.compra.refresca())
        assertEquals(Fallo.ServidorAnterior, h.compra.estado.value.fallo)
        // Ha vuelto a una versión de antes: lo apuntado espera, y no para a las demás.
        h.compra.cambia(h.compra.cosa("sal").id, "sal gorda", null, null, "otros")
        h.compra.marca(h.compra.cosa("pan").id, true)
        h.compra.anade("leche")
        assertEquals(Guardado.GUARDADO, h.guarda("https://prueba.example/a", "A").getOrThrow())
        assertEquals(3, h.pendientes.value)
        s.responde.putAll(sabe)
        assertTrue(h.vaciaCola())
        assertEquals(listOf("pan" to true, "sal gorda" to false, "leche" to false), super_.cosas.map { it.nombre to it.hecha })
    }

    @Test fun `sin haber visto nunca la lista tambien se apunta`() = runBlocking {
        val h = m.unido()
        val super_ = Super(s)
        super_.pon("pan")
        m.sinRed = true
        assertNull(h.compra.loGuardado())
        h.compra.anade("leche")
        h.compra.anade("  ")
        assertNull(h.compra.estado.value.de)
        assertEquals(listOf("leche"), h.compra.ve.porMandar.map { it.texto })
        m.sinRed = false
        assertTrue(h.vaciaCola())
        assertEquals(listOf("pan", "leche"), h.compra.ve.nombres)
    }

    @Test fun `al desvincular no queda nada, tampoco lo que estaba volando`() = runBlocking {
        val (h, _) = conLista("pan")
        mientras(Op.ANADE, { h.compra.anade("leche") }) {
            h.desvincula()
            assertNull(h.compra.estado.value.valor)
        }
        assertNull(h.compra.estado.value.valor)
        assertEquals(0, h.pendientes.value)
        assertTrue(m.almacen.ficheros.keys.toString(), m.almacen.ficheros.isEmpty())
        h.compra.anade("sal")
        assertNull(h.compra.estado.value.valor)
        assertEquals(0, h.compra.termina())
        assertTrue(m.almacen.ficheros.isEmpty())
    }

    @Test fun `lo que contesta el servidor a una cuenta no acaba en la siguiente`() = runBlocking {
        val (h, super_) = conLista("pan")
        mientras(Op.ANADE, { h.compra.anade("leche") }) { aLaVez ->
            h.desvincula()
            super_.cosas.clear()
            super_.pon("arroz")
            assertNotNull(h.terminaVinculo(m.vuelta(h.empiezaVinculo(s.direccion).getOrThrow())).getOrThrow())
            aLaVez.launch { h.compra.refresca() } // al acabar vacía la cola, y espera a la que está volando
            h.compra.estado.espera { it.nombres == listOf("arroz") }
        }
        assertEquals(listOf("arroz"), h.compra.ve.nombres)
    }

    @Test fun `lo quitado no vuelve aunque no cupiera en el disco`() = runBlocking {
        val (h, _) = conLista("pan", "sal")
        m.sinRed = true
        m.almacen.lleno = "compra"
        h.compra.quita(h.compra.cosa("pan").id)
        m.almacen.lleno = null
        val otra = m.otraVez()
        assertEquals(listOf("sal"), otra.compra.loGuardado()!!.nombres)
        m.sinRed = false
        assertTrue(otra.vaciaCola())
        assertEquals(listOf("sal"), m.otraVez().compra.loGuardado()!!.nombres)
    }

    /** Muere cada vez que escribe en el disco, una por vuelta, y además con cada respuesta perdida una vez. */
    @Test fun `morir entre cada paso ni pierde ni duplica`() = runBlocking {
        for (pierde in listOf(false, true)) {
            var n = 1
            while (muereEn(n, pierde)) n++
            assertTrue("$n", n > 20)
        }
    }

    /** false: ha acabado sin llegar a morir. */
    private suspend fun muereEn(n: Int, pierde: Boolean): Boolean = Servidor().use { s ->
        val m = Movil(s)
        var c = m.unido()
        val super_ = Super(s)
        super_.pon("arroz")
        super_.pon("pan")
        assertTrue(c.compra.refresca())
        val vistas = HashSet<String>()
        super_.estropea = { p -> Super.Estropicio.SE_PIERDE.takeIf { pierde && vistas.add(p.clave!!) } }
        m.sinRed = true
        m.almacen.leQuedan = n
        var murio = false
        suspend fun renace() {
            if (!m.almacen.muerto) return
            murio = true
            m.almacen.leQuedan = null
            c = m.otraVez()
            val l = c.compra.loGuardado()!!
            // Contestado y sin haber salido de la cola: se ve una vez.
            if (!pierde) assertTrue("$n", l.porMandar.none { p -> p.texto.split(", ").any { it in l.nombres } })
        }
        // Lo que la persona no ve hecho al abrir la app, lo hace otra vez.
        suspend fun paso(ya: (Lista) -> Boolean, hace: suspend (Compra) -> Unit) {
            repeat(2) {
                if (!ya(c.compra.ve)) hace(c.compra)
                renace()
            }
            assertTrue("$n", ya(c.compra.ve))
        }
        paso({ l -> l.porMandar.any { it.texto == "leche, huevos" } }) { it.anade("leche, huevos") }
        paso({ l -> l.cosas.any { it.nombre == "pan" && it.hecha } }) { it.marca(it.cosa("pan").id, true) }
        paso({ l -> l.porMandar.any { it.hecha } }) { it.marca(it.mia("leche, huevos").id, true) }
        paso({ l -> l.porMandar.size == 2 }) { it.anade("tomates") }
        paso({ l -> l.enElCarro == 0 }) { it.termina() }
        paso({ l -> l.porMandar.any { it.texto == "sal" } }) { it.anade("sal") }
        paso({ l -> "arroz integral" in l.nombres }) { it.cambia(it.cosa("arroz").id, "arroz integral", null, null, "otros") }
        m.sinRed = false
        c.vaciaCola()
        renace()
        // Con la respuesta perdida, puede haber llegado: va detrás.
        val sal = c.compra.ve.porMandar.find { it.texto == "sal" }?.id ?: c.compra.ve.cosas.single { it.nombre == "sal" }.id
        paso({ l -> l.enElCarro == 1 }) { it.marca(sal, true) }
        repeat(30) {
            c.vaciaCola()
            renace()
        }
        val vuelta = "$n, $pierde"
        m.almacen.leQuedan = null
        assertEquals(vuelta, 0, c.pendientes.value)
        assertEquals(vuelta, setOf("arroz integral" to false, "tomates" to false, "sal" to true), c.compra.ve.cosas.map { it.nombre to it.hecha }.toSet())
        assertTrue(c.compra.refresca())
        assertEquals(vuelta, listOf("arroz integral" to false, "tomates" to false, "sal" to true), super_.cosas.map { it.nombre to it.hecha })
        assertEquals(vuelta, super_.cosas.map { it.id to it.hecha }, c.compra.ve.cosas.map { it.id to it.hecha })
        assertEquals(vuelta, listOf("huevos", "leche", "pan"), super_.historial.sorted())
        assertEquals(vuelta, 0, super_.choques)
        assertTrue(c.compra.ve.porMandar.isEmpty())
        murio
    }

    @Test fun `al azar, el movil y el servidor acaban viendo lo mismo`() = runBlocking {
        for (semilla in 1..60) Servidor().use { alAzar(semilla, it) }
    }

    /** Lo que ha hecho la persona, sin red ni colas de por medio. */
    private class Modelo {
        val cosas = LinkedHashMap<String, Boolean>()
        val malas = LinkedHashMap<String, Boolean>()
        val historial = ArrayList<String>()

        fun anade(texto: String, hecha: Boolean) = if (texto.startsWith("mala")) malas[texto] = hecha else texto.split(", ").forEach { cosas[it] = hecha }
        fun marca(texto: String, hecha: Boolean) {
            malas.computeIfPresent(texto) { _, _ -> hecha }
            texto.split(", ").forEach { cosas.computeIfPresent(it) { _, _ -> hecha } }
        }

        fun quita(texto: String) {
            malas -= texto
            cosas -= texto.split(", ").toSet()
        }

        fun termina() {
            val hechas = cosas.filterValues { it }.keys.toList()
            historial += hechas
            cosas -= hechas.toSet()
        }
    }

    private suspend fun alAzar(semilla: Int, s: Servidor) = withContext(Dispatchers.IO) {
        val r = Random(semilla)
        val estricta = semilla % 2 == 0 // sin perder respuestas: entonces lo que se ve es siempre lo que ha hecho
        val m = Movil(s)
        var h = m.unido()
        val super_ = Super(s)
        val modelo = Modelo()
        repeat(4) { modelo.cosas[super_.pon("cosa$it").nombre] = false }
        assertTrue(h.compra.refresca())
        val azar = Random(semilla * 31)
        super_.estropea = {
            when (azar.nextInt(10)) {
                0, 1 -> Super.Estropicio.NO_LLEGA
                2, 3 -> Super.Estropicio.SE_PIERDE.takeIf { !estricta }
                else -> null
            }
        }
        var n = 10
        val ajenas = HashSet<String>()
        val deFondo = ArrayList<Job>()
        suspend fun cierra() {
            deFondo.forEach { if (estricta) it.join() else it.cancelAndJoin() }
            deFondo.clear()
        }
        fun nuevo() = if (r.nextInt(8) == 0) "mala${n++}" else List(r.nextInt(1, 4)) { "cosa${n++}" }.joinToString(", ")

        repeat(60) { paso ->
            val c = h.compra
            val l = c.ve
            // Lo que se ve dos veces, porque llegó y no se sabe, se toca donde dice «por mandar».
            val dobles = l.porMandar.flatMap { it.texto.split(", ") }.toSet()
            val cosa = l.cosas.filter { it.nombre !in dobles }.randomOrNull(r)
            val mia = l.porMandar.randomOrNull(r)
            when (r.nextInt(20)) {
                0, 1, 2 -> nuevo().let { modelo.anade(it, false); c.anade(it) }
                3, 4, 5 -> cosa?.let { modelo.marca(it.nombre, !it.hecha); c.marca(it.id, !it.hecha) }
                6, 7 -> mia?.let { modelo.marca(it.texto, !it.hecha); c.marca(it.id, !it.hecha) }
                8 -> cosa?.let { modelo.quita(it.nombre); c.quita(it.id) }
                9 -> mia?.let { modelo.quita(it.texto); c.quita(it.id) }
                10 -> mia?.let { p -> nuevo().let { modelo.quita(p.texto); modelo.anade(it, p.hecha); c.corrige(p.id, it) } }
                11 -> cosa?.let { x ->
                    val otro = "cosa${n++}"
                    modelo.cosas.remove(x.nombre)?.let { modelo.cosas[otro] = it }
                    c.cambia(x.id, otro, null, null, "otros")
                }
                12 -> {
                    modelo.termina()
                    c.termina()
                }
                13 -> mia?.takeIf { it.motivo != null }?.let { c.reintenta(it.id) }
                14 -> super_.pon("cosa${n++}").let { synchronized(ajenas) { ajenas += it.nombre }; modelo.cosas[it.nombre] = false }
                15 -> m.sinRed = !m.sinRed
                16 -> deFondo += launch { h.vaciaCola() }
                17 -> deFondo += launch { h.compra.refresca() }
                18, 19 -> {
                    cierra()
                    if (!estricta && r.nextBoolean()) {
                        m.almacen.leQuedan = r.nextInt(1, 6)
                        h.compra.refresca()
                        m.almacen.leQuedan = null
                    }
                    h = m.otraVez()
                    h.compra.loGuardado()
                }
            }
            if (estricta) {
                val ve = h.compra.ve
                val nombres = ve.nombres + ve.porMandar.filter { !it.texto.startsWith("mala") }.flatMap { it.texto.split(", ") }
                assertEquals("semilla $semilla, paso $paso: algo se ve dos veces", nombres.distinct(), nombres)
                assertEquals("semilla $semilla, paso $paso", modelo.cosas.keys - ajenas, nombres.toSet() - ajenas)
            }
        }
        cierra()
        m.sinRed = false
        super_.estropea = { null }
        val quien = "semilla $semilla"
        assertTrue(quien, h.vaciaCola())
        assertTrue(quien, h.compra.refresca())
        val servidor = super_.cosas.associate { it.nombre to it.hecha }
        assertEquals(quien, modelo.cosas.toMap(), servidor)
        assertEquals(quien, modelo.cosas.size, super_.cosas.size)
        assertEquals(quien, modelo.historial.sorted(), super_.historial.sorted())
        assertEquals(quien, super_.cosas.map { Triple(it.id, it.nombre, it.hecha) }, h.compra.ve.cosas.map { Triple(it.id, it.nombre, it.hecha) })
        assertEquals(quien, modelo.malas.toMap(), h.compra.ve.porMandar.associate { it.texto to it.hecha })
        assertTrue(quien, h.compra.ve.porMandar.all { it.motivo != null })
        assertEquals(quien, 0, super_.choques)
    }
}

/** Hasta que se vea: lo cambia otra corrutina. */
private suspend fun StateFlow<Estado<Lista>>.espera(que: (Lista) -> Boolean) {
    withTimeout(20_000) { first { e -> e.valor?.let(que) == true } }
}
