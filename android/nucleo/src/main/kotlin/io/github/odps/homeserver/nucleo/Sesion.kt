package io.github.odps.homeserver.nucleo

import java.time.Clock
import java.time.Duration
import java.time.Instant
import java.util.Base64
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.withContext
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put
import okhttp3.RequestBody

@Serializable
private class Reto(val challenge: String)

@Serializable
private class Permiso(@SerialName("access_token") val token: String, @SerialName("expires_in") val dura: Long)

private class Token(val de: Vinculo, val valor: String, val hasta: Instant)

private const val MARGEN = 60L // segundos: que no caduque por el camino

/** El único sitio que pide y renueva el token de acceso. Solo está en memoria. */
internal class Sesion(
    private val red: Red,
    private val clave: ClaveDispositivo,
    private val reloj: Clock,
    private val version: String,
    private val vinculo: StateFlow<Vinculo?>,
    /** El servidor dice que este dispositivo ya no vale. */
    private val revocado: suspend (Vinculo) -> Unit,
) {
    private val turno = Turno()

    /** Lo que va por delante el reloj del servidor. */
    val adelanta: Duration get() = Duration.ofMillis(red.adelanta)

    @Volatile private var token: Token? = null
    private var ultima: Averia? = null // la del último turno, si falló

    suspend fun pide(op: String, cuerpo: JsonObject, clave: String? = null): String = manda(op, cuerpo.enCuerpo(), clave)

    suspend fun manda(op: String, cuerpo: RequestBody, clave: String? = null, plazo: Duration? = null): String {
        val v = vinculo.value ?: throw desvinculado()
        val t = token(v, malo = null)
        try {
            return red.manda(v.servidor, op, cuerpo, t, clave, plazo)
        } catch (a: Averia) {
            // Un servidor que ha vuelto a una versión sin la app contesta «no existe» a todo:
            // con un 404 se mira antes si aún da retos. Si no, no es un no a esto.
            if (a.estado == 404) reto(v)
            if (a.estado != 401) throw a
        }
        return red.manda(v.servidor, op, cuerpo, token(v, malo = t), clave, plazo)
    }

    fun olvida() {
        token = null
    }

    private fun vigente(v: Vinculo, malo: String?): String? =
        token?.takeIf { it.de == v && it.valor != malo && reloj.instant() < it.hasta }?.valor

    private suspend fun token(v: Vinculo, malo: String?): String =
        vigente(v, malo) ?: turno.toma { acabaOtro ->
            vigente(v, malo)?.let { return@toma it }
            ultima?.takeIf { acabaOtro }?.let { throw it }
            ultima = null
            try {
                renueva(v)
            } catch (a: Averia) {
                ultima = a
                throw a
            }
        }

    private suspend fun renueva(v: Vinculo): String {
        var repetido = false
        while (true) {
            if (vinculo.value != v) throw desvinculado()
            val reto = reto(v)
            val firma = firma(clave, "homeserver/token\n${v.dispositivo}\n$reto")
            try {
                val p = entiende(Permiso.serializer(), aqui(v, "hub/device.token", buildJsonObject {
                    put("device_id", v.dispositivo)
                    put("challenge", reto)
                    put("signature", firma)
                    put("app_version", version)
                }))
                token = Token(v, p.token, reloj.instant().plusSeconds(p.dura - MARGEN))
                return p.token
            } catch (a: Averia) {
                when {
                    a.estado == 401 && a.codigo == "device_revoked" -> {
                        revocado(v)
                        throw desvinculado()
                    }
                    a.estado == 401 && a.codigo == "invalid_challenge" && !repetido -> repetido = true
                    // La firma no es la de este móvil: lo tiene que saber la persona, pero no borra nada.
                    a.estado == 401 && a.codigo == "unauthenticated" && a.mensaje.isNotBlank() ->
                        throw Averia(Fallo.Rechazado(a.mensaje), a.estado, a.codigo)
                    else -> throw a
                }
            }
        }
    }

    private suspend fun reto(v: Vinculo): String =
        entiende(Reto.serializer(), aqui(v, "hub/device.challenge", buildJsonObject { put("device_id", v.dispositivo) })).challenge

    /** Lo que se pide para entrar. Que falle nunca es un no a lo que se iba a hacer después: eso espera. */
    private suspend fun aqui(v: Vinculo, op: String, cuerpo: JsonObject): String =
        try {
            red.pide(v.servidor, op, cuerpo)
        } catch (a: Averia) {
            throw if (a.estado == 401) a else Averia(a.fallo.takeUnless { a.definitiva } ?: Fallo.ServidorCaido, codigo = a.codigo)
        }
}

/** Una clave que falla no borra nada: puede ser cosa de un momento, y solo el servidor revoca. */
internal suspend fun firma(clave: ClaveDispositivo, texto: String): String = withContext(Dispatchers.IO) {
    conClave { clave.firma(texto.toByteArray()).base64url() }
}

internal fun <R> conClave(hace: () -> R): R =
    try {
        hace()
    } catch (e: CancellationException) {
        throw e
    } catch (_: Exception) {
        throw Averia(Fallo.Rechazado("La clave de este móvil no responde. Si sigue pasando, desvincúlalo y únelo otra vez."), codigo = "clave")
    }

internal fun ByteArray.base64url(): String = Base64.getUrlEncoder().withoutPadding().encodeToString(this)
