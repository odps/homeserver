package io.github.odps.homeserver.nucleo

import java.time.Duration
import java.util.Collections
import java.util.UUID
import kotlinx.coroutines.NonCancellable
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.withContext
import kotlinx.serialization.KSerializer
import kotlinx.serialization.builtins.MapSerializer
import kotlinx.serialization.builtins.serializer
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonNull
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonObjectBuilder
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.contentOrNull
import okhttp3.MediaType.Companion.toMediaType
import okhttp3.MultipartBody
import okhttp3.RequestBody
import okhttp3.RequestBody.Companion.toRequestBody

/** Algo que el servidor no ha querido. No sale solo: [AppConCola.reintenta], corregirlo o [AppConCola.descarta]. */
data class Rechazada(
    /** Para [AppConCola.reintenta] y [AppConCola.descarta]. Puede cambiar al reintentar. */
    val clave: String,
    /** Sin la app: «movement.create». */
    val op: String,
    /** De qué va: el id de su cosa, o el provisional si se estaba creando. */
    val cosa: String,
    /** Lo que se le dice a la persona. */
    val motivo: String,
    /** El campo que no vale, si lo ha dicho. */
    val campo: String? = null,
    val codigo: String = "",
    /** No se sabe si llegó: antes de repetirla, que la persona mire. */
    val enDuda: Boolean = false,
    /** Lo que se mandaba: para volver a abrir la hoja como estaba. */
    internal val cuerpo: JsonObject,
    /** En un conflicto, lo que hay ahora en el servidor. */
    internal val actual: JsonObject? = null,
)

/** Qué se hace con un no del servidor: lo dice [AppConCola.alRechazar]. */
internal sealed interface TrasElNo {
    /** A la vista, en [AppConCola.rechazadas]. */
    class Queda(val motivo: String? = null) : TrasElNo

    /** No hay nada que contar: ya no estaba. */
    data object Tira : TrasElNo

    /** Sale otra vez, así y con otra clave. */
    class Repite(val cuerpo: JsonObject) : TrasElNo
}

/** Un fichero para subir. */
class Subida(val nombre: String, val tipo: String, val datos: ByteArray)

private const val PROVISIONAL = "nuevo-"
private const val MAX_INTENTOS = 5
private const val MAX_ALIAS = 200
private const val RELOJ_ATRASADO = 60_000L

// El servidor olvida las claves a los 30 días, y repetir con una olvidada lo haría otra vez.
internal const val CADUCA = 25 * 24 * 3600_000L
/** En [No.codigo], sin motivo: este servidor aún no la conoce, y espera a que se actualice. */
internal const val SIN_SABER = "servidor_anterior"
private val PLAZO_SUBIDA = Duration.ofMinutes(3)
internal const val EN_DUDA = "No sabemos si esto llegó a tu servidor. Mira si ya está; si no, mándalo otra vez."

/** Los campos que, al juntar dos cambios, se quedan como en el primero: lo que se veía al empezar. */
private val DEL_PRIMERO = setOf("if_rev", "from", "note_was", "_visto")

private val formaAlias = MapSerializer(String.serializer(), String.serializer())

/** Si es de algo que aún no tiene id del servidor. */
fun esProvisional(id: String) = id.startsWith(PROVISIONAL)

private fun nuevaClave() = UUID.randomUUID().toString()

/**
 * Lo común a las apps nativas: lo que se ve sale de lo guardado con lo pendiente encima
 * ([Lectura]), y lo que se escribe pasa por la cola de [Homeserver] ([escribe] y [crea]). Ver
 * android/README.md. Todo menos lo `suspend`, con el candado de Homeserver.
 *
 * Lo guardado es lo que dijo el servidor, y lo pendiente se aplica al enseñarlo: así, lo que se
 * deshace o se rechaza deja de verse solo. Cada escritura espera únicamente a lo que va sobre
 * su misma cosa. Si la app muere en cualquier punto, lo pendiente se repite con la misma clave.
 *
 * [sonda]: una operación de leer que vale con `{}`. Dice si un 404 es que el servidor es anterior.
 */
abstract class AppConCola internal constructor(internal val casa: Homeserver, internal val nombre: String, private val sonda: String) {
    private val cola get() = casa.cola
    private val sueltas = ArrayList<Lectura<*>>()
    private val familias = ArrayList<Familia<*>>()
    private val conPendientes = MutableStateFlow(emptySet<String>())
    private val esperan = MutableStateFlow(0)
    private val malas = MutableStateFlow(emptyList<Rechazada>())

    /** Las cosas con algo «por mandar», por su id. */
    val porMandar: StateFlow<Set<String>> = conPendientes.asStateFlow()

    /** Cuántas son, sin las que aún se pueden deshacer: esas no esperan a nadie. */
    val cambios: StateFlow<Int> = esperan.asStateFlow()

    val rechazadas: StateFlow<List<Rechazada>> = malas.asStateFlow()

    // Los ids provisionales que ya tienen el suyo: quien aún vea el de antes puede usarlo.
    private var alias = emptyMap<String, String>()
    private var aliasLeidos = false
    private val respuestas = Collections.synchronizedMap(HashMap<String, JsonObject?>()) // quién quiere su respuesta
    private var atrasada = false // las respuestas no lo dicen todo: hay que volver a pedir

    // ---- Lo que declara cada app ----

    /**
     * Algo que se lee y se guarda en [fichero]. [aplica]: cómo queda con una [Escritura], que está
     * por mandar o, con [Escritura.respuesta], ya hecha. Aplicarla dos veces tiene que dar lo
     * mismo, y un alta contestada se pone por el id de la respuesta. Sin [aplica], no le afecta nada.
     * [vacio]: sobre qué se enseña lo pendiente si nunca ha llegado nada.
     */
    internal fun <T : Any> lectura(
        fichero: String, forma: KSerializer<T>, aplica: ((T, Escritura) -> T)? = null, vacio: T? = null, baja: suspend () -> T,
    ): Lectura<T> = Lectura(this, "", forma, { "$nombre-$fichero" }, aplica, vacio, {}, baja).also { sueltas += it }

    /** Lo mismo, una por clave (un día, un mes, una ficha). Se guardan las [tope] últimas que se han usado. */
    internal fun <T : Any> familia(
        fichero: String, forma: KSerializer<T>, tope: Int, aplica: ((T, Escritura) -> T)? = null, vacio: (String) -> T? = { null }, baja: suspend (String) -> T,
    ): Familia<T> = Familia(this, "$nombre-$fichero", forma, tope, aplica, vacio, baja).also { familias += it }

    /** Pide y entiende. [deUna]: es sobre algo que puede haberse borrado, y entonces falla con [Fallo.NoEsta]. */
    internal suspend fun <T> pide(op: String, forma: KSerializer<T>, deUna: Boolean = false, cuerpo: JsonObjectBuilder.() -> Unit = {}): T =
        try {
            entiende(forma, casa.pideNueva("$nombre/$op", cuerpo))
        } catch (a: Averia) {
            throw if (deUna && a.fallo == Fallo.ServidorAnterior && laConoce()) Averia(Fallo.NoEsta, a.estado, a.codigo, definitiva = true) else a
        }

    /** Qué hacer con un no. De serie: borrar lo que ya no está es un sí, y lo demás se queda a la vista. */
    internal open fun alRechazar(e: Escritura, r: Rechazada): TrasElNo =
        if (e.papel == Papel.QUITA && r.codigo == "not_found") TrasElNo.Tira else TrasElNo.Queda()

    /** El id que ha dado el servidor a lo que se ha creado: de serie, el del primer objeto que contesta. */
    internal open fun idDe(e: Escritura, respuesta: JsonObject): String? =
        respuesta.values.firstNotNullOfOrNull { (it as? JsonObject)?.texto("id") }

    /** Es de después que [sonda], y su 404 es que el servidor no la conoce, o no se ha podido saber. Espera ella, y lo demás de la app sale. */
    internal open suspend fun esNueva(e: Escritura): Boolean = false

    /** Contesta que bien, pero no lo ha hecho porque ya no estaba: por qué, y se queda a la vista. De serie, siempre lo ha hecho. */
    internal open fun noHecha(e: Escritura, respuesta: JsonObject): String? = null

    // ---- Lo que hace la persona ----

    /**
     * Apunta algo sobre [cosa], se ve al momento e intenta mandarlo; vuelve después de intentarlo.
     * Vale con un id provisional. En el cuerpo, un `null` es «vacío»: no se manda, pero borra el
     * campo si se junta con otro. `put("if_rev", rev)`, aunque sea null, hace que se ponga el de la
     * respuesta anterior si hay otra cosa por delante.
     *
     * [junta]: dos seguidas de la misma operación, cosa y [junta] que no han salido son una.
     * [tras]: otras cosas que tienen que haber salido antes. [espera]: ese rato se puede deshacer
     * con [deshaz]; si la app se cierra, se manda. [apuntada]: ya está en el disco, y aún no se ha mirado la red.
     *
     * Devuelve lo que ha contestado el servidor, o null si se queda por mandar o rechazada.
     */
    internal suspend fun escribe(
        op: String, cosa: String, papel: Papel = Papel.HACE, junta: String? = null, tras: List<String> = emptyList(),
        espera: Duration = Duration.ZERO, sube: Subida? = null, apuntada: () -> Unit = {}, cuerpo: JsonObjectBuilder.() -> Unit,
    ): JsonObject? {
        var hasta: Long? = null
        val clave = nuevaClave()
        val hay = cambia {
            val ahora = casa.reloj.millis()
            hasta = if (espera.isZero) null else ahora + espera.toMillis()
            val e = Escritura(
                "$nombre/$op", buildJsonObject(cuerpo), tema = clave, id = clave,
                cosa = cosa, papel = papel, tras = tras, junta = junta, noAntes = hasta, adjunto = sube?.let(::guarda),
            )
            pon(cola.pendientes.mas(e.conIds(alias), ahora))
            respuestas[clave] = null
        }
        if (!hay) return null
        try {
            apuntada()
            hasta?.let { h ->
                delay(espera.toMillis())
                casa.enLocal { pon(cola.pendientes.map { if (it.noAntes == h && it.suya()) it.copy(noAntes = null) else it }) }
            }
            casa.vaciaCola()
            return respuestas[clave]
        } finally {
            respuestas.remove(clave)
        }
    }

    /** Crea algo. [cosa]: su id provisional, o el que le ponga la app si el servidor lo respeta. */
    internal suspend fun crea(op: String, cosa: String = provisional(), sube: Subida? = null, cuerpo: JsonObjectBuilder.() -> Unit) =
        escribe(op, cosa, Papel.CREA, sube = sube, cuerpo = cuerpo)

    internal fun provisional() = PROVISIONAL + nuevaClave()

    /** Quita lo último que se hizo con [op] sobre [cosa]. false: ya ha salido, y hay que hacer lo contrario. */
    internal suspend fun deshaz(op: String, cosa: String): Boolean {
        var si = false
        cambia {
            val id = alias[cosa] ?: cosa
            val e = cola.pendientes.lastOrNull { it.op == "$nombre/$op" && it.cosa == id && !it.salio } ?: return@cambia
            pon(if (e.papel == Papel.CREA) cola.pendientes.sin(id) else cola.pendientes - e)
            si = true
        }
        return si
    }

    /** Una rechazada, otra vez. */
    suspend fun reintenta(clave: String) = reintenta(clave) {}

    /** Y cambiando esos campos. Si no se sabe si llegó, no se puede cambiar, y sale tal cual. */
    internal suspend fun reintenta(clave: String, cambios: JsonObjectBuilder.() -> Unit) {
        val hay = cambia {
            pon(cola.pendientes.map { e ->
                if (e.id != clave || e.motivo == null) e
                else (if (e.salio) e else e.copy(cuerpo = JsonObject(e.cuerpo + buildJsonObject(cambios)))).otraVez(casa.reloj.millis())
            })
        }
        if (hay) casa.vaciaCola()
    }

    /** Una rechazada, fuera; si se estaba creando algo, con lo que se hubiera hecho con ello. */
    suspend fun descarta(clave: String) {
        cambia {
            val e = cola.pendientes.find { it.id == clave && it.motivo != null } ?: return@cambia
            pon(if (e.papel == Papel.CREA) cola.pendientes.sin(e.cosa!!) else cola.pendientes - e)
        }
    }

    /** El id con el que está ahora algo que se creó con uno provisional. */
    suspend fun idDeAhora(id: String): String = casa.enLocal { deAhora(id) }

    /** Lo mismo, ya dentro de `enLocal`. */
    protected fun deAhora(id: String): String {
        leeAlias()
        return alias[id] ?: id
    }

    /** Hace algo con la cola y rehace lo que se ve. false: no hay cuenta. */
    private suspend fun cambia(hace: () -> Unit): Boolean = withContext(NonCancellable) {
        casa.enLocal {
            if (casa.vinculo.value == null) return@enLocal false
            leeAlias()
            hace()
            true
        }
    }

    // ---- Las reglas de la cola ----

    private fun Escritura.suya() = op.startsWith("$nombre/")

    /** Con [e], donde le toca. */
    private fun List<Escritura>.mas(e: Escritura, ahora: Long): List<Escritura> {
        val alta = find { it.papel == Papel.CREA && it.cosa == e.cosa && it.suya() }
        if (alta != null) {
            if (e.papel == Papel.QUITA && (!alta.salio || alta.caducada(ahora))) return sin(e.cosa!!)
            if (e.papel == Papel.CAMBIA && !alta.salio) return map { if (it === alta) it.con(e).otraVez(ahora) else it }
        }
        // Dos seguidas que son una. Entre medias no puede haber otra cosa sobre lo mismo.
        val previa = if (e.junta == null) null else lastOrNull { it.cosa == e.cosa && it.suya() && (it.op != e.op || it.junta == e.junta) }
        if (previa != null && previa.op == e.op && previa.papel == e.papel && !previa.salio && previa.motivo == null) {
            return map { if (it === previa) it.con(e).copy(noAntes = e.noAntes, tras = (it.tras + e.tras).distinct()) else it }
        }
        // Lo que se rechazó y se dice otra vez, ya corregido.
        val limpia = filterNot {
            it.suya() && it.cosa == e.cosa && it.motivo != null && it.papel != Papel.CREA &&
                (e.papel == Papel.QUITA || it.op == e.op && (e.papel == Papel.CAMBIA || e.junta != null && it.junta == e.junta))
        }
        if (alta == null) return limpia + e
        // Ya ha podido llegar, así que no se toca: justo detrás. Si esperaba a la persona, esto lo dice.
        val seguidas = limpia.map { if (it === alta && it.salio && it.motivo != null && e.papel != Papel.HACE) it.otraVez(ahora) else it }
        val i = seguidas.indexOfLast { it.suya() && (it.cosa == e.cosa || it.cosa in e.tras) } + 1
        return seguidas.take(i) + e + seguidas.drop(i)
    }

    /** Los campos de [e] encima de los suyos. Lo que solo tenía esta se queda. */
    private fun Escritura.con(e: Escritura): Escritura {
        val nuevos = if (papel == Papel.CREA) e.cuerpo - DEL_PRIMERO - e.cuerpo.filterValues { (it as? JsonPrimitive)?.contentOrNull == cosa }.keys
        else e.cuerpo.filterKeys { it !in DEL_PRIMERO || it !in cuerpo }
        return copy(cuerpo = JsonObject(cuerpo + nuevos))
    }

    private fun Escritura.otraVez(ahora: Long) = copy(motivo = null, no = null, fallos = 0, desde = if (salio) ahora else null)

    /** Sin nada de [cosa], ni lo que la nombre. */
    private fun List<Escritura>.sin(cosa: String) = filterNot { it.suya() && (it.cosa == cosa || "\"$cosa\"" in it.cuerpo.toString()) }
        .map { if (cosa in it.tras) it.copy(tras = it.tras - cosa) else it }

    /** El alta de [cosa] no ha llegado: lo que se hizo mientras se intentaba va dentro de ella. */
    private fun List<Escritura>.pliega(cosa: String): List<Escritura> {
        val alta = first { it.papel == Papel.CREA && it.cosa == cosa && it.suya() }
        val detras = filter { it !== alta && it.cosa == cosa && it.suya() }
        if (detras.any { it.papel == Papel.QUITA }) return sin(cosa)
        val dentro = detras.filter { it.papel == Papel.CAMBIA }
        val junta = dentro.fold(alta) { a, e -> a.con(e) }
        return mapNotNull { e -> if (e === alta) junta else e.takeIf { x -> dentro.none { it === x } } }
    }

    private fun Escritura.caducada(ahora: Long) = papel == Papel.CREA && salio && ahora - (desde ?: ahora) > CADUCA

    private fun Escritura.conIds(ids: Map<String, String>): Escritura =
        if (ids.isEmpty()) this else copy(cosa = ids[cosa] ?: cosa, tras = tras.map { ids[it] ?: it }, cuerpo = cuerpo.conIds(ids) as JsonObject)

    private fun JsonElement.conIds(ids: Map<String, String>): JsonElement = when (this) {
        is JsonObject -> JsonObject(mapValues { it.value.conIds(ids) })
        is JsonArray -> JsonArray(map { it.conIds(ids) })
        is JsonPrimitive -> if (isString) ids[content]?.let(::JsonPrimitive) ?: this else this
    }

    /** Todo cambio en la cola desde aquí: rehace lo que se ve, y borra los ficheros que ya no suben. */
    private fun pon(nueva: List<Escritura>) {
        val antes = cola.pendientes.mapNotNull { it.adjunto?.en }
        cola.cambia(nueva)
        (antes - nueva.mapNotNull { it.adjunto?.en }.toSet()).forEach { siSePuede { casa.almacen.guarda(it, ByteArray(0)) } }
        pinta()
    }

    /** En el primer hueco libre: uno que se quedara de una vez que murió la app se pisa. */
    private fun guarda(s: Subida): PorSubir {
        val usados = cola.pendientes.mapNotNull { it.adjunto?.en }.toSet()
        val en = generateSequence(0) { it + 1 }.map { "$nombre-sube-$it" }.first { it !in usados }
        enDisco { casa.almacen.guarda(en, s.datos) }
        return PorSubir(en, s.nombre, s.tipo)
    }

    // ---- Lo que se ve ----

    internal fun mias() = cola.pendientes.filter { it.suya() }
    internal fun hechasDesde(sello: Long) = cola.hechasDesde(sello).filter { it.suya() }

    /** [mias] encima de [valor]. [asentadas]: las que ya están dentro, con el id que les dio el servidor. */
    internal fun <T> encima(valor: T, asentadas: Map<String, String>, aplica: (T, Escritura) -> T): T {
        val ids = HashMap<String, String>()
        return mias().filter { it.motivo == null }.fold(valor) { v, e ->
            val puesta = asentadas[e.id] ?: return@fold aplica(v, e.conIds(ids))
            if (puesta.isNotEmpty()) ids[e.cosa!!] = puesta
            v
        }
    }

    /** Un alta que ha podido llegar y no se sabe: lo que se lea ahora puede traerla ya, con otro id. */
    internal fun enDuda() = mias().any { it.papel == Papel.CREA && it.salio && it.motivo == null && esProvisional(it.cosa!!) }

    internal fun pinta() {
        cuenta()
        todas(cargadas = true).forEach { it.pinta() }
    }

    internal fun cuenta() {
        val mias = mias()
        conPendientes.value = mias.filter { it.motivo == null }.mapNotNullTo(LinkedHashSet()) { it.cosa }
        val ahora = casa.reloj.millis()
        esperan.value = mias.filter { it.motivo == null && (it.noAntes ?: 0) <= ahora }.distinctBy { it.cosa }.size
        malas.value = mias.mapNotNull { it.rechazada() }
    }

    private fun Escritura.rechazada(): Rechazada? = motivo?.let {
        Rechazada(id, op.substringAfter('/'), cosa.orEmpty(), it, no?.campo, no?.codigo.orEmpty(), salio, cuerpo, no?.actual)
    }

    private fun todas(cargadas: Boolean) = sueltas + familias.flatMap { it.todas(cargadas) }

    /** A esta cuenta le han quitado la app: lo que hubiera de ella en el móvil se borra. Lo que esté por mandar lo rechazará el servidor, a la vista. */
    internal fun yaNoLaTiene() {
        sueltas.forEach { it.vacia() }
        familias.forEach { it.vacia() }
    }

    internal open fun olvida(porPedir: Boolean) {
        alias = emptyMap()
        aliasLeidos = true
        atrasada = false
        familias.forEach { it.olvida() }
        todas(cargadas = true).forEach { it.olvida(porPedir) }
        conPendientes.value = emptySet()
        esperan.value = 0
        malas.value = emptyList()
    }

    private fun leeAlias() {
        if (aliasLeidos) return
        aliasLeidos = true
        alias = casa.almacen.lee("$nombre-ids")?.let { runCatching { json.decodeFromString(formaAlias, it.decodeToString()) }.getOrNull() }.orEmpty()
    }

    // ---- Para la cola, en Homeserver ----

    /** La primera de [de] que puede salir, ya apuntada como que sale. [paradas]: lo que no, en esta vuelta. */
    internal fun prepara(e: Escritura, paradas: MutableSet<String>, esperan: MutableSet<String>): Escritura? {
        leeAlias()
        val ahora = casa.reloj.millis()
        val suyo = "$nombre ${e.cosa}"
        if (nombre in paradas) return null
        if (e.motivo == null && e.caducada(ahora)) {
            // Lo que se hiciera detrás no se tira: espera con ella. Menos si era quitarla.
            pon(if (cola.pendientes.any { it.cosa == e.cosa && it.papel == Papel.QUITA && it.suya() }) cola.pendientes.sin(e.cosa!!)
            else cola.pendientes.map { if (it.id == e.id) it.copy(motivo = EN_DUDA, no = No("en_duda")) else it })
            esperan += suyo
            return null
        }
        val noToca = e.noAntes != null && ahora < e.noAntes && e.noAntes - ahora < RELOJ_ATRASADO
        val detras = (e.tras + e.cosa).any { "$nombre $it" in esperan || "$nombre $it" in paradas }
        if (e.motivo != null || noToca || detras) {
            // Lo que va sobre algo que no se ha creado espera con ello; lo demás rechazado no para a nadie.
            if (e.motivo == null || e.papel == Papel.CREA) esperan += suyo
            return null
        }
        cola.vaASalir(e, ahora)
        return e
    }

    /** Un 200 es que está hecho. Una app puede mirar antes si aún se puede, y decir que no con una [Averia] definitiva. */
    internal open suspend fun manda(e: Escritura, alSalir: () -> Unit): JsonObject {
        val r = casa.sesion.manda(e.op, QueAvisa(cuerpoDe(e), alSalir), e.id, PLAZO_SUBIDA.takeIf { e.adjunto != null })
        val o = try {
            entiende(JsonObject.serializer(), r).also { if (e.papel == Papel.CREA && idDe(e, it) == null) throw Averia(Fallo.ServidorCaido, codigo = "respuesta_ilegible") }
        } catch (a: Averia) {
            throw Averia(a.fallo, 500, a.codigo) // como un 500: que no pare a todo lo demás para siempre
        }
        noHecha(e, o)?.let { throw Averia(Fallo.Rechazado(it), codigo = "no_hecha", definitiva = true) }
        return o
    }

    private suspend fun cuerpoDe(e: Escritura): RequestBody {
        // Los que empiezan por «_» son para la app: el servidor no los admite.
        val campos = JsonObject(e.cuerpo.filter { (k, v) -> v !is JsonNull && !k.startsWith("_") })
        val a = e.adjunto ?: return campos.enCuerpo()
        val datos = casa.enLocal { casa.almacen.lee(a.en) }
            ?: throw Averia(Fallo.Rechazado("El fichero ya no está en el móvil. Elígelo otra vez."), codigo = "sin_fichero", definitiva = true)
        return MultipartBody.Builder().setType(MultipartBody.FORM)
            .apply { campos.forEach { (k, v) -> addFormDataPart(k, (v as? JsonPrimitive)?.content ?: v.toString()) } }
            .addFormDataPart("file", a.nombre, datos.toRequestBody(a.tipo.toMediaType())).build()
    }

    /**
     * Ha salido. Primero lo guardado, luego los ids y al final la cola: si la app muere entre medias,
     * se repite con la misma clave, y mientras no se ve dos veces.
     */
    internal fun contestada(e: Escritura, respuesta: JsonObject) {
        if (cola.pendientes.none { it.id == e.id }) return
        val id = if (e.papel == Papel.CREA) idDe(e, respuesta)!! else e.cosa!!
        val hecha = e.copy(respuesta = respuesta)
        todas(cargadas = false).forEach { it.asienta(hecha, if (e.papel == Papel.CREA) id else "") }
        val ids = if (id == e.cosa) emptyMap() else mapOf(e.cosa!! to id)
        if (ids.isNotEmpty()) {
            alias = (alias + ids).entries.toList().takeLast(MAX_ALIAS).associate { it.key to it.value }
            siSePuede { casa.almacen.guarda("$nombre-ids", json.encodeToString(formaAlias, alias).toByteArray()) }
        }
        val rev = respuesta.values.firstNotNullOfOrNull { o -> (o as? JsonObject)?.takeIf { it.texto("id") == id }?.get("rev") }
        cola.sale(hecha, hecha = true, cola.pendientes.filter { it.id != e.id }.map { x ->
            val y = if (x.suya()) x.conIds(ids) else x
            // El segundo cambio va sobre lo que ha dejado el primero: con lo que se veía, chocaría con uno mismo.
            if (rev == null || y.cosa != id || !y.suya() || y.salio || "if_rev" !in y.cuerpo) y else y.copy(cuerpo = JsonObject(y.cuerpo + ("if_rev" to rev)))
        })
        if (e.id in respuestas) respuestas[e.id] = respuesta
        e.adjunto?.let { siSePuede { casa.almacen.guarda(it.en, ByteArray(0)) } }
        atrasada = true
        pinta()
    }

    /** No llegó a salir ni una letra: se puede cambiar otra vez, con lo que se hizo mientras se intentaba. */
    internal fun noSalio(e: Escritura) {
        if (cola.pendientes.none { it.id == e.id }) return
        val libre = cola.pendientes.map { if (it.id == e.id) it.copy(salio = false, desde = null) else it }
        pon(if (e.papel == Papel.CREA) libre.pliega(e.cosa!!) else libre)
    }

    /** Un servidor anterior a ella: no la ha hecho, así que se puede quitar o cambiar mientras tanto. */
    internal fun noLaSabe(e: Escritura) {
        if (!e.salio) noSalio(e)
        pon(cola.pendientes.map { if (it.id == e.id) it.copy(no = No(SIN_SABER)) else it })
    }

    /** Un 500. Al quinto se queda a la vista, y con su clave: alguno ha podido hacerse. */
    internal fun otroFallo(e: Escritura, a: Averia) {
        val harta = e.fallos + 1 >= MAX_INTENTOS
        val quitada = harta && e.papel == Papel.CREA && cola.pendientes.any { it.cosa == e.cosa && it.papel == Papel.QUITA && it.suya() }
        pon(if (quitada) cola.pendientes.sin(e.cosa!!) else cola.pendientes.map {
            if (it.id != e.id) it
            else it.copy(fallos = it.fallos + 1, motivo = if (harta) a.fallo.texto else null, no = if (harta) No(a.codigo) else null)
        })
    }

    /** El servidor ha dicho que no, así que no lo ha hecho: lo que se mande ahora es otra cosa, con otra clave. */
    internal fun rechazada(e: Escritura, a: Averia) {
        if (cola.pendientes.none { it.id == e.id }) return
        val lista = if (e.papel == Papel.CREA) cola.pendientes.pliega(e.cosa!!) else cola.pendientes
        atrasada = true
        val x = lista.find { it.id == e.id } ?: return pon(lista)
        val nueva = x.copy(id = nuevaClave(), salio = false, desde = null, fallos = x.fallos + 1)
        fun cambia(por: Escritura) = lista.map { if (it.id == e.id) por else it }
        // Lo ha corregido la persona mientras se intentaba.
        if (x.cuerpo != e.cuerpo) return pon(cambia(nueva.copy(fallos = 0)))
        val con = nueva.copy(motivo = a.fallo.texto, no = No(a.codigo, a.campo, a.actual))
        when (val que = alRechazar(x, con.rechazada()!!)) {
            is TrasElNo.Repite -> pon(cambia(if (nueva.fallos < MAX_INTENTOS) nueva.copy(cuerpo = que.cuerpo) else con))
            is TrasElNo.Queda -> pon(cambia(con.copy(motivo = que.motivo ?: con.motivo)))
            TrasElNo.Tira -> pon(if (x.papel == Papel.CREA) lista.sin(x.cosa!!) else lista - x)
        }
    }

    /** Ha salido algo de esta app que no va por aquí: «Guardar» en Noticias, por ejemplo. */
    internal fun salioOtra() {
        atrasada = true
        pinta()
    }

    /** Un 404 puede ser que el servidor no conozca la operación, o que la cosa ya no esté. */
    internal suspend fun laConoce(): Boolean = intenta { casa.pideNueva("$nombre/$sonda") }.isSuccess

    /** Lo que se está mirando, otra vez: los totales buenos son los del servidor. */
    internal suspend fun ponAlDia() {
        if (!atrasada) return
        atrasada = false
        todas(cargadas = true).filter { it.mirada }.forEach { it.pide() }
    }
}

internal fun JsonObject.texto(campo: String): String? = (get(campo) as? JsonPrimitive)?.contentOrNull
