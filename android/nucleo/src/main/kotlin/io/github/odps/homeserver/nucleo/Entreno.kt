package io.github.odps.homeserver.nucleo

import java.time.Instant
import java.time.LocalDate
import java.time.OffsetDateTime
import java.time.ZoneId
import java.time.temporal.ChronoUnit
import java.util.UUID
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonNull
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonObjectBuilder
import kotlinx.serialization.json.decodeFromJsonElement
import kotlinx.serialization.json.encodeToJsonElement
import kotlinx.serialization.json.put

/** Los días son los de Madrid, como en el servidor. */
val ZonaEntreno: ZoneId = ZoneId.of("Europe/Madrid")

/** Todo para entrenar sin red. */
@Serializable
data class EntrenoHoy(
    /** El de [sesion]. Si no es hoy, es lo guardado de otro día: [en]. */
    @SerialName("day") val dia: String,
    @SerialName("week") val semana: List<EntrenoDia> = emptyList(),
    @SerialName("routines") val rutinas: List<EntrenoRutina> = emptyList(),
    @SerialName("session") val sesion: EntrenoSesion? = null,
    @SerialName("weight") val peso: EntrenoPeso? = null,
) {
    /** Como se ve [hoy]: lo que se hizo otro día no cuenta. */
    fun en(hoy: LocalDate) = if (dia == "$hoy") this else copy(sesion = null)

    fun rutinaDe(hoy: LocalDate): EntrenoRutina? {
        val toca = semana.find { it.dia == "$hoy" }?.rutina
        return rutinas.find { it.id == toca } ?: rutinas.find { hoy.dayOfWeek.value % 7 in it.dias } ?: rutinas.firstOrNull()
    }

    /** Las de hoy de un ejercicio, también si está apuntado dos veces (aquí y a Talia). */
    fun hechas(ejercicio: String): List<EntrenoSerie> = sesion?.ejercicios.orEmpty().filter { it.clave == ejercicio }.flatMap { it.series }
}

@Serializable
data class EntrenoDia(@SerialName("day") val dia: String, @SerialName("routine_id") val rutina: String? = null)

@Serializable
data class EntrenoRutina(
    val id: String,
    @SerialName("name") val nombre: String,
    /** 0 domingo … 6 sábado. */
    @SerialName("days") val dias: List<Int> = emptyList(),
    @SerialName("items") val ejercicios: List<EntrenoPlan> = emptyList(),
)

@Serializable
enum class EntrenoTipo {
    @SerialName("reps") REPES,
    @SerialName("time") TIEMPO,
    @SerialName("distance") DISTANCIA,
}

/** Un ejercicio de la rutina, con lo propuesto para hoy. */
@Serializable
data class EntrenoPlan(
    @SerialName("exercise") val clave: String,
    @SerialName("name") val nombre: String,
    @SerialName("kind") val tipo: EntrenoTipo = EntrenoTipo.REPES,
    @SerialName("sets") val series: Int = 0,
    @SerialName("target") val propuesta: EntrenoSerie = EntrenoSerie(),
    @SerialName("goal") val objetivo: String = "",
    @SerialName("advice") val porque: String = "",
    @SerialName("stalled") val estancado: Boolean = false,
    @SerialName("rest_s") val descanso: Int = 0,
    @SerialName("note") val nota: String? = null,
    @SerialName("last") val ultima: EntrenoUltima? = null,
)

@Serializable
data class EntrenoUltima(@SerialName("day") val dia: String, @SerialName("summary") val texto: String)

@Serializable
data class EntrenoSerie(
    val id: String = "",
    @SerialName("reps") val repes: Int? = null,
    @SerialName("seconds") val segundos: Int? = null,
    @SerialName("meters") val metros: Double? = null,
    val kg: Double? = null,
    val rir: Int? = null,
    /** Cuándo se hizo, si se ha apuntado aquí. No es del servidor. */
    @Serializable(Hora::class) val hecha: Instant? = null,
)

@Serializable
data class EntrenoEjercicio(
    @SerialName("exercise") val clave: String,
    @SerialName("name") val nombre: String,
    @SerialName("kind") val tipo: EntrenoTipo = EntrenoTipo.REPES,
    @SerialName("per_side") val porLado: Boolean = false,
    @SerialName("sets") val series: List<EntrenoSerie> = emptyList(),
)

@Serializable
data class EntrenoSesion(
    @SerialName("day") val dia: String,
    @SerialName("started_at") @Serializable(Hora::class) val empieza: Instant,
    @SerialName("finished_at") @Serializable(Hora::class) val acaba: Instant? = null,
    @SerialName("exercises") val ejercicios: List<EntrenoEjercicio> = emptyList(),
) {
    val series get() = ejercicios.sumOf { it.series.size }
}

@Serializable
data class EntrenoPeso(
    @SerialName("day") val dia: String,
    val kg: Double,
    @SerialName("avg7") val media: Double? = null,
    @SerialName("week_change") val enLaSemana: Double? = null,
)

@Serializable
data class EntrenoProgreso(
    /** De la más antigua a esta. */
    @SerialName("weeks") val semanas: List<EntrenoSemana> = emptyList(),
    val records: List<EntrenoRecord> = emptyList(),
)

@Serializable
data class EntrenoSemana(@SerialName("start") val lunes: String, @SerialName("sessions") val sesiones: Int)

@Serializable
data class EntrenoRecord(
    @SerialName("exercise") val clave: String,
    @SerialName("name") val nombre: String,
    @SerialName("day") val dia: String,
    val kg: Double,
    @SerialName("prev_kg") val antes: Double,
)

/** Una serie que el servidor no ha querido: su ejercicio y cómo era. null: lo rechazado es otra cosa. */
fun Rechazada.serieEntreno(): Pair<String, EntrenoSerie>? {
    if (op != "set.save") return null
    val s = cuerpo["set"] ?: return null
    return cuerpo.texto("exercise").orEmpty() to serie(s).copy(hecha = cuerpo.texto("at")?.let { runCatching { Instant.parse(it) }.getOrNull() })
}

fun idSerieEntreno() = "${UUID.randomUUID()}".replace("-", "")

private fun serie(x: JsonElement) = json.decodeFromJsonElement<EntrenoSerie>(x)

/**
 * Lo que toca y lo que se va haciendo. El id de una serie lo pone la app y el servidor lo respeta:
 * apuntarla y corregirla son la misma operación. Contrato: `api/fixtures/entreno/`.
 */
class Entreno internal constructor(casa: Homeserver) : AppConCola(casa, "entreno", sonda = "today.get") {
    val hoy = lectura("hoy", EntrenoHoy.serializer(), ::con) { pide("today.get", EntrenoHoy.serializer()) }
    val progreso = lectura("progreso", EntrenoProgreso.serializer()) { pide("progress.get", EntrenoProgreso.serializer()) }

    /** Una serie recién hecha. Su id, de [idSerieEntreno]. */
    suspend fun apunta(ejercicio: String, s: EntrenoSerie, id: String = idSerieEntreno()) {
        val nueva = s.copy(id = id, hecha = ahora())
        crea("set.save", nueva.id) { pon(ejercicio, nueva) }
    }

    /** Deja así la serie con ese id, entera. Si se había quitado, vuelve. */
    suspend fun corrige(ejercicio: String, s: EntrenoSerie) {
        // Cuándo se hizo no cambia: si vuelve, vuelve a su día.
        val de = s.hecha ?: hoy.loGuardado()?.sesion?.empieza ?: ahora()
        escribe("set.save", s.id, Papel.CAMBIA, junta = "") { pon(ejercicio, s.copy(hecha = de)) }
    }

    suspend fun quita(id: String) {
        escribe("set.delete", id, Papel.QUITA) { put("set_id", id) }
    }

    /** Termina la sesión de [dia]. Después se puede seguir apuntando, y terminar otra vez. */
    suspend fun termina(dia: String) {
        // Detrás de sus series: sin ninguna, el servidor no tendría nada que terminar.
        val antes = casa.enLocal { mias().filter { it.op.startsWith("entreno/set.") && it.motivo == null }.mapNotNull { it.cosa }.distinct() }
        escribe("session.finish", dia, tras = antes) {
            put("day", dia)
            put("at", "${ahora()}")
        }
    }

    suspend fun pesa(kg: Double) {
        val dia = "${ahora().dia()}"
        escribe("weight.save", "peso-$dia", junta = "") {
            put("day", dia)
            put("kg", kg)
        }
    }

    private fun ahora(): Instant = casa.reloj.instant().truncatedTo(ChronoUnit.SECONDS)
    private fun Instant.dia(): LocalDate = atZone(ZonaEntreno).toLocalDate()

    private fun JsonObjectBuilder.pon(ejercicio: String, s: EntrenoSerie) {
        put("exercise", ejercicio)
        put("at", "${s.hecha}")
        put("set", json.encodeToJsonElement(s.copy(hecha = null)))
    }

    private fun con(v: EntrenoHoy, e: Escritura): EntrenoHoy = when (e.op.substringAfter('/')) {
        "set.save" -> conSerie(v, e)
        "set.delete" -> v.copy(sesion = v.sesion?.let { s ->
            val quedan = s.ejercicios.map { x -> x.copy(series = x.series.filter { it.id != e.cosa }) }.filter { it.series.isNotEmpty() }
            s.copy(ejercicios = quedan).takeIf { quedan.isNotEmpty() }
        })
        "session.finish" -> {
            val r = e.respuesta
            val hora = if (r == null) e.hora("at") else (r["session"] as? JsonObject)?.texto("finished_at")?.let { OffsetDateTime.parse(it).toInstant() }
            val s = v.sesion?.takeIf { it.dia == e.texto("day") && hora != null }
            if (s == null) v else v.copy(sesion = s.copy(acaba = maxOf(hora!!, s.empieza)))
        }
        "weight.save" -> {
            val dicho = e.respuesta?.get("weight")?.takeIf { it !is JsonNull }?.let { json.decodeFromJsonElement<EntrenoPeso>(it) }
            val dia = e.texto("day").orEmpty()
            when {
                dicho != null -> v.copy(peso = dicho)
                dia < v.peso?.dia.orEmpty() -> v
                else -> v.copy(peso = EntrenoPeso(dia, e.texto("kg")!!.toDouble()))
            }
        }
        else -> v
    }

    private fun conSerie(v: EntrenoHoy, e: Escritura): EntrenoHoy {
        val hecha = e.hora("at") ?: return v
        val s = serie(e.respuesta?.get("set") ?: e.cuerpo["set"] ?: return v).copy(hecha = hecha)
        if (v.sesion?.ejercicios.orEmpty().any { x -> x.series.any { it.id == s.id } }) {
            return v.copy(sesion = v.sesion!!.copy(ejercicios = v.sesion.ejercicios.map { x -> x.copy(series = x.series.map { if (it.id == s.id) s else it }) }))
        }
        val dia = e.respuesta?.texto("day") ?: "${hecha.dia()}"
        // Lo guardado es de ayer y esto, de hoy: ya es hoy, aunque el servidor no haya podido contarlo.
        val base = if (dia > v.dia) v.copy(dia = dia, sesion = null) else v
        if (dia != base.dia) return v
        val clave = e.texto("exercise").orEmpty()
        val sesion = base.sesion ?: EntrenoSesion(dia, hecha)
        val i = sesion.ejercicios.indexOfLast { it.clave == clave }
        val ejercicios = if (i >= 0) sesion.ejercicios.mapIndexed { j, x -> if (j == i) x.copy(series = x.series + s) else x } else {
            val plan = v.rutinas.firstNotNullOfOrNull { r -> r.ejercicios.find { it.clave == clave } }
            sesion.ejercicios + EntrenoEjercicio(clave, plan?.nombre ?: "Otro ejercicio", plan?.tipo ?: EntrenoTipo.REPES, series = listOf(s))
        }
        return base.copy(sesion = sesion.copy(ejercicios = ejercicios))
    }
}
