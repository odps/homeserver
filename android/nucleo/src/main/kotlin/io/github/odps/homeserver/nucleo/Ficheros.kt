package io.github.odps.homeserver.nucleo

import java.io.File
import java.io.IOException
import java.io.InputStream
import java.io.RandomAccessFile
import java.nio.ByteBuffer
import java.security.MessageDigest
import java.security.SecureRandom
import java.time.Duration
import java.util.Base64
import java.util.UUID
import java.util.concurrent.ConcurrentHashMap
import javax.crypto.Cipher
import javax.crypto.spec.GCMParameterSpec
import javax.crypto.spec.SecretKeySpec
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import kotlinx.coroutines.withContext
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.JsonObjectBuilder
import kotlinx.serialization.json.buildJsonObject

private const val INDICE = "ficheros"
private const val TROZO = 64 * 1024 // lo que se descifra de una vez
private const val IV = 12
private const val SELLO = 16
private const val FILA = IV + TROZO + SELLO
private const val AES = "AES/GCM/NoPadding"
private const val HUECO_LIBRE = 100L shl 20 // lo que se le deja al móvil
private const val EN_MEMORIA = 32L shl 20

/** Cómo va un fichero del móvil. */
@Serializable
data class EnElMovil(
    /** Lo que hay ya, en bytes. */
    val hay: Long = 0,
    val total: Long? = null,
    val completo: Boolean = false,
)

@Serializable
private data class Ficha(
    val en: String,
    val grupo: String,
    val version: String = "",
    val etag: String? = null,
    val va: EnElMovil = EnElMovil(),
    val usado: Long = 0,
)

@Serializable
private class Indice(val clave: String, val fichas: Map<String, Ficha>)

/**
 * Los ficheros grandes del servidor, cifrados en el móvil. Van en trozos de 64 KB, cada uno con su
 * AES-GCM: se puede leer del medio sin descifrar lo demás, y seguir una descarga cortada. La clave
 * está en el [Almacen], que la cifra con la del Keystore, y se va con él al desvincular.
 *
 * [ruta]: «libros/file/book/<id>», lo que cuelga de /api/v1.
 */
class Ficheros internal constructor(private val casa: Homeserver, private val carpeta: File?) {
    private val candado = Any() // de lo que sigue; con él cogido no se habla con la red
    private var clave: SecretKeySpec? = null
    private var fichas = LinkedHashMap<String, Ficha>()
    @Volatile private var vuelta = 0 // cambia al desvincular
    private val porRuta = ConcurrentHashMap<String, Mutex>()

    private val visto = MutableStateFlow(emptyMap<String, EnElMovil>())

    /** Por su ruta, también los que van a medias. Está vacío hasta [carga] o la primera descarga. */
    val guardados: StateFlow<Map<String, EnElMovil>> = visto.asStateFlow()

    suspend fun carga() = withContext(Dispatchers.IO) { synchronized(candado) { lee() } }

    /** El que ya está entero, o null. */
    suspend fun abre(ruta: String): Fichero? = withContext(Dispatchers.IO) {
        synchronized(candado) {
            lee()
            val f = fichas[ruta]?.takeIf { it.va.completo } ?: return@withContext null
            fichas[ruta] = f.copy(usado = casa.reloj.millis())
            Fichero(sitio(f), clave!!, f.va.hay)
        }
    }

    /**
     * Lo baja, o sigue donde se quedó; si ya está con esa [version], ni lo pide. [sha256]: la huella
     * que ha de tener. [tope]: lo que pueden ocupar los de su [grupo]; se van los que hace más que no se
     * abren. Sin él, solo se borran con [quita]. Cuánto va, en [guardados].
     */
    suspend fun baja(ruta: String, grupo: String, version: String = "", sha256: String? = null, tope: Long? = null): Result<Fichero> = intenta {
        porRuta.getOrPut(ruta) { Mutex() }.withLock {
            casa.vinculo.value ?: throw desvinculado()
            withContext(Dispatchers.IO) {
                val de = vuelta
                val antes = synchronized(candado) {
                    lee()
                    fichas[ruta]?.takeIf { it.version == version } ?: Ficha(UUID.randomUUID().toString(), grupo, version).also { nueva ->
                        fichas.put(ruta, nueva)?.let { sitio(it).delete() }
                    }
                }
                if (!antes.va.completo) trae(ruta, antes, de, sha256)
                synchronized(candado) { if (tope != null && de == vuelta) recorta(grupo, tope, menos = ruta) }
                abre(ruta) ?: throw desvinculado()
            }
        }
    }

    private suspend fun trae(ruta: String, f: Ficha, de: Int, sha256: String?) {
        // Solo cuentan los trozos enteros: el último pudo quedarse a medias.
        val hay = if (f.etag == null) 0 else minOf(f.va.hay, sitio(f).length() / FILA * TROZO)
        val cabeceras = if (hay > 0) mapOf("Range" to "bytes=$hay-", "If-Range" to f.etag!!) else emptyMap()
        casa.sesion.fichero(ruta, cabeceras) { r ->
            if (r.code == 416) {
                apunta(ruta, f.copy(va = EnElMovil(), etag = null), de, alDisco = true)
                throw Averia(Fallo.ServidorCaido, 416, "otro_trozo")
            }
            if (r.code != 200 && r.code != 206) throw noEsFichero(r)
            val desde = if (r.code == 206) hay else 0
            val largo = r.body.contentLength().takeIf { it >= 0 }
            carpeta!!.mkdirs() // de una que no existe no se sabe el sitio que hay
            if (largo != null && carpeta.usableSpace < largo + HUECO_LIBRE) {
                throw Averia(Fallo.Rechazado("No hay sitio en el móvil para este fichero."), codigo = "sin_sitio")
            }
            var va = f.copy(etag = r.header("ETag")?.takeIf { !it.startsWith("W/") }, va = EnElMovil(desde, largo?.let { it + desde }))
            apunta(ruta, va, de, alDisco = true)
            val fichero = sitio(f)
            try {
                RandomAccessFile(fichero, "rw").use { s ->
                    s.setLength(desde / TROZO * FILA)
                    s.seek(s.length())
                    val trozo = ByteArray(TROZO)
                    var visto = desde
                    while (true) {
                        val n = r.body.byteStream().llena(trozo)
                        if (n > 0) s.write(cifra(f.en, va.va.hay / TROZO, trozo, n))
                        va = va.copy(va = va.va.copy(hay = va.va.hay + n))
                        if (de != vuelta) throw desvinculado()
                        if (n < TROZO) break
                        if (va.va.hay - visto >= 1L shl 20) {
                            visto = va.va.hay
                            apunta(ruta, va, de, alDisco = visto % (16L shl 20) == 0L)
                        }
                    }
                }
            } catch (e: IOException) {
                apunta(ruta, va, de, alDisco = true)
                throw e
            } finally {
                if (de != vuelta) fichero.delete()
            }
            if (va.va.total != null && va.va.total != va.va.hay) throw IOException("cortado")
            if (sha256 != null && !Fichero(fichero, clave!!, va.va.hay).huella().equals(sha256, ignoreCase = true)) {
                synchronized(candado) { if (de == vuelta) borra(listOf(ruta)) }
                throw Averia(Fallo.Rechazado("El fichero ha llegado mal. Bájalo otra vez."), codigo = "huella")
            }
            apunta(ruta, va.copy(va = EnElMovil(va.va.hay, va.va.hay, completo = true), usado = casa.reloj.millis()), de, alDisco = true)
        }
    }

    /** Uno que no se guarda: en memoria, 32 MB como mucho. */
    suspend fun enMemoria(ruta: String): Result<ByteArray> = intenta { casa.sesion.fichero(ruta, lee = ::entero) }

    /** Lo que contesta un fichero en vez de JSON, como el PDF de Dossier. [op]: «dossier/application.pdf». */
    internal suspend fun deOperacion(op: String, plazo: Duration, cuerpo: JsonObjectBuilder.() -> Unit): ByteArray =
        casa.sesion.fichero(op, cuerpo = buildJsonObject(cuerpo).enCuerpo(), plazo = plazo, lee = ::entero)

    private fun entero(r: okhttp3.Response): ByteArray {
        if (r.code != 200) throw noEsFichero(r)
        if (r.body.source().request(EN_MEMORIA + 1)) throw Averia(Fallo.Rechazado("Es demasiado grande para abrirlo aquí."), codigo = "grande")
        return r.body.bytes()
    }

    private fun noEsFichero(r: okhttp3.Response): Averia = try {
        lee(r)
        Averia(Fallo.ServidorCaido, r.code, "no_es_fichero")
    } catch (a: Averia) {
        if (a.estado == 404 && a.definitiva) Averia(Fallo.NoEsta, 404, a.codigo, definitiva = true) else a
    }

    suspend fun quita(ruta: String) = quita { it == ruta }

    /** Todos los que cumplan [cual], por su ruta. */
    suspend fun quita(cual: (String) -> Boolean) = withContext(Dispatchers.IO) {
        synchronized(candado) {
            lee()
            borra(fichas.keys.filter(cual))
        }
    }

    // ---- Con el candado ----

    private fun lee() {
        if (clave != null || carpeta == null) return
        val i = casa.almacen.lee(INDICE)?.let { runCatching { json.decodeFromString(Indice.serializer(), it.decodeToString()) }.getOrNull() }
        clave = SecretKeySpec(i?.let { Base64.getDecoder().decode(it.clave) } ?: ByteArray(32).also { SecureRandom().nextBytes(it) }, "AES")
        fichas = LinkedHashMap(i?.fichas.orEmpty())
        val suyos = fichas.values.mapTo(HashSet()) { it.en }
        carpeta.listFiles()?.forEach { if (it.name !in suyos) it.delete() }
        visto.value = fichas.mapValues { it.value.va }
        if (i == null) escribe()
    }

    private fun apunta(ruta: String, f: Ficha, de: Int, alDisco: Boolean) = synchronized(candado) {
        // Lo han quitado mientras bajaba, o ya no hay cuenta.
        if (de != vuelta || fichas[ruta]?.en != f.en) throw Averia(Fallo.Rechazado("Se ha quitado mientras se bajaba."), codigo = "quitado")
        fichas[ruta] = f
        visto.value = fichas.mapValues { it.value.va }
        if (alDisco) escribe()
    }

    private fun escribe() = enDisco {
        casa.almacen.guarda(INDICE, json.encodeToString(Indice.serializer(), Indice(Base64.getEncoder().encodeToString(clave!!.encoded), fichas)).toByteArray())
    }

    private fun borra(rutas: List<String>) {
        if (rutas.isEmpty()) return
        rutas.forEach { r -> fichas.remove(r)?.let { sitio(it).delete() } }
        visto.value = fichas.mapValues { it.value.va }
        escribe()
    }

    private fun recorta(grupo: String, tope: Long, menos: String) {
        val suyos = fichas.filter { it.value.grupo == grupo }.entries.sortedByDescending { if (it.key == menos) Long.MAX_VALUE else it.value.usado }
        var van = 0L
        borra(suyos.filter { (_, f) -> (van + f.va.hay > tope && van > 0).also { fuera -> if (!fuera) van += f.va.hay } }.map { it.key })
    }

    internal fun olvida() = synchronized(candado) {
        vuelta++
        fichas = LinkedHashMap()
        clave = null
        visto.value = emptyMap()
        carpeta?.deleteRecursively()
        Unit
    }

    private fun sitio(f: Ficha) = File(carpeta ?: throw Averia(Fallo.Rechazado("Aquí no se guardan ficheros.")), f.en)

    private fun cifra(en: String, numero: Long, datos: ByteArray, n: Int): ByteArray = Cipher.getInstance(AES).run {
        val iv = ByteArray(IV).also { SecureRandom().nextBytes(it) }
        init(Cipher.ENCRYPT_MODE, clave ?: throw desvinculado(), GCMParameterSpec(SELLO * 8, iv))
        updateAAD(sitioDe(en, numero))
        iv + doFinal(datos, 0, n)
    }
}

/** Un trozo cambiado de sitio o de fichero no se descifra. */
private fun sitioDe(en: String, numero: Long) = "$en $numero".toByteArray()

private fun InputStream.llena(en: ByteArray): Int {
    var n = 0
    while (n < en.size) n += read(en, n, en.size - n).takeIf { it >= 0 } ?: break
    return n
}

/** Uno entero, ya en el móvil. Se puede leer de donde sea y desde cualquier hilo; hay que cerrarlo. */
class Fichero internal constructor(private val fichero: File, private val clave: SecretKeySpec, val tamano: Long) : AutoCloseable {
    private var abierto: RandomAccessFile? = null
    private val fila = ByteArray(FILA)
    private var claro = ByteArray(0)
    private var cual = -1L
    private val cifra = Cipher.getInstance(AES)

    /** Lee en [en] a partir de [desde]. Devuelve cuántos: menos de [cuantos] solo al final. */
    @Synchronized
    @Throws(IOException::class)
    fun lee(desde: Long, en: ByteArray, sitio: Int = 0, cuantos: Int = en.size): Int {
        var n = 0
        while (n < cuantos && desde + n < tamano) {
            descifra((desde + n) / TROZO)
            val a = ((desde + n) % TROZO).toInt()
            val van = minOf(cuantos - n, claro.size - a)
            if (van <= 0) throw IOException("el fichero está a medias")
            ByteBuffer.wrap(claro, a, van).get(en, sitio + n, van)
            n += van
        }
        return n
    }

    private fun descifra(numero: Long) {
        if (numero == cual) return
        val f = abierto ?: RandomAccessFile(fichero, "r").also { abierto = it }
        f.seek(numero * FILA)
        var n = 0
        while (n < FILA) n += f.read(fila, n, FILA - n).takeIf { it > 0 } ?: break
        claro = try {
            cifra.init(Cipher.DECRYPT_MODE, clave, GCMParameterSpec(SELLO * 8, fila, 0, IV))
            cifra.updateAAD(sitioDe(fichero.name, numero))
            cifra.doFinal(fila, IV, n - IV)
        } catch (e: Exception) {
            throw IOException("el fichero no se entiende", e)
        }
        cual = numero
    }

    /** Entero, desde el principio. Cerrarlo cierra el fichero. */
    fun flujo(): InputStream = object : InputStream() {
        private var va = 0L
        override fun read(): Int = ByteArray(1).let { if (read(it, 0, 1) < 0) -1 else it[0].toInt() and 0xff }
        override fun read(b: ByteArray, off: Int, len: Int): Int {
            if (len == 0) return 0
            val n = lee(va, b, off, len)
            va += n
            return if (n == 0) -1 else n
        }

        override fun available() = minOf(tamano - va, Int.MAX_VALUE.toLong()).toInt()
        override fun close() = this@Fichero.close()
    }

    internal fun huella(): String = flujo().use { s ->
        val m = MessageDigest.getInstance("SHA-256")
        val b = ByteArray(TROZO)
        while (true) m.update(b, 0, s.read(b).takeIf { it > 0 } ?: break)
        m.digest().joinToString("") { "%02x".format(it) }
    }

    @Synchronized
    override fun close() {
        abierto?.close()
        abierto = null
    }
}
