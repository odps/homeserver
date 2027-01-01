package io.github.odps.homeserver.nucleo

import java.time.Instant
import java.util.concurrent.ConcurrentHashMap
import kotlinx.coroutines.NonCancellable
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.withContext
import kotlinx.serialization.KSerializer
import kotlinx.serialization.Serializable
import kotlinx.serialization.builtins.ListSerializer
import kotlinx.serialization.builtins.serializer

/** «Tu cuenta no tiene esta app». Uno que no es nuestro no es definitivo: es de algo de en medio, un wifi o el túnel. */
private fun sinPermiso(a: Averia) = a.estado == 403 && a.definitiva && a.codigo == "forbidden"

@Serializable
internal class Asentado<T>(
    val de: Long,
    val valor: T,
    val clave: String = "",
    /** Las escrituras que ya están dentro y aún pueden seguir en la cola, con el id que les dio el servidor. */
    val puestas: Map<String, String> = emptyMap(),
)

/**
 * Lo último que dijo el servidor, y encima lo pendiente. [clave]: cuál es, en una [Familia].
 * Todo menos lo `suspend`, con el candado de Homeserver.
 */
class Lectura<T : Any> internal constructor(
    private val app: AppConCola,
    internal val clave: String,
    forma: KSerializer<T>,
    /** Dónde se guarda. true: hace falta un sitio, aunque haya que quitárselo a otra. */
    private val fichero: (Boolean) -> String?,
    private val aplica: ((T, Escritura) -> T)?,
    private val vacio: T?,
    private val alMirar: () -> Unit,
    private val baja: suspend () -> T,
) : Dato<T> {
    internal enum class Sale { BIEN, MAL, EN_DUDA }

    private val casa = app.casa
    private val forma = Asentado.serializer(forma)
    private val visto = MutableStateFlow(Estado<T>(null, null, cargando = true, fallo = null))

    /** Con [Estado.de] a null no ha llegado nunca, aunque se vea algo por mandar. */
    override val estado: StateFlow<Estado<T>> = visto.asStateFlow()

    private val turno = Turno()
    private var leida = false
    private var fondo: Asentado<T>? = null
    private var etag: String? = null // de lo que hay en [fondo] tal cual. No va al disco: una versión nueva puede leer más campos
    private var ocultas = emptySet<String>() // altas en duda al leer: pueden venir ya en [fondo]
    private var ultima = Sale.MAL

    /** Se está mirando: se vuelve a pedir después de escribir. */
    @Volatile internal var mirada = false

    override suspend fun refresca(): Boolean {
        alMirar()
        mirada = true
        if (esProvisional(clave)) return casa.enLocal { carga() }.let { false } // el servidor no la conoce
        // Con un alta en duda no se puede leer: antes se repite, y se sabe.
        if (casa.enLocal { app.enDuda() }) casa.vaciaCola()
        var r = turno.toma { acabaOtro -> if (acabaOtro) ultima else pideYa() }
        if (r == Sale.EN_DUDA) {
            casa.vaciaCola()
            r = pide()
        }
        if (r == Sale.EN_DUDA) casa.enLocal { visto.value = visto.value.copy(fallo = Fallo.ServidorCaido) }
        if (r == Sale.BIEN) casa.vaciaCola() // hay red
        return r == Sale.BIEN
    }

    /** Lo guardado, sin pedir nada. */
    suspend fun loGuardado(): T? = casa.enLocal {
        carga()
        visto.value.valor
    }

    /** Sin esperar a la cola. */
    internal suspend fun pide(): Sale = turno.toma { pideYa() }

    private suspend fun pideYa(): Sale {
        ultima = Sale.MAL
        try {
            var sello = 0L
            val v = casa.enLocal {
                carga()
                visto.value = visto.value.copy(cargando = true)
                sello = casa.cola.sello()
                casa.vinculo.value
            } ?: throw desvinculado()
            val pregunta = SiHaCambiado(etag)
            val nuevo = try {
                withContext(pregunta + casa.paciencia()) { baja() }
            } catch (a: Averia) {
                if (a.estado == 304) null else throw a
            }
            ultima = casa.enLocal {
                // Se ha podido desvincular mientras tanto: no se guarda nada de esa cuenta.
                if (casa.vinculo.value != v) throw desvinculado()
                if (aplica != null && app.enDuda()) return@enLocal Sale.EN_DUDA
                if (nuevo == null) {
                    // No ha cambiado: es de ahora.
                    fondo = fondo?.let { Asentado(casa.reloj.millis(), it.valor, clave, it.puestas) } ?: throw Averia(Fallo.ServidorCaido)
                } else {
                    // Se pidió antes de que salieran: puede no traerlas.
                    val suyas = app.hechasDesde(sello)
                    fondo = Asentado(casa.reloj.millis(), if (aplica == null) nuevo else suyas.fold(nuevo, aplica), clave)
                    etag = pregunta.nuevo.takeIf { pregunta.peticiones.get() == 1 && suyas.isEmpty() }
                    ocultas = app.mias().filter { it.papel == Papel.CREA && it.salio && esProvisional(it.cosa!!) }.mapTo(HashSet()) { it.id }
                }
                visto.value = visto.value.copy(fallo = null)
                pinta()
                guarda()
                Sale.BIEN
            }
        } catch (a: Averia) {
            casa.enLocal {
                if (a.fallo == Fallo.NoEsta) vacia()
                if (sinPermiso(a)) app.yaNoLaTiene()
                visto.value = visto.value.copy(fallo = casa.porDecir(a, visto.value.de))
            }
            if (sinPermiso(a)) casa.ficheros.quita { it.startsWith("${app.nombre}/") }
        } finally {
            withContext(NonCancellable) { casa.enLocal { visto.value = visto.value.copy(cargando = false) } }
        }
        return ultima
    }

    internal fun carga() {
        if (leida) return
        leida = true
        fondo = fichero(false)?.let(casa.almacen::lee)?.let { runCatching { json.decodeFromString(forma, it.decodeToString()) }.getOrNull() }
            ?.takeIf { it.clave == clave }
        app.cuenta()
        pinta()
    }

    internal fun pinta() {
        if (!leida) return
        val f = fondo
        val sobre = f?.valor ?: vacio.takeIf { aplica != null && app.mias().any { it.motivo == null } }
        val puestas = f?.puestas.orEmpty() + ocultas.associateWith { "" }
        visto.value = visto.value.copy(
            valor = if (aplica == null || sobre == null) sobre else app.encima(sobre, puestas, aplica),
            de = f?.let { Instant.ofEpochMilli(it.de) },
        )
    }

    /** [e] ya está hecha. [id]: el que le ha dado el servidor, si se creaba algo. */
    internal fun asienta(e: Escritura, id: String) {
        val como = aplica ?: return
        carga()
        val f = fondo ?: return
        if (e.id in f.puestas) return
        val valor = como(f.valor, e)
        etag = null
        val vivas = app.mias().mapTo(HashSet()) { it.id }
        fondo = Asentado(f.de, valor, clave, f.puestas.filterKeys { it in vivas } + (e.id to id))
        if (valor != f.valor) guarda()
    }

    private fun guarda() {
        val f = fondo ?: return
        // Sin sitio en el disco se sigue viendo; solo falta para la próxima vez.
        siSePuede { fichero(true)?.let { casa.almacen.guarda(it, json.encodeToString(forma, f).toByteArray()) } }
    }

    /** Sin lo que dijo el servidor, tampoco en el disco. */
    internal fun vacia() {
        leida = true
        fondo = null
        etag = null
        fichero(false)?.let { siSePuede { casa.almacen.guarda(it, ByteArray(0)) } }
        pinta()
    }

    /** Se ha borrado: quien aún la tenga delante lo ve. */
    internal fun yaNoEsta() {
        vacia()
        visto.value = visto.value.copy(fallo = Fallo.NoEsta)
    }

    internal fun olvida(porPedir: Boolean) {
        leida = true
        mirada = false
        fondo = null
        etag = null
        ocultas = emptySet()
        visto.value = Estado(null, null, cargando = porPedir, fallo = null)
    }
}

/** Varias lecturas iguales, cada una con su clave. En el disco, las últimas que se han usado. */
class Familia<T : Any> internal constructor(
    private val app: AppConCola,
    private val fichero: String,
    private val forma: KSerializer<T>,
    private val tope: Int,
    private val aplica: ((T, Escritura) -> T)?,
    private val vacio: (String) -> T?,
    private val baja: suspend (String) -> T,
) {
    private val vivas = ConcurrentHashMap<String, Lectura<T>>()
    private val casa = app.casa

    // Qué clave hay en cada hueco del disco, de la que hace más que no se usa a la última.
    private var huecos: LinkedHashMap<String, Int>? = null
    private val formaHuecos = ListSerializer(String.serializer())

    operator fun get(clave: String): Lectura<T> = vivas.getOrPut(clave) {
        Lectura(app, clave, forma, { sitio(clave, it) }, aplica, vacio(clave), { vivas.forEach { (k, l) -> if (k != clave) l.mirada = false } }) { baja(clave) }
    }

    /** Las que están en el móvil. */
    suspend fun guardadas(): Set<String> = casa.enLocal { indice().keys.toSet() }

    /** Fuera del disco: ya no hacen falta. */
    suspend fun quita(claves: Collection<String>) = casa.enLocal {
        val i = indice()
        claves.forEach { c -> i.remove(c)?.let { n -> siSePuede { casa.almacen.guarda("$fichero-$n", ByteArray(0)) } } }
        apunta(i)
    }

    /** Ya no existen: fuera del disco y de la memoria. */
    suspend fun borra(claves: Collection<String>) {
        if (claves.isEmpty()) return
        casa.enLocal { claves.forEach { vivas[it]?.yaNoEsta() } }
        quita(claves)
    }

    private fun indice(): LinkedHashMap<String, Int> = huecos ?: LinkedHashMap<String, Int>().also { m ->
        huecos = m
        casa.almacen.lee(fichero)?.let { runCatching { json.decodeFromString(formaHuecos, it.decodeToString()) }.getOrNull() }.orEmpty()
            .forEach { s -> s.substringBefore(' ').toIntOrNull()?.let { m[s.substringAfter(' ')] = it } }
    }

    private fun apunta(i: Map<String, Int>) =
        siSePuede { casa.almacen.guarda(fichero, json.encodeToString(formaHuecos, i.map { "${it.value} ${it.key}" }).toByteArray()) }

    private fun sitio(clave: String, paraEscribir: Boolean): String? {
        val i = indice()
        if (paraEscribir) {
            if (i.keys.lastOrNull() != clave) {
                val hueco = i.remove(clave) ?: (0 until tope).firstOrNull { it !in i.values } ?: i.remove(i.keys.first())!!
                i[clave] = hueco
                apunta(i)
            }
        }
        return i[clave]?.let { "$fichero-$it" }
    }

    internal fun todas(cargadas: Boolean): List<Lectura<T>> {
        if (!cargadas && aplica != null) indice().keys.forEach { get(it) }
        return vivas.values.toList()
    }

    internal fun vacia() {
        vivas.values.forEach { it.vacia() }
        indice().values.forEach { n -> siSePuede { casa.almacen.guarda("$fichero-$n", ByteArray(0)) } }
        huecos = LinkedHashMap()
        apunta(emptyMap())
    }

    internal fun olvida() {
        huecos = LinkedHashMap()
    }
}
