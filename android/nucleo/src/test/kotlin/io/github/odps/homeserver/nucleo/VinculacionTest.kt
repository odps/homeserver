package io.github.odps.homeserver.nucleo

import java.security.MessageDigest
import java.time.Duration
import kotlinx.coroutines.runBlocking
import okhttp3.HttpUrl.Companion.toHttpUrl
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class VinculacionTest {
    private val s = Servidor()
    private val m = Movil(s)

    @After fun cierra() = s.close()

    @Test fun `une el movil aunque Android cierre la app mientras tanto`() = runBlocking {
        val url = m.otraVez().empiezaVinculo("${s.direccion}/descargas/?x=1").getOrThrow()
        assertTrue(url.startsWith("${s.direccion}/_app/vincular?"))
        assertEquals("Prueba 1", url.toHttpUrl().queryParameter("model"))

        val h = m.otraVez()
        val v = h.terminaVinculo(m.vuelta(url)).getOrThrow()
        assertEquals(Vinculo(s.direccion, "dev_ejemplo", "luis", "Luis"), v)
        assertEquals(v, h.vinculo.value)
        assertEquals(v, m.otraVez().vinculo.value)
        assertNull(m.almacen.lee("vinculando"))

        val p = s.de("hub/device.link").single()
        val reto = MessageDigest.getInstance("SHA-256").digest(p.texto("verifier")!!.toByteArray()).base64url()
        assertEquals(reto, url.toHttpUrl().queryParameter("code_challenge"))
        assertTrue(p.texto("verifier")!!.length in 43..128)
        assertEquals("Android 16", p.texto("os"))
    }

    @Test fun `la misma vuelta dos veces no cambia nada`() = runBlocking {
        val h = m.otraVez()
        val vuelta = m.vuelta(h.empiezaVinculo(s.direccion).getOrThrow())
        val v = h.terminaVinculo(vuelta).getOrThrow()
        assertEquals(v, h.terminaVinculo(vuelta).getOrThrow())
        assertEquals(1, s.de("hub/device.link").size)
        assertTrue(h.empiezaVinculo("https://otro.example").isFailure)
        assertEquals(v, h.vinculo.value)
    }

    @Test fun `una vuelta de otro no corta la buena`() = runBlocking {
        val h = m.otraVez()
        val url = h.empiezaVinculo(s.direccion).getOrThrow()
        for (mala in listOf(
            "io.github.odps.homeserver://vinculado?code=x&state=otro",
            "io.github.odps.homeserver://vinculado?error=cancelled&state=otro",
            "io.github.odps.homeserver://vinculado?code=x",
            m.vuelta(url) + "&code=dos",
            "https://prueba.example/vinculado?code=x&state=y",
            "io.github.odps.homeserver://vinculado?code=%zz&state=y",
        )) {
            assertTrue(mala, h.terminaVinculo(mala).fallo() is Fallo.Rechazado)
        }
        assertEquals(0, s.pedidos.size)
        assertTrue(h.terminaVinculo(m.vuelta(url)).isSuccess)
    }

    @Test fun `la vuelta de otra vez se conoce sin tocar nada`() = runBlocking {
        val h = m.otraVez()
        val falsa = "io.github.odps.homeserver://vinculado?code=x&state=otro"
        assertFalse(h.esDeOtraVez(falsa)) // sin nada a medias, que se diga
        val url = h.empiezaVinculo(s.direccion).getOrThrow()
        assertTrue(h.esDeOtraVez(falsa))
        assertTrue(h.esDeOtraVez("io.github.odps.homeserver://vinculado"))
        assertFalse(h.esDeOtraVez(m.vuelta(url)))
        assertTrue(h.terminaVinculo(m.vuelta(url)).isSuccess)
    }

    @Test fun `con la clave del cifrado estropeada se puede unir`() = runBlocking {
        var rota = true
        val almacen = object : Almacen by m.almacen {
            override fun lee(nombre: String) = if (rota) null else m.almacen.lee(nombre)
            override fun guarda(nombre: String, datos: ByteArray) = if (rota) throw java.security.UnrecoverableKeyException() else m.almacen.guarda(nombre, datos)
            override fun borraTodo() {
                m.almacen.borraTodo()
                rota = false
            }
        }
        fun movil(a: Almacen) = Homeserver(a, m.clave, okhttp3.OkHttpClient(), m.reloj, "1", "Prueba 1", "Android 16", 1, depuracion = true)
        val h = movil(almacen)
        assertTrue(h.terminaVinculo(m.vuelta(h.empiezaVinculo(s.direccion).getOrThrow())).isSuccess)
        // Sin sitio de verdad, se dice.
        val lleno = object : Almacen by m.almacen {
            override fun lee(nombre: String) = null
            override fun guarda(nombre: String, datos: ByteArray) = throw java.io.IOException()
        }
        assertTrue("sitio" in movil(lleno).empiezaVinculo(s.direccion).fallo()!!.texto)
    }

    @Test fun `decir que no y llegar tarde`() = runBlocking {
        val h = m.otraVez()
        val no = m.vuelta(h.empiezaVinculo(s.direccion).getOrThrow()).replace("code=codigo", "error=cancelled")
        assertEquals("No se ha unido el móvil.", h.terminaVinculo(no).fallo()!!.texto)

        val tarde = m.vuelta(h.empiezaVinculo(s.direccion).getOrThrow())
        m.reloj.ahora += Duration.ofHours(2)
        assertTrue(h.terminaVinculo(tarde).fallo() is Fallo.Rechazado)
        assertNull(h.vinculo.value)
    }

    @Test fun `sin red se puede repetir y con el codigo caducado lo dice`() = runBlocking {
        val h = m.otraVez()
        val vuelta = m.vuelta(h.empiezaVinculo(s.direccion).getOrThrow())
        m.sinRed = true
        assertEquals(Fallo.SinRed, h.terminaVinculo(vuelta).fallo())
        m.sinRed = false
        s.responde["hub/device.link"] = { mal(400, "invalid_input", "El enlace ha caducado.") }
        assertEquals("El enlace ha caducado.", h.terminaVinculo(vuelta).fallo()!!.texto)
        s.responde.clear()
        assertTrue(h.terminaVinculo(vuelta).isSuccess)
    }

    @Test fun `la direccion del servidor`() {
        for ((escrita, limpia) in mapOf(
            "prueba.example" to "https://prueba.example",
            " https://prueba.example/ " to "https://prueba.example",
            "https://prueba.example:8443/descargas/?a=b#c" to "https://prueba.example:8443",
        )) assertEquals(limpia, Homeserver.normaliza(escrita).getOrThrow())
        for (mala in listOf("", "http://prueba.example", "http://localhost:80", "ftp://prueba.example", "https://prueba.example@otro.example", "javascript:alert(1)", "https://")) {
            assertNotNull(mala, Homeserver.normaliza(mala).fallo())
        }
        assertEquals("http://10.0.2.2:8080", Homeserver.normaliza("http://10.0.2.2:8080", depuracion = true).getOrThrow())
        assertFalse(Homeserver.normaliza("http://prueba.example", depuracion = true).isSuccess)
    }

    @Test fun `desvincular borra aqui aunque no haya red`() = runBlocking {
        val h = m.unido()
        h.digest(null).refresca()
        val claves = m.clave.borrada
        m.sinRed = true
        assertEquals(Fallo.SinRed, h.desvincula().fallo())
        assertNull(h.vinculo.value)
        assertNull(h.digest(null).estado.value.valor)
        assertTrue(m.almacen.ficheros.isEmpty())
        assertEquals(claves + 1, m.clave.borrada)
        assertFalse(h.digest(null).refresca())
        assertEquals(Fallo.Desvinculado, h.digest(null).estado.value.fallo)
        assertEquals(Fallo.Desvinculado, h.guarda("https://prueba.example/a", null).fallo())
        assertTrue(m.almacen.ficheros.isEmpty())
    }

    @Test fun `desvincular con red lo quita en el servidor`() = runBlocking {
        val h = m.unido()
        assertTrue(h.desvincula().isSuccess)
        assertEquals(1, s.de("hub/device.unlink").size)
    }
}
