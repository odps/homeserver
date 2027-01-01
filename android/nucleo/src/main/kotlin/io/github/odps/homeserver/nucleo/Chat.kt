package io.github.odps.homeserver.nucleo

import java.time.Clock
import java.time.Duration
import java.time.Instant
import java.util.UUID
import kotlin.time.Duration.Companion.minutes
import kotlin.time.Duration.Companion.seconds
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.NonCancellable
import kotlinx.coroutines.coroutineScope
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.collectLatest
import kotlinx.coroutines.flow.combine
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.flow.mapLatest
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.launch
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import kotlinx.coroutines.withContext
import kotlinx.coroutines.withTimeoutOrNull
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.builtins.ListSerializer
import kotlinx.serialization.json.JsonObjectBuilder
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put
import kotlinx.serialization.json.putJsonObject
import okhttp3.MediaType.Companion.toMediaType
import okhttp3.MultipartBody
import okhttp3.RequestBody.Companion.toRequestBody

// El chat con Talia. Lo de dentro lleva los nombres de la página web, en español; el sobre, en
// inglés como el resto de la API.

/** Una cosa de la conversación. Lleva solo una; ninguna, si el servidor va por delante: no se pinta. */
@Serializable
data class Elemento(
    /** Una raya con la fecha: «martes 3 de noviembre». Puede salir dos veces la misma. */
    val dia: String? = null,
    /** Una raya con otra cosa. */
    val raya: String? = null,
    val mensaje: Mensaje? = null,
    val pregunta: Pregunta? = null,
    val orden: Orden? = null,
    val error: ErrorTurno? = null,
    /** El turno que aún no se ha contestado. */
    val espera: Long? = null,
)

@Serializable
data class Mensaje(
    val id: Long,
    val turno: Long = 0,
    /** persona o talia. */
    val de: String,
    /** web (el chat propio, también desde aquí) o telegram. */
    val via: String = "",
    @Serializable(Hora::class) val cuando: Instant,
    /** Vacío en un fichero sin pie: solo hay [etiqueta]. */
    val texto: List<Bloque> = emptyList(),
    /** «Foto», «PDF: recibo.pdf»… */
    val etiqueta: String? = null,
    /** El que se le puso al mandarlo desde el chat propio. */
    @SerialName("id_cliente") val cliente: String? = null,
    /** Solo en lo último que se ha dicho. */
    val opciones: List<Opcion> = emptyList(),
    /** Lo que dice el programa, debajo: «Lo recordaré…». */
    val avisos: List<AvisoChat> = emptyList(),
) {
    val mio get() = de == "persona"
    val deTelegram get() = via == "telegram"
}

@Serializable
data class Opcion(val n: Int, val texto: String)

/** Un párrafo o un elemento de una lista. */
@Serializable
data class Bloque(
    /** p o li. */
    val b: String = "p",
    val t: List<Trozo> = emptyList(),
)

@Serializable
data class Trozo(
    val v: String,
    /** Un enlace: https, o una ruta de aquí («/agenda/») para [Homeserver.abreWeb]. */
    val u: String? = null,
    /** En negrita. */
    val n: Boolean = false,
)

@Serializable
data class AvisoChat(val texto: List<Bloque> = emptyList(), val botones: List<Boton> = emptyList())

/** [dato] es para [Chat.pulsa]. */
@Serializable
data class Boton(val texto: String, val dato: String)

@Serializable
data class Pregunta(
    val id: String,
    val turno: Long = 0,
    val titulo: String = "",
    val texto: String = "",
    val porque: String? = null,
    /** El botón dice «Borrar», y no «Confirmar». */
    val borra: Boolean = false,
    /** Pasada esta hora, la de este móvil, ya no vale, aunque [estado] siga en pendiente: el servidor no avisa. */
    @Serializable(Hora::class) val caduca: Instant,
    /** pendiente, hecha, no o caducada. */
    val estado: String = "",
    /** Cómo ha acabado. */
    val fin: String? = null,
) {
    fun sinContestar(ahora: Instant) = estado == "pendiente" && ahora < caduca
}

/** Una orden («/ayuda») con lo que se contestó, o algo que ha dicho el programa por su cuenta (sin [pide]). */
@Serializable
data class Orden(
    val seq: Long,
    val pide: String? = null,
    val texto: List<Bloque> = emptyList(),
    val botones: List<Boton> = emptyList(),
    @Serializable(Hora::class) val cuando: Instant,
)

@Serializable
data class ErrorTurno(
    val turno: Long,
    val codigo: String = "",
    val mensaje: String = "",
    /** Lleva «Reintentar». */
    val reintentable: Boolean = false,
    /** Lo que sí quedó hecho antes de fallar. */
    val hecho: List<String> = emptyList(),
)

/** Lo que se está contestando. Sin [texto], está pensando. */
@Serializable
data class Haciendo(@SerialName("turn") val turno: Long, @SerialName("text") val texto: String? = null)

/** Lo que contesta chat.get. [elementos] null: la página no ha cambiado. */
@Serializable
internal data class PaginaChat(
    val seq: Long = 0,
    @SerialName("doing") val haciendo: Haciendo? = null,
    @SerialName("items") val elementos: List<Elemento>? = null,
    @SerialName("more") val antes: Long? = null,
    @SerialName("missing") val falta: String? = null,
)

enum class TipoAdjunto { FOTO, PDF, VOZ }

/** Un fichero por mandar. [texto] es el pie, de 2.000 letras como mucho; en una nota de voz no va. */
class Adjunto(val tipo: TipoAdjunto, val datos: ByteArray, val nombre: String? = null, val texto: String? = null)

enum class TipoPendiente { TEXTO, FOTO, PDF, VOZ, UBICACION }

enum class EstadoPendiente {
    EN_COLA,

    /** Saliendo, o ya fuera y sin verse aún en la página. */
    SUBIENDO,

    /** El servidor ha dicho que no: vale [Chat.reenvia] o [Chat.descarta]. */
    RECHAZADO,
}

/** Algo mío que aún no está en la página. */
data class Pendiente(
    /** El id_cliente con el que se manda. */
    val id: String,
    /** Lo escrito, el pie o el texto de la opción. */
    val texto: String,
    val tipo: TipoPendiente,
    /** El del fichero. */
    val nombre: String? = null,
    /** Del fichero, en bytes. */
    val tamano: Long = 0,
    val estado: EstadoPendiente = EstadoPendiente.EN_COLA,
    /** Por qué, si está RECHAZADO. */
    val motivo: String? = null,
)

data class EstadoChat(
    /** De lo más viejo a lo más nuevo, con lo de antes que se haya bajado. */
    val elementos: List<Elemento> = emptyList(),
    /** En orden, detrás de [elementos]. */
    val pendientes: List<Pendiente> = emptyList(),
    val haciendo: Haciendo? = null,
    /** Hay más: es lo que hay que darle a [Chat.lote]. */
    val antes: Long? = null,
    /** Qué falta por configurar para que pueda contestar. */
    val falta: String? = null,
    /** De cuándo es lo que se ve. null: aún no hay nada, ni guardado. */
    val de: Instant? = null,
    val cargando: Boolean = false,
    val fallo: Fallo? = null,
    /** Se está empezando de cero: [Chat.empieza]. */
    val vaciando: Boolean = false,
) {
    /** Queda algo por salir o por contestar: al irse de la app hace falta [Chat.esperaRespuesta]. */
    val enMarcha: Boolean
        get() = haciendo != null || elementos.any { it.espera != null } || pendientes.any { it.estado != EstadoPendiente.RECHAZADO }
}

/** Lo que hay que contarle a quien no está mirando. */
data class Respuesta(
    /** Lo último que ha dicho Talia, en texto seguido; si pregunta algo, solo dónde se lee. null: nada nuevo. */
    val texto: String?,
    /** Es una pregunta suya sin contestar. */
    val pregunta: Boolean = false,
    /**
     * No ha dado tiempo, o no se llega al servidor: queda algo en marcha y hay que volver a llamar.
     * Si lo que pasa es que ya no hay chat para esta cuenta, no: lo que quede sale si se abre.
     */
    val quedan: Boolean = false,
)

/** Lo que hay en la cola, tal como va al disco. */
@Serializable
private data class PorSalir(
    val id: String,
    val tipo: TipoPendiente,
    val texto: String = "",
    /** Cuándo se dijo, en milisegundos. */
    val cuando: Long,
    val nombre: String? = null,
    val tamano: Long = 0,
    /** Dónde está el fichero: [fichero]. */
    val hueco: Int? = null,
    val mensaje: Long? = null,
    val opcion: Int = 0,
    val lat: Double = 0.0,
    val lon: Double = 0.0,
    /** El servidor ya lo tiene; falta verlo en la página. */
    val hecha: Boolean = false,
    /** El de lo que contestó una orden. */
    val seq: Long? = null,
    val fallos: Int = 0,
    val motivo: String? = null,
) {
    val sale get() = !hecha && motivo == null
}

@Serializable
private class PaginaGuardada(
    val de: Long,
    val elementos: List<Elemento>,
    val antes: Long? = null,
    val falta: String? = null,
    val visto: Long = 0,
    val vistas: Set<String> = emptySet(),
)

@Serializable
private class AMedias(val de: Long, val texto: String)

@Serializable
private class Aceptada(val seq: Long? = null, @SerialName("text") val texto: String? = null)

private const val PAGINA = "chat-pagina"
private const val POR_SALIR = "chat-cola"
private const val BORRADOR = "chat-borrador"
private const val DURA_BORRADOR = 7 * 24 * 3600_000L
private const val MAX_COSAS = 20
private const val MAX_BYTES = 40L shl 20
private const val MAX_TEXTO = 8000 // en letras; este y el siguiente son los del servidor
private const val MAX_PIE = 2000
private const val MAX_FALLOS = 5
private const val SE_RINDE = 3 // en segundo plano, con el servidor caído
private const val NO_HAY_CHAT = Int.MAX_VALUE
private const val ESPERA_LARGA = 25 // segundos
private val PLAZO_ESPERA = Duration.ofSeconds(40)
private val PLAZO_FICHERO = Duration.ofMinutes(5)
private val PLAZO_FONDO = 5.minutes
private val DE_AHORA = Duration.ofMinutes(10)
private val PRONTO = 2.seconds
private val TARDE = 30.seconds

// El servidor dice que no, pero solo de momento.
private val SE_REPITEN = setOf("cola_llena", "voz_ocupada")

private val formaCola = ListSerializer(PorSalir.serializer())

private fun fichero(hueco: Int) = "chat-fichero-$hueco"

private fun rechazo(mensaje: String) = Averia(Fallo.Rechazado(mensaje), definitiva = true)

/**
 * La conversación, si [Inicio.chat]. Lo que se escribe va a una cola en disco y sale mientras
 * corra [sigue] o [esperaRespuesta]: ninguna de las que escriben espera a la red.
 */
class Chat internal constructor(
    private val almacen: Almacen,
    private val reloj: Clock,
    private val vinculo: StateFlow<Vinculo?>,
    private val sesion: Sesion,
    // El de Homeserver: al desvincular se borra todo de una vez, y nadie escribe entre medias.
    private val local: Mutex,
) {
    private val enPantalla = MutableStateFlow(EstadoChat())
    val estado: StateFlow<EstadoChat> = enPantalla.asStateFlow()

    // Con el candado cogido. Al acabar de cambiarlos, [pinta].
    private var leido = false
    private var arriba = emptyList<Elemento>() // lo anterior a la página, solo en memoria
    private var pagina = emptyList<Elemento>()
    private var seq = 0L
    private var haciendo: Haciendo? = null
    private var antes: Long? = null
    private var falta: String? = null
    private var de: Instant? = null
    private var cargando = false
    private var fallo: Fallo? = null
    private var cola = emptyList<PorSalir>()
    private var saliendo: String? = null
    private var visto = 0L // el último mensaje que se ha visto o notificado
    private var vistas = emptySet<String>() // y las preguntas
    private var vaciando = false
    private var borradas = 0 // las veces que se ha borrado: lo pedido antes ya no vale

    private val mirando = MutableStateFlow(0) // cuántas pantallas
    private val motor = Mutex() // uno solo pide y manda a la vez
    private val hayQueMandar = MutableStateFlow(0)
    private val hayQuePedir = MutableStateFlow(0) // la página entera, sin acabar la espera
    private val respuestas = MutableStateFlow(0) // las de chat.get que han ido bien
    private val seguidos = MutableStateFlow(0) // los fallos de chat.get desde la última que fue bien, o [NO_HAY_CHAT]

    /** Mientras el chat esté a la vista: enseña lo guardado, pide la página, manda la cola y espera cambios. No vuelve. */
    suspend fun sigue() {
        mirando.update { it + 1 }
        try {
            vinculo.collectLatest { v -> if (v != null) corre(v) }
        } finally {
            mirando.update { it - 1 }
        }
    }

    /** Ha vuelto la red: no espera más para probar otra vez. */
    fun hayRed() {
        hayQueMandar.update { it + 1 }
        hayQuePedir.update { it + 1 }
    }

    /** Añade delante lo anterior a [EstadoChat.antes]. */
    suspend fun lote(antes: Long): Result<Unit> = intenta {
        val v = vinculo.value ?: throw desvinculado()
        val r = entiende(PaginaChat.serializer(), pide("chat.get") { put("before", antes) })
        enLocal {
            // Si ya no es lo que toca, es que lo ha traído otro o que la página ha cambiado.
            if (vinculo.value == v && this.antes == antes) {
                arriba = junta(r.elementos.orEmpty().conSuHora().deAntes(), arriba)
                this.antes = r.antes
                pinta()
            }
        }
    }

    /** Bien: está en el disco. Falla si no cabe, si es demasiado largo o si no se ha podido guardar. */
    suspend fun escribe(texto: String): Result<Unit> = intenta {
        val t = texto.trim()
        if (t.isEmpty()) throw rechazo("Escribe algo primero.")
        if (t.letras() > MAX_TEXTO) throw rechazo("Es demasiado largo: caben 8.000 letras.")
        encola(nueva(TipoPendiente.TEXTO, t))
    }

    /** Pulsa la opción [n] de un mensaje. Va a la cola, como [escribe]. */
    suspend fun elige(mensaje: Long, n: Int): Result<Unit> = intenta {
        val opcion = estado.value.elementos.firstNotNullOfOrNull { e -> e.mensaje?.takeIf { it.id == mensaje } }
            ?.opciones?.find { it.n == n } ?: throw rechazo("Esa opción ya no vale.")
        encola(nueva(TipoPendiente.TEXTO, opcion.texto).copy(mensaje = mensaje, opcion = n))
    }

    /** Manda un fichero. Va a la cola, como [escribe]. */
    suspend fun manda(adjunto: Adjunto): Result<Unit> = intenta {
        val pie = adjunto.texto?.trim().orEmpty()
        val (tipo, megas) = when (adjunto.tipo) {
            TipoAdjunto.FOTO -> TipoPendiente.FOTO to 10
            TipoAdjunto.PDF -> TipoPendiente.PDF to 5
            TipoAdjunto.VOZ -> TipoPendiente.VOZ to 15
        }
        if (adjunto.datos.isEmpty()) throw rechazo("Ese fichero está vacío.")
        if (adjunto.datos.size > megas shl 20) throw rechazo("Es demasiado grande: como mucho, $megas MB.")
        if (pie.letras() > MAX_PIE) throw rechazo("Es demasiado largo: con un fichero caben 2.000 letras.")
        encola(nueva(tipo, pie).copy(nombre = adjunto.nombre, tamano = adjunto.datos.size.toLong()), adjunto.datos)
    }

    /** Dice dónde estoy, una vez. Va a la cola, como [escribe]. */
    suspend fun ubicacion(lat: Double, lon: Double): Result<Unit> =
        intenta { encola(nueva(TipoPendiente.UBICACION, "").copy(lat = lat, lon = lon)) }

    /** Para un turno. Necesita red, como las tres siguientes. */
    suspend fun para(turno: Long): Result<Unit> = sobre("chat.stop") { put("turn", turno) }

    /** Vuelve a intentar un turno de [ErrorTurno.reintentable]. */
    suspend fun reintenta(turno: Long): Result<Unit> = sobre("chat.retry") { put("turn", turno) }

    /** Confirma o niega una [Pregunta]. Cómo queda se ve en la página. */
    suspend fun contesta(pregunta: String, si: Boolean): Result<Unit> = sobre("chat.answer") {
        put("ask", pregunta)
        put("yes", si)
    }

    /** Pulsa un [Boton]. Lo que devuelve se enseña en el sitio del aviso: puede ser otra pregunta, con sus botones. */
    suspend fun pulsa(dato: String): Result<AvisoChat> = withContext(NonCancellable) {
        intenta { entiende(AvisoChat.serializer(), pide("chat.action") { put("data", dato) }) }
    }

    /**
     * Un chat nuevo. [borra]: lo de antes se quita del servidor y de aquí; si no, se sigue viendo, detrás de una raya.
     * Necesita red, y con algo sin mandar no se hace: dejarlo para luego se llevaría lo que se hable entre medias.
     */
    suspend fun empieza(borra: Boolean): Result<Unit> = withContext(NonCancellable) {
        intenta {
            val v = enLocal {
                val v = vinculo.value ?: throw desvinculado()
                carga()
                if (vaciando) throw rechazo("Un momento, que ya se está haciendo.")
                if (cola.isNotEmpty()) throw rechazo("Hay algo sin mandar. Espera a que salga, o descártalo, y vuelve a probar.")
                vaciando = true // lo que se escriba desde aquí espera: es ya de la conversación nueva
                pinta()
                v
            }
            try {
                val r = entiende(Aceptada.serializer(), pide("chat.clear") { put("keep", !borra) })
                if (borra) enLocal { if (vinculo.value == v) enLimpio(r.seq ?: 0) }
            } catch (a: Averia) {
                throw if (a.fallo == Fallo.ServidorAnterior) rechazo("Tu servidor aún no sabe borrar la conversación. Actualízalo.") else a
            } finally {
                enLocal {
                    vaciando = false
                    pinta()
                }
                hayQueMandar.update { it + 1 }
                hayQuePedir.update { it + 1 }
            }
        }
    }

    /** Pone otra vez en la cola, al final, algo RECHAZADO. */
    suspend fun reenvia(id: String): Result<Unit> = intenta {
        withContext(NonCancellable) {
            enLocal {
                carga()
                val e = cola.find { it.id == id && it.motivo != null } ?: return@enLocal
                // Con otro id: con el mismo, el servidor puede volver a decir que no. Una ubicación
                // sigue siendo de cuando era.
                val otra = e.copy(
                    id = UUID.randomUUID().toString(), motivo = null, fallos = 0,
                    cuando = if (e.tipo == TipoPendiente.UBICACION) e.cuando else reloj.millis(),
                )
                enDisco { guardaCola(cola - e + otra) }
                cola = cola - e + otra
                pinta()
            }
        }
        hayQueMandar.update { it + 1 }
    }

    /** Quita algo RECHAZADO, con su fichero. */
    suspend fun descarta(id: String): Unit = withContext(NonCancellable) {
        enLocal {
            carga()
            cambiaCola(cola.filterNot { it.id == id && it.motivo != null })
            pinta()
        }
    }

    /** Lo que hay en la caja sin mandar, cifrado: actualizar la app se lleva lo que solo está en la pantalla. Uno, y en blanco no hay ninguno. */
    suspend fun guardaBorrador(texto: String) = enLocal {
        if (vinculo.value == null) return@enLocal
        val b = if (texto.isBlank()) ByteArray(0) else json.encodeToString(AMedias.serializer(), AMedias(reloj.millis(), texto)).toByteArray()
        siSePuede { almacen.guarda(BORRADOR, b) }
    }

    suspend fun borrador(): String? = enLocal { aMedias()?.takeUnless { it.viejo() }?.texto }

    /** Una semana después de la última letra, fuera. true: se acaba de borrar. */
    suspend fun caducaBorrador(): Boolean = enLocal {
        if (aMedias()?.viejo() != true) return@enLocal false
        siSePuede { almacen.guarda(BORRADOR, ByteArray(0)) }
        true
    }

    private fun aMedias(): AMedias? = almacen.lee(BORRADOR)?.let { runCatching { json.decodeFromString(AMedias.serializer(), it.decodeToString()) }.getOrNull() }

    private fun AMedias.viejo() = reloj.millis() - de >= DURA_BORRADOR

    /** En segundo plano: manda la cola y espera a que no quede nada en marcha, 5 minutos como mucho. */
    @OptIn(ExperimentalCoroutinesApi::class)
    suspend fun esperaRespuesta(): Respuesta {
        withTimeoutOrNull(PLAZO_FONDO) {
            // Si se abre el chat, sigue él; si se cierra antes de que acabe, otra vez aquí.
            mirando.mapLatest { n -> if (n == 0) hastaQueAcabe() else estado.first { !it.enMarcha } }.first()
        }
        return withContext(NonCancellable) { enLocal { loNuevo() } }
    }

    /** Ya se ha borrado todo, con el candado cogido. */
    internal fun olvida() {
        leido = true
        arriba = emptyList()
        pagina = emptyList()
        cola = emptyList()
        seq = 0
        haciendo = null
        antes = null
        falta = null
        de = null
        cargando = false
        fallo = null
        saliendo = null
        visto = 0
        vistas = emptySet()
        vaciando = false
        pinta()
    }

    // ---- Pedir y mandar ----

    private suspend fun corre(v: Vinculo): Unit = withContext(Dispatchers.Default) {
        enLocal { mira() }
        motor.withLock {
            enLocal {
                cargando = true
                fallo = null
                pinta()
            }
            coroutineScope {
                launch { mandaSiempre(v) }
                pideSiempre(v)
            }
        }
    }

    private suspend fun hastaQueAcabe() {
        val v = vinculo.value ?: return
        val hechas = respuestas.value
        enLocal {
            fallo = null
            seguidos.value = 0
            pinta()
        }
        coroutineScope {
            val trabajo = launch { corre(v) }
            // Con lo guardado no basta: puede no saber lo último. Si no se llega, ya se volverá a llamar.
            combine(estado, respuestas, vinculo, seguidos) { e, n, w, f ->
                w != v || f >= SE_RINDE || (n > hechas && !e.enMarcha)
            }.first { it }
            trabajo.cancel()
        }
    }

    private suspend fun pideSiempre(v: Vinculo): Unit = hayQuePedir.collectLatest {
        var espera = PRONTO
        var entera = true
        while (true) {
            val empieza = System.nanoTime()
            try {
                val cambia = pidePagina(v, entera)
                entera = false
                espera = PRONTO
                // El servidor puede no querer esperar (se está parando, o ya hay muchas): sin prisas.
                if (!cambia && System.nanoTime() - empieza < 1_000_000_000) delay(PRONTO)
            } catch (a: Averia) {
                if (a.fallo == Fallo.Desvinculado) return@collectLatest
                enLocal {
                    if (vinculo.value == v) {
                        // Demasiadas peticiones es cosa de un momento: la primera vez no se dice.
                        fallo = a.fallo.takeUnless { it == Fallo.Limite && de != null && seguidos.value == 0 }
                        cargando = false
                        pinta()
                        seguidos.update {
                            when {
                                a.definitiva || a.fallo == Fallo.ServidorAnterior -> NO_HAY_CHAT
                                a.fallo == Fallo.SinRed -> SE_RINDE
                                it >= SE_RINDE -> SE_RINDE
                                else -> it + 1
                            }
                        }
                    }
                }
                delay(maxOf(espera.inWholeMilliseconds, a.pausa()))
                espera = minOf(espera * 2, TARDE)
            }
        }
    }

    /** true: hay algo nuevo. */
    private suspend fun pidePagina(v: Vinculo, entera: Boolean): Boolean {
        var hechas = emptySet<String>()
        var deAntes = 0
        val cuerpo = enLocal {
            deAntes = borradas
            hechas = cola.filter { it.hecha }.mapTo(HashSet()) { it.id }
            buildJsonObject {
                if (entera) return@buildJsonObject
                put("seq", seq)
                haciendo?.let { h ->
                    putJsonObject("doing") {
                        put("turn", h.turno)
                        h.texto?.let { put("text", it) }
                    }
                }
                put("wait", ESPERA_LARGA)
            }
        }
        val r = entiende(PaginaChat.serializer(), llama { sesion.manda("asistente/chat.get", cuerpo.enCuerpo(), plazo = PLAZO_ESPERA) })
        return enLocal {
            if (vinculo.value != v) throw desvinculado()
            if (borradas != deAntes) return@enLocal true // trae lo que se acaba de borrar
            val cambia = r.elementos != null || r.haciendo != haciendo
            val vuelve = fallo != null
            r.elementos?.conSuHora()?.let { nueva ->
                conservaArriba(nueva, r.antes)
                pagina = nueva
                falta = r.falta
            }
            seq = r.seq
            haciendo = r.haciendo
            de = reloj.instant()
            cargando = false
            fallo = null
            // Lo que el servidor ya tenía al pedirla está en ella, o ha quedado más arriba.
            quitaVistas(hechas)
            if (r.elementos != null) {
                if (mirando.value > 0) apuntaVisto()
                guardaPagina()
            }
            pinta()
            seguidos.value = 0
            respuestas.update { it + 1 }
            if (r.elementos != null || vuelve) hayQueMandar.update { it + 1 }
            cambia
        }
    }

    private fun Averia.pausa() = (espera ?: 0).coerceAtMost(MAX_ESPERA)
    private var quieto = 0L

    private suspend fun mandaSiempre(v: Vinculo) {
        var espera = PRONTO
        var pedida = false
        while (true) {
            delay(quieto) // ni escribiendo otra cosa: lo ha pedido el servidor
            quieto = 0
            val hasta = hayQueMandar.value
            if (vacia(v)) {
                hayQueMandar.first { it != hasta }
                espera = PRONTO
                pedida = false
            } else {
                // Sin red, la espera larga puede tardar en enterarse: que lo mire ya, una vez.
                if (!pedida) hayQuePedir.update { it + 1 }
                pedida = true
                val avisan = withTimeoutOrNull(espera) { hayQueMandar.first { it != hasta } } != null
                espera = if (avisan) PRONTO else minOf(espera * 2, TARDE)
            }
        }
    }

    /** En orden. false: hay que probar otra vez dentro de un rato. */
    private suspend fun vacia(v: Vinculo): Boolean {
        while (true) {
            val e = enLocal {
                cola.firstOrNull { it.sale }?.takeIf { vinculo.value == v && !vaciando }?.also {
                    saliendo = it.id
                    pinta()
                }
            } ?: return true
            var no: PorSalir? = null
            try {
                val r = entiende(Aceptada.serializer(), llama { sal(e) })
                acaba(v, e.copy(hecha = true, seq = r.seq, hueco = null, texto = r.texto.takeIf { e.tipo == TipoPendiente.VOZ } ?: e.texto))
                if (estado.value.fallo != null) hayQuePedir.update { it + 1 } // hay red
            } catch (a: Averia) {
                quieto = a.pausa()
                val nunca = a.definitiva && a.codigo !in SE_REPITEN
                // Un 500 puede ser de un momento, pero no va a parar a las demás para siempre. Lo
                // demás, tampoco si al servidor se llega: es esto lo que no pasa.
                val responde = estado.value.run { fallo == null && !cargando }
                val fallos = if (a.estado == 500 || responde && a.fallo == Fallo.ServidorCaido) e.fallos + 1 else e.fallos
                no = e.copy(fallos = fallos, motivo = if (nunca || fallos >= MAX_FALLOS) a.mensaje.ifBlank { a.fallo.texto } else null)
                acaba(v, no)
                if (no.sale) return false
            } finally {
                withContext(NonCancellable) {
                    enLocal {
                        saliendo = null
                        pinta()
                    }
                }
            }
        }
    }

    private suspend fun acaba(v: Vinculo, e: PorSalir) = enLocal {
        if (vinculo.value != v) return@enLocal
        saliendo = null
        cambiaCola(cola.map { if (it.id == e.id) e else it })
        quitaVistas(emptySet())
        pinta()
    }

    private suspend fun sal(e: PorSalir): String {
        val hace = (reloj.millis() - e.cuando) / 1000
        if (e.tipo == TipoPendiente.UBICACION) {
            if (hace > DE_AHORA.seconds) throw rechazo("Esa ubicación ya es vieja. Compártela otra vez.")
            return sesion.pide("asistente/chat.location", buildJsonObject {
                put("lat", e.lat)
                put("lon", e.lon)
                put("id", e.id)
            })
        }
        if (e.hueco == null) return sesion.pide("asistente/chat.send", buildJsonObject {
            put("id", e.id)
            if (e.mensaje != null) {
                put("message", e.mensaje)
                put("option", e.opcion)
            } else put("text", e.texto)
            if (hace > 0) put("ago", hace)
        })
        val datos = enLocal { almacen.lee(fichero(e.hueco)) } ?: throw rechazo("El fichero ya no está en el móvil. Elígelo otra vez.")
        val (tipo, clase, nombre) = when (e.tipo) {
            TipoPendiente.PDF -> Triple("pdf", "application/pdf", "documento.pdf")
            TipoPendiente.VOZ -> Triple("voz", "audio/ogg", "voz.ogg")
            else -> Triple("foto", "image/jpeg", "foto.jpg")
        }
        val cuerpo = MultipartBody.Builder().setType(MultipartBody.FORM)
            .addFormDataPart("id_cliente", e.id)
            .addFormDataPart("tipo", tipo)
        if (hace > 0) cuerpo.addFormDataPart("hace", hace.toString())
        if (e.texto.isNotEmpty()) cuerpo.addFormDataPart("texto", e.texto)
        cuerpo.addFormDataPart("fichero", e.nombre ?: nombre, datos.toRequestBody(clase.toMediaType()))
        return sesion.manda("asistente/chat.attach", cuerpo.build(), plazo = PLAZO_FICHERO)
    }

    /**
     * Un cambio que se pide con red. Se hace aunque quien lo pulsa se vaya sin esperar. Haya ido
     * bien o mal, la página puede no enterarse sola.
     */
    private suspend fun sobre(op: String, cuerpo: JsonObjectBuilder.() -> Unit): Result<Unit> = withContext(NonCancellable) {
        intenta {
            try {
                pide(op, cuerpo)
                Unit
            } finally {
                hayQuePedir.update { it + 1 }
            }
        }
    }

    private suspend fun pide(op: String, cuerpo: JsonObjectBuilder.() -> Unit): String =
        llama { sesion.pide("asistente/$op", buildJsonObject(cuerpo)) }

    /** Un 404 es que el servidor ha vuelto a una versión sin esto: no es un no a lo que hay en la cola. */
    private suspend fun llama(hace: suspend () -> String): String =
        try {
            hace()
        } catch (a: Averia) {
            throw if (a.estado == 404 && a.definitiva) Averia(Fallo.ServidorAnterior, a.estado, a.codigo) else a
        }

    // ---- La cola, con el candado cogido ----

    private fun nueva(tipo: TipoPendiente, texto: String) = PorSalir(UUID.randomUUID().toString(), tipo, texto, reloj.millis())

    private suspend fun encola(e: PorSalir, datos: ByteArray? = null) {
        withContext(NonCancellable) {
            enLocal {
                if (vinculo.value == null) throw desvinculado()
                carga()
                // Un botón pulsado dos veces es uno.
                if (e.mensaje != null && cola.any { it.mensaje == e.mensaje && it.motivo == null }) return@enLocal
                val quedan = cola.filter { !it.hecha }
                if (quedan.size >= MAX_COSAS || quedan.sumOf { it.tamano } + e.tamano > MAX_BYTES) {
                    throw rechazo("Ya hay demasiado por mandar. Espera a que salga, o descarta lo que no haya salido.")
                }
                val hueco = datos?.let { (0 until MAX_COSAS).first { h -> cola.none { it.hueco == h } } }
                val con = cola + e.copy(hueco = hueco)
                enDisco {
                    try {
                        if (hueco != null) almacen.guarda(fichero(hueco), datos)
                        guardaCola(con)
                    } catch (x: Exception) {
                        hueco?.let(::borra)
                        throw x
                    }
                }
                cola = con
                pinta()
            }
        }
        hayQueMandar.update { it + 1 }
    }

    /**
     * Sin sitio en el disco sigue bien aquí; al abrir otra vez se repetiría, y el servidor lo sabe
     * por el id. Para repetirlo hace falta su fichero: solo se borra si la lista ya no lo nombra.
     */
    private fun cambiaCola(nueva: List<PorSalir>) {
        if (nueva == cola) return
        val sobran = cola.mapNotNull { it.hueco } - nueva.mapNotNull { it.hueco }.toSet()
        cola = nueva
        siSePuede {
            guardaCola(nueva)
            sobran.forEach(::borra)
        }
    }

    private fun guardaCola(c: List<PorSalir>) = almacen.guarda(POR_SALIR, json.encodeToString(formaCola, c).toByteArray())

    private fun borra(hueco: Int) = siSePuede { almacen.guarda(fichero(hueco), ByteArray(0)) }

    /** Quita lo que ya se ve en la página, y [tambien]. */
    private fun quitaVistas(tambien: Set<String>) {
        val mios = pagina.mapNotNullTo(HashSet()) { it.mensaje?.cliente }
        cambiaCola(cola.filterNot { it.id in mios || it.id in tambien || (it.seq != null && it.seq <= seq) })
    }

    // ---- Lo que se ve, con el candado cogido ----

    private fun carga() {
        if (leido) return
        leido = true
        almacen.lee(PAGINA)?.let { b ->
            runCatching { json.decodeFromString(PaginaGuardada.serializer(), b.decodeToString()) }.getOrNull()?.let {
                pagina = it.elementos
                antes = it.antes
                falta = it.falta
                de = Instant.ofEpochMilli(it.de)
                visto = it.visto
                vistas = it.vistas
            }
        }
        val guardada = almacen.lee(POR_SALIR)?.let { runCatching { json.decodeFromString(formaCola, it.decodeToString()) }.getOrNull() }
        cola = guardada.orEmpty()
        // Los que quedaran sueltos si se cerró a medias. Si la lista no se ha podido leer, no se sabe cuáles son.
        if (guardada != null) for (h in 0 until MAX_COSAS) if (cola.none { it.hueco == h }) borra(h)
        pinta()
    }

    /** Alguien mira, o no: enseña lo guardado. */
    private fun mira() {
        carga()
        if (mirando.value > 0 && apuntaVisto()) guardaPagina()
    }

    /** La conversación se ha borrado. Lo que haya en la cola es de la nueva. */
    private fun enLimpio(hasta: Long) {
        borradas++
        arriba = emptyList()
        pagina = emptyList()
        seq = hasta
        haciendo = null
        antes = null
        de = reloj.instant()
        guardaPagina()
        pinta()
    }

    private fun guardaPagina() {
        val cuando = de ?: return
        // Lo de arriba no se guarda: lo anterior vuelve a empezar en la página.
        val p = PaginaGuardada(cuando.toEpochMilli(), pagina, if (arriba.isEmpty()) antes else primero(pagina), falta, visto, vistas)
        siSePuede { almacen.guarda(PAGINA, json.encodeToString(PaginaGuardada.serializer(), p).toByteArray()) }
    }

    /** La página se ha movido: lo que ya no cabe en ella se queda arriba, si va justo antes. */
    private fun conservaArriba(nueva: List<Elemento>, masAntes: Long?) {
        val desde = primero(nueva)
        val todo = junta(arriba, pagina)
        val corte = if (desde == null || masAntes == null) -1 else todo.indexOfFirst { it.mensaje?.id == desde }
        var a = if (corte > 0) todo.take(corte).deAntes() else emptyList()
        if (nueva.any { it.raya != null }) a = a.dropLastWhile { it.raya != null }
        if (a.none { it.mensaje != null }) {
            a = emptyList()
            antes = masAntes
        }
        arriba = a
    }

    /** Con las horas que hay que comparar con el reloj de este móvil, que puede ir adelantado o atrasado. */
    private fun List<Elemento>.conSuHora(): List<Elemento> {
        val adelanta = sesion.adelanta
        return map { e -> e.pregunta?.let { e.copy(pregunta = it.copy(caduca = it.caduca - adelanta)) } ?: e }
    }

    /** true: hay algo que no se había visto. */
    private fun apuntaVisto(): Boolean {
        val ultimo = pagina.mapNotNull { it.mensaje?.id }.maxOrNull() ?: 0
        val preguntas = pagina.mapNotNullTo(HashSet()) { e -> e.pregunta?.takeIf { it.estado == "pendiente" }?.id }
        if (ultimo == visto && preguntas == vistas) return false
        visto = ultimo
        vistas = preguntas
        return true
    }

    private fun loNuevo(): Respuesta {
        carga()
        val ahora = reloj.instant()
        val pregunta = pagina.mapNotNull { it.pregunta }.lastOrNull { it.sinContestar(ahora) && it.id !in vistas }
        val dicho = pagina.mapNotNull { it.mensaje }.lastOrNull { !it.mio && it.id > visto }
        // Lo que pregunta lleva importes y nombres, y esto acaba en una notificación.
        val texto = if (pregunta != null) "Toca para leer lo que te pregunta." else dicho?.texto?.seguido()
        if (apuntaVisto()) guardaPagina()
        return Respuesta(texto?.ifBlank { null }, pregunta != null, quedan = estado.value.enMarcha && seguidos.value != NO_HAY_CHAT)
    }

    private fun pinta() {
        enPantalla.value = EstadoChat(
            elementos = junta(arriba, pagina),
            pendientes = cola.map {
                val estado = when {
                    it.motivo != null -> EstadoPendiente.RECHAZADO
                    it.hecha || it.id == saliendo -> EstadoPendiente.SUBIENDO
                    else -> EstadoPendiente.EN_COLA
                }
                Pendiente(it.id, it.texto, it.tipo, it.nombre, it.tamano, estado, it.motivo)
            },
            haciendo, antes, falta, de, cargando, fallo, vaciando,
        )
    }

    private suspend fun <R> enLocal(hace: () -> R): R = local.withLock { withContext(Dispatchers.IO) { hace() } }
}

private fun String.letras() = codePointCount(0, length)

private fun primero(l: List<Elemento>): Long? = l.firstNotNullOfOrNull { it.mensaje?.id }

/** Dos trozos seguidos, sin repetir la raya del día. */
private fun junta(a: List<Elemento>, b: List<Elemento>): List<Elemento> {
    val dia = a.lastOrNull { it.dia != null }?.dia
    return a + if (dia != null && b.firstOrNull()?.dia == dia) b.drop(1) else b
}

/** Lo que vale de un trozo que ya no es la página: las órdenes van todas en ella, y nada de aquí está en marcha. */
private fun List<Elemento>.deAntes(): List<Elemento> {
    val l = filter { it.orden == null && it.espera == null }
    return l.filterIndexed { i, e -> e.dia == null || (i < l.lastIndex && l[i + 1].dia == null) }
}

private fun List<Bloque>.seguido(): String =
    joinToString("\n") { b -> (if (b.b == "li") "• " else "") + b.t.joinToString("") { it.v } }
