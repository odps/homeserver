package io.github.odps.homeserver.nucleo

import java.time.Instant
import java.time.OffsetDateTime
import kotlinx.serialization.KSerializer
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.SerializationException
import kotlinx.serialization.descriptors.PrimitiveKind
import kotlinx.serialization.descriptors.PrimitiveSerialDescriptor
import kotlinx.serialization.encoding.Decoder
import kotlinx.serialization.encoding.Encoder
import kotlinx.serialization.json.Json

// Lo que contesta el servidor. En el cable va en inglés, como el resto de la API.

internal val json = Json {
    ignoreUnknownKeys = true // el servidor puede ir por delante
    coerceInputValues = true // una lista vacía de Go puede llegar como null
    explicitNulls = false
}

internal object Hora : KSerializer<Instant> {
    override val descriptor = PrimitiveSerialDescriptor("Hora", PrimitiveKind.STRING)
    override fun serialize(encoder: Encoder, value: Instant) = encoder.encodeString(value.toString())
    override fun deserialize(decoder: Decoder): Instant =
        try {
            OffsetDateTime.parse(decoder.decodeString()).toInstant()
        } catch (_: java.time.DateTimeException) {
            throw SerializationException("fecha que no se entiende")
        }
}

@Serializable
data class Inicio(
    @SerialName("user") val usuario: String,
    @SerialName("name") val nombre: String,
    val apps: List<AppInicio> = emptyList(),
    @SerialName("unread") val sinLeer: Int = 0,
    val web: Boolean = false,
    /** El chat con Talia es de esta cuenta: vale [Homeserver.chat]. */
    val chat: Boolean = false,
) {
    /** La app en la que se ve [app], que entonces no lleva icono. null: va suelta, también con un servidor anterior o si esta versión no sabe meterla en esa. */
    fun dentroDe(app: String): String? = apps.find { it.id == app }?.dentro?.takeIf { en -> JUNTAS[app] == en && apps.any { it.id == en } }
}

/** Las que tienen su sitio en la pantalla de otra. Cuándo va así lo dice el servidor: [AppInicio.dentro]. */
private val JUNTAS = mapOf("habitos" to "agenda", "leer" to "noticias")

@Serializable
data class AppInicio(
    val id: String, @SerialName("title") val titulo: String, @SerialName("note") val nota: String? = null,
    @SerialName("inside") val dentro: String? = null,
)

@Serializable
data class Avisos(
    /** Del más nuevo al más viejo. */
    @SerialName("notices") val avisos: List<Aviso> = emptyList(),
    @SerialName("next") val siguiente: String? = null,
    @SerialName("unread") val sinLeer: Int = 0,
)

@Serializable
data class Aviso(
    val id: String,
    @SerialName("at") @Serializable(Hora::class) val hora: Instant,
    @SerialName("title") val titulo: String,
    @SerialName("body") val cuerpo: String? = null,
    val app: String? = null,
    /** Una ruta del servidor, para [Homeserver.abreWeb]. */
    @SerialName("link") val enlace: String? = null,
    @SerialName("read") val leido: Boolean = false,
    /** Para el canal sin sonido. */
    @SerialName("silent") val silencioso: Boolean = false,
    /** Lo que admite: done, snooze; puede haber otras. Vacía con un servidor anterior. */
    @SerialName("actions") val acciones: List<String> = emptyList(),
    /** Está pospuesto, y esta es la hora a la que vuelve. */
    @SerialName("snoozed_until") @Serializable(Hora::class) val vuelve: Instant? = null,
) {
    /** Lleva el botón «Hecho»: vale [Homeserver.hechoAviso]. */
    val admiteHecho get() = "done" in acciones

    /** Lleva el botón «Posponer»: vale [Homeserver.pospon]. */
    val admitePosponer get() = "snooze" in acciones
}

@Serializable
data class Digest(
    /** AAAA-MM-DD. Puede no ser hoy, si lo que hay es lo último que se bajó. */
    @SerialName("day") val dia: String,
    @SerialName("created_at") @Serializable(Hora::class) val creado: Instant? = null,
    @SerialName("summary") val resumen: List<BloqueResumen> = emptyList(),
    @SerialName("sections") val secciones: List<Seccion> = emptyList(),
    /** Está vacío porque lo que hay ya se leyó otro día. */
    @SerialName("all_read") val todoLeido: Boolean = false,
) {
    // Una noticia que sale en dos secciones cuenta una vez, como en el archivo.
    val total get() = secciones.flatMap { it.noticias }.distinctBy { it.enlace }.size
    val leidas get() = secciones.flatMap { it.noticias }.filter { it.leida }.distinctBy { it.enlace }.size
}

@Serializable
data class BloqueResumen(@SerialName("title") val titulo: String = "", @SerialName("lines") val lineas: List<String> = emptyList())

@Serializable
data class Seccion(
    @SerialName("title") val titulo: String,
    /** spain, world, topic, interest o network; puede haber otras. */
    @SerialName("kind") val tipo: String = "",
    @SerialName("items") val noticias: List<Noticia> = emptyList(),
)

@Serializable
data class Noticia(
    @SerialName("title") val titulo: String,
    @SerialName("link") val enlace: String,
    @SerialName("source") val medio: String = "",
    @SerialName("excerpt") val extracto: String? = null,
    @SerialName("published_at") @Serializable(Hora::class) val publicada: Instant? = null,
    /** Otros medios que la cuentan. */
    @SerialName("others") val otros: List<String> = emptyList(),
    @SerialName("read") val leida: Boolean = false,
)

@Serializable
data class Archivo(@SerialName("days") val dias: List<DiaArchivo> = emptyList())

@Serializable
data class DiaArchivo(
    @SerialName("day") val dia: String,
    @SerialName("items") val noticias: Int = 0,
    @SerialName("read") val leidas: Int = 0,
)

/** Cómo ha quedado un «Guardar». */
enum class Guardado {
    GUARDADO,
    YA_ESTABA,

    /** No ha podido salir ahora: sale sola más tarde. */
    EN_COLA,
}

/** Una versión de la app más nueva que esta. */
@Serializable
data class Novedad(
    @SerialName("version_code") val codigo: Long,
    @SerialName("version_name") val version: String,
    @SerialName("size") val tamano: Long = 0,
    @SerialName("published_at") @Serializable(Hora::class) val publicada: Instant? = null,
)
