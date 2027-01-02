package io.github.odps.homeserver.ui

import io.github.odps.homeserver.nucleo.EntrenoAviso
import io.github.odps.homeserver.nucleo.EntrenoCatalogo
import io.github.odps.homeserver.nucleo.EntrenoCiclo
import io.github.odps.homeserver.nucleo.EntrenoConocido
import io.github.odps.homeserver.nucleo.EntrenoHoy
import io.github.odps.homeserver.nucleo.EntrenoMesa
import io.github.odps.homeserver.nucleo.EntrenoPaso
import io.github.odps.homeserver.nucleo.EntrenoPlan
import io.github.odps.homeserver.nucleo.EntrenoRutina
import io.github.odps.homeserver.nucleo.EntrenoSerie
import io.github.odps.homeserver.nucleo.EntrenoTipo
import java.math.BigDecimal
import java.text.Normalizer
import java.time.Duration
import java.time.Instant
import java.time.LocalDate
import java.time.format.DateTimeFormatter
import java.time.temporal.ChronoUnit
import java.util.Locale
import kotlin.math.roundToInt

// Cómo se cuenta un entreno, y qué se propone para la siguiente serie.

private val es = Locale.forLanguageTag("es-ES")
private val diaCorto = DateTimeFormatter.ofPattern("d MMM", es)
private val diaDeSemana = DateTimeFormatter.ofPattern("EEEE", es)
private val diaYNumero = DateTimeFormatter.ofPattern("EEEE d", es)
private val diaYMes = DateTimeFormatter.ofPattern("d 'de' MMMM", es)
private val marcas = Regex("\\p{M}+")
private val noLetras = Regex("[^\\p{L}\\p{N}]+")
private val decimal = Regex("(?<=\\d)\\.(?=\\d)")

fun numEntreno(v: Double): String = BigDecimal.valueOf(v).stripTrailingZeros().toPlainString().replace('.', ',')

/** Lo que escribe la persona: «62,5». null si no es un número. */
fun leeNumEntreno(s: String): Double? = s.trim().replace(',', '.').toDoubleOrNull()?.takeIf { it.isFinite() && it >= 0 }

/** Que «75 kg» o «RIR 2» no se partan entre dos líneas. «Por lado» sí puede pasar entero a la siguiente. */
fun sinPartir(s: String) = puntosPegados(s.split(" · ").joinToString(" · ") { it.replace(' ', '\u00a0').replace("\u00a0por\u00a0", " por\u00a0") })

/** El punto, con lo de antes: una línea no empieza por él. */
fun puntosPegados(s: String) = s.replace(" · ", "\u00a0· ")

/** Los números del servidor van con punto: «3×6 · 62.5 kg». */
fun conComas(s: String) = s.replace(decimal, ",")

/** Lo que se está apuntando. [cantidad]: repeticiones, segundos o metros. Con [kg] a 0, sin peso. */
data class AjusteEntreno(val cantidad: Double, val kg: Double, val rir: Int?) {
    fun serie(tipo: EntrenoTipo, de: EntrenoSerie = EntrenoSerie()) = de.copy(
        repes = cantidad.roundToInt().takeIf { tipo == EntrenoTipo.REPES },
        segundos = cantidad.roundToInt().takeIf { tipo == EntrenoTipo.TIEMPO },
        metros = cantidad.takeIf { tipo == EntrenoTipo.DISTANCIA },
        kg = kg.takeIf { it > 0 }, rir = rir,
    )
}

fun EntrenoSerie.ajuste() = AjusteEntreno(segundos?.toDouble() ?: metros ?: repes?.toDouble() ?: 0.0, kg ?: 0.0, rir)

/** Dice si es de aproximación. Sin cambiarlo, se queda como estaba: lo que no se ha dicho lo decide el servidor. */
fun EntrenoSerie.comoAproximacion(si: Boolean) = if (si == deAproximacion) this else copy(clase = if (si) EntrenoSerie.APROXIMACION else EntrenoSerie.TRABAJO)

/** Qué número lleva cada una; null, de aproximación. */
fun numerosEntreno(series: List<EntrenoSerie>): List<Int?> {
    var n = 0
    return series.map { s -> if (s.deAproximacion) null else ++n }
}

/** Cómo se midió una ya hecha: aunque la rutina pida otra cosa. */
fun EntrenoSerie.tipo(si: EntrenoTipo) = when {
    segundos != null -> EntrenoTipo.TIEMPO
    metros != null -> EntrenoTipo.DISTANCIA
    repes != null -> EntrenoTipo.REPES
    else -> si
}

/** La última que se ha hecho: [mia], si se ha apuntado aquí. Una dicha a Talia puede venir detrás sin ser de después. */
fun ultimaEntreno(hechas: List<EntrenoSerie>, mia: String?) = hechas.find { it.id == mia } ?: hechas.lastOrNull()

/** Lo previsto, con el peso de la serie anterior, que no es una de aproximación: si hoy se ha cambiado, se sigue con él. Sin nada previsto, otra igual. */
fun propuestaEntreno(p: EntrenoPlan, anterior: EntrenoSerie?) =
    if (p.libre) (anterior ?: p.propuesta).ajuste() else p.propuesta.ajuste().run { if (anterior == null) this else copy(kg = anterior.kg ?: 0.0) }

/** De disco en disco. Por debajo de 10 kg son mancuernas, que van de una en una. */
fun masPeso(kg: Double) = kg + if (kg < 10) 1.0 else 2.5
fun menosPeso(kg: Double) = (kg - if (kg <= 10) 1.0 else 2.5).coerceAtLeast(0.0)

fun pasoEntreno(t: EntrenoTipo) = if (t == EntrenoTipo.REPES) 1.0 else 5.0
fun unidadEntreno(t: EntrenoTipo) = when (t) {
    EntrenoTipo.REPES -> "reps"
    EntrenoTipo.TIEMPO -> "s"
    EntrenoTipo.DISTANCIA -> "m"
}

/** «6 × 62,5 kg · RIR 2», «40 s», «25 m · 22 kg». [porLado]: el peso; [cadaLado]: lo que se hace, «12 por lado × 10 kg». */
fun textoSerie(s: EntrenoSerie, porLado: Boolean = false, cadaLado: Boolean = false): String {
    val lado = if (cadaLado) " por lado" else ""
    val kg = s.kg?.takeIf { it > 0 }?.let { "${numEntreno(it)} kg" + if (porLado) " por lado" else "" }
    val hecho = when {
        s.segundos != null -> listOfNotNull("${s.segundos} s$lado", kg)
        s.metros != null -> listOfNotNull("${numEntreno(s.metros!!)} m$lado", kg)
        s.repes != null && kg != null -> listOf("${s.repes}$lado × $kg")
        else -> listOfNotNull(s.repes?.let { "$it reps$lado" }, kg)
    }
    return (hecho + listOfNotNull(s.rir?.let { "RIR $it" })).joinToString(" · ").ifEmpty { "Sin apuntar" }
}

/** El id de la sesión sin rutina: se hace lo que se va añadiendo. */
const val LIBRE = "libre"

/** Añadido aquí, y no de una rutina: las series que se quieran. */
val EntrenoPlan.libre get() = series == 0

/** Uno del buscador, para hacerlo hoy: si está en alguna rutina, con lo que ella propone. */
fun planLibre(v: EntrenoHoy, x: EntrenoConocido) = enRutina(v, x.clave) ?: x.plan()

// Las de aproximación y la pareja son para el sitio que tiene en ella.
private fun enRutina(v: EntrenoHoy, clave: String) = v.rutinas.firstNotNullOfOrNull { r -> r.ejercicios.find { it.clave == clave } }?.copy(series = 0, aproximacion = emptyList(), pareja = null)

private fun EntrenoRutina.con(mas: List<EntrenoPlan>) = copy(ejercicios = ejercicios + mas.filter { x -> ejercicios.none { it.clave == x.clave } }.distinctBy { it.clave })

/** Lo añadido y, detrás, lo que ya se haya apuntado hoy. */
private fun sesionLibre(v: EntrenoHoy, anadidos: List<EntrenoPlan>) = EntrenoRutina(LIBRE, "Sesión libre").con(
    anadidos + v.sesion?.ejercicios.orEmpty().map { enRutina(v, it.clave) ?: EntrenoConocido(it.clave, it.nombre, it.tipo).plan() },
)

/** La que se está haciendo, si no es la que toca: la elegida, la que se empezó, o de la que ya hay algo apuntado. Con lo que se le ha añadido. */
fun rutinaAhora(v: EntrenoHoy, elegida: String?, hoy: LocalDate, mesa: EntrenoMesa? = null): EntrenoRutina {
    val id = elegida ?: mesa?.rutina
    val toca = v.rutinaDe(hoy)
    val r = if (id == LIBRE) null else v.rutinas.find { it.id == id }
        ?: toca?.takeIf { hechasDe(it, v) > 0 }
        ?: v.rutinas.maxByOrNull { hechasDe(it, v) }?.takeIf { hechasDe(it, v) > 0 }
        ?: toca
    val mas = mesa?.anadidos.orEmpty().takeIf { (r?.id ?: LIBRE) == mesa?.rutina }.orEmpty()
    return r?.con(mas) ?: sesionLibre(v, mas)
}

/** Empieza [rutina]: lo que se añadiera a otra no va con ella. */
fun EntrenoMesa.empieza(rutina: String) = if (this.rutina == rutina) this else copy(rutina = rutina, anadidos = emptyList())

/** Se ha tocado «Empezar»: también en [EntrenoMesa.calentado]. */
const val SALTADO = "empezar"

/** Una serie de aproximación, en [EntrenoMesa.calentado]. */
fun marcaDe(p: EntrenoPlan, s: EntrenoSerie) = "${p.clave} ${textoSerie(s)}"

/** Un paso de la movilidad, en [EntrenoMesa.calentado]: puede ser el mismo que uno del calentamiento. */
fun marcaDe(x: EntrenoPaso) = "movilidad ${x.id}"

/** Series hechas de las que tocan. Las de más no cuentan. */
fun hechasDe(r: EntrenoRutina, v: EntrenoHoy) = r.ejercicios.sumOf { minOf(v.van(it.clave), it.series) }
fun seriesDe(r: EntrenoRutina) = r.ejercicios.sumOf { it.series }

/** El primer ejercicio con series por hacer, empezando en [desde] y dando la vuelta. null: están todas. */
fun faltaEntreno(r: EntrenoRutina, v: EntrenoHoy, desde: Int = 0): Int? {
    val n = r.ejercicios.size
    return (0 until n).map { (desde + it) % n }.firstOrNull { i -> r.ejercicios[i].let { v.van(it.clave) < it.series } }
}

/** Con cuáles se alterna el ejercicio [i], empezando por el que va después. */
fun EntrenoRutina.parejaDe(i: Int): List<Int> {
    val p = ejercicios[i]
    if (p.pareja.isNullOrEmpty()) return emptyList()
    return (1 until ejercicios.size).map { (i + it) % ejercicios.size }.filter { ejercicios[it].run { pareja == p.pareja && clave != p.clave } }
}

/**
 * El que viene después de [i]: en una pareja, el otro, o él mismo si es el único que queda; si no, el primero con series por
 * hacer. [mas]: las de [i] que aún no salen en [v]. null: están todas.
 */
fun sigueEntreno(r: EntrenoRutina, v: EntrenoHoy, i: Int, mas: Int = 0): Int? {
    fun falta(j: Int) = r.ejercicios[j].let { v.van(it.clave) + (if (j == i) mas else 0) < it.series }
    val pareja = r.parejaDe(i)
    return pareja.firstOrNull(::falta) ?: i.takeIf { pareja.isNotEmpty() && falta(it) } ?: r.ejercicios.indices.map { (i + 1 + it) % r.ejercicios.size }.firstOrNull(::falta)
}

/** «En pareja con Remo con barra». null: va solo. */
fun textoPareja(r: EntrenoRutina, i: Int) = r.parejaDe(i).takeIf { it.isNotEmpty() }?.let { con -> "En pareja con " + con.joinToString(" y ") { r.ejercicios[it].nombre } }

/** Lo de hoy, escrito. El «por lado» es de lo que se hace: «3×12 por lado · 10 kg». */
fun objetivoEntreno(p: EntrenoPlan): String {
    val (hace, resto) = conComas(p.objetivo).run { substringBefore(" · ") to substringAfter(" · ", "") }
    return listOf(if (p.cadaLado && hace.isNotEmpty() && "lado" !in hace) "$hace por lado" else hace, resto).filter { it.isNotEmpty() }.joinToString(" · ")
}

/** Lo que conviene saber al llegar a [p]. La molestia, la de su ejercicio en las rutinas; un servidor anterior solo la manda en los avisos. */
fun avisosDe(v: EntrenoHoy, p: EntrenoPlan): List<EntrenoAviso> {
    val molestia = v.rutinas.firstNotNullOfOrNull { r -> r.ejercicios.find { it.clave == p.clave }?.molestia }
    return listOfNotNull(molestia?.let { EntrenoAviso("pain", it) }) + v.avisos.filter { it.ejercicio == p.clave && (molestia == null || it.que != "pain") }
}

/** Si el plan no busca ningún RIR, no se habla de él. */
val EntrenoPlan.conRir get() = libre || propuesta.rir != null

// ---- El plan ----

/** «Semana 3 de 12 · Acumulación», «Semana 1 de 12 · Empieza el lunes 4», «Plan acabado». */
fun semanaEntreno(c: EntrenoCiclo, hoy: LocalDate): String {
    if (c.estado == EntrenoCiclo.ACABADO) return "Plan acabado"
    val empieza = if (c.estado == EntrenoCiclo.EN_ESPERA) runCatching { LocalDate.parse(c.empieza) }.getOrNull()?.let { "Empieza el " + (if (it < hoy.plusDays(28)) diaYNumero else diaYMes).format(it) } else null
    return listOf("Semana ${c.semana} de ${c.semanas}", empieza ?: c.fase).filter { it.isNotEmpty() }.joinToString(" · ")
}

/** Qué es [r] hoy: «Hoy toca», «Toca el jueves», «Otra rutina». Las de un plan, con su día si lo tienen esta semana. */
fun cuandoToca(v: EntrenoHoy, r: EntrenoRutina, hoy: LocalDate): String {
    val esta = r.id == v.rutinaDe(hoy)?.id
    if (v.delPlan.none { it.id == r.id }) { // con un plan solo tocan las suyas
        val dia = v.semana.find { it.dia == "$hoy" } // null: lo guardado es de hace más de una semana
        return if (esta && v.ciclo == null && (dia == null || dia.rutina == r.id)) "Hoy toca" else "Otra rutina"
    }
    val dia = v.semana.find { it.rutina == r.id && it.dia >= "$hoy" }?.let { runCatching { LocalDate.parse(it.dia) }.getOrNull() }
    val cuando = when {
        r.ejercicios.isEmpty() -> "Esta semana no toca"
        dia == null -> if (esta) "La siguiente" else "Otra del plan"
        else -> when (val faltan = ChronoUnit.DAYS.between(hoy, dia)) {
            0L -> "Hoy toca"
            1L -> "Toca mañana"
            else -> "Toca el " + (if (faltan < 7) diaDeSemana else diaYNumero).format(dia)
        }
    }
    return cuando + if (r.opcional) " · opcional" else ""
}

/** «3 de 19 series»; en una sesión libre, «7 series». */
fun vanEntreno(r: EntrenoRutina, v: EntrenoHoy) = seriesDe(r).let { tocan ->
    if (tocan == 0) cuantasSeries(r.ejercicios.sumOf { v.van(it.clave) }) else "${hechasDe(r, v)} de ${cuantasSeries(tocan)}"
}

/** Lo que dice la persona o, como en la web, 40 segundos por serie y su descanso, de cinco en cinco. */
fun minutosEntreno(r: EntrenoRutina) = r.minutos ?: maxOf((r.ejercicios.sumOf { it.series * (40 + it.descanso) } + 150) / 300 * 5, 5)

fun duraEntreno(de: Instant, a: Instant): String {
    val m = Duration.between(de, a).toMinutes().coerceAtLeast(0)
    return if (m < 60) "$m min" else "${m / 60} h" + if (m % 60 > 0) " ${m % 60} min" else ""
}

fun cuentaAtras(quedan: Long): String = ((quedan + 999) / 1000).coerceAtLeast(0).let { "%d:%02d".format(it / 60, it % 60) }

fun cuantasSeries(n: Int) = if (n == 1) "1 serie" else "$n series"
fun faltanSeries(n: Int) = if (n == 1) "Falta 1" else "Faltan $n"
fun cuantosEjercicios(n: Int) = if (n == 1) "1 ejercicio" else "$n ejercicios"

/** «hoy», «ayer» o «27 oct». */
fun diaEntreno(dia: String, hoy: LocalDate): String {
    val d = runCatching { LocalDate.parse(dia) }.getOrNull() ?: return dia
    return when (d) {
        hoy -> "hoy"
        hoy.minusDays(1) -> "ayer"
        else -> diaCorto.format(d)
    }
}

/** «+0,3», «−0,6», «igual». */
fun cambioEntreno(v: Double) = if (v == 0.0) "igual" else (if (v > 0) "+" else "−") + numEntreno(kotlin.math.abs(v))

fun finDelEntreno(hechas: Int, tocaban: Int) = when {
    tocaban == 0 -> "Hecho y apuntado."
    hechas >= tocaban -> "Todo lo que tocaba, hecho."
    hechas * 2 >= tocaban -> "Lo que se hace cuenta. El resto, otro día."
    else -> "Corto, pero hecho."
}

// ---- Buscar un ejercicio ----

/** Los del catálogo; y los de las rutinas, que están aunque el catálogo no haya llegado. */
fun conocidosEntreno(v: EntrenoHoy, c: EntrenoCatalogo?): List<EntrenoConocido> =
    (c?.ejercicios.orEmpty() + v.rutinas.flatMap { it.ejercicios }.map { EntrenoConocido(it.clave, it.nombre, it.tipo, "De tus rutinas", ultima = it.ultima) }).distinctBy { it.clave }

/** Se busca por el principio de las palabras, sin tildes, también por otros nombres, el músculo y el material. */
class IndiceEntreno(todos: List<EntrenoConocido>) {
    private class Ficha(val x: EntrenoConocido) {
        val nombre = pliega(x.nombre)
        val otros = x.otros.map(::pliega)
        val todo = (listOf(nombre, pliega(x.que)) + otros).joinToString("")
    }

    private val fichas = todos.map(::Ficha)

    /** Sin nada escrito, los que se han hecho, del último al primero. */
    fun busca(texto: String): List<EntrenoConocido> {
        val frase = pliega(texto)
        val palabras = frase.trim().split(' ').filter { it.isNotEmpty() }.map { " $it" }
        if (palabras.isEmpty()) return fichas.map { it.x }.filter { it.ultima != null }.sortedByDescending { it.ultima!!.dia }
        fun String.casa() = palabras.all { it in this }
        fun orden(f: Ficha) = when {
            f.nombre.trim() == frase.trim() -> 0
            f.nombre.casa() -> 1
            f.otros.any { it.casa() } -> 2
            f.todo.casa() -> 3
            else -> null
        }
        return fichas.mapNotNull { f -> orden(f)?.let { f to it } }
            .sortedWith(compareBy({ it.second }, { it.first.x.ultima == null }, { !it.first.nombre.startsWith(frase.trimEnd()) })).map { it.first.x }
    }
}

/** En minúsculas, sin tildes, y con un espacio delante de cada palabra. */
private fun pliega(s: String) = " " + Normalizer.normalize(s.lowercase(), Normalizer.Form.NFD).replace(marcas, "").replace(noLetras, " ").trim() + " "
