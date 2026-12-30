package io.github.odps.homeserver.nucleo

import java.time.DateTimeException
import java.time.Instant
import java.time.LocalDate
import java.time.YearMonth
import java.time.ZoneId
import java.time.temporal.ChronoUnit.DAYS
import java.util.Locale
import kotlin.math.roundToInt
import kotlinx.serialization.KSerializer
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.SerializationException
import kotlinx.serialization.Transient
import kotlinx.serialization.descriptors.PrimitiveKind
import kotlinx.serialization.descriptors.PrimitiveSerialDescriptor
import kotlinx.serialization.encoding.Decoder
import kotlinx.serialization.encoding.Encoder
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonObjectBuilder
import kotlinx.serialization.json.decodeFromJsonElement
import kotlinx.serialization.json.put

// Lo que contesta car.get. Un campo que falta es «no se sabe», nunca un 0.

@Serializable
data class CocheTodo(
    @SerialName("vehicles") val vehiculos: List<CocheVehiculo> = emptyList(),
    @SerialName("stations") val gasolineras: CocheGasolineras? = null,
)

@Serializable
data class CocheVehiculo(
    val id: String,
    @SerialName("name") val nombre: String,
    /** null: no la ha puesto, o el servidor aún no la da. */
    @SerialName("plate") val matricula: String? = null,
    /** «l» o «kWh». */
    @SerialName("unit") val unidad: String = "l",
    @SerialName("start_km") val kmIniciales: Int = 0,
    @SerialName("last_km") val ultimoKm: Int = 0,
    @SerialName("last_km_day") @Serializable(CocheFecha::class) val ultimoDia: LocalDate,
    @SerialName("km_per_day") val kmAlDia: Double? = null,
    @SerialName("avg_l100") val consumoMedio: Double? = null,
    @SerialName("last_l100") val consumoUltimo: Double? = null,
    @SerialName("months") val meses: List<CocheMes> = emptyList(),
    /** Los 10 últimos, del más nuevo al más antiguo. */
    @SerialName("refuels") val repostajes: List<CocheRepostaje> = emptyList(),
    @SerialName("tasks") val tareas: List<CocheTarea> = emptyList(),
) {
    val electrico get() = unidad == "kWh"

    /** Los de ese día, al ritmo de siempre. Los hace el móvil, para que sigan bien sin red. */
    fun kmEl(dia: LocalDate): Int =
        (ultimoKm + ((kmAlDia ?: 0.0) * DAYS.between(ultimoDia, dia).coerceAtMost(365)).roundToInt()).coerceAtLeast(kmIniciales)
}

@Serializable
data class CocheMes(
    /** AAAA-MM. */
    @SerialName("month") val mes: String,
    @SerialName("fuel_cents") val combustible: Long = 0,
    @SerialName("other_cents") val otros: Long = 0,
)

@Serializable
data class CocheRepostaje(
    val id: String,
    @SerialName("day") @Serializable(CocheFecha::class) val dia: LocalDate,
    val km: Int,
    @SerialName("liters") val litros: Double,
    /** Por litro o kWh. */
    @SerialName("price") val precio: Double,
    @SerialName("total_cents") val centimos: Long,
    /** No llenó. */
    @SerialName("partial") val aMedias: Boolean = false,
    @SerialName("station") val gasolinera: String? = null,
    /** El del tramo que cierra. */
    @SerialName("l100") val consumo: Double? = null,
)

@Serializable
data class CocheTarea(
    val id: String,
    val rev: Long = 0,
    @SerialName("name") val nombre: String,
    @SerialName("due_day") @Serializable(CocheFecha::class) val dia: LocalDate? = null,
    @SerialName("due_km") val km: Int? = null,
    @SerialName("soon_from") @Serializable(CocheFecha::class) val prontoDesde: LocalDate? = null,
    @SerialName("over_from") @Serializable(CocheFecha::class) val vencidaDesde: LocalDate? = null,
    /** No tiene cada cuánto toca: sin la próxima fecha, al darla por hecha deja de avisar. */
    @SerialName("one_off") val suelta: Boolean = false,
    /** Dada por hecha y sin enviar: hasta que conteste el servidor, la próxima solo se sabe si la ha puesto la persona. */
    @Transient val hecha: CocheHecho? = null,
) {
    fun estado(hoy: LocalDate) = when {
        vencidaDesde != null && vencidaDesde <= hoy -> CocheEstado.VENCIDA
        prontoDesde != null && prontoDesde <= hoy -> CocheEstado.PRONTO
        else -> CocheEstado.BIEN
    }
}

enum class CocheEstado { VENCIDA, PRONTO, BIEN }

@Serializable
data class CocheGasolineras(
    /** El elegido en la web: no es donde está el móvil. */
    @SerialName("town") val municipio: String,
    @SerialName("fuel") val carburante: String,
    @SerialName("updated_at") @Serializable(Hora::class) val de: Instant,
    @SerialName("items") val baratas: List<CocheGasolinera> = emptyList(),
)

@Serializable
data class CocheGasolinera(@SerialName("name") val nombre: String, @SerialName("address") val direccion: String = "", @SerialName("price") val precio: Double)

/** Lo que se escribe en la gasolinera. */
data class CocheApunte(val vehiculo: String, val dia: LocalDate, val km: Int, val litros: Double, val centimos: Long, val lleno: Boolean = true)

/** «Se hizo ese día.» Lo que no se dice lo calcula el servidor. */
data class CocheHecho(val dia: LocalDate, val km: Int? = null, val centimos: Long? = null, val proxima: LocalDate? = null)

/** Cómo ha quedado algo después de intentar mandarlo. */
sealed interface CocheQueda<out T> {
    /** Lo tiene el servidor. null: es de hace tanto que no sale en la pantalla. */
    data class Bien<T>(val valor: T?) : CocheQueda<T>
    data object Espera : CocheQueda<Nothing>
    data class Mal(val motivo: String) : CocheQueda<Nothing>
}

enum class CocheCampo { KM, LITROS, TOTAL }

/** Algo que no cuadra. Sin [impide], solo se pregunta. */
data class CochePega(val campo: CocheCampo, val texto: String, val impide: Boolean = true)

private const val ELEGIDO = "coche-elegido"
private const val RECIENTES = 10 // los repostajes que da el servidor
private const val PRONTO = 30L // días antes, como él
private val MADRID = ZoneId.of("Europe/Madrid")
private val ES = Locale.forLanguageTag("es-ES")
private val MESES = listOf("ene", "feb", "mar", "abr", "may", "jun", "jul", "ago", "sep", "oct", "nov", "dic")

/** Contrato: `api/fixtures/coche/`. */
class Coche internal constructor(casa: Homeserver) : AppConCola(casa, "coche", sonda = "car.get") {
    /** La pantalla entera, de todos los vehículos. */
    val todo = lectura("todo", CocheTodo.serializer(), ::con) { pide("car.get", CocheTodo.serializer()) }

    fun hoy(): LocalDate = cocheHoy(casa.reloj.instant())

    suspend fun apunta(a: CocheApunte): CocheQueda<CocheRepostaje> {
        val id = provisional()
        // Tras los que se están borrando: corregir uno es borrarlo y apuntarlo bien, y juntos no cuadran los km.
        val borrados = casa.enLocal { mias().filter { it.papel == Papel.QUITA }.mapNotNull { it.cosa } }
        escribe("refuel.create", id, Papel.CREA, tras = borrados) { pon(a) }
        return elRepostaje(id)
    }

    /** Uno que aún no ha salido se quita de la cola y no se manda nada. */
    suspend fun borra(repostaje: String) {
        escribe("refuel.delete", repostaje, Papel.QUITA) { put("id", repostaje) }
    }

    /** Otra vez sobre la misma, antes de que salga, es corregirlo; después, y con el mismo día, también. */
    suspend fun hecho(tarea: String, h: CocheHecho): CocheQueda<CocheTarea> {
        escribe("task.done", tarea, junta = "") { pon(tarea, h) }
        return laTarea(tarea)
    }

    /** false: ya ha salido, y se corrige en la web. */
    suspend fun deshazHecho(tarea: String): Boolean = deshaz("task.done", tarea)

    // Lo que no ha querido el servidor, para volver a abrir su hoja como estaba.

    fun apunteDe(r: Rechazada): CocheApunte? = r.cuerpo.takeIf { r.op == "refuel.create" }?.apunte()
    fun hechoDe(r: Rechazada): CocheHecho? = r.cuerpo.takeIf { r.op == "task.done" }?.hecho()

    suspend fun corrige(r: Rechazada, a: CocheApunte): CocheQueda<CocheRepostaje> {
        reintenta(r.clave) { pon(a) }
        return elRepostaje(r.cosa)
    }

    suspend fun corrige(r: Rechazada, h: CocheHecho): CocheQueda<CocheTarea> {
        reintenta(r.clave) { pon(r.cosa, h) }
        return laTarea(r.cosa)
    }

    /** El último coche que se ha mirado, o vacío. */
    suspend fun elegido(): String = casa.enLocal { casa.almacen.lee(ELEGIDO)?.decodeToString().orEmpty() }

    suspend fun elige(vehiculo: String) = casa.enLocal {
        if (casa.vinculo.value != null) siSePuede { casa.almacen.guarda(ELEGIDO, vehiculo.toByteArray()) }
    }

    override fun alRechazar(e: Escritura, r: Rechazada): TrasElNo =
        if (r.op == "refuel.create" && r.codigo == "not_found") TrasElNo.Queda("Ese coche ya no está en tu cuenta.") else super.alRechazar(e, r)

    override fun noHecha(e: Escritura, respuesta: JsonObject): String? =
        if (e.op == "coche/task.done" && respuesta["task"] !is JsonObject) "Esa tarea ya no está: no se ha apuntado nada." else null

    private suspend fun elRepostaje(id: String) = queda(id) { v, suyo -> v.repostajes.find { it.id == suyo } }
    private suspend fun laTarea(id: String) = queda(id) { v, suya -> v.tareas.find { it.id == suya } }

    private suspend fun <T> queda(id: String, cual: (CocheVehiculo, String) -> T?): CocheQueda<T> {
        val suyo = idDeAhora(id)
        rechazadas.value.find { it.cosa == suyo }?.let { return CocheQueda.Mal(it.motivo) }
        if (suyo in porMandar.value) return CocheQueda.Espera
        return CocheQueda.Bien(todo.loGuardado()?.vehiculos?.firstNotNullOfOrNull { cual(it, suyo) })
    }

    private fun con(v: CocheTodo, e: Escritura): CocheTodo = when (e.op) {
        "coche/refuel.create" -> {
            val a = e.cuerpo.apunte()
            val suyo = e.respuesta?.get("refuel") as? JsonObject
            val r = suyo?.let { runCatching { json.decodeFromJsonElement(CocheRepostaje.serializer(), it) }.getOrNull() }
                ?: a?.let { CocheRepostaje(suyo?.texto("id") ?: e.cosa!!, it.dia, it.km, it.litros, cochePrecio(it.centimos, it.litros), it.centimos, !it.lleno) }
            if (r == null) v else v.cambia { if (it.id == e.texto("vehicle_id")) it.con(r) else it }
        }
        "coche/refuel.delete" -> v.cambia { it.sin(e.cosa!!) }
        // Su gasto, como la próxima, llega con la respuesta.
        "coche/task.done" -> v.cambia { c ->
            val vieja = c.tareas.find { it.id == e.cosa } ?: return@cambia c
            val h = e.cuerpo.hecho() ?: return@cambia c
            val nueva = if (e.respuesta != null) {
                runCatching { json.decodeFromJsonElement(CocheTarea.serializer(), e.respuesta["task"]!!) }.getOrNull()?.takeIf { it.rev >= vieja.rev } ?: vieja
            } else if (vieja.hecha != null && vieja.hecha.dia > h.dia) vieja // manda la más reciente
            else vieja.copy(dia = h.proxima, km = null, prontoDesde = h.proxima?.minusDays(PRONTO), vencidaDesde = h.proxima?.plusDays(1), hecha = h)
            c.copy(tareas = c.tareas.map { if (it === vieja) nueva else it }).leidos(h.km ?: 0, h.dia)
        }
        else -> v
    }
}

private fun JsonObjectBuilder.pon(a: CocheApunte) {
    put("vehicle_id", a.vehiculo)
    put("day", "${a.dia}")
    put("km", a.km)
    put("liters", a.litros)
    put("total_cents", a.centimos)
    put("partial", if (a.lleno) null else true)
}

private fun JsonObjectBuilder.pon(tarea: String, h: CocheHecho) {
    put("id", tarea)
    put("day", "${h.dia}")
    put("km", h.km)
    put("cost_cents", h.centimos)
    put("next_day", h.proxima?.toString())
}

private fun JsonObject.fecha(campo: String) = texto(campo)?.let { runCatching { LocalDate.parse(it) }.getOrNull() }

private fun JsonObject.apunte(): CocheApunte? = CocheApunte(
    texto("vehicle_id") ?: return null, fecha("day") ?: return null, texto("km")?.toIntOrNull() ?: return null,
    texto("liters")?.toDoubleOrNull() ?: return null, texto("total_cents")?.toLongOrNull() ?: return null, texto("partial") != "true",
)

private fun JsonObject.hecho(): CocheHecho? =
    CocheHecho(fecha("day") ?: return null, texto("km")?.toIntOrNull(), texto("cost_cents")?.toLongOrNull(), fecha("next_day"))

// ---- Cómo queda el coche sin esperar al servidor ----

private fun CocheTodo.cambia(como: (CocheVehiculo) -> CocheVehiculo) = copy(vehiculos = vehiculos.map(como))

private fun CocheVehiculo.leidos(km: Int, dia: LocalDate) = if (km > ultimoKm || km == ultimoKm && dia > ultimoDia) copy(ultimoKm = km, ultimoDia = dia) else this

private fun CocheVehiculo.con(r: CocheRepostaje): CocheVehiculo {
    // Si ya estaba, su gasto también.
    if (repostajes.any { it.id == r.id }) return copy(repostajes = repostajes.map { if (it.id == r.id) r else it })
    val con = (repostajes + r).sortedWith(compareByDescending<CocheRepostaje> { it.dia }.thenByDescending { it.km }).take(RECIENTES)
    if (r !in con) return this // más viejo que los que se ven: no se sabría si ya estaba
    return copy(repostajes = con, meses = meses.con(r.dia, r.centimos), consumoUltimo = r.consumo.takeIf { con[0] == r } ?: consumoUltimo).leidos(r.km, r.dia)
}

private fun CocheVehiculo.sin(repostaje: String): CocheVehiculo {
    val r = repostajes.find { it.id == repostaje } ?: return this
    val quedan = repostajes - r
    val antes = quedan.maxByOrNull { it.km }
    return copy(
        repostajes = quedan, meses = meses.con(r.dia, -r.centimos),
        consumoUltimo = if (r.consumo != null && r.consumo == consumoUltimo) quedan.firstNotNullOfOrNull { it.consumo } else consumoUltimo,
        // Uno con los km mal: los de hoy no pueden seguir saliendo de él.
        ultimoKm = if (r.km == ultimoKm) antes?.km ?: kmIniciales else ultimoKm, ultimoDia = if (r.km == ultimoKm) antes?.dia ?: ultimoDia else ultimoDia,
    )
}

/** Lo guardado puede ser del mes pasado, y lo que se apunta, de este. */
private fun List<CocheMes>.con(dia: LocalDate, centimos: Long): List<CocheMes> {
    val mes = YearMonth.from(dia).toString()
    var l = this
    while (l.isNotEmpty() && l.last().mes < mes) l = l.drop(1) + CocheMes(YearMonth.parse(l.last().mes).plusMonths(1).toString())
    return l.map { if (it.mes == mes) it.copy(combustible = (it.combustible + centimos).coerceAtLeast(0)) else it }
}

/**
 * Lo mismo que mirará el servidor, que sin red no lo diría hasta luego. Lo que aún no se ha
 * escrito va a null. Los repostajes de [this] ya llevan los que esperan en la cola.
 */
fun CocheVehiculo.pegas(dia: LocalDate, hoy: LocalDate, km: Int?, litros: Double?, centimos: Long?): List<CochePega> {
    val malLosKm = when {
        km == null -> null
        km <= 0 || km > 5_000_000 -> "Esos km no son válidos."
        km < kmIniciales -> "Son menos km que los iniciales del vehículo (${cocheCifra(kmIniciales)} km)."
        else -> repostajes.find { it.dia < dia && it.km > km || it.dia > dia && it.km < km }
            ?.let { "No cuadran con ${if (electrico) "la carga" else "el repostaje"} del ${cocheDia(it.dia, hoy)} (${cocheCifra(it.km)} km)." }
    }
    val litrosMal = when {
        litros == null -> null
        litros <= 0 -> if (electrico) "Faltan los kWh cargados." else "Faltan los litros."
        litros > 300 -> "Son demasiados ${if (electrico) "kWh" else "litros"} de una vez."
        else -> null
    }
    val precio = if (centimos == null || litros == null || litrosMal != null) null else cochePrecio(centimos, litros)
    return listOfNotNull(
        malLosKm?.let { CochePega(CocheCampo.KM, it) }
            // Los últimos pueden venir de un «hecho» con km estimados, y el servidor los acepta.
            ?: CochePega(CocheCampo.KM, "Son menos que los últimos apuntados (${cocheCifra(ultimoKm)} km). ¿Está bien?", impide = false)
                .takeIf { km != null && km < ultimoKm && dia >= ultimoDia },
        litrosMal?.let { CochePega(CocheCampo.LITROS, it) },
        if (centimos != null && centimos <= 0) CochePega(CocheCampo.TOTAL, "Falta lo que has pagado.")
        else precio?.takeIf { it < .05 || it > 10 }?.let {
            CochePega(CocheCampo.TOTAL, "${cocheCifra(it, 3)} €/$unidad no parece bien: revisa los ${if (electrico) "kWh" else "litros"} y el total.")
        },
    )
}

// ---- Números y días, como en la web ----

fun cocheHoy(ahora: Instant): LocalDate = ahora.atZone(MADRID).toLocalDate()

/** Euros por litro, con sus tres decimales. */
fun cochePrecio(centimos: Long, litros: Double): Double = Math.round(centimos * 10 / litros) / 1000.0

/** «43.980», «37,20». */
fun cocheCifra(v: Number, decimales: Int = 0): String = "%,.${decimales}f".format(ES, v.toDouble())

/** «3 oct», y con el año si no es el de hoy. */
fun cocheDia(d: LocalDate, hoy: LocalDate): String = "${d.dayOfMonth} ${MESES[d.monthValue - 1]}" + if (d.year == hoy.year) "" else " ${d.year}"

/** «37,2» o «37.2»: cada teclado pone lo suyo. null: no es un número. */
fun cocheNumero(escrito: String): Double? =
    escrito.trim().replace(',', '.').takeIf { it.matches(Regex("""\d{1,6}(\.\d{0,3})?|\.\d{1,3}""")) }?.toDoubleOrNull()

fun cocheCentimos(escrito: String): Long? = cocheNumero(escrito)?.let { Math.round(it * 100) }

internal object CocheFecha : KSerializer<LocalDate> {
    override val descriptor = PrimitiveSerialDescriptor("CocheFecha", PrimitiveKind.STRING)
    override fun serialize(encoder: Encoder, value: LocalDate) = encoder.encodeString(value.toString())
    override fun deserialize(decoder: Decoder): LocalDate =
        try {
            LocalDate.parse(decoder.decodeString())
        } catch (_: DateTimeException) {
            throw SerializationException("fecha que no se entiende")
        }
}
