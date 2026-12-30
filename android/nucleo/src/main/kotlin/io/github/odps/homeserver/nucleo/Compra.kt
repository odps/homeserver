package io.github.odps.homeserver.nucleo

import java.time.Clock
import java.time.LocalDate
import java.time.ZoneId
import java.util.UUID
import kotlinx.coroutines.NonCancellable
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.withContext
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonObjectBuilder
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.contentOrNull
import kotlinx.serialization.json.put

/** Algo de la lista, ya en el servidor. */
@Serializable
data class Cosa(
    val id: String,
    @SerialName("name") val nombre: String,
    @SerialName("qty") val cantidad: String? = null,
    @SerialName("note") val nota: String? = null,
    /** La clave de una [SeccionCompra]. */
    @SerialName("section") val seccion: String = "",
    @SerialName("done") val hecha: Boolean = false,
    /** Quién la puso, si no fue la persona: «Talia» o la receta. */
    @SerialName("by") val de: String? = null,
    /** El más alto es el más nuevo. */
    internal val rev: Long = 0,
)

/** [cosas], en el orden en que se añadieron, tachadas o no. */
data class SeccionCompra(val clave: String, val nombre: String, val cosas: List<Cosa>)

@Serializable
data class SeAcaba(
    @SerialName("name") val nombre: String,
    /** Cada cuántos días la compra. */
    @SerialName("every_days") val cada: Int = 0,
    /** Hace cuántos que la compró. */
    @SerialName("since_days") val hace: Int = 0,
)

@Serializable
data class DeSiempre(@SerialName("name") val nombre: String, @SerialName("times") val veces: Int = 0)

/** Algo añadido que el servidor aún no ha separado en cosas. */
data class PorMandar(
    /** Vale en [Compra.marca], [Compra.corrige], [Compra.quita] y [Compra.reintenta]. No cambia. */
    val id: String,
    /** Lo que se escribió, tal cual. Puede tener varias líneas. */
    val texto: String,
    val hecha: Boolean = false,
    /** Por qué no la quiere el servidor. No sale sola: [Compra.reintenta], [Compra.corrige] o [Compra.quita]. */
    val motivo: String? = null,
)

/** Algo que se añadió y ya estaba, con otra cantidad u otra nota: esto es lo que no se ha guardado. */
@Serializable
data class SinJuntar(
    /** La [Cosa] que ya estaba, tal como sigue. */
    val cosa: String,
    @SerialName("qty") val cantidad: String? = null,
    @SerialName("note") val nota: String? = null,
)

data class Lista(
    /** Todas, en el orden de la persona; también las vacías, para elegir a cuál va una cosa. */
    val secciones: List<SeccionCompra> = emptyList(),
    val seAcaba: List<SeAcaba> = emptyList(),
    val deSiempre: List<DeSiempre> = emptyList(),
    val porMandar: List<PorMandar> = emptyList(),
    /** Hasta que se cambia la cosa, se quita o se dice [Compra.entendido]. */
    val sinJuntar: List<SinJuntar> = emptyList(),
) {
    private val hechas get() = secciones.flatMap { s -> s.cosas.map { it.hecha } } + porMandar.filter { it.motivo == null }.map { it.hecha }

    /** Lo que falta por comprar. Lo rechazado no cuenta, ni aquí ni en [enElCarro]. */
    val faltan get() = hechas.count { !it }

    /** Lo tachado: lo que se lleva [Compra.termina]. */
    val enElCarro get() = hechas.count { it }
}

/** En qué ha quedado algo añadido: [ids] son todas sus cosas; [nuevas], las que no estaban ya en la lista. */
@Serializable
internal data class Salida(val ids: List<String> = emptyList(), val nuevas: List<String> = emptyList())

@Serializable
internal data class SeccionServidor(@SerialName("key") val clave: String, @SerialName("label") val nombre: String)

/** Lo que contesta list.get, con lo pendiente ya aplicado. */
@Serializable
internal data class ListaServidor(
    @SerialName("items") val cosas: List<Cosa> = emptyList(),
    @SerialName("sections") val secciones: List<SeccionServidor> = emptyList(),
    @SerialName("running") val seAcaba: List<SeAcaba> = emptyList(),
    @SerialName("usual") val deSiempre: List<DeSiempre> = emptyList(),
    /** Los últimos añadidos que ya se han contestado: quien aún vea el [PorMandar] puede tocarlo. */
    val salidas: Map<String, Salida> = emptyMap(),
    val sinJuntar: List<SinJuntar> = emptyList(),
    /**
     * Por cada alta que pudo llegar y no se sabía, las cosas que se tocaron mientras: el servidor puede haberla
     * juntado con una de ellas, y entonces lo apuntado se fue con ella. Ver [seFueron].
     */
    val tocadas: Map<String, Set<String>> = emptyMap(),
) {
    /** En qué ha quedado un [PorMandar], siguiendo lo que hubo que [otra] vez apuntar. */
    fun salida(id: String): Salida? = salidas[id]?.let { s ->
        val o = salida(otra(id)) ?: return s
        Salida(s.ids - otra(id) + o.ids, s.nuevas - otra(id) + o.nuevas)
    }
}

/** El [PorMandar.id] de lo que se vuelve a apuntar. */
private fun otra(id: String) = "$id+"

@Serializable
private class Perdido(@SerialName("qty") val cantidad: String? = null, @SerialName("note") val nota: String? = null)

@Serializable
private class Anadida(@SerialName("item") val cosa: Cosa, @SerialName("result") val como: String = "", @SerialName("lost") val perdido: Perdido? = null)

@Serializable
private class Anadidas(@SerialName("added") val cosas: List<Anadida>)

private const val MAX_IDS = 400 // los que admite el servidor en una petición
private const val MAX_SALIDAS = 50
private val MADRID = ZoneId.of("Europe/Madrid")

private fun nueva() = UUID.randomUUID().toString()
private fun lista(ids: List<String>) = JsonArray(ids.map(::JsonPrimitive))
private fun JsonObject.con(campo: String, valor: JsonElement) = JsonObject(this + (campo to valor))

/** De qué cosas es una escritura. Pueden ser también de un [PorMandar], hasta que contesta el servidor. */
private val Escritura.ids: List<String>
    get() = texto("id")?.let { listOf(it) } ?: (cuerpo["ids"] as? JsonArray).orEmpty().mapNotNull { (it as? JsonPrimitive)?.contentOrNull }

private val Escritura.anadidas: List<Anadida>?
    get() = if ("added" in cuerpo) entiende(Anadidas.serializer(), cuerpo.toString()).cosas else null

/** Las que van sobre algo añadido que se ha quedado a la vista con su motivo: esperan con ello. Por su clave. */
internal fun List<Escritura>.esperanEnCompra(): Set<String> {
    val paradas = filter { it.op == Op.ANADE && it.motivo != null }.mapTo(HashSet()) { it.tema }
    return if (paradas.isEmpty()) emptySet() else filter { e -> e.op.startsWith("compra/") && e.ids.any { it in paradas } }.mapTo(HashSet()) { it.id }
}

/** Con otra clave: es otro cuerpo. */
private fun Escritura.dejaHecha(si: Boolean) =
    if (si("done") == si) this else copy(id = nueva(), cuerpo = cuerpo.con("done", JsonPrimitive(si)))

internal fun ListaServidor.con(e: Escritura): ListaServidor = when (e.op) {
    Op.TACHA -> e.ids.toSet().let { ids -> copy(cosas = cosas.map { if (it.id in ids) it.copy(hecha = e.si("done")) else it }) }
    Op.CAMBIA -> copy(cosas = cosas.map {
        if (it.id != e.texto("id")) it
        else it.copy(nombre = e.texto("name").orEmpty(), cantidad = e.texto("qty"), nota = e.texto("note"), seccion = e.texto("section").orEmpty())
    })
    Op.QUITA, Op.TERMINA -> e.ids.toSet().let { ids -> copy(cosas = cosas.filter { it.id !in ids }) }
    Op.ANADE -> e.anadidas?.let { con(e.tema, it) } ?: this
    else -> this
}

/** Lo que el servidor juntó con algo que después se quitó, se tachó o pasó a ser otra cosa: hay que apuntarlo otra vez. */
private fun ListaServidor.seFueron(id: String, anadidas: List<Anadida>): List<Anadida> {
    val suyas = tocadas[id].orEmpty()
    return anadidas.filter { a ->
        val ahora = cosas.find { it.id == a.cosa.id }
        a.como != "added" && a.cosa.id in suyas && (ahora == null || ahora.hecha && !a.cosa.hecha || ahora.nombre != a.cosa.nombre)
    }
}

private fun ListaServidor.con(id: String, todas: List<Anadida>): ListaServidor {
    val idas = seFueron(id, todas)
    val anadidas = todas - idas.toSet()
    val suyas = anadidas.map { it.cosa }.associateBy { it.id }
    val mas = if (idas.isEmpty()) emptyList() else listOf(otra(id))
    val salida = Salida(suyas.keys.toList() + mas, anadidas.filter { it.como == "added" }.map { it.cosa.id }.distinct() + mas)
    // Una lista pedida después puede traer algo más nuevo que esta respuesta.
    val puestas = cosas.map { c -> suyas[c.id]?.takeIf { it.rev > c.rev } ?: c }
    val hay = cosas.mapTo(HashSet()) { it.id }
    // Solo la primera vez: después puede haberlo visto ya la persona.
    val nuevas = if (id in salidas) emptyList() else anadidas.mapNotNull { a -> a.perdido?.let { SinJuntar(a.cosa.id, it.cantidad, it.nota) } }
    return copy(
        sinJuntar = (sinJuntar + nuevas).distinct().takeLast(MAX_SALIDAS),
        cosas = puestas + suyas.values.filter { it.id !in hay },
        salidas = (salidas - id + (id to salida)).entries.toList().takeLast(MAX_SALIDAS).associate { it.key to it.value },
    )
}

/** La cola sin lo añadido con [id]: lo que iba detrás sobre ello pasa a ser sobre las cosas en que ha quedado. */
private fun List<Escritura>.resuelve(id: String, en: Salida, enSuSitio: Escritura? = null): List<Escritura> = flatMap { e ->
    when {
        e.tema == id -> listOfNotNull(enSuSitio)
        id !in e.ids -> listOf(e)
        // Lo que ya estaba en la lista no lo puso esto, y se queda.
        e.op == Op.QUITA -> en.nuevas.map { e.copy(id = nueva(), cuerpo = e.cuerpo.con("id", JsonPrimitive(it))) }
        else -> e.ids.flatMap { if (it == id) en.ids else listOf(it) }.distinct().chunked(MAX_IDS)
            .map { e.copy(id = nueva(), cuerpo = e.cuerpo.con("ids", lista(it))) }
    }
}

/**
 * La lista de la compra. Todo se ve al momento, también sin red, y sale por la cola en orden y
 * una vez. Las que escriben vuelven después de intentar mandarlo: para lo que se ve no hay que
 * esperarlas, y cancelarlas no deshace nada.
 *
 * Si la app muere, o se pierde una respuesta, con algo añadido a medias:
 *  - sin haber empezado a salir: sigue en la cola, y aún se puede cambiar;
 *  - saliendo ([Escritura.salio]): no se sabe si llegó. Se repite tal cual con su clave, y el
 *    servidor contesta lo mismo sin hacerlo otra vez. Lo que se haga con ello va detrás;
 *  - contestado, y guardada la lista pero no la cola: lo mismo; mientras, se ve ya en la lista y no
 *    en [Lista.porMandar], por [ListaServidor.salidas];
 *  - guardada la cola: ha salido, y lo de detrás ya lleva los ids del servidor.
 * Lo demás dice cómo queda la cosa, y repetirlo da igual.
 *
 * El servidor junta lo que se añade con lo que ya hay del mismo nombre, así que el orden importa: lo
 * que se hace con una cosa de la lista va delante de todo lo añadido, y lo que se hace con algo
 * añadido, justo detrás de ello ([mas]). Al final de la cola, quitar las patatas viejas se llevaría
 * las que se acaban de apuntar. Si ya se habían juntado sin saberlo aquí, se apuntan otra vez cuando
 * se sabe: [ListaServidor.tocadas].
 */
class Compra internal constructor(private val casa: Homeserver, private val reloj: Clock) : Dato<Lista> {
    private val cola = casa.cola
    private val visto = MutableStateFlow(Estado<Lista>(null, null, cargando = true, fallo = null))

    /**
     * Con [Estado.de] a null la lista aún no ha llegado nunca, aunque haya algo por mandar. Con
     * [Fallo.ServidorAnterior], el servidor no sabe: queda la web.
     */
    override val estado: StateFlow<Estado<Lista>> = visto.asStateFlow()

    private val esperan = MutableStateFlow(0)

    /** Cuántas cosas de aquí quedan por mandar. */
    val cambios: StateFlow<Int> = esperan.asStateFlow()

    internal val lista = casa.Guardable("compra", ListaServidor.serializer(), ListaServidor::con, alCambiar = ::pinta) { baja() }

    @Volatile private var atrasada = false // lo que se ve puede no ser lo que hay en el servidor
    @Volatile private var dudosa = false // la última lista no ha valido, por [enDuda]

    /** Con algo añadido en duda, antes se sabe de ello: si no, saldría dos veces, y quitar una quitaría las dos. */
    override suspend fun refresca(): Boolean {
        if (casa.enLocal { lista.carga(); enDuda() }) casa.vaciaCola()
        dudosa = false
        if (lista.refresca()) return true
        if (!dudosa) return false
        casa.vaciaCola()
        return lista.refresca()
    }

    /** Lo guardado, sin pedir nada: para el widget. null: no hay nada que enseñar. */
    suspend fun loGuardado(): Lista? = casa.enLocal {
        lista.carga()
        visto.value.valor
    }

    // ---- Lo que hace la persona ----

    /** «leche, 2 kg de patatas y pan»: lo separa el servidor. Mientras, en [Lista.porMandar]. */
    suspend fun anade(texto: String) = anade("text", texto)

    /** Una sola cosa, tal cual: una sugerencia. */
    suspend fun anadeNombre(nombre: String) = anade("name", nombre)

    private suspend fun anade(campo: String, texto: String) {
        if (texto.isNotBlank()) cambia { pon(alta(campo, texto, hecha = false)) }
    }

    /** Tacha o destacha una [Cosa] o un [PorMandar]. [apuntada]: ya está en el disco, y aún no se ha mirado la red. */
    suspend fun marca(id: String, hecha: Boolean, apuntada: () -> Unit = {}) = cambia(apuntada) {
        val a = enCola(id)
        if (a != null && !a.salio) pon(a, a.dejaHecha(hecha))
        else (if (a != null) listOf(id) else salida(id)?.ids ?: listOf(id)).takeIf { it.isNotEmpty() }?.let { ids ->
            pon(escritura(Op.TACHA, id) {
                put("ids", lista(ids))
                put("done", hecha)
            })
        }
    }

    /** Una [Cosa] entera: sin cantidad o sin nota, se quedan vacías. Para un [PorMandar], [corrige]. */
    suspend fun cambia(id: String, nombre: String, cantidad: String?, nota: String?, seccion: String) {
        if (nombre.isBlank()) return
        cambia {
            sabe(id)
            pon(escritura(Op.CAMBIA, id) {
                put("id", id)
                put("name", nombre.trim())
                cantidad?.trim()?.ifEmpty { null }?.let { put("qty", it) }
                nota?.trim()?.ifEmpty { null }?.let { put("note", it) }
                put("section", seccion)
            })
        }
    }

    /** La persona ya sabe lo de [Lista.sinJuntar] de esa [Cosa]. */
    suspend fun entendido(cosa: String) = cambia { sabe(cosa) }

    private fun sabe(cosa: String) = lista.cambia { l -> l.copy(sinJuntar = l.sinJuntar.filter { it.cosa != cosa }) }

    /** Lo que dice un [PorMandar]. Uno rechazado se prueba otra vez. */
    suspend fun corrige(id: String, texto: String) {
        if (texto.isBlank()) return
        cambia {
            val a = enCola(id)
            // Tachado, como se ve: puede decirlo algo que va detrás, o ya la lista.
            val hecha = porMandar().find { it.id == id }?.hecha ?: a?.si("done") ?: salida(id)?.ids.orEmpty().let { ids ->
                val suyas = lista.estado.value.valor?.cosas.orEmpty().filter { it.id in ids }
                suyas.isNotEmpty() && suyas.all { it.hecha }
            }
            val nuevo = alta("text", texto, hecha)
            when {
                // Ya no se puede: se quita lo que salga de aquel y se añade este, de una vez.
                a == null || a.salio -> {
                    if (a?.motivo != null) otraVez(a)
                    pon(*fuera(id).toTypedArray(), nuevo)
                }
                a.motivo != null -> pon(nuevo.copy(tema = id))
                else -> pon(a, nuevo.copy(tema = id))
            }
        }
    }

    /** Una [Cosa] o un [PorMandar], también rechazado. No pasa al historial. */
    suspend fun quita(id: String) = cambia {
        val a = enCola(id)
        if (a != null && (!a.salio || a.motivo != null)) cola.cambia(cola.pendientes.resuelve(id, Salida())) else pon(*fuera(id).toTypedArray())
    }

    /** Uno rechazado, otra vez tal cual. */
    suspend fun reintenta(id: String) = cambia {
        enCola(id)?.takeIf { it.motivo != null }?.let(::otraVez)
    }

    /** Al final, con lo que va sobre ello. Con la misma clave: si falló cinco veces pero llegó a hacerse, no se repite. */
    private fun otraVez(a: Escritura) {
        val (suyas, demas) = cola.pendientes.partition { it.tema == a.tema || a.tema in it.ids }
        cola.cambia(demas + suyas.map { if (it.id == a.id) it.copy(motivo = null, fallos = 0) else it })
    }

    /** Pasa al historial lo que se ve tachado y lo quita. Devuelve cuánto era: [Lista.enElCarro]. */
    suspend fun termina(): Int {
        var cuantas = 0
        cambia {
            val ids = lista.estado.value.valor?.cosas.orEmpty().filter { it.hecha }.map { it.id }
            val altas = porMandar().filter { it.hecha && it.motivo == null }.map { listOf(it.id) }
            cuantas = ids.size + altas.size
            // Cada una en su sitio: lo de la lista, delante; lo añadido, cada cosa detrás de la suya.
            pon(*(listOf(ids).filter { it.isNotEmpty() } + altas).map { suyas ->
                Escritura(Op.TERMINA, buildJsonObject {
                    put("ids", lista(suyas))
                    put("day", LocalDate.ofInstant(reloj.instant(), MADRID).toString())
                }, tema = "termina ${nueva()}")
            }.toTypedArray())
        }
        return cuantas
    }

    // ---- Por dentro, con el candado de Homeserver ----

    private suspend fun cambia(apuntada: () -> Unit = {}, hace: () -> Unit) {
        val hay = withContext(NonCancellable) {
            casa.enLocal {
                if (casa.vinculo.value == null) return@enLocal false
                lista.carga()
                hace()
                pinta()
                true
            }
        }
        if (!hay) return
        apuntada()
        casa.vaciaCola()
    }

    private val salidas get() = lista.estado.value.valor?.salidas.orEmpty()
    private fun salida(id: String) = lista.estado.value.valor?.salida(id)

    private fun enCola(id: String) = cola.pendientes.find { it.op == Op.ANADE && it.tema == id }

    private fun alta(campo: String, texto: String, hecha: Boolean) = Escritura(Op.ANADE, buildJsonObject {
        put(campo, texto.trim())
        if (hecha) put("done", true)
    }, tema = nueva())

    /** Lo añadido que ha podido llegar y no se sabe: una lista de ahora puede traerlo ya. */
    private fun enDuda() = dudosas().isNotEmpty()
    private fun dudosas() = cola.pendientes.filter { it.op == Op.ANADE && it.salio && it.motivo == null && it.tema !in salidas }.map { it.tema }

    /** Dos sobre lo mismo son una: vale la última. */
    private fun escritura(op: String, id: String, cuerpo: JsonObjectBuilder.() -> Unit) = Escritura(op, buildJsonObject(cuerpo), tema = "$op $id")

    private fun fuera(id: String): List<Escritura> =
        (if (enCola(id) != null) listOf(id) else salida(id)?.nuevas ?: listOf(id)).map { escritura(Op.QUITA, it) { put("id", it) } }

    /** Antes que en la cola: si la app muere entre medias, mejor apuntar algo de más que perderlo. */
    private fun recuerda(es: List<Escritura>) {
        val dudosas = dudosas().ifEmpty { return }
        lista.cambia { l ->
            val hay = l.cosas.mapTo(HashSet()) { it.id }
            val suyas = es.flatMap { it.ids }.filter { it in hay }
            if (suyas.isEmpty()) l
            else l.copy(tocadas = (l.tocadas + dudosas.associateWith { l.tocadas[it].orEmpty() + suyas }).entries.toList().takeLast(MAX_SALIDAS).associate { it.key to it.value })
        }
    }

    private fun pon(vararg es: Escritura) {
        recuerda(es.toList())
        cola.cambia(es.fold(cola.pendientes) { l, e -> l.mas(e) })
        lista.toca(es.toList())
    }

    /** Con [e] en su sitio: ver [Compra]. */
    private fun List<Escritura>.mas(e: Escritura): List<Escritura> {
        val quedan = filter { it.tema != e.tema }
        val i = when {
            e.op == Op.ANADE -> quedan.size
            quedan.any { it.op == Op.ANADE && it.tema in e.ids } -> quedan.indexOfLast { it.tema in e.ids || it.ids.any { id -> id in e.ids } } + 1
            else -> quedan.indexOfFirst { it.op == Op.ANADE && it.motivo == null }.takeIf { it >= 0 } ?: quedan.size
        }
        return quedan.take(i) + e + quedan.drop(i)
    }

    /** En su sitio. Lo que se hubiera tachado detrás ya va dentro. */
    private fun pon(vieja: Escritura, nueva: Escritura) = cola.cambia(
        cola.pendientes.filter { !(it.op == Op.TACHA && it.ids == listOf(vieja.tema)) }.map { if (it.id == vieja.id) nueva else it },
    )

    /** Lo añadido que sigue en la cola, con lo que se ha hecho después con ello. */
    private fun porMandar(): List<PorMandar> {
        val suyas = LinkedHashMap<String, PorMandar>()
        for (e in cola.pendientes) when (e.op) {
            Op.ANADE -> if (e.motivo != null || e.tema !in salidas) {
                suyas[e.tema] = PorMandar(e.tema, e.texto("text") ?: e.texto("name").orEmpty(), e.si("done"), e.motivo)
            }
            Op.TACHA -> e.ids.forEach { id -> suyas.computeIfPresent(id) { _, p -> p.copy(hecha = e.si("done")) } }
            Op.QUITA, Op.TERMINA -> suyas.keys.removeAll(e.ids.toSet())
        }
        return suyas.values.toList()
    }

    internal fun pinta() {
        val paradas = cola.pendientes.esperanEnCompra()
        esperan.value = cola.pendientes.count { it.op.startsWith("compra/") && it.motivo == null && it.id !in paradas }
        val e = lista.estado.value
        val mias = porMandar()
        val v = e.valor ?: ListaServidor().takeIf { mias.isNotEmpty() }
        visto.value = Estado(v?.lista(mias), e.de, e.cargando, e.fallo)
    }

    private fun ListaServidor.lista(mias: List<PorMandar>): Lista {
        // El servidor solo sugiere lo que no está; lo que se acaba de añadir aún no lo sabe.
        val estan = (cosas.map { it.nombre } + mias.map { it.texto }).mapTo(HashSet()) { it.lowercase() }
        val claves = secciones.mapTo(HashSet()) { it.clave }
        val porSeccion = cosas.groupBy { if (it.seccion in claves) it.seccion else secciones.lastOrNull()?.clave.orEmpty() }
        return Lista(
            secciones.map { SeccionCompra(it.clave, it.nombre, porSeccion[it.clave].orEmpty()) },
            seAcaba.filter { it.nombre.lowercase() !in estan },
            deSiempre.filter { it.nombre.lowercase() !in estan },
            mias,
            sinJuntar.filter { s -> cosas.any { it.id == s.cosa } },
        )
    }

    // ---- Para la cola, en Homeserver ----

    private suspend fun baja(): ListaServidor {
        val r = entiende(ListaServidor.serializer(), casa.pideNueva("compra/list.get"))
        return casa.enLocal {
            if (enDuda()) {
                dudosa = true
                atrasada = true
                throw Averia(Fallo.ServidorCaido)
            }
            val l = lista.estado.value.valor ?: ListaServidor()
            r.copy(salidas = l.salidas, sinJuntar = l.sinJuntar, tocadas = l.tocadas)
        }
    }

    /** [e], y si era algo añadido, con lo que ha contestado el servidor. */
    internal fun contestada(e: Escritura, respuesta: String): Escritura {
        if (e.op != Op.ANADE) return e
        try {
            val r = entiende(JsonObject.serializer(), respuesta)
            return e.copy(cuerpo = e.cuerpo.con("added", r["added"] ?: JsonArray(emptyList()))).also { it.anadidas }
        } catch (a: Averia) {
            throw Averia(a.fallo, 500, a.codigo) // como un 500: que no pare a todo lo demás para siempre
        }
    }

    /** [e], tal como salió; [hecha], la de [contestada]. */
    internal fun anadida(e: Escritura, hecha: Escritura) {
        val vacia = lista.estado.value.valor == null
        val l = lista.estado.value.valor ?: ListaServidor()
        val idas = l.seFueron(e.tema, hecha.anadidas.orEmpty())
        val en = l.con(hecha).salidas.getValue(e.tema)
        val quedan = cola.pendientes.resuelve(e.tema, en, if (idas.isEmpty()) null else otraVez(e, hecha, idas))
        lista.toca(listOf(hecha) + quedan)
        cola.sale(hecha, hecha = true, quedan)
        pinta()
        // La respuesta de una repetida puede ser de hace horas.
        if (vacia || e.salio) atrasada = true
    }

    /** [idas], para apuntarlas de nuevo: tal como se escribió o, si lo demás sí ha quedado, solo ellas. */
    private fun otraVez(e: Escritura, hecha: Escritura, idas: List<Anadida>): Escritura {
        val cuerpo = if (idas.size == hecha.anadidas.orEmpty().size) e.cuerpo else buildJsonObject {
            // Junta ya con lo que había, la cantidad puede ser de más: mejor que no saber que faltaba.
            put("text", idas.distinctBy { it.cosa.id }.joinToString("\n") { a ->
                val cuanto = if (a.como == "merged") a.cosa.cantidad else a.perdido?.cantidad
                a.cosa.nombre + cuanto?.let { ": $it" }.orEmpty() + a.perdido?.nota?.let { " ($it)" }.orEmpty()
            })
            if (e.si("done")) put("done", true)
        }
        return Escritura(Op.ANADE, cuerpo, tema = otra(e.tema))
    }

    /** No llegó a salir: lo que se hizo mientras se intentaba va dentro. */
    internal fun noSalio(e: Escritura) {
        val a = enCola(e.tema) ?: return
        val suyas = cola.pendientes.filter { a.tema in it.ids }
        val libre = a.copy(salio = false, desde = null)
        if (suyas.any { it.op == Op.QUITA }) cola.cambia(cola.pendientes.resuelve(a.tema, Salida()))
        else pon(a, libre.dejaHecha(suyas.lastOrNull { it.op == Op.TACHA }?.si("done") ?: a.si("done")))
        pinta()
    }

    /** true: es algo añadido, y se queda aquí con su motivo. Lo demás se tira, y hay que ver cómo está la lista. */
    internal fun rechazada(e: Escritura, a: Averia): Boolean {
        if (e.op.startsWith("compra/")) atrasada = true
        if (e.op != Op.ANADE) return false
        enCola(e.tema)?.let { aparca(it, a.fallo.texto, pudoLlegar = !a.definitiva) }
        pinta()
        return true
    }

    /**
     * [a], a la vista con su [motivo]. Si [pudoLlegar] (cinco 500), con la clave y el cuerpo que tenía, y
     * tacharlo sigue detrás; si no, lo que se mande después es otra cosa.
     */
    private fun aparca(a: Escritura, motivo: String, pudoLlegar: Boolean) {
        val suyas = cola.pendientes.filter { a.tema in it.ids }
        val tacha = suyas.lastOrNull { it.op == Op.TACHA }
        val queda = when {
            suyas.any { it.op == Op.QUITA } -> emptyList()
            pudoLlegar -> listOfNotNull(a.copy(motivo = motivo), tacha)
            else -> listOf(a.dejaHecha(tacha?.si("done") ?: a.si("done")).copy(id = nueva(), motivo = motivo, salio = false, desde = null))
        }
        cola.cambia(cola.pendientes.resuelve(a.tema, Salida()) + queda)
    }

    /** Lo añadido hace tanto que el servidor ya no sabe si lo hizo: repetirlo solo podría hacerlo dos veces. true: había. */
    internal fun caducan(): Boolean {
        val viejas = cola.pendientes.filter { it.op == Op.ANADE && it.motivo == null && it.salio && casa.reloj.millis() - (it.desde ?: return@filter false) > CADUCA }
        viejas.forEach { aparca(it, EN_DUDA, pudoLlegar = false) }
        if (viejas.isNotEmpty()) pinta()
        return viejas.isNotEmpty()
    }

    /**
     * Un 404 es que este servidor no tiene la operación. En las que van sobre una cosa puede ser
     * que ya no esté: se sabe pidiendo la lista.
     */
    internal suspend fun noLaConoce(e: Escritura, a: Averia): Boolean = when {
        !e.op.startsWith("compra/") || a.estado != 404 || !a.definitiva -> false
        e.op == Op.CAMBIA || e.op == Op.QUITA -> intenta { casa.pideNueva("compra/list.get") }.isFailure
        else -> true
    }

    internal suspend fun ponAlDia() {
        if (!atrasada) return
        atrasada = false
        lista.pide()
    }
}
