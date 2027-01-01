package io.github.odps.homeserver.nucleo

import java.time.Instant
import java.time.LocalDate
import java.time.LocalDateTime
import java.time.LocalTime
import java.time.ZonedDateTime
import java.time.format.DateTimeFormatter
import java.util.Locale
import kotlin.math.ceil
import kotlin.math.roundToInt

// Qué enseñan los widgets de Android, con lo que hay guardado en el móvil: aquí no se pide nada a la red. Los ve
// cualquiera que mire la pantalla: ni importes, ni papeles, ni nada de Cartera, Gastos o Dossier.

const val SIN_UNIR = "Abre Homeserver y une este móvil a tu servidor."

private val es: Locale = Locale.forLanguageTag("es-ES")
private val HORA = DateTimeFormatter.ofPattern("HH:mm")
private val HORA_CORTA = DateTimeFormatter.ofPattern("H:mm")
private val DIA = DateTimeFormatter.ofPattern("EEEE, d 'de' MMMM", es)
private val DIA_CORTO = DateTimeFormatter.ofPattern("EEEE d", es)
private val FECHA = DateTimeFormatter.ofPattern("d 'de' MMMM", es)

data class VistaWidget<F>(
    /** Debajo del nombre: el día o, si lo que hay es de antes, de cuándo es. */
    val de: String,
    val filas: List<F> = emptyList(),
    /** Lo que se dice en vez de las filas. */
    val frase: String? = null,
    /** Cuándo deja de valer tal cual: como mucho, a medianoche. */
    val hasta: Instant,
    /** [de] cuando hay poco sitio. */
    val corto: String = de,
)

private fun String.mayuscula() = replaceFirstChar { it.titlecase(es) }
private fun corta(h: String) = h.removePrefix("0")
private fun aLas(h: String) = "${if (corta(h).startsWith("1:")) "a la" else "a las"} ${corta(h)}"
private fun hastaLas(h: String) = "hasta ${aLas(h).removePrefix("a ")}"
private fun ZonedDateTime.medianoche(): Instant = toLocalDate().plusDays(1).atStartOfDay(zone).toInstant()
private fun Instant?.esDe(dia: LocalDate) = this?.atZone(AGENDA_ZONA)?.toLocalDate() == dia

/** null: es de hoy, y no hay nada que decir. */
private fun deAntes(de: Instant?, ahora: ZonedDateTime): String? {
    val z = de?.atZone(AGENDA_ZONA) ?: return null
    val hoy = ahora.toLocalDate()
    return when {
        z.toLocalDate() >= hoy -> null
        z.toLocalDate() == hoy.minusDays(1) -> "De ayer ${aLas(HORA_CORTA.format(z))}"
        else -> "Del ${FECHA.format(z)}"
    }
}

private fun noEsta(nombre: String, app: String, apps: Set<String>?) = "$nombre no está en tu cuenta.".takeIf { apps != null && app !in apps }

// ---- Agenda ----

sealed interface FilaWidgetAgenda {
    data class Dia(val texto: String) : FilaWidgetAgenda

    /** [cuando]: «17:00» o «ahora»; vacío, todo el día. [hasta]: solo en lo que está pasando. */
    data class Cosa(val cuando: String, val texto: String, val hasta: String? = null, /** Para TalkBack. */ val dice: String) : FilaWidgetAgenda {
        val ya get() = cuando == "ahora"
    }
}

/**
 * Lo que queda de hoy, y lo de mañana. Ni las rutinas, que ya se saben, ni los vencimientos de Papeles. [soloHoras]:
 * ni títulos ni nombres, solo a qué hora hay algo.
 */
fun widgetAgenda(e: Estado<AgendaHoy>, apps: Set<String>?, soloHoras: Boolean, ahora: Instant): VistaWidget<FilaWidgetAgenda> {
    val t = ahora.atZone(AGENDA_ZONA)
    val hoy = t.toLocalDate()
    val v = e.valor
    val de = deAntes(e.de, t) ?: DIA_CORTO.format(hoy).mayuscula()
    noEsta("Agenda", "agenda", apps)?.let { return VistaWidget(DIA_CORTO.format(hoy).mayuscula(), frase = it, hasta = t.medianoche()) }
    if (v == null) return VistaWidget(de, frase = "Abre Agenda una vez, y la tendrás aquí.", hasta = t.medianoche())
    val hoyHay = cosas(v, hoy, soloHoras, t.toLocalDateTime(), manana = false)
    val mananaHay = cosas(v, hoy.plusDays(1), soloHoras, t.toLocalDateTime(), manana = true)
    val filas = hoyHay + if (mananaHay.isEmpty()) emptyList() else listOf(FilaWidgetAgenda.Dia("Mañana")) + mananaHay
    fun seSabe(d: LocalDate) = e.de.esDe(hoy) || v.dias.any { it.dia == "$d" }
    val frase = when {
        filas.isNotEmpty() -> null
        !seSabe(hoy) -> "De hoy aún no se sabe nada. Toca para ponerla al día."
        !seSabe(hoy.plusDays(1)) -> "Nada más por hoy."
        else -> "Nada más hoy ni mañana."
    }
    return VistaWidget(de, filas, frase, cambiaAgenda(v, t))
}

private fun cosas(v: AgendaHoy, dia: LocalDate, soloHoras: Boolean, ahora: LocalDateTime, manana: Boolean): List<FilaWidgetAgenda.Cosa> {
    val minuto = ahora.withSecond(0).withNano(0)
    val hora = HORA.format(minuto)
    val u = agendaDe(dia, v.dias.find { it.dia == "$dia" }, v.tareas.filter { !it.hecha && !it.esDePapeles && it.titulo.isNotEmpty() && !it.vencida(minuto) })
    fun cosa(cuando: String?, ya: Boolean, titulo: String, que: String, hasta: String?): FilaWidgetAgenda.Cosa {
        val texto = if (soloHoras) que else titulo
        val fin = hasta?.let(::hastaLas)
        val dice = listOfNotNull(if (ya) "ahora" else cuando?.let(::aLas) ?: "todo el día", texto, fin).joinToString(", ")
        // Lo que aún no ha empezado dice cuándo acaba solo si no hay nada más que decir.
        return FilaWidgetAgenda.Cosa(
            if (ya) "ahora" else cuando?.let(::corta).orEmpty(), if (soloHoras && !ya && fin != null) "$texto, $fin" else texto, fin.takeIf { ya },
            if (manana) "Mañana $dice" else dice.mayuscula(),
        )
    }
    val filas = u.filas.mapNotNull { f ->
        when (f) {
            is AgendaFila.Suceso -> {
                val s = f.suceso
                // Lo que ya se ha dicho hoy no se repite mañana.
                if (s.rutina || s.titulo.isEmpty() || s.esDePapeles || f.paso(ahora) || manana && s.dia != "$dia") return@mapNotNull null
                val ya = !manana && s.empieza != null && (s.dia < "$dia" || s.empieza <= hora)
                (if (ya) "" else f.hora ?: "~") to cosa(f.hora, ya, s.titulo, if (s.esTarea) "Tarea" else "Cita", f.hasta)
            }
            is AgendaFila.Tarea -> (f.hora ?: "~") to cosa(f.hora, false, f.titulo, "Tarea", null)
        }
    }.sortedBy { it.first }.map { it.second } // lo de todo el día, al final: en uno pequeño taparía la próxima cita
    return filas + u.cumples.map { c -> cosa(null, false, "Cumpleaños de ${c.nombre}", "Cumpleaños", null) }
}

/** Cuándo empieza o acaba lo siguiente de hoy. Empezar, un minuto después: a la hora en punto aún «viene». */
private fun cambiaAgenda(v: AgendaHoy?, t: ZonedDateTime): Instant {
    val hoy = "${t.toLocalDate()}"
    val sucesos = v?.dias?.find { it.dia == hoy }?.sucesos.orEmpty()
    val empiezan = (sucesos.filter { it.dia == hoy }.mapNotNull { it.empieza } + v?.tareas.orEmpty().filter { it.dia == hoy && !it.hecha }.mapNotNull { it.hora })
        .map { LocalTime.parse(it).atDate(t.toLocalDate()).plusMinutes(1) }
    val acaban = sucesos.filter { (it.ultimo ?: it.dia) == hoy && it.acaba != "00:00" }.mapNotNull { it.acaba }.map { LocalTime.parse(it).atDate(t.toLocalDate()) }
    val sigue = (empiezan + acaban).filter { it > t.toLocalDateTime() }.minOrNull()?.atZone(t.zone)?.toInstant()
    return listOfNotNull(sigue, t.medianoche()).min()
}

/** Las que caben en [n] renglones. Un «Mañana» no se queda solo al final: si no cabe más, va en la propia fila. */
fun List<FilaWidgetAgenda>.caben(n: Int): List<FilaWidgetAgenda> = take(n).dropLastWhile { it is FilaWidgetAgenda.Dia }.ifEmpty {
    filterIsInstance<FilaWidgetAgenda.Cosa>().take(1).map { it.copy(cuando = "mañana", texto = "${it.cuando} ${it.texto}".trim()) }
}

fun List<FilaWidgetAgenda>.cosas(): Int = count { it is FilaWidgetAgenda.Cosa }

// ---- Noticias ----

private const val TITULARES = 5

/** Los titulares sin leer: el primero de cada sección, luego el segundo… Los de las redes, si no hay otros. */
fun widgetNoticias(e: Estado<Digest>, apps: Set<String>?, ahora: Instant): VistaWidget<Noticia> {
    val t = ahora.atZone(AGENDA_ZONA)
    val hoy = t.toLocalDate()
    val d = e.valor
    // El día es el del resumen, y no el de cuando se bajó: el de anoche es de ayer aunque se haya mirado esta mañana.
    val dia = d?.dia?.let { runCatching { LocalDate.parse(it) }.getOrNull() }
    val de = when {
        dia == null || dia >= hoy -> DIA.format(hoy).mayuscula()
        dia == hoy.minusDays(1) -> "De ayer, ${DIA_CORTO.format(dia)}"
        else -> "Del ${FECHA.format(dia)}"
    }
    noEsta("Noticias", "noticias", apps)?.let { return VistaWidget(DIA.format(hoy).mayuscula(), frase = it, hasta = t.medianoche()) }
    if (d == null) return VistaWidget(de, frase = "Abre Noticias una vez, y las tendrás aquí.", hasta = t.medianoche())
    val (redes, otras) = d.secciones.partition { it.tipo == "network" }
    val filas = titulares(otras).ifEmpty { titulares(redes) }
    val frase = when {
        filas.isNotEmpty() -> null
        dia != hoy -> "De hoy aún no hay nada. Toca para ver si ha llegado."
        d.todoLeido || d.total > 0 -> "Ya has leído todo lo que hay."
        else -> "Aún no hay noticias de hoy."
    }
    return VistaWidget(de, filas, frase, t.medianoche(), if (dia == null || dia >= hoy) DIA_CORTO.format(hoy).mayuscula() else de)
}

private fun titulares(secciones: List<Seccion>): List<Noticia> {
    // Varios medios publican la misma tal cual: sale una vez, y ninguna si ya se ha leído en otro.
    fun Noticia.igual() = titulo.trim().lowercase()
    val leidas = secciones.flatMap { it.noticias }.filter { it.leida }.mapTo(HashSet()) { it.igual() }
    val hay = secciones.map { s -> s.noticias.filter { !it.leida && it.titulo.isNotBlank() && it.igual() !in leidas } }
    return (0 until (hay.maxOfOrNull { it.size } ?: 0)).asSequence().flatMap { i -> hay.mapNotNull { it.getOrNull(i) } }
        .distinctBy { it.enlace }.distinctBy { it.igual() }.take(TITULARES).toList()
}

// ---- «Hoy toca» ----

private val DE_HOY = listOf("agenda", "entreno", "habitos", "libros")

/** La franja «Hoy» del inicio: [lineasDeHoy], tal cual o, con [soloHoras], sin títulos ni nombres. */
fun widgetHoy(
    agenda: Estado<AgendaHoy>, entreno: Estado<EntrenoHoy>, habitos: Estado<HabitosPantalla>, libros: Estado<LibrosInicio>, apps: Set<String>?, ahora: Instant,
    soloHoras: Boolean = false,
): VistaWidget<LineaHoy> {
    val t = ahora.atZone(AGENDA_ZONA)
    val dia = DIA.format(t).mayuscula()
    if (apps == null) return VistaWidget(dia, frase = "Abre Homeserver una vez, y tendrás aquí lo de hoy.", hasta = t.medianoche())
    if (DE_HOY.none { it in apps }) return VistaWidget(dia, frase = "Aquí sale lo de Agenda, Entreno, Hábitos y Libros, y no tienes ninguna.", hasta = t.medianoche())
    val filas = lineasDeHoy(agenda, entreno, habitos, libros, apps, ahora, soloHoras)
    val frase = when {
        filas.isNotEmpty() -> null
        // Sin saber lo de hoy de todas, no se puede decir que no haya nada.
        listOf("agenda" to agenda.de, "entreno" to entreno.de, "habitos" to habitos.de).all { (app, de) -> app !in apps || de.esDe(t.toLocalDate()) } -> "Hoy no te espera nada."
        else -> "De hoy no se sabe todo. Toca para ponerlo al día."
    }
    val de = deAntes(filas.deOtroDia(ahora), t)
    return VistaWidget(de ?: dia, filas, frase, cambiaAgenda(agenda.valor.takeIf { "agenda" in apps }, t), de ?: DIA_CORTO.format(t).mayuscula())
}

/** Para TalkBack: «A las 17:00» se entiende, y «17:00» también; una cifra sola va con lo suyo. */
fun LineaHoy.dice(app: String): String = listOf(cuando, texto).filter { it.isNotEmpty() }.joinToString(", ").mayuscula() + ". $app"

// ---- Seguir leyendo ----

/** Un [libro] o un artículo de Guardados. */
data class Leyendo(
    val app: String,
    val id: String,
    val titulo: String,
    /** «42 % · Capítulo 3», «Quedan 12 min · Un periódico». */
    val como: String,
    val parte: Float,
    /** Lo que queda de un artículo. null: no se sabe, o es un libro. */
    val minutos: Int? = null,
    val libro: Libro? = null,
)

/** Lo que falta de un artículo de [minutos], con [parte] visto. 0: no se sabe. */
fun quedaDeLeer(minutos: Int, parte: Float?): Int = if (minutos == 0) 0 else ceil(minutos * (1 - (parte ?: 0f))).toInt().coerceIn(1, minutos)

/** Lo último que se leyó y sigue a medias, sea un libro o un artículo. No caduca: por dónde se va no dice que sea de hoy. */
fun widgetLeyendo(libros: Estado<LibrosInicio>, leer: Estado<LeerLista>, sitios: Map<String, LeerSitio>, apps: Set<String>?, ahora: Instant): VistaWidget<Leyendo> {
    val medianoche = ahora.atZone(AGENDA_ZONA).medianoche()
    fun solo(frase: String) = VistaWidget<Leyendo>("", frase = frase, hasta = medianoche)
    if (apps != null && "libros" !in apps && "leer" !in apps) return solo("Aquí sale lo que lees en Libros o en Guardados, y no tienes ninguna de las dos.")
    val deLibros = libros.valor.takeIf { apps == null || "libros" in apps }
    val deLeer = leer.valor.takeIf { apps == null || "leer" in apps }
    if (deLibros == null && deLeer == null) return solo("Abre lo que estés leyendo una vez, y lo tendrás aquí.")

    val libro = aMedias(deLibros, null).firstOrNull { it.titulo.isNotEmpty() && (it.sitio?.parte ?: 0.0) < .995 }
    val articulo = deLeer?.pendientes.orEmpty().filter { it.listo && !it.leido && it.titulo.isNotEmpty() && it.id in sitios }.maxByOrNull { sitios.getValue(it.id).hora }
    val gana = when {
        libro == null && articulo == null -> return solo("No tienes nada a medias. Toca para elegir qué leer.")
        articulo == null -> deLibro(libro!!)
        libro != null && (libro.sitio?.hora ?: Instant.EPOCH).toEpochMilli() >= sitios.getValue(articulo.id).hora -> deLibro(libro)
        else -> deArticulo(articulo, sitios.getValue(articulo.id))
    }
    return VistaWidget("", listOf(gana), hasta = medianoche)
}

private fun deLibro(l: Libro): Leyendo {
    val s = l.sitio
    val cuanto = s?.let { "${(it.parte * 100).roundToInt()} %" } ?: "Sin abrir aún"
    return Leyendo("libros", l.id, l.titulo, listOfNotNull(cuanto, s?.texto?.trim()?.ifEmpty { null }).joinToString(" · "), (s?.parte ?: 0.0).toFloat().coerceIn(0f, 1f), libro = l)
}

private fun deArticulo(f: LeerFila, s: LeerSitio): Leyendo {
    val quedan = quedaDeLeer(f.minutos, s.parte).takeIf { it > 0 }
    val cuanto = when (quedan) {
        null -> "A medias"
        1 -> "Queda 1 min"
        else -> "Quedan $quedan min"
    }
    return Leyendo("leer", f.id, f.titulo, listOfNotNull(cuanto, f.sitio.ifEmpty { null }).joinToString(" · "), s.parte.coerceIn(0f, 1f), quedan)
}

// ---- Qué cabe ----

// Android elige, de las formas que se le dan, la más grande que entra. Las medidas van por arriba: más vale una fila
// menos que una cortada.
private const val RENGLON = 1.4f // alto de una línea, en tamaños de letra: la serif de Android llega a 1,36
private const val ESTRECHO = 110f
private const val ANCHO = 210f
private const val DEDO = 48f
private const val GRANDE = 1.4f // la misma que `letraGrande`

/** Desde qué tamaño, en dp, vale esta forma, y qué lleva. [renglones]: los del título de cada fila. */
data class FormaWidget(val ancho: Float, val alto: Float, val filas: Int, val cabecera: Boolean, val apilada: Boolean, val renglones: Int) {
    val estrecha get() = ancho == ESTRECHO
}

/**
 * Cómo son las filas de cada uno, en sp: el título y lo pequeño, que va [alLado] o, en estrecho o con la letra grande,
 * encima. [renglones], los del título, y [apilados], los que se le dan cuando es estrecho.
 */
enum class FilasDeWidget(private val titulo: Float, private val menor: Float, private val alLado: Boolean, private val renglones: Int, private val apilados: Int, private val maximo: Int, private val ancho: Float = ANCHO) {
    AGENDA(16f, 13f, true, 1, 2, 5),
    HOY(16f, 13f, true, 2, 2, 3, 300f), // con el nombre de la app al otro lado: en menos, el texto no cabe
    NOTICIAS(15f, 13f, false, 2, 3, TITULARES);

    private fun alto(letra: Float, apilada: Boolean, renglones: Int) = maxOf(DEDO, 12 + RENGLON * letra * (titulo * renglones + if (apilada) menor else 0f))

    /** Para [cuantas] filas con la letra a [letra]. Dieciséis como mucho, que es el tope de Android. */
    fun formas(letra: Float, cuantas: Int): List<FormaWidget> {
        val cabecera = 16 + RENGLON * letra * (19 + 13)
        val grande = letra > GRANDE
        // Con la letra grande todo va apilado, y a lo ancho solo cambia que el título cabe en menos renglones.
        val aLoAncho = (if (grande) 2..minOf(cuantas, maximo) else IntRange.EMPTY).map { n ->
            val x = if (alLado) 1 else renglones
            FormaWidget(ANCHO * GRANDE, cabecera + n * alto(letra, true, x) + 8, n, cabecera = true, apilada = true, x)
        }
        val anchos = if (grande) listOf(ESTRECHO) else listOf(ESTRECHO, ancho * maxOf(letra, 1f))
        return aLoAncho + anchos.flatMap { ancho ->
            val apilada = !alLado || ancho == ESTRECHO
            val r = if (ancho == ESTRECHO) apilados else renglones
            // Muy bajo: una fila o dos, y sin nombre.
            setOf(1, r).map { FormaWidget(ancho, alto(letra, apilada, it) + 8, 1, cabecera = false, apilada, it) } +
                listOfNotNull(FormaWidget(ancho, 2 * alto(letra, apilada, 1) + 8, 2, cabecera = false, apilada, 1).takeIf { cuantas > 1 }) +
                // Una fila más con títulos de un renglón vale más que un hueco.
                (if (apilada) setOf(r) else setOf(1, r)).flatMap { x ->
                    (1..minOf(cuantas, maximo)).map { n -> FormaWidget(ancho, cabecera + n * alto(letra, apilada, x) + 8, n, cabecera = true, apilada, x) }
                }
        }
    }
}

enum class SitioPortada { NO, AL_LADO, ARRIBA }

/** Como [FormaWidget], para «Seguir leyendo». [rotulo]: cabe también decir qué es. */
data class FormaLeyendo(val ancho: Float, val alto: Float, val portada: SitioPortada, val renglones: Int, val rotulo: Boolean)

fun formasLeyendo(letra: Float): List<FormaLeyendo> {
    fun alto(renglones: Int, rotulo: Boolean) = 34 + RENGLON * letra * (17 * renglones + 13 + if (rotulo) 13 else 0)
    val ancho = ANCHO * letra.coerceIn(1f, 1.5f)
    return (1..3).flatMap { r ->
        listOf(FormaLeyendo(ESTRECHO, alto(r, false), SitioPortada.NO, r, false), FormaLeyendo(ancho, alto(r, r > 1), SitioPortada.AL_LADO, r, r > 1))
    } + FormaLeyendo(ESTRECHO, alto(2, false) + 84, SitioPortada.ARRIBA, 2, false)
}
