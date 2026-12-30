package io.github.odps.homeserver.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicText
import androidx.compose.foundation.text.TextAutoSize
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.BiasAlignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.clearAndSetSemantics
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.withStyle
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import io.github.odps.homeserver.nucleo.GastosFicha
import io.github.odps.homeserver.nucleo.GastosLinea
import io.github.odps.homeserver.nucleo.GastosMes
import io.github.odps.homeserver.nucleo.GastosMovimiento
import io.github.odps.homeserver.nucleo.GastosRechazo
import io.github.odps.homeserver.nucleo.GastosSuscripcion
import java.text.Normalizer
import java.time.LocalDate
import java.time.YearMonth
import java.time.format.DateTimeFormatter
import java.time.temporal.ChronoUnit
import java.util.Locale
import kotlin.math.abs

// ---- Lo que se dice ----

private val es: Locale = Locale.forLanguageTag("es-ES")
private val mesSolo = DateTimeFormatter.ofPattern("LLLL", es)
private val mesConAno = DateTimeFormatter.ofPattern("LLLL yyyy", es)
private val diaCorto = DateTimeFormatter.ofPattern("d 'de' MMMM", es)
private val diaConAno = DateTimeFormatter.ofPattern("d 'de' MMMM 'de' yyyy", es)
private const val DURO = "\u00a0" // un importe no se parte en dos líneas

/** «1.234,50 €», sin signo. [corto]: «600 €», para una frase. */
fun eurosGastos(centimos: Long, corto: Boolean = false): String {
    val c = abs(centimos)
    val enteros = (c / 100).toString().reversed().chunked(3).joinToString(".").reversed()
    return if (corto && c % 100 == 0L) "$enteros$DURO€" else "$enteros,${(c % 100).toString().padStart(2, '0')}$DURO€"
}

/** Lo que se puede ir escribiendo en un importe: con coma o con punto, según el teclado. */
fun importeGastosVale(texto: CharSequence) = Regex("""\d{0,9}([.,]\d{0,2})?""").matches(texto)

/** «12,4» son 1240. 0: no hay nada. */
fun centimosGastos(texto: CharSequence): Long {
    if (!importeGastosVale(texto)) return 0
    val (enteros, decimales) = "$texto".replace('.', ',').split(',').let { it[0] to it.getOrElse(1) { "" } }
    return (enteros.toLongOrNull() ?: 0) * 100 + decimales.padEnd(2, '0').toLong()
}

/** Para seguir escribiéndolo: «12,40», «600». */
fun importeGastos(centimos: Long): String = when {
    centimos == 0L -> ""
    centimos % 100 == 0L -> "${centimos / 100}"
    else -> "${centimos / 100},${(centimos % 100).toString().padStart(2, '0')}"
}

fun mesGastos(mes: YearMonth, hoy: LocalDate): String = (if (mes.year == hoy.year) mesSolo else mesConAno).format(mes).mayuscula()

fun quedaGastos(queda: Long, presupuesto: Long) =
    if (queda >= 0) "Quedan ${eurosGastos(queda, true)} de ${eurosGastos(presupuesto, true)}" else "${eurosGastos(queda, true)} por encima de ${eurosGastos(presupuesto, true)}"

fun diasGastos(hoy: LocalDate): String = when (val n = hoy.lengthOfMonth() - hoy.dayOfMonth) {
    0 -> "Hoy se acaba el mes"
    1 -> "Falta 1 día"
    else -> "Faltan $n días"
}

fun trasApuntarGastos(categoria: String, queda: Long) =
    if (queda >= 0) "$categoria: te quedan ${eurosGastos(queda, true)}" else "$categoria: ${eurosGastos(queda, true)} por encima"

/** «5 de noviembre», con el año si es otro. */
fun fechaGastos(d: LocalDate, hoy: LocalDate) = (if (d.year == hoy.year) diaCorto else diaConAno).format(d)

/** Cuándo toca un cobro. */
fun cobroGastos(proximo: String, hoy: LocalDate): String {
    val d = runCatching { LocalDate.parse(proximo) }.getOrNull() ?: return proximo
    return when (val n = ChronoUnit.DAYS.between(hoy, d)) {
        0L -> "Se cobra hoy"
        1L -> "Se cobra mañana"
        in 2..14 -> "En $n días, el ${fechaGastos(d, hoy)}"
        else -> if (n < 0) "Tocaba el ${fechaGastos(d, hoy)}" else "El ${fechaGastos(d, hoy)}"
    }
}

fun cadaGastos(cada: String) = when (cada) {
    "weekly" -> "Cada semana"
    "monthly" -> "Cada mes"
    "every_2_months" -> "Cada 2 meses"
    "quarterly" -> "Cada 3 meses"
    "every_6_months" -> "Cada 6 meses"
    "yearly" -> "Cada año"
    else -> "" // de un servidor más nuevo
}

fun avisoGastos(dias: Int) = when (dias) {
    -1 -> "Sin aviso"
    0 -> "El mismo día"
    1 -> "1 día antes"
    else -> "$dias días antes"
}

/** Todo lo de una ficha en una línea: para comparar dos. */
fun fichaGastos(f: GastosFicha, hoy: LocalDate): String {
    fun d(x: String) = runCatching { fechaGastos(LocalDate.parse(x), hoy) }.getOrDefault(x)
    return when (f) {
        is GastosMovimiento -> listOf(f.nombre, eurosGastos(f.centimos), if (f.ingreso) "ingreso" else null, d(f.dia), f.categoria ?: "categoría automática", f.cuenta, f.nota)
        is GastosSuscripcion -> listOf(
            f.nombre, eurosGastos(f.centimos), cadaGastos(f.cada).lowercase(), "próximo cobro, el ${d(f.proximo)}",
            if (f.aviso < 0) "sin aviso" else "aviso ${avisoGastos(f.aviso).lowercase()}", f.categoria, f.cuenta, f.nota,
        )
    }.filterNot { it.isNullOrEmpty() }.joinToString(" · ")
}

private val tildes = Regex("\\p{M}+")
private fun llano(s: String) = Normalizer.normalize(s.lowercase(es), Normalizer.Form.NFD).replace(tildes, "")

/** Los que tienen todas las palabras de [que], sin mirar tildes. [categoria]: [que] es una, y solo lo suyo («Ocio» no es «Negocio»). */
fun buscaGastos(todos: List<GastosMovimiento>, que: String, categoria: Boolean = false): List<GastosMovimiento> {
    if (categoria) return todos.filter { !it.automatica && (it.categoria ?: "Sin categoría") == que }
    val palabras = llano(que).split(' ').filter { it.isNotEmpty() }
    if (palabras.isEmpty()) return todos
    return todos.filter { m ->
        val suyo = llano(listOfNotNull(m.nombre, m.categoria ?: if (m.automatica) null else "Sin categoría", m.cuenta, m.nota).joinToString(" "))
        palabras.all { it in suyo }
    }
}

// ---- Lo que se ve ----

private val cifraLista = Estilo.fila.copy(fontFeatureSettings = "tnum")

/** El mes: lo gastado y, si hay presupuesto, si se va más deprisa que los días. */
@Composable
fun MesGastos(v: GastosMes?, mes: YearMonth, hoy: LocalDate, ve: (YearMonth) -> Unit) {
    val actual = YearMonth.from(hoy)
    Column(Modifier.fillMaxWidth()) {
        Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically) {
            Text(mesGastos(mes, hoy), Modifier.weight(1f).semantics { heading() }, style = Estilo.seccion, color = color.ink)
            BotonIcono(Iconos.vuelve, "Mes anterior") { ve(mes.minusMonths(1)) }
            if (mes < actual) BotonIcono(Iconos.sigue, "Mes siguiente") { ve(mes.plusMonths(1)) } else Spacer(Modifier.size(Medida.tap))
        }
        if (v == null) return@Column
        Column(Modifier.semantics(mergeDescendants = true) {}) {
            Etiqueta("Gastado", Modifier.padding(top = Medida.s1))
            CifraGastos(eurosGastos(v.gastado))
            if (v.ingresado > 0) Text("Ingresos: ${eurosGastos(v.ingresado, true)}", style = Estilo.cuerpo, color = color.ink2)
            if (v.presupuesto > 0) {
                val cuanto = if (mes == actual) hoy.dayOfMonth.toFloat() / hoy.lengthOfMonth() else null
                Spacer(Modifier.height(Medida.s3))
                ReglaGastos(v.delPresupuesto, v.presupuesto, 10.dp, cuanto)
                Text(quedaGastos(v.queda, v.presupuesto), Modifier.padding(top = Medida.s1), style = Estilo.fila, color = if (v.queda < 0) color.danger else color.ink)
                val fuera = v.gastado - v.delPresupuesto
                val pie = listOfNotNull(if (mes == actual) diasGastos(hoy) else null, if (fuera > 0) "${eurosGastos(fuera, true)} sin presupuesto" else null)
                if (pie.isNotEmpty()) Text(pie.joinToString(" · "), style = Estilo.menor, color = color.muted)
            }
        }
    }
}

/** Lo que manda en la pantalla. Se encoge antes que partirse. */
@Composable
fun CifraGastos(texto: String) = BasicText(
    texto, Modifier.fillMaxWidth(), style = Estilo.titulo.copy(color = color.ink, fontSize = 52.sp), maxLines = 1,
    autoSize = TextAutoSize.StepBased(minFontSize = 20.sp, maxFontSize = 52.sp, stepSize = 1.sp),
)

/** Lo gastado sobre su presupuesto. [hoy]: por dónde va el mes, para ver si se va más deprisa. */
@Composable
fun ReglaGastos(gastado: Long, presupuesto: Long, alto: Dp, hoy: Float? = null) {
    val lleno = (gastado.toFloat() / presupuesto).coerceIn(0f, 1f)
    Column(Modifier.fillMaxWidth().clearAndSetSemantics {}) { // lo dice el texto de al lado
        Box(Modifier.fillMaxWidth().height(if (hoy != null) alto + 8.dp else alto), Alignment.CenterStart) {
            Box(Modifier.fillMaxWidth().height(alto).background(color.rule, CircleShape))
            if (lleno > 0) Box(Modifier.fillMaxWidth(lleno).height(alto).background(if (gastado > presupuesto) color.danger else aspecto.accent, CircleShape))
            if (hoy != null) Box(Modifier.fillMaxWidth(hoy).fillMaxHeight(), Alignment.CenterEnd) { Box(Modifier.width(2.dp).fillMaxHeight().background(color.ink)) }
        }
        if (hoy != null) Box(Modifier.fillMaxWidth()) { Text("hoy", Modifier.align(BiasAlignment(2 * hoy - 1, 0f)), style = Estilo.menor, color = color.muted) }
    }
}

/** [toca]: enseña lo suyo en la lista. */
@Composable
fun LineaGastos(l: GastosLinea, modifier: Modifier = Modifier, toca: () -> Unit) {
    Column(
        modifier.fillMaxWidth().clip(RoundedCornerShape(Medida.rS)).clickable(role = Role.Button, onClickLabel = "Ver lo apuntado", onClick = toca).heightIn(min = Medida.tap).padding(vertical = 10.dp),
        Arrangement.spacedBy(6.dp, Alignment.CenterVertically),
    ) {
        val nombre = l.nombre.ifEmpty { "Sin categoría" }
        if (l.presupuesto == 0L) return@Column DosLados(nombre, eurosGastos(l.gastado), color.ink)
        DosLados(nombre, if (l.pasada) "${eurosGastos(l.queda)} por encima" else "te quedan ${eurosGastos(l.queda)}", if (l.pasada) color.danger else color.ink2)
        ReglaGastos(l.gastado, l.presupuesto, 5.dp)
        Text("${eurosGastos(l.gastado, true)} de ${eurosGastos(l.presupuesto, true)}", style = Estilo.menor, color = color.muted)
    }
}

/** Con la letra muy grande, uno debajo del otro. */
@Composable
private fun DosLados(izquierda: String, derecha: String, tinta: Color) {
    if (letraGrande) Column {
        Text(izquierda, style = Estilo.fila, color = color.ink)
        Text(derecha, style = cifraLista, color = tinta)
    } else Row(Modifier.fillMaxWidth(), Arrangement.spacedBy(12.dp)) {
        Text(izquierda, Modifier.weight(1f), style = Estilo.fila, color = color.ink)
        Text(derecha, style = cifraLista, color = tinta)
    }
}

@Composable
fun DiaGastos(dia: String, gastado: Long, hoy: LocalDate, modifier: Modifier = Modifier) {
    Column(modifier.padding(top = 18.dp).semantics(mergeDescendants = true) { heading() }) {
        Row(Modifier.fillMaxWidth().padding(bottom = Medida.s1), Arrangement.spacedBy(12.dp), Alignment.Bottom) {
            Etiqueta(runCatching { diaCercano(LocalDate.parse(dia), hoy) }.getOrDefault(dia), Modifier.weight(1f))
            if (gastado > 0) Text(eurosGastos(gastado), style = Estilo.cifra, color = color.muted)
        }
        Linea(tinta = color.rule)
    }
}

@Composable
fun FilaGastos(m: GastosMovimiento, sinEnviar: Boolean, ultima: Boolean, modifier: Modifier = Modifier, abre: () -> Unit) = Column(modifier) {
    Column(
        Modifier.fillMaxWidth().clip(RoundedCornerShape(Medida.rS)).clickable(role = Role.Button, onClickLabel = "Corregir", onClick = abre).heightIn(min = 56.dp).padding(vertical = 8.dp),
        Arrangement.spacedBy(1.dp, Alignment.CenterVertically),
    ) {
        DosLados(m.nombre, (if (m.ingreso) "+" else "") + eurosGastos(m.centimos), if (m.ingreso) color.ok else color.ink)
        PieGastos(
            listOfNotNull(
                m.categoria ?: if (m.automatica) "Automática" else "Sin categoría", m.cuenta,
                if (m.origen == "assistant") "Talia" else if (m.origen == "subscription") "suscripción" else null, m.nota,
            ).joinToString(" · "), if (sinEnviar) "sin enviar" else null,
        )
    }
    if (!ultima) Linea()
}

@Composable
private fun PieGastos(texto: String, marca: String?) {
    val acento = aspecto.accent
    Text(
        buildAnnotatedString {
            append(texto)
            if (marca != null) withStyle(SpanStyle(acento, fontWeight = FontWeight.SemiBold)) { append(" · $marca") }
        },
        style = Estilo.menor, color = color.muted,
    )
}

/** Si ya toca, el cobro se registra desde aquí. */
@Composable
fun SuscripcionGastos(s: GastosSuscripcion, sinEnviar: Boolean, hoy: LocalDate, ultima: Boolean, modifier: Modifier = Modifier, cobra: () -> Unit, abre: () -> Unit) = Column(modifier) {
    val toca = s.proximo <= "$hoy"
    Column(
        Modifier.fillMaxWidth().clip(RoundedCornerShape(Medida.rS)).clickable(role = Role.Button, onClickLabel = "Corregir", onClick = abre).heightIn(min = 56.dp).padding(vertical = 10.dp),
        Arrangement.spacedBy(1.dp, Alignment.CenterVertically),
    ) {
        DosLados(s.nombre, eurosGastos(s.centimos), color.ink)
        Text(cobroGastos(s.proximo, hoy), style = Estilo.cuerpo.copy(fontWeight = if (toca) FontWeight.SemiBold else FontWeight.Normal), color = if (toca) color.warn else color.ink2)
        PieGastos(
            listOfNotNull(cadaGastos(s.cada).ifEmpty { null }, if (s.cada != "monthly") "unos ${eurosGastos(s.alMes)} al mes" else null, s.cuenta, s.nota).joinToString(" · "),
            if (s.cobrando) "cobro sin enviar" else if (sinEnviar) "sin enviar" else null,
        )
    }
    if (toca && !s.cobrando) Boton("Registrar cobro", Modifier.padding(bottom = 12.dp).semantics { contentDescription = "Registrar cobro de ${s.nombre}" }, onClick = cobra)
    if (!ultima) Linea()
}

/** Lo que no ha querido el servidor. [nombre]: de qué va, si era borrar o cobrar. */
@Composable
fun RechazoGastos(
    x: GastosRechazo, nombre: String?, hoy: LocalDate, modifier: Modifier = Modifier,
    otraVez: () -> Unit, descarta: () -> Unit, ponLoMio: () -> Unit, cambia: () -> Unit,
) {
    val mia = x.mia
    val ahora = x.ahora
    val titulo = when {
        mia != null -> "${mia.nombre.ifBlank { "Sin concepto" }} · ${eurosGastos(mia.centimos)}"
        x.r.op.endsWith("charge") -> "Registrar el cobro de ${nombre ?: "una suscripción"}"
        else -> "Borrar ${nombre ?: "algo que apuntaste"}"
    }
    if (!x.eligiendo && !x.soloDecirlo) return NoQuerida(titulo, x.r.motivo, otraVez, descarta, modifier, cambia.takeIf { mia != null })
    Column(modifier.fillMaxWidth().padding(vertical = 10.dp), Arrangement.spacedBy(3.dp)) {
        Text(titulo, style = Estilo.fila, color = color.ink)
        Text(x.r.motivo, style = Estilo.menor, color = color.danger)
        if (mia != null && ahora != null && x.eligiendo) {
            Text("Ahora: ${fichaGastos(ahora, hoy)}", Modifier.padding(top = Medida.s1), style = Estilo.cuerpo, color = color.ink)
            Text("Lo tuyo: ${fichaGastos(mia, hoy)}", style = Estilo.cuerpo, color = color.ink)
            Botones {
                Boton("Poner lo mío", onClick = ponLoMio)
                Boton("Dejar lo de ahora", onClick = descarta)
            }
        } else Botones { Boton("Vale", onClick = descarta) }
    }
}
