package io.github.odps.homeserver.nucleo

import java.math.BigDecimal
import java.math.RoundingMode
import java.time.Instant
import java.time.LocalDate
import java.time.ZoneId
import java.time.ZonedDateTime
import java.time.format.DateTimeFormatter
import java.util.Locale
import kotlin.math.abs
import kotlin.math.floor
import kotlin.math.log10

// Los números y las horas de la cartera, como los escribe la web (platform/fmtes y
// apps/cartera/formato.go). A mano: el español de Android no pone el punto en «2.050».

private const val MAX_PRECIO = 1e12

/** Los días de la cartera son los de Madrid, como en el servidor. */
val CARTERA_ZONA: ZoneId = ZoneId.of("Europe/Madrid")

private val es = Locale.forLanguageTag("es-ES")
private val hora = DateTimeFormatter.ofPattern("H:mm", es)
private val semana = DateTimeFormatter.ofPattern("EEEE", es)
private val fecha = DateTimeFormatter.ofPattern("d 'de' MMMM", es)
private val fechaYAno = DateTimeFormatter.ofPattern("d 'de' MMMM 'de' yyyy", es)

private fun numero(v: BigDecimal, decimales: Int, signo: Boolean = false): String {
    val r = v.setScale(decimales, RoundingMode.HALF_EVEN)
    val (entero, resto) = r.abs().toPlainString().split('.') + ""
    val miles = entero.reversed().chunked(3).joinToString(".").reversed()
    val delante = if (r.signum() < 0) "−" else if (signo && r.signum() > 0) "+" else ""
    return delante + miles + if (resto.isEmpty()) "" else ",$resto"
}

private fun sinCeros(s: String) = if (',' in s) s.trimEnd('0').trimEnd(',') else s

fun carteraEuros(centimos: Long, signo: Boolean = false) = numero(BigDecimal(centimos).movePointLeft(2), 2, signo) + "\u00a0€"

/** Sin céntimos si es grande, para la escala: «12.346 €», «999,50 €». */
fun carteraEscala(centimos: Long) =
    if (abs(centimos) < 100_000) carteraEuros(centimos) else numero(BigDecimal(centimos).movePointLeft(2), 0) + "\u00a0€"

/** Lo que ha cambiado, para leerlo de un vistazo: «−294 €», y con céntimos si es poco. */
fun carteraCambio(centimos: Long) =
    if (abs(centimos) < 10_000) carteraEuros(centimos, signo = true) else numero(BigDecimal(centimos).movePointLeft(2), 0, signo = true) + "\u00a0€"

/** «+3,1 %». */
fun carteraPct(v: Double) = numero(BigDecimal(v), 1, signo = true) + "\u00a0%"

/** «0,0125», sin ceros de más. */
fun carteraCantidad(v: Double) = sinCeros(numero(BigDecimal(v), 8))

fun carteraMoneda(m: String) = when (m) {
    "EUR" -> "€"
    "USD" -> "$"
    "GBP" -> "£"
    else -> m
}

/** Los grandes sin decimales, los normales con dos y los de céntimos con cuatro cifras: «70.250 €», «0,00001234 €». */
fun carteraPrecio(v: Double, moneda: String): String {
    val a = abs(v)
    val decimales = if (a >= 1000) 0 else if (a >= 1 || a == 0.0) 2 else (3 - floor(log10(a)).toInt()).coerceAtMost(10)
    return "${numero(BigDecimal(v), decimales)}\u00a0${carteraMoneda(moneda)}".trimEnd('\u00a0')
}

/** Con todas sus cifras: lo que se ha entendido de lo escrito. */
fun carteraPrecioExacto(v: Double, moneda: String) = "${exacta(v)}\u00a0${carteraMoneda(moneda)}".trimEnd('\u00a0')

/** Un importe con un solo decimal se lee raro: «1.084,50 €», no «1.084,5 €». */
private fun importe(v: Double, moneda: String) = carteraPrecioExacto(v, moneda).replace(Regex(",\\d(?!\\d)")) { it.value + "0" }

private fun exacta(v: Double) = sinCeros(numero(BigDecimal.valueOf(v), 12))

/** Para seguir escribiéndolo, sin perder nada: «0,123456789», «1500». */
fun carteraEscribe(v: Double?): String = v?.let { BigDecimal.valueOf(it).stripTrailingZeros().toPlainString().replace('.', ',') }.orEmpty()

/** Todo lo que hay, sin la cola de sumar decimales: 0.22452900999999997 es «0,22452901». */
fun carteraTodo(v: Double) = carteraEscribe(BigDecimal.valueOf(v).setScale(12, RoundingMode.HALF_EVEN).toDouble())

/** «Compra de 0,5 BTC a 48.000 €». Dice qué se apunta, no qué hacer. */
fun carteraApunte(o: CarteraOperacion, simbolo: String?): String {
    val que = simbolo?.ifEmpty { null } ?: "un activo"
    val unidades = o.cantidad?.let { "${exacta(it)}\u00a0$que" } ?: que
    val total = o.total?.let { importe(it, o.moneda) }
    return when (o.clase) {
        CarteraClase.COMPRA, CarteraClase.VENTA -> "${o.clase.nombre} de $unidades" +
            (o.precio?.let { " a ${importe(it, o.moneda)}" } ?: total?.let { " por $it en total" }).orEmpty()
        CarteraClase.RECOMPENSA -> "Recompensa de $unidades"
        CarteraClase.DIVIDENDO, CarteraClase.COMISION -> if (total == null) "${o.clase.nombre} de $unidades" else "${o.clase.nombre} de $que: $total"
    }
}

/** Lo que le falta a una operación para poder apuntarla. Lo demás lo mira el servidor. */
fun carteraFalta(o: CarteraOperacion): String? = when (o.clase) {
    CarteraClase.COMPRA, CarteraClase.VENTA -> if (o.cantidad == null) "Falta la cantidad." else if (o.precio == null && o.total == null) "Falta el precio." else null
    CarteraClase.DIVIDENDO -> if (o.total == null) "Falta el importe." else null
    CarteraClase.RECOMPENSA -> if (o.cantidad == null) "Falta la cantidad." else null
    CarteraClase.COMISION -> if (o.total == null && o.cantidad == null) "Falta el importe, o las unidades que se cobraron." else null
}

/** «BTC por encima de 70.000 € (una vez)». El precio, con todas sus cifras: es el que se ha puesto. */
fun carteraAlerta(a: CarteraActivo?, porEncima: Boolean, precio: Double, cadaVez: Boolean) =
    "${a?.simbolo ?: "Alerta"} por ${if (porEncima) "encima" else "debajo"} de ${carteraPrecioExacto(precio, a?.moneda.orEmpty())} (${if (cadaVez) "cada vez" else "una vez"})"

private val conPuntos = Regex("""(?!0+\.)\d{1,3}(\.\d{3})+(,\d*)?""")
private val conComas = Regex("""(?!0+,)\d{1,3}(,\d{3})+\.\d*""")
private val conEspacios = Regex("""(?!0+ )\d{1,3}( \d{3})+([.,]\d*)?""")
private val seguido = Regex("""\d*[.,]?\d*""")

/** Un precio como lo escribe la gente: «70.000» son setenta mil y «0.125», menos de uno. null: no se entiende o no vale. */
fun carteraLeePrecio(texto: String): Double? {
    val s = texto.replace('\u00a0', ' ').replace('\u202f', ' ').trim().removeSuffix("€").removeSuffix("$").removeSuffix("£").trim()
    val limpio = when {
        conPuntos.matches(s) -> s.replace(".", "").replace(',', '.')
        conComas.matches(s) -> s.replace(",", "")
        conEspacios.matches(s) -> s.replace(" ", "").replace(',', '.')
        seguido.matches(s) -> s.replace(',', '.')
        else -> return null
    }
    return limpio.toDoubleOrNull()?.takeIf { it > 0 && it <= MAX_PRECIO }
}

private val conUnPunto = Regex("""\d*\.\d*""")

/** Unas unidades, como en la web: con un solo punto, es el decimal. «1.500» BTC son uno y medio. */
fun carteraLeeCantidad(texto: String): Double? {
    val s = texto.trim()
    return if (conUnPunto.matches(s)) s.toDoubleOrNull()?.takeIf { it > 0 && it <= MAX_PRECIO } else carteraLeePrecio(s)
}

/** «hoy», «ayer», «el jueves» o «el 3 de noviembre». Hoy solo es hoy. */
fun carteraDia(dia: LocalDate, ahora: ZonedDateTime): String {
    val hoy = ahora.withZoneSameInstant(CARTERA_ZONA).toLocalDate()
    return when {
        dia == hoy -> "hoy"
        dia == hoy.minusDays(1) -> "ayer"
        dia < hoy && dia > hoy.minusDays(7) -> "el ${semana.format(dia)}"
        dia.year == hoy.year -> "el ${fecha.format(dia)}"
        else -> "el ${fechaYAno.format(dia)}"
    }
}

/** «hoy a las 12:05», «el jueves a la 1:30». */
fun carteraCuando(t: Instant, ahora: ZonedDateTime): String {
    val z = t.atZone(CARTERA_ZONA)
    return "${carteraDia(z.toLocalDate(), ahora)} ${if (z.hour == 1) "a la" else "a las"} ${hora.format(z)}"
}

/** De cuándo es su precio: «de las 12:05», «del jueves a las 17:35». De un cierre solo vale el día. */
fun carteraPrecioDe(a: CarteraActivo, ahora: ZonedDateTime): String? {
    val t = a.precioDe ?: return null
    val cuando = if (a.origen == "close") carteraDia(a.dia!!, ahora) else carteraCuando(t, ahora).removePrefix("hoy a ")
    return "de $cuando".replace("de el ", "del ")
}

/** Lo que manda en la pantalla: «Precios de las 12:05». */
fun carteraPreciosDe(v: CarteraTodo, ahora: ZonedDateTime): String? = v.masReciente?.let { a ->
    "${if (a.origen == "close") "Precios del cierre" else "Precios"} ${carteraPrecioDe(a, ahora)}"
}

/** En la ficha: de dónde sale el precio, y de cuándo es. */
fun carteraDeDonde(a: CarteraActivo, ahora: ZonedDateTime): String? {
    val de = carteraPrecioDe(a, ahora)
    return when (a.origen) {
        "manual" -> listOfNotNull("Puesto a mano", de).joinToString(", ")
        "close" -> listOfNotNull("Último cierre guardado", de).joinToString(", ")
        "operation" -> "El de tu última operación"
        else -> de?.let { "Precio $it" }
    }
}

/** Cómo va una alerta. */
fun carteraEstado(a: CarteraAlerta, ahora: ZonedDateTime): String {
    val salto = a.salto?.let { carteraCuando(it, ahora) }
    return when {
        esProvisional(a.id) -> "Sin enviar: aún no vigila nada"
        a.encendida -> if (salto == null) "Vigilando" else "Vigilando · saltó $salto"
        else -> if (salto == null) "Apagada" else "Saltó $salto"
    }
}

/** La gráfica, lista para dibujar: de 0 a 1, con el 0 a la izquierda y arriba. */
class CarteraTrazo(val x: List<Float>, val vale: List<Float>, val costo: List<Float>, val alto: Long, val bajo: Long, val desde: LocalDate, val hasta: LocalDate)

/** null: con menos de dos días no hay nada que dibujar. */
fun carteraTrazo(puntos: List<CarteraPunto>): CarteraTrazo? {
    val dias = puntos.mapNotNull { p -> runCatching { LocalDate.parse(p.dia) }.getOrNull()?.let { it to p } }.sortedBy { it.first }
    if (dias.size < 2 || dias.first().first == dias.last().first) return null
    var alto = dias.maxOf { maxOf(it.second.vale, it.second.costo) }
    var bajo = dias.minOf { minOf(it.second.vale, it.second.costo) }
    // Casi plana: que unos céntimos no parezcan un precipicio.
    if (alto - bajo < abs(alto) / 500 || alto == bajo) (abs(alto) / 100).coerceAtLeast(1).let { alto += it; bajo -= it }
    val desde = dias.first().first
    val hasta = dias.last().first
    fun y(v: Long) = (alto - v).toFloat() / (alto - bajo)
    return CarteraTrazo(
        dias.map { (it.first.toEpochDay() - desde.toEpochDay()).toFloat() / (hasta.toEpochDay() - desde.toEpochDay()) },
        dias.map { y(it.second.vale) }, dias.map { y(it.second.costo) }, alto, bajo, desde, hasta,
    )
}
