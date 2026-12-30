package io.github.odps.homeserver.ui

import io.github.odps.homeserver.nucleo.DossierCandidatura
import io.github.odps.homeserver.nucleo.DossierEstado
import io.github.odps.homeserver.nucleo.DossierInicio
import io.github.odps.homeserver.nucleo.DossierOferta
import io.github.odps.homeserver.nucleo.DossierRequisito
import java.time.LocalDate
import java.time.format.DateTimeFormatter
import java.time.temporal.ChronoUnit
import java.util.Locale
import okhttp3.HttpUrl.Companion.toHttpUrlOrNull

// Cómo se cuenta Dossier. Sin Android: se prueba en el PC.

private val es: Locale = Locale.forLanguageTag("es-ES")
private val corta = DateTimeFormatter.ofPattern("d MMM", es)
private val cortaConAno = DateTimeFormatter.ofPattern("d MMM yyyy", es)

/** Uno que no se conoce, tal cual: Dossier puede ir por delante. */
fun estadoDossier(estado: String) = when (estado) {
    DossierEstado.BORRADOR -> "Borrador"
    DossierEstado.ENVIADA -> "Enviada"
    DossierEstado.REVISION -> "En revisión"
    DossierEstado.ENTREVISTA -> "Entrevista"
    DossierEstado.OFERTA -> "Oferta"
    DossierEstado.ACEPTADA -> "Aceptada"
    DossierEstado.RECHAZADA -> "Rechazada"
    DossierEstado.DESCARTADA -> "Descartada por ti"
    DossierEstado.SIN_RESPUESTA -> "Sin respuesta"
    else -> estado
}

private fun grupo(estado: String) = when (estado) {
    DossierEstado.BORRADOR -> "Borradores"
    DossierEstado.ENVIADA -> "Enviadas"
    DossierEstado.ENTREVISTA -> "En entrevistas"
    DossierEstado.OFERTA -> "Con oferta"
    DossierEstado.ACEPTADA -> "Aceptadas"
    DossierEstado.RECHAZADA -> "Rechazadas"
    DossierEstado.DESCARTADA -> "Descartadas por ti"
    else -> estadoDossier(estado)
}

fun puestoDossier(puesto: String, titulo: String = "") = puesto.ifBlank { titulo }.ifBlank { "Sin título" }

fun DossierCandidatura.enMarcha() = estado in DossierEstado.EN_MARCHA || estado !in DossierEstado.TODOS

/** Por estados, y primero lo que está más cerca. */
fun gruposDossier(todas: List<DossierCandidatura>, enMarcha: Boolean): List<Pair<String, List<DossierCandidatura>>> {
    val orden = if (enMarcha) DossierEstado.EN_MARCHA.reversed()
    else listOf(DossierEstado.ACEPTADA, DossierEstado.SIN_RESPUESTA, DossierEstado.RECHAZADA, DossierEstado.DESCARTADA)
    return todas.filter { it.enMarcha() == enMarcha }.groupBy { it.estado }
        .toSortedMap(compareBy({ orden.indexOf(it).let { i -> if (i < 0) orden.size else i } }, { it })).map { (e, c) -> grupo(e) to c }
}

/** Lo que manda en la portada: lo que está más cerca. */
fun fraseDossier(v: DossierInicio): String {
    fun son(estado: String) = v.candidaturas.count { it.estado == estado }
    fun frase(n: Int, una: String, varias: String) = if (n == 0) null else if (n == 1) una else "$n $varias"
    return frase(son(DossierEstado.OFERTA), "Te han hecho una oferta", "empresas te han hecho una oferta")
        ?: frase(son(DossierEstado.ENTREVISTA), "Una entrevista en marcha", "entrevistas en marcha")
        ?: frase(son(DossierEstado.REVISION), "Están mirando una", "en revisión")
        ?: frase(son(DossierEstado.ENVIADA), "Una enviada, a la espera", "enviadas, a la espera")
        ?: frase(v.ofertas.orEmpty().size, "Una oferta por validar", "ofertas por validar")
        ?: frase(son(DossierEstado.BORRADOR), "Un borrador a medias", "borradores a medias")
        ?: "Nada en marcha"
}

/** «hoy», «hace 5 días» o, si hace más, «20 dic». Lo que no se entiende, tal cual. */
fun movidaDossier(dia: String, hoy: LocalDate): String {
    val d = runCatching { LocalDate.parse(dia) }.getOrNull() ?: return dia
    return when (val n = ChronoUnit.DAYS.between(d, hoy)) {
        0L -> "hoy"
        1L -> "ayer"
        in 2..13 -> "hace $n días"
        else -> diaDossier(d, hoy)
    }
}

private fun diaDossier(d: LocalDate, hoy: LocalDate) = (if (d.year == hoy.year || ChronoUnit.DAYS.between(hoy, d) in 0..60) corta else cortaConAno).format(d)

fun plazoDossier(hasta: String?, hoy: LocalDate): String? {
    val d = runCatching { LocalDate.parse(hasta) }.getOrNull() ?: return null
    return when (ChronoUnit.DAYS.between(hoy, d)) {
        0L -> "El plazo acaba hoy"
        1L -> "El plazo acaba mañana"
        else -> if (d < hoy) "El plazo acabó el ${diaDossier(d, hoy)}" else "Plazo hasta el ${diaDossier(d, hoy)}"
    }
}

fun faseDossier(o: DossierOferta) = when (o.fase) {
    "needs-you" -> when (o.dudas) {
        0 -> "Falta algo que contestar en la web"
        1 -> "Falta contestar una pregunta en la web"
        else -> "Falta contestar ${o.dudas} preguntas en la web"
    }
    "ready" -> "Lista para que la mires"
    "failed" -> "No se ha podido preparar. Míralo en la web"
    "preparing", "queued" -> "Preparándose"
    else -> null
}

/** «Cubres 5 de 8, y 1 a medias». */
fun cubreDossier(pide: List<DossierRequisito>): String {
    val medias = pide.count { it.resultado == "partial" }
    return "Cubres ${pide.count { it.resultado == "covered" }} de ${pide.size}" + if (medias > 0) ", y $medias a medias" else ""
}

fun requisitoDossier(r: DossierRequisito): String = listOfNotNull(
    "Imprescindible".takeIf { r.imprescindible },
    when (r.resultado) {
        "covered" -> "Lo cubres"
        "partial" -> "A medias"
        "gap" -> "No sale en tu perfil" // que no es lo mismo que no tenerlo
        else -> null
    },
    r.nota?.ifBlank { null },
).joinToString(" · ")

/** De quién es una dirección, para decirlo antes de abrirla. */
fun sitioDossier(url: String): String? = url.toHttpUrlOrNull()?.host?.removePrefix("www.")

/** Como se llama la copia que se guarda. La empresa la escribe otro: solo letras y números. */
fun ficheroDossier(doc: String, empresa: String): String {
    val de = empresa.map { if (it.isLetterOrDigit()) it else ' ' }.joinToString("").trim().replace(Regex(" +"), " ").take(40).trim()
    return listOf(documentoDossier(doc), de).filter { it.isNotEmpty() }.joinToString(" - ") + ".pdf"
}

fun documentoDossier(doc: String) = if (doc == "letter") "Carta" else "Currículum"
