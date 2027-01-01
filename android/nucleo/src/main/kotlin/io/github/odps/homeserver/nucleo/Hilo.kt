package io.github.odps.homeserver.nucleo

import java.time.LocalDate
import java.time.ZoneId
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import kotlinx.serialization.KSerializer
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.put

private val MADRID = ZoneId.of("Europe/Madrid")

/** Lo que se opina de una lectura. */
enum class HiloOpinion(val clave: String) { GUSTO("liked"), PERDIDA("lost"), SABIDA("known") }

/** Un paso de una madriguera: una lectura, esté escrita o no. */
@Serializable
data class HiloPaso(
    val id: String,
    val rev: Long = 0,
    @SerialName("burrow_id") val madriguera: String = "",
    val n: Int = 0,
    /** closed (le falta algo por leer), open (se puede pedir), queued, writing, ready, failed o read. */
    @SerialName("state") val estado: String = "",
    /** Cómo va escribirla, también si está cerrado: none, queued, writing, ready o failed. */
    @SerialName("work") val escritura: String = "none",
    @SerialName("opened") val abierta: Boolean = false,
    @SerialName("question") val pregunta: String = "",
    @SerialName("about") val deQueVa: String = "",
    @SerialName("explains") val ideas: List<String> = emptyList(),
    @SerialName("title") val titulo: String = "",
    @SerialName("minutes") val minutos: Int = 0,
    @SerialName("opinion") val opinion: String = "",
    /** Los números de los que hay que leer antes. Solo en el mapa. */
    @SerialName("after") val antes: List<Int> = emptyList(),
) {
    val leido get() = estado == "read"
    val lista get() = estado == "ready"
    val cerrado get() = estado == "closed"
    val fallido get() = estado == "failed"
    val sinPedir get() = estado == "open"

    /** En la cola o escribiéndose. Un estado que no se conozca, también: es esperar. */
    val esperando get() = !leido && !lista && !cerrado && !fallido && !sinPedir
    val seEscribe get() = escritura == "writing"

    internal fun acabado(opina: String?) = copy(estado = "read", opinion = opina ?: opinion)

    /** Ya se puede entender. */
    internal fun abierto() = if (cerrado) copy(estado = if (escritura == "none") "open" else escritura, antes = emptyList()) else this

    /** Lo que ha contestado el servidor, que no dice qué hay que leer antes. */
    internal fun con(nuevo: HiloPaso) = if (rev > nuevo.rev) this else nuevo.copy(antes = if (nuevo.cerrado) antes else emptyList())
}

@Serializable
data class HiloMadriguera(
    val id: String,
    val rev: Long = 0,
    /** offered, open, paused o done. */
    @SerialName("state") val estado: String = "",
    /** Cómo va su camino: none, queued, writing, ready o failed. */
    @SerialName("path") val camino: String = "",
    @SerialName("name") val nombre: String = "",
    @SerialName("question") val pregunta: String = "",
    @SerialName("big_question") val grande: String = "",
    @SerialName("why") val porque: String = "",
    @SerialName("field") val campo: String = "",
    /** Solo en el mapa. */
    @SerialName("steps") val pasos: List<HiloPaso> = emptyList(),
) {
    val abierta get() = estado == "open"
    val dejada get() = estado == "paused"
    val entera get() = estado == "done"
    val sinCamino get() = camino == "failed"

    /** Elegida sin que el servidor haya contestado: lleva el id de su puerta. */
    val provisional get() = rev == 0L

    /** Su camino se está trazando, o le toca y queda para él. */
    fun avanza(d: HiloDinero) = camino == "writing" || !sinCamino && d.paraCamino

    /** El que toca: el primero ya escrito y, si no hay, el primero que se pueda pedir. */
    val siguiente: HiloPaso? get() = pasos.firstOrNull { it.lista } ?: pasos.firstOrNull { !it.leido && !it.cerrado }

    internal fun conPaso(id: String, como: (HiloPaso) -> HiloPaso): HiloMadriguera {
        val este = pasos.find { it.id == id } ?: return this
        val nuevo = como(este)
        // Lo que esperaba solo a este ya se puede entender.
        val todos = pasos.map { p ->
            when {
                p.id == id -> nuevo
                !nuevo.leido || este.n !in p.antes -> p
                else -> (p.antes - este.n).let { if (it.isEmpty()) p.abierto() else p.copy(antes = it) }
            }
        }
        return copy(pasos = todos, estado = if (abierta && todos.all { it.leido }) "done" else estado)
    }
}

/** Una pregunta de la que tirar. */
@Serializable
data class HiloPuerta(
    val id: String,
    @SerialName("question") val pregunta: String = "",
    @SerialName("big_question") val grande: String = "",
    @SerialName("why") val porque: String = "",
    @SerialName("field") val campo: String = "",
    /** Su lectura ya está escrita. */
    @SerialName("ready") val lista: Boolean = false,
)

@Serializable
data class HiloPuertas(
    @SerialName("items") val filas: List<HiloPuerta> = emptyList(),
    /** Cómo va la búsqueda de otras: none, queued, writing o failed. */
    @SerialName("search") val busqueda: String = "none",
    @SerialName("can_refresh") val sePuedenPedir: Boolean = false,
) {
    val buscando get() = busqueda == "queued" || busqueda == "writing"
    val fallida get() = busqueda == "failed"

    /** Se están buscando, o les toca y queda para ellas. */
    fun avanza(d: HiloDinero) = busqueda == "writing" || buscando && d.quedaAlgo
}

// Lo que tiene que quedar para empezar, en céntimos: `measured`, en apps/hilo/medido.go. Una lectura ya la cuenta [HiloDinero.alcanzado].
private const val UN_CAMINO = 25L
private const val UNA_LECTURA = 190L

@Serializable
data class HiloRepaso(
    val id: String,
    @SerialName("step_id") val paso: String = "",
    @SerialName("question") val pregunta: String = "",
    @SerialName("answer") val respuesta: String = "",
)

/** Este mes, en céntimos. */
@Serializable
data class HiloDinero(
    @SerialName("cap_cents") val tope: Long = 0,
    @SerialName("spent_cents") val gastado: Long = 0,
    /** Lo que queda no llega para otra lectura. */
    @SerialName("reached") val alcanzado: Boolean = false,
) {
    val queda get() = maxOf(0, tope - gastado)

    /** Buscar puertas cuesta unos céntimos, y de una lectura a medias solo cuenta lo que le falta: mientras quede algo, pueden seguir. */
    val quedaAlgo get() = queda > 0
    val paraCamino get() = queda >= UN_CAMINO

    /** Para una madriguera nueva: su camino y su primera lectura. */
    val paraAbrir get() = !alcanzado && queda >= UN_CAMINO + UNA_LECTURA

    // Lo que cuesta una lectura solo lo sabe el servidor: al subirlo, hasta que conteste, se supone que da.
    internal fun conTope(nuevo: Long) = if (nuevo == tope) this else copy(tope = nuevo, alcanzado = gastado >= nuevo || alcanzado && nuevo < tope)
}

/** Un paso con su madriguera. */
@Serializable
data class HiloSitio(@SerialName("step") val paso: HiloPaso, @SerialName("burrow") val madriguera: HiloMadriguera)

@Serializable
data class HiloHoy(
    /** AAAA-MM-DD: de cuándo es [leida]. */
    @SerialName("day") val dia: String = "",
    @SerialName("started") val empezado: Boolean = false,
    @SerialName("read_today") val leida: Boolean = false,
    @SerialName("review") val repaso: HiloRepaso? = null,
    @SerialName("reading") val lectura: HiloSitio? = null,
    @SerialName("others") val otras: List<HiloSitio> = emptyList(),
    /** Elegidas, y aún sin camino. */
    @SerialName("preparing") val preparando: List<HiloMadriguera> = emptyList(),
    @SerialName("doors") val puertas: HiloPuertas = HiloPuertas(),
    @SerialName("budget") val dinero: HiloDinero = HiloDinero(),
) {
    val abiertas get() = listOfNotNull(lectura) + otras

    /** De qué va la pantalla: la lectura de hoy; si no hay, el camino que se está trazando, y si no, una puerta. */
    val manda: HiloManda get() = when {
        lectura != null -> lectura.paso.run { if (lista) HiloManda.LEER else if (fallido) HiloManda.FALLO else if (sinPedir) HiloManda.PEDIR else HiloManda.ESPERAR }
        preparando.isNotEmpty() -> if (preparando.first().sinCamino) HiloManda.SIN_CAMINO else HiloManda.CAMINO
        puertas.filas.any { it.lista } -> HiloManda.PUERTA
        puertas.filas.isNotEmpty() -> HiloManda.ELEGIR
        puertas.buscando -> HiloManda.BUSCANDO
        puertas.fallida -> HiloManda.SIN_PUERTAS
        else -> HiloManda.NADA
    }

    /**
     * Hay algo en marcha, y se verá aquí cuando esté. Lo que ya se escribe se acaba aunque se haya llegado al tope. Lo que
     * está en la cola puede ser una a medias, que también: el servidor no lo dice, así que se sigue preguntando.
     */
    val seEspera get() = empezado && (abiertas.any { it.paso.seEscribe || it.paso.esperando && (!dinero.alcanzado || dinero.quedaAlgo) } || preparando.any { it.avanza(dinero) } || puertas.avanza(dinero))

    /** Lo que [manda] está parado por el dinero. */
    val parado get() = when (manda) {
        HiloManda.ESPERAR -> dinero.alcanzado && !lectura!!.paso.seEscribe
        HiloManda.FALLO, HiloManda.PEDIR -> dinero.alcanzado
        HiloManda.CAMINO, HiloManda.SIN_CAMINO -> !preparando.first().run { if (sinCamino) dinero.paraCamino else avanza(dinero) }
        HiloManda.BUSCANDO -> !puertas.avanza(dinero)
        else -> false
    }

    /** Las que caben a la vez son tres. */
    val llenas get() = abiertas.size + preparando.size >= CABEN

    /** Como el servidor: la primera, salvo que no esté escrita y otra sí. */
    internal fun conAbiertas(todas: List<HiloSitio>): HiloHoy {
        val toca = todas.firstOrNull { it.paso.lista } ?: todas.firstOrNull()
        return copy(lectura = toca, otras = todas.filter { it !== toca })
    }
}

private const val CABEN = 3

enum class HiloManda { LEER, FALLO, ESPERAR, PEDIR, CAMINO, SIN_CAMINO, PUERTA, ELEGIR, BUSCANDO, SIN_PUERTAS, NADA }

@Serializable
data class HiloAjustes(@SerialName("settings") val suyos: Suyos = Suyos(), @SerialName("budget") val dinero: HiloDinero = HiloDinero()) {
    @Serializable
    data class Suyos(
        val id: String = "",
        val rev: Long = 0,
        @SerialName("started") val empezado: Boolean = false,
        /** El último tope que no era 0: el que se propone para volver a escribir. */
        @SerialName("previous_cap_cents") val anterior: Long = 0,
        /** AAAA-MM-DD. */
        @SerialName("refreshed_on") val pidioPuertas: String = "",
    )
}

@Serializable
data class HiloMapa(
    /** De la más nueva a la más vieja. */
    val filas: List<HiloMadriguera> = emptyList(),
    val hayMas: Boolean = false,
) {
    /** Las que ha aprendido aquí: las que ya sabía no cuentan. */
    val ideas get() = filas.sumOf { m -> m.pasos.filter { it.leido && it.opinion != HiloOpinion.SABIDA.clave }.sumOf { it.ideas.size } }
}

// ---- Una lectura ----

@Serializable
data class HiloParrafo(@SerialName("text") val texto: String = "")

@Serializable
data class HiloApartado(@SerialName("title") val titulo: String = "", @SerialName("paragraphs") val parrafos: List<HiloParrafo> = emptyList())

/** La pregunta de antes de leer. */
@Serializable
data class HiloPrevia(
    @SerialName("question") val pregunta: String = "",
    @SerialName("options") val opciones: List<String> = emptyList(),
    /** Desde 0. */
    @SerialName("correct") val buena: Int = -1,
    @SerialName("why") val porque: String = "",
)

@Serializable
data class HiloPalabra(@SerialName("word") val palabra: String = "", @SerialName("meaning") val significa: String = "")

@Serializable
data class HiloSalida(
    @SerialName("question") val pregunta: String = "",
    @SerialName("why") val porque: String = "",
    /** En un puente, la puerta a la que lleva, si aún se puede elegir. */
    @SerialName("door_id") val puerta: String? = null,
    /** O la madriguera, si ya se ha abierto. */
    @SerialName("burrow_id") val madriguera: String? = null,
)

@Serializable
data class HiloFuente(
    @SerialName("title") val titulo: String = "",
    @SerialName("url") val enlace: String = "",
    /** Se usó para contrastar, no para escribir. */
    @SerialName("check") val contraste: Boolean = false,
)

@Serializable
data class HiloLectura(
    @SerialName("title") val titulo: String = "",
    @SerialName("lead") val entradilla: String = "",
    @SerialName("guess") val previa: HiloPrevia = HiloPrevia(),
    /** Lo de la lectura anterior, en dos frases. */
    @SerialName("before") val antes: String = "",
    @SerialName("sections") val apartados: List<HiloApartado> = emptyList(),
    @SerialName("objection") val objecion: HiloApartado = HiloApartado(),
    @SerialName("try_it") val prueba: String = "",
    @SerialName("words") val palabras: List<HiloPalabra> = emptyList(),
    @SerialName("deeper") val masAdentro: HiloSalida = HiloSalida(),
    @SerialName("against") val contraria: HiloSalida = HiloSalida(),
    @SerialName("bridge") val puente: HiloSalida = HiloSalida(),
    @SerialName("sources") val fuentes: List<HiloFuente> = emptyList(),
    /** Si se ha contrastado fuera de Wikipedia. */
    @SerialName("checked") val contrastada: Boolean = false,
    @SerialName("minutes") val minutos: Int = 0,
)

/** Un paso con todo lo suyo. */
@Serializable
data class HiloFicha(
    @SerialName("step") val paso: HiloPaso,
    @SerialName("burrow") val madriguera: HiloMadriguera,
    /** Las ideas que le faltan por leer para entenderlo. */
    @SerialName("missing") val faltan: List<String> = emptyList(),
    /** Por dónde se sigue al acabarlo. */
    @SerialName("next") val siguiente: HiloPaso? = null,
    /** Solo si está escrita y ya se puede entender. */
    @SerialName("reading") val lectura: HiloLectura? = null,
) {
    /** La siguiente está escrita. Mientras esta no se acabe llega cerrada, así que no lo dice su estado. */
    val seSigue get() = siguiente?.escritura == "ready"

    /** [p] no se escribe porque se dejó su madriguera. Lo que ya se estaba escribiendo se acaba. */
    fun dejado(p: HiloPaso) = madriguera.dejada && !p.seEscribe
}

/** Una puerta que se ha abierto. [paso]: su lectura, si ya estaba escrita. */
class HiloAbierta(val paso: String?)

@Serializable
private class HiloPagina(val items: List<HiloMadriguera> = emptyList(), @SerialName("next_cursor") val siguiente: String? = null)

private const val ABRE = "step.open"
private const val ACABA = "step.finish"
private const val ESCRIBE = "step.write"
private const val CONTESTA = "review.answer"
private const val ELIGE = "door.choose"
private const val OTRAS = "door.refresh"
private const val DEJA = "burrow.pause"
private const val VUELVE = "burrow.resume"
private const val BORRA = "burrow.delete"
private const val TOPE = "settings.update"
private const val EMPIEZA = "hilo.start"
private const val LAS_PUERTAS = "puertas"

/** En [Rechazada.codigo]: se quiso empezar, y ya se había empezado en otro sitio. */
const val HILO_YA_EMPEZADO = "ya_empezado"
private const val POR_PAGINA = 60
private const val FICHAS = 40

/** Contrato: `api/fixtures/hilo/`. */
class Hilo internal constructor(casa: Homeserver) : AppConCola(casa, "hilo", sonda = "today.get") {
    /** Lo de hoy, con las puertas y el dinero del mes. */
    val hoy = lectura("hoy", HiloHoy.serializer(), ::con) { pide("today.get", HiloHoy.serializer()) }

    /** Un paso y, si ya se puede, su lectura: por el id del paso. */
    val fichas = familia("ficha", HiloFicha.serializer(), FICHAS, ::con) { id -> pide("step.get", HiloFicha.serializer(), deUna = true) { put("id", id) } }

    @Volatile private var paginas = 1
    val mapa = lectura("mapa", HiloMapa.serializer(), ::con) { bajaMapa() }
    val ajustes = lectura("ajustes", HiloAjustes.serializer(), ::con) { pide("settings.get", HiloAjustes.serializer()) }

    private val bajando = Mutex()

    /** En Madrid, como toda la suite. */
    val dia: LocalDate get() = casa.reloj.instant().atZone(MADRID).toLocalDate()

    private suspend fun bajaMapa(): HiloMapa {
        val tenia = fichas.guardadas()
        val filas = ArrayList<HiloMadriguera>()
        var cursor: String? = null
        for (i in 1..paginas) {
            val una = pide("burrow.list", HiloPagina.serializer()) {
                put("limit", POR_PAGINA)
                cursor?.let { put("cursor", it) }
            }
            filas += una.items
            cursor = una.siguiente
            if (cursor == null) break
        }
        // Con el mapa entero se sabe qué ya no existe, también si se borró en otro sitio.
        if (cursor == null) fichas.borra(tenia - filas.flatMap { m -> m.pasos.map { it.id } }.toSet())
        return HiloMapa(filas, cursor != null)
    }

    /** Las anteriores, con [HiloMapa.hayMas]. */
    suspend fun mas(): Boolean {
        paginas++
        return (mapa.pide() == Lectura.Sale.BIEN).also { if (!it) paginas-- }
    }

    /**
     * Baja lo que se puede leer hoy, para cuando no haya red. Para después de cada [hoy] nuevo. La de hoy, siempre:
     * lo que dice de la siguiente cambia mientras se escribe.
     */
    suspend fun prepara() = bajando.withLock {
        val v = hoy.loGuardado() ?: return@withLock
        for (s in v.abiertas.filter { it.paso.lista }) {
            val f = fichas[s.paso.id]
            val tengo = f.loGuardado()
            if (s !== v.lectura && tengo?.lectura != null && tengo.paso.rev >= s.paso.rev) continue
            if (f.pide() != Lectura.Sale.BIEN && f.estado.value.fallo != Fallo.NoEsta) break
        }
    }

    // ---- Lo que hace la persona ----

    /**
     * Se está leyendo: el servidor empieza a escribir la siguiente, que cuesta dinero. Por eso se llama al enseñar su
     * texto, y si no está en el móvil no se apunta nada: saldría más tarde por la cola sin que nadie la haya visto.
     */
    suspend fun abre(paso: String) {
        val f = fichas[paso].loGuardado()
        if (f?.lectura == null || !f.paso.lista || f.paso.abierta) return
        escribe(ABRE, paso, junta = "") { put("id", paso) }
    }

    /** [paso] queda leído y se va al [siguiente]. Si nadie lo ha pedido o no salió, se pide; lo demás ya está en marcha. */
    suspend fun sigue(paso: String, siguiente: HiloPaso) {
        acaba(paso)
        if (siguiente.escritura == "none" || siguiente.escritura == "failed") pideEscribir(siguiente.id, tras = paso)
    }

    /** Con una opinión o sin ella, queda leída. Se puede cambiar de opinión. */
    suspend fun acaba(paso: String, opinion: HiloOpinion? = null) {
        escribe(ACABA, paso, junta = "") {
            put("id", paso)
            opinion?.let { put("opinion", it.clave) }
        }
    }

    suspend fun pideEscribir(paso: String, tras: String? = null) {
        escribe(ESCRIBE, paso, junta = "", tras = listOfNotNull(tras)) { put("id", paso) }
    }

    suspend fun contesta(repaso: String, meAcordaba: Boolean) {
        escribe(CONTESTA, repaso, junta = "") {
            put("id", repaso)
            put("remembered", meAcordaba)
        }
    }

    /**
     * La madriguera que se ha abierto; null, si aún no ha salido. Es un alta: hasta que contesta, la madriguera lleva el
     * id de la puerta, y lo que se haga con ella sale después con el suyo.
     *
     * De una puerta hay un alta como mucho. Con dos, no abrir la que no ha salido se llevaría la que pudo llegar.
     */
    suspend fun elige(puerta: String): HiloMadriguera? {
        val no = rechazadas.value.find { it.op == ELIGE && it.cosa == puerta }
        when {
            no?.enDuda == true -> reintenta(no.clave)
            casa.enLocal { mias().any { it.que == ELIGE && it.cosa == puerta && it.motivo == null } } -> casa.vaciaCola()
            else -> {
                no?.let { descarta(it.clave) }
                return escribe(ELIGE, puerta, Papel.CREA, junta = "") { put("id", puerta) }?.uno("burrow", HiloMadriguera.serializer())
            }
        }
        val id = idDeAhora(puerta)
        if (id == puerta) return null
        hoy.refresca()
        return hoy.estado.value.valor?.run { abiertas.map { it.madriguera } + preparando }?.find { it.id == id }
    }

    override fun idDe(e: Escritura, respuesta: JsonObject): String? =
        if (e.que == ELIGE) respuesta.uno("burrow", HiloMadriguera.serializer())?.id else super.idDe(e, respuesta)

    private val puertaQueSeAbre = MutableStateFlow<String?>(null)
    private val yaAbierta = MutableStateFlow<HiloAbierta?>(null)

    /** El id de la puerta que se está abriendo. Está aquí y no en la pantalla porque al girar el móvil se hace otra. */
    val abriendo: StateFlow<String?> = puertaQueSeAbre.asStateFlow()

    /** La que se acaba de abrir: la pantalla que haya va a ella y la [recoge]. */
    val abierta: StateFlow<HiloAbierta?> = yaAbierta.asStateFlow()

    suspend fun abrePuerta(puerta: String) {
        if (!puertaQueSeAbre.compareAndSet(null, puerta)) return
        try {
            val m = elige(puerta)
            if (m?.camino == "ready") hoy.refresca()
            yaAbierta.value = HiloAbierta(m?.let { hoy.estado.value.valor?.abiertas?.find { s -> s.madriguera.id == m.id }?.paso?.takeIf { it.lista }?.id })
        } finally {
            puertaQueSeAbre.value = null
        }
    }

    fun recoge() {
        yaAbierta.value = null
    }

    override fun olvida(porPedir: Boolean) {
        super.olvida(porPedir)
        recoge()
    }

    /** Una que se ha elegido y aún no ha salido del móvil: su puerta vuelve a donde estaba. false: ya ha podido salir. */
    suspend fun noAbre(madriguera: String): Boolean = deshaz(ELIGE, madriguera)

    /** Otras tres. Con el día: si sale mañana, no puede tirar las de mañana. */
    suspend fun otrasPuertas() {
        escribe(OTRAS, LAS_PUERTAS, junta = "") { put("day", "$dia") }
    }

    suspend fun deja(madriguera: String) {
        if (noAbre(madriguera)) return
        escribe(DEJA, madriguera) { put("id", madriguera) }
        noAbre(madriguera) // estaba saliendo, y no llegó: no hay nada que abrir para dejarlo
    }

    /** Volver a una que se dejó, o probar otra vez un camino que no salió. */
    suspend fun vuelve(madriguera: String) {
        escribe(VUELVE, madriguera) { put("id", madriguera) }
    }

    /** Con sus lecturas, que no se quedan en el móvil. */
    suspend fun borra(madriguera: String) {
        fichas.borra(mapa.loGuardado()?.filas?.find { it.id == madriguera }?.pasos.orEmpty().map { it.id })
        escribe(BORRA, madriguera, Papel.QUITA) { put("id", madriguera) }
    }

    /** En céntimos: 0, o de 3 a 100 €. [suyos]: los ajustes que se veían al ponerlo. Si otro sitio lo cambia antes, decide la persona. */
    suspend fun ponTope(suyos: HiloAjustes.Suyos, centimos: Long) {
        escribe(TOPE, suyos.id, Papel.CAMBIA, junta = "") {
            put("id", suyos.id)
            put("if_rev", suyos.rev)
            put("monthly_cap_cents", centimos)
        }
    }

    /** El tope que hay ahora y el que se quería poner, en céntimos. null: no va de eso. */
    fun choqueDe(r: Rechazada): Pair<Long, Long>? {
        if (r.op != TOPE || r.codigo != "conflict") return null
        return (r.actual?.texto("monthly_cap_cents")?.toLongOrNull() ?: return null) to (r.cuerpo.texto("monthly_cap_cents")?.toLongOrNull() ?: return null)
    }

    /** Otra vez. En un choque gana lo de aquí: ya se ha visto lo que hay. */
    suspend fun insiste(r: Rechazada) = reintenta(r.clave) { r.actual?.get("rev")?.takeIf { r.op == TOPE }?.let { put("if_rev", it) } }

    suspend fun empieza(centimos: Long) {
        escribe(EMPIEZA, "hilo", junta = "") { put("monthly_cap_cents", centimos) }
    }

    /** `hilo.start` pone el tope aunque ya se hubiera empezado, y no lleva `if_rev`: se mira justo antes, también si ya salió, que pudo no llegar. */
    override suspend fun manda(e: Escritura, alSalir: () -> Unit): JsonObject {
        if (e.que == EMPIEZA) {
            val hay = pide("settings.get", HiloAjustes.serializer())
            // Con el mismo tope puede ser esta, que llegó y se perdió la respuesta.
            if (hay.suyos.empezado && hay.dinero.tope != e.texto("monthly_cap_cents")?.toLongOrNull()) throw Averia(
                Fallo.Rechazado("Hilo ya estaba empezado. Se queda el tope que tiene, y se cambia en Ajustes."), codigo = HILO_YA_EMPEZADO, definitiva = true,
            )
        }
        return super.manda(e, alSalir)
    }

    override fun alRechazar(e: Escritura, r: Rechazada): TrasElNo = when {
        // Se borró en otro sitio: no hay nada que contar.
        r.codigo == "not_found" -> TrasElNo.Tira
        r.codigo != "conflict" -> super.alRechazar(e, r)
        // Abrirla solo apunta que se ha empezado, y un repaso contestado en otro sitio ya está contestado.
        r.op == ABRE || r.op == CONTESTA -> TrasElNo.Tira
        // Lo de ayer no se puede repetir.
        r.op == OTRAS && e.texto("day") != "$dia" -> TrasElNo.Tira
        else -> super.alRechazar(e, r)
    }

    // ---- Cómo queda ----

    private fun <T> JsonObject.uno(que: String, forma: KSerializer<T>): T? = get(que)?.let { runCatching { json.decodeFromJsonElement(forma, it) }.getOrNull() }

    private val Escritura.que get() = op.substringAfter('/')

    /** Lo que le hace [e] a su paso; null, si no es de un paso. */
    private fun cambio(e: Escritura): ((HiloPaso) -> HiloPaso)? {
        if (e.que != ABRE && e.que != ACABA && e.que != ESCRIBE) return null
        e.respuesta?.uno("step", HiloPaso.serializer())?.let { nuevo -> return { it.con(nuevo) } }
        return when (e.que) {
            ABRE -> { p -> if (p.lista) p.copy(abierta = true) else p }
            ACABA -> { p -> p.acabado(e.texto("opinion")) }
            else -> { p -> if (p.sinPedir || p.fallido) p.copy(estado = "queued", escritura = "queued") else p }
        }
    }

    private fun con(m: HiloMadriguera, e: Escritura): HiloMadriguera {
        if (e.cosa != m.id) return m
        val nueva = e.respuesta?.uno("burrow", HiloMadriguera.serializer())
        return when {
            nueva != null -> if (m.rev > nueva.rev) m else nueva.copy(pasos = m.pasos)
            e.que == DEJA -> m.copy(estado = "paused")
            e.que == VUELVE -> m.copy(estado = "open", camino = if (m.sinCamino) "queued" else m.camino)
            else -> m
        }
    }

    private fun con(d: HiloDinero, e: Escritura): HiloDinero =
        if (e.que != TOPE && e.que != EMPIEZA) d
        else e.respuesta?.uno("budget", HiloDinero.serializer()) ?: d.conTope(e.texto("monthly_cap_cents")?.toLongOrNull() ?: d.tope)

    private fun con(v: HiloAjustes, e: Escritura): HiloAjustes {
        if (e.que == OTRAS) return if (e.respuesta == null) v else v.copy(suyos = v.suyos.copy(pidioPuertas = e.texto("day") ?: v.suyos.pidioPuertas))
        if (e.que != TOPE && e.que != EMPIEZA) return v
        val dinero = con(v.dinero, e)
        return HiloAjustes(e.respuesta?.uno("settings", HiloAjustes.Suyos.serializer()) ?: v.suyos.copy(anterior = dinero.tope.takeIf { it > 0 } ?: v.suyos.anterior), dinero)
    }

    private fun con(v: HiloMapa, e: Escritura): HiloMapa {
        if (e.que == BORRA) return v.copy(filas = v.filas.filter { it.id != e.cosa })
        val como = cambio(e)
        return v.copy(filas = v.filas.map { if (como != null) it.conPaso(e.cosa!!, como) else con(it, e) })
    }

    private fun con(f: HiloFicha, e: Escritura): HiloFicha {
        cambio(e)?.let { como ->
            if (f.paso.id == e.cosa) return f.copy(paso = como(f.paso))
            val otro = f.siguiente?.takeIf { it.id == e.cosa } ?: return f
            val nuevo = como(otro)
            // Lo que le faltaba lo contaba ese.
            val faltan = if (nuevo.leido) f.faltan - nuevo.ideas.toSet() else f.faltan
            return f.copy(siguiente = nuevo, faltan = faltan, paso = if (nuevo.leido && faltan.isEmpty()) f.paso.abierto() else f.paso)
        }
        val puente = f.lectura?.puente
        if (e.que == ELIGE && puente?.puerta == e.cosa) {
            val a = e.respuesta?.uno("burrow", HiloMadriguera.serializer())?.id ?: e.cosa // sin contestar, la provisional
            return f.copy(lectura = f.lectura!!.copy(puente = puente!!.copy(puerta = null, madriguera = a)))
        }
        return f.copy(madriguera = con(f.madriguera, e))
    }

    private fun con(v: HiloHoy, e: Escritura): HiloHoy {
        cambio(e)?.let { return v.conPaso(e, it) }
        return when (e.que) {
            CONTESTA -> if (v.repaso?.id == e.cosa) v.copy(repaso = null) else v
            TOPE, EMPIEZA -> v.copy(
                empezado = v.empezado || e.que == EMPIEZA, dinero = con(v.dinero, e),
                // Al empezar se buscan tres preguntas.
                puertas = if (e.que == EMPIEZA && !v.empezado && v.puertas.filas.isEmpty()) v.puertas.copy(busqueda = "queued") else v.puertas,
            )
            OTRAS -> v.copy(puertas = e.respuesta?.let { runCatching { json.decodeFromJsonElement(HiloPuertas.serializer(), it) }.getOrNull() } ?: HiloPuertas(busqueda = "queued"))
            DEJA, BORRA -> v.copy(preparando = v.preparando.filter { it.id != e.cosa }).conAbiertas(v.abiertas.filter { it.madriguera.id != e.cosa })
            VUELVE -> v.copy(preparando = v.preparando.map { con(it, e) })
            ELIGE -> v.conPuerta(e)
            else -> v
        }
    }

    private fun HiloHoy.conPaso(e: Escritura, como: (HiloPaso) -> HiloPaso): HiloHoy {
        val era = abiertas.find { it.paso.id == e.cosa } ?: return this
        val nuevo = como(era.paso)
        if (!nuevo.leido) return copy(lectura = lectura?.cambia(e.cosa!!, nuevo), otras = otras.map { it.cambia(e.cosa!!, nuevo) })
        // Por dónde sigue lo sabe su ficha, si está en el móvil.
        val sigue = fichas[nuevo.id].run { carga(); estado.value.valor }?.siguiente?.takeIf { !it.leido }?.let { HiloSitio(it.abierto(), era.madriguera) }
        return copy(leida = leida || era.paso.lista, dia = if (era.paso.lista) "${this@Hilo.dia}" else dia).conAbiertas(listOfNotNull(sigue) + abiertas.filter { it !== era })
    }

    private fun HiloSitio.cambia(id: String, nuevo: HiloPaso) = if (paso.id == id) copy(paso = nuevo) else this

    private fun HiloHoy.conPuerta(e: Escritura): HiloHoy {
        val puerta = puertas.filas.find { it.id == e.cosa }
        val nueva = e.respuesta?.uno("burrow", HiloMadriguera.serializer())
            ?: puerta?.let { HiloMadriguera(it.id, estado = "open", camino = "queued", pregunta = it.pregunta, grande = it.grande, porque = it.porque, campo = it.campo) }
        val resto = preparando.filter { it.id != e.cosa && it.id != nueva?.id }
        return copy(
            puertas = puertas.copy(filas = puertas.filas.filter { it.id != e.cosa }),
            // Con el camino hecho, su primer paso lo trae la próxima vez que se pida.
            preparando = if (nueva == null || nueva.camino == "ready" || abiertas.any { it.madriguera.id == nueva.id }) (if (nueva == null) preparando else resto) else resto + nueva,
        )
    }
}
