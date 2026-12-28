package io.github.odps.homeserver.nucleo

import java.util.UUID
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.serialization.Serializable
import kotlinx.serialization.builtins.ListSerializer
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.booleanOrNull
import kotlinx.serialization.json.contentOrNull

internal object Op {
    const val MARCA = "noticias/item.mark"
    const val LEE_AVISO = "hub/notice.read"
    const val QUITA_AVISO = "hub/notice.delete"
    const val GUARDA = "leer/item.save"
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
) {
    fun texto(campo: String): String? = (cuerpo[campo] as? JsonPrimitive)?.contentOrNull
    fun si(campo: String): Boolean = (cuerpo[campo] as? JsonPrimitive)?.booleanOrNull == true
}

private const val FICHERO = "cola"
private const val MAX_HECHAS = 200

/** Las escrituras por mandar, en orden y en disco. Se usa siempre con el candado de Homeserver. */
internal class Cola(private val almacen: Almacen) {
    private val forma = ListSerializer(Escritura.serializer())
    private var leida = false
    private var lista = emptyList<Escritura>()

    // Las que ya han salido, numeradas: una lectura pedida antes puede contestar sin ellas.
    private val hechas = ArrayDeque<Pair<Long, Escritura>>()
    private var numero = 0L

    val cuantas = MutableStateFlow(0)

    val pendientes: List<Escritura>
        get() {
            if (!leida) {
                leida = true
                lista = almacen.lee(FICHERO)?.let { runCatching { json.decodeFromString(forma, it.decodeToString()) }.getOrNull() }.orEmpty()
                cuantas.value = lista.size
            }
            return lista
        }

    fun pon(e: Escritura) = cambia(pendientes.filter { it.tema != e.tema } + e)

    fun sale(e: Escritura, hecha: Boolean) {
        if (hecha) {
            hechas.addLast(++numero to e)
            if (hechas.size > MAX_HECHAS) hechas.removeFirst()
        }
        cambia(pendientes.filter { it.id != e.id })
    }

    fun otroFallo(e: Escritura) = cambia(pendientes.map { if (it.id == e.id) it.copy(fallos = it.fallos + 1) else it })

    fun sello(): Long = numero

    /** Lo que puede no saber una respuesta que se pidió en [sello]. */
    fun desde(sello: Long): List<Escritura> = hechas.filter { it.first > sello }.map { it.second } + pendientes

    /** Ya se ha borrado todo. */
    fun olvida() {
        leida = true
        lista = emptyList()
        hechas.clear()
        cuantas.value = 0
    }

    private fun cambia(nueva: List<Escritura>) {
        lista = nueva
        cuantas.value = nueva.size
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
    return when {
        e.op == Op.QUITA_AVISO && uno != null -> copy(avisos = avisos - uno, sinLeer = maxOf(menos, 0))
        e.op == Op.LEE_AVISO && id != null ->
            copy(avisos = avisos.map { if (it.id == id) it.copy(leido = true) else it }, sinLeer = maxOf(menos, 0))
        e.op == Op.LEE_AVISO -> {
            val hasta = e.texto("at")?.let { runCatching { java.time.Instant.parse(it) }.getOrNull() } ?: return this
            // Los más viejos, que no están aquí, también quedan leídos.
            val leidos = avisos.map { if (it.hora <= hasta) it.copy(leido = true) else it }
            copy(avisos = leidos, sinLeer = leidos.count { !it.leido })
        }
        else -> this
    }
}
