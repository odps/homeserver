package io.github.odps.homeserver.nucleo

import java.io.IOException
import java.net.NoRouteToHostException
import java.net.UnknownHostException
import java.time.Duration
import java.util.concurrent.ConcurrentHashMap
import kotlin.coroutines.resume
import kotlin.coroutines.resumeWithException
import kotlinx.coroutines.suspendCancellableCoroutine
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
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
) : Exception("$estado $codigo")

internal fun desvinculado() = Averia(Fallo.Desvinculado)

@Serializable
private class SobreError(val error: DetalleError)

@Serializable
private class DetalleError(val code: String = "", val message: String = "")

private val tipoJSON = "application/json".toMediaType()
private const val MAX_RESPUESTA = 4L shl 20
private const val MAX_MENSAJE = 300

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
        val con = plazo?.let { p -> conPlazo.getOrPut(p) { servidor.newBuilder().callTimeout(p).readTimeout(p).build() } } ?: servidor
        return con.newCall(r.build()).contesta { suya -> suya.headers.getDate("Date")?.let { adelanta = it.time - suya.receivedResponseAtMillis } }
    }

    suspend fun baja(url: String): String = fuera.newCall(Request.Builder().url(url).build()).contesta(soloJSON = false)
}

internal fun JsonObject.enCuerpo(): RequestBody = toString().toByteArray().toRequestBody(tipoJSON)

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

private fun lee(r: Response, soloJSON: Boolean): String {
    val esJSON = r.body.contentType()?.let { it.type == "application" && it.subtype == "json" } == true
    val fuente = r.body.source()
    if (fuente.request(MAX_RESPUESTA + 1)) throw Averia(Fallo.ServidorCaido, r.code, "respuesta_enorme")
    val cuerpo = fuente.readUtf8()
    if (r.code == 200 && (esJSON || !soloJSON)) return cuerpo

    // Lo que no trae nuestra forma de error no lo ha dicho el servidor, sino algo de en medio
    // (un wifi con página de entrada, el túnel): no es un no.
    val e = if (esJSON) runCatching { json.decodeFromString(SobreError.serializer(), cuerpo).error }.getOrNull() else null
    throw when {
        r.code == 429 -> Averia(Fallo.Limite, r.code, e?.code.orEmpty())
        e == null || e.code.isEmpty() || r.code !in 400..499 || r.code == 401 || r.code == 408 ->
            Averia(Fallo.ServidorCaido, r.code, e?.code.orEmpty(), mensaje = e?.message.orEmpty().take(MAX_MENSAJE))
        else -> Averia(
            Fallo.Rechazado(e.message.take(MAX_MENSAJE).ifBlank { "Tu servidor no lo ha aceptado." }),
            r.code, e.code, definitiva = true,
        )
    }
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
