package io.github.odps.homeserver.nucleo

import java.time.Duration
import kotlinx.coroutines.Job
import kotlinx.coroutines.coroutineScope
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.job
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.put

private const val MARCA = "application.mark"
private const val MAX_FICHAS = 20 // cada una lleva el texto de su oferta
private val ESPERA_PDF = Duration.ofSeconds(120) // lo imprime en ese momento, y puede haber cola

/** Los estados que tiene para él una candidatura, del principio al final. Puede llegar otro: vale tal cual. */
object DossierEstado {
    const val BORRADOR = "draft"
    const val ENVIADA = "sent"
    const val REVISION = "screening"
    const val ENTREVISTA = "interview"
    const val OFERTA = "offer"
    const val ACEPTADA = "accepted"
    const val RECHAZADA = "rejected"
    const val DESCARTADA = "declined"
    const val SIN_RESPUESTA = "no_response"
    val EN_MARCHA = listOf(BORRADOR, ENVIADA, REVISION, ENTREVISTA, OFERTA)
    val TODOS = EN_MARCHA + listOf(ACEPTADA, RECHAZADA, DESCARTADA, SIN_RESPUESTA)
}

@Serializable
data class DossierInicio(
    /** Lo que se ha movido más tarde, primero. */
    @SerialName("applications") val candidaturas: List<DossierCandidatura> = emptyList(),
    @SerialName("more") val hayMas: Boolean = false,
    /** En el orden en que hay que mirarlas. null: este Dossier aún no las da. */
    @SerialName("offers") val ofertas: List<DossierOferta>? = null,
    /** Las da, pero esta vez no han llegado: [ofertas] son las de antes. */
    @SerialName("offers_failed") val sinOfertas: Boolean = false,
)

@Serializable
data class DossierCandidatura(
    val id: String,
    @SerialName("title") val titulo: String = "",
    @SerialName("role") val puesto: String = "",
    @SerialName("company") val empresa: String = "",
    @SerialName("location") val sitio: String = "",
    @SerialName("status") val estado: String = "",
    /** AAAA-MM-DD, o nada si acaba de llegar de las ofertas. */
    @SerialName("updated") val movida: String = "",
)

/** Una que ha preparado Dossier y espera el visto bueno. Lo que dice sale en parte de la oferta: es texto de fuera. */
@Serializable
data class DossierOferta(
    /** El de su candidatura. */
    val id: String,
    @SerialName("title") val titulo: String = "",
    @SerialName("company") val empresa: String = "",
    /** De 1 a 10. null: no se puede juzgar. */
    @SerialName("score") val nota: Int? = null,
    @SerialName("verdict") val porque: String = "",
    @SerialName("warnings") val avisos: List<String> = emptyList(),
    /** «needs-you», «ready», «failed», «preparing» o «queued». */
    @SerialName("stage") val fase: String = "",
    @SerialName("closed") val cerrada: Boolean = false,
    @SerialName("deadline") val hasta: String? = null,
    @SerialName("apply_url") val web: String = "",
    @SerialName("questions") val dudas: Int = 0,
)

@Serializable
data class DossierFicha(
    val id: String,
    @SerialName("title") val titulo: String = "",
    @SerialName("role") val puesto: String = "",
    @SerialName("company") val empresa: String = "",
    @SerialName("location") val sitio: String = "",
    @SerialName("status") val estado: String = "",
    @SerialName("mode") val modalidad: String = "",
    @SerialName("salary") val sueldo: String = "",
    @SerialName("posting_url") val web: String = "",
    /** Lo ha escrito la empresa. */
    @SerialName("posting") val oferta: String = "",
    @SerialName("requirements") val pide: List<DossierRequisito> = emptyList(),
    /** Los PDF que hay: «resume» y «letter». */
    @SerialName("documents") val documentos: List<String> = emptyList(),
)

@Serializable
data class DossierRequisito(
    @SerialName("text") val texto: String,
    /** «covered», «partial» o «gap», que es que no sale en el perfil. */
    @SerialName("result") val resultado: String = "",
    @SerialName("must") val imprescindible: Boolean = false,
    @SerialName("note") val nota: String? = null,
)

/** El PDF que se está viendo; sin [datos] ni [fallo], se está preparando. */
class DossierPdf internal constructor(val id: String, val doc: String, val datos: ByteArray? = null, val fallo: Fallo? = null)

@Serializable
private class SobreFicha(val application: DossierFicha)

/**
 * El seguimiento de Dossier. Nada de aquí envía nada a nadie: marcar una como enviada solo apunta que
 * la persona ya lo ha hecho. Contrato: `api/fixtures/dossier/`.
 */
class Dossier internal constructor(casa: Homeserver) : AppConCola(casa, "dossier", sonda = "home.get") {
    /** Con [Fallo.NoEsta], esta cuenta no tiene Dossier. */
    val inicio: Lectura<DossierInicio> = lectura("inicio", DossierInicio.serializer(), ::con) {
        val v = siLaTiene { pide("home.get", DossierInicio.serializer()) }
        if (v.sinOfertas) v.copy(ofertas = inicio.loGuardado()?.ofertas) else v
    }

    val fichas = familia("ficha", DossierFicha.serializer(), MAX_FICHAS, { f, e -> if (e.op == "dossier/$MARCA" && e.cosa == f.id) f.copy(estado = e.texto("status")!!) else f }) { id ->
        siLaTiene { pide("application.get", SobreFicha.serializer(), deUna = true) { put("id", id) }.application }
    }

    /**
     * La pone en [a]; [de] es el estado que se está viendo, y si en el servidor ya no es ese, gana el
     * suyo (queda en [rechazadas], con el código «conflict»). Durante [espera], que ha de ser de menos de un minuto, se puede deshacer: después, Dossier ya habrá apuntado la fecha
     * y guardado el currículum como está, y volver atrás no lo quita.
     */
    suspend fun marca(id: String, de: String, a: String, espera: Duration = Duration.ZERO) {
        escribe(MARCA, id, junta = "", espera = espera) {
            put("id", id)
            put("from", de)
            put("status", a)
        }
    }

    /** Deshace el último cambio: vuelve a [de], como se veía antes de él. false: ya ha salido. */
    suspend fun noMarques(id: String, de: String): Boolean {
        val primero = casa.enLocal { mias().lastOrNull { it.op == "dossier/$MARCA" && it.cosa == id && !it.salio }?.texto("from") }
        if (!deshaz(MARCA, id)) return false
        // Se había juntado con otro que tampoco había salido: aquel se queda.
        if (primero != null && primero != de) marca(id, primero, de)
        return true
    }

    /** Se ha visto lo que no se pudo apuntar de esa candidatura. */
    suspend fun entendido(id: String) = rechazadas.value.filter { it.cosa == id }.forEach { descarta(it.clave) }

    // Sin la app no hay nada que contar, ni que guardar.
    override fun alRechazar(e: Escritura, r: Rechazada): TrasElNo = if (r.codigo == "forbidden") TrasElNo.Tira else super.alRechazar(e, r)

    /** A esta cuenta le han quitado Dossier: se dice así, y [Lectura] borra lo guardado. */
    private suspend fun <T> siLaTiene(baja: suspend () -> T): T = try {
        baja()
    } catch (a: Averia) {
        if (a.estado != 403 || !a.definitiva) throw a // uno que no es nuestro es de algo de en medio: un wifi, el túnel
        throw Averia(Fallo.NoEsta, a.estado, a.codigo, definitiva = true)
    }

    private fun con(v: DossierInicio, e: Escritura): DossierInicio {
        if (e.op != "dossier/$MARCA") return v
        // Ya no existe: no es un fallo, y no queda nada que enseñar.
        if (e.respuesta != null && e.respuesta["application"] !is JsonObject) {
            return v.copy(candidaturas = v.candidaturas.filter { it.id != e.cosa }, ofertas = v.ofertas?.filter { it.id != e.cosa })
        }
        val estado = e.texto("status")!!
        // Una por validar no sale entre las candidaturas hasta que se marca.
        val nueva = v.ofertas?.find { it.id == e.cosa }?.takeIf { v.candidaturas.none { c -> c.id == it.id } }
            ?.let { DossierCandidatura(it.id, puesto = it.titulo, empresa = it.empresa) }
        return v.copy(
            candidaturas = (listOfNotNull(nueva) + v.candidaturas).map { if (it.id == e.cosa) it.copy(estado = estado) else it },
            ofertas = if (estado == DossierEstado.BORRADOR) v.ofertas else v.ofertas?.filter { it.id != e.cosa },
        )
    }

    // ---- Los PDF. Llevan el teléfono y la dirección: solo en memoria, y solo mientras se ven. ----

    private val visor = MutableStateFlow<DossierPdf?>(null)
    @Volatile private var preparando: Job? = null

    /** El que está abierto. */
    val pdf: StateFlow<DossierPdf?> = visor.asStateFlow()

    /** Puede tardar más de un minuto. [cierraPdf] lo deja a medias. */
    suspend fun abrePdf(id: String, doc: String) = coroutineScope {
        cierraPdf()
        preparando = coroutineContext.job
        val este = DossierPdf(id, doc)
        val de = casa.vinculo.value
        visor.value = este
        val r = intenta { casa.ficheros.deOperacion("dossier/application.pdf", ESPERA_PDF) { put("id", id); put("doc", doc) } }
        visor.compareAndSet(este, if (casa.vinculo.value == de) DossierPdf(id, doc, r.getOrNull(), r.fallo()) else null)
        Unit
    }

    fun cierraPdf() {
        visor.value = null
        preparando?.cancel()
        preparando = null
    }
}
