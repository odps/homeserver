package io.github.odps.homeserver.nucleo

import java.text.Normalizer
import java.time.Duration
import java.time.Instant
import java.util.UUID
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.update
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.decodeFromJsonElement
import kotlinx.serialization.json.doubleOrNull
import kotlinx.serialization.json.put

@Serializable
enum class LibroEstado(internal val id: String) {
    @SerialName("pending") PENDIENTE("pending"),
    @SerialName("reading") LEYENDO("reading"),
    @SerialName("read") LEIDO("read"),
}

/** Por dónde va. [lugar] es un EPUB CFI, el mismo que guarda y abre la web. */
@Serializable
data class LibroSitio(
    @SerialName("location") val lugar: String,
    /** De 0 a 1. */
    @SerialName("fraction") val parte: Double = 0.0,
    @SerialName("label") val texto: String? = null,
    @SerialName("device_id") val aparato: String = "",
    /** El nombre del aparato en el que se leyó. */
    @SerialName("device") val donde: String = "",
    @SerialName("at") @Serializable(with = Hora::class) val hora: Instant,
)

/** Lo que va de [sinopsis] en adelante solo viene con la ficha. */
@Serializable
data class Libro(
    val id: String,
    @SerialName("title") val titulo: String = "",
    @SerialName("authors") val autores: List<String> = emptyList(),
    @SerialName("series") val serie: String? = null,
    @SerialName("series_index") val numero: Double? = null,
    @SerialName("format") val formato: String = "",
    @SerialName("size_bytes") val tamano: Long = 0,
    @SerialName("sha256") val huella: String = "",
    /** Cambia cuando cambia la portada; sin él, no tiene. */
    @SerialName("cover") val portada: String? = null,
    @SerialName("status") val estado: LibroEstado = LibroEstado.PENDIENTE,
    @SerialName("progress") val sitio: LibroSitio? = null,
    /** Su página en la web. */
    @SerialName("path") val ruta: String = "",
    @SerialName("description") val sinopsis: String = "",
    @SerialName("genres") val generos: List<String> = emptyList(),
    @SerialName("publisher") val editorial: String = "",
    @SerialName("published") val publicado: String = "",
) {
    /** Se lee aquí. Lo demás, en la web. */
    val seLee get() = formato in SE_LEEN

    /** Se ha llegado al final: lo que se enseña es 100 %. */
    val acabado get() = (sitio?.parte ?: 0.0) >= .995
}

private val SE_LEEN = setOf("epub", "mobi", "azw3", "fb2", "fbz", "pdf", "cbz")

@Serializable
data class LibroCapitulo(@SerialName("number") val numero: Double = 0.0, @SerialName("title") val titulo: String = "")

/** Un cómic por capítulos: se sigue aquí y se lee en la web. */
@Serializable
data class LibroSerie(
    @SerialName("title") val titulo: String = "",
    @SerialName("last_read") val leido: Double? = null,
    @SerialName("next") val toca: LibroCapitulo? = null,
    @SerialName("unread") val sinLeer: Int = 0,
    @SerialName("path") val ruta: String = "",
)

@Serializable
data class LibrosInicio(@SerialName("reading") val leyendo: List<Libro> = emptyList(), val series: List<LibroSerie> = emptyList())

@Serializable
data class LibrosLista(@SerialName("items") val libros: List<Libro> = emptyList(), @SerialName("next_cursor") internal val sigue: String? = null)

@Serializable
data class LibroFicha(@SerialName("book") val libro: Libro)

/** Cómo le gusta leer. Es de este móvil: la web tiene los suyos. */
@Serializable
data class LibrosAjustes(
    /** «claro», «sepia» u «oscuro»; null, como la app. */
    val tema: String? = null,
    /** En tanto por ciento. */
    val letra: Int = 100,
)

/**
 * Lo que tiene a medias, lo último leído primero. [LibrosInicio] trae veinte como mucho, por cuándo se leyeron: uno
 * marcado «leyendo» que aún no se ha abierto puede no caber, y sale de la biblioteca, al final.
 */
fun aMedias(inicio: LibrosInicio?, biblioteca: LibrosLista?): List<Libro> {
    val estan = inicio?.leyendo.orEmpty()
    val ids = estan.mapTo(HashSet()) { it.id }
    return (estan + biblioteca?.libros.orEmpty().filter { it.estado == LibroEstado.LEYENDO && it.id !in ids }).sortedByDescending { it.sitio?.hora ?: Instant.EPOCH }
}

enum class LibrosOrden { RECIENTES, TITULO, AUTOR }

/** Los que tienen todas las palabras de [texto] en el título, la autoría o la serie, sin mirar tildes. */
fun List<Libro>.busca(texto: String, orden: LibrosOrden): List<Libro> {
    val palabras = texto.llano().split(' ').filter { it.isNotEmpty() }
    val hay = filter { l -> palabras.isEmpty() || (listOfNotNull(l.titulo, l.serie) + l.autores).joinToString(" ").llano().let { t -> palabras.all { it in t } } }
    return when (orden) {
        LibrosOrden.RECIENTES -> hay // como llegan: del último añadido al primero
        LibrosOrden.TITULO -> hay.ordena(compareBy { it[0] }) { listOf(it.titulo.llano()) }
        LibrosOrden.AUTOR -> hay.ordena(compareBy({ it[0] }, { it[1] }, { it[2] }, { it[3] })) {
            listOf(it.autores.firstOrNull()?.llano() ?: "\uffff", it.serie?.llano().orEmpty(), it.numero ?: 0.0, it.titulo.llano())
        }
    }
}

/** Quitar las tildes cuesta: una vez por libro y no una por comparación, que esto va en el hilo de la pantalla. */
private fun List<Libro>.ordena(orden: Comparator<List<Comparable<*>>>, clave: (Libro) -> List<Comparable<*>>) =
    map { clave(it) to it }.sortedWith { a, b -> orden.compare(a.first, b.first) }.map { it.second }

private val TILDES = Regex("\\p{Mn}+")
private fun String.llano() = Normalizer.normalize(this, Normalizer.Form.NFD).replace(TILDES, "").lowercase()

private const val LIBRO = "libros/file/book/"
private const val PORTADA = "libros/file/cover/"
private const val AJUSTES = "libros-lector"
private const val APARATO = "libros-aparato"
private const val PORTADAS = 80L shl 20 // lo que ocupan todas, como mucho
private const val CADA = 30_000L // leyendo, cada cuánto sale la posición
private const val MAX_LUGAR = 2000

/** Contrato: `api/fixtures/libros/`. */
class Libros internal constructor(casa: Homeserver) : AppConCola(casa, "libros", sonda = "library.get") {
    // Lo que se escribe contesta el libro entero: no hace falta volver a pedir todo tras cada página ([Lectura.mirada]).

    /** Lo que está a medias y las series que sigue. */
    val inicio: Lectura<LibrosInicio> = lectura("inicio", LibrosInicio.serializer(), ::con) {
        pide("library.get", LibrosInicio.serializer()).also { noLoRepite(inicio) }
    }

    /** Todos, del último añadido al primero. */
    val biblioteca: Lectura<LibrosLista> = lectura("biblioteca", LibrosLista.serializer(), ::con) {
        todos().also {
            noLoRepite(biblioteca)
            // Uno que ya no sale se ha borrado, o ya no se comparte.
            val ids = it.libros.flatMapTo(HashSet()) { l -> listOf(LIBRO + l.id, PORTADA + l.id) }
            casa.ficheros.quita { r -> (r.startsWith(LIBRO) || r.startsWith(PORTADA)) && r !in ids }
        }
    }

    val fichas: Familia<LibroFicha> = familia("ficha", LibroFicha.serializer(), tope = 60, { f, e -> f.copy(libro = f.libro.con(e) ?: f.libro) }) { id ->
        pide("book.get", LibroFicha.serializer(), deUna = true) { put("id", id) }.also { noLoRepite(fichas[id]) }
    }

    private fun noLoRepite(l: Lectura<*>) {
        l.mirada = false
    }

    private suspend fun todos(): LibrosLista {
        val van = LinkedHashMap<String, Libro>()
        var cursor: String? = null
        do {
            val p = pide("book.list", LibrosLista.serializer()) {
                put("limit", 200)
                cursor?.let { put("cursor", it) }
            }
            p.libros.forEach { van[it.id] = it }
            val otro = p.sigue.takeIf { it != cursor }
            cursor = otro
        } while (otro != null)
        return LibrosLista(van.values.toList())
    }

    // ---- Leer ----

    /** El libro según lo último que se sabe, con la posición más reciente, también la que no ha querido el servidor. */
    suspend fun libro(id: String): Libro? {
        fun una(l: Lectura<*>, x: Libro?) = x?.let { (l.estado.value.de ?: Instant.EPOCH) to it }
        val vistos = listOfNotNull(
            una(fichas[id], fichas[id].loGuardado()?.libro),
            una(biblioteca, biblioteca.loGuardado()?.libros?.find { it.id == id }),
            una(inicio, inicio.loGuardado()?.leyendo?.find { it.id == id }),
        )
        val mias = casa.enLocal { mias().filter { it.op == "libros/progress.save" && it.cosa == id }.mapNotNull { it.sitio() } }
        val l = vistos.maxByOrNull { it.first }?.second ?: return null
        return l.copy(sitio = (vistos.mapNotNull { it.second.sitio } + mias).maxByOrNull { it.hora })
    }

    /**
     * Va por ahí. Se apunta en el disco cada vez, y sale cada medio minuto como mucho; el resto, con
     * [acaba]. Solo cuando la persona pasa página: abrir un libro no es leerlo, y taparía lo que se
     * haya leído en otro aparato. [ya]: la última, al cerrarlo.
     */
    suspend fun lee(id: String, lugar: String, parte: Double, texto: String?, ya: Boolean = false) {
        // La web no entendería otra cosa: abriría por el principio, y guardaría eso encima.
        if (!lugar.startsWith("epubcfi(/") || lugar.toByteArray().size > MAX_LUGAR || !parte.isFinite()) return
        val aparato = aparato()
        escribe("progress.save", id, junta = "", espera = if (ya) Duration.ZERO else Duration.ofMillis(falta(casa.reloj.millis()))) {
            put("id", id)
            put("location", lugar)
            put("fraction", parte.coerceIn(0.0, 1.0))
            put("label", texto?.trim()?.take(200)?.ifEmpty { null })
            put("device_id", aparato)
            put("device", casa.modelo.take(80).ifBlank { "Móvil" })
            put("at", casa.reloj.instant().toString())
        }
    }

    /** Se cierra el libro o se deja la app: lo que esperaba sale ya. */
    suspend fun acaba(id: String) {
        val hay = casa.enLocal {
            val suyas = mias().filter { it.op == "libros/progress.save" && it.cosa == id && it.noAntes != null }.map { it.id }
            // La misma, y no otra igual detrás: lo que se haya marcado después espera a esta.
            if (suyas.isNotEmpty()) casa.cola.cambia(casa.cola.pendientes.map { if (it.id in suyas) it.copy(noAntes = null) else it })
            suyas.isNotEmpty()
        }
        if (hay) casa.vaciaCola()
    }

    suspend fun marca(id: String, estado: LibroEstado) {
        escribe("book.mark", id, junta = "") {
            put("id", id)
            put("status", estado.id)
            put("at", casa.reloj.instant().toString())
        }
    }

    private var turno = 0L // cuándo salió la última posición, o cuándo sale la siguiente

    @Synchronized
    private fun falta(ahora: Long): Long {
        if (ahora >= turno + CADA || turno - ahora > CADA) turno = ahora
        else if (ahora > turno) turno += CADA
        return turno - ahora
    }

    /** Quién es este móvil para los demás aparatos: uno al azar, no el identificador del móvil. */
    suspend fun aparato(): String = casa.enLocal {
        casa.almacen.lee(APARATO)?.decodeToString() ?: UUID.randomUUID().toString().also {
            // Al cerrarse el lector porque se ha desvinculado, ya no se deja nada.
            if (casa.vinculo.value != null) siSePuede { casa.almacen.guarda(APARATO, it.toByteArray()) }
        }
    }

    suspend fun ajustes(): LibrosAjustes = casa.enLocal {
        casa.almacen.lee(AJUSTES)?.let { runCatching { json.decodeFromString(LibrosAjustes.serializer(), it.decodeToString()) }.getOrNull() } ?: LibrosAjustes()
    }

    suspend fun ajusta(a: LibrosAjustes) = casa.enLocal {
        if (casa.vinculo.value != null) siSePuede { casa.almacen.guarda(AJUSTES, json.encodeToString(LibrosAjustes.serializer(), a).toByteArray()) }
    }

    // ---- En el móvil ----

    private val enCurso = MutableStateFlow(emptyMap<String, Fallo?>())

    /** Los que se están bajando, por su id; con un fallo, los que se han parado. Cuánto va, en [enElMovil]. */
    val bajando: StateFlow<Map<String, Fallo?>> = enCurso.asStateFlow()

    /** Cómo va el fichero de [id], de lo que hay en `ficheros.guardados`. */
    fun enElMovil(id: String, guardados: Map<String, EnElMovil>): EnElMovil? = guardados[LIBRO + id]

    /** Lo baja, o sigue donde se quedó, con su ficha para tenerla sin red. false: ha fallado, y está en [bajando]. */
    suspend fun baja(l: Libro): Boolean {
        enCurso.update { it + (l.id to null) }
        val fallo = casa.ficheros.baja(LIBRO + l.id, "libros", l.huella, l.huella.ifEmpty { null }).onSuccess { it.close() }.fallo()
        // Si ya no está aquí es que lo ha parado la persona.
        enCurso.update { if (fallo == null || fallo == Fallo.Desvinculado) it - l.id else if (l.id in it) it + (l.id to fallo) else it }
        if (fallo == null) fichas[l.id].refresca()
        return fallo == null
    }

    /** Los que se pararon por la red. */
    suspend fun sigueBajando() = enCurso.value.filterValues { it == Fallo.SinRed || it == Fallo.ServidorCaido }.keys.forEach { id -> libro(id)?.let { baja(it) } }

    /** Del móvil; en la biblioteca sigue. */
    suspend fun quitaDelMovil(id: String) {
        enCurso.update { it - id }
        casa.ficheros.quita(LIBRO + id)
    }

    /** El que ya está entero en el móvil. Hay que cerrarlo. */
    suspend fun abre(id: String): Fichero? = casa.ficheros.abre(LIBRO + id)

    suspend fun portada(id: String, cual: String): Result<Fichero> = casa.ficheros.baja(PORTADA + id, "libros-portadas", cual, tope = PORTADAS)

    /** La que ya esté en el móvil, sin pedir nada. Hay que cerrarla. */
    suspend fun portadaGuardada(id: String): Fichero? = casa.ficheros.abre(PORTADA + id)

    // ---- Lo pendiente, encima ----

    private fun con(v: LibrosLista, e: Escritura) = v.copy(libros = v.libros.mapNotNull { if (it.id == e.cosa) it.con(e) else it })

    private fun con(v: LibrosInicio, e: Escritura): LibrosInicio {
        // Uno que se empieza ahora no estaba entre los que se leen.
        val antes = v.leyendo.find { it.id == e.cosa } ?: biblioteca.estado.value.valor?.libros?.find { it.id == e.cosa } ?: Libro(e.cosa ?: return v)
        val otros = v.leyendo.filter { it.id != e.cosa }
        val l = antes.con(e)?.takeIf { it.estado == LibroEstado.LEYENDO && it.titulo.isNotEmpty() } ?: return v.copy(leyendo = otros)
        return v.copy(leyendo = (otros + l).sortedByDescending { it.sitio?.hora ?: Instant.EPOCH })
    }

    /** null: ya no está. */
    private fun Libro.con(e: Escritura): Libro? {
        if (e.cosa != id) return this
        e.respuesta?.let { r ->
            val l = json.decodeFromJsonElement(Libro.serializer(), r["book"] ?: return null)
            return l.copy(sinopsis = sinopsis, generos = generos, editorial = editorial, publicado = publicado)
        }
        return when (e.op) {
            "libros/book.mark" -> copy(estado = LibroEstado.entries.find { it.id == e.texto("status") } ?: estado)
            "libros/progress.save" -> {
                val s = e.sitio() ?: return this
                // Leer lo empieza, pero no quita un «leído». Gana lo que se leyó más tarde.
                copy(estado = if (estado == LibroEstado.PENDIENTE) LibroEstado.LEYENDO else estado, sitio = if (sitio == null || s.hora >= sitio.hora) s else sitio)
            }
            else -> this
        }
    }

    private fun Escritura.sitio(): LibroSitio? = LibroSitio(
        texto("location") ?: return null, (cuerpo["fraction"] as? JsonPrimitive)?.doubleOrNull ?: 0.0, texto("label"),
        texto("device_id").orEmpty(), texto("device").orEmpty(), hora("at") ?: return null,
    )
}
