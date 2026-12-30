package io.github.odps.homeserver.nucleo

import java.time.DateTimeException
import java.time.Duration
import java.time.Instant
import java.time.LocalDate
import java.time.LocalTime
import java.time.ZoneId
import java.time.temporal.ChronoUnit
import kotlin.math.roundToLong
import kotlinx.serialization.KSerializer
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.SerializationException
import kotlinx.serialization.descriptors.PrimitiveKind
import kotlinx.serialization.descriptors.PrimitiveSerialDescriptor
import kotlinx.serialization.encoding.Decoder
import kotlinx.serialization.encoding.Encoder
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.doubleOrNull
import kotlinx.serialization.json.put

/** Los precios y los plazos son de aquí, esté donde esté el móvil. */
val CasaZona: ZoneId = ZoneId.of("Europe/Madrid")

private val HORA = Duration.ofHours(1)
private val SALEN_LOS_DE_MANANA = LocalTime.of(20, 30)

/** Lo que se puede deshacer un «Hecho»: en el servidor ya no se puede. */
private val PARA_DESHACER = Duration.ofSeconds(5)

internal object CasaFecha : KSerializer<LocalDate> {
    override val descriptor = PrimitiveSerialDescriptor("CasaFecha", PrimitiveKind.STRING)
    override fun serialize(encoder: Encoder, value: LocalDate) = encoder.encodeString(value.toString())
    override fun deserialize(decoder: Decoder): LocalDate =
        try {
            LocalDate.parse(decoder.decodeString())
        } catch (_: DateTimeException) {
            throw SerializationException("día que no se entiende")
        }
}

/** La pantalla entera. Lo que depende de la hora se calcula al mirarla: lo guardado sigue valiendo sin red. */
@Serializable
data class CasaHoy(
    @SerialName("days") val dias: List<CasaDia> = emptyList(),
    @SerialName("tasks") val tareas: List<CasaTarea> = emptyList(),
    @SerialName("meters") val contadores: List<CasaContador> = emptyList(),
) {
    /** El «mañana» guardado, pasada la medianoche, ya es hoy. */
    fun dia(cual: LocalDate) = dias.find { it.dia == cual && it.horas.isNotEmpty() }

    /** El día cuyos precios ya tendrían que estar y no están: el servidor los pide, y al poco se vuelve a mirar. */
    fun falta(ahora: Instant): LocalDate? {
        val t = ahora.atZone(CasaZona)
        val hoy = t.toLocalDate()
        return when {
            dia(hoy) == null -> hoy
            t.toLocalTime() >= SALEN_LOS_DE_MANANA && dia(hoy.plusDays(1)) == null -> hoy.plusDays(1)
            else -> null
        }
    }
}

/** 24 horas, o 23, o 25: no se cuenta con ninguna. */
@Serializable
data class CasaDia(
    @Serializable(CasaFecha::class) @SerialName("day") val dia: LocalDate,
    @SerialName("hours") val horas: List<CasaHora> = emptyList(),
    @SerialName("best") val mejores: List<CasaTramo> = emptyList(),
) {
    fun enCurso(ahora: Instant): CasaHora? = horas.lastOrNull { it.desde <= ahora }

    /** El que se recomienda: de 3 horas o, cuando ya no quedan, de una. Lo ha calculado el servidor. */
    fun tramo(ahora: Instant): CasaTramo? = mejores.firstOrNull { it.desde + HORA > ahora }

    /** El mejor de 2 horas de lo que queda, con la misma regla que el servidor para los de 3. */
    fun deDosHoras(ahora: Instant): CasaTramo? =
        horas.filter { it.desde + HORA > ahora }.zipWithNext()
            .filter { (a, b) -> a.desde + HORA == b.desde } // no saltarse una que falte
            .minByOrNull { (a, b) -> ((a.precio + b.precio) * 1000).roundToLong() } // a igual precio, el primero
            ?.let { (a, b) -> CasaTramo(a.desde, b.desde + HORA, (a.precio + b.precio) / 2) }

    fun horasDe(t: CasaTramo) = horas.filter { it.desde >= t.desde && it.desde < t.hasta }
}

/** [precio]: en €/kWh. Puede ser cero o negativo. */
@Serializable
data class CasaHora(
    @Serializable(Hora::class) @SerialName("start") val desde: Instant,
    @SerialName("eur_kwh") val precio: Double,
    @SerialName("level") private val tercio: String = "",
) {
    val nivel get() = when (tercio) {
        "cheap" -> CasaNivel.BARATA
        "dear" -> CasaNivel.CARA
        else -> CasaNivel.MEDIA
    }
    val hasta: Instant get() = desde + HORA
}

/** En qué tercio del día cae. */
enum class CasaNivel { BARATA, MEDIA, CARA }

/** [precio]: la media. */
@Serializable
data class CasaTramo(
    @Serializable(Hora::class) @SerialName("start") val desde: Instant,
    @Serializable(Hora::class) @SerialName("end") val hasta: Instant,
    @SerialName("eur_kwh") val precio: Double,
) {
    val horas get() = Duration.between(desde, hasta).toHours().toInt()
}

@Serializable
data class CasaTarea(
    val id: String,
    val rev: Long = 0,
    @SerialName("name") val nombre: String,
    @SerialName("every") val cada: Int = 1,
    /** «days», «weeks», «months» o «years». */
    @SerialName("unit") val unidad: String = "",
    @Serializable(CasaFecha::class) @SerialName("last") val ultima: LocalDate? = null,
    @Serializable(CasaFecha::class) @SerialName("due") val toca: LocalDate,
    @SerialName("soon_days") val pronto: Int = 0,
    @SerialName("note") val nota: String? = null,
) {
    /** Días hasta que toca; negativos, los de retraso. */
    fun faltan(hoy: LocalDate) = ChronoUnit.DAYS.between(hoy, toca)

    /** Aún no hay que pensar en ella. */
    fun alDia(hoy: LocalDate) = faltan(hoy) > maxOf(0, pronto)
}

@Serializable
data class CasaContador(
    /** «electricity», «water» o «gas». */
    @SerialName("meter") val id: String,
    @SerialName("unit") val unidad: String,
    @SerialName("last") val ultima: CasaLectura? = null,
    @SerialName("used") val gasto: CasaGasto? = null,
    /** Las últimas, de la más antigua a la más nueva. null: un servidor anterior, que solo dice [ultima] y sustituye sin preguntar. */
    @SerialName("readings") val lecturas: List<CasaLectura>? = null,
) {
    private val todas get() = lecturas ?: listOfNotNull(ultima)

    /** La que ya hay de ese día: apuntar otra la pierde. */
    fun deEseDia(dia: LocalDate) = todas.find { it.dia == dia }

    /** La de al lado que no cuadra con [valor]: una de antes que marca más, o una de después que marca menos. O está mal, o es otro contador. */
    fun noCuadra(dia: LocalDate, valor: Double): CasaLectura? =
        todas.lastOrNull { it.dia < dia }?.takeIf { it.valor > valor } ?: todas.firstOrNull { it.dia > dia }?.takeIf { it.valor < valor }
}

@Serializable
data class CasaLectura(@Serializable(CasaFecha::class) @SerialName("day") val dia: LocalDate, @SerialName("value") val valor: Double)

/** Entre dos lecturas. Puede acabar antes de la última, si el contador es nuevo. */
@Serializable
data class CasaGasto(
    @Serializable(CasaFecha::class) @SerialName("from") val desde: LocalDate,
    @Serializable(CasaFecha::class) @SerialName("to") val hasta: LocalDate,
    @SerialName("used") val total: Double = 0.0,
    @SerialName("per_day") val alDia: Double = 0.0,
)

/** Contrato: `api/fixtures/casa/`. */
class Casa internal constructor(casa: Homeserver) : AppConCola(casa, "casa", sonda = "today.get") {
    val hoy = lectura("hoy", CasaHoy.serializer(), ::con) { pide("today.get", CasaHoy.serializer()) }

    /**
     * Se hizo ese día. Mientras espera, la tarea está en [porMandar] y no se sabe cuándo vuelve a
     * tocar: lo dice el servidor. Devuelve cómo ha quedado, o null si aún no ha salido o ya no existe.
     */
    suspend fun hecha(id: String, dia: LocalDate, espera: Duration = PARA_DESHACER): CasaTarea? =
        escribe("task.done", id, junta = "", espera = espera) {
            put("id", id)
            put("day", dia.toString())
        }?.get("task")?.let { runCatching { tarea(it) }.getOrNull() }

    /** false: ya se ha mandado. */
    suspend fun noHecha(id: String): Boolean = deshaz("task.done", id)

    /**
     * Una por contador y día: apuntar otra vez el mismo corrige la de antes. [vista]: lo que marcaba la que
     * se ha dicho que se pierda. Si en el servidor hay otra, no se toca: queda en [rechazadas], con [laQueHay].
     */
    suspend fun apunta(contador: String, dia: LocalDate, valor: Double, vista: Double? = null) {
        // Las que uno mismo tiene por mandar también las ha visto, y alguna puede haber llegado ya.
        val mias = casa.enLocal { mias().filter { it.op == "casa/reading.set" && it.cosa == contador && it.texto("day") == "$dia" }.flatMap { vistas(it.cuerpo) + it.texto("value")!!.toDouble() } }
        val lasDice = hoy.estado.value.valor?.contadores?.find { it.id == contador }?.lecturas != null
        escribe("reading.set", contador, junta = "$dia") {
            put("meter", contador)
            put("day", dia.toString())
            put("value", valor)
            if (lasDice) put("seen", JsonArray((mias + listOfNotNull(vista)).distinct().map(::JsonPrimitive))) // uno anterior no lo admite
        }
    }

    private fun vistas(cuerpo: JsonObject) = (cuerpo["seen"] as? JsonArray).orEmpty().mapNotNull { (it as? JsonPrimitive)?.doubleOrNull }

    /** Por qué no se apuntó: la que ya había de ese día. */
    fun laQueHay(r: Rechazada): CasaLectura? = r.actual?.takeIf { r.op == "reading.set" }?.let {
        runCatching { json.decodeFromJsonElement(CasaLectura.serializer(), it) }.getOrNull()
    }

    /** Sí, perder [laQueHay]. */
    suspend fun sustituye(r: Rechazada) {
        val hay = laQueHay(r) ?: return
        reintenta(r.clave) { put("seen", JsonArray((vistas(r.cuerpo) + hay.valor).distinct().map(::JsonPrimitive))) }
    }

    /** Si lo rechazado es una lectura, cuál: para volver a abrirla. */
    fun lectura(r: Rechazada): CasaLectura? = if (r.op != "reading.set") null else runCatching {
        CasaLectura(LocalDate.parse(r.cuerpo.texto("day")), r.cuerpo.texto("value")!!.toDouble())
    }.getOrNull()

    private fun tarea(o: JsonElement) = json.decodeFromJsonElement(CasaTarea.serializer(), o)

    /** Una respuesta que no se entiende no toca lo que se ve: lo bueno llega al volver a pedir. */
    private fun con(v: CasaHoy, e: Escritura): CasaHoy = runCatching { puesta(v, e) }.getOrDefault(v)

    private fun puesta(v: CasaHoy, e: Escritura): CasaHoy = when (e.op) {
        "casa/task.done" -> {
            val r = e.respuesta
            val t = r?.get("task")?.let { tarea(it) }
            when {
                r == null -> v // la próxima fecha la da el servidor
                t == null -> v.copy(tareas = v.tareas.filter { it.id != e.cosa }) // la borraron en otro sitio
                else -> v.copy(tareas = v.tareas.map { if (it.id == t.id && it.rev <= t.rev) t else it }.sortedBy { it.toca })
            }
        }
        "casa/reading.set" -> {
            val r = e.respuesta?.get("meter")?.let { json.decodeFromJsonElement(CasaContador.serializer(), it) }
            v.copy(contadores = v.contadores.map { c ->
                when {
                    c.id != e.cosa -> c
                    r != null -> r
                    else -> c.con(CasaLectura(LocalDate.parse(e.texto("day")), e.texto("value")!!.toDouble()))
                }
            })
        }
        else -> v
    }

    private fun CasaContador.con(l: CasaLectura): CasaContador {
        val con = copy(lecturas = lecturas?.let { ls -> (ls.filter { it.dia != l.dia } + l).sortedBy { it.dia } })
        return if (ultima != null && l.dia < ultima.dia) con else con.copy(ultima = l, gasto = null)
    }
}
