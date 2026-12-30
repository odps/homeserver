package io.github.odps.homeserver.nucleo

import java.time.DateTimeException
import java.time.DayOfWeek
import java.time.Duration
import java.time.Instant
import java.time.LocalDate
import java.time.ZoneId
import java.time.temporal.ChronoUnit
import java.time.temporal.TemporalAdjusters
import kotlinx.serialization.KSerializer
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.SerializationException
import kotlinx.serialization.descriptors.PrimitiveKind
import kotlinx.serialization.descriptors.PrimitiveSerialDescriptor
import kotlinx.serialization.encoding.Decoder
import kotlinx.serialization.encoding.Encoder
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonNull
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonObjectBuilder
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.decodeFromJsonElement
import kotlinx.serialization.json.encodeToJsonElement
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.put

private val MADRID = ZoneId.of("Europe/Madrid")
private const val DIAS = 14L // los que lleva la pantalla
private const val CASI = 1e-9
private const val MAX_CANTIDAD = 1_000_000.0
private val CAMPOS = listOf("name", "emoji", "kind", "target", "unit", "freq", "weekdays", "times", "remind")

internal object HabitosFecha : KSerializer<LocalDate> {
    override val descriptor = PrimitiveSerialDescriptor("HabitosFecha", PrimitiveKind.STRING)
    override fun serialize(encoder: Encoder, value: LocalDate) = encoder.encodeString(value.toString())
    override fun deserialize(decoder: Decoder): LocalDate =
        try {
            LocalDate.parse(decoder.decodeString())
        } catch (_: DateTimeException) {
            throw SerializationException("día que no se entiende")
        }
}

@Serializable
enum class HabitosTipo {
    @SerialName("yes_no") SI_NO,
    @SerialName("amount") CANTIDAD,
}

@Serializable
enum class HabitosCada {
    @SerialName("daily") DIA,

    /** Unos días de la semana: [Habito.dias]. */
    @SerialName("weekdays") DIAS,

    /** Unas veces por semana, cualquier día: [Habito.veces]. */
    @SerialName("weekly") SEMANA,
}

@Serializable
data class HabitosMarca(@SerialName("day") @Serializable(HabitosFecha::class) val dia: LocalDate, @SerialName("amount") val cantidad: Double)

/** Lo que la persona elige de un hábito. */
@Serializable
data class HabitoDatos(
    @SerialName("name") val nombre: String,
    val emoji: String? = null,
    @SerialName("kind") val tipo: HabitosTipo,
    @SerialName("target") val objetivo: Double? = null,
    @SerialName("unit") val unidad: String? = null,
    @SerialName("freq") val cada: HabitosCada,
    /** 1 es lunes, y 7, domingo. */
    @SerialName("weekdays") val dias: List<Int> = emptyList(),
    @SerialName("times") val veces: Int? = null,
    /** HH:MM en Madrid. */
    @SerialName("remind") val aviso: String? = null,
) {
    /** Sin lo que no es de su tipo, y como lo va a devolver el servidor. */
    fun limpio(): HabitoDatos {
        val siempre = cada == HabitosCada.DIAS && dias.distinct().size == 7 || cada == HabitosCada.SEMANA && veces == 7
        val c = if (siempre) HabitosCada.DIA else cada
        val mide = tipo == HabitosTipo.CANTIDAD
        return copy(
            nombre = nombre.trim(), emoji = emoji?.trim()?.ifEmpty { null },
            objetivo = objetivo.takeIf { mide }, unidad = unidad?.trim()?.ifEmpty { null }.takeIf { mide },
            cada = c, dias = if (c == HabitosCada.DIAS) dias.distinct().sorted() else emptyList(), veces = veces.takeIf { c == HabitosCada.SEMANA },
        )
    }
}

@Serializable
data class Habito(
    val id: String,
    val rev: Long = 0,
    @SerialName("name") val nombre: String,
    val emoji: String? = null,
    @SerialName("kind") val tipo: HabitosTipo = HabitosTipo.SI_NO,
    @SerialName("target") val objetivo: Double? = null,
    @SerialName("unit") val unidad: String? = null,
    /** Lo que suma un toque. */
    @SerialName("step") val paso: Double? = null,
    @SerialName("freq") val cada: HabitosCada = HabitosCada.DIA,
    @SerialName("weekdays") val dias: List<Int> = emptyList(),
    @SerialName("times") val veces: Int? = null,
    @SerialName("remind") val aviso: String? = null,
    @SerialName("archived") val archivado: Boolean = false,
    /** Antes de este día no contaba. */
    @SerialName("start") @Serializable(HabitosFecha::class) val desde: LocalDate = LocalDate.EPOCH,
    @SerialName("streak") internal val rachaDada: Int = 0,
    @SerialName("best") internal val mejorDada: Int = 0,
    @SerialName("marks") val marcas: List<HabitosMarca> = emptyList(),
    // Estos dos los pone la app al recibirlo: desde cuándo están todas las marcas, y cuánto de la racha es de antes.
    @SerialName("app_from") @Serializable(HabitosFecha::class) internal val ventana: LocalDate = LocalDate.EPOCH,
    @SerialName("app_before") internal val antes: Int = 0,
) {
    val mide get() = tipo == HabitosTipo.CANTIDAD
    val semanal get() = cada == HabitosCada.SEMANA

    /** Lo que hay que hacer un día para darlo por hecho. */
    val meta: Double get() = objetivo?.takeIf { mide && it > 0 } ?: 1.0

    /** Cuántas veces a la semana. */
    val porSemana get() = when (cada) {
        HabitosCada.DIA -> 7
        HabitosCada.DIAS -> dias.size
        HabitosCada.SEMANA -> maxOf(veces ?: 1, 1)
    }

    val datos get() = HabitoDatos(nombre, emoji, tipo, objetivo, unidad, cada, dias, veces, aviso)

    fun cantidad(dia: LocalDate): Double = marcas.find { it.dia == dia }?.cantidad ?: 0.0
    fun hecho(dia: LocalDate) = cantidad(dia) >= meta - CASI
    fun hechosEnSemana(dia: LocalDate): Int = lunes(dia).let { l -> (0L..6).count { hecho(l.plusDays(it)) } }

    /** Los semanales, hasta que se llega a las veces; el día que se hizo sigue tocando. */
    fun toca(dia: LocalDate): Boolean = when (cada) {
        HabitosCada.DIA -> true
        HabitosCada.DIAS -> dia.dayOfWeek.value in dias
        HabitosCada.SEMANA -> hecho(dia) || hechosEnSemana(dia) < porSemana
    }

    /** Las marcas de ese día están aquí. De la primera semana, puede que solo las del final. */
    fun seSabe(dia: LocalDate) = dia >= ventana

    /** Toca, pero no hace falta que sea ese día: queda semana de sobra, o ya no se sabe cómo fue. */
    fun puedeEsperar(dia: LocalDate): Boolean =
        semanal && !hecho(dia) && (!seSabe(lunes(dia)) || porSemana - hechosEnSemana(dia) < 8 - dia.dayOfWeek.value)

    /**
     * La racha de ahora, con las mismas cuentas que el servidor: días seguidos de los que tocan o, si es semanal,
     * semanas. Lo de hoy sin hacer no la corta. Lo de antes de las marcas que hay aquí es lo que dijo él.
     */
    fun racha(hoy: LocalDate): Int = seguidos(hoy).let { (n, cortada) -> if (cortada) n else n + antes }

    fun mejor(hoy: LocalDate): Int = maxOf(mejorDada, racha(hoy))

    private fun seguidos(hoy: LocalDate): Pair<Int, Boolean> {
        var n = 0
        val paso = if (semanal) 7L else 1L
        val primero = if (semanal) lunes(hoy) else hoy
        var d = primero
        while (d >= ventana) {
            when {
                if (semanal) hechosEnSemana(d) >= porSemana else hecho(d) -> n += if (semanal || toca(d)) 1 else 0
                d != primero && (semanal || toca(d)) -> return n to true
            }
            d = d.minusDays(paso)
        }
        return n to false
    }

    /** Recién contestado el día [hoy]. */
    internal fun recibido(hoy: LocalDate): Habito {
        val h = copy(ventana = hoy.minusDays(DIAS - 1))
        val (n, cortada) = h.seguidos(hoy)
        return h.copy(antes = if (cortada) 0 else maxOf(rachaDada - n, 0))
    }

    internal fun con(dia: LocalDate, cantidad: Double) = copy(
        marcas = (marcas.filter { it.dia != dia } + HabitosMarca(dia, cantidad)).filter { it.cantidad > 0 }.sortedBy { it.dia },
        desde = if (cantidad > 0) minOf(desde, dia) else desde,
    )

    internal fun con(d: HabitoDatos): Habito {
        val mismas = tipo == d.tipo && objetivo == d.objetivo && cada == d.cada && dias == d.dias && veces == d.veces
        return copy(
            nombre = d.nombre, emoji = d.emoji, tipo = d.tipo, objetivo = d.objetivo, unidad = d.unidad, cada = d.cada, dias = d.dias, veces = d.veces, aviso = d.aviso,
            paso = d.objetivo?.let(::paso), antes = if (mismas) antes else 0, // con otras cuentas, la racha la sabe el servidor
        )
    }
}

/** El diario de un día. */
@Serializable
data class HabitosDiario(
    @SerialName("day") @Serializable(HabitosFecha::class) val dia: LocalDate,
    /** De 1 a 5, como [energia]. */
    @SerialName("mood") val animo: Int? = null,
    @SerialName("energy") val energia: Int? = null,
    @SerialName("sleep_hours") val sueno: Double? = null,
    @SerialName("note") val nota: String? = null,
    @SerialName("tags") val etiquetas: List<String> = emptyList(),
) {
    // Es lo más personal que hay aquí: que no acabe en un log.
    override fun toString() = "HabitosDiario($dia)"
}

@Serializable
data class HabitosPantalla(
    @SerialName("today") @Serializable(HabitosFecha::class) val hoy: LocalDate = LocalDate.EPOCH,
    @SerialName("habits") val habitos: List<Habito> = emptyList(),
    @SerialName("entries") val diario: List<HabitosDiario> = emptyList(),
) {
    fun diario(dia: LocalDate): HabitosDiario = diario.find { it.dia == dia } ?: HabitosDiario(dia)

    /** Los que ya contaban ese día. */
    fun en(dia: LocalDate): List<Habito> = habitos.filter { it.desde <= dia }

    /** Hechos y todos los de ese día. Uno semanal que puede esperar a otro día no cuenta como pendiente. */
    fun cuenta(dia: LocalDate): Pair<Int, Int> = en(dia).filter { it.toca(dia) && !it.puedeEsperar(dia) }.let { l -> l.count { it.hecho(dia) } to l.size }
}

/** Algo que el servidor no ha querido, para enseñarlo. */
sealed interface HabitosNo {
    val clave: String
    val motivo: String

    /** [id] y [rev]: con los que se corrige, con [Habitos.cambia]. [ahora]: si ha cambiado en otro sitio, cómo está allí. */
    data class DeHabito(
        override val clave: String, override val motivo: String, val id: String, val rev: Long, val datos: HabitoDatos, val ahora: Habito?,
    ) : HabitosNo

    data class DeMarca(override val clave: String, override val motivo: String, val id: String, val dia: LocalDate) : HabitosNo

    /** [nota]: la que se escribió, si era eso. */
    data class DelDiario(override val clave: String, override val motivo: String, val dia: LocalDate, val nota: String?) : HabitosNo {
        override fun toString() = "DelDiario($dia)"
    }
}

/** Contrato: `api/fixtures/habitos/`. */
class Habitos internal constructor(casa: Homeserver) : AppConCola(casa, "habitos", sonda = "today.get") {
    /** Hoy, los 13 días de antes y su diario. */
    val pantalla: Lectura<HabitosPantalla> = lectura("pantalla", HabitosPantalla.serializer(), ::con, vacio = HabitosPantalla()) {
        pide("today.get", HabitosPantalla.serializer()).let { v -> v.copy(habitos = v.habitos.map { it.recibido(v.hoy) }) }
    }

    /** En Madrid, como toda la suite, y no donde esté el móvil. */
    val hoy: LocalDate get() = casa.reloj.instant().atZone(MADRID).toLocalDate()

    /** Cuándo deja de ser [hoy]: para el widget, que nadie abre a medianoche. */
    val cambiaDeDia: Instant get() = hoy.plusDays(1).atStartOfDay(MADRID).toInstant()

    // ---- Marcar ----

    /**
     * El toque de siempre: en uno de sí o no, lo contrario de lo que hay; en uno de cantidad, un paso más.
     * [apuntada]: en cuanto está en el disco, sin esperar a la red.
     */
    suspend fun toca(id: String, dia: LocalDate, apuntada: () -> Unit = {}) {
        val este = idDeAhora(id)
        val visto = pantalla.loGuardado()?.habitos?.find { it.id == este } ?: return
        marca(este, dia, apuntada) {
            // Lo que haya ahora mismo: con dos toques seguidos, el segundo cuenta con el primero.
            val h = pantalla.estado.value.valor?.habitos?.find { it.id == este } ?: visto
            if (h.mide) h.cantidad(dia) + (h.paso ?: paso(h.meta)) else if (h.hecho(dia)) 0.0 else 1.0
        }
    }

    /** Cómo queda ese día; 0 la quita. */
    suspend fun pon(id: String, dia: LocalDate, cantidad: Double, apuntada: () -> Unit = {}) = marca(idDeAhora(id), dia, apuntada) { cantidad }

    private suspend fun marca(id: String, dia: LocalDate, apuntada: () -> Unit, cuanto: () -> Double) {
        // Cada marca es su propia cosa: su respuesta trae el `rev` del hábito, y con él un cambio pendiente ya no
        // vería que se ha cambiado en otro sitio. Se creó con el id de entonces, que pudo ser el provisional.
        val cosa = casa.enLocal { mias().find { it.op == "habitos/mark.set" && it.texto("habit_id") == id && it.texto("day") == "$dia" }?.cosa } ?: "$id $dia"
        escribe("mark.set", cosa, junta = "", tras = listOf(id).filter(::esProvisional), apuntada = apuntada) {
            put("habit_id", id)
            put("day", "$dia")
            put("amount", (Math.round(cuanto() * 1000) / 1000.0).coerceIn(0.0, MAX_CANTIDAD))
            put("at", casa.reloj.instant().truncatedTo(ChronoUnit.MILLIS).toString())
        }
    }

    // ---- El diario ----
    // Cada campo por su lado: si el servidor no quiere una nota, el ánimo de ese día sale igual.

    /** null lo quita. */
    suspend fun animo(dia: LocalDate, valor: Int?) = diario(dia, "mood") { put("mood", valor ?: 0) }

    suspend fun energia(dia: LocalDate, valor: Int?) = diario(dia, "energy") { put("energy", valor ?: 0) }

    /** Se pone a golpe de media hora: espera un poco, para mandar solo la última. */
    suspend fun sueno(dia: LocalDate, horas: Double?) = diario(dia, "sleep", Duration.ofSeconds(1)) { put("sleep_hours", horas ?: -1.0) }

    suspend fun etiquetas(dia: LocalDate, todas: List<String>) = diario(dia, "tags") { put("tags", JsonArray(todas.map(::JsonPrimitive))) }

    /** [era]: la que había al empezar a escribir. Si entre tanto es otra, el servidor guarda las dos. */
    suspend fun nota(dia: LocalDate, texto: String, era: String) = diario(dia, "note") {
        put("note", texto)
        put("note_was", era)
    }

    private suspend fun diario(dia: LocalDate, campo: String, espera: Duration = Duration.ZERO, que: JsonObjectBuilder.() -> Unit) {
        escribe("entry.set", "diario $dia", junta = campo, espera = espera) {
            put("day", "$dia")
            que()
        }
    }

    // ---- Los hábitos ----

    suspend fun nuevo(d: HabitoDatos) {
        crea("habit.create") { pon(d) }
    }

    /** [rev]: la del que se vio al abrirlo. Vale también con uno rechazado: lo corrige y sale otra vez. */
    suspend fun cambia(id: String, rev: Long, d: HabitoDatos) {
        escribe("habit.update", id, Papel.CAMBIA, junta = "") {
            put("id", id)
            put("if_rev", rev.takeIf { it > 0 })
            pon(d)
        }
    }

    /** Ha cambiado en otro sitio, y la persona quiere lo suyo. */
    suspend fun dejaLoMio(no: HabitosNo.DeHabito) = reintenta(no.clave) { no.ahora?.let { put("if_rev", it.rev) } }

    /** La nota que no ha querido, en lugar de [hay], la guardada: ya se han visto las dos. */
    suspend fun dejaMiNota(no: HabitosNo.DelDiario, hay: String) = reintenta(no.clave) { put("note_was", hay) }

    /** Si detrás ya hay otra igual más nueva, esta no se enseña: volvería a la vista algo ya cambiado. */
    override fun alRechazar(e: Escritura, r: Rechazada): TrasElNo {
        val hayOtra = mias().any { it.id != e.id && it.op == e.op && it.cosa == e.cosa && it.junta == e.junta && it.motivo == null }
        return if (hayOtra) TrasElNo.Tira else super.alRechazar(e, r)
    }

    /** Va entero: lo que no lleva, se quita. */
    private fun JsonObjectBuilder.pon(d: HabitoDatos) {
        val j = json.encodeToJsonElement(d.limpio()).jsonObject
        CAMPOS.forEach { put(it, j[it] ?: JsonNull) }
    }

    fun no(r: Rechazada): HabitosNo? = runCatching {
        fun dia() = LocalDate.parse(r.cuerpo.texto("day"))
        when (r.op) {
            "habit.create", "habit.update" -> {
                val ahora = r.actual?.let { json.decodeFromJsonElement<Habito>(it) }.takeIf { r.codigo == "conflict" }
                HabitosNo.DeHabito(
                    r.clave, if (r.codigo == "not_found") "Ya no está: se habrá borrado en otro sitio." else r.motivo, r.cosa,
                    ahora?.rev ?: r.cuerpo.texto("if_rev")?.toLongOrNull() ?: 0, json.decodeFromJsonElement(r.cuerpo), ahora,
                )
            }
            "mark.set" -> HabitosNo.DeMarca(r.clave, r.motivo, r.cuerpo.texto("habit_id")!!, dia())
            "entry.set" -> HabitosNo.DelDiario(r.clave, r.motivo, dia(), r.cuerpo.texto("note"))
            else -> null
        }
    }.getOrNull()

    // ---- Cómo queda ----

    private fun con(v: HabitosPantalla, e: Escritura): HabitosPantalla {
        if (e.op == "habitos/entry.set") return v.conDiario(e)
        val id = e.texto("habit_id") ?: e.cosa!!
        val r = e.respuesta
        if (r != null) {
            // Una marca de uno que ya no está contesta vacío; uno archivado en la web tampoco sale.
            val h = r["habit"]?.let { json.decodeFromJsonElement<Habito>(it) }?.takeIf { !it.archivado }?.recibido(hoy)
                ?: return v.copy(habitos = v.habitos.filter { it.id != id })
            val esta = v.habitos.any { it.id == h.id }
            return v.copy(habitos = if (esta || e.papel != Papel.CREA) v.habitos.map { if (it.id == h.id) h else it } else v.habitos + h)
        }
        fun cambia(como: (Habito) -> Habito) = v.copy(habitos = v.habitos.map { if (it.id == id) como(it) else it })
        return when (e.op) {
            "habitos/mark.set" -> cambia { it.con(LocalDate.parse(e.texto("day")), e.texto("amount")!!.toDouble()) }
            "habitos/habit.update" -> cambia { it.con(json.decodeFromJsonElement<HabitoDatos>(e.cuerpo)) }
            "habitos/habit.create" -> v.copy(
                habitos = v.habitos.filter { it.id != id } +
                    json.decodeFromJsonElement<HabitoDatos>(e.cuerpo).let { d -> Habito(id, nombre = d.nombre, desde = hoy, ventana = hoy.minusDays(DIAS - 1)).con(d) },
            )
            else -> v
        }
    }

    private fun HabitosPantalla.conDiario(e: Escritura): HabitosPantalla {
        val dia = LocalDate.parse(e.texto("day"))
        val x = if (e.respuesta != null) e.respuesta["entry"]?.let { json.decodeFromJsonElement<HabitosDiario>(it) } else {
            fun <T> si(campo: String, antes: T, nuevo: (String) -> T): T = if (campo in e.cuerpo) nuevo(e.texto(campo).orEmpty()) else antes
            val d = diario(dia)
            d.copy(
                animo = si("mood", d.animo) { it.toInt().takeIf { n -> n > 0 } },
                energia = si("energy", d.energia) { it.toInt().takeIf { n -> n > 0 } },
                sueno = si("sleep_hours", d.sueno) { it.toDouble().takeIf { n -> n >= 0 } },
                nota = si("note", d.nota) { it.trim().ifEmpty { null } },
                etiquetas = (e.cuerpo["tags"] as? JsonArray)?.map { (it as JsonPrimitive).content } ?: d.etiquetas,
            )
        }
        return copy(diario = diario.filter { it.dia != dia && it.dia != x?.dia } + listOfNotNull(x.takeIf { it != HabitosDiario(dia) }))
    }
}

/** Como el del servidor: lo que suma un toque, hasta que lo dice él. */
private fun paso(objetivo: Double): Double = when {
    objetivo <= 12 -> 1.0
    objetivo <= 60 -> 5.0
    objetivo <= 300 -> 10.0
    else -> maxOf(Math.round(objetivo / 10).toDouble(), 1.0)
}

private fun lunes(dia: LocalDate): LocalDate = dia.with(TemporalAdjusters.previousOrSame(DayOfWeek.MONDAY))
