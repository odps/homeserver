package io.github.odps.homeserver.nucleo

import java.time.Duration
import java.time.Instant
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.Transient
import kotlinx.serialization.builtins.MapSerializer
import kotlinx.serialization.builtins.serializer
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.decodeFromJsonElement
import kotlinx.serialization.json.put

/** Un artículo guardado, sin su texto. */
@Serializable
data class LeerFila(
    val id: String,
    val rev: Long = 0,
    @SerialName("title") val titulo: String = "",
    @SerialName("site") val sitio: String = "",
    /** La del original. */
    @SerialName("url") val enlace: String = "",
    /** ready, queued o failed; uno que no se conozca, como queued. */
    @SerialName("state") val estado: String = "",
    val error: String? = null,
    /** 0: no se sabe. */
    @SerialName("minutes") val minutos: Int = 0,
    @SerialName("excerpt") val extracto: String? = null,
    @SerialName("saved_at") @Serializable(Hora::class) val guardado: Instant,
    /** Cuándo se bajó el texto: con otra hora, es otro texto. */
    @SerialName("text_at") @Serializable(Hora::class) val textoDe: Instant? = null,
    @SerialName("read") val leido: Boolean = false,
    @SerialName("archived") val archivado: Boolean = false,
) {
    val listo get() = estado == "ready"
    val fallido get() = estado == "failed"
}

/** Un enlace que aún no ha llegado al servidor. [saliendo]: puede que sí, y ya no se puede descartar. */
data class LeerPorGuardar(val enlace: String, val titulo: String?, val saliendo: Boolean)

/** Pendientes y archivo van juntos: archivar es cambiar una fila, también sin red. */
@Serializable
data class LeerLista(
    /** De la más nueva a la más vieja. */
    val filas: List<LeerFila> = emptyList(),
    /** De todos los pendientes, también los que no han bajado. */
    val sinLeer: Int = 0,
    val masPendientes: Boolean = false,
    val masArchivo: Boolean = false,
    @Transient val porGuardar: List<LeerPorGuardar> = emptyList(),
) {
    val pendientes get() = filas.filter { !it.archivado }
    val archivo get() = filas.filter { it.archivado }
}

@Serializable
data class LeerArticulo(
    @SerialName("author") val autor: String? = null,
    /** AAAA-MM-DD. */
    @SerialName("published") val publicado: String? = null,
    @SerialName("lang") val idioma: String = "",
    @SerialName("truncated") val cortado: Boolean = false,
    @SerialName("blocks") val bloques: List<LeerBloque> = emptyList(),
)

/** Un trozo del texto. Es texto plano: un `<b>` que salga es que el artículo habla de eso. */
@Serializable
data class LeerBloque(
    /** p, h2, h3, ul, ol, quote, pre o caption; uno que no se conozca, como p. */
    @SerialName("type") val tipo: String = "p",
    @SerialName("text") val texto: String? = null,
    @SerialName("items") val cosas: List<String> = emptyList(),
)

/** Por dónde se iba. [trozo]: el primero que se veía, y [tapado], lo que ya no se veía de él, en píxeles. [parte]: cuánto del texto se había visto, de 0 a 1. */
@Serializable
data class LeerSitio(val trozo: Int, val parte: Float, val tapado: Int = 0) {
    /** Cuándo se leyó, en milisegundos; 0, no se apuntó. Fuera de la comparación: el mismo sitio más tarde es el mismo sitio. */
    var hora: Long = 0
        internal set
}

@Serializable
private class LeerPagina(
    val items: List<LeerFila> = emptyList(),
    @SerialName("next_cursor") val siguiente: String? = null,
    @SerialName("unread") val sinLeer: Int = 0,
)

@Serializable
private class LeerUno(val item: LeerArticulo)

private const val MARCA = "item.mark"
private const val QUITA = "item.delete"
private const val SITIOS = "leer-sitios"
private const val PENDIENTES = 200 // por página: casi siempre, todos
private const val ARCHIVADOS = 50
private const val SE_BAJAN = 30
private const val TEXTOS = 60 // los que se bajan solos y otros tantos abiertos a mano
private val PARA_DESHACER = Duration.ofSeconds(12) // algo más de lo que está el botón
private val formaSitios = MapSerializer(String.serializer(), LeerSitio.serializer())

/** Contrato: `api/fixtures/leer/`. Guardar un enlace es de [Homeserver.guarda]. */
class Leer internal constructor(casa: Homeserver) : AppConCola(casa, "leer", sonda = "item.list") {
    @Volatile private var paginas = 1

    @Volatile private var paginasArchivo = 1

    val lista = lectura("lista", LeerLista.serializer(), ::con, vacio = LeerLista()) { baja() }

    // La clave lleva la hora del texto: para saber si vale el que hay no hace falta abrirlo.
    private val textos = familia("texto", LeerArticulo.serializer(), TEXTOS) { clave ->
        pide("item.get", LeerUno.serializer(), deUna = true) { put("id", clave.substringBefore(' ')) }.item
    }
    private val bajando = Mutex()
    private val abriendo = Mutex() // aparte: el que se abre no espera a los demás
    private val donde = MutableStateFlow(emptyMap<String, LeerSitio>())

    /** Por dónde se iba en cada uno, por su id. Solo lo sabe este móvil. */
    val sitios: StateFlow<Map<String, LeerSitio>> = donde.asStateFlow()

    // ---- Leer ----

    private suspend fun baja(): LeerLista {
        val p = baja(archivo = false, paginas)
        val a = baja(archivo = true, paginasArchivo)
        // Uno que se archive entre las dos peticiones viene en ambas.
        val filas = (p.items + a.items).groupBy { it.id }.map { (_, f) -> f.maxBy { it.rev } }
        return LeerLista(filas.sortedByDescending { it.guardado }, p.sinLeer, p.siguiente != null, a.siguiente != null)
    }

    /** Todas desde la primera, y no solo la que falta: si la primera ha cambiado, las demás ya no valen. */
    private suspend fun baja(archivo: Boolean, cuantas: Int): LeerPagina {
        var toda = LeerPagina()
        for (i in 1..cuantas) {
            val una = pide("item.list", LeerPagina.serializer()) {
                put("limit", if (archivo) ARCHIVADOS else PENDIENTES)
                if (archivo) put("archived", true)
                toda.siguiente?.let { put("cursor", it) }
            }
            toda = LeerPagina(toda.items + una.items, una.siguiente, una.sinLeer)
            if (una.siguiente == null) break
        }
        return toda
    }

    /** Al llegar abajo, con [LeerLista.masPendientes] o [LeerLista.masArchivo]. */
    suspend fun mas(archivo: Boolean): Boolean {
        if (archivo) paginasArchivo++ else paginas++
        val bien = lista.pide() == Lectura.Sale.BIEN
        if (!bien) if (archivo) paginasArchivo-- else paginas--
        return bien
    }

    private fun clave(f: LeerFila) = "${f.id} ${f.textoDe}"

    fun texto(f: LeerFila): Dato<LeerArticulo> = textos[clave(f)]

    /** Los que se pueden leer sin red, por su id. */
    suspend fun enElMovil(): Set<String> = textos.guardadas().mapTo(HashSet()) { it.substringBefore(' ') }

    /** El texto de [f], si no está ya. */
    suspend fun trae(f: LeerFila): Boolean {
        val t = textos[clave(f)]
        if (t.loGuardado() != null) return true // sin esperar a otro que esté bajando
        if (abriendo.withLock { t.loGuardado() != null || t.pide() == Lectura.Sale.BIEN }) return true
        if (t.estado.value.fallo == Fallo.NoEsta) lista.refresca()
        return false
    }

    /**
     * Baja de uno en uno el texto de lo que hay sin leer, para cuando no haya red, y tira el que ya
     * no hace falta. Para después de cada [lista] nueva.
     */
    suspend fun preparaTextos() = bajando.withLock {
        lista.loGuardado()
        val e = lista.estado.value
        val v = e.valor?.takeIf { e.de != null } ?: return@withLock
        val tengo = textos.guardadas()
        val valen = v.pendientes.filter { it.listo }.mapTo(HashSet(), ::clave)
        // Lo de uno que se acaba de archivar o quitar espera a que se sepa que ha salido.
        textos.quita(tengo.filter { it !in valen && it.substringBefore(' ') !in porMandar.value })
        var mal = 0 // uno que falle no deja sin los demás; dos seguidos, es que no hay servidor
        for (f in v.pendientes.filter { it.listo && !it.leido }.take(SE_BAJAN)) {
            val t = textos[clave(f)]
            if (clave(f) in tengo) continue
            if (t.pide() == Lectura.Sale.BIEN || t.estado.value.fallo == Fallo.NoEsta) mal = 0 else if (++mal == 2) break
        }
    }

    // ---- Por dónde iba ----

    suspend fun leeSitios() = casa.enLocal {
        donde.value = casa.almacen.lee(SITIOS)?.let { runCatching { json.decodeFromString(formaSitios, it.decodeToString()) }.getOrNull() }.orEmpty()
    }

    /** null: por el principio, o acabado. */
    suspend fun quedaEn(id: String, sitio: LeerSitio?) = casa.enLocal {
        if (casa.vinculo.value == null) return@enLocal
        // Uno que se acaba de quitar aún puede volver.
        val hay = lista.estado.value.valor?.filas.orEmpty().mapTo(HashSet(porMandar.value)) { it.id }
        val nuevos = (donde.value - id + listOfNotNull(sitio?.copy()?.let { it.hora = casa.reloj.millis(); id to it })).filterKeys { it in hay }
        if (nuevos == donde.value) return@enLocal
        donde.value = nuevos
        siSePuede { casa.almacen.guarda(SITIOS, json.encodeToString(formaSitios, nuevos).toByteArray()) }
    }

    // ---- Escribir ----

    suspend fun lee(id: String, leido: Boolean) = marca(id, leido, null)

    /** Archivar lo da por leído. */
    suspend fun archiva(id: String) = marca(id, leido = true, archivado = true)

    /** Sigue leído, si lo estaba. */
    suspend fun aPendientes(id: String) = marca(id, null, archivado = false)

    /** Lo deja como estaba en [antes]. */
    suspend fun comoEstaba(antes: LeerFila) = marca(antes.id, antes.leido, antes.archivado)

    private suspend fun marca(id: String, leido: Boolean?, archivado: Boolean?) {
        escribe(MARCA, id, junta = "") {
            put("id", id)
            put("at", casa.reloj.instant().toString())
            leido?.let { put("read", it) }
            archivado?.let { put("archived", it) }
        }
    }

    /** Se borra de verdad, así que tarda un poco en salir: mientras, vale [noQuita]. */
    suspend fun quita(id: String) {
        escribe(QUITA, id, Papel.QUITA, espera = PARA_DESHACER) { put("id", id) }
    }

    /** false: ya se ha borrado. */
    suspend fun noQuita(id: String): Boolean = deshaz(QUITA, id)

    /** Descarta un enlace por guardar. false: ya ha salido. */
    suspend fun noGuarda(enlace: String): Boolean = casa.noGuarda(enlace)

    /** Cómo llamar a lo que se rechazó. */
    fun nombreDe(r: Rechazada): String = r.cuerpo.texto("title") ?: r.cuerpo.texto("url")
        ?: lista.estado.value.valor?.filas?.find { it.id == r.cosa }?.titulo ?: "Un artículo"

    // ---- Cómo queda ----

    private fun con(v: LeerLista, e: Escritura): LeerLista {
        val r = e.respuesta
        return when (e.op.substringAfter('/')) {
            MARCA -> {
                val ahora = v.filas.find { it.id == e.cosa }
                if (r == null) {
                    v.con(v.filas.map {
                        if (it.id != e.cosa) it
                        else it.copy(leido = if ("read" in e.cuerpo) e.si("read") else it.leido, archivado = if ("archived" in e.cuerpo) e.si("archived") else it.archivado)
                    })
                } else {
                    val dice = (r["item"] as? JsonObject)?.let { json.decodeFromJsonElement(LeerFila.serializer(), it) }
                    when {
                        dice == null -> v.sin(e.cosa) // se borró en otro sitio
                        ahora != null && ahora.rev > dice.rev -> v
                        else -> v.con((v.filas.filter { it.id != dice.id } + dice).sortedByDescending { it.guardado })
                    }
                }
            }
            QUITA -> v.sin(e.cosa)
            // Una que ya ha salido no dice qué ha pasado: la lista se pide otra vez.
            "item.save" -> {
                val url = e.texto("url")
                if (url == null || mias().none { it.id == e.id } || v.pendientes.any { it.enlace == url }) v
                else v.copy(porGuardar = v.porGuardar.filter { it.enlace != url } + LeerPorGuardar(url, e.texto("title"), e.salio))
            }
            else -> v
        }
    }

    private fun LeerLista.sin(id: String?) = con(filas.filter { it.id != id })

    private fun LeerLista.con(nuevas: List<LeerFila>): LeerLista {
        fun cuenta(f: List<LeerFila>) = f.count { !it.archivado && !it.leido }
        return copy(filas = nuevas, sinLeer = maxOf(0, sinLeer + cuenta(nuevas) - cuenta(filas)))
    }
}
