package io.github.odps.homeserver.nucleo

import java.time.Duration
import java.time.LocalDate
import java.time.LocalTime
import java.time.temporal.ChronoUnit
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.update
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.builtins.MapSerializer
import kotlinx.serialization.builtins.serializer
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonObjectBuilder
import kotlinx.serialization.json.decodeFromJsonElement
import kotlinx.serialization.json.put

// Los días («2026-11-02») y las horas («17:00») son siempre los de Madrid y van como vienen: así, además,
// se ordenan solos. Cómo se coloca cada cosa en su día, en AgendaDias.kt.

@Serializable
data class AgendaHoy(
    /** Hoy, para el servidor. Aquí, sin red, vale otro día: manda el reloj del móvil. */
    @SerialName("day") val dia: String = "",
    @SerialName("days") val dias: List<AgendaDia> = emptyList(),
    /** Las pendientes que no se repiten; las que tienen fecha, primero. Y las que se acaban de hacer aquí. */
    @SerialName("tasks") val tareas: List<AgendaTarea> = emptyList(),
    /** Las que no han cabido: están en la web. */
    @SerialName("more_tasks") val mas: Int = 0,
    @SerialName("shipments") val envios: List<AgendaEnvio> = emptyList(),
)

@Serializable
data class AgendaMes(@SerialName("month") val mes: String, @SerialName("days") val dias: List<AgendaDia> = emptyList())

@Serializable
data class AgendaDia(
    @SerialName("day") val dia: String,
    @SerialName("birthdays") val cumples: List<AgendaCumple> = emptyList(),
    @SerialName("entries") val sucesos: List<AgendaSuceso> = emptyList(),
)

@Serializable
data class AgendaCumple(@SerialName("name") val nombre: String, @SerialName("age") val edad: Int? = null)

/** Un evento, o una vez de una tarea que se repite. Aquí solo se ven: se cambian en la web. */
@Serializable
data class AgendaSuceso(
    /** El mismo en todas las veces de lo que se repite. */
    val id: String,
    @SerialName("kind") val clase: String = "event",
    @SerialName("title") val titulo: String,
    @SerialName("day") val dia: String,
    @SerialName("last_day") val ultimo: String? = null,
    /** Sin ella, es de todo el día. */
    @SerialName("start") val empieza: String? = null,
    @SerialName("end") val acaba: String? = null,
    @SerialName("place") val lugar: String? = null,
    @SerialName("notes") val notas: String? = null,
    /** Hay más, en la web. */
    @SerialName("notes_cut") val cortadas: Boolean = false,
    /** Cada cuánto, en palabras. */
    @SerialName("repeats") val repite: String? = null,
    @SerialName("routine") val rutina: Boolean = false,
    /** Su página, para la web. Vacía: aún no ha salido de aquí. */
    @SerialName("path") val ruta: String = "",
) {
    val esTarea get() = clase == "task"
}

@Serializable
data class AgendaTarea(
    val id: String,
    val rev: Long = 0,
    @SerialName("title") val titulo: String,
    @SerialName("day") val dia: String? = null,
    @SerialName("time") val hora: String? = null,
    @SerialName("place") val lugar: String? = null,
    @SerialName("notes") val notas: String? = null,
    /** Hay más en la web, y aquí no se pueden cambiar. */
    @SerialName("notes_cut") val cortadas: Boolean = false,
    @SerialName("done") val hecha: Boolean = false,
    @SerialName("path") val ruta: String = "",
)

@Serializable
data class AgendaEnvio(
    @SerialName("merchant") val tienda: String? = null,
    @SerialName("carrier") val transportista: String? = null,
    /** ordered, shipped, out_for_delivery, problem o pickup; puede haber otros. */
    @SerialName("state") val estado: String,
    @SerialName("expected") val llega: String? = null,
    @SerialName("link") val enlace: String? = null,
)

// Lo que se abre en una hoja se guarda entero, como estaba: así sigue ahí si Android cierra la app, si llega
// al servidor y cambia de id, o si la quitan en otro sitio.
fun AgendaTarea.enTexto(): String = json.encodeToString(AgendaTarea.serializer(), this)
fun AgendaSuceso.enTexto(): String = json.encodeToString(AgendaSuceso.serializer(), this)
fun agendaTarea(texto: String): AgendaTarea = json.decodeFromString(AgendaTarea.serializer(), texto)
fun agendaSuceso(texto: String): AgendaSuceso = json.decodeFromString(AgendaSuceso.serializer(), texto)

/** Lo que se escribe en una hoja, de una tarea o de un evento. */
data class AgendaEscrito(
    val titulo: String,
    val dia: LocalDate? = null,
    val hora: LocalTime? = null,
    /** Solo en una tarea. null: no se tocan. */
    val notas: String? = null,
    /** Solo en un evento, como [lugar]. */
    val acaba: LocalTime? = null,
    val lugar: String = "",
)

/** Algo que no ha podido ser, como para contarlo. */
class AgendaNo(
    val clave: String, val op: String, val titulo: String, val motivo: String, val clase: Clase, val escrito: AgendaEscrito, val ruta: String?,
    /** En un choque, la que hay ahora. */
    val otra: AgendaTarea? = null,
) {
    enum class Clase {
        /** Se puede mandar otra vez. */
        FALLO,

        /** Lo mismo, y era algo nuevo: se puede corregir. */
        ALTA,

        /** Ha cambiado en otro sitio: gana una de las dos. */
        CHOCA,

        /** La han borrado en otro sitio: se puede crear otra vez. */
        BORRADA,

        /** Ahora se repite: solo se cambia en la web. */
        SE_REPITE,
    }
}

/** Hoy y los próximos días, las tareas y los meses. Contrato: `api/fixtures/agenda/`. */
class Agenda internal constructor(casa: Homeserver) : AppConCola(casa, "agenda", sonda = "today.get") {
    val hoy = lectura("hoy", AgendaHoy.serializer(), ::con, vacio = AgendaHoy()) { pide("today.get", AgendaHoy.serializer()) }

    /** Por mes: «2026-11». */
    val meses = familia("mes", AgendaMes.serializer(), tope = 12, ::con, vacio = { AgendaMes(it) }) { m ->
        pide("month.get", AgendaMes.serializer()) { put("month", m) }
    }

    /** Lo que dura el «Deshacer», y lo que esperan a salir las que lo llevan. */
    internal var margen: Duration = Duration.ofSeconds(10)
    private val esperando = MutableStateFlow(emptySet<String>())

    /** Las que aún se pueden deshacer: están por mandar porque así se quiere. */
    val enMargen: StateFlow<Set<String>> = esperando.asStateFlow()

    // Una hecha que ya ha salido no está en la lista: así se ve al momento si se reabre, también tras cerrar la app.
    private var reabiertas: Map<String, AgendaTarea>? = null
    private var deQuien: Vinculo? = null // las de otra cuenta no valen
    private val formaReabiertas = MapSerializer(String.serializer(), AgendaTarea.serializer())

    // ---- Lo que hace la persona ----

    suspend fun anade(x: AgendaEscrito) {
        crea("task.create") { pon(x) }
    }

    suspend fun creaEvento(x: AgendaEscrito) {
        crea("event.create") { ponEvento(x) }
    }

    /** Un evento que aún no ha salido. false: ya ha podido llegar. */
    suspend fun retiraEvento(id: String): Boolean = deshaz("event.create", id)

    /** Sale al acabar el margen: hasta entonces, [reabre] no deja rastro. */
    suspend fun hecha(t: AgendaTarea) = conMargen(t.id) {
        escribe("task.done", t.id, junta = "", espera = margen) {
            put("id", t.id)
            put("done", true)
            put("at", casa.reloj.instant().truncatedTo(ChronoUnit.SECONDS).toString())
        }
    }

    suspend fun reabre(t: AgendaTarea) {
        val id = idDeAhora(t.id)
        casa.enLocal {
            if (casa.vinculo.value == null) return@enLocal
            val estas = lasReabiertas().filterKeys { it in porMandar.value } + (id to t)
            reabiertas = estas
            siSePuede { casa.almacen.guarda("agenda-reabiertas", json.encodeToString(formaReabiertas, estas).toByteArray()) }
        }
        escribe("task.done", t.id, junta = "") {
            put("id", t.id)
            put("done", false)
        }
    }

    private fun lasReabiertas(): Map<String, AgendaTarea> = reabiertas.takeIf { deQuien === casa.vinculo.value }
        ?: casa.almacen.lee("agenda-reabiertas")?.let { runCatching { json.decodeFromString(formaReabiertas, it.decodeToString()) }.getOrNull() }.orEmpty().also {
            reabiertas = it
            deQuien = casa.vinculo.value
        }

    /** Posponer. Solo toca el día y la hora. */
    suspend fun mueve(t: AgendaTarea, dia: LocalDate, hora: LocalTime?) {
        escribe("task.move", t.id, Papel.CAMBIA, junta = "") {
            put("id", t.id)
            put("day", dia.toString())
            put("time", hora?.toString())
        }
    }

    /** Si con la hoja abierta ha salido algo hecho aquí antes, la revisión es otra y lo que se veía, lo mismo: no es un choque. */
    private suspend fun revDe(t: AgendaTarea): Long? {
        val ahora = tarea(idDeAhora(t.id))
        return (if (ahora?.copy(id = t.id, rev = t.rev, ruta = t.ruta) == t) ahora.rev else t.rev).takeIf { it > 0 }
    }

    suspend fun cambia(t: AgendaTarea, x: AgendaEscrito) {
        val rev = revDe(t)
        escribe("task.update", t.id, Papel.CAMBIA, junta = "") {
            put("id", t.id)
            put("if_rev", rev)
            // Las cortadas no se mandan nunca: se perdería el resto.
            pon(x.copy(notas = x.notas.takeIf { !t.cortadas && it?.trim() != t.notas.orEmpty() }))
        }
    }

    /** La deja como estaba en [antes], se haya mandado o no lo que se hizo después. */
    suspend fun comoEstaba(antes: AgendaTarea) {
        val id = idDeAhora(antes.id)
        val ahora = hoy.estado.value.valor?.tareas?.find { it.id == id } ?: return
        cambia(ahora, AgendaEscrito(antes.titulo, antes.dia?.let(LocalDate::parse), antes.hora?.let(LocalTime::parse), antes.notas.orEmpty()))
    }

    /** Con el mismo margen que [hecha], para [devuelve]. */
    suspend fun quita(t: AgendaTarea) = conMargen(t.id) {
        val rev = revDe(t)
        escribe("task.delete", t.id, Papel.QUITA, espera = margen) {
            put("id", t.id)
            put("if_rev", rev)
        }
    }

    /** Lo contrario de [quita]. Si no había llegado a salir de aquí, o ya se ha borrado, es otra igual. */
    suspend fun devuelve(t: AgendaTarea) {
        if (!deshaz("task.delete", t.id)) anade(AgendaEscrito(t.titulo, t.dia?.let(LocalDate::parse), t.hora?.let(LocalTime::parse), t.notas))
    }

    private suspend fun conMargen(id: String, hace: suspend () -> Unit) {
        esperando.update { it + id }
        try {
            hace()
        } finally {
            esperando.update { it - id }
        }
    }

    private fun JsonObjectBuilder.pon(x: AgendaEscrito) {
        put("title", x.titulo.trim())
        put("day", x.dia?.toString())
        put("time", x.hora?.takeIf { x.dia != null }?.toString())
        x.notas?.let { put("notes", it.trim()) }
    }

    private fun JsonObjectBuilder.ponEvento(x: AgendaEscrito) {
        put("title", x.titulo.trim())
        put("day", x.dia.toString())
        put("start", x.hora?.toString())
        put("end", x.acaba?.takeIf { x.hora != null }?.toString())
        put("place", x.lugar.trim().ifEmpty { null })
    }

    // ---- Lo que no ha querido el servidor ----

    override fun alRechazar(e: Escritura, r: Rechazada): TrasElNo = when {
        // En la próxima lista ya no estará: su título y, debajo, sus notas, para crearla otra vez, se quedan aquí.
        r.codigo == "not_found" && e.papel == Papel.CAMBIA -> {
            hoy.carga() // ha podido salir sin haber abierto la agenda
            val suya = tarea(r.cosa)
            TrasElNo.Queda((e.texto("title") ?: suya?.titulo.orEmpty()).replace('\n', ' ') + "\n" + (e.texto("notes") ?: suya?.notas.orEmpty()))
        }
        else -> super.alRechazar(e, r)
    }

    private fun tarea(id: String) = hoy.estado.value.valor?.tareas?.find { it.id == id }

    fun cuenta(r: Rechazada): AgendaNo {
        val borrada = r.codigo == "not_found" && r.op != "task.create" && r.op != "event.create"
        val suya = tarea(r.cosa)
        val suceso = hoy.estado.value.valor?.dias?.firstNotNullOfOrNull { d -> d.sucesos.find { it.id == r.cosa } }
        val otra = r.actual?.let { runCatching { json.decodeFromJsonElement(AgendaTarea.serializer(), it) }.getOrNull() }
        val titulo = (if (borrada) r.motivo.substringBefore('\n') else r.cuerpo.texto("title") ?: suya?.titulo ?: suceso?.titulo ?: otra?.titulo).orEmpty().ifEmpty { "Una tarea" }
        fun hora(campo: String) = r.cuerpo.texto(campo)?.let { runCatching { LocalTime.parse(it) }.getOrNull() }
        return AgendaNo(
            r.clave, r.op, titulo,
            when {
                borrada -> "Ya no está: la habrán borrado en otro sitio. ¿La creas otra vez?"
                r.codigo == "conflict" && otra?.hecha == true -> "La han dado por hecha en otro sitio."
                r.codigo == "conflict" && otra != null -> "Ha cambiado en otro sitio. Ahora es «${otra.titulo}»."
                else -> r.motivo
            },
            when {
                borrada -> AgendaNo.Clase.BORRADA
                r.codigo == "conflict" -> AgendaNo.Clase.CHOCA
                r.campo == "id" -> AgendaNo.Clase.SE_REPITE
                // Si ha podido llegar, no se cambia lo que dice.
                r.op.endsWith(".create") && !r.enDuda -> AgendaNo.Clase.ALTA
                else -> AgendaNo.Clase.FALLO
            },
            AgendaEscrito(
                titulo, r.cuerpo.texto("day")?.let { runCatching { LocalDate.parse(it) }.getOrNull() }, hora("time") ?: hora("start"),
                if (borrada) r.motivo.substringAfter('\n', "").ifEmpty { null } else r.cuerpo.texto("notes"), hora("end"), r.cuerpo.texto("place").orEmpty(),
            ),
            suya?.ruta ?: suceso?.ruta, otra.takeIf { r.codigo == "conflict" },
        )
    }

    /** Un alta rechazada, ya corregida. */
    suspend fun corrige(no: AgendaNo, x: AgendaEscrito) = reintenta(no.clave) { if (no.op == "event.create") ponEvento(x) else pon(x) }

    /** En un choque, gana la de aquí. */
    suspend fun laMia(no: AgendaNo) {
        val rev = rechazadas.value.find { it.clave == no.clave }?.actual?.get("rev")
        reintenta(no.clave) { rev?.let { put("if_rev", it) } }
    }

    suspend fun recrea(no: AgendaNo, x: AgendaEscrito) {
        descarta(no.clave)
        anade(x)
    }

    // ---- Cómo queda con cada cosa ----

    private fun con(v: AgendaHoy, e: Escritura): AgendaHoy {
        if (e.op == "agenda/event.create") {
            val s = suceso(e) ?: return v
            return v.copy(dias = (v.dias + s.suyos().filter { d -> v.dias.none { it.dia == d } }.map { AgendaDia(it) }).sortedBy { it.dia }.con(s))
        }
        val t = (e.respuesta?.get("task") as? JsonObject)?.let { json.decodeFromJsonElement(AgendaTarea.serializer(), it) }
        if (t != null) {
            val esta = v.tareas.find { it.id == t.id }
            return when {
                esta != null -> v.con(t.takeIf { it.rev >= esta.rev } ?: esta)
                t.hecha -> v // se hizo, y la lista ya no la trae
                else -> v.con(t)
            }
        }
        fun cambia(como: (AgendaTarea) -> AgendaTarea) = v.tareas.find { it.id == e.cosa }?.let { v.con(como(it)) } ?: v
        return when (e.op) {
            "agenda/task.create" -> v.con(AgendaTarea(e.cosa!!, titulo = e.texto("title").orEmpty(), dia = e.texto("day"), hora = e.texto("time"), notas = e.texto("notes")?.ifEmpty { null }))
            "agenda/task.update" -> cambia {
                it.copy(titulo = e.texto("title").orEmpty(), dia = e.texto("day"), hora = e.texto("time"), notas = if ("notes" in e.cuerpo) e.texto("notes")?.ifEmpty { null } else it.notas)
            }
            "agenda/task.move" -> cambia { it.copy(dia = e.texto("day"), hora = e.texto("time")) }
            "agenda/task.done" -> when {
                e.respuesta != null -> v.sin(e.cosa) // ya no estaba
                v.tareas.any { it.id == e.cosa } -> cambia { it.copy(hecha = e.si("done")) }
                e.si("done") -> v
                else -> lasReabiertas()[e.cosa]?.let { v.con(it.copy(id = e.cosa!!, hecha = false)) } ?: v
            }
            "agenda/task.delete" -> v.sin(e.cosa)
            else -> v
        }
    }

    private fun con(v: AgendaMes, e: Escritura): AgendaMes {
        if (e.op != "agenda/event.create") return v
        val s = suceso(e) ?: return v
        val faltan = s.suyos().filter { d -> d.startsWith(v.mes) && v.dias.none { it.dia == d } }
        return v.copy(dias = (v.dias + faltan.map { AgendaDia(it) }).sortedBy { it.dia }.con(s))
    }

    private fun AgendaHoy.sin(id: String?) = copy(tareas = tareas.filter { it.id != id })

    private fun AgendaHoy.con(t: AgendaTarea) =
        copy(tareas = (if (tareas.any { it.id == t.id }) tareas.map { if (it.id == t.id) t else it } else tareas + t).sortedWith(porFecha))

    private fun List<AgendaDia>.con(s: AgendaSuceso): List<AgendaDia> {
        val suyos = s.suyos()
        return map { d ->
            if (d.dia !in suyos) d
            else d.copy(sucesos = (d.sucesos.filter { it.id != s.id } + s).sortedWith(compareBy({ it.dia }, { it.empieza.orEmpty() })))
        }
    }

    private fun suceso(e: Escritura): AgendaSuceso? {
        (e.respuesta?.get("event") as? JsonObject)?.let { return json.decodeFromJsonElement(AgendaSuceso.serializer(), it) }
        val dia = e.texto("day")?.let { runCatching { LocalDate.parse(it) }.getOrNull() } ?: return null
        val empieza = e.texto("start")
        // Como el servidor: sin fin, una hora; y si no es posterior, del día siguiente. A medianoche en punto, no.
        val acaba = empieza?.let { e.texto("end") ?: LocalTime.parse(it).plusHours(1).toString() }
        val pasa = acaba != null && acaba <= empieza && acaba != "00:00"
        return AgendaSuceso(
            e.cosa!!, titulo = e.texto("title").orEmpty(), dia = dia.toString(), ultimo = if (pasa) dia.plusDays(1).toString() else null,
            empieza = empieza, acaba = acaba, lugar = e.texto("place"),
        )
    }
}

/** Sin fecha, al final; las de todo el día, antes que las que tienen hora. */
internal val porFecha = compareBy<AgendaTarea>({ it.dia == null }, { it.dia.orEmpty() }, { it.hora.orEmpty() })

private const val MAX_DIAS = 62L

/** Los días que ocupa. Uno larguísimo, los primeros: es para pintarlo mientras no contesta el servidor. */
private fun AgendaSuceso.suyos(): List<String> {
    val d = LocalDate.parse(dia)
    val ultimo = ultimo?.let(LocalDate::parse) ?: d
    return (0..minOf(ChronoUnit.DAYS.between(d, ultimo), MAX_DIAS)).map { d.plusDays(it).toString() }
}
