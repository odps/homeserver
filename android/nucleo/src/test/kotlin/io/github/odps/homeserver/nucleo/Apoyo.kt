package io.github.odps.homeserver.nucleo

import java.io.File
import java.net.UnknownHostException
import java.security.KeyFactory
import java.security.KeyPair
import java.security.KeyPairGenerator
import java.security.Signature
import java.security.spec.ECGenParameterSpec
import java.security.spec.X509EncodedKeySpec
import java.time.Clock
import java.time.Instant
import java.time.ZoneId
import java.time.ZoneOffset
import java.util.Base64
import java.util.concurrent.ConcurrentHashMap
import java.util.concurrent.CopyOnWriteArrayList
import java.util.concurrent.atomic.AtomicInteger
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.contentOrNull
import kotlinx.serialization.json.jsonObject
import mockwebserver3.Dispatcher
import mockwebserver3.MockResponse
import mockwebserver3.MockWebServer
import mockwebserver3.RecordedRequest
import okhttp3.OkHttpClient

class AlmacenDePrueba : Almacen {
    val ficheros = ConcurrentHashMap<String, ByteArray>()
    @Volatile var lleno: String? = null // el que ya no cabe
    @Volatile var ilegible: String? = null // el que no se deja leer, solo una vez
    override fun lee(nombre: String): ByteArray? {
        if (nombre == ilegible) return null.also { ilegible = null }
        return ficheros[nombre]?.takeIf { it.isNotEmpty() }
    }

    override fun guarda(nombre: String, datos: ByteArray) {
        check(nombre.matches(Regex("[a-z0-9-]+"))) { nombre }
        if (nombre == lleno) throw java.io.IOException("lleno")
        ficheros[nombre] = datos
    }

    override fun borraTodo() = ficheros.clear()
}

class ClaveDePrueba : ClaveDispositivo {
    private var par: KeyPair? = null
    var borrada = 0
    override fun publica(): ByteArray {
        if (par == null) par = KeyPairGenerator.getInstance("EC").apply { initialize(ECGenParameterSpec("secp256r1")) }.generateKeyPair()
        return par!!.public.encoded
    }

    override fun firma(datos: ByteArray): ByteArray =
        Signature.getInstance("SHA256withECDSA").run {
            initSign(par!!.private)
            update(datos)
            sign()
        }

    override fun borra() {
        par = null
        borrada++
    }
}

class RelojDePrueba(@Volatile var ahora: Instant = Instant.parse("2026-11-09T07:00:00Z")) : Clock() {
    override fun getZone(): ZoneId = ZoneOffset.UTC
    override fun withZone(zone: ZoneId) = this
    override fun instant() = ahora
}

fun fixture(op: String) = File(System.getProperty("fixtures"), "$op.json").readText()

fun bien(cuerpo: String): MockResponse =
    MockResponse.Builder().code(200).addHeader("Content-Type", "application/json").body(cuerpo).build()

fun mal(estado: Int, codigo: String, mensaje: String = "No puede ser."): MockResponse =
    MockResponse.Builder().code(estado).addHeader("Content-Type", "application/json")
        .body("""{"error":{"code":"$codigo","message":"$mensaje","request_id":"abc"}}""").build()

/** [crudo]: lo que ha llegado, si no era JSON. */
class Pedido(val op: String, val cuerpo: JsonObject, val token: String?, val clave: String?, val crudo: String = "") {
    fun texto(campo: String) = (cuerpo[campo] as? JsonPrimitive)?.contentOrNull
}

/** Un servidor como el de verdad: comprueba firmas, retos y tokens, y contesta los fixtures. */
class Servidor : AutoCloseable {
    val web = MockWebServer()
    val pedidos = CopyOnWriteArrayList<Pedido>()
    val responde = ConcurrentHashMap<String, (Pedido) -> MockResponse?>() // null: lo de siempre
    val valen = ConcurrentHashMap.newKeySet<String>()
    @Volatile var publica: ByteArray? = null
    @Volatile var reto: String? = null
    private val numero = AtomicInteger()

    init {
        web.dispatcher = object : Dispatcher() {
            override fun dispatch(request: RecordedRequest): MockResponse {
                val op = request.url.encodedPath.removePrefix("/api/v1/")
                val crudo = request.body?.utf8().orEmpty().ifEmpty { "{}" }
                val formulario = request.headers["Content-Type"]?.startsWith("multipart/form-data") == true
                val p = Pedido(op, json.parseToJsonElement(if (formulario) "{}" else crudo).jsonObject,
                    request.headers["Authorization"]?.removePrefix("Bearer "), request.headers["Idempotency-Key"], if (formulario) crudo else "")
                pedidos += p
                return responde[op]?.invoke(p) ?: contesta(p)
            }
        }
        web.start()
    }

    val direccion get() = "http://localhost:${web.port}"
    fun de(op: String) = pedidos.filter { it.op == op }

    private fun contesta(p: Pedido): MockResponse = when (p.op) {
        "hub/device.link" -> {
            val k = Base64.getUrlDecoder().decode(p.texto("public_key"))
            if (firmado(k, "homeserver/alta\n${p.texto("code")}", p.texto("signature"))) {
                publica = k
                bien(fixture(p.op))
            } else mal(401, "unauthenticated")
        }
        "hub/device.challenge" -> {
            reto = "reto-${numero.incrementAndGet()}"
            bien("""{"challenge":"$reto","expires_in":120}""")
        }
        "hub/device.token" -> when {
            p.texto("challenge") != reto -> mal(401, "invalid_challenge")
            !firmado(publica!!, "homeserver/token\n${p.texto("device_id")}\n$reto", p.texto("signature")) -> mal(401, "device_revoked")
            else -> {
                reto = null
                val t = "hsd_${numero.incrementAndGet()}"
                valen += t
                bien("""{"access_token":"$t","expires_in":1800,"user":"luis","name":"Luis"}""")
            }
        }
        else -> if (p.token !in valen) mal(401, "unauthenticated", "Hay que entrar otra vez.") else bien(fixture(p.op))
    }

    private fun firmado(k: ByteArray, texto: String, firma: String?): Boolean =
        Signature.getInstance("SHA256withECDSA").run {
            initVerify(KeyFactory.getInstance("EC").generatePublic(X509EncodedKeySpec(k)))
            update(texto.toByteArray())
            verify(Base64.getUrlDecoder().decode(firma))
        }

    override fun close() = web.close()
}

/** Un móvil. [otraVez] es cerrar la app y abrirla. */
class Movil(val s: Servidor) {
    val almacen = AlmacenDePrueba()
    val clave = ClaveDePrueba()
    val reloj = RelojDePrueba()
    @Volatile var sinRed = false

    private val http = OkHttpClient.Builder().addInterceptor {
        if (sinRed) throw UnknownHostException("prueba.example")
        it.proceed(it.request())
    }.build()

    fun otraVez(publicada: String = "${s.direccion}/app.json", depuracion: Boolean = true) =
        Homeserver(almacen, clave, http, reloj, "2026.11.09-abcdef0", "Prueba 1", "Android 16", 100, depuracion, publicada)

    fun vuelta(direccion: String, code: String = "codigo") =
        "io.github.odps.homeserver://vinculado?code=$code&state=${Regex("state=([^&]+)").find(direccion)!!.groupValues[1]}"

    suspend fun unido(): Homeserver = otraVez().also {
        checkNotNull(it.terminaVinculo(vuelta(it.empiezaVinculo(s.direccion).getOrThrow())).getOrThrow())
        s.pedidos.clear()
    }
}
