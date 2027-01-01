package io.github.odps.homeserver.ui

import io.github.odps.homeserver.nucleo.Habito
import io.github.odps.homeserver.nucleo.HabitoDatos
import io.github.odps.homeserver.nucleo.HabitosCada
import io.github.odps.homeserver.nucleo.HabitosPantalla
import io.github.odps.homeserver.nucleo.HabitosTipo
import java.text.Normalizer
import java.time.LocalDate

// Cómo se cuentan los hábitos, en la pantalla y en el widget, y qué vale al crear uno.

val DiasHabitos = listOf("L", "M", "X", "J", "V", "S", "D")
val DiasCortosHabitos = listOf("Lun", "Mar", "Mié", "Jue", "Vie", "Sáb", "Dom")
private val largos = listOf("lunes", "martes", "miércoles", "jueves", "viernes", "sábados", "domingos")

/** «2,5», «8». */
fun numeroHabitos(n: Double): String = n.toBigDecimal().setScale(3, java.math.RoundingMode.HALF_UP).stripTrailingZeros().toPlainString().replace('.', ',')

/** Lo escrito en un campo; null si no es un número. */
fun aNumeroHabitos(texto: String): Double? = texto.trim().takeIf { it.matches(Regex("""\d{1,6}([.,]\d{0,3})?""")) }?.replace(',', '.')?.toDouble()

/** Lo que hace de dibujo: su emoji o su primera letra, aunque el nombre empiece por otra cosa. */
fun dibujoHabito(h: Habito): String = h.emoji ?: h.nombre.find(Char::isLetterOrDigit)?.uppercase() ?: "·"

/** «8 vasos». */
fun metaHabito(h: Habito) = listOfNotNull(numeroHabitos(h.meta), h.unidad).joinToString(" ")

/** «3 de 8 vasos», o null si es de sí o no. */
fun cuantoHabito(h: Habito, dia: LocalDate): String? = if (h.mide) "${numeroHabitos(h.cantidad(dia))} de ${metaHabito(h)}" else null

fun cadaHabito(d: HabitoDatos): String = when (d.cada) {
    HabitosCada.DIA -> "Cada día"
    HabitosCada.SEMANA -> if ((d.veces ?: 1) == 1) "1 vez por semana" else "${d.veces} veces por semana"
    HabitosCada.DIAS -> d.dias.filter { it in 1..7 }.sorted().let { l ->
        if (l.isEmpty()) "Ningún día" else if (l.size == 1) "Los ${largos[l[0] - 1]}" else l.map { DiasHabitos[it - 1] }.let { "${it.dropLast(1).joinToString(", ")} y ${it.last()}" }
    }
}

/** «5 días», «2 semanas». null: no hay racha. */
fun rachaHabito(h: Habito, hoy: LocalDate): String? = h.racha(hoy).takeIf { it > 0 }?.let { n ->
    val cuanta = if (h.semanal) (if (n == 1) "1 semana" else "$n semanas") else if (n == 1) "1 día" else "$n días"
    if (n >= 7 && n == h.mejor(hoy)) "$cuanta, tu mejor racha" else cuanta
}

/** Lo que va bajo el nombre, junto a sus siete días. Vacío en uno de sí o no que toca: ya lo dicen los cuadros. */
fun pieHabito(h: Habito, dia: LocalDate, hoy: LocalDate): String {
    fun lunes(d: LocalDate) = d.minusDays(d.dayOfWeek.value - 1L)
    val cual = if (lunes(dia) == lunes(hoy)) "esta semana" else "esa semana"
    val semana = "${h.hechosEnSemana(dia)} de ${h.porSemana} $cual".takeIf { h.semanal && h.seSabe(lunes(dia)) }
    return listOfNotNull(cuantoHabito(h, dia), semana, cadaHabito(h.datos).takeIf { !h.toca(dia) && semana == null }).joinToString(" · ")
}

/** Lo que se cuenta de él al abrirlo. */
fun sobreHabito(h: Habito, hoy: LocalDate) = listOfNotNull(cadaHabito(h.datos), rachaHabito(h, hoy)?.let { "racha de $it" }).joinToString(" · ")

/** Cómo quedó un día en sus cuadros. */
enum class CuadroHabito { HECHO, A_MEDIAS, PENDIENTE, SIN_HACER, NO_TOCA }

/** Los siete días de la semana de [dia]. */
fun semanaHabito(h: Habito, dia: LocalDate, hoy: LocalDate): List<CuadroHabito> = List(7) { i ->
    val d = dia.minusDays(dia.dayOfWeek.value - 1L - i)
    when {
        h.hecho(d) -> CuadroHabito.HECHO
        h.cantidad(d) > 0 -> CuadroHabito.A_MEDIAS
        d > hoy || d < h.desde || !h.seSabe(d) || !h.toca(d) -> CuadroHabito.NO_TOCA
        d == hoy -> CuadroHabito.PENDIENTE
        h.semanal -> CuadroHabito.NO_TOCA // pudo ser cualquier otro día
        else -> CuadroHabito.SIN_HACER
    }
}

/** «21:30», y también «21.30», «2130» o «9». null: no es una hora. */
fun aHoraHabitos(texto: String): String? {
    val (h, m) = Regex("""(\d{1,2})(?:[:.,]?(\d{2}))?""").matchEntire(texto.trim())?.destructured ?: return null
    val minutos = m.ifEmpty { "0" }.toInt()
    return if (h.toInt() < 24 && minutos < 60) "%02d:%02d".format(h.toInt(), minutos) else null
}

enum class CampoHabito { NOMBRE, EMOJI, OBJETIVO, DIAS }

/** Lo que el servidor no iba a querer, para decirlo también sin red. [otros]: los nombres que ya hay. */
fun fallaHabito(d: HabitoDatos, otros: List<String>): Pair<CampoHabito, String>? {
    val puntos = d.emoji.orEmpty().trim().codePoints().toArray()
    return when {
        d.nombre.none { it.isLetterOrDigit() } -> CampoHabito.NOMBRE to "Ponle un nombre."
        otros.any { sinTildes(it) == sinTildes(d.nombre) } -> CampoHabito.NOMBRE to "Ya tienes un hábito con ese nombre."
        puntos.any { Character.isLetterOrDigit(it) || Character.isWhitespace(it) } || d.emoji.orEmpty().trim().toByteArray().size > 16 ->
            CampoHabito.EMOJI to "Un emoji solo, y de los sencillos."
        d.tipo == HabitosTipo.CANTIDAD && (d.objetivo ?: 0.0) !in 0.001..100_000.0 -> CampoHabito.OBJETIVO to "Pon cuánto quieres hacer al día: un número mayor que cero."
        d.cada == HabitosCada.DIAS && d.dias.isEmpty() -> CampoHabito.DIAS to "Elige qué días."
        else -> null
    }
}

private fun sinTildes(s: String) = Normalizer.normalize(s.trim().lowercase(), Normalizer.Form.NFD).replace(Regex("\\p{M}+"), "").replace(Regex("\\s+"), " ")

/** Una fila del widget. [cuanto]: si es de cantidad, lo que lleva; se toca para sumar, y no es una casilla. */
data class FilaHabito(val id: String, val nombre: String, val cuanto: String?, val hecho: Boolean)

/** Los que tocan, hechos o no. */
fun HabitosPantalla.deHoy(hoy: LocalDate): List<Habito> = en(hoy).filter { it.toca(hoy) }

/** Del diario, nada: la pantalla de inicio la ve cualquiera. */
fun filasHabitos(v: HabitosPantalla, hoy: LocalDate): List<FilaHabito> = v.deHoy(hoy)
    .map { FilaHabito(it.id, listOfNotNull(it.emoji, it.nombre).joinToString(" "), cuantoHabito(it, hoy), it.hecho(hoy)) }
