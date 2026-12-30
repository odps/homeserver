package io.github.odps.homeserver.nucleo

import java.io.File
import java.io.IOException
import java.security.MessageDigest
import java.util.concurrent.CountDownLatch
import kotlin.random.Random
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.coroutines.runBlocking
import kotlinx.coroutines.withContext
import mockwebserver3.Dispatcher
import mockwebserver3.MockResponse
import mockwebserver3.RecordedRequest
import mockwebserver3.SocketEffect
import okio.Buffer
import org.junit.After
import org.junit.Assert.assertArrayEquals
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.rules.TemporaryFolder

private const val RUTA = "libros/file/book/019b5a60-0000-7000-8000-000000000027"

class FicherosTest {
    @get:Rule val temporal = TemporaryFolder()
    private val s = Servidor()
    private val m = Movil(s)
    private val datos = HashMap<String, ByteArray>()
    private val rangos = ArrayList<String?>()
    private var corta: Int? = null // cuántos bytes salen antes de que se corte

    @After fun cierra() = s.close()

    private fun huella(b: ByteArray) = MessageDigest.getInstance("SHA-256").digest(b).joinToString("") { "%02x".format(it) }

    /** Unido, y el servidor da ficheros con Range como http.ServeContent. */
    private suspend fun unido(): Homeserver {
        m.carpeta = File(temporal.root, "ficheros")
        val h = m.unido()
        val normal = s.web.dispatcher
        s.web.dispatcher = object : Dispatcher() {
            override fun dispatch(request: RecordedRequest): MockResponse {
                if ("/file/" !in request.url.encodedPath) return normal.dispatch(request)
                val ruta = request.url.encodedPath.removePrefix("/api/v1/")
                val d = synchronized(datos) { datos[ruta] } ?: return mal(404, "not_found", "No existe.")
                val etag = "\"${huella(d)}\""
                val rango = request.headers["Range"].also { rangos += it }
                val desde = rango?.takeIf { request.headers["If-Range"] == etag }?.removePrefix("bytes=")?.removeSuffix("-")?.toInt()
                if (desde == d.size) return MockResponse.Builder().code(416).build()
                val trozo = d.copyOfRange(desde ?: 0, d.size)
                val r = MockResponse.Builder().code(if (desde == null) 200 else 206).addHeader("ETag", etag).addHeader("Content-Type", "application/pdf")
                val c = corta ?: return r.body(Buffer().write(trozo)).build()
                // Dice que manda todo, y se corta.
                return r.body(Buffer().write(trozo, 0, c)).setHeader("Content-Length", trozo.size).onResponseEnd(SocketEffect.ShutdownConnection).build()
            }
        }
        return h
    }

    private fun pon(n: Int, semilla: Int = 1, ruta: String = RUTA) = Random(semilla).nextBytes(n).also { synchronized(datos) { datos[ruta] = it } }
    private fun enDisco() = m.carpeta!!.listFiles().orEmpty().toList()

    @Test fun `se lee del medio, y en el disco no hay nada en claro`() = runBlocking {
        val h = unido()
        val texto = "una frase que no se puede leer ".repeat(10_000).toByteArray()
        datos[RUTA] = texto
        val f = h.ficheros.baja(RUTA, "libros", sha256 = huella(texto).uppercase()).getOrThrow()
        assertEquals(texto.size.toLong(), f.tamano)
        for (desde in listOf(0, 5, 65_530, 65_536, 131_000, texto.size - 3)) {
            val b = ByteArray(70_000)
            val n = f.lee(desde.toLong(), b)
            assertArrayEquals(texto.copyOfRange(desde, minOf(desde + b.size, texto.size)), b.copyOf(n))
        }
        assertEquals(0, f.lee(texto.size.toLong(), ByteArray(3)))
        assertArrayEquals(texto, f.flujo().use { it.readBytes() })
        assertFalse("una frase" in enDisco().single().readBytes().toString(Charsets.ISO_8859_1))
        // Ya está: ni se pide, ni en otra sesión sin red.
        m.sinRed = true
        val otra = m.otraVez().ficheros
        assertTrue(otra.baja(RUTA, "libros").isSuccess)
        assertEquals(1, rangos.size)
        assertArrayEquals(texto, otra.abre(RUTA)!!.flujo().use { it.readBytes() })
        // Un trozo en el sitio de otro no vale.
        val e = enDisco().single()
        val b = e.readBytes()
        val fila = 65_536 + 28
        e.writeBytes(b.copyOfRange(fila, 2 * fila) + b.copyOfRange(fila, b.size))
        otra.abre(RUTA)!!.use { g -> assertTrue(runCatching { g.lee(0, ByteArray(10)) }.exceptionOrNull() is IOException) }
    }

    @Test fun `una descarga cortada sigue donde estaba, tambien tras cerrar la app`() = runBlocking {
        val h = unido()
        val d = pon(500_000)
        corta = 200_000
        assertTrue(h.ficheros.baja(RUTA, "libros").isFailure)
        assertNull(h.ficheros.abre(RUTA))
        assertFalse(h.ficheros.guardados.value.getValue(RUTA).completo)
        corta = null
        val f = m.otraVez().ficheros
        assertArrayEquals(d, f.baja(RUTA, "libros", sha256 = huella(d)).getOrThrow().flujo().use { it.readBytes() })
        assertEquals(500_000L, f.guardados.value.getValue(RUTA).total)
        assertEquals(2, rangos.size)
        // Lo que llega antes del corte depende de la red; de menos a más, y en trozos enteros.
        assertEquals(0, (rangos[1] ?: "bytes=0-").removePrefix("bytes=").removeSuffix("-").toInt() % 65_536)
    }

    @Test fun `si cambia mientras tanto, empieza de nuevo`() = runBlocking {
        val h = unido()
        pon(500_000)
        corta = 300_000
        h.ficheros.baja(RUTA, "libros")
        corta = null
        val d = pon(400_000, semilla = 2)
        assertArrayEquals(d, h.ficheros.baja(RUTA, "libros", sha256 = huella(d)).getOrThrow().flujo().use { it.readBytes() })
    }

    @Test fun `con otra huella se tira`() = runBlocking {
        val h = unido()
        pon(100_000)
        assertTrue(h.ficheros.baja(RUTA, "libros", sha256 = "00").fallo() is Fallo.Rechazado)
        assertTrue(enDisco().isEmpty() && h.ficheros.guardados.value.isEmpty())
        assertEquals(Fallo.NoEsta, h.ficheros.baja("libros/file/book/otro", "libros").fallo())
    }

    @Test fun `el tope quita los que hace mas que no se abren, y otra version se baja`() = runBlocking {
        val h = unido()
        fun ruta(i: Int) = "series/file/poster/$i"
        for (i in 1..3) {
            pon(1000, i, ruta(i))
            m.reloj.ahora = m.reloj.ahora.plusSeconds(1)
            assertTrue(h.ficheros.baja(ruta(i), "carteles", version = "a", tope = 2500).isSuccess)
            if (i == 2) {
                m.reloj.ahora = m.reloj.ahora.plusSeconds(1)
                h.ficheros.abre(ruta(1))
            }
        }
        assertEquals(setOf(ruta(1), ruta(3)), h.ficheros.guardados.value.keys)
        assertEquals(2, enDisco().size)
        val d = pon(900, 9, ruta(1))
        assertArrayEquals(d, h.ficheros.baja(ruta(1), "carteles", version = "b").getOrThrow().flujo().use { it.readBytes() })
        assertEquals(2, enDisco().size)
        assertArrayEquals(d, h.ficheros.enMemoria(ruta(1)).getOrThrow())
        h.ficheros.quita { it.startsWith("series/") }
        assertTrue(enDisco().isEmpty())
    }

    @Test fun `al desvincular o al cancelar no se queda nada a medias`() = runBlocking {
        val h = unido()
        pon(3_000_000)
        val llega = CountDownLatch(1)
        val sigue = CountDownLatch(1)
        val de = s.web.dispatcher
        s.web.dispatcher = object : Dispatcher() {
            override fun dispatch(request: RecordedRequest): MockResponse = de.dispatch(request).also {
                if ("/file/" in request.url.encodedPath) {
                    llega.countDown()
                    sigue.await()
                }
            }
        }
        withContext(Dispatchers.IO) {
            val j = launch { h.ficheros.baja(RUTA, "libros") }
            llega.await()
            h.desvincula()
            sigue.countDown()
            j.join()
        }
        assertTrue(h.ficheros.guardados.value.isEmpty())
        assertTrue(enDisco().isEmpty() && m.almacen.ficheros.isEmpty())
    }

    @Test fun `una operacion puede contestar un fichero`() = runBlocking {
        val h = unido()
        s.responde["dossier/application.pdf"] = {
            MockResponse.Builder().code(200).addHeader("Content-Type", "application/pdf").body("%PDF-1.7").build()
        }
        assertEquals("%PDF-1.7", h.ficheros.deOperacion("dossier/application.pdf", java.time.Duration.ofSeconds(120)) {}.decodeToString())
        s.responde["dossier/application.pdf"] = { mal(503, "unavailable") }
        assertEquals(Fallo.ServidorCaido, intenta { h.ficheros.deOperacion("dossier/application.pdf", java.time.Duration.ofSeconds(120)) {} }.fallo())
    }
}
