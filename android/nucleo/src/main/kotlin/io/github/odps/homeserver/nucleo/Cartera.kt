package io.github.odps.homeserver.nucleo

import java.time.Instant
import java.time.LocalDate
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.decodeFromJsonElement
import kotlinx.serialization.json.put

/** Los importes, en céntimos de euro. Lo que es null no se sabe o no ha cambiado: no se pinta, y nunca como 0. */
@Serializable
data class CarteraTodo(
    @SerialName("value_cents") val vale: Long = 0,
    /** Lo de [CarteraTodo.dia], que no siempre es hoy. */
    @SerialName("day_cents") val delDia: Long? = null,
    @SerialName("day_pct") val delDiaPct: Double? = null,
    @SerialName("gain_cents") val gana: Long = 0,
    @SerialName("gain_pct") val ganaPct: Double = 0.0,
    /** De mayor a menor valor. */
    @SerialName("positions") val posiciones: List<CarteraActivo> = emptyList(),
    /** Los mismos pueden estar también en [posiciones]. */
    @SerialName("watched") val seguidos: List<CarteraActivo> = emptyList(),
    /** De la más antigua a la más nueva. */
    @SerialName("alerts") val alertas: List<CarteraAlerta> = emptyList(),
    @SerialName("chart") val grafica: List<CarteraPunto> = emptyList(),
    /** Por qué el total no está completo. */
    @SerialName("warnings") val avisos: List<String> = emptyList(),
) {
    /** El del precio más reciente: es la hora de lo que se ve, y no la de cuándo se pidió. */
    val masReciente: CarteraActivo? get() = (posiciones + seguidos).filter { it.precioDe != null }.maxByOrNull { it.precioDe!! }

    /** De qué día es [delDia], y lo de cada activo. */
    val dia: LocalDate? get() = masReciente?.dia

    fun activo(id: String?): CarteraActivo? = posiciones.find { it.id == id } ?: seguidos.find { it.id == id }
}

/** Una posición o, sin [cantidad], uno que solo se sigue. */
@Serializable
data class CarteraActivo(
    @SerialName("asset_id") val id: String,
    @SerialName("symbol") val simbolo: String,
    @SerialName("name") val nombre: String = "",
    /** La de [precio]. */
    @SerialName("currency") val moneda: String = "",
    @SerialName("quantity") val cantidad: Double? = null,
    /** De una unidad. */
    @SerialName("price") val precio: Double? = null,
    @SerialName("price_at") @Serializable(Hora::class) val precioDe: Instant? = null,
    /** market, manual, close u operation: [carteraDeDonde]. */
    @SerialName("price_from") val origen: String? = null,
    @SerialName("value_cents") val vale: Long? = null,
    @SerialName("day_pct") val delDiaPct: Double? = null,
    @SerialName("gain_cents") val gana: Long? = null,
    @SerialName("gain_pct") val ganaPct: Double? = null,
) {
    val dia: LocalDate? get() = precioDe?.atZone(CARTERA_ZONA)?.toLocalDate()
}

/** Con [esProvisional], aún no ha llegado al servidor y no vigila nada. */
@Serializable
data class CarteraAlerta(
    val id: String,
    val rev: Long = 0,
    @SerialName("symbol") val simbolo: String? = null,
    @SerialName("text") val texto: String = "",
    @SerialName("active") val encendida: Boolean = false,
    /** La última vez que saltó, y lo que dijo. */
    @SerialName("fired_at") @Serializable(Hora::class) val salto: Instant? = null,
    @SerialName("last_notice") val dijo: String? = null,
)

/** Lo que valía un día, y lo que había costado. */
@Serializable
data class CarteraPunto(@SerialName("day") val dia: String, @SerialName("value_cents") val vale: Long, @SerialName("cost_cents") val costo: Long)

/** La cartera, de mirar: lo único que se escribe son las alertas de precio. Contrato: `api/fixtures/cartera/`. */
class Cartera internal constructor(casa: Homeserver) : AppConCola(casa, "cartera", sonda = "portfolio.get") {
    val todo = lectura("todo", CarteraTodo.serializer(), ::con) { pide("portfolio.get", CarteraTodo.serializer()) }

    /** [precio], en la moneda del activo. Contesta la alerta, que ya puede haber saltado; null: por mandar o rechazada. */
    suspend fun avisame(activo: String, porEncima: Boolean, precio: Double, cadaVez: Boolean): CarteraAlerta? = crea("alert.create") {
        put("asset_id", activo)
        put("kind", if (porEncima) "above" else "below")
        put("price", precio)
        if (cadaVez) put("repeat", true)
    }?.alerta()

    suspend fun quita(alerta: String) { escribe("alert.delete", alerta, Papel.QUITA) { put("id", alerta) } }

    /** De qué iba algo que no ha querido el servidor. */
    fun texto(r: Rechazada): String {
        val v = todo.estado.value.valor
        return if (r.op == "alert.delete") "Quitar: ${v?.alertas?.find { it.id == r.cosa }?.texto ?: "una alerta"}" else textoDe(r.cuerpo, v)
    }

    override fun alRechazar(e: Escritura, r: Rechazada): TrasElNo =
        if (e.papel == Papel.CREA && r.codigo == NO_ESTA) TrasElNo.Queda("Ese activo ya no está en tu cartera, así que no hay nada que vigilar.")
        else super.alRechazar(e, r)

    private fun con(v: CarteraTodo, e: Escritura): CarteraTodo {
        val a = e.respuesta?.alerta() ?: CarteraAlerta(e.cosa!!, texto = textoDe(e.cuerpo, v), encendida = true)
        return when (e.op) {
            "cartera/alert.create" -> v.copy(
                alertas = if (v.alertas.none { it.id == a.id }) v.alertas + a else v.alertas.map { if (it.id == a.id && it.rev <= a.rev) a else it },
            )
            "cartera/alert.delete" -> v.copy(alertas = v.alertas.filter { it.id != e.cosa })
            else -> v
        }
    }

    /** Como la escribe el servidor, que será el que mande. */
    private fun textoDe(cuerpo: JsonObject, v: CarteraTodo?): String {
        val activo = v?.activo(cuerpo.texto("asset_id"))
        return carteraAlerta(activo, cuerpo.texto("kind") == "above", cuerpo.texto("price")?.toDoubleOrNull() ?: 0.0, cuerpo.texto("repeat") == "true")
    }

    private fun JsonObject.alerta(): CarteraAlerta? =
        get("alert")?.let { runCatching { json.decodeFromJsonElement(CarteraAlerta.serializer(), it) }.getOrNull() }

    companion object {
        /** En [Rechazada.codigo]: no vale la pena repetirla. */
        const val NO_ESTA = "not_found"
    }
}
