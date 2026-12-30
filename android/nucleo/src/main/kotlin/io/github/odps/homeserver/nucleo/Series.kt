package io.github.odps.homeserver.nucleo

import java.io.IOException
import java.time.Instant
import java.time.LocalDate
import java.time.ZoneId
import java.util.concurrent.ConcurrentHashMap
import kotlinx.coroutines.CoroutineStart
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.coroutineScope
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.add
import kotlinx.serialization.json.decodeFromJsonElement
import kotlinx.serialization.json.longOrNull
import kotlinx.serialization.json.put
import kotlinx.serialization.json.putJsonArray

/** Los días de los capítulos son los de Madrid, esté donde esté el móvil. */
val SeriesZona: ZoneId = ZoneId.of("Europe/Madrid")

private const val MARCA = "show.mark"
private const val ESTADO = "show.state"
private const val SIGUIENTES = 10 // los que manda el servidor en cada fila, como mucho
private const val FICHAS = 20
private const val CARTELES = 20L shl 20

/** Lo que dice la persona de una serie. */
enum class SeriesEstado(val clave: String, val nombre: String) {
    VIENDO("watching", "Viendo"),
    QUIERO("pending", "Quiero verla"),
    PAUSA("paused", "En pausa"),
    TERMINADA("done", "Terminada"),
    ABANDONADA("abandoned", "Abandonada"),
}

@Serializable
data class SeriesCapitulo(
    val id: Long,
    @SerialName("season") val temporada: Int = 0,
    @SerialName("number") val numero: Int = 0,
    @SerialName("name") val nombre: String? = null,
    /** AAAA-MM-DD. */
    @SerialName("day") val dia: String? = null,
    @SerialName("at") @Serializable(Hora::class) val hora: Instant? = null,
    @SerialName("watched") val visto: Boolean = false,
) {
    /** «3x04». */
    val codigo get() = "${temporada}x${"$numero".padStart(2, '0')}"

    fun haSalido(ahora: Instant) = hora?.let { it <= ahora } ?: (dia != null && dia <= hoyEnSeries(ahora))

    /** Para ordenar por cuándo sale. Sin hora, al principio de su día. */
    internal val sale: Instant
        get() = hora ?: runCatching { LocalDate.parse(dia).atStartOfDay(SeriesZona).toInstant() }.getOrDefault(Instant.MAX)
}

private fun hoyEnSeries(ahora: Instant) = ahora.atZone(SeriesZona).toLocalDate().toString()

private val enOrden = compareBy<SeriesCapitulo>({ it.temporada }, { it.numero }, { it.id })

@Serializable
data class SeriesFila(
    val id: String,
    val rev: Long = 0,
    @SerialName("name") val nombre: String,
    @SerialName("state") val estado: String = "",
    /** El de la serie: running, ended, undecided o development. */
    @SerialName("status") val emision: String? = null,
    @SerialName("rating") val valoracion: Int? = null,
    /** Qué cartel es: cambia con él. */
    @SerialName("poster") val cartel: String? = null,
    @SerialName("watched_count") val vistos: Int = 0,
    @SerialName("aired_count") val emitidos: Int = 0,
    @SerialName("left_count") val quedaban: Int = 0,
    @SerialName("next") val siguientes: List<SeriesCapitulo> = emptyList(),
    /** Aquí se han quitado de [siguientes], y detrás había más. */
    val cortada: Boolean = false,
    // Solo en su ficha.
    @SerialName("network") val canal: String? = null,
    @SerialName("genres") val generos: List<String> = emptyList(),
    @SerialName("premiered") val estreno: String? = null,
    @SerialName("ended") val final: String? = null,
    @SerialName("runtime_min") val minutos: Int? = null,
    @SerialName("summary") val resumen: String? = null,
    @SerialName("note") val nota: String? = null,
    val url: String? = null,
) {
    /** null: uno que esta versión no conoce. */
    val comoVa get() = SeriesEstado.entries.find { it.clave == estado }
    val acabada get() = emision == "ended"

    fun teToca(ahora: Instant) = siguientes.firstOrNull { it.haSalido(ahora) }
    fun proximo(ahora: Instant) = siguientes.firstOrNull { !it.haSalido(ahora) }

    /** Los que han salido y no ha visto. Si están todos en [siguientes], también vale días después. */
    fun quedan(ahora: Instant): Int = siguientes.count { it.haSalido(ahora) }.let { if (cortada || siguientes.size >= SIGUIENTES) maxOf(it, quedaban) else it }
}

@Serializable
data class SeriesEstreno(@SerialName("show_id") val serie: String, @SerialName("episode") val capitulo: SeriesCapitulo)

@Serializable
data class SeriesLista(@SerialName("shows") val series: List<SeriesFila> = emptyList(), @SerialName("upcoming") val estrenos: List<SeriesEstreno> = emptyList()) {
    /** Lo que depende de la hora, para que siga bien sin red. */
    fun ahora(ahora: Instant): SeriesAhora {
        val viendo = series.filter { it.comoVa == SeriesEstado.VIENDO }.map { SeriesTeToca(it, it.teToca(ahora), it.quedan(ahora)) }
        val nombres = series.associateBy { it.id }
        val hoy = hoyEnSeries(ahora)
        return SeriesAhora(
            // Arriba, lo más reciente. La que no tiene capítulo es una de la que se han marcado muchos sin red.
            viendo.filter { it.quedan > 0 }.sortedByDescending { it.capitulo?.sale ?: Instant.MIN },
            viendo.filter { it.quedan == 0 }.map { it.serie }.sortedBy { it.proximo(ahora)?.sale ?: Instant.MAX },
            estrenos.filter { (it.capitulo.dia ?: "") >= hoy }.mapNotNull { e -> nombres[e.serie]?.takeIf { it.comoVa != SeriesEstado.ABANDONADA }?.let { SeriesSale(it, e.capitulo) } }
                .groupBy { it.capitulo.dia!! },
        )
    }
}

class SeriesTeToca(val serie: SeriesFila, val capitulo: SeriesCapitulo?, val quedan: Int)
class SeriesSale(val serie: SeriesFila, val capitulo: SeriesCapitulo)

/** La pantalla de Ahora. [proximos]: por día. */
class SeriesAhora(val teToca: List<SeriesTeToca>, val alDia: List<SeriesFila>, val proximos: Map<String, List<SeriesSale>>)

@Serializable
data class SeriesFicha(@SerialName("show") val serie: SeriesFila, @SerialName("episodes") val capitulos: List<SeriesCapitulo> = emptyList()) {
    /** Su fila, con las cuentas hechas con todos los capítulos. */
    val fila: SeriesFila by lazy {
        serie.copy(vistos = capitulos.count { it.visto }, siguientes = capitulos.filter { !it.visto && it.dia != null }, quedaban = 0, cortada = false)
    }

    /** Los que hay que marcar para tener vistos hasta [este], con él. */
    fun hasta(este: SeriesCapitulo, ahora: Instant) =
        capitulos.filter { !it.visto && (it.id == este.id || it.haSalido(ahora) && enOrden.compare(it, este) < 0) }
}

/** Un toque: cómo quedan [capitulos], que antes estaban al revés. [serie]: como estaba. */
class SeriesMarca(val serie: SeriesFila, val capitulos: List<SeriesCapitulo>, val visto: Boolean = true)

/** Contrato: `api/fixtures/series/`. */
class Series internal constructor(casa: Homeserver) : AppConCola(casa, "series", sonda = "show.list") {
    val lista = lectura("lista", SeriesLista.serializer(), ::con) { pide("show.list", SeriesLista.serializer()) }
    val fichas = familia("ficha", SeriesFicha.serializer(), tope = FICHAS, ::con) { id -> pide("show.get", SeriesFicha.serializer(), deUna = true) { put("id", id) } }

    // Los que se han tocado: al desmarcar uno vuelve a la fila, y en la cola solo está su número.
    private val tocados = ConcurrentHashMap<Long, SeriesCapitulo>()

    suspend fun marca(m: SeriesMarca) {
        manda(m.serie.id, m.capitulos, m.visto)
    }

    /** Lo contrario, y solo con los que cambió. Si no había salido, no se manda nada. */
    suspend fun deshaz(m: SeriesMarca) {
        val id = m.serie.id
        val ultima = casa.enLocal { mias().lastOrNull { it.op == "series/$MARCA" && it.cosa == id } }
            ?.takeIf { it.si("watched") == m.visto && it.capitulos() == m.capitulos.numeros() }
        if (ultima?.salio == false && deshaz(MARCA, id)) return
        // Al marcar, el servidor cambia solo el estado (la acabada, a terminada), y al desmarcar no lo devuelve.
        val antes = m.serie.comoVa
        val queda = lista.loGuardado()?.series?.find { it.id == id }?.comoVa
        val solo = m.visto && (queda == SeriesEstado.TERMINADA || queda == SeriesEstado.VIENDO && antes == SeriesEstado.QUIERO)
        val quizas = when { // aún no se sabe
            queda != antes -> false
            m.visto -> ultima != null && m.serie.acabada && m.capitulos.numeros().containsAll(m.serie.siguientes.numeros())
            // Deshacer un desmarcar es marcar.
            else -> antes == SeriesEstado.QUIERO || m.serie.acabada && antes != SeriesEstado.TERMINADA && antes != SeriesEstado.ABANDONADA
        }
        coroutineScope {
            // A la vez a la cola: si la app muere esperando a la red, no se queda en «Terminada» con uno sin ver.
            launch(start = CoroutineStart.UNDISPATCHED) { manda(id, m.capitulos, !m.visto) }
            if (antes != null && (queda != antes && solo || quizas)) estado(id, antes)
        }
    }

    private suspend fun manda(id: String, capitulos: List<SeriesCapitulo>, visto: Boolean): JsonObject? {
        if (capitulos.isEmpty()) return null
        capitulos.forEach { tocados[it.id] = it.copy(visto = false) }
        return escribe(MARCA, id) {
            put("id", id)
            putJsonArray("episode_ids") { capitulos.forEach { add(it.id) } }
            put("watched", visto)
        }
    }

    suspend fun estado(id: String, estado: SeriesEstado) {
        escribe(ESTADO, id, junta = "") {
            put("id", id)
            put("state", estado.clave)
        }
    }

    /** El cartel, en JPEG; null si no tiene. Se guarda, y no se vuelve a pedir hasta que cambia. */
    suspend fun cartel(s: SeriesFila): Result<ByteArray?> = intenta {
        val cual = s.cartel ?: return@intenta null
        val r = casa.ficheros.baja("series/file/poster/${s.id}", "series", version = cual, tope = CARTELES)
        r.fallo()?.let { return if (it == Fallo.NoEsta) Result.success(null) else Result.failure(ErrorHomeserver(it)) }
        try {
            withContext(Dispatchers.IO) { r.getOrThrow().flujo().use { it.readBytes() } }
        } catch (_: IOException) {
            null
        }
    }

    // Ya no la sigue: no hay nada que contar.
    override fun alRechazar(e: Escritura, r: Rechazada) = if (r.codigo == "not_found") TrasElNo.Tira else super.alRechazar(e, r)

    private fun List<SeriesCapitulo>.numeros() = mapTo(HashSet()) { it.id }
    private fun Escritura.capitulos(): Set<Long> = (cuerpo["episode_ids"] as? JsonArray).orEmpty().mapNotNullTo(HashSet()) { (it as? JsonPrimitive)?.longOrNull }
    private fun JsonObject.fila(): SeriesFila? = get("show")?.let { runCatching { json.decodeFromJsonElement(SeriesFila.serializer(), it) }.getOrNull() }

    private fun con(v: SeriesLista, e: Escritura): SeriesLista {
        val r = e.respuesta
        if (r != null && "show" !in r) return SeriesLista(v.series.filter { it.id != e.cosa }, v.estrenos.filter { it.serie != e.cosa })
        val nueva = r?.fila()
        val ids = if (e.op == "series/$MARCA") e.capitulos() else emptySet()
        return SeriesLista(
            v.series.map { s ->
                when {
                    s.id != e.cosa -> s
                    // La respuesta de algo repetido es la de la primera vez.
                    nueva != null -> if (s.rev > nueva.rev) s else nueva
                    e.op == "series/$ESTADO" -> s.copy(estado = e.texto("state")!!)
                    e.si("watched") -> s.sin(ids)
                    else -> s.con(ids)
                }
            },
            v.estrenos.map { if (it.serie == e.cosa && it.capitulo.id in ids) it.copy(capitulo = it.capitulo.copy(visto = e.si("watched"))) else it },
        )
    }

    private fun SeriesFila.sin(ids: Set<Long>): SeriesFila {
        val estos = siguientes.filter { it.id in ids }
        // Si no está ninguno, puede que el servidor ya lo haya hecho. Si ya se han quitado de aquí, no: van en orden.
        if (estos.isEmpty() && !cortada) return this
        val hayMas = cortada || siguientes.size >= SIGUIENTES
        // «Hasta aquí» puede pasar de los que se conocen.
        val cuantos = if (hayMas) ids.size else estos.size
        val ahora = casa.reloj.instant()
        return copy(
            siguientes = siguientes - estos.toSet(), vistos = vistos + cuantos, quedaban = maxOf(quedaban - cuantos + estos.count { !it.haSalido(ahora) }, 0),
            cortada = hayMas, estado = alMarcar(estado),
        )
    }

    private fun SeriesFila.con(ids: Set<Long>): SeriesFila {
        // Si la app se ha cerrado desde entonces, los dice su ficha.
        val enFicha = if (tocados.keys.containsAll(ids)) emptyMap() else fichas[id].run { carga(); estado.value.valor }?.capitulos.orEmpty().associateBy { it.id }
        val hayMas = cortada || siguientes.size >= SIGUIENTES
        val vuelven = ids.mapNotNull { tocados[it] ?: enFicha[it]?.copy(visto = false) }.filter { c ->
            // Detrás del último no se sabe si ya se contaba.
            c.dia != null && siguientes.none { it.id == c.id } && (!hayMas || siguientes.isEmpty() || enOrden.compare(c, siguientes.last()) < 0)
        }
        if (vuelven.isEmpty()) return this
        val ahora = casa.reloj.instant()
        return copy(
            siguientes = (siguientes + vuelven).sortedWith(enOrden), vistos = maxOf(vistos - vuelven.size, 0),
            quedaban = quedaban + vuelven.count { it.haSalido(ahora) }, cortada = hayMas,
        )
    }

    private fun alMarcar(estado: String) = if (estado == SeriesEstado.QUIERO.clave) SeriesEstado.VIENDO.clave else estado

    /** Aquí lo marcado se queda puesto al salir: la respuesta solo trae la fila. */
    private fun con(f: SeriesFicha, e: Escritura): SeriesFicha {
        if (e.cosa != f.serie.id) return f
        val nueva = e.respuesta?.fila()
        val como = when {
            nueva != null -> if (f.serie.rev > nueva.rev) f.serie else f.serie.copy(rev = nueva.rev, estado = nueva.estado, emision = nueva.emision, valoracion = nueva.valoracion, cartel = nueva.cartel)
            e.op == "series/$ESTADO" -> f.serie.copy(estado = e.texto("state")!!)
            e.si("watched") -> f.serie.copy(estado = alMarcar(f.serie.estado))
            else -> f.serie
        }
        val ids = if (e.op == "series/$MARCA") e.capitulos() else emptySet()
        return f.copy(serie = como, capitulos = f.capitulos.map { if (it.id in ids) it.copy(visto = e.si("watched")) else it })
    }
}
