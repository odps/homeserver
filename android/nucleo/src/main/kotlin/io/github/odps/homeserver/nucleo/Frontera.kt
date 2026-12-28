package io.github.odps.homeserver.nucleo

import java.time.Instant
import kotlinx.coroutines.flow.StateFlow
import kotlinx.serialization.Serializable

// Lo que :app pone y lo que ve. Hay un solo Homeserver por proceso: el candado del token y la
// cola van dentro.

/** Ficheros cifrados. Se llama desde cualquier hilo; con el mismo nombre, nunca dos a la vez. */
interface Almacen {
    /** null: no está o no se entiende. */
    fun lee(nombre: String): ByteArray?
    fun guarda(nombre: String, datos: ByteArray)
    fun borraTodo()
}

/** El par P-256 del dispositivo, que no sale de donde esté. */
interface ClaveDispositivo {
    /** SPKI en DER; la crea si no está. */
    fun publica(): ByteArray

    /** ECDSA con SHA-256, en DER. */
    fun firma(datos: ByteArray): ByteArray
    fun borra()
}

@Serializable
data class Vinculo(val servidor: String, val dispositivo: String, val usuario: String, val nombre: String)

interface Dato<T> {
    val estado: StateFlow<Estado<T>>

    /** Lee lo guardado, si aún no se había hecho, y pide lo nuevo. true: lo que hay es de ahora. */
    suspend fun refresca(): Boolean
}

/** [valor] puede ser de otro rato: [de] dice de cuándo. */
data class Estado<T>(val valor: T?, val de: Instant?, val cargando: Boolean, val fallo: Fallo?)

/** Por qué no ha salido algo, con lo que se le dice a la persona. */
sealed interface Fallo {
    val texto: String

    data object SinRed : Fallo {
        override val texto = "No hay conexión."
    }

    data object ServidorCaido : Fallo {
        override val texto = "Tu servidor no responde. Prueba otra vez en un momento."
    }

    data object Limite : Fallo {
        override val texto = "Son demasiadas peticiones seguidas. Espera un momento."
    }

    data class Rechazado(val mensaje: String) : Fallo {
        override val texto get() = mensaje
    }

    data object Desvinculado : Fallo {
        override val texto = "Este móvil ya no está unido a tu cuenta."
    }
}

/**
 * Lo que llevan los Result que fallan. El mensaje de la excepción no cuenta nada: puede
 * acabar en un log. Para la persona, [Fallo.texto].
 */
class ErrorHomeserver(val fallo: Fallo) : Exception(fallo.javaClass.simpleName)

/** El fallo de un Result, para no andar con excepciones en la interfaz. */
fun Result<*>.fallo(): Fallo? = exceptionOrNull()?.let { (it as? ErrorHomeserver)?.fallo ?: Fallo.ServidorCaido }
