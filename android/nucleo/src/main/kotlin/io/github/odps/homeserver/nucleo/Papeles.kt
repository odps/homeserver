package io.github.odps.homeserver.nucleo

import java.text.Normalizer
import java.time.DateTimeException
import java.time.LocalDate
import java.time.ZoneId
import java.time.temporal.ChronoUnit
import java.util.UUID
import kotlinx.coroutines.NonCancellable
import kotlinx.coroutines.withContext
import kotlinx.serialization.KSerializer
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.SerializationException
import kotlinx.serialization.descriptors.PrimitiveKind
import kotlinx.serialization.descriptors.PrimitiveSerialDescriptor
import kotlinx.serialization.encoding.Decoder
import kotlinx.serialization.encoding.Encoder
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonObjectBuilder
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.decodeFromJsonElement
import kotlinx.serialization.json.put

private const val ALTA = "doc.create"
private const val RENUEVA = "doc.renew"
private const val SUBE = "file.add"
private const val FICHAS = 60
private const val BORRADOR = "papeles-borrador"
private const val BORRADORES = 5 // a la vez: cada uno puede llevar 40 MB de fotos
private const val DURA_BORRADOR = 7 * 24 * 3600_000L

/** Donde se cuenta lo que falta: el servidor y la Agenda usan esta hora. */
val ZonaPapeles: ZoneId = ZoneId.of("Europe/Madrid")

private object DiaPapeles : KSerializer<LocalDate> {
    override val descriptor = PrimitiveSerialDescriptor("DiaPapeles", PrimitiveKind.STRING)
    override fun serialize(encoder: Encoder, value: LocalDate) = encoder.encodeString(value.toString())
    override fun deserialize(decoder: Decoder): LocalDate =
        try {
            LocalDate.parse(decoder.decodeString())
        } catch (_: DateTimeException) {
            throw SerializationException("fecha que no se entiende")
        }
}

/** Un documento: la fila de la lista, o la ficha con todo. El número no está: [Papeles.numero]. */
@Serializable
data class PapelesDoc(
    val id: String,
    val rev: Long = 0,
    @SerialName("type") val tipo: String = "otro",
    @SerialName("title") val titulo: String = "",
    @SerialName("holder") val titular: String? = null,
    @SerialName("issuer") val emisor: String? = null,
    @SerialName("expires") @Serializable(DiaPapeles::class) val caduca: LocalDate? = null,
    /** La que tendría al renovarlo, si se renueva cada cierto tiempo. */
    @SerialName("next_expires") @Serializable(DiaPapeles::class) val siguiente: LocalDate? = null,
    @SerialName("file_count") val enElServidor: Int = 0,

    // Lo que sigue, solo en la ficha.

    @SerialName("issued") @Serializable(DiaPapeles::class) val emitido: LocalDate? = null,
    @SerialName("months") val meses: Int = 0,
    @SerialName("alerts") val avisos: List<Int> = emptyList(),
    @SerialName("amount_cents") val centimos: Long? = null,
    @SerialName("notes") val notas: String? = null,
    @SerialName("has_number") val tieneNumero: Boolean = false,
    @SerialName("files") val ficheros: List<PapelesFichero> = emptyList(),
) {
    /** También los que están por subir. */
    val cuantos get() = enElServidor + ficheros.count { it.porSubir }

    /** Una ficha que se abrió hace tiempo, con lo que ya trae de nuevo su [fila]. */
    fun conFila(fila: PapelesDoc?): PapelesDoc = if (fila == null || fila.rev <= rev) this else copy(
        rev = fila.rev, tipo = fila.tipo, titulo = fila.titulo, titular = fila.titular, emisor = fila.emisor, caduca = fila.caduca, siguiente = fila.siguiente,
    )
}

@Serializable
data class PapelesFichero(
    val id: String,
    @SerialName("name") val nombre: String,
    @SerialName("kind") val clase: String,
    @SerialName("size") val bytes: Long = 0,
    @SerialName("thumb") val mini: Boolean = false,
    @SerialName("width") val ancho: Int = 0,
    @SerialName("height") val alto: Int = 0,
    /** Aún está solo en el móvil. */
    val porSubir: Boolean = false,
) {
    val esPdf get() = clase == "pdf"
    /** Ancho entre alto, para guardarle el sitio a una foto antes de que llegue. null: no se sabe. */
    val proporcion: Float? get() = if (ancho > 0 && alto > 0) ancho.toFloat() / alto else null
}

@Serializable
data class PapelesTipo(@SerialName("key") val clave: String, @SerialName("label") val nombre: String, @SerialName("alerts") val avisos: List<Int> = emptyList())

@Serializable
data class PapelesLista(
    val docs: List<PapelesDoc> = emptyList(),
    /** En su orden. */
    @SerialName("types") val tipos: List<PapelesTipo> = emptyList(),
    /** Desde cuántos días antes se dice que caduca pronto. */
    @SerialName("soon_days") val pronto: Int = 90,
)

@Serializable
private class SobrePapeles(val doc: PapelesDoc)

@Serializable
private class NumeroPapeles(val number: String = "")

/** Lo que se escribe al añadir uno. */
data class PapelesNuevo(
    val tipo: String, val titulo: String, val titular: String? = null, val numero: String? = null, val caduca: LocalDate? = null, val meses: Int? = null,
) {
    // Lleva el número: que no acabe en un log.
    override fun toString() = "PapelesNuevo"
}

// El primero se llama como en la versión que solo guardaba uno: lo que dejó se sigue leyendo.
private val huecos = List(BORRADORES) { if (it == 0) BORRADOR else "$BORRADOR-${'a' + it}" }

/** Uno a medio añadir. [para]: el documento al que se le ponen los ficheros, o vacío si es nuevo. */
class PapelesBorrador(val para: String, val datos: List<String>, val ficheros: List<Subida>)

@Serializable
private class BorradorGuardado(val para: String, val datos: List<String>, val ficheros: List<PorSubir>, val de: Long)

/**
 * Contrato: `api/fixtures/papeles/`. Lo leído se guarda, menos el número y los ficheros, que solo
 * se ven con conexión y no pasan por el disco. Lo que se añade espera cifrado hasta que sube.
 */
class Papeles internal constructor(casa: Homeserver) : AppConCola(casa, "papeles", sonda = "doc.list") {
    val lista = lectura("lista", PapelesLista.serializer(), ::con, vacio = PapelesLista()) { pide("doc.list", PapelesLista.serializer()) }

    /** Las que se han abierto. Sin abrir, solo trae lo que esté por mandar. */
    val fichas = familia("ficha", PapelesDoc.serializer(), FICHAS, ::con, vacio = { PapelesDoc(it) }) { id ->
        pide("doc.get", SobrePapeles.serializer(), deUna = true) { put("id", id) }.doc
    }

    /**
     * Uno nuevo, con sus fotos y sus PDF. Bien: está entero en la cola, aunque la app muera ahora
     * mismo. Mal: no se ha guardado nada. Luego hay que mandarlo, con [Homeserver.vaciaCola].
     */
    suspend fun anade(n: PapelesNuevo, ficheros: List<Subida> = emptyList()): Result<Unit> = apunta(provisional(), n, ficheros)

    /** Más ficheros para uno que ya está. Lo demás, como [anade]. */
    suspend fun sube(doc: String, ficheros: List<Subida>): Result<Unit> = apunta(doc, null, ficheros)

    /**
     * Lo que está a medio añadir, cifrado: con la cámara delante, Android puede cerrar la app. Uno por documento, y
     * [anade] y [sube] quitan el suyo. Si ya hay [BORRADORES], se va el que lleva más sin tocarse. [ya]: cuántos de sus
     * ficheros, desde el primero, están guardados de antes.
     */
    suspend fun guardaBorrador(b: PapelesBorrador, ya: Int = 0) = casa.enLocal {
        if (casa.vinculo.value == null) return@enLocal
        quitaViejos()
        val hay = borradores()
        val suyo = hay.entries.find { deAhora(it.value.para) == deAhora(b.para) }
        val en = suyo?.key ?: huecos.find { it !in hay } ?: hay.minBy { it.value.de }.key.also(::quitaBorrador)
        val antes = suyo?.value?.ficheros.orEmpty()
        val estan = if (antes.size < ya) 0 else ya // le tocó irse: otra vez todos
        var bien = false
        siSePuede {
            val sitios = b.ficheros.mapIndexed { i, f -> PorSubir("$en-$i", f.nombre, f.tipo) }
            sitios.drop(estan).forEachIndexed { i, s -> casa.almacen.guarda(s.en, b.ficheros[estan + i].datos) }
            casa.almacen.guarda(en, json.encodeToString(BorradorGuardado.serializer(), BorradorGuardado(b.para, b.datos, sitios, casa.reloj.millis())).toByteArray())
            antes.drop(sitios.size).forEach { casa.almacen.guarda(it.en, ByteArray(0)) }
            bien = true
        }
        if (!bien) quitaBorrador(en) // sin sitio: mejor nada que fotos cambiadas
    }

    /** El que se quedó a medias de ese documento, o el del nuevo. Pasada una semana, se borran. */
    suspend fun borrador(para: String = ""): PapelesBorrador? = casa.enLocal {
        quitaViejos()
        val b = borradores().values.find { deAhora(it.para) == deAhora(para) } ?: return@enLocal null
        PapelesBorrador(deAhora(para), b.datos, b.ficheros.mapNotNull { f -> casa.almacen.lee(f.en)?.let { Subida(f.nombre, f.tipo, it) } })
    }

    suspend fun olvidaBorrador(para: String = "") = casa.enLocal { quitaElDe(para) }

    /** Los que hay, por el nombre con el que están en el disco. */
    private fun borradores(): Map<String, BorradorGuardado> = huecos.mapNotNull { en ->
        casa.almacen.lee(en)?.let { runCatching { json.decodeFromString(BorradorGuardado.serializer(), it.decodeToString()) }.getOrNull() }?.let { en to it }
    }.toMap()

    private fun quitaViejos() = borradores().forEach { (en, b) -> if (casa.reloj.millis() - b.de > DURA_BORRADOR) quitaBorrador(en) }

    private fun quitaElDe(para: String) = borradores().forEach { (en, b) -> if (deAhora(b.para) == deAhora(para)) quitaBorrador(en) }

    private fun quitaBorrador(en: String) {
        val b = borradores()[en] ?: return
        siSePuede { (listOf(en) + b.ficheros.map { it.en }).forEach { casa.almacen.guarda(it, ByteArray(0)) } }
    }

    /** [hasta]: la fecha final, así que repetirlo da lo mismo. [visto]: la que se veía al ponerla; si al salir hay otra, decide la persona. */
    suspend fun renueva(id: String, hasta: LocalDate, visto: LocalDate?) {
        escribe(RENUEVA, id, Papel.CAMBIA, junta = "") {
            put("id", id)
            put("expires", hasta.toString())
            put("_visto", visto?.toString().orEmpty())
        }
    }

    /** `doc.renew` no lleva `if_rev`: se mira justo antes, que sin red puede haber pasado una semana. */
    override suspend fun manda(e: Escritura, alSalir: () -> Unit): JsonObject {
        val visto = e.texto("_visto")
        if (e.op.endsWith("/$RENUEVA") && visto != null) {
            val hay = pide("doc.get", SobrePapeles.serializer(), deUna = true) { put("id", e.cosa) }.doc.caduca
            // La que se quiere poner: ya llegó, y se perdió la respuesta.
            if (hay?.toString().orEmpty() !in listOf(visto, e.texto("expires"))) throw Averia(
                Fallo.Rechazado("Se ha cambiado en otro sitio mientras tanto."), codigo = "conflict", definitiva = true,
                actual = buildJsonObject { put("expires", hay?.toString().orEmpty()) },
            )
        }
        return super.manda(e, alSalir)
    }

    /** Lo que hay ahora en un documento que se ha cambiado en otro sitio, y lo que se quería poner. null: no va de eso. */
    fun choqueDe(r: Rechazada): Pair<LocalDate?, LocalDate>? =
        if (r.op != RENUEVA || r.codigo != "conflict") null
        else r.actual?.texto("expires").orEmpty().ifEmpty { null }?.let(LocalDate::parse) to LocalDate.parse(r.cuerpo.texto("expires"))

    /** Gana la de aquí. Si vuelve a cambiar antes de que salga, se pregunta otra vez. */
    suspend fun laMia(r: Rechazada) = reintenta(r.clave) { put("_visto", r.actual?.texto("expires").orEmpty()) }

    /** Lo que se quiso añadir y el servidor no ha querido, para corregirlo con [corrige]. */
    fun nuevoDe(r: Rechazada): PapelesNuevo? = if (r.op != ALTA) null else with(r.cuerpo) {
        PapelesNuevo(texto("type").orEmpty(), texto("title").orEmpty(), texto("holder"), texto("number"), texto("expires")?.let(LocalDate::parse), texto("months")?.toInt())
    }

    suspend fun corrige(clave: String, n: PapelesNuevo) = reintenta(clave) { pon(n) }

    /** Se pide cada vez y no se guarda. El de uno que aún no ha salido está en la cola. */
    suspend fun numero(id: String): Result<String> = intenta {
        val suyo = idDeAhora(id)
        val alta = casa.enLocal { mias().find { it.papel == Papel.CREA && it.cosa == suyo } }
        if (alta != null) alta.texto("number").orEmpty()
        else pide("doc.number", NumeroPapeles.serializer(), deUna = true) { put("id", suyo) }.number
    }

    /** Una imagen o un PDF, en memoria. [mini]: su miniatura, si la tiene. */
    suspend fun contenido(f: PapelesFichero, mini: Boolean = false): Result<ByteArray> {
        val aqui = casa.enLocal { mias().find { it.op.endsWith("/$SUBE") && it.texto("id") == f.id }?.adjunto?.let { casa.almacen.lee(it.en) } }
        return if (aqui != null) Result.success(aqui) else casa.ficheros.enMemoria("papeles/file/${if (mini) "thumb" else "full"}/${f.id}")
    }

    /** Se ha borrado en otro sitio: no hay a qué renovarle la fecha ni dónde poner la foto. */
    override fun alRechazar(e: Escritura, r: Rechazada): TrasElNo =
        if (r.codigo == "not_found") TrasElNo.Queda("Ese documento ya no está: se habrá borrado en otro sitio.") else super.alRechazar(e, r)

    /**
     * Como [crea] y [escribe], pero todo en una sola escritura de la cola y sin esperar a la red: si no,
     * la tercera foto no estaría en ningún sitio hasta que hubieran subido las otras dos.
     */
    private suspend fun apunta(doc: String, alta: PapelesNuevo?, ficheros: List<Subida>): Result<Unit> = intenta {
        withContext(NonCancellable) {
            repeat(2) {
                val cosa = idDeAhora(doc)
                val bien = casa.enLocal {
                    casa.vinculo.value ?: throw desvinculado()
                    // Acaba de recibir su id: otra vez, con él.
                    if (alta == null && esProvisional(cosa) && mias().none { it.papel == Papel.CREA && it.cosa == cosa }) return@enLocal false
                    val nuevas = listOfNotNull(alta?.let { n -> una(ALTA, cosa, Papel.CREA) { pon(n) } }) + guarda(ficheros).map { a ->
                        una(SUBE, cosa) {
                            put("doc_id", cosa)
                            put("id", UUID.randomUUID().toString())
                        }.copy(adjunto = a)
                    }
                    casa.cola.cambia(casa.cola.pendientes + nuevas)
                    // Aquí mismo: si la app muere luego, no vuelve a salir como si estuviera por guardar.
                    quitaElDe(if (alta != null) "" else cosa)
                    pinta()
                    true
                }
                if (bien) return@withContext
            }
            throw Averia(Fallo.NoEsta)
        }
    }

    private fun una(op: String, cosa: String, papel: Papel = Papel.HACE, cuerpo: JsonObjectBuilder.() -> Unit) =
        UUID.randomUUID().toString().let { Escritura("$nombre/$op", buildJsonObject(cuerpo), tema = it, id = it, cosa = cosa, papel = papel) }

    /** Todos o ninguno, cada uno en un hueco libre. */
    private fun guarda(ficheros: List<Subida>): List<PorSubir> {
        val usados = casa.cola.pendientes.mapNotNullTo(HashSet()) { it.adjunto?.en }
        val huecos = generateSequence(0) { it + 1 }.map { "$nombre-sube-$it" }.filter { it !in usados }.iterator()
        val puestos = ArrayList<PorSubir>()
        try {
            ficheros.forEach { f ->
                val p = PorSubir(huecos.next(), f.nombre, f.tipo).also { puestos += it }
                enDisco { casa.almacen.guarda(p.en, f.datos) }
            }
        } catch (a: Averia) {
            puestos.forEach { siSePuede { casa.almacen.guarda(it.en, ByteArray(0)) } }
            throw a
        }
        return puestos
    }

    private fun JsonObjectBuilder.pon(n: PapelesNuevo) {
        put("type", n.tipo)
        put("title", n.titulo)
        put("holder", n.titular)
        put("number", n.numero)
        put("expires", n.caduca?.toString())
        put("months", n.meses)
    }

    // ---- Con lo pendiente encima ----

    private fun con(l: PapelesLista, e: Escritura): PapelesLista {
        val hecho = e.doc()
        val id = hecho?.id ?: e.cosa!!
        return when {
            l.docs.any { it.id == id } -> l.copy(docs = l.docs.map { con(it, e) })
            hecho != null -> l.copy(docs = l.docs + hecho)
            e.op.endsWith("/$ALTA") -> l.copy(docs = l.docs + con(PapelesDoc(id), e))
            else -> l
        }
    }

    private fun con(d: PapelesDoc, e: Escritura): PapelesDoc {
        // Repetir algo contesta lo de entonces: lo de antes no pisa lo de ahora.
        e.doc()?.let { return if (it.id == d.id && it.rev >= d.rev) it else d }
        if (e.cosa != d.id) return d
        return when (e.op.substringAfter('/')) {
            ALTA -> d.copy(
                tipo = e.texto("type")!!, titulo = e.texto("title")!!, titular = e.texto("holder"), caduca = e.dia(), meses = e.texto("months")?.toInt() ?: 0,
                tieneNumero = !e.texto("number").isNullOrEmpty(),
            )
            RENUEVA -> d.copy(caduca = e.dia(), siguiente = null)
            SUBE -> e.texto("id")!!.let { id ->
                val a = e.adjunto
                if (a == null || d.ficheros.any { it.id == id }) d
                else d.copy(ficheros = d.ficheros + PapelesFichero(id, a.nombre, if (a.tipo == "application/pdf") "pdf" else "image", mini = true, porSubir = true))
            }
            else -> d
        }
    }

    private fun Escritura.dia() = texto("expires")?.let(LocalDate::parse)

    private fun Escritura.doc(): PapelesDoc? = respuesta?.get("doc")?.let { runCatching { json.decodeFromJsonElement(PapelesDoc.serializer(), it) }.getOrNull() }
}

// ---- Lo que se dice de ellos: lo cuenta el móvil, para que siga bien sin red al pasar la medianoche ----

enum class PapelesEstado { CADUCADO, PRONTO, VIGENTE, SIN_CADUCIDAD }

/** Los días que le quedan: negativos si ya ha caducado, null si no caduca. */
fun PapelesDoc.faltan(hoy: LocalDate): Long? = caduca?.let { ChronoUnit.DAYS.between(hoy, it) }

fun PapelesDoc.estado(hoy: LocalDate, pronto: Int): PapelesEstado {
    val dias = faltan(hoy) ?: return PapelesEstado.SIN_CADUCIDAD
    return if (dias < 0) PapelesEstado.CADUCADO else if (dias <= pronto) PapelesEstado.PRONTO else PapelesEstado.VIGENTE
}

private val porCaducidad = compareBy<PapelesDoc, LocalDate?>(nullsLast()) { it.caduca }.thenBy { llano(it.titulo) }

/** Los que están en [estado], primero lo que caduca antes. */
fun PapelesLista.en(estado: PapelesEstado, hoy: LocalDate): List<PapelesDoc> = docs.filter { it.estado(hoy, pronto) == estado }.sortedWith(porCaducidad)

/** Lo que pide hacer algo: lo que caduca pronto, por fecha, y luego lo caducado, empezando por lo último. */
fun PapelesLista.pendientes(hoy: LocalDate): List<PapelesDoc> = en(PapelesEstado.PRONTO, hoy) + en(PapelesEstado.CADUCADO, hoy).reversed()

/** El de una clave. De un tipo que no se conoce, «Otro». */
fun PapelesLista.tipo(clave: String): PapelesTipo = tipos.find { it.clave == clave } ?: tipos.find { it.clave == "otro" } ?: PapelesTipo("otro", "Otro")

/** Los que tienen todas las palabras de [busca], primero lo que caduca antes; lo que no caduca, al final. */
fun PapelesLista.porFecha(busca: String = ""): List<PapelesDoc> {
    val palabras = llano(busca).split(' ').filter { it.isNotEmpty() }
    return docs.filter { d -> llano(listOfNotNull(d.titulo, d.titular, d.emisor, tipo(d.tipo).nombre).joinToString(" ")).let { en -> palabras.all { it in en } } }
        .sortedWith(porCaducidad)
}

/** Sin tildes ni mayúsculas. */
private fun llano(s: String) = Normalizer.normalize(s.lowercase(), Normalizer.Form.NFD).replace(Regex("\\p{Mn}+"), "")

/** Una fecha como viene en el papel: «01 03 2031», «1/3/2031» o «01032031». null: no es una fecha. */
fun fechaPapeles(escrita: String): LocalDate? {
    val t = escrita.trim()
    val (d, m, a) = Regex("(\\d{1,2})\\D+(\\d{1,2})\\D+(\\d{4}|\\d{2})").matchEntire(t)?.destructured ?: Regex("(\\d\\d)(\\d\\d)(\\d{4})").matchEntire(t)?.destructured ?: return null
    return try {
        LocalDate.of(if (a.length == 2) 2000 + a.toInt() else a.toInt(), m.toInt(), d.toInt()).takeIf { it.year in 1900..2200 }
    } catch (_: DateTimeException) {
        null
    }
}
