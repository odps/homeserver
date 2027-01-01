package io.github.odps.homeserver.ui

import io.github.odps.homeserver.nucleo.HiloApartado
import io.github.odps.homeserver.nucleo.HiloDinero
import io.github.odps.homeserver.nucleo.HiloFuente
import io.github.odps.homeserver.nucleo.HiloLectura
import io.github.odps.homeserver.nucleo.HiloOpinion
import io.github.odps.homeserver.nucleo.HiloMadriguera
import io.github.odps.homeserver.nucleo.HiloPaso
import io.github.odps.homeserver.nucleo.HiloPuerta
import io.github.odps.homeserver.nucleo.Rechazada
import java.net.URI
import java.time.LocalDate
import java.time.format.DateTimeFormatter
import java.util.Locale

// Lo que se dice en Hilo, con las palabras de su web (apps/hilo/web), y cómo se reparte el texto de una lectura.

// ---- El dinero ----

/** Lo que acepta el servidor, en céntimos; y 0, para no escribir. */
val TOPES_HILO = 3_00L..100_00L
const val TOPE_HILO = 40_00L

private val mesHilo = DateTimeFormatter.ofPattern("MMMM", Locale.forLanguageTag("es-ES"))

private fun eurosHilo(centimos: Long) = eurosGastos(centimos, corto = true)

/** Por qué no se empieza otra lectura. */
fun porQueParaHilo(d: HiloDinero): String = when {
    d.tope == 0L -> "Tienes el tope a 0\u00a0€, así que no se escribe nada más."
    d.queda == 0L -> "Este mes ya no se escribe más: has llegado a los ${eurosHilo(d.tope)}."
    else -> "Lo que queda este mes, ${eurosHilo(d.queda)}, no llega para otra lectura."
}

fun sePuedeSubirHilo(d: HiloDinero) = d.tope < TOPES_HILO.last

/** «1 de diciembre»: cuando empieza la cuenta otra vez. */
fun vuelveEnHilo(hoy: LocalDate) = "1 de ${mesHilo.format(hoy.plusMonths(1))}"

/** [enCola]: se dice de una que está en la cola. Si es una a medias puede acabarse, y el servidor no dice cuál lo es. */
fun topeHilo(d: HiloDinero, hoy: LocalDate, enCola: Boolean = false): String {
    val sigue = if (d.tope == 0L) "" else " Se sigue el ${vuelveEnHilo(hoy)}${if (sePuedeSubirHilo(d)) ", o antes si subes el tope" else ""}."
    val medias = if (enCola && d.quedaAlgo) " Si esta ya estaba a medias y llega para lo que le falta, se acaba." else ""
    return "${porQueParaHilo(d)}$sigue$medias Lo que ya está escrito se puede leer."
}

/** Por qué no se puede probar otra vez lo que no ha salido. */
fun sinProbarHilo(d: HiloDinero, hoy: LocalDate): String =
    porQueParaHilo(d) + if (d.tope == 0L) "" else " Podrás probar otra vez el ${vuelveEnHilo(hoy)}${if (sePuedeSubirHilo(d)) ", o antes si subes el tope" else ""}."

/** Cuándo se podría leer lo de una puerta. */
fun cuandoPuertaHilo(p: HiloPuerta, d: HiloDinero, hoy: LocalDate): String = when {
    p.lista -> "Ya está escrita"
    d.paraAbrir -> "Lista en unos 25 minutos"
    d.tope == 0L -> "Con el tope a 0\u00a0€ no se escribe"
    else -> "Se escribirá el ${vuelveEnHilo(hoy)}${if (sePuedeSubirHilo(d)) ", o si subes el tope" else ""}"
}

/** Un camino en marcha, y si después llega para su primera lectura. */
fun trazandoHilo(m: HiloMadriguera, d: HiloDinero): String = "Se está trazando el camino, de cinco a siete pasos" +
    if (if (m.camino == "writing") d.alcanzado else !d.paraAbrir) ". Para escribir su primera lectura no llega lo que queda este mes."
    else ", y después se escribe la primera lectura. En total, unos 25 minutos."

/** Se puso un tope sin red, y mientras se cambió en otro sitio. */
fun choqueTopeHilo(ahora: Long, mio: Long) = "Se cambió en otro sitio mientras tanto. Ahora son ${eurosHilo(ahora)}, y aquí pusiste ${eurosHilo(mio)}."

/** Lo que manda en Ajustes, y lo que va debajo. */
fun gastadoHilo(d: HiloDinero, hoy: LocalDate): Pair<String, String> {
    val llevas = "Este mes llevas ${eurosHilo(d.gastado)}"
    return when {
        d.tope == 0L -> "No se escribe nada más" to "Tienes el tope a 0\u00a0€.${if (d.gastado > 0) " $llevas." else ""} Lo que ya está escrito se puede leer."
        d.alcanzado -> llevas to topeHilo(d, hoy)
        else -> (if (d.gastado > 0) llevas else "Este mes no has gastado nada") to
            "De ${eurosHilo(d.tope)}. Cada lectura cuesta de 1,50 a 2,20\u00a0€, y solo se escribe si lees. Al llegar al tope no se empieza otra: puede pasarse en lo que cueste la última."
    }
}

/** Qué le pasa a un tope escrito; null, si vale. */
fun malTopeHilo(texto: CharSequence): String? = when {
    texto.all { it.isWhitespace() || it in ",." } -> "falta el tope"
    !importeGastosVale(texto) || centimosGastos(texto).let { it != 0L && it !in TOPES_HILO } -> "el tope va de 3 a 100\u00a0€, o 0 para no escribir"
    else -> null
}

// ---- Cómo va ----

/** «paso 2», «pasos 2 y 3». */
fun antesHilo(pasos: List<Int>): String = when (pasos.size) {
    0 -> ""
    1 -> "paso ${pasos[0]}"
    else -> "pasos ${pasos.dropLast(1).joinToString(", ")} y ${pasos.last()}"
}

/** Un paso en pocas palabras. [parado]: no queda para escribir. */
fun comoVaHilo(p: HiloPaso, parado: Boolean): String = when {
    p.leido -> "Leída" + when (p.opinion) {
        HiloOpinion.GUSTO.clave -> ", y te gustó"
        HiloOpinion.PERDIDA.clave -> ", y te perdiste"
        HiloOpinion.SABIDA.clave -> ": ya lo sabías"
        else -> ""
    }
    p.lista -> (if (p.abierta) "A medias" else "Lista para leer") + if (p.minutos > 0) " · ${p.minutos} min" else ""
    p.cerrado -> if (p.antes.isEmpty()) "Todavía no" else "Antes, esto: ${antesHilo(p.antes)}"
    p.fallido -> "No ha salido"
    p.sinPedir -> "Sin escribir todavía"
    p.seEscribe -> "Escribiéndose"
    else -> if (parado) "Parado por el tope" else "En la cola"
}

/** La de otra madriguera, en su fila de Hoy. */
fun otraHilo(p: HiloPaso, grande: String): String = "Paso ${p.n} de «$grande»" + when {
    p.lista -> " · ${p.minutos} min"
    p.seEscribe -> " · escribiéndose"
    p.fallido -> " · no ha salido"
    else -> " · sin escribir"
}

/** El dibujo dicho con palabras, para quien no lo ve. */
fun dichoHilo(pasos: List<HiloPaso>): String {
    fun n(cuantos: Int, uno: String, varios: String) = if (cuantos == 1) "1 $uno" else "$cuantos $varios"
    val leidos = pasos.count { it.leido }
    val cerrados = pasos.count { it.cerrado }
    return "Un hilo de ${n(pasos.size, "paso", "pasos")}: ${n(leidos, "leído", "leídos")}, ${n(pasos.size - leidos - cerrados, "abierto", "abiertos")} y $cerrados que todavía no."
}

/** Lo que se contesta a una opinión. */
fun apuntadoHilo(opinion: String, siguiente: HiloPaso?): String = when {
    opinion != HiloOpinion.PERDIDA.clave -> "Apuntado."
    siguiente != null && siguiente.escritura in setOf("ready", "writing") -> "Apuntado. La siguiente ya está en marcha; las de después irán más despacio."
    else -> "Apuntado. Las próximas irán más despacio."
}

/** Cómo llamar a lo que el servidor no ha querido. */
fun nombreHilo(r: Rechazada): String = when (r.op) {
    "step.finish" -> "Acabar la lectura"
    "step.write" -> "Escribir la lectura"
    "door.choose" -> "Abrir la puerta"
    "door.refresh" -> "Buscar otras puertas"
    "burrow.pause" -> "Dejar la madriguera"
    "burrow.resume" -> "Volver a la madriguera"
    "burrow.delete" -> "Borrar la madriguera"
    "settings.update" -> "Cambiar el tope"
    "hilo.start" -> "Empezar"
    else -> "Un cambio"
}

// ---- El texto ----

private val nombrados = Regex("""\b((?i:base|siglos?)) (\d|[IVX]+\b)""")

// Una palabra larga no se pega: en un móvil dejaría la línea a medias.
private val contados = Regex("""(\d) ((?:\p{L}{1,9}(?:\P{L}|$))|[%€])""")

/**
 * Pega lo que no se debe separar al acabar la línea: la raya, a la palabra que abre o cierra («—el día—»); una
 * cifra, a lo que cuenta («60 minutos»), y «a. C.», «base 60» o «siglo XVI». Como en la web.
 */
fun pegaHilo(texto: String): String {
    val b = StringBuilder()
    texto.forEachIndexed { i, c ->
        val pegadaAtras = i > 0 && !texto[i - 1].isWhitespace()
        val pegadaDelante = i + 1 < texto.length && !texto[i + 1].isWhitespace()
        if (c == '—' && pegadaAtras) b.append('\u2060')
        b.append(c)
        if (c == '—' && pegadaDelante && !pegadaAtras) b.append('\u2060')
    }
    return b.toString().replace("a. C.", "a.\u00a0C.").replace("d. C.", "d.\u00a0C.").replace(nombrados, "$1\u00a0$2").replace(contados, "$1\u00a0$2")
}

/** Dónde está una palabra entera, sin mirar las mayúsculas y también en plural. */
fun buscaPalabraHilo(texto: String, palabra: String, libre: (IntRange) -> Boolean = { true }): IntRange? {
    val p = palabra.trim()
    if (p.isEmpty()) return null
    fun igual(a: Char, b: Char) = a.lowercaseChar() == b.lowercaseChar() || a.separa() && b.separa()
    for (i in 0..texto.length - p.length) {
        if (i > 0 && texto[i - 1].isLetter() || p.indices.any { !igual(texto[i + it], p[it]) }) continue
        var fin = i + p.length
        while (fin < texto.length && texto[fin].isLetter()) fin++
        if (texto.substring(i + p.length, fin) in setOf("", "s", "es") && libre(i..<fin)) return i..<fin
    }
    return null
}

private fun Char.separa() = this == ' ' || this == '\u00a0'

/** Un trozo del texto. [palabras]: las del glosario que se tocan en él, por su número. */
class TrozoHilo(val tipo: Tipo, val texto: String, val palabras: List<Pair<IntRange, Int>> = emptyList()) {
    enum class Tipo { TITULO, PARRAFO, TITULO_OBJECION, PARRAFO_OBJECION, PRUEBA }
}

/** Una lectura, en trozos. Cada palabra del glosario se toca solo donde sale primero. */
class TextoHilo(l: HiloLectura) {
    val trozos: List<TrozoHilo>

    init {
        val hechos = ArrayList<TrozoHilo>()
        fun pon(a: HiloApartado, titulo: TrozoHilo.Tipo, parrafo: TrozoHilo.Tipo) {
            if (a.parrafos.isEmpty()) return
            hechos += TrozoHilo(titulo, a.titulo)
            a.parrafos.forEach { hechos += TrozoHilo(parrafo, pegaHilo(it.texto)) }
        }
        l.apartados.forEach { pon(it, TrozoHilo.Tipo.TITULO, TrozoHilo.Tipo.PARRAFO) }
        pon(l.objecion, TrozoHilo.Tipo.TITULO_OBJECION, TrozoHilo.Tipo.PARRAFO_OBJECION)
        val marcas = HashMap<Int, List<Pair<IntRange, Int>>>()
        l.palabras.forEachIndexed { n, w ->
            for ((i, t) in hechos.withIndex()) {
                if (t.tipo != TrozoHilo.Tipo.PARRAFO && t.tipo != TrozoHilo.Tipo.PARRAFO_OBJECION) continue
                val ya = marcas[i].orEmpty()
                val donde = buscaPalabraHilo(t.texto, w.palabra) { r -> ya.none { (o, _) -> r.first <= o.last && o.first <= r.last } } ?: continue
                marcas[i] = (ya + (donde to n)).sortedBy { it.first.first }
                break
            }
        }
        if (l.prueba.isNotBlank()) hechos += TrozoHilo(TrozoHilo.Tipo.PRUEBA, pegaHilo(l.prueba))
        trozos = hechos.mapIndexed { i, t -> TrozoHilo(t.tipo, t.texto, marcas[i].orEmpty()) }
    }

    // Letras hasta cada trozo.
    private val letras = trozos.runningFold(0) { n, t -> n + t.texto.length }

    /** Cuánto del texto son los [enteros] primeros trozos y esa [parte] del siguiente. */
    fun visto(enteros: Int, parte: Float = 0f): Float {
        if (enteros >= trozos.size) return 1f
        val n = enteros.coerceAtLeast(0)
        return (letras[n] + trozos[n].texto.length * parte.coerceIn(0f, 1f)) / letras.last().coerceAtLeast(1)
    }
}

/** Una fuente. [enlace]: null si no es https, que la dirección la escribió el modelo o vino de un buscador. */
data class FuenteHilo(val titulo: String, val enlace: String?, val nota: String?)

/** Las de Wikipedia y las demás. */
fun fuentesHilo(todas: List<HiloFuente>): Pair<List<FuenteHilo>, List<FuenteHilo>> {
    val wiki = ArrayList<FuenteHilo>()
    val otras = ArrayList<FuenteHilo>()
    todas.distinctBy { it.enlace }.forEach { f ->
        val u = runCatching { URI(f.enlace) }.getOrNull()?.takeIf { it.scheme == "https" && !it.host.isNullOrEmpty() && it.userInfo == null }
        if (f.titulo.isEmpty() && u == null) return@forEach
        val sitio = u?.host?.removePrefix("www.").orEmpty()
        val enlace = u?.let { f.enlace }
        if (sitio.endsWith(".wikipedia.org") && !f.contraste) {
            wiki += FuenteHilo(f.titulo.ifEmpty { sitio }, enlace, mapOf("en" to "en inglés", "es" to "en español")[sitio.substringBefore('.')])
        } else otras += FuenteHilo(f.titulo.ifEmpty { sitio }, enlace, sitio.takeIf { it.isNotEmpty() && f.titulo.isNotEmpty() && f.titulo != it })
    }
    return wiki to otras
}

// ---- Qué sale de aquí ----

val QUE_SALE_HILO = listOf(
    "Para escribir y comprobar salen los temas, y nunca quién eres. A un modelo de IA se le mandan la pregunta, las ideas que ya has leído, los títulos en los que te has perdido, " +
        "las preguntas que ya se te han ofrecido y la de otra puerta o madriguera que tengas delante. Los datos se comprueban en internet y en Wikipedia.",
    "A tu nombre salen dos cosas. La pregunta del día, o la del repaso, va en los «Buenos días» de la Agenda, y con ellos a tu Telegram si te llegan por ahí: se quita en los ajustes de la Agenda. " +
        "Y si le preguntas a Talia por lo que toca en Hilo, el texto de la lectura entra en esa conversación, que contesta un modelo de IA.",
    "Lo que lees y lo que opinas se guarda cifrado en tu servidor. En el móvil quedan las últimas que has abierto, para leerlas sin red.",
)
