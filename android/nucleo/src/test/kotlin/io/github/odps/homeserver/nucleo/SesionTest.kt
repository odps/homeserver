package io.github.odps.homeserver.nucleo

import java.time.Duration
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.async
import kotlinx.coroutines.awaitAll
import kotlinx.coroutines.runBlocking
import mockwebserver3.MockResponse
import mockwebserver3.MockWebServer
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class SesionTest {
    private val s = Servidor()
    private val m = Movil(s)

    @After fun cierra() = s.close()

    private suspend fun diez(h: Homeserver) = kotlinx.coroutines.coroutineScope {
        (1..10).map { async(Dispatchers.IO) { h.abreWeb(ruta = "/noticias/") } }.awaitAll()
    }

    @Test fun `diez a la vez renuevan una vez`() = runBlocking {
        val h = m.unido()
        assertTrue(diez(h).all { it.isSuccess })
        assertEquals(1, s.de("hub/device.token").size)

        s.valen.clear() // la pasarela se ha reiniciado
        assertTrue(diez(h).all { it.isSuccess })
        assertEquals(2, s.de("hub/device.token").size)
    }

    @Test fun `con el servidor caido diez a la vez no son diez esperas`() = runBlocking {
        val h = m.unido()
        s.responde["hub/device.challenge"] = {
            Thread.sleep(500)
            mal(503, "unavailable")
        }
        assertTrue(diez(h).all { it.fallo() == Fallo.ServidorCaido })
        assertTrue("${s.pedidos.size}", s.pedidos.size <= 2)
        assertNotNull(h.vinculo.value)
        s.responde.clear()
        assertTrue(h.abreWeb(app = "gastos").isSuccess)
    }

    @Test fun `caducado se renueva antes de usarlo`() = runBlocking {
        val h = m.unido()
        h.abreWeb(ruta = "/")
        m.reloj.ahora += Duration.ofMinutes(31)
        h.abreWeb(ruta = "/")
        assertEquals(2, s.de("hub/device.token").size)
        assertEquals(2, s.de("hub/web.open").size)
    }

    @Test fun `un 401 se repite una vez y no mas`() = runBlocking {
        val h = m.unido()
        s.responde["hub/web.open"] = { mal(401, "unauthenticated") }
        assertEquals(Fallo.ServidorCaido, h.abreWeb(ruta = "/").fallo())
        assertEquals(2, s.de("hub/web.open").size)
        assertEquals(2, s.de("hub/device.token").size)
        assertNotNull(h.vinculo.value)
    }

    @Test fun `un reto gastado se pide otra vez y una sola`() = runBlocking {
        val h = m.unido()
        var primera = true
        s.responde["hub/device.token"] = { if (primera) mal(401, "invalid_challenge").also { primera = false } else null }
        assertTrue(h.abreWeb(ruta = "/").isSuccess)

        s.valen.clear()
        s.pedidos.clear()
        s.responde["hub/device.token"] = { mal(401, "invalid_challenge") }
        assertEquals(Fallo.ServidorCaido, h.abreWeb(ruta = "/").fallo())
        assertEquals(2, s.de("hub/device.token").size)
        assertNotNull(h.vinculo.value)
    }

    @Test fun `revocado borra todo y lo demas no`() = runBlocking {
        val h = m.unido()
        h.inicio.refresca()
        s.valen.clear()
        // Nada de esto es que el móvil ya no valga.
        for (r in listOf(mal(503, "unavailable"), mal(503, "device_revoked"), mal(500, "internal"), mal(403, "device_revoked"), mal(429, "rate_limited"),
            MockResponse.Builder().code(401).body("device_revoked").build())) {
            s.responde["hub/device.token"] = { r }
            h.inicio.refresca()
            assertNotNull(h.vinculo.value)
        }
        s.responde["hub/device.token"] = { mal(401, "unauthenticated", "Únelo otra vez.") }
        assertFalse(h.inicio.refresca())
        assertEquals("Únelo otra vez.", h.inicio.estado.value.fallo!!.texto)
        h.marca("2026-11-09", "https://prueba.example/a", true)
        assertEquals(1, h.pendientes.value) // y no tira la cola
        assertNotNull(h.vinculo.value)
        // Ni que lo diga otra operación.
        s.responde.clear()
        s.responde["hub/home.get"] = { mal(401, "device_revoked") }
        h.inicio.refresca()
        assertNotNull(h.vinculo.value)

        s.responde["hub/device.token"] = { mal(401, "device_revoked") }
        s.valen.clear()
        h.inicio.refresca()
        assertNull(h.vinculo.value)
        assertEquals(Estado<Inicio>(null, null, false, Fallo.Desvinculado), h.inicio.estado.value)
        assertTrue(m.almacen.ficheros.isEmpty())
    }

    @Test fun `el token no sigue una redireccion`() = runBlocking {
        val h = m.unido()
        MockWebServer().use { otro ->
            otro.start()
            s.responde["hub/web.open"] = { MockResponse.Builder().code(307).addHeader("Location", "http://localhost:${otro.port}/x").build() }
            assertEquals(Fallo.ServidorCaido, h.abreWeb(ruta = "/").fallo())
            assertEquals(0, otro.requestCount)
        }
    }

    @Test fun `la version nueva se mira sin token`() = runBlocking {
        val h = m.unido()
        h.inicio.refresca()
        var autorizacion: String? = "sin mirar"
        fun app(codigo: Int) = { p: Pedido ->
            autorizacion = p.token
            bien("""{"version_code":$codigo,"version_name":"2026.11.10-1234567","size":5000000,"sha256":"00","published_at":"2026-11-10T10:00:00Z","changes":["Algo"]}""")
        }
        s.responde["/app.json"] = app(101)
        assertEquals("2026.11.10-1234567", h.novedad().getOrThrow()!!.version)
        assertNull(autorizacion)
        s.responde["/app.json"] = app(100)
        assertNull(h.novedad().getOrThrow())
        s.responde["/app.json"] = { MockResponse.Builder().code(404).build() }
        assertTrue(h.novedad().isFailure) // no se sabe, que no es que esta sea la última
    }

    @Test fun `una excepcion no cuenta nada`() = runBlocking {
        val h = m.unido()
        s.responde["hub/web.open"] = { mal(400, "invalid_input", "algo de Luis") }
        val e = h.abreWeb(ruta = "/privada").exceptionOrNull()!!
        assertEquals("algo de Luis", (e as ErrorHomeserver).fallo.texto)
        assertEquals("Rechazado", e.message)
        s.responde["hub/web.open"] = { bien("""{"url": 3, "secreto": """) }
        val roto = h.abreWeb(ruta = "/").exceptionOrNull()!!
        assertTrue(generateSequence<Throwable>(roto) { it.cause }.none { "secreto" in it.toString() })
    }
}
