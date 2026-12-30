package io.github.odps.homeserver.nucleo

import java.time.Duration
import kotlin.math.roundToLong
import kotlinx.coroutines.async
import kotlinx.coroutines.coroutineScope
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.Transient
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonNull
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonObjectBuilder
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.decodeFromJsonElement
import kotlinx.serialization.json.put

/** Un movimiento o una suscripción. El dinero va en céntimos, siempre en positivo. */
sealed interface GastosFicha {
    val id: String
    val nombre: String
    val centimos: Long
}

@Serializable
data class GastosMovimiento(
    override val id: String,
    /** AAAA-MM-DD. */
    @SerialName("day") val dia: String,
    @SerialName("amount_cents") override val centimos: Long,
    @SerialName("concept") override val nombre: String,
    @SerialName("kind") val tipo: String = "expense",
    /** Sin ella, al escribirlo, la elige el servidor. */
    @SerialName("category_id") val categoriaId: String? = null,
    @SerialName("category") val categoria: String? = null,
    @SerialName("account") val cuenta: String? = null,
    @SerialName("note") val nota: String? = null,
    /** Quién lo apuntó: `assistant` es Talia, y `subscription`, un cobro. */
    @SerialName("origin") val origen: String = "person",
    internal val rev: Long = 0,
    /** Sin categoría hasta que el servidor la elija. */
    @Transient val automatica: Boolean = false,
) : GastosFicha {
    val ingreso get() = tipo == "income"
    val mes get() = dia.take(7)
}

/** Lo gastado en una categoría. Sin [id], lo que no tiene ninguna. */
@Serializable
data class GastosLinea(
    @SerialName("category_id") val id: String? = null,
    @SerialName("category") val nombre: String = "",
    @SerialName("spent_cents") val gastado: Long = 0,
    @SerialName("budget_cents") val presupuesto: Long = 0,
) {
    val queda get() = presupuesto - gastado
    val pasada get() = presupuesto > 0 && queda < 0
}

@Serializable
data class GastosMes(
    /** AAAA-MM. */
    @SerialName("month") val mes: String,
    @SerialName("expenses_cents") val gastado: Long = 0,
    @SerialName("income_cents") val ingresado: Long = 0,
    @SerialName("budget_cents") val presupuesto: Long = 0,
    /** Lo que llevan las categorías que tienen presupuesto: no es todo lo [gastado]. */
    @SerialName("budget_spent_cents") val delPresupuesto: Long = 0,
    @SerialName("categories") val lineas: List<GastosLinea> = emptyList(),
    /** Del más reciente al más antiguo. */
    @SerialName("items") val movimientos: List<GastosMovimiento> = emptyList(),
    /** Hay más de los que caben aquí. */
    val hayMas: Boolean = false,
) {
    val queda get() = presupuesto - delPresupuesto

    /** Un mes que ha empezado sin red: a cero, con los presupuestos de siempre. */
    fun conPresupuestos(categorias: List<GastosCategoria>): GastosMes {
        val con = categorias.filter { it.presupuesto > 0 }.map { c -> GastosLinea(c.id, c.nombre, lineas.find { it.id == c.id }?.gastado ?: 0, c.presupuesto) }
        return copy(presupuesto = con.sumOf { it.presupuesto }, delPresupuesto = con.sumOf { it.gastado }, lineas = con + lineas.filter { l -> con.none { it.id == l.id } })
    }

    internal fun con(m: GastosMovimiento): GastosMes {
        val viejo = movimientos.find { it.id == m.id }
        if (viejo != null && m.rev in 1..<viejo.rev) return this // ya se ha leído uno más nuevo
        val sin = sin(m.id)
        if (m.mes != mes) return sin
        val i = if (viejo?.dia == m.dia) movimientos.indexOf(viejo) else sin.movimientos.count { it.dia > m.dia }
        return sin.suma(m, 1).copy(movimientos = sin.movimientos.take(i) + m + sin.movimientos.drop(i))
    }

    internal fun sin(id: String): GastosMes {
        val m = movimientos.find { it.id == id } ?: return this
        return suma(m, -1).copy(movimientos = movimientos - m)
    }

    private fun suma(m: GastosMovimiento, signo: Int): GastosMes {
        val c = m.centimos * signo
        if (m.ingreso) return copy(ingresado = ingresado + c)
        val con = copy(gastado = gastado + c)
        if (m.automatica) return con // cuenta en el mes; en cuál, ya se sabrá
        val l = lineas.find { it.id == m.categoriaId } ?: return if (signo < 0) con else con.copy(lineas = lineas + GastosLinea(m.categoriaId, m.categoria.orEmpty(), c))
        return con.copy(lineas = lineas.map { if (it === l) it.copy(gastado = it.gastado + c) else it }, delPresupuesto = delPresupuesto + if (l.presupuesto > 0) c else 0)
    }
}

@Serializable
internal data class GastosPagina(val items: List<GastosMovimiento> = emptyList(), @SerialName("next_cursor") val sigue: String? = null)

@Serializable
data class GastosCategoria(val id: String, @SerialName("name") val nombre: String, @SerialName("budget_cents") val presupuesto: Long = 0)

@Serializable
data class GastosCategorias(@SerialName("items") val todas: List<GastosCategoria> = emptyList())

@Serializable
data class GastosSuscripcion(
    override val id: String,
    @SerialName("name") override val nombre: String,
    /** De cada cobro. */
    @SerialName("amount_cents") override val centimos: Long,
    /** Una de [GASTOS_CADA]. */
    @SerialName("period") val cada: String = "monthly",
    /** El próximo cobro, AAAA-MM-DD. */
    @SerialName("next") val proximo: String,
    /** Cuántos días antes avisa; -1, no avisa. */
    @SerialName("notice_days") val aviso: Int = -1,
    @SerialName("category_id") val categoriaId: String? = null,
    @SerialName("category") val categoria: String? = null,
    @SerialName("account") val cuenta: String? = null,
    @SerialName("note") val nota: String? = null,
    @SerialName("month_cents") val alMes: Long = 0,
    internal val rev: Long = 0,
    /** Con un cobro por mandar. Cuál es el siguiente lo dirá el servidor. */
    @Transient val cobrando: Boolean = false,
) : GastosFicha

@Serializable
data class GastosSuscripciones(
    /** Por su próximo cobro. */
    @SerialName("items") val todas: List<GastosSuscripcion> = emptyList(),
    @SerialName("month_cents") val alMes: Long = 0,
    @SerialName("year_cents") val alAno: Long = 0,
) {
    internal fun con(s: GastosSuscripcion): GastosSuscripciones {
        val vieja = todas.find { it.id == s.id }
        if (vieja != null && s.rev in 1..<vieja.rev) return this
        return sin(s.id).suma(s, 1).let { it.copy(todas = (it.todas + s).sortedBy { x -> x.proximo }) }
    }

    internal fun sin(id: String): GastosSuscripciones {
        val s = todas.find { it.id == id } ?: return this
        return suma(s, -1).copy(todas = todas - s)
    }

    private fun suma(s: GastosSuscripcion, signo: Int) = copy(alMes = alMes + s.alMes * signo, alAno = alAno + s.alMes * 12 * signo)
}

/** Cada cuánto se cobra algo, y cuántos meses son: la semanal, los de media. */
val GASTOS_CADA = mapOf("weekly" to 12 * 7 / 365.25, "monthly" to 1.0, "every_2_months" to 2.0, "quarterly" to 3.0, "every_6_months" to 6.0, "yearly" to 12.0)

/** Cómo queda la categoría de algo recién apuntado. */
@Serializable
data class GastosPresupuesto(
    @SerialName("category") val categoria: String,
    @SerialName("budget_cents") val presupuesto: Long = 0,
    @SerialName("left_cents") val queda: Long = 0,
)

/** Algo que no ha querido el servidor, como para enseñarlo. */
class GastosRechazo(
    val r: Rechazada,
    /** Lo que se quería; null si era borrar o cobrar. */
    val mia: GastosFicha?,
    /** Si ha cambiado en otro sitio, lo que hay ahora. */
    val ahora: GastosFicha?,
) {
    /** Hay que elegir: [Gastos.ponLoMio] o [Gastos.descarta]. */
    val eligiendo get() = mia != null && ahora != null

    /** No hay nada que repetir: solo decirlo. */
    val soloDecirlo get() = !eligiendo && r.codigo in setOf("not_found", "conflict")
}

/**
 * Contrato: `api/fixtures/gastos/`. Lo que es solo para la app va en el cuerpo con «_»: `_visto`,
 * los campos como se veían al cambiarlos, y `_category`, el nombre de la elegida.
 */
class Gastos internal constructor(casa: Homeserver, private val espera: Duration = Duration.ofSeconds(10)) : AppConCola(casa, "gastos", sonda = "month.summary") {
    /** Por mes, AAAA-MM. */
    val meses = familia("mes", GastosMes.serializer(), tope = 12, ::enElMes, { GastosMes(it) }, ::baja)

    val categorias = lectura("categorias", GastosCategorias.serializer()) { pide("category.list", GastosCategorias.serializer()) { put("limit", LIMITE) } }

    val suscripciones = lectura("suscripciones", GastosSuscripciones.serializer(), ::enSuscripciones, GastosSuscripciones()) {
        pide("subscription.list", GastosSuscripciones.serializer()) { put("limit", LIMITE) }
    }

    /** El resumen y la lista, juntos: con lo pendiente encima, los totales salen de los dos. */
    private suspend fun baja(mes: String): GastosMes = coroutineScope {
        val resumen = async { pide("month.summary", GastosMes.serializer()) { put("month", mes) } }
        val lista = ArrayList<GastosMovimiento>()
        var sigue: String? = null
        do {
            val p = pide("movement.list", GastosPagina.serializer()) {
                put("month", mes)
                put("limit", LIMITE)
                sigue?.let { put("cursor", it) }
            }
            lista += p.items
            sigue = p.sigue
        } while (sigue != null && lista.size < MAX_DEL_MES)
        resumen.await().copy(mes = mes, movimientos = lista.distinctBy { it.id }, hayMas = sigue != null)
    }

    /** Un mes que no se está mirando, para las sugerencias: lo guardado o, si no hay, se pide una vez. */
    suspend fun trae(mes: String) {
        if (meses[mes].loGuardado() == null) meses[mes].pide()
    }

    // ---- Movimientos ----

    /** Con su día, el del móvil: sin él contaría el día en que llega. */
    suspend fun apunta(m: GastosMovimiento): GastosPresupuesto? {
        val r = crea("movement.create") {
            pon(m.campos())
            put("_category", m.categoria)
        }
        return (r?.get("budget") as? JsonObject)?.let { json.decodeFromJsonElement(GastosPresupuesto.serializer(), it) }?.takeIf { it.presupuesto > 0 }
    }

    suspend fun corrige(antes: GastosMovimiento, m: GastosMovimiento) {
        if (m.campos() != antes.campos()) cambia("movement.update", antes.id, m.campos(), m.categoria, rev(antes.rev), antes.campos())
    }

    /** Espera un rato: hasta entonces, [noBorres]. */
    suspend fun borra(m: GastosMovimiento) {
        escribe("movement.delete", m.id, Papel.QUITA, espera = espera) { put("id", m.id) }
    }

    /** Si ya se ha borrado, o no había llegado a mandarse, se apunta otra vez. */
    suspend fun noBorres(m: GastosMovimiento) {
        if (!deshaz("movement.delete", m.id)) apunta(m)
    }

    // ---- Suscripciones ----

    suspend fun anade(s: GastosSuscripcion) {
        crea("subscription.create") {
            pon(s.campos())
            put("_category", s.categoria)
        }
    }

    /**
     * No mientras haya un cobro por mandar: va entera, y devolvería la fecha a la del cobro ya hecho,
     * que se cobraría dos veces. false: no se ha cambiado.
     */
    suspend fun corrige(antes: GastosSuscripcion, s: GastosSuscripcion): Boolean {
        if (cobrando(antes.id)) return false
        if (s.campos() != antes.campos()) cambia("subscription.update", antes.id, s.campos(), s.categoria, rev(antes.rev), antes.campos())
        return true
    }

    /** Registra su próximo cobro. Espera un rato: hasta entonces, [noCobres]. De uno en uno. */
    suspend fun cobra(s: GastosSuscripcion) {
        if (cobrando(s.id)) return
        // La revisión es lo que impide cobrar dos veces: sin ella solo sale si aún se está creando.
        val id = idDeAhora(s.id)
        val ahora = suscripciones.loGuardado()?.todas?.find { it.id == id && it.proximo == s.proximo } ?: s
        if (ahora.rev == 0L && !esProvisional(id)) return
        escribe("subscription.charge", id, junta = s.proximo, espera = espera) {
            put("id", id)
            put("if_rev", rev(ahora.rev))
            put("_visto", buildJsonObject { put("next", s.proximo) })
        }
    }

    /** false: ya se ha registrado. */
    suspend fun noCobres(s: GastosSuscripcion): Boolean = deshaz("subscription.charge", s.id)

    suspend fun borra(s: GastosSuscripcion) {
        escribe("subscription.delete", s.id, Papel.QUITA, espera = espera) { put("id", s.id) }
    }

    suspend fun noBorres(s: GastosSuscripcion) {
        if (!deshaz("subscription.delete", s.id)) anade(s)
    }

    private suspend fun cobrando(id: String): Boolean {
        val ahora = idDeAhora(id)
        return casa.enLocal { mias().any { it.op == COBRA && it.cosa == ahora && it.motivo == null } }
    }

    // ---- Lo que el servidor no quiere ----

    fun mira(r: Rechazada): GastosRechazo {
        val deSuscripcion = r.op.startsWith("subscription")
        val mia = if ("amount_cents" !in r.cuerpo) null else if (deSuscripcion) suscripcion(r.cuerpo, r.cosa) else movimiento(r.cuerpo, r.cosa)
        return GastosRechazo(r, mia, r.actual?.let { ficha(r.op, it) })
    }

    /** Lo rechazado, otra vez. false: antes tiene que salir su cobro, como en [corrige]. */
    suspend fun otraVez(r: Rechazada): Boolean {
        if (r.op == "subscription.update" && !r.enDuda) return sobreLaDeAhora(r, tocados(r.cuerpo), r.cuerpo.texto("_category"))
        reintenta(r.clave)
        return true
    }

    /** Lo rechazado, corregido. */
    suspend fun corrige(r: Rechazada, m: GastosFicha): Boolean {
        val antes = mira(r).mia ?: return false
        val campos = m.campos()
        if (campos == antes.campos()) return otraVez(r)
        if (r.op == "subscription.update" && !r.enDuda) return sobreLaDeAhora(r, tocados(JsonObject(r.cuerpo + campos)), m.categoriaPuesta)
        if (r.op == "subscription.create" && r.enDuda && cobrando(r.cosa)) return false
        // Sobre un alta que no se ha hecho, va dentro de ella.
        cambia(r.op.substringBefore('.') + ".update", r.cosa, campos, m.categoriaPuesta, r.cuerpo["if_rev"] ?: JsonNull, r.cuerpo["_visto"] ?: JsonNull)
        return true
    }

    /** En un conflicto: lo que hay ahora, y encima solo lo que había tocado la persona. */
    suspend fun ponLoMio(r: Rechazada) {
        val actual = r.actual ?: return
        reintenta(r.clave) { mezcla(ficha(r.op, actual), actual["rev"] ?: JsonNull, tocados(r.cuerpo), r.cuerpo.texto("_category")) }
    }

    /** Se ha podido cobrar desde que se rechazó, y mandarla como era devolvería la fecha. */
    private suspend fun sobreLaDeAhora(r: Rechazada, tocados: Map<String, JsonElement>, categoria: String?): Boolean {
        if (cobrando(r.cosa)) return false
        val s = suscripciones.loGuardado()?.todas?.find { it.id == r.cosa }
        reintenta(r.clave) { if (s != null) mezcla(s, rev(s.rev), tocados, categoria) }
        return true
    }

    private fun JsonObjectBuilder.mezcla(ahora: GastosFicha, rev: JsonElement, tocados: Map<String, JsonElement>, categoria: String?) {
        pon(ahora.campos())
        pon(tocados)
        put("_category", if ("category" in tocados) categoria else ahora.categoriaPuesta)
        put("if_rev", rev)
        put("_visto", ahora.campos())
    }

    override fun alRechazar(e: Escritura, r: Rechazada): TrasElNo {
        val actual = r.actual
        fun repite() = TrasElNo.Repite(JsonObject(e.cuerpo + ("if_rev" to actual!!.getValue("rev"))))
        return when {
            // La categoría se ha borrado: que la elija el servidor.
            r.campo == "category" && e.texto("category") != null -> TrasElNo.Repite(JsonObject(e.cuerpo - "category" - "_category"))
            r.codigo == "not_found" && e.papel != Papel.QUITA -> TrasElNo.Queda("Se borró en otro sitio.")
            r.codigo != "conflict" || actual?.get("rev") == null -> super.alRechazar(e, r)
            // El aviso de un cobro también cambia la revisión: con la misma fecha, sigue sin cobrarse.
            e.op == COBRA -> if (actual["next"] == (e.cuerpo["_visto"] as? JsonObject)?.get("next")) repite()
                else TrasElNo.Queda("Ya se había registrado en otro sitio, o ha cambiado de fecha. No se ha apuntado otra vez.")
            else -> {
                val ahora = ficha(r.op, actual).campos()
                when {
                    ahora == e.cuerpo["_visto"] -> repite()
                    tocados(e.cuerpo).all { (k, v) -> ahora[k] == v } -> TrasElNo.Tira // en el otro sitio se hizo lo mismo
                    else -> TrasElNo.Queda("Ha cambiado en otro sitio mientras tanto. ¿Con qué te quedas?")
                }
            }
        }
    }

    /** Un cambio va entero: lo que no se manda se vacía. */
    private suspend fun cambia(op: String, id: String, campos: JsonObject, categoria: String?, rev: JsonElement, visto: JsonElement) {
        escribe(op, id, Papel.CAMBIA, junta = "") {
            put("id", id)
            put("if_rev", rev)
            pon(campos)
            put("_category", categoria)
            put("_visto", visto)
        }
    }

    // ---- Lo pendiente, encima ----

    private fun enElMes(v: GastosMes, e: Escritura): GastosMes {
        e.respuesta?.get("movement")?.let { return v.con(json.decodeFromJsonElement(GastosMovimiento.serializer(), it)) }
        return when (e.op) {
            "gastos/movement.create", "gastos/movement.update" -> {
                val m = movimiento(e.cuerpo, e.cosa!!)
                v.con(v.movimientos.find { it.id == m.id }?.let { m.copy(origen = it.origen) } ?: m)
            }
            "gastos/movement.delete" -> v.sin(e.cosa!!)
            else -> v
        }
    }

    private fun enSuscripciones(v: GastosSuscripciones, e: Escritura): GastosSuscripciones {
        e.respuesta?.get("subscription")?.let { return v.con(json.decodeFromJsonElement(GastosSuscripcion.serializer(), it)) }
        return when (e.op) {
            "gastos/subscription.create", "gastos/subscription.update" -> {
                val s = suscripcion(e.cuerpo, e.cosa!!)
                // Con la revisión que tenía: sin ella no se podría cobrar mientras el cambio espera.
                v.con(v.todas.find { it.id == s.id }?.let { s.copy(rev = it.rev) } ?: s)
            }
            "gastos/subscription.delete" -> v.sin(e.cosa!!)
            COBRA -> v.copy(todas = v.todas.map { if (it.id == e.cosa) it.copy(cobrando = true) else it })
            else -> v
        }
    }

    private companion object {
        const val COBRA = "gastos/subscription.charge"
        const val LIMITE = 200
        const val MAX_DEL_MES = 1000
    }
}

/** Los conceptos que más se repiten, cada uno como se apuntó la última vez. */
fun sugerenciasGastos(meses: List<GastosMes>): List<GastosMovimiento> = meses.flatMap { it.movimientos }
    .filter { !it.ingreso && it.origen != "subscription" }.sortedByDescending { it.dia }.groupBy { it.nombre.trim().lowercase() }.values
    .sortedByDescending { it.size }.take(6).map { it.first() }

/** Las cuentas que se usan, de más a menos. */
fun cuentasGastos(meses: List<GastosMes>): List<String> =
    meses.flatMap { it.movimientos }.mapNotNull { it.cuenta }.groupingBy { it }.eachCount().entries.sortedByDescending { it.value }.take(4).map { it.key }

/** Para que la hoja siga como se abrió si Android cierra la app con algo a medio escribir. */
fun GastosFicha.enTexto(): String = when (this) {
    is GastosMovimiento -> "m" + json.encodeToString(GastosMovimiento.serializer(), this)
    is GastosSuscripcion -> "s" + json.encodeToString(GastosSuscripcion.serializer(), this)
}

/** Lo de [enTexto], de vuelta. */
fun fichaGastosDe(texto: String): GastosFicha =
    if (texto[0] == 's') json.decodeFromString(GastosSuscripcion.serializer(), texto.drop(1)) else json.decodeFromString(GastosMovimiento.serializer(), texto.drop(1))

// ---- De una ficha al cuerpo, y al revés ----

private fun JsonObjectBuilder.pon(o: Map<String, JsonElement>) = o.forEach { (k, v) -> put(k, v) }

private fun rev(n: Long): JsonElement = n.takeIf { it > 0 }?.let { JsonPrimitive(it) } ?: JsonNull

private fun String?.limpio() = this?.trim()?.ifEmpty { null }

/** Todos, también los vacíos: así se comparan de uno en uno. */
private fun GastosFicha.campos(): JsonObject = buildJsonObject {
    put("amount_cents", centimos)
    when (val f = this@campos) {
        is GastosMovimiento -> {
            put("concept", f.nombre.limpio())
            put("kind", f.tipo)
            put("day", f.dia)
            put("category", f.categoriaId)
            put("account", f.cuenta.limpio())
            put("note", f.nota.limpio())
        }
        is GastosSuscripcion -> {
            put("name", f.nombre.limpio())
            put("period", f.cada)
            put("next", f.proximo)
            put("notice_days", f.aviso)
            put("category", f.categoriaId)
            put("account", f.cuenta.limpio())
            put("note", f.nota.limpio())
        }
    }
}

private val GastosFicha.categoriaPuesta get() = when (this) {
    is GastosMovimiento -> categoria
    is GastosSuscripcion -> categoria
}

/** Lo que cambió la persona respecto a lo que veía. */
private fun tocados(cuerpo: JsonObject): Map<String, JsonElement> {
    val visto = cuerpo["_visto"] as? JsonObject
    val suyos = visto?.keys ?: (cuerpo.keys.filterNot { it.startsWith("_") } - "id" - "if_rev")
    return suyos.associateWith { cuerpo[it] ?: JsonNull }.filter { (k, v) -> visto == null || v != visto[k] }
}

private fun ficha(op: String, o: JsonObject): GastosFicha =
    if (op.startsWith("subscription")) json.decodeFromJsonElement(GastosSuscripcion.serializer(), o) else json.decodeFromJsonElement(GastosMovimiento.serializer(), o)

private fun JsonObject.centimos() = texto("amount_cents")?.toLongOrNull() ?: 0

private fun movimiento(c: JsonObject, id: String) = GastosMovimiento(
    id, c.texto("day").orEmpty(), c.centimos(), c.texto("concept").orEmpty(), c.texto("kind") ?: "expense",
    c.texto("category"), c.texto("_category"), c.texto("account"), c.texto("note"), automatica = c.texto("category") == null,
)

private fun suscripcion(c: JsonObject, id: String): GastosSuscripcion {
    val cada = c.texto("period") ?: "monthly"
    return GastosSuscripcion(
        id, c.texto("name").orEmpty(), c.centimos(), cada, c.texto("next").orEmpty(), c.texto("notice_days")?.toIntOrNull() ?: -1,
        c.texto("category"), c.texto("_category"), c.texto("account"), c.texto("note"), alMes = (c.centimos() / (GASTOS_CADA[cada] ?: 1.0)).roundToLong(),
    )
}
