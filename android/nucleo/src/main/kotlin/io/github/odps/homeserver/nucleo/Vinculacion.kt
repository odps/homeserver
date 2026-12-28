package io.github.odps.homeserver.nucleo

import java.net.URLDecoder
import java.security.MessageDigest
import java.security.SecureRandom
import java.time.Clock
import java.time.Duration
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put
import okhttp3.HttpUrl.Companion.toHttpUrl
import okhttp3.HttpUrl.Companion.toHttpUrlOrNull

private const val VUELTA = "io.github.odps.homeserver://vinculado?"
private const val FICHERO = "vinculando"
private val plazo = Duration.ofHours(1) // entrar, activar el código… El del servidor dura 60 s

/** Guardado: Android puede matar la app mientras la persona está en el navegador. */
@Serializable
private class Empezado(val servidor: String, val verifier: String, val state: String, val cuando: Long)

@Serializable
private class Unido(@SerialName("device_id") val dispositivo: String, val user: String, val name: String = "")

internal class Vinculacion(
    private val almacen: Almacen,
    private val clave: ClaveDispositivo,
    private val red: Red,
    private val reloj: Clock,
    private val version: String,
    private val modelo: String,
    private val so: String,
    private val depuracion: Boolean,
) {
    fun empieza(direccion: String): String {
        val servidor = normaliza(direccion, depuracion)
        val e = Empezado(servidor, azar(32), azar(24), reloj.millis())
        enDisco { almacen.guarda(FICHERO, json.encodeToString(Empezado.serializer(), e).toByteArray()) }
        return "$servidor/_app/vincular".toHttpUrl().newBuilder()
            .addQueryParameter("code_challenge", MessageDigest.getInstance("SHA-256").digest(e.verifier.toByteArray()).base64url())
            .addQueryParameter("state", e.state)
            .addQueryParameter("model", modelo)
            .build().toString()
    }

    /** [retorno] viene de fuera: cualquier app puede mandar uno. */
    suspend fun termina(retorno: String): Vinculo {
        val datos = parametros(retorno) ?: throw no("Ese enlace no es de tu servidor.")
        val e = empezado() ?: throw no("Ha pasado demasiado tiempo. Empieza otra vez.")
        // Con otro state no se toca lo empezado: si no, otra app podría cortarlo.
        if (!e.es(datos)) throw no("Ese enlace no es de esta vez. Empieza otra vez.")
        val code = datos["code"].orEmpty()
        if (datos["error"] != null || code.isEmpty()) {
            borra()
            throw no(if (datos["error"] == "cancelled") "No se ha unido el móvil." else "Tu servidor no ha querido unir el móvil. Empieza otra vez.")
        }

        // Una clave nueva cada vez: la de antes puede ser de otra cuenta o de otro servidor.
        val publica = conClave {
            clave.borra()
            clave.publica().base64url()
        }
        val firma = firma(clave, "homeserver/alta\n$code")
        val u = entiende(Unido.serializer(), red.pide(e.servidor, "hub/device.link", buildJsonObject {
            put("code", code)
            put("verifier", e.verifier)
            put("public_key", publica)
            put("signature", firma)
            put("model", modelo)
            put("os", so)
            put("app_version", version)
        }))
        return Vinculo(e.servidor, u.dispositivo, u.user, u.name.ifBlank { u.user })
    }

    fun esDeOtraVez(retorno: String): Boolean {
        val e = empezado() ?: return false
        return parametros(retorno)?.let { !e.es(it) } ?: true
    }

    private fun empezado(): Empezado? =
        almacen.lee(FICHERO)?.let { runCatching { json.decodeFromString(Empezado.serializer(), it.decodeToString()) }.getOrNull() }
            ?.takeIf { reloj.millis() - it.cuando in 0..plazo.toMillis() }

    private fun Empezado.es(datos: Map<String, String>) =
        MessageDigest.isEqual(datos["state"].orEmpty().toByteArray(), state.toByteArray())

    fun borra() = almacen.guarda(FICHERO, ByteArray(0))
}

private fun no(texto: String) = Averia(Fallo.Rechazado(texto), definitiva = true)

/** null si no es la vuelta, o si trae algo dos veces. */
private fun parametros(retorno: String): Map<String, String>? {
    if (!retorno.startsWith(VUELTA) || retorno.length > 2000) return null
    val m = mutableMapOf<String, String>()
    for (par in retorno.removePrefix(VUELTA).substringBefore('#').split('&')) {
        val valor = runCatching { URLDecoder.decode(par.substringAfter('=', ""), "UTF-8") }.getOrNull() ?: return null
        if (m.put(par.substringBefore('='), valor) != null) return null
    }
    return m
}

/** La dirección de un servidor, limpia: solo https (en depuración, también el PC) y sin ruta. */
internal fun normaliza(direccion: String, depuracion: Boolean): String {
    val texto = direccion.trim()
    val u = (if ("://" in texto) texto else "https://$texto").toHttpUrlOrNull()
        ?: throw no("Eso no parece la dirección de un servidor.")
    // «https://tu.servidor@otro» no va a donde parece.
    if (u.username.isNotEmpty() || u.password.isNotEmpty()) throw no("La dirección no puede llevar un usuario.")
    if (!u.isHttps && !(depuracion && u.host in setOf("localhost", "10.0.2.2"))) throw no("La dirección tiene que empezar por https://.")
    return u.newBuilder().encodedPath("/").query(null).fragment(null).build().toString().removeSuffix("/")
}

private fun azar(bytes: Int): String = ByteArray(bytes).also(SecureRandom()::nextBytes).base64url()
