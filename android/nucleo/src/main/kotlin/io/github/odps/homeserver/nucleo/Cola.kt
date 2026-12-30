package io.github.odps.homeserver.nucleo

import java.time.Instant
import java.util.UUID
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.serialization.Serializable
import kotlinx.serialization.Transient
import kotlinx.serialization.builtins.ListSerializer
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.booleanOrNull
import kotlinx.serialization.json.contentOrNull

internal object Op {
    const val MARCA = "noticias/item.mark"
    const val LEE_AVISO = "hub/notice.read"
    const val QUITA_AVISO = "hub/notice.delete"
    const val HECHO_AVISO = "hub/notice.done"
    const val POSPON_AVISO = "hub/notice.snooze"
    const val GUARDA = "leer/item.save"

    const val ANADE = "compra/item.add"
    const val TACHA = "compra/item.mark"
    const val CAMBIA = "compra/item.update"
    const val QUITA = "compra/item.delete"
    const val TERMINA = "compra/list.finish"

    val DE_AVISOS = setOf(LEE_AVISO, QUITA_AVISO, HECHO_AVISO, POSPON_AVISO)
}

/**
 * Algo que la persona ha hecho y el servidor aún no sabe. [id] va de Idempotency-Key: si se
 * perdió la respuesta, repetirla no lo hace dos veces. [tema]: dos con el mismo son la misma
 * cosa, y vale la última.
 */
@Serializable
internal data class Escritura(
    val op: String,
    val cuerpo: JsonObject,
    val tema: String,
    val id: String = UUID.randomUUID().toString(),
    val fallos: Int = 0,
    /** En un «Hecho», la app que lo tiene que saber. */
    val app: String? = null,
    /** Un [Op.ANADE] que ha podido llegar al servidor: con la misma clave ya no se cambia lo que dice. */
    val salio: Boolean = false,
    /** Un [Op.ANADE] rechazado, y por qué. No sale hasta que lo diga la persona. */
    val motivo: String? = null,

    // Lo que sigue es de las de una [AppConCola], que son las que tienen [cosa].

    /** De qué va: el id del servidor o, si lo ha creado algo que aún está en la cola, el provisional. */
    val cosa: String? = null,
    val papel: Papel = Papel.HACE,
    /** Otras cosas que tienen que haber salido antes. */
    val tras: List<String> = emptyList(),
    /** Dos seguidas con la misma son una, si la primera no ha salido. */
    val junta: String? = null,
    /** Cuándo pudo llegar por primera vez, en milisegundos. */
    val desde: Long? = null,
    /** Hasta entonces se puede deshacer, y no sale. */
    val noAntes: Long? = null,
    val adjunto: PorSubir? = null,
    /** Con [motivo], lo demás que dijo el servidor. */
    val no: No? = null,
    /** Lo que ha contestado el servidor; null, si aún está por mandar. No va al disco. */
    @Transient val respuesta: JsonObject? = null,
) {
    fun texto(campo: String): String? = (cuerpo[campo] as? JsonPrimitive)?.contentOrNull
    fun hora(campo: String): Instant? = texto(campo)?.let { runCatching { Instant.parse(it) }.getOrNull() }
    fun si(campo: String): Boolean = (cuerpo[campo] as? JsonPrimitive)?.booleanOrNull == true
}

/** Qué hace una escritura con su cosa: de eso depende cómo se junta con un alta que aún no ha salido. */
@Serializable
internal enum class Papel {
    /** La crea. Lo que se haga con ella espera a que salga. */
    CREA,

    /** Cambia sus campos: sobre un alta que no ha salido, van en el alta. */
    CAMBIA,

    /** La borra: con un alta que no ha salido, no se manda nada. */
    QUITA,

    /** Lo demás (marcarla, cobrarla…): va siempre aparte, detrás del alta. */
    HACE,
}

/** Un fichero que sube con la escritura; está en el almacén, cifrado, con el nombre [en]. */
@Serializable
internal data class PorSubir(val en: String, val nombre: String, val tipo: String)

@Serializable
internal data class No(val codigo: String = "", val campo: String? = null, val actual: JsonObject? = null)

private const val FICHERO = "cola"
private const val MAX_HECHAS = 1000 // con mucho apuntado sin red, salen todas mientras se pide la lista

/** Las escrituras por mandar, en orden y en disco. Se usa siempre con el candado de Homeserver. */
internal class Cola(private val almacen: Almacen) {
    private val forma = ListSerializer(Escritura.serializer())
    private var leida = false
    private var lista = emptyList<Escritura>()

    // Las que ya han salido, numeradas: una lectura pedida antes puede contestar sin ellas.
    private val hechas = ArrayDeque<Pair<Long, Escritura>>()
    private var numero = 0L

    /** Las que han de salir solas. */
    val cuantas = MutableStateFlow(0)

    val pendientes: List<Escritura>
        get() {
            if (!leida) {
                leida = true
                lista = almacen.lee(FICHERO)?.let { runCatching { json.decodeFromString(forma, it.decodeToString()) }.getOrNull() }.orEmpty()
                cuantas.value = lista.porSalir()
            }
            return lista
        }

    fun pon(vararg es: Escritura) = cambia(pendientes.filter { p -> es.none { it.tema == p.tema } } + es)

    /** [quedan]: las demás, si al salir esta cambian. Van al disco de una vez. */
    fun sale(e: Escritura, hecha: Boolean, quedan: List<Escritura> = pendientes.filter { it.id != e.id }) {
        if (hecha) {
            hechas.addLast(++numero to e)
            if (hechas.size > MAX_HECHAS) hechas.removeFirst()
        }
        cambia(quedan)
    }

    fun otroFallo(e: Escritura) = una(e.id) { it.copy(fallos = it.fallos + 1) }

    /** Antes de mandarla: si la app muere en ese momento, no se sabrá si llegó. */
    fun vaASalir(e: Escritura, ahora: Long? = null) = una(e.id) { it.copy(salio = true, desde = it.desde ?: ahora) }

    fun noSalio(e: Escritura) = una(e.id) { it.copy(salio = false, desde = null) }

    private fun una(id: String, como: (Escritura) -> Escritura) = cambia(pendientes.map { if (it.id == id) como(it) else it })

    fun sello(): Long = numero

    /** Lo que puede no saber una respuesta que se pidió en [sello]. */
    fun desde(sello: Long): List<Escritura> = hechas.filter { it.first > sello }.map { it.second } + pendientes

    /** De esas, las que ya han salido, con su respuesta. */
    fun hechasDesde(sello: Long): List<Escritura> = hechas.filter { it.first > sello }.map { it.second }

    /** Ya se ha borrado todo. */
    fun olvida() {
        leida = true
        lista = emptyList()
        hechas.clear()
        cuantas.value = 0
    }

    /** Sin las rechazadas ni, si es un alta, lo que espera con ella: eso no sale hasta que lo diga la persona. */
    private fun List<Escritura>.porSalir(): Int {
        val paradas = filter { it.motivo != null && it.papel == Papel.CREA }.mapTo(HashSet()) { it.cosa }
        val deCompra = esperanEnCompra()
        return count { it.motivo == null && (if (it.cosa == null) it.id !in deCompra else it.cosa !in paradas && it.tras.none { t -> t in paradas }) }
    }

    fun cambia(nueva: List<Escritura>) {
        // Tampoco se toca el disco si se ha desvinculado con algo a medias: ahí ya no hay nada.
        if (nueva == pendientes) return
        lista = nueva
        cuantas.value = nueva.porSalir()
        // Sin sitio en el disco, al menos sale mientras la app siga abierta.
        siSePuede { almacen.guarda(FICHERO, json.encodeToString(forma, nueva).toByteArray()) }
    }
}

/** Para lo que puede fallar sin que nadie tenga que enterarse. */
internal inline fun siSePuede(hace: () -> Unit) {
    try {
        hace()
    } catch (_: Exception) {
    }
}

// Cómo queda lo que se ve con cada escritura, sin esperar al servidor. Aplicarla otra vez no
// cambia nada.

internal fun Digest.con(e: Escritura): Digest {
    if (e.op != Op.MARCA || e.texto("day") != dia) return this
    val enlace = e.texto("link")
    return copy(secciones = secciones.map { s ->
        s.copy(noticias = s.noticias.map { if (it.enlace == enlace) it.copy(leida = e.si("read")) else it })
    })
}

internal fun Avisos.con(e: Escritura): Avisos {
    val id = e.texto("id")
    val uno = avisos.find { it.id == id }
    val menos = if (uno?.leido == false) sinLeer - 1 else sinLeer
    fun leido(cambia: (Aviso) -> Aviso = { it }) =
        copy(avisos = avisos.map { if (it.id == id) cambia(it.copy(leido = true)) else it }, sinLeer = maxOf(menos, 0))
    return when {
        e.op == Op.QUITA_AVISO && uno != null -> copy(avisos = avisos - uno, sinLeer = maxOf(menos, 0))
        e.op == Op.LEE_AVISO && id != null -> leido()
        e.op == Op.HECHO_AVISO -> leido { it.copy(acciones = emptyList(), vuelve = null) }
        e.op == Op.POSPON_AVISO -> {
            val hasta = e.hora("until")
            // Si ya ha vuelto, el servidor lo sabía y lo que se perdió fue su respuesta: se queda sin leer.
            if (uno == null || hasta == null || uno.hora >= hasta) this else leido { it.copy(vuelve = hasta) }
        }
        e.op == Op.LEE_AVISO -> {
            val hasta = e.hora("at") ?: return this
            // Los más viejos, que no están aquí, también quedan leídos.
            val leidos = avisos.map { if (it.hora <= hasta) it.copy(leido = true) else it }
            copy(avisos = leidos, sinLeer = leidos.count { !it.leido })
        }
        else -> this
    }
}
