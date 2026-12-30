package io.github.odps.homeserver.nucleo

import java.time.Duration
import java.time.Instant
import kotlinx.serialization.Serializable

private val SIN_ELLA = Duration.ofHours(12).toMillis()
private val SEGUIDO = Duration.ofHours(1).toMillis()

/**
 * Si el servidor contesta. Con él apagado no hay quien avise, y tiene que hacerlo el móvil. Las horas, en
 * milisegundos; 0, nunca.
 */
@Serializable
internal data class Salud(
    /** La última vez que contestó, a lo que fuera. */
    val contesto: Long = 0,
    /** Desde entonces, la primera vez que no lo hizo habiendo Internet. */
    val fallo: Long = 0,
    /** Ya se ha dicho: una vez por caída. */
    val dicho: Boolean = false,
    /** La última vez que se miró sin nadie delante. */
    val fondo: Long = 0,
) {
    fun contesta(cuando: Long) = Salud(cuando, fondo = fondo)

    // Una hora de después de esta es de un reloj que se ha atrasado: se cuenta desde ahora.
    fun falla(ahora: Long) = copy(contesto = minOf(contesto, ahora), fallo = if (fallo in 1..ahora) fallo else ahora)

    /** Desde cuándo no contesta, si toca decirlo. */
    fun porDecir(ahora: Long): Instant? {
        val desde = if (contesto > 0) contesto else fallo
        // Dos fallos con un rato entre medias: recién encendido, tras días sin red, el primero puede ser de un momento.
        val toca = !dicho && fallo > 0 && ahora - fallo >= SEGUIDO && ahora - desde >= SIN_ELLA
        return if (toca) Instant.ofEpochMilli(desde) else null
    }
}
