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
import kotlinx.serialization.json.JsonArray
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
    @Volatile var leQuedan: Int? = null // cuántas veces escribe antes de que muera la app
    @Volatile var alGuardar: (String) -> Unit = {}
    val muerto get() = leQuedan == 0
    override fun lee(nombre: String): ByteArray? {
        if (nombre == ilegible) return null.also { ilegible = null }
        return ficheros[nombre]?.takeIf { it.isNotEmpty() }
    }

    override fun guarda(nombre: String, datos: ByteArray) {
        check(nombre.matches(Regex("[a-z0-9-]+"))) { nombre }
        alGuardar(nombre)
        if (nombre == lleno) throw java.io.IOException("lleno")
        if (muerto) return
        leQuedan = leQuedan?.dec()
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

/** [bien], con su ETag; o un 304, si es lo que ya se tiene. */
fun bienSiHaCambiado(p: Pedido, cuerpo: String): MockResponse {
    val etag = "W/\"${(p.op + p.cuerpo + cuerpo).hashCode()}\""
    return (if (p.siNoEs == etag) MockResponse.Builder().code(304) else bien(cuerpo).newBuilder()).addHeader("ETag", etag).build()
}

/** [crudo]: lo que ha llegado, si no era JSON. [siNoEs]: If-None-Match. */
class Pedido(val op: String, val cuerpo: JsonObject, val token: String?, val clave: String?, val crudo: String = "", val siNoEs: String? = null) {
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
                    request.headers["Authorization"]?.removePrefix("Bearer "), request.headers["Idempotency-Key"], if (formulario) crudo else "", request.headers["If-None-Match"])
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
        else -> if (p.token !in valen) mal(401, "unauthenticated", "Hay que entrar otra vez.") else bienSiHaCambiado(p, fixture(p.op))
    }

    private fun firmado(k: ByteArray, texto: String, firma: String?): Boolean =
        Signature.getInstance("SHA256withECDSA").run {
            initVerify(KeyFactory.getInstance("EC").generatePublic(X509EncodedKeySpec(k)))
            update(texto.toByteArray())
            verify(Base64.getUrlDecoder().decode(firma))
        }

    override fun close() = web.close()
}

/** Una lista de la compra como la de verdad: separa, junta lo repetido y no hace dos veces la misma clave. */
class Super(s: Servidor) {
    class Suya(val id: String, var nombre: String, var hecha: Boolean, var rev: Int, var resto: String = "")

    val cosas = mutableListOf<Suya>()
    val historial = mutableListOf<String>()
    private val claves = HashMap<String, Pair<String, String>>()
    private var rev = 0

    /** Claves repetidas con otro cuerpo: no puede haber ninguna. */
    @Volatile var choques = 0

    /** Qué pasa con una escritura: NO_LLEGA, SE_PIERDE lo contestado, o null. */
    @Volatile var estropea: (Pedido) -> Estropicio? = { null }

    enum class Estropicio { NO_LLEGA, SE_PIERDE }

    init {
        listOf(Op.ANADE, Op.TACHA, Op.CAMBIA, Op.QUITA, Op.TERMINA, "compra/list.get").forEach { op ->
            s.responde[op] = { p -> if (p.token !in s.valen) null else contesta(p) }
        }
    }

    private fun contesta(p: Pedido): MockResponse = synchronized(this) {
        val tunel = MockResponse.Builder().code(502).addHeader("Content-Type", "text/html").body("<h1>502</h1>").build()
        if (p.op == "compra/list.get") return bien(lista())
        val que = estropea(p)
        if (que == Estropicio.NO_LLEGA) return tunel
        val cuerpo = p.op + p.cuerpo
        val r = claves[p.clave!!]?.let { (antes, r) -> if (antes == cuerpo) bien(r) else mal(422, "idempotency_key_reused").also { choques++ } }
            ?: haz(p)?.let { r -> bien(r).also { claves[p.clave] = cuerpo to r } }
            ?: if (p.op == Op.ANADE) mal(400, "invalid_input", "No he entendido nada que añadir.") else mal(404, "not_found", "No existe.")
        if (que == Estropicio.SE_PIERDE) tunel else r
    }

    private fun json(c: Suya) = """{"id":"${c.id}","rev":${c.rev},"name":"${c.nombre}","section":"otros","done":${c.hecha}${c.resto}}"""

    fun lista() = synchronized(this) {
        """{"items":[${cosas.joinToString(",", transform = ::json)}],"sections":[{"key":"fruta","label":"Fruta"},{"key":"otros","label":"Otros"}],"running":[],"usual":[{"name":"Café","times":3}]}"""
    }

    fun pon(nombre: String, hecha: Boolean = false) = synchronized(this) {
        Suya(java.util.UUID.randomUUID().toString(), nombre, hecha, ++rev).also { cosas += it }
    }

    fun nombres() = synchronized(this) { cosas.map { it.nombre } }

    private fun haz(p: Pedido): String? {
        val ids = (p.cuerpo["ids"] as? JsonArray)?.map { (it as JsonPrimitive).content }.orEmpty()
        check(ids.size <= 400)
        val una = cosas.find { it.id == p.texto("id") }
        when (p.op) {
            Op.ANADE -> {
                val nombres = p.texto("text")?.split(",")?.map { it.trim() } ?: listOf(p.texto("name")!!)
                if (nombres.any { it.startsWith("mala") }) return null
                val suyas = nombres.map { n ->
                    cosas.find { !it.hecha && it.nombre.equals(n, ignoreCase = true) }?.let { it to "already" } ?: (pon(n) to "added")
                }
                if (p.texto("done") == "true") suyas.forEach { (c, _) -> c.hecha = true; c.rev = ++rev }
                return """{"added":[${suyas.joinToString(",") { (c, r) -> """{"item":${json(c)},"result":"$r"}""" }}]}"""
            }
            Op.TACHA -> cosas.filter { it.id in ids }.forEach { it.hecha = p.texto("done") == "true"; it.rev = ++rev }
            Op.CAMBIA -> (una ?: return null).run {
                nombre = p.texto("name")!!
                resto = listOf("qty", "note").mapNotNull { k -> p.texto(k)?.let { ""","$k":"$it"""" } }.joinToString("")
                rev = ++this@Super.rev
            }
            Op.QUITA -> cosas.remove(una ?: return null)
            Op.TERMINA -> cosas.filter { it.id in ids }.let { compradas ->
                historial += compradas.map { it.nombre }
                cosas.removeAll(compradas)
                return """{"count":${compradas.size}}"""
            }
        }
        return "{}"
    }
}

/** Un móvil. [otraVez] es cerrar la app y abrirla. */
class Movil(val s: Servidor) {
    val almacen = AlmacenDePrueba()
    val clave = ClaveDePrueba()
    val reloj = RelojDePrueba()
    @Volatile var sinRed = false

    /** Antes de cada petición, cuando aún no ha salido nada. */
    @Volatile var alPedir: () -> Unit = {}

    /** Lo que se ha esperado entre intentos: aquí no se espera, corre el reloj. */
    val esperas = CopyOnWriteArrayList<Long>()

    /** Para los ficheros. null: los tests que no los usan. */
    var carpeta: File? = null

    private val http = OkHttpClient.Builder().addInterceptor {
        if (sinRed || almacen.muerto) throw UnknownHostException("prueba.example")
        alPedir()
        it.proceed(it.request())
    }.build()

    fun otraVez(publicada: String = "${s.direccion}/app.json", depuracion: Boolean = true) =
        Homeserver(almacen, clave, http, reloj, "2026.11.09-abcdef0", "Prueba 1", "Android 16", 100, depuracion, publicada, carpeta) {
            esperas += it
            reloj.ahora += java.time.Duration.ofMillis(it)
        }

    fun vuelta(direccion: String, code: String = "codigo") =
        "io.github.odps.homeserver://vinculado?code=$code&state=${Regex("state=([^&]+)").find(direccion)!!.groupValues[1]}"

    suspend fun unido(): Homeserver = otraVez().also {
        checkNotNull(it.terminaVinculo(vuelta(it.empiezaVinculo(s.direccion).getOrThrow())).getOrThrow())
        s.pedidos.clear()
    }
}
