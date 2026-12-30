package io.github.odps.homeserver.nucleo

import java.io.IOException
import java.net.NoRouteToHostException
import java.net.UnknownHostException
import java.time.Duration
import java.util.concurrent.ConcurrentHashMap
import java.util.concurrent.atomic.AtomicInteger
import kotlin.coroutines.AbstractCoroutineContextElement
import kotlin.coroutines.CoroutineContext
import kotlin.coroutines.resume
import kotlin.coroutines.resumeWithException
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.NonCancellable
import kotlinx.coroutines.currentCoroutineContext
import kotlinx.coroutines.suspendCancellableCoroutine
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import kotlinx.coroutines.withContext
import kotlinx.serialization.KSerializer
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.JsonObject
import okhttp3.Call
import okhttp3.Callback
import okhttp3.MediaType.Companion.toMediaType
import okhttp3.OkHttpClient
import okhttp3.Request
import okhttp3.RequestBody
import okhttp3.RequestBody.Companion.toRequestBody
import okhttp3.Response
import okio.BufferedSink

/**
 * Lo que sale mal al hablar con el servidor. [definitiva]: repetirlo daría lo mismo. Sin
 * dirección ni cuerpo: podría acabar en un log.
 */
internal class Averia(
    val fallo: Fallo,
    val estado: Int = 0,
    val codigo: String = "",
    val definitiva: Boolean = false,
    /** Lo que ha dicho el servidor, si no va ya en [fallo]. */
    val mensaje: String = "",
    /** El campo que no vale. */
    val campo: String? = null,
    /** En un conflicto, lo que hay ahora. */
    val actual: JsonObject? = null,
    /** En un 429, lo que pide que se espere (Retry-After), en milisegundos. */
    val espera: Long? = null,
) : Exception("$estado $codigo")

internal fun desvinculado() = Averia(Fallo.Desvinculado)

@Serializable
private class SobreError(val error: DetalleError)

@Serializable
private class DetalleError(val code: String = "", val message: String = "", val field: String? = null, val details: JsonObject? = null)

private val tipoJSON = "application/json".toMediaType()
private const val MAX_RESPUESTA = 4L shl 20
private const val MAX_MENSAJE = 300

/**
 * En el contexto de una lectura: su petición lleva el [etag] de la última vez, y si no ha cambiado falla con un 304.
 * Solo sirve para la que es una petición: con varias, que la primera siga igual no dice nada de las demás.
 */
internal class SiHaCambiado(val etag: String?) : AbstractCoroutineContextElement(SiHaCambiado) {
    companion object Key : CoroutineContext.Key<SiHaCambiado>

    @Volatile var nuevo: String? = null
    val peticiones = AtomicInteger()
}

private const val ESPERA = 3_000L // si un 429 no dice cuánto
internal const val MAX_ESPERA = 60_000L // el servidor cuenta por minutos
private const val MAX_ESPERAS = 3

/** Cuánto esperar tras un 429 cuando ya se ha esperado [van] veces: lo que pida el servidor, y el doble cada vez. */
internal fun esperaTras(van: Int, pide: Long?): Long = (pide ?: ESPERA) shl minOf(van, MAX_ESPERAS)

/**
 * En el contexto de una lectura: si el servidor dice que son demasiadas peticiones, se repite sola unas pocas veces.
 * Una escritura, nunca: esa espera en la cola, con su clave ([Homeserver.vaciaCola]).
 */
internal class Paciencia(private val duerme: suspend (Long) -> Unit) : AbstractCoroutineContextElement(Paciencia) {
    companion object Key : CoroutineContext.Key<Paciencia>

    private val van = AtomicInteger()

    /** false: ya no se espera más, o pide demasiado. */
    suspend fun espera(a: Averia): Boolean {
        val n = van.getAndIncrement()
        val rato = esperaTras(n, a.espera)
        if (n >= MAX_ESPERAS || rato > MAX_ESPERA) return false
        duerme(rato)
        return true
    }
}

internal class Red(http: OkHttpClient) {
    // Sin seguir redirecciones: el token no se le enseña a nadie más.
    private val servidor = http.newBuilder()
        .followRedirects(false).followSslRedirects(false)
        .callTimeout(Duration.ofSeconds(30))
        .build()

    // Con otro plazo, y con los mismos hilos y conexiones.
    private val conPlazo = ConcurrentHashMap<Duration, OkHttpClient>()

    /** Lo que va por delante el reloj del servidor, en milisegundos. El de un móvil puede ir mal. */
    @Volatile var adelanta = 0L
        private set

    // Un fichero grande tarda lo que tarde: lo que no puede es quedarse parado.
    private val ficheros = servidor.newBuilder().callTimeout(Duration.ZERO).readTimeout(Duration.ofSeconds(30)).build()

    // GitHub sí redirige a donde guarda los ficheros. Aquí no viaja nada nuestro.
    private val fuera = http.newBuilder().followSslRedirects(false).callTimeout(Duration.ofSeconds(30)).build()

    /** [op] es «app/operación». [clave] es la Idempotency-Key, que piden las escrituras. */
    suspend fun pide(base: String, op: String, cuerpo: JsonObject, token: String? = null, clave: String? = null): String =
        manda(base, op, cuerpo.enCuerpo(), token, clave)

    /** [plazo]: para lo que tarda más de lo normal en contestar. */
    suspend fun manda(base: String, op: String, cuerpo: RequestBody, token: String?, clave: String?, plazo: Duration? = null): String {
        val r = Request.Builder().url("$base/api/v1/$op").post(cuerpo)
        token?.let { r.header("Authorization", "Bearer $it") }
        clave?.let { r.header("Idempotency-Key", it) }
        val si = currentCoroutineContext()[SiHaCambiado]?.takeIf { token != null }
        if (si?.peticiones?.incrementAndGet() == 1) si.etag?.let { r.header("If-None-Match", it) }
        val con = plazo?.let { p -> conPlazo.getOrPut(p) { servidor.newBuilder().callTimeout(p).readTimeout(p).build() } } ?: servidor
        return con.newCall(r.build()).contesta { suya ->
            suya.headers.getDate("Date")?.let { adelanta = it.time - suya.receivedResponseAtMillis }
            si?.nuevo = suya.header("ETag")
        }
    }

    /**
     * Un fichero: [ruta] cuelga de /api/v1. [lee] recibe la respuesta según llega, en otro hilo, y si
     * se cancela, esto no vuelve hasta que ha acabado: nadie más escribe en el mismo sitio.
     * [cuerpo]: con él es un POST, para lo que el servidor hace en ese momento.
     */
    suspend fun <R> fichero(base: String, ruta: String, token: String, cabeceras: Map<String, String>, cuerpo: RequestBody?, plazo: Duration?, lee: (Response) -> R): R {
        val r = Request.Builder().url("$base/api/v1/$ruta").header("Authorization", "Bearer $token").header("Accept-Encoding", "identity")
        cabeceras.forEach { (k, v) -> r.header(k, v) }
        cuerpo?.let { r.post(it) }
        val con = plazo?.let { ficheros.newBuilder().callTimeout(it).readTimeout(it).build() } ?: ficheros
        val c = con.newCall(r.build())
        val sale = CompletableDeferred<R>()
        c.enqueue(object : Callback {
            override fun onFailure(call: Call, e: IOException) {
                sale.completeExceptionally(sinRespuesta(e))
            }

            override fun onResponse(call: Call, response: Response) {
                try {
                    sale.complete(response.use(lee))
                } catch (e: IOException) {
                    sale.completeExceptionally(sinRespuesta(e))
                } catch (e: Exception) {
                    sale.completeExceptionally(e)
                }
            }
        })
        try {
            return sale.await()
        } catch (e: CancellationException) {
            c.cancel()
            withContext(NonCancellable) { sale.join() }
            throw e
        }
    }

    suspend fun baja(url: String): String = fuera.newCall(Request.Builder().url(url).build()).contesta(soloJSON = false)
}

internal fun JsonObject.enCuerpo(): RequestBody = toString().toByteArray().toRequestBody(tipoJSON)

/** Avisa cuando empieza a salir: antes de eso, el servidor no ha podido hacer nada. */
internal class QueAvisa(private val este: RequestBody, private val alSalir: () -> Unit) : RequestBody() {
    override fun contentType() = este.contentType()
    override fun contentLength() = este.contentLength()
    override fun writeTo(sink: BufferedSink) {
        alSalir()
        este.writeTo(sink)
    }
}

internal fun <T> entiende(forma: KSerializer<T>, texto: String): T =
    try {
        json.decodeFromString(forma, texto)
    } catch (_: IllegalArgumentException) { // la de kotlinx cita el texto: no se deja pasar
        throw Averia(Fallo.ServidorCaido, codigo = "respuesta_ilegible")
    }

private suspend fun Call.contesta(soloJSON: Boolean = true, mira: (Response) -> Unit = {}): String = suspendCancellableCoroutine { c ->
    c.invokeOnCancellation { cancel() }
    enqueue(object : Callback {
        override fun onFailure(call: Call, e: IOException) = c.resumeWithException(sinRespuesta(e))
        override fun onResponse(call: Call, response: Response) {
            try {
                mira(response)
                c.resume(response.use { lee(it, soloJSON) })
            } catch (e: IOException) {
                c.resumeWithException(sinRespuesta(e))
            } catch (e: Averia) {
                c.resumeWithException(e)
            }
        }
    })
}

private fun sinRespuesta(e: IOException): Averia {
    val sinRed = generateSequence<Throwable>(e) { it.cause }.take(5).any {
        it is UnknownHostException || it is NoRouteToHostException ||
            it.message?.let { m -> "ENETUNREACH" in m || "Network is unreachable" in m } == true
    }
    return Averia(if (sinRed) Fallo.SinRed else Fallo.ServidorCaido, codigo = "sin_respuesta")
}

internal fun lee(r: Response, soloJSON: Boolean = true): String {
    val esJSON = r.body.contentType()?.let { it.type == "application" && it.subtype == "json" } == true
    val fuente = r.body.source()
    if (fuente.request(MAX_RESPUESTA + 1)) throw Averia(Fallo.ServidorCaido, r.code, "respuesta_enorme")
    val cuerpo = fuente.readUtf8()
    if (r.code == 200 && (esJSON || !soloJSON)) return cuerpo

    // Lo que no trae nuestra forma de error no lo ha dicho el servidor, sino algo de en medio
    // (un wifi con página de entrada, el túnel): no es un no.
    val e = if (esJSON) runCatching { json.decodeFromString(SobreError.serializer(), cuerpo).error }.getOrNull() else null
    throw when {
        r.code == 429 -> Averia(Fallo.Limite, r.code, e?.code.orEmpty(), espera = r.pideEsperar())
        e == null || e.code.isEmpty() || r.code !in 400..499 || r.code == 401 || r.code == 408 ->
            Averia(Fallo.ServidorCaido, r.code, e?.code.orEmpty(), mensaje = e?.message.orEmpty().take(MAX_MENSAJE))
        else -> Averia(
            Fallo.Rechazado(e.message.take(MAX_MENSAJE).ifBlank { "Tu servidor no lo ha aceptado." }),
            r.code, e.code, definitiva = true, campo = e.field, actual = e.details?.get("current") as? JsonObject,
        )
    }
}

/** Retry-After: segundos o una fecha, según el reloj de quien contesta. */
private fun Response.pideEsperar(): Long? {
    val s = header("Retry-After")?.trim() ?: return null
    val ms = s.toLongOrNull()?.coerceIn(0, 86_400)?.times(1_000)
        ?: headers.getDate("Retry-After")?.let { it.time - (headers.getDate("Date")?.time ?: receivedResponseAtMillis) }
    return ms?.takeIf { it > 0 }
}

/**
 * De uno en uno. A cada uno se le dice si otro ha acabado mientras esperaba: con el servidor
 * colgado, diez en fila serían diez esperas para lo mismo.
 */
internal class Turno {
    private val candado = Mutex()

    @Volatile private var vueltas = 0

    suspend fun <R> toma(bloque: suspend (acabaOtro: Boolean) -> R): R {
        val antes = vueltas
        return candado.withLock {
            try {
                bloque(vueltas != antes)
            } finally {
                vueltas++
            }
        }
    }
}
