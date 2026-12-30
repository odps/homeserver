package io.github.odps.homeserver.nucleo

import java.time.Instant
import java.time.LocalDate
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.Transient
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonObjectBuilder
import kotlinx.serialization.json.decodeFromJsonElement
import kotlinx.serialization.json.put

/** Los importes, en céntimos de euro. Lo que es null no se sabe o no ha cambiado: no se pinta, y nunca como 0. */
@Serializable
data class CarteraTodo(
    @SerialName("value_cents") val vale: Long = 0,
    /** Lo de [CarteraTodo.dia], que no siempre es hoy. */
    @SerialName("day_cents") val delDia: Long? = null,
    @SerialName("day_pct") val delDiaPct: Double? = null,
    /** De lo que se tiene, sin vender. */
    @SerialName("gain_cents") val gana: Long = 0,
    /** Además, lo vendido y los dividendos, menos comisiones: el «en total» de la web. */
    @SerialName("total_gain_cents") val ganaEnTotal: Long? = null,
    /** De mayor a menor valor. */
    @SerialName("positions") val posiciones: List<CarteraActivo> = emptyList(),
    /** Los mismos pueden estar también en [posiciones]. */
    @SerialName("watched") val seguidos: List<CarteraActivo> = emptyList(),
    /** De la más antigua a la más nueva. */
    @SerialName("alerts") val alertas: List<CarteraAlerta> = emptyList(),
    @SerialName("chart") val grafica: List<CarteraPunto> = emptyList(),
    /** Por qué el total no está completo. */
    @SerialName("warnings") val avisos: List<String> = emptyList(),
    /** Lo apuntado que aún no ha llegado al servidor: no cuenta en nada de lo de arriba. */
    @Transient val apuntes: List<CarteraApunte> = emptyList(),
) {
    /** El del precio más reciente: es la hora de lo que se ve, y no la de cuándo se pidió. */
    val masReciente: CarteraActivo? get() = (posiciones + seguidos).filter { it.precioDe != null }.maxByOrNull { it.precioDe!! }

    /** De qué día es [delDia], y lo de cada activo. */
    val dia: LocalDate? get() = masReciente?.dia

    /** [ganaEnTotal] frente a lo que ha costado lo que se tiene, como en la web. */
    val ganaEnTotalPct: Double? get() = (vale - gana).takeIf { it > 0 }?.let { costo -> ganaEnTotal?.let { it * 100.0 / costo } }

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
    /** Dónde está: primero, donde hay más. */
    @SerialName("platforms") val plataformas: List<String> = emptyList(),
) {
    val dia: LocalDate? get() = precioDe?.atZone(CARTERA_ZONA)?.toLocalDate()
}

/** Lo que se puede apuntar de algo que ya se tiene. Los traspasos, en la web. */
enum class CarteraClase(internal val api: String, val nombre: String) {
    COMPRA("buy", "Compra"), VENTA("sell", "Venta"), DIVIDENDO("dividend", "Dividendo"), RECOMPENSA("reward", "Recompensa"), COMISION("fee", "Comisión")
}

/** Algo ya hecho en otro sitio, para escribirlo. Los importes, en [moneda]. */
data class CarteraOperacion(
    val activo: String,
    val clase: CarteraClase,
    /** AAAA-MM-DD. */
    val dia: String,
    val moneda: String,
    val cantidad: Double? = null,
    /** De una unidad. */
    val precio: Double? = null,
    /** En vez de [precio]; en un dividendo o una comisión, su importe. */
    val total: Double? = null,
    /** O la retención de un dividendo. */
    val comision: Double? = null,
    val plataforma: String? = null,
    val nota: String? = null,
)

/** Una operación por mandar. [id], para [Cartera.quitaApunte]. */
data class CarteraApunte(val id: String, val operacion: CarteraOperacion, val simbolo: String, val servidorAnterior: Boolean)

/** En qué ha quedado lo que se ha apuntado. */
enum class CarteraApuntada { HECHA, POR_MANDAR, SERVIDOR_ANTERIOR, RECHAZADA }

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

/** Un cuaderno: se mira, se apunta lo ya hecho en otro sitio y se ponen alertas. No opera. Contrato: `api/fixtures/cartera/`. */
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

    /** Una salida va detrás de lo que aún no ha llegado de ese activo: si no, el servidor diría que no había tanto. */
    suspend fun apunta(o: CarteraOperacion): CarteraApuntada {
        val cosa = provisional()
        val antes = if (o.clase != CarteraClase.VENTA && o.clase != CarteraClase.COMISION) emptyList() else casa.enLocal {
            mias().filter { it.op == APUNTA && it.motivo == null && it.texto("asset_id") == o.activo }.map { it.cosa!! }
        }
        escribe(OPERACION, cosa, Papel.CREA, tras = antes) { pon(o) }
        return casa.enLocal { comoQueda { it.cosa == cosa } }
    }

    /** Lo que rechazó, corregido. Si no se sabe si llegó, sale como estaba. */
    suspend fun corrige(r: Rechazada, o: CarteraOperacion): CarteraApuntada {
        reintenta(r.clave) { pon(o) }
        return casa.enLocal { comoQueda { it.cosa == r.cosa } }
    }

    /** false: ya ha salido, y está en el servidor o puede que lo esté. */
    suspend fun quitaApunte(id: String): Boolean = deshaz(OPERACION, id)

    /** Lo que se quería apuntar, para volver a abrir la hoja; null si no era eso. */
    fun operacion(r: Rechazada): CarteraOperacion? = if (r.op == OPERACION) operacionDe(r.cuerpo) else null

    private fun comoQueda(es: (Escritura) -> Boolean): CarteraApuntada {
        val e = mias().find(es)
        return when {
            e == null -> CarteraApuntada.HECHA
            e.motivo != null -> CarteraApuntada.RECHAZADA
            e.no?.codigo == SIN_SABER -> CarteraApuntada.SERVIDOR_ANTERIOR
            else -> CarteraApuntada.POR_MANDAR
        }
    }

    /** De qué iba algo que no ha querido el servidor. */
    fun texto(r: Rechazada): String {
        val v = todo.estado.value.valor
        operacion(r)?.let { return carteraApunte(it, v?.activo(it.activo)?.simbolo) }
        return if (r.op == "alert.delete") "Borrar: ${v?.alertas?.find { it.id == r.cosa }?.texto ?: "una alerta"}" else textoDe(r.cuerpo, v)
    }

    /** Un activo que ya no está lo contesta con un 400: un 404 es siempre que no la conoce. */
    override suspend fun esNueva(e: Escritura) = e.op == APUNTA

    /** El servidor no da su id, y aquí no hace falta: lo que contesta es cómo queda el activo. */
    override fun idDe(e: Escritura, respuesta: JsonObject): String? = if (e.op == APUNTA) e.cosa else super.idDe(e, respuesta)

    override fun alRechazar(e: Escritura, r: Rechazada): TrasElNo =
        if (e.papel == Papel.CREA && r.codigo == NO_ESTA) TrasElNo.Queda("Ese activo ya no está en tu cartera, así que no hay nada que vigilar.")
        else super.alRechazar(e, r)

    private fun con(v: CarteraTodo, e: Escritura): CarteraTodo {
        if (e.op == APUNTA) return if (e.respuesta == null) porMandar(v, e) else apuntada(v, e.respuesta)
        val a = e.respuesta?.alerta() ?: CarteraAlerta(e.cosa!!, texto = textoDe(e.cuerpo, v), encendida = true)
        return when (e.op) {
            "cartera/alert.create" -> v.copy(
                alertas = if (v.alertas.none { it.id == a.id }) v.alertas + a else v.alertas.map { if (it.id == a.id && it.rev <= a.rev) a else it },
            )
            "cartera/alert.delete" -> v.copy(alertas = v.alertas.filter { it.id != e.cosa })
            else -> v
        }
    }

    private fun porMandar(v: CarteraTodo, e: Escritura): CarteraTodo {
        val o = operacionDe(e.cuerpo) ?: return v
        val suya = CarteraApunte(e.cosa!!, o, v.activo(o.activo)?.simbolo.orEmpty(), e.no?.codigo == SIN_SABER)
        return v.copy(apuntes = v.apuntes.filter { it.id != suya.id } + suya)
    }

    /** El activo, como ha quedado. Los totales llegan al volver a pedir la cartera. */
    private fun apuntada(v: CarteraTodo, respuesta: JsonObject): CarteraTodo {
        val a = respuesta["position"]?.let { runCatching { json.decodeFromJsonElement(CarteraActivo.serializer(), it) }.getOrNull() } ?: return v
        val queda = (a.cantidad ?: 0.0) > 0
        val estaba = v.posiciones.any { it.id == a.id }
        return v.copy(posiciones = if (!queda) v.posiciones.filter { it.id != a.id } else if (estaba) v.posiciones.map { if (it.id == a.id) a else it } else v.posiciones + a)
    }

    /** Entera, con sus huecos: al corregir una, lo que se vacía también se vacía. */
    private fun JsonObjectBuilder.pon(o: CarteraOperacion) {
        put("asset_id", o.activo)
        put("kind", o.clase.api)
        put("day", o.dia)
        put("currency", o.moneda.ifEmpty { null })
        put("quantity", o.cantidad)
        put("price", o.precio)
        put("total", o.total)
        put("fee", o.comision)
        put("platform", o.plataforma)
        put("note", o.nota)
    }

    private fun operacionDe(c: JsonObject): CarteraOperacion? {
        fun n(campo: String) = c.texto(campo)?.toDoubleOrNull()
        return CarteraOperacion(
            c.texto("asset_id") ?: return null, CarteraClase.entries.find { it.api == c.texto("kind") } ?: return null, c.texto("day").orEmpty(), c.texto("currency").orEmpty(),
            n("quantity"), n("price"), n("total"), n("fee"), c.texto("platform"), c.texto("note"),
        )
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

        /** En [Rechazada.campo]: el activo de una operación se ha borrado, y tampoco. */
        const val SU_ACTIVO = "asset_id"

        private const val OPERACION = "operation.create"
        private const val APUNTA = "cartera/$OPERACION"
    }
}
