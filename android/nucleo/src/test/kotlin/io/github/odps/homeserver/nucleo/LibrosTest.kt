package io.github.odps.homeserver.nucleo

import java.io.ByteArrayOutputStream
import java.io.File
import java.io.IOException
import java.security.MessageDigest
import java.time.Instant
import java.util.concurrent.CountDownLatch
import java.util.zip.CRC32
import java.util.zip.ZipEntry
import java.util.zip.ZipOutputStream
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.async
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.launch
import kotlinx.coroutines.runBlocking
import kotlinx.coroutines.withContext
import kotlinx.coroutines.withTimeout
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.doubleOrNull
import mockwebserver3.MockResponse
import okio.Buffer
import org.junit.After
import org.junit.Assert.assertArrayEquals
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.rules.TemporaryFolder

private const val MOLINO = "019b5a60-7c1e-7d44-9f0a-3b1c5e7a9d21"
private const val SUCESOS = "019b5a60-7c1e-7d44-9f0a-3b1c5e7a9d22"
private const val NADA = "019b5a60-7c1e-7d44-9f0a-3b1c5e7a9d23"
private const val PAGINA = "epubcfi(/6/8!/4/2/6,/1:120,/3:240)"

/** Gana la hora más reciente, como en el servidor de verdad, y una clave repetida no se hace dos veces. */
private class Biblioteca(s: Servidor) {
    val libros = json.decodeFromString(LibrosLista.serializer(), fixture("libros/book.list")).libros.toMutableList()
    private val claves = HashMap<String, Pair<String, String>>()
    @Volatile var choques = 0
    @Volatile var hechas = 0
    @Volatile var seCae: (Pedido) -> Boolean = { false } // lo hace, y se pierde la respuesta
    val series = json.decodeFromString(LibrosInicio.serializer(), fixture("libros/library.get")).series

    init {
        s.responde["libros/library.get"] = { p -> si(s, p) { LibrosInicio.serializer() to LibrosInicio(libros.filter { it.estado == LibroEstado.LEYENDO }.sortedByDescending { it.sitio?.hora }, series) } }
        s.responde["libros/book.list"] = { p ->
            // De dos en dos, para que haya páginas.
            si(s, p) {
                val desde = p.texto("cursor")?.toInt() ?: 0
                LibrosLista.serializer() to LibrosLista(libros.drop(desde).take(2), "${desde + 2}".takeIf { libros.size > desde + 2 })
            }
        }
        s.responde["libros/book.get"] = { p ->
            if (p.token !in s.valen) null
            else libros.find { it.id == p.texto("id") }?.let { bien(json.encodeToString(LibroFicha.serializer(), LibroFicha(it.copy(sinopsis = "De qué va")))) } ?: mal(404, "not_found")
        }
        listOf("libros/progress.save", "libros/book.mark").forEach { op -> s.responde[op] = { p -> if (p.token !in s.valen) null else escribe(p) } }
    }

    private fun <T> si(s: Servidor, p: Pedido, que: () -> Pair<kotlinx.serialization.KSerializer<T>, T>): MockResponse? =
        if (p.token !in s.valen) null else synchronized(this) { que().let { (f, v) -> bien(json.encodeToString(f, v)) } }

    private fun escribe(p: Pedido): MockResponse = synchronized(this) {
        val r = claves[p.clave!!]?.also { if (it.first != p.op + p.cuerpo) choques++ }?.second ?: haz(p).also { claves[p.clave] = p.op + p.cuerpo to it }
        if (seCae(p)) MockResponse.Builder().code(502).body("<h1>502</h1>").build() else bien(r)
    }

    private fun haz(p: Pedido): String {
        hechas++
        val i = libros.indexOfFirst { it.id == p.texto("id") }.takeIf { it >= 0 } ?: return "{}"
        val l = libros[i]
        if (p.op == "libros/book.mark") libros[i] = l.copy(estado = LibroEstado.entries.single { it.id == p.texto("status") })
        else {
            val hora = Instant.parse(p.texto("at"))
            val parte = (p.cuerpo["fraction"] as JsonPrimitive).doubleOrNull!!
            if (l.sitio == null || hora >= l.sitio.hora) {
                libros[i] = l.copy(
                    sitio = LibroSitio(p.texto("location")!!, parte, p.texto("label"), p.texto("device_id")!!, p.texto("device")!!, hora),
                    estado = if (l.estado == LibroEstado.PENDIENTE) LibroEstado.LEYENDO else l.estado,
                )
            }
        }
        return """{"book":${json.encodeToString(Libro.serializer(), libros[i])}}"""
    }

    fun uno(id: String) = synchronized(this) { libros.single { it.id == id } }
}

class LibrosTest {
    @get:Rule val temporal = TemporaryFolder()
    private val s = Servidor()
    private val m = Movil(s)
    private val b = Biblioteca(s)

    @After fun cierra() {
        assertEquals("una clave con otro cuerpo", 0, b.choques)
        s.close()
    }

    private suspend fun unido(): Homeserver {
        m.carpeta = File(temporal.root, "ficheros")
        val h = m.unido()
        assertTrue(h.libros.inicio.refresca() && h.libros.biblioteca.refresca())
        s.pedidos.clear()
        return h
    }

    private fun Libros.uno(id: String) = biblioteca.estado.value.valor!!.libros.single { it.id == id }
    private val Libros.leyendo get() = inicio.estado.value.valor!!.leyendo.map { it.id }
    private fun pasa(segundos: Long) { m.reloj.ahora = m.reloj.ahora.plusSeconds(segundos) }
    private fun posiciones() = s.de("libros/progress.save")

    private fun sirve(id: String, datos: ByteArray) {
        s.responde["libros/file/book/$id"] = { p ->
            if (p.token !in s.valen) null else MockResponse.Builder().code(200).addHeader("Content-Type", "application/epub+zip").body(Buffer().write(datos)).build()
        }
        val i = b.libros.indexOfFirst { it.id == id }
        b.libros[i] = b.libros[i].copy(huella = MessageDigest.getInstance("SHA-256").digest(datos).joinToString("") { "%02x".format(it) }, tamano = datos.size.toLong())
    }

    @Test fun `los fixtures se entienden`() {
        val i = json.decodeFromString(LibrosInicio.serializer(), fixture("libros/library.get"))
        assertEquals(listOf(MOLINO, SUCESOS), i.leyendo.map { it.id })
        assertEquals(LibroSitio("epubcfi(/6/8!/4/2/6,/1:0,/3:120)", .42, "Capítulo 3", "movil", "El movil", Instant.parse("2026-11-09T19:00:00Z")), i.leyendo[0].sitio)
        assertEquals(listOf(2, 12, 0), i.series.map { it.sinLeer })
        assertEquals(11.1, i.series[0].toca!!.numero, 0.0)
        assertEquals(LibrosInicio(), json.decodeFromString(LibrosInicio.serializer(), fixture("libros/library.get-vacia")))
        val f = json.decodeFromString(LibroFicha.serializer(), fixture("libros/book.get")).libro
        assertEquals(listOf("Novela", "Aventuras"), f.generos)
        assertTrue(f.sinopsis.isNotEmpty() && f.seLee && f.numero == 2.0)
        val pelado = json.decodeFromString(LibroFicha.serializer(), fixture("libros/book.get-sin-datos")).libro
        assertTrue(pelado.portada == null && pelado.sitio == null && pelado.estado == LibroEstado.LEIDO)
        assertEquals("3", json.decodeFromString(LibrosLista.serializer(), fixture("libros/book.list-sigue")).sigue)
    }

    @Test fun `la biblioteca llega entera y se ve sin red`() = runBlocking {
        unido()
        m.sinRed = true
        val l = m.otraVez().libros
        assertFalse(l.biblioteca.refresca())
        assertEquals(listOf(NADA, SUCESOS, MOLINO), l.biblioteca.estado.value.valor!!.libros.map { it.id })
        assertEquals(Fallo.SinRed, l.biblioteca.estado.value.fallo)
        l.inicio.refresca()
        assertEquals(3, l.inicio.estado.value.valor!!.series.size)
    }

    @Test fun `leer sin red se ve, aguanta cerrar la app y sale solo la ultima posicion`() = runBlocking {
        val h = unido()
        m.sinRed = true
        m.reloj.ahora = Instant.parse("2026-11-10T07:00:00Z") // después de lo del servidor
        for (i in 1..5) {
            pasa(60)
            h.libros.lee(MOLINO, "epubcfi(/6/8!/4/2/6,/1:$i,/3:240)", .42 + i / 100.0, "Capítulo $i")
        }
        val leido = m.reloj.ahora
        assertEquals("epubcfi(/6/8!/4/2/6,/1:5,/3:240)", h.libros.uno(MOLINO).sitio!!.lugar)
        val l = m.otraVez().libros
        assertEquals(.47, l.libro(MOLINO)!!.sitio!!.parte, 1e-9)
        pasa(3600)
        m.sinRed = false
        assertTrue(l.casa.vaciaCola())
        val p = posiciones().single()
        assertEquals(leido, Instant.parse(p.texto("at"))) // cuándo se leyó, no cuándo se manda
        assertEquals("Prueba 1", p.texto("device"))
        assertEquals(l.aparato(), p.texto("device_id"))
        assertEquals("epubcfi(/6/8!/4/2/6,/1:5,/3:240)", b.uno(MOLINO).sitio!!.lugar)
    }

    @Test fun `leyendo con red sale cada medio minuto, y al cerrar lo que falte`() = runBlocking {
        val h = unido()
        m.reloj.ahora = Instant.parse("2026-11-10T07:00:00Z")
        h.libros.lee(MOLINO, PAGINA, .5, null) // la primera, ya
        assertEquals(1, posiciones().size)
        pasa(5)
        withContext(Dispatchers.IO) {
            val j = launch { h.libros.lee(MOLINO, "epubcfi(/6/10)", .6, null) }
            withTimeout(20_000) { h.libros.biblioteca.estado.first { it.valor!!.libros.any { l -> l.sitio?.parte == .6 } } }
            assertEquals(1, posiciones().size)
            // Está en el disco aunque aún no salga.
            assertEquals("epubcfi(/6/10)", m.otraVez().libros.libro(MOLINO)!!.sitio!!.lugar)
            h.libros.acaba(MOLINO)
            assertEquals(listOf("epubcfi(/6/8!/4/2/6,/1:120,/3:240)", "epubcfi(/6/10)"), posiciones().map { it.texto("location") })
            h.libros.acaba(MOLINO)
            j.cancel()
            pasa(5)
            h.libros.lee(MOLINO, "epubcfi(/6/12)", .7, null, ya = true) // la última, al cerrar
        }
        assertEquals("epubcfi(/6/12)", posiciones().last().texto("location"))
        assertEquals(3, posiciones().size)
        // Y leer no vuelve a pedir la biblioteca con cada página.
        assertTrue(s.de("libros/book.list").isEmpty() && s.de("libros/library.get").isEmpty())
    }

    @Test fun `terminarlo y cerrar manda ya la ultima pagina y la marca, una vez`() = runBlocking {
        val h = unido()
        m.reloj.ahora = Instant.parse("2026-11-10T07:00:00Z")
        h.libros.lee(MOLINO, PAGINA, .5, null)
        pasa(5)
        withContext(Dispatchers.IO) {
            val j = launch { h.libros.lee(MOLINO, "epubcfi(/6/10)", 1.0, null) }
            withTimeout(20_000) { h.libros.biblioteca.estado.first { it.valor!!.libros.any { l -> l.sitio?.parte == 1.0 } } }
            h.libros.marca(MOLINO, LibroEstado.LEIDO) // espera a la posición, que va delante
            assertTrue(s.de("libros/book.mark").isEmpty())
            h.libros.acaba(MOLINO)
            j.cancel()
        }
        assertEquals(0, h.pendientes.value)
        assertEquals(2, posiciones().size)
        assertEquals(1, s.de("libros/book.mark").size)
        assertEquals(LibroEstado.LEIDO, b.uno(MOLINO).estado)
    }

    @Test fun `cerrarse por desvincular no deja nada en el movil`() = runBlocking {
        val h = unido()
        h.desvincula()
        val a = h.libros.aparato() // lo pide el lector al guardar la última página
        h.libros.lee(MOLINO, PAGINA, .5, null, ya = true)
        assertNotEquals(a, h.libros.aparato())
        assertEquals(0, h.pendientes.value)
    }

    @Test fun `con la respuesta perdida se repite igual`() = runBlocking {
        val h = unido()
        m.reloj.ahora = Instant.parse("2026-11-10T07:00:00Z")
        b.seCae = { true }
        h.libros.lee(MOLINO, PAGINA, .5, null)
        b.seCae = { false }
        assertTrue(m.otraVez().vaciaCola())
        assertEquals(1, b.hechas)
        assertEquals(1, posiciones().map { it.clave }.distinct().size)
    }

    @Test fun `gana lo que se leyo mas tarde, sea de quien sea`() = runBlocking {
        val h = unido()
        m.sinRed = true
        m.reloj.ahora = Instant.parse("2026-11-10T07:00:00Z")
        h.libros.lee(MOLINO, PAGINA, .5, null)
        // Mientras tanto, en la tableta se ha seguido.
        val tableta = LibroSitio("epubcfi(/6/20)", .8, null, "tableta", "Tableta", Instant.parse("2026-11-10T08:00:00Z"))
        synchronized(b) { b.libros.replaceAll { if (it.id == MOLINO) it.copy(sitio = tableta) else it } }
        m.sinRed = false
        assertTrue(h.vaciaCola())
        assertEquals(tableta, h.libros.uno(MOLINO).sitio)
        assertEquals(tableta, h.libros.libro(MOLINO)!!.sitio)
        assertNotEquals(h.libros.aparato(), tableta.aparato)
    }

    @Test fun `una posicion que la web no entenderia no se manda`() = runBlocking {
        val h = unido()
        h.libros.lee(MOLINO, "pagina-3", .5, null)
        h.libros.lee(MOLINO, "epubcfi(/6/" + "2".repeat(3000) + ")", .5, null)
        h.libros.lee(MOLINO, PAGINA, Double.NaN, null)
        assertTrue(posiciones().isEmpty() && h.pendientes.value == 0)
    }

    @Test fun `empezar un libro lo pone en lo que se lee, y marcarlo lo quita`() = runBlocking {
        val h = unido()
        m.sinRed = true
        m.reloj.ahora = Instant.parse("2026-11-10T07:00:00Z")
        h.libros.marca(NADA, LibroEstado.PENDIENTE)
        assertEquals(listOf(MOLINO, SUCESOS), h.libros.leyendo)
        h.libros.lee(NADA, "epubcfi(/6/2)", .01, null)
        assertEquals(listOf(NADA, MOLINO, SUCESOS), h.libros.leyendo)
        h.libros.marca(NADA, LibroEstado.LEIDO)
        h.libros.lee(NADA, "epubcfi(/6/4)", .02, null) // repasar no quita el «leído»
        assertEquals(listOf(MOLINO, SUCESOS), h.libros.leyendo)
        m.sinRed = false
        assertTrue(h.vaciaCola())
        assertEquals(LibroEstado.LEIDO, b.uno(NADA).estado)
        assertEquals(LibroEstado.LEIDO, h.libros.uno(NADA).estado)
        assertTrue(h.libros.rechazadas.value.isEmpty())
    }

    @Test fun `uno marcado leyendo sin abrir tambien esta a medias`() {
        val inicio = json.decodeFromString(LibrosInicio.serializer(), fixture("libros/library.get"))
        val sinAbrir = Libro("x", "Sin abrir", estado = LibroEstado.LEYENDO)
        val lista = LibrosLista(listOf(sinAbrir, Libro("y", "Pendiente"), inicio.leyendo[0]))
        assertEquals(listOf(MOLINO, SUCESOS, "x"), aMedias(inicio, lista).map { it.id }) // el que no cabía, al final y una vez
        assertEquals(listOf("x"), aMedias(null, LibrosLista(listOf(sinAbrir))).map { it.id })
        assertTrue(aMedias(null, null).isEmpty())
    }

    @Test fun `si el libro ya no esta, se quita y no se repite`() = runBlocking {
        val h = unido()
        synchronized(b) { b.libros.removeAll { it.id == MOLINO } }
        h.libros.marca(MOLINO, LibroEstado.LEIDO)
        assertEquals(0, h.pendientes.value)
        assertEquals(listOf(SUCESOS), h.libros.leyendo)
        assertTrue(h.libros.biblioteca.estado.value.valor!!.libros.none { it.id == MOLINO })
        assertFalse(h.libros.fichas[MOLINO].refresca())
        assertEquals(Fallo.NoEsta, h.libros.fichas[MOLINO].estado.value.fallo)
    }

    @Test fun `lo que rechaza el servidor se queda a la vista y no se pierde el sitio`() = runBlocking {
        val h = unido()
        m.reloj.ahora = Instant.parse("2026-11-10T07:00:00Z")
        val normal = s.responde.getValue("libros/progress.save")
        s.responde["libros/progress.save"] = { mal(400, "invalid_input", "El sitio del libro tiene que ser un EPUB CFI.") }
        h.libros.lee(MOLINO, PAGINA, .5, null)
        assertEquals("El sitio del libro tiene que ser un EPUB CFI.", h.libros.rechazadas.value.single().motivo)
        assertEquals(PAGINA, h.libros.libro(MOLINO)!!.sitio!!.lugar)
        s.responde["libros/progress.save"] = normal
        pasa(60)
        h.libros.lee(MOLINO, "epubcfi(/6/10)", .6, null) // la siguiente página lo deja atrás
        assertTrue(h.libros.rechazadas.value.isEmpty())
        assertEquals("epubcfi(/6/10)", b.uno(MOLINO).sitio!!.lugar)
    }

    @Test fun `bajado se lee sin red, y se va con el libro o con la cuenta`() = runBlocking {
        val h = unido()
        val datos = ByteArray(200_000) { (it % 251).toByte() }
        sirve(MOLINO, datos)
        sirve(NADA, datos)
        h.libros.biblioteca.refresca()
        assertTrue(h.libros.baja(h.libros.uno(MOLINO)) && h.libros.baja(h.libros.uno(NADA)))
        assertTrue(h.libros.bajando.value.isEmpty())
        m.sinRed = true
        val otra = m.otraVez()
        assertArrayEquals(datos, otra.libros.abre(MOLINO)!!.flujo().use { it.readBytes() })
        assertTrue(otra.libros.enElMovil(MOLINO, otra.ficheros.guardados.value)!!.completo)
        assertEquals("De qué va", otra.libros.fichas[MOLINO].loGuardado()!!.libro.sinopsis)
        // Se deja de compartir: al volver a ver la biblioteca, aquí tampoco queda.
        m.sinRed = false
        synchronized(b) { b.libros.removeAll { it.id == MOLINO } }
        assertTrue(otra.libros.biblioteca.refresca())
        assertNull(otra.libros.abre(MOLINO))
        assertEquals(1, m.carpeta!!.listFiles()!!.size)
        s.responde["hub/device.unlink"] = { bien("{}") }
        otra.desvincula()
        assertTrue(m.carpeta!!.listFiles().isNullOrEmpty() && m.almacen.ficheros.isEmpty())
        assertNull(otra.libros.biblioteca.estado.value.valor)
    }

    @Test fun `una descarga que falla lo dice, sigue, y se puede parar`() = runBlocking {
        val h = unido()
        val datos = ByteArray(300_000)
        sirve(MOLINO, datos)
        h.libros.biblioteca.refresca()
        m.sinRed = true
        assertFalse(h.libros.baja(h.libros.uno(MOLINO)))
        assertEquals(mapOf(MOLINO to Fallo.SinRed), h.libros.bajando.value)
        m.sinRed = false
        h.libros.sigueBajando()
        assertTrue(h.libros.bajando.value.isEmpty())
        h.libros.quitaDelMovil(MOLINO)
        assertNull(h.libros.abre(MOLINO))
        // Parada a medias: no es un fallo que enseñar.
        val llega = CountDownLatch(1)
        val sigue = CountDownLatch(1)
        val normal = s.responde.getValue("libros/file/book/$MOLINO")
        s.responde["libros/file/book/$MOLINO"] = { p -> normal(p).also { llega.countDown(); sigue.await() } }
        withContext(Dispatchers.IO) {
            val j = async { h.libros.baja(h.libros.uno(MOLINO)) }
            llega.await()
            h.libros.quitaDelMovil(MOLINO)
            sigue.countDown()
            assertFalse(j.await())
        }
        assertTrue(h.libros.bajando.value.isEmpty() && h.ficheros.guardados.value.isEmpty())
    }

    @Test fun `los ajustes y el aparato aguantan cerrar la app, y no salen de la cuenta`() = runBlocking {
        val h = unido()
        h.libros.ajusta(LibrosAjustes("sepia", 130))
        val a = h.libros.aparato()
        val otra = m.otraVez()
        assertEquals(LibrosAjustes("sepia", 130), otra.libros.ajustes())
        assertEquals(a, otra.libros.aparato())
        otra.desvincula()
        assertEquals(LibrosAjustes(), m.unido().libros.ajustes())
        assertNotEquals(a, m.otraVez().libros.aparato())
    }

    @Test fun `un servidor anterior se dice`() = runBlocking {
        val h = m.unido()
        listOf("library.get", "book.list").forEach { s.responde["libros/$it"] = { mal(404, "not_found") } }
        assertFalse(h.libros.inicio.refresca())
        assertEquals(Fallo.ServidorAnterior, h.libros.inicio.estado.value.fallo)
    }

    @Test fun `se busca sin tildes y se ordena`() {
        val todos = b.libros.toList()
        assertEquals(listOf(SUCESOS), todos.busca("relacion larguisimos", LibrosOrden.RECIENTES).map { it.id })
        assertEquals(listOf(MOLINO), todos.busca("MOLINOS", LibrosOrden.TITULO).map { it.id })
        assertEquals(listOf(MOLINO, SUCESOS, NADA), todos.busca(" ", LibrosOrden.TITULO).map { it.id })
        assertEquals(listOf(MOLINO, SUCESOS, NADA), todos.busca("", LibrosOrden.AUTOR).map { it.id })
    }

    // ---- Cómics y PDF ----

    private suspend fun zip(vararg hay: Pair<String, ByteArray>, delante: ByteArray = ByteArray(0)): Fichero {
        val o = ByteArrayOutputStream()
        o.write(delante)
        val dentro = ByteArrayOutputStream()
        ZipOutputStream(dentro).use { z ->
            hay.forEachIndexed { i, (nombre, datos) ->
                z.putNextEntry(ZipEntry(nombre).apply {
                    if (i % 2 == 0) {
                        method = ZipEntry.STORED
                        size = datos.size.toLong()
                        crc = CRC32().apply { update(datos) }.value
                    }
                })
                z.write(datos)
                z.closeEntry()
            }
            z.setComment("hecho para probar")
        }
        o.write(dentro.toByteArray())
        val h = unido()
        sirve(NADA, o.toByteArray())
        assertTrue(h.libros.baja(b.uno(NADA)))
        return h.libros.abre(NADA)!!
    }

    /** Lo que hace `numeric` con nombres como estos. */
    private val porNumero = Comparator<String> { x, y -> compareValuesBy(x, y, { it.substringBefore('/', "") }, { Regex("\\d+").find(it)?.value?.toInt() ?: 0 }) }

    @Test fun `un comic tiene las paginas que cuenta la web`() = runBlocking {
        val c = LibroComic(zip("c/10.jpg" to ByteArray(600) { 10 }, "c/2.png" to ByteArray(100_000) { 2 }, "c/1.JPG" to ByteArray(9), "c/leeme.txt" to ByteArray(5), "c/" + "3.jpeg" to ByteArray(400) { 3 }, delante = ByteArray(77)), porNumero)
        assertEquals(3, c.paginas)
        assertEquals(listOf(2, 3, 10), (0..2).map { c.pagina(it)[0].toInt() })
        assertEquals(100_000, c.pagina(0).size)
        assertEquals(listOf(100_000 / 101_000.0, 100_400 / 101_000.0, 1.0), (0..2).map(c::parte))
        assertEquals(listOf(0, 1, 2), (0..2).map { c.paginaEn(c.parte(it)) })
    }

    @Test fun `un zip roto falla y no se cae`() = runBlocking {
        assertTrue(runCatching { LibroComic(zip("a.txt" to ByteArray(3)), porNumero) }.exceptionOrNull() is IOException)
        sirve(NADA, ByteArray(500) { 7 })
        val h = m.otraVez()
        h.libros.biblioteca.refresca()
        h.libros.baja(b.uno(NADA))
        assertTrue(runCatching { LibroComic(h.libros.abre(NADA)!!, porNumero) }.exceptionOrNull() is IOException)
    }

    @Test fun `un comic con un indice desmesurado no se abre`() = runBlocking {
        val hay = Array(20_001) { "$it.jpg" to ByteArray(0) }
        assertTrue(runCatching { LibroComic(zip(*hay), porNumero) }.exceptionOrNull() is IOException)
    }

    @Test fun `las paginas se escriben como en la web`() {
        assertEquals("epubcfi(/6/2)", lugarDePagina(0))
        assertEquals("epubcfi(/6/20)", lugarDePagina(9))
        assertEquals(9, paginaDe("epubcfi(/6/20)", 10))
        assertEquals(3, paginaDe("epubcfi(/6/8!/4/2/6,/1:0,/3:120)", 10))
        assertNull(paginaDe("epubcfi(/6/22)", 10))
        assertNull(paginaDe("epubcfi(/6/0)", 10))
        assertNull(paginaDe("epubcfi(/6/99999999999999)", 10))
    }
}
