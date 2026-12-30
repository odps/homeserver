package io.github.odps.homeserver.nucleo

import java.time.Duration
import java.time.format.DateTimeFormatter
import java.time.ZoneOffset
import java.util.concurrent.atomic.AtomicInteger
import kotlinx.coroutines.runBlocking
import mockwebserver3.MockResponse
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

private const val HECHA = "agenda/task.done"
private const val AGENDA_HOY = "agenda/today.get"

/** «Son demasiadas peticiones seguidas»: un 429. */
class DemasiadasTest {
    private val s = Servidor()
    private val m = Movil(s)

    @After fun cierra() = s.close()

    private fun demasiadas(espera: String? = null): MockResponse =
        mal(429, "rate_limited").newBuilder().apply { espera?.let { addHeader("Retry-After", it) } }.build()

    /** Las [n] primeras veces, no; después, lo de siempre. */
    private fun falla(op: String, n: Int, espera: String? = null) {
        val van = AtomicInteger()
        s.responde[op] = { p -> demasiadas(espera).takeIf { p.token in s.valen && van.incrementAndGet() <= n } }
    }

    @Test fun `una lectura se repite sola, espera lo que diga el servidor y cada vez mas`() = runBlocking {
        val h = m.unido()
        falla(AGENDA_HOY, 2, "10")
        assertTrue(h.agenda.hoy.refresca())
        assertEquals(listOf(10_000L, 20_000L), m.esperas.toList())
        assertEquals(3, s.de(AGENDA_HOY).size)
        assertNull(h.agenda.hoy.estado.value.fallo)
        // Y sin que lo diga.
        m.esperas.clear()
        falla("hub/home.get", 3)
        assertTrue(h.inicio.refresca())
        assertEquals(listOf(3_000L, 6_000L, 12_000L), m.esperas.toList())
    }

    @Test fun `tiene tope, y una espera larga no se espera`() = runBlocking {
        val h = m.unido()
        falla(AGENDA_HOY, Int.MAX_VALUE, "10")
        assertFalse(h.agenda.hoy.refresca())
        assertEquals(4, s.de(AGENDA_HOY).size)
        assertEquals(Fallo.Limite, h.agenda.hoy.estado.value.fallo) // no hay nada que enseñar: se dice
        assertFalse(h.agenda.hoy.estado.value.cargando)
        m.esperas.clear()
        falla(AGENDA_HOY, Int.MAX_VALUE, "3600")
        assertFalse(h.agenda.hoy.refresca())
        assertEquals(emptyList<Long>(), m.esperas.toList())
    }

    @Test fun `la espera puede ser una fecha`() = runBlocking {
        val h = m.unido()
        fun fecha(mas: Long) = DateTimeFormatter.RFC_1123_DATE_TIME.format(m.reloj.ahora.plusSeconds(mas).atZone(ZoneOffset.UTC))
        val van = AtomicInteger()
        s.responde[AGENDA_HOY] = { p ->
            demasiadas(fecha(7)).newBuilder().setHeader("Date", fecha(0)).build().takeIf { p.token in s.valen && van.incrementAndGet() == 1 }
        }
        assertTrue(h.agenda.hoy.refresca())
        assertEquals(listOf(7_000L), m.esperas.toList())
        // Lo que no se entiende es como si no viniera.
        falla(AGENDA_HOY, 1, "luego")
        assertTrue(h.agenda.hoy.refresca())
        assertEquals(3_000L, m.esperas.last())
    }

    @Test fun `con algo de hace menos de una hora no se dice nada`() = runBlocking {
        val h = m.unido()
        assertTrue(h.agenda.hoy.refresca() && h.inicio.refresca())
        falla(AGENDA_HOY, Int.MAX_VALUE, "3600")
        falla("hub/home.get", Int.MAX_VALUE, "3600")
        m.reloj.ahora += Duration.ofMinutes(50)
        assertFalse(h.agenda.hoy.refresca() || h.inicio.refresca())
        assertNull(h.agenda.hoy.estado.value.fallo)
        assertNull(h.inicio.estado.value.fallo)
        m.reloj.ahora += Duration.ofMinutes(20)
        assertFalse(h.agenda.hoy.refresca() || h.inicio.refresca())
        assertEquals(Fallo.Limite, h.agenda.hoy.estado.value.fallo)
        assertEquals(Fallo.Limite, h.inicio.estado.value.fallo)
        // Otro fallo se dice siempre.
        m.sinRed = true
        assertTrue(h.agenda.hoy.refresca() || h.agenda.hoy.estado.value.fallo == Fallo.SinRed)
    }

    @Test fun `si no baja lo de la manana, hay que volver`() = runBlocking {
        val h = m.unido()
        assertTrue(h.preparaDia())
        falla("noticias/digest.get", Int.MAX_VALUE, "3600")
        assertFalse(h.preparaDia())
    }

    @Test fun `una escritura espera en la cola lo que diga el servidor y sale una vez, con su clave`() = runBlocking {
        val h = m.unido()
        h.agenda.hoy.refresca()
        val t = h.agenda.hoy.estado.value.valor!!.tareas.first { !it.hecha }
        s.pedidos.clear()
        falla(HECHA, 2, "10")
        h.agenda.margen = Duration.ZERO
        h.agenda.hecha(t)
        assertEquals(1, s.de(HECHA).size)
        assertEquals(emptyList<Long>(), m.esperas.toList()) // quien la apunta no se queda esperando
        assertEquals(1, h.pendientes.value)

        m.reloj.ahora += Duration.ofSeconds(9)
        repeat(3) { assertFalse(h.vaciaCola()) }
        assertEquals(1, s.de(HECHA).size)
        m.reloj.ahora += Duration.ofSeconds(2)
        assertFalse(h.vaciaCola()) // otra vez que no: ahora, el doble
        assertEquals(2, s.de(HECHA).size)
        m.reloj.ahora += Duration.ofSeconds(15)
        assertFalse(h.vaciaCola())
        assertEquals(2, s.de(HECHA).size)
        m.reloj.ahora += Duration.ofSeconds(6)
        assertTrue(h.vaciaCola())
        assertEquals(3, s.de(HECHA).size)
        assertEquals(1, s.de(HECHA).map { it.clave }.toSet().size) // la misma: el servidor la hace una vez
        assertNotNull(s.de(HECHA).first().clave)
        assertTrue(h.vaciaCola())
        assertEquals(3, s.de(HECHA).size)
    }

    @Test fun `lo que no va por la cola no se repite solo`() = runBlocking {
        val h = m.unido()
        falla("hub/push.test", 1, "10")
        assertEquals(Fallo.Limite, h.pruebaPush().fallo())
        assertEquals(1, s.de("hub/push.test").size)
    }
}
