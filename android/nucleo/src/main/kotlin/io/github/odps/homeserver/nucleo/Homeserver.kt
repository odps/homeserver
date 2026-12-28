package io.github.odps.homeserver.nucleo

import java.time.Clock
import java.time.Instant
import java.time.LocalDate
import java.util.concurrent.ConcurrentHashMap
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.NonCancellable
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import kotlinx.coroutines.withContext
import kotlinx.coroutines.withTimeoutOrNull
import kotlinx.serialization.KSerializer
import kotlinx.serialization.Serializable
import kotlinx.serialization.builtins.SetSerializer
import kotlinx.serialization.builtins.serializer
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonObjectBuilder
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put
import okhttp3.HttpUrl.Companion.toHttpUrlOrNull
import okhttp3.OkHttpClient

private const val PUBLICADA = "https://github.com/odps/homeserver/releases/download/app/app.json"
private const val VINCULO = "vinculo"
private const val GUARDADAS = "guardadas"
private const val MAX_GUARDADAS = 600
private const val LOTE_URLS = 50 // un enlace puede ser largo, y la petición admite 64 KB
private const val MAX_TITULO = 300
private const val MAX_FALLOS = 5
private const val DIAS = 60L // los que guarda el servidor

@Serializable
private class Cacheado<T>(val de: Long, val valor: T)

@Serializable
private class EstadoGuardado(val state: String)

@Serializable
private class Guardadas(val saved: List<String> = emptyList())

@Serializable
private class Direccion(val url: String)

/**
 * El servidor visto desde el móvil. Uno por proceso: los candados van dentro. Lo que se lee
 * se queda guardado para cuando no haya red, y lo que se escribe pasa siempre por la cola.
 */
class Homeserver(
    private val almacen: Almacen,
    private val clave: ClaveDispositivo,
    http: OkHttpClient,
    private val reloj: Clock,
    version: String,
    modelo: String,
    so: String,
    private val versionCodigo: Long,
    private val depuracion: Boolean = false,
    private val publicada: String = PUBLICADA,
) {
    private val union = MutableStateFlow(
        almacen.lee(VINCULO)?.let { runCatching { json.decodeFromString(Vinculo.serializer(), it.decodeToString()) }.getOrNull() },
    )
    val vinculo: StateFlow<Vinculo?> = union.asStateFlow()

    private val red = Red(http)
    private val vinculacion = Vinculacion(almacen, clave, red, reloj, version, modelo, so, depuracion)
    private val sesion: Sesion = Sesion(red, clave, reloj, version, vinculo, ::olvida)

    // Guarda la cola, la caché y lo que se ve. Con él cogido no se habla con la red.
    private val local = Mutex()
    private val cola = Cola(almacen)
    private val salida = Turno()
    private var atascada = false // el último turno de la cola no pudo seguir
    private val vuelta = Mutex()
    private val esperando = ConcurrentHashMap<String, CompletableDeferred<Result<String>>>()

    /** Cuántas cosas quedan por mandar. */
    val pendientes: StateFlow<Int> = cola.cuantas.asStateFlow()

    private val enLeer = MutableStateFlow(emptySet<String>())
    private var enLeerLeidas = false

    /** Los enlaces que ya están en Leer después, o en camino. */
    val guardadas: StateFlow<Set<String>> = enLeer.asStateFlow()

    private val digests = ConcurrentHashMap<String, Guardable<Digest>>()
    private val hoy: Guardable<Digest> = Guardable("digest-hoy", Digest.serializer(), Digest::con) { bajaDigest(null) }
    private val bandeja: Guardable<Avisos> = Guardable("avisos", Avisos.serializer(), Avisos::con) {
        bajaAvisos()
    }
    private val portada: Guardable<Inicio> = Guardable("inicio", Inicio.serializer(), ::inicioCon) { lee("hub/home.get", Inicio.serializer()) }
    private val dias: Guardable<Archivo> = Guardable("archivo", Archivo.serializer(), ::archivoCon) { lee("noticias/digest.list", Archivo.serializer()) }

    val inicio: Dato<Inicio> get() = portada
    val avisos: Dato<Avisos> get() = bandeja
    val archivo: Dato<Archivo> get() = dias

    /** null: el de hoy. */
    fun digest(dia: String?): Dato<Digest> = if (dia == null) hoy else digestDe(dia)

    private fun digestDe(dia: String): Guardable<Digest> = digests.getOrPut(dia) {
        // El nombre da la vuelta cada 60 días: así lo viejo se borra solo.
        val hueco = runCatching { Math.floorMod(LocalDate.parse(dia).toEpochDay(), DIAS) }.getOrNull()
        Guardable(hueco?.let { "digest-$it" }, Digest.serializer(), Digest::con, vale = { it.dia == dia }) { bajaDigest(dia) }
    }

    // ---- Unir y separar ----

    /** La dirección que abrir en el navegador. */
    fun empiezaVinculo(servidor: String): Result<String> = intenta {
        if (union.value != null) throw Averia(Fallo.Rechazado("Este móvil ya está unido a una cuenta. Desvincúlalo antes."))
        try {
            vinculacion.empieza(servidor)
        } catch (a: Averia) {
            if (a.definitiva) throw a
            // La clave con la que se cifra puede haberse estropeado. Sin cuenta no hay nada que
            // perder: se tira todo y se prueba con otra.
            enDisco { almacen.borraTodo() }
            vinculacion.empieza(servidor)
        }
    }

    /**
     * Si [retorno] es la vuelta de otra unión que no es la que está a medias. Lo puede mandar
     * cualquier página: con un sí, no hay que tocar nada de lo que se ve.
     */
    fun esDeOtraVez(retorno: String): Boolean = union.value == null && vinculacion.esDeOtraVez(retorno)

    /** El enlace con el que vuelve. Android puede entregarlo dos veces: la segunda no hace nada. */
    suspend fun terminaVinculo(retorno: String): Result<Vinculo> = intenta {
        vuelta.withLock {
            union.value ?: vinculacion.termina(retorno).also { v ->
                withContext(NonCancellable) {
                    enLocal {
                        enDisco { almacen.guarda(VINCULO, json.encodeToString(Vinculo.serializer(), v).toByteArray()) }
                        siSePuede { vinculacion.borra() }
                        union.value = v
                    }
                }
            }
        }
    }

    /** Aquí borra siempre. Si falla, el servidor no se ha enterado y hay que quitarlo desde Mi cuenta. */
    suspend fun desvincula(): Result<Unit> {
        val v = union.value ?: return Result.success(Unit)
        val r = try {
            intenta {
                withTimeoutOrNull(15_000) { sesion.pide("hub/device.unlink", buildJsonObject {}) } ?: throw Averia(Fallo.ServidorCaido)
                Unit
            }
        } finally {
            olvida(v)
        }
        return if (r.fallo() == Fallo.Desvinculado) Result.success(Unit) else r
    }

    private suspend fun olvida(v: Vinculo): Unit = withContext(NonCancellable) {
        enLocal {
            if (union.value == v) {
                // Cada cosa por su lado: que falle una no deja las demás.
                siSePuede { almacen.borraTodo() }
                siSePuede { clave.borra() }
                sesion.olvida()
                cola.olvida()
                val todo: List<Guardable<*>> = listOf(portada, bandeja, dias, hoy) + digests.values
                todo.forEach { it.olvida() }
                enLeer.value = emptySet()
                enLeerLeidas = true
                union.value = null
            }
        }
    }

    // ---- Escribir ----

    /** Se ve al momento; si no hay red, sale más tarde. */
    suspend fun marca(dia: String, enlace: String, leida: Boolean) {
        val e = Escritura(Op.MARCA, buildJsonObject {
            put("day", dia)
            put("link", enlace)
            put("read", leida)
        }, "marca $dia $enlace")
        // Primero los digests: el archivo cuenta con ellos.
        if (apunta(e, digestDe(dia), hoy, dias)) vaciaCola()
    }

    suspend fun leeAviso(id: String) = sobreAviso(Op.LEE_AVISO, id, "lee $id")

    suspend fun quitaAviso(id: String) = sobreAviso(Op.QUITA_AVISO, id, "quita $id")

    private suspend fun sobreAviso(op: String, id: String, tema: String) {
        if (apunta(Escritura(op, buildJsonObject { put("id", id) }, tema), bandeja, portada)) vaciaCola()
    }

    /** Todos los que se ven: los que hayan llegado después siguen sin leer. */
    suspend fun leeTodos() {
        val ultimo = enLocal {
            bandeja.carga()
            bandeja.estado.value.valor?.avisos?.maxByOrNull { it.hora }
        } ?: return
        val e = Escritura(Op.LEE_AVISO, buildJsonObject {
            put("up_to", ultimo.id)
            put("at", ultimo.hora.toString())
        }, "lee todos")
        if (apunta(e, bandeja, portada)) vaciaCola()
    }

    suspend fun guarda(url: String, titulo: String?): Result<Guardado> = intenta {
        val enlace = url.trim()
        enlace.toHttpUrlOrNull() ?: throw Averia(Fallo.Rechazado("Eso no es un enlace que se pueda guardar."))
        val e = Escritura(Op.GUARDA, buildJsonObject {
            put("url", enlace)
            titulo?.trim()?.take(MAX_TITULO)?.ifEmpty { null }?.let { put("title", it) }
        }, "guarda $enlace")
        val respuesta = CompletableDeferred<Result<String>>()
        esperando[e.id] = respuesta
        try {
            if (!apunta(e)) throw desvinculado()
            vaciaCola()
            if (union.value == null) throw desvinculado()
            if (!respuesta.isCompleted) return@intenta Guardado.EN_COLA
            val estado = entiende(EstadoGuardado.serializer(), respuesta.await().getOrThrow()).state
            if (estado == "already") Guardado.YA_ESTABA else Guardado.GUARDADO
        } finally {
            esperando.remove(e.id)
        }
    }

    /** Lo deja en la cola y cambia lo que se ve. false: no hay cuenta. */
    private suspend fun apunta(e: Escritura, vararg donde: Guardable<*>): Boolean = withContext(NonCancellable) {
        enLocal {
            if (union.value == null) return@enLocal false
            cola.pon(e)
            donde.forEach { it.toca(e) }
            if (e.op == Op.GUARDA) e.texto("url")?.let { ponEnLeer(enLeerAhora() + it) }
            true
        }
    }

    /** true: no queda nada. */
    suspend fun vaciaCola(): Boolean = salida.toma { acabaOtro ->
        if (acabaOtro && atascada) return@toma false
        atascada = false
        vacia().also { atascada = !it }
    }

    private suspend fun vacia(): Boolean {
        while (true) {
            val e = enLocal { cola.pendientes.firstOrNull().takeIf { union.value != null } } ?: return true
            try {
                val r = sesion.pide(e.op, e.cuerpo, e.id)
                enLocal { cola.sale(e, hecha = true) }
                esperando[e.id]?.complete(Result.success(r))
            } catch (a: Averia) {
                // Un 500 puede ser de un momento, pero no va a parar a las demás para siempre.
                if (!a.definitiva && (a.estado != 500 || e.fallos + 1 < MAX_FALLOS)) {
                    if (a.estado == 500) enLocal { cola.otroFallo(e) }
                    return false
                }
                enLocal {
                    cola.sale(e, hecha = false)
                    if (e.op == Op.GUARDA) ponEnLeer(enLeerAhora() - e.texto("url").orEmpty())
                }
                esperando[e.id]?.complete(Result.failure(a))
            }
        }
    }

    // ---- Lo demás ----

    /** Una dirección que abre el navegador ya con la sesión puesta. Vale 60 segundos y una vez. */
    suspend fun abreWeb(app: String? = null, ruta: String? = null): Result<String> = intenta {
        require((app == null) != (ruta == null)) { "una app o una ruta" }
        val url = lee("hub/web.open", Direccion.serializer()) {
            app?.let { put("app", it) }
            ruta?.let { put("path", it) }
        }.url
        // Va a parar a un Intent: que sea una página y no otra cosa.
        val u = url.toHttpUrlOrNull()
        if (u == null || !(u.isHttps || depuracion)) throw Averia(Fallo.ServidorCaido)
        url
    }

    /** Para la tarea diaria. false: no ha llegado, y vale la pena probar otra vez en un rato. */
    suspend fun preparaDia(): Boolean {
        if (union.value == null) return true
        vaciaCola()
        val bien = hoy.refresca()
        portada.refresca()
        return bien || hoy.estado.value.fallo !in setOf(Fallo.SinRed, Fallo.ServidorCaido, Fallo.Limite)
    }

    /** null también si no se ha podido mirar: ya se mirará. */
    suspend fun novedad(): Novedad? =
        intenta { entiende(Novedad.serializer(), red.baja(publicada)) }.getOrNull()?.takeIf { it.codigo > versionCodigo }

    // ---- Por dentro ----

    private suspend fun <T> lee(op: String, forma: KSerializer<T>, cuerpo: JsonObjectBuilder.() -> Unit = {}): T =
        entiende(forma, sesion.pide(op, buildJsonObject(cuerpo)))

    private suspend fun bajaDigest(dia: String?): Digest = lee("noticias/digest.get", Digest.serializer()) { dia?.let { put("day", it) } }

    /** Todos: el servidor guarda 200 y los da de cien en cien. */
    private suspend fun bajaAvisos(): Avisos {
        suspend fun pagina(antes: String?) = lee("hub/notice.list", Avisos.serializer()) {
            put("limit", 100)
            antes?.let { put("before", it) }
        }
        val a = pagina(null)
        val mas = a.siguiente?.let { pagina(it) } ?: return a
        return a.copy(avisos = (a.avisos + mas.avisos).distinctBy { it.id }, siguiente = mas.siguiente)
    }

    private fun inicioCon(i: Inicio, e: Escritura): Inicio =
        if (e.op != Op.LEE_AVISO && e.op != Op.QUITA_AVISO) i else i.copy(sinLeer = bandeja.estado.value.valor?.sinLeer ?: i.sinLeer)

    private fun archivoCon(a: Archivo, e: Escritura): Archivo {
        val dia = e.texto("day").takeIf { e.op == Op.MARCA } ?: return a
        val d = listOfNotNull(digests[dia], hoy).firstNotNullOfOrNull { g -> g.estado.value.valor?.takeIf { it.dia == dia } } ?: return a
        return a.copy(dias = a.dias.map { if (it.dia == dia) it.copy(leidas = minOf(d.leidas, it.noticias)) else it })
    }

    private fun enLeerAhora(): Set<String> {
        if (!enLeerLeidas) {
            enLeerLeidas = true
            almacen.lee(GUARDADAS)?.let { b ->
                enLeer.value = runCatching { json.decodeFromString(SetSerializer(String.serializer()), b.decodeToString()) }.getOrDefault(emptySet())
            }
        }
        return enLeer.value
    }

    private fun ponEnLeer(nuevas: Set<String>) {
        enLeer.value = nuevas.toList().takeLast(MAX_GUARDADAS).toSet()
        siSePuede { almacen.guarda(GUARDADAS, json.encodeToString(SetSerializer(String.serializer()), enLeer.value).toByteArray()) }
    }

    /** Qué noticias de un digest ya están en Leer. Si no se puede saber, se queda como estaba. */
    private suspend fun miraGuardadas(d: Digest) {
        val v = union.value ?: return
        if (portada.estado.value.valor?.apps?.none { it.id == "leer" } == true) return
        val enlaces = d.secciones.flatMap { s -> s.noticias.map { it.enlace } }.distinct()
        val sello = enLocal { cola.sello() }
        val hay = try {
            enlaces.chunked(LOTE_URLS).flatMap { lote ->
                lee("leer/item.saved", Guardadas.serializer()) { put("urls", JsonArray(lote.map(::JsonPrimitive))) }.saved
            }
        } catch (_: Averia) {
            return
        }
        enLocal {
            if (union.value == v) {
                val mias = cola.desde(sello).filter { it.op == Op.GUARDA }.mapNotNull { it.texto("url") }
                ponEnLeer(enLeerAhora() - enlaces.toSet() + hay + mias)
            }
        }
    }

    private suspend fun <R> enLocal(hace: () -> R): R = local.withLock { withContext(Dispatchers.IO) { hace() } }

    /** Algo que se ve y se guarda. Todo menos [refresca], con el candado [local] cogido. */
    private inner class Guardable<T : Any>(
        private val fichero: String?,
        forma: KSerializer<T>,
        private val aplica: (T, Escritura) -> T,
        private val vale: (T) -> Boolean = { true },
        private val baja: suspend () -> T,
    ) : Dato<T> {
        private val visto = MutableStateFlow(Estado<T>(null, null, cargando = true, fallo = null))
        override val estado: StateFlow<Estado<T>> = visto.asStateFlow()

        private val forma = Cacheado.serializer(forma)
        private val turno = Turno()
        private var leido = false
        private var pidiendo = false
        private var ultima: Boolean? = null // cómo acabó el último refresca

        override suspend fun refresca(): Boolean {
            val bien = turno.toma { acabaOtro -> ultima?.takeIf { acabaOtro } ?: pideloYa() }
            if (bien) {
                vaciaCola() // hay red
                (visto.value.valor as? Digest)?.let { miraGuardadas(it) }
            }
            return bien
        }

        private suspend fun pideloYa(): Boolean {
            ultima = null
            try {
                var sello = 0L
                val v = enLocal {
                    pidiendo = true
                    carga()
                    enLeerAhora()
                    visto.value = visto.value.copy(cargando = true)
                    sello = cola.sello()
                    union.value
                } ?: throw desvinculado()
                val nuevo = baja()
                enLocal {
                    // Se ha podido desvincular mientras tanto: no se guarda nada de esa cuenta.
                    if (union.value != v) throw desvinculado()
                    pon(cola.desde(sello).fold(nuevo, aplica), reloj.instant())
                }
                ultima = true
            } catch (a: Averia) {
                enLocal { visto.value = visto.value.copy(fallo = a.fallo) }
                ultima = false
            } finally {
                withContext(NonCancellable) {
                    enLocal {
                        pidiendo = false
                        visto.value = visto.value.copy(cargando = false)
                    }
                }
            }
            return ultima == true
        }

        fun carga() {
            if (leido) return
            leido = true
            val c = fichero?.let(almacen::lee)?.let { runCatching { json.decodeFromString(forma, it.decodeToString()) }.getOrNull() }
                ?.takeIf { vale(it.valor) }
            visto.value = visto.value.copy(
                valor = c?.let { cola.pendientes.fold(it.valor, aplica) },
                de = c?.let { Instant.ofEpochMilli(it.de) },
                cargando = pidiendo,
            )
        }

        fun toca(e: Escritura) {
            carga()
            val antes = visto.value.valor ?: return
            val nuevo = aplica(antes, e)
            if (nuevo != antes) {
                visto.value = visto.value.copy(valor = nuevo)
                escribe()
            }
        }

        fun pon(valor: T, de: Instant) {
            leido = true
            visto.value = Estado(valor, de, cargando = pidiendo, fallo = null)
            escribe()
            // El de hoy también es el de su día, para verlo mañana en el archivo sin red.
            if (this === hoy && valor is Digest) digestDe(valor.dia).pon(valor, de)
        }

        fun olvida() {
            leido = true
            visto.value = Estado(null, null, cargando = false, fallo = null)
        }

        private fun escribe() {
            val e = visto.value
            val valor = e.valor ?: return
            // Sin sitio en el disco se sigue viendo; solo falta para la próxima vez.
            siSePuede { fichero?.let { almacen.guarda(it, json.encodeToString(forma, Cacheado(e.de?.toEpochMilli() ?: 0, valor)).toByteArray()) } }
        }
    }

    companion object {
        /** La dirección limpia de un servidor, para enseñarla antes de conectar con nada. */
        fun normaliza(servidor: String, depuracion: Boolean = false): Result<String> =
            intenta { io.github.odps.homeserver.nucleo.normaliza(servidor, depuracion) }
    }
}

/** De lo de dentro a lo que ve la interfaz. Lo demás (cancelar, un error del código) sigue su camino. */
private inline fun <R> intenta(hace: () -> R): Result<R> =
    try {
        Result.success(hace())
    } catch (a: Averia) {
        Result.failure(ErrorHomeserver(a.fallo))
    }

internal inline fun <R> enDisco(hace: () -> R): R =
    try {
        hace()
    } catch (_: Exception) {
        throw Averia(Fallo.Rechazado("No se ha podido guardar en el móvil. Mira si le queda sitio."))
    }
