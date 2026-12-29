package io.github.odps.homeserver.nucleo

import java.time.Duration
import java.time.Instant
import kotlinx.serialization.Serializable

private val DE_AHORA = Duration.ofHours(24)

/** Qué hacer con las notificaciones del móvil para que digan lo mismo que la bandeja. */
class Repaso internal constructor(
    /** Los que hay que notificar, del más viejo al más nuevo. */
    val nuevos: List<Aviso>,
    /** Ids cuya notificación sobra: leídos, hechos, pospuestos o borrados. Puede ya no estar puesta. */
    val quitar: List<String>,
    internal val vistos: Map<String, Instant>,
)

/**
 * [vistos] son los ya enseñados, con su hora: uno pospuesto vuelve con el mismo id y otra
 * hora, y entonces sí sale otra vez.
 */
internal fun repasa(avisos: List<Aviso>, vistos: Map<String, Instant>, ahora: Instant): Repaso {
    val limite = ahora - DE_AHORA
    val sinLeer = avisos.filter { !it.leido && it.vuelve == null }
    val ids = sinLeer.mapTo(HashSet()) { it.id }
    val nuevos = sinLeer.filter { it.hora > limite && vistos[it.id] != it.hora }.sortedBy { it.hora }
    return Repaso(
        nuevos,
        quitar = vistos.keys.filter { it !in ids },
        // Uno viejo que sigue sin leer se recuerda: su notificación puede seguir puesta.
        vistos = vistos.filter { (id, hora) -> id in ids || hora > limite } + nuevos.associate { it.id to it.hora },
    )
}

@Serializable
private class CuerpoPush(val id: String? = null)

/**
 * Si un push dice que hay un aviso. Con el id vacío, solo que se ha leído alguno en otro sitio.
 * De uno que no se entiende se cuenta que sí: mejor de más que perderlo.
 */
fun traeAviso(cuerpo: ByteArray): Boolean =
    runCatching { json.decodeFromString(CuerpoPush.serializer(), cuerpo.decodeToString()) }.getOrNull()?.id != ""
