package io.github.odps.homeserver.nucleo

import java.time.Instant
import java.time.LocalDate
import java.time.OffsetDateTime
import java.time.ZoneId
import java.time.temporal.ChronoUnit
import java.util.UUID
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.Transient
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
    /** El que se sigue: con él, lo que toca sale de sus sesiones. */
    @SerialName("plan") val ciclo: EntrenoCiclo? = null,
    @SerialName("notes_for_you") val avisos: List<EntrenoAviso> = emptyList(),
) {
    /** Como se ve [hoy]: lo de otro día no cuenta, puede haber empezado otra semana, y lo que solo es lo siguiente no toca hoy. */
    fun en(hoy: LocalDate): EntrenoHoy {
        val v = (if (dia == "$hoy") this else sinLoDelDia()).copy(ciclo = ciclo?.en(hoy))
        return if (v.sinPrisa(hoy)) v.copy(semana = listOf(EntrenoDia("$hoy")) + v.semana.drop(1)) else v
    }

    /** Sin lo que solo vale para su día: lo hecho, los avisos y las molestias, que dicen «hoy». */
    internal fun sinLoDelDia() = copy(
        sesion = null, avisos = emptyList(), rutinas = rutinas.map { r -> r.copy(ejercicios = r.ejercicios.map { it.copy(molestia = null) }) },
    )

    /** Un servidor anterior pone hoy la siguiente del plan aunque no haya empezado o hoy se descanse. Si ya se ha empezado, es la de hoy. */
    private fun sinPrisa(hoy: LocalDate): Boolean {
        val suya = semana.firstOrNull()?.takeIf { it.dia == "$hoy" }?.rutina
        if (ciclo == null || suya == null || rutinas.find { it.id == suya }?.ejercicios.orEmpty().any { hechas(it.clave).isNotEmpty() }) return false
        return ciclo.estado == EntrenoCiclo.EN_ESPERA || delPlan.any { it.dias.isNotEmpty() } && delPlan.none { it.ejercicios.isNotEmpty() && hoy.dayOfWeek.value % 7 in it.dias }
    }

    /** Las sesiones del plan que se sigue, en su orden. */
    val delPlan get() = if (ciclo == null) emptyList() else rutinas.filter { it.enPlan }

    /** La de [hoy] o, si el plan hoy no tiene ninguna, la que viene. */
    fun rutinaDe(hoy: LocalDate): EntrenoRutina? {
        fun una(id: String?) = rutinas.find { it.id == id }
        una(semana.find { it.dia == "$hoy" }?.rutina)?.let { return it }
        val suyas = delPlan.filter { it.ejercicios.isNotEmpty() } // sin ninguno, esta semana no toca
        if (suyas.isNotEmpty()) semana.firstNotNullOfOrNull { d -> una(d.rutina)?.takeIf { d.dia > "$hoy" } }?.let { return it }
        if (ciclo?.estado == EntrenoCiclo.EN_ESPERA) suyas.find { !it.opcional }?.let { return it } // empieza dentro de más de una semana
        return suyas.ifEmpty { rutinas }.let { de -> de.find { hoy.dayOfWeek.value % 7 in it.dias } ?: de.firstOrNull() }
    }

    /** Las de hoy de un ejercicio, también si está apuntado dos veces (aquí y a Talia). */
    fun hechas(ejercicio: String): List<EntrenoSerie> = sesion?.ejercicios.orEmpty().filter { it.clave == ejercicio }.flatMap { it.series }

    /** Cuántas cuentan: las de aproximación, no. */
    fun van(ejercicio: String) = hechas(ejercicio).count { !it.deAproximacion }
}

/** Un plan de varias semanas. Lo de cada una lo decide el servidor; aquí solo se sabe en cuál se está. */
@Serializable
data class EntrenoCiclo(
    @SerialName("name") val nombre: String,
    @SerialName("week") val semana: Int = 1,
    @SerialName("weeks") val semanas: Int = 1,
    @SerialName("phase") val fase: String = "",
    /** El primer día de la semana 1. */
    @SerialName("starts") val empieza: String = "",
    @SerialName("state") val estado: String = EN_MARCHA,
    /** La semana de lo guardado, si ya se está en otra: los objetivos aún son los suyos. */
    @Transient val atrasada: Int? = null,
) {
    /** Sin red, lo guardado puede ser de otra semana. */
    fun en(hoy: LocalDate): EntrenoCiclo {
        val dias = runCatching { ChronoUnit.DAYS.between(LocalDate.parse(empieza), hoy) }.getOrNull() ?: return this
        val todas = 1..semanas.coerceAtLeast(1)
        val va = Math.floorDiv(dias, 7L).toInt() + 1
        val es = if (va < 1) EN_ESPERA else if (va > todas.last) ACABADO else EN_MARCHA
        val antes = semana.coerceIn(todas)
        val ahora = va.coerceIn(todas)
        return copy(
            semana = ahora, estado = es, fase = if (ahora == antes) fase else "",
            atrasada = atrasada ?: antes.takeIf { ahora != antes || es == ACABADO && estado != ACABADO },
        )
    }

    companion object {
        const val EN_ESPERA = "waiting"
        const val EN_MARCHA = "running"
        const val ACABADO = "done"
    }
}

/** Algo que conviene saber antes de entrenar. */
@Serializable
data class EntrenoAviso(
    @SerialName("kind") val que: String = "",
    @SerialName("text") val texto: String,
    /** Su clave, si es de uno. */
    @SerialName("exercise") val ejercicio: String? = null,
)

@Serializable
data class EntrenoDia(@SerialName("day") val dia: String, @SerialName("routine_id") val rutina: String? = null)

@Serializable
data class EntrenoRutina(
    val id: String,
    @SerialName("name") val nombre: String,
    /** 0 domingo … 6 sábado. */
    @SerialName("days") val dias: List<Int> = emptyList(),
    @SerialName("items") val ejercicios: List<EntrenoPlan> = emptyList(),
    /** Lo que dura, si la persona lo ha dicho. */
    @SerialName("minutes") val minutos: Int? = null,
    @SerialName("warmup") val calentamiento: List<EntrenoPaso> = emptyList(),
    @SerialName("in_plan") val enPlan: Boolean = false,
    @SerialName("optional") val opcional: Boolean = false,
    /** Al acabar. */
    @SerialName("mobility") val movilidad: List<EntrenoPaso> = emptyList(),
)

/** Un paso del calentamiento o de la movilidad. */
@Serializable
data class EntrenoPaso(
    val id: String,
    @SerialName("name") val nombre: String,
    /** «10 por lado», «5 min». */
    @SerialName("amount") val cantidad: String = "",
    @SerialName("how") val como: String? = null,
)

@Serializable
enum class EntrenoTipo {
    @SerialName("reps") REPES,
    @SerialName("time") TIEMPO,
    @SerialName("distance") DISTANCIA,
}

/** Un ejercicio de la rutina, con lo propuesto para hoy. Con [series] a 0 se ha añadido aquí: las que se quieran. */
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
    /** Antes de la primera serie, con menos peso. No se apuntan. */
    @SerialName("ramp") val aproximacion: List<EntrenoSerie> = emptyList(),
    /** Los que llevan el mismo se hacen alternando. */
    @SerialName("group") val pareja: String? = null,
    /** Las repeticiones son de cada lado. */
    @SerialName("each_side") val cadaLado: Boolean = false,
    /** Lo que se recuerda de una molestia, si carga esa zona. */
    @SerialName("pain") val molestia: String? = null,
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
    /** [TRABAJO] o [APROXIMACION]; null, no se ha dicho. */
    @SerialName("type") val clase: String? = null,
    /** Cuándo se hizo, si se ha apuntado aquí. No es del servidor. */
    @Serializable(Hora::class) val hecha: Instant? = null,
) {
    val deAproximacion get() = clase == APROXIMACION

    companion object {
        const val TRABAJO = "work"
        const val APROXIMACION = "ramp"
    }
}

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
    /** Las que cuentan. */
    val series get() = ejercicios.sumOf { x -> x.series.count { !it.deAproximacion } }
}

/** Todo lo que se puede apuntar, para buscarlo sin red. */
@Serializable
data class EntrenoCatalogo(@SerialName("exercises") val ejercicios: List<EntrenoConocido> = emptyList())

@Serializable
data class EntrenoConocido(
    @SerialName("exercise") val clave: String,
    @SerialName("name") val nombre: String,
    @SerialName("kind") val tipo: EntrenoTipo = EntrenoTipo.REPES,
    /** «Pecho · barra». */
    @SerialName("about") val que: String = "",
    /** Otros nombres. */
    @SerialName("aliases") val otros: List<String> = emptyList(),
    /** Una serie de la última vez. */
    @SerialName("start") val empieza: EntrenoSerie? = null,
    @SerialName("last") val ultima: EntrenoUltima? = null,
) {
    /** Para hacerlo hoy sin que esté en la rutina. */
    fun plan() = EntrenoPlan(
        clave, nombre, tipo, ultima = ultima, descanso = 90,
        propuesta = empieza ?: when (tipo) {
            EntrenoTipo.REPES -> EntrenoSerie(repes = 10)
            EntrenoTipo.TIEMPO -> EntrenoSerie(segundos = 30)
            EntrenoTipo.DISTANCIA -> EntrenoSerie(metros = 20.0)
        },
    )
}

/** Lo elegido para un entreno. Solo está aquí: al servidor va lo que se hace. */
@Serializable
data class EntrenoMesa(
    val dia: String,
    /** Con cuál se ha empezado. */
    val rutina: String? = null,
    val anadidos: List<EntrenoPlan> = emptyList(),
    /** Lo marcado del calentamiento y de la movilidad. Si se cambia de rutina, sigue hecho. */
    val calentado: Set<String> = emptySet(),
)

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

/** Cómo se llama su ejercicio, si se apuntó sin estar en una rutina. */
fun Rechazada.ejercicioEntreno(): String? = cuerpo.texto(NOMBRE)

fun idSerieEntreno() = "${UUID.randomUUID()}".replace("-", "")

// Con «_» delante no se mandan: son para enseñar una serie de un ejercicio que no está en ninguna rutina.
private const val NOMBRE = "_name"
private const val TIPO = "_kind"
private const val MESA = "entreno-mesa"
private const val DESCANSO = "entreno-descanso"

private fun serie(x: JsonElement) = json.decodeFromJsonElement<EntrenoSerie>(x)

/** Entre una serie y otra. */
@Serializable
data class EntrenoDescanso(
    /** En milisegundos, por el reloj. */
    val fin: Long,
    val segundos: Int,
    /** Qué viene después. */
    val sigue: String,
) {
    override fun toString() = "EntrenoDescanso"
}

/**
 * Lo que toca y lo que se va haciendo. El id de una serie lo pone la app y el servidor lo respeta:
 * apuntarla y corregirla son la misma operación. Contrato: `api/fixtures/entreno/`.
 */
class Entreno internal constructor(casa: Homeserver) : AppConCola(casa, "entreno", sonda = "today.get") {
    val hoy = lectura("hoy", EntrenoHoy.serializer(), ::con) { pide("today.get", EntrenoHoy.serializer()) }
    val progreso = lectura("progreso", EntrenoProgreso.serializer()) { pide("progress.get", EntrenoProgreso.serializer()) }

    val catalogo = lectura("catalogo", EntrenoCatalogo.serializer()) { pide("exercises.get", EntrenoCatalogo.serializer()) }

    private val puesta = MutableStateFlow<EntrenoMesa?>(null)

    /** null: aún no se ha leído, con [prepara]. */
    val mesa: StateFlow<EntrenoMesa?> = puesta.asStateFlow()

    override fun olvida(porPedir: Boolean) {
        super.olvida(porPedir)
        puesta.value = null
    }

    /** Pone o cambia lo elegido para [dia]. Lo de otro día ya no cuenta. */
    suspend fun prepara(dia: String, como: (EntrenoMesa) -> EntrenoMesa = { it }) = casa.enLocal {
        val hay = casa.almacen.lee(MESA)?.let { runCatching { json.decodeFromString(EntrenoMesa.serializer(), it.decodeToString()) }.getOrNull() }?.takeIf { it.dia == dia }
            ?: EntrenoMesa(dia)
        val queda = como(hay)
        puesta.value = queda
        if (queda != hay && casa.vinculo.value != null) siSePuede { casa.almacen.guarda(MESA, json.encodeToString(EntrenoMesa.serializer(), queda).toByteArray()) }
    }

    /** El que está en marcha; null, ninguno. En el acto: lo llama un receptor, que acaba enseguida. */
    fun guardaDescanso(d: EntrenoDescanso?) {
        if (d != null && casa.vinculo.value == null) return
        siSePuede { casa.almacen.guarda(DESCANSO, d?.let { json.encodeToString(EntrenoDescanso.serializer(), it).toByteArray() } ?: ByteArray(0)) }
    }

    /** El que se guardó, si aún le queda. Con más de lo que dura es que han cambiado la hora del móvil. */
    fun descansoGuardado(): EntrenoDescanso? =
        casa.almacen.lee(DESCANSO)?.let { runCatching { json.decodeFromString(EntrenoDescanso.serializer(), it.decodeToString()) }.getOrNull() }
            ?.takeIf { it.fin - casa.reloj.millis() in 1..it.segundos * 1000L }

    /** El catálogo es grande y cambia poco: una vez al día, y no detrás de cada serie. false: no ha llegado. */
    suspend fun traeCatalogo(yaMismo: Boolean = false): Boolean {
        catalogo.loGuardado()
        if (!yaMismo && catalogo.estado.value.de?.dia() == ahora().dia()) return true
        return catalogo.refresca().also { catalogo.mirada = false }
    }

    /** Una serie recién hecha. Su id, de [idSerieEntreno]. */
    suspend fun apunta(ejercicio: String, s: EntrenoSerie, id: String = idSerieEntreno(), nombre: String? = null, tipo: EntrenoTipo = EntrenoTipo.REPES) {
        val nueva = s.copy(id = id, hecha = ahora())
        crea("set.save", nueva.id) {
            pon(ejercicio, nueva)
            if (nombre != null) llama(nombre, tipo)
        }
    }

    /** Deja así la serie con ese id, entera. Si se había quitado, vuelve. */
    suspend fun corrige(ejercicio: String, s: EntrenoSerie) {
        // Cuándo se hizo no cambia: si vuelve, vuelve a su día.
        val sesion = hoy.loGuardado()?.sesion
        val de = s.hecha ?: sesion?.empieza ?: ahora()
        escribe("set.save", s.id, Papel.CAMBIA, junta = "") {
            pon(ejercicio, s.copy(hecha = de))
            sesion?.ejercicios?.find { it.clave == ejercicio }?.let { llama(it.nombre, it.tipo) }
        }
    }

    private fun JsonObjectBuilder.llama(nombre: String, tipo: EntrenoTipo) {
        put(NOMBRE, nombre)
        put(TIPO, json.encodeToJsonElement(tipo))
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
        val base = if (dia > v.dia) v.sinLoDelDia().copy(dia = dia) else v
        if (dia != base.dia) return v
        val clave = e.texto("exercise").orEmpty()
        val sesion = base.sesion ?: EntrenoSesion(dia, hecha)
        val i = sesion.ejercicios.indexOfLast { it.clave == clave }
        val ejercicios = if (i >= 0) sesion.ejercicios.mapIndexed { j, x -> if (j == i) x.copy(series = x.series + s) else x } else {
            val plan = v.rutinas.firstNotNullOfOrNull { r -> r.ejercicios.find { it.clave == clave } }
            val tipo = e.cuerpo[TIPO]?.let { json.decodeFromJsonElement<EntrenoTipo>(it) }
            sesion.ejercicios + EntrenoEjercicio(clave, plan?.nombre ?: e.texto(NOMBRE) ?: "Otro ejercicio", plan?.tipo ?: tipo ?: EntrenoTipo.REPES, series = listOf(s))
        }
        return base.copy(sesion = sesion.copy(ejercicios = ejercicios))
    }
}
