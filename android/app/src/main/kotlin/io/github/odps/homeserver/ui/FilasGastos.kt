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
import androidx.compose.material3.Icon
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

/** Lo que contesta a «¿cómo voy?»: el importe, sin céntimos desde 10 €, y nunca más de lo que hay. */
fun mandaGastos(v: GastosMes, mes: YearMonth, hoy: LocalDate): Pair<String, String?> {
    fun e(c: Long) = eurosGastos(if (abs(c) < 1000) c else c / 100 * 100, true)
    val actual = mes == YearMonth.from(hoy)
    val n = hoy.lengthOfMonth() - hoy.dayOfMonth
    val dias = if (n == 1) "1 día" else "$n días"
    return when {
        v.presupuesto <= 0 -> if (actual) "Llevas ${e(v.gastado)}" to "este mes" else "Gastaste ${e(v.gastado)}" to null
        !actual -> (if (v.queda < 0) "Te pasaste ${e(v.queda)}" else "Sobraron ${e(v.queda)}") to null
        v.queda < 0 -> "Te has pasado ${e(v.queda)}" to if (n == 0) "y hoy acaba el mes" else if (n == 1) "y queda 1 día" else "y quedan $dias"
        else -> "Quedan ${e(v.queda)}" to if (n == 0) "para hoy, que acaba el mes" else "para $dias"
    }
}

/** Lo de debajo de la regla: con los céntimos, y lo que no entra en el presupuesto. */
fun pieGastos(v: GastosMes): String {
    val fuera = v.gastado - v.delPresupuesto
    return listOfNotNull(
        if (v.presupuesto > 0) "${eurosGastos(v.delPresupuesto)} de ${eurosGastos(v.presupuesto)}" else "Gastos ${eurosGastos(v.gastado)}",
        if (v.presupuesto > 0 && fuera > 0) "Gastos ${eurosGastos(v.gastado)}" else null,
        if (v.ingresado > 0) "Ingresos ${eurosGastos(v.ingresado)}" else null,
    ).joinToString(" · ")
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

/** El mes: lo que queda o lo que se lleva y, si hay presupuesto, si se va más deprisa que los días. */
@Composable
fun MesGastos(v: GastosMes?, mes: YearMonth, hoy: LocalDate, ve: (YearMonth) -> Unit) {
    val actual = YearMonth.from(hoy)
    Column(Modifier.fillMaxWidth()) {
        Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically) {
            Text(mesGastos(mes, hoy), Modifier.weight(1f).semantics { heading() }, style = Estilo.seccion, color = color.ink)
            BotonIcono(Iconos.vuelve, "Mes anterior") { ve(mes.minusMonths(1)) }
            if (mes < actual) BotonIcono(Iconos.sigue, "Mes siguiente") { ve(mes.plusMonths(1)) } else {
                Box(Modifier.size(Medida.tap), Alignment.Center) { Icon(Iconos.sigue, null, Modifier.size(23.dp * crece), color.rule) } // apagada: la otra no baila
            }
        }
        if (v == null) return@Column
        Column(Modifier.semantics(mergeDescendants = true) {}) {
            val (manda, para) = mandaGastos(v, mes, hoy)
            Manda(manda, Modifier.fillMaxWidth(), numero = true)
            if (para != null) Text(para, style = Estilo.texto, color = color.ink2)
            if (v.presupuesto > 0) {
                Spacer(Modifier.height(Medida.s2))
                ReglaGastos(v.delPresupuesto, v.presupuesto, 8.dp, if (mes == actual) hoy.dayOfMonth.toFloat() / hoy.lengthOfMonth() else null)
            }
            Text(sinPartir(pieGastos(v)), Modifier.padding(top = Medida.s1), style = Estilo.menor.copy(fontFeatureSettings = "tnum"), color = color.muted)
        }
    }
}

/** Lo gastado sobre su presupuesto; pasarse no es un error, y no va en rojo. [hoy]: por dónde va el mes, para ver si se va más deprisa. */
@Composable
fun ReglaGastos(gastado: Long, presupuesto: Long, alto: Dp, hoy: Float? = null) {
    val lleno = (gastado.toFloat() / presupuesto).coerceIn(0f, 1f)
    Column(Modifier.fillMaxWidth().clearAndSetSemantics {}) { // lo dice el texto de al lado
        Box(Modifier.fillMaxWidth().height(if (hoy != null) alto + 8.dp else alto), Alignment.CenterStart) {
            Box(Modifier.fillMaxWidth().height(alto).background(color.rule, CircleShape))
            if (lleno > 0) Box(Modifier.fillMaxWidth(lleno).height(alto).background(if (gastado > presupuesto) color.warn else aspecto.accent, CircleShape))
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
        DosLados(nombre, if (l.pasada) "${eurosGastos(l.queda)} por encima" else "te quedan ${eurosGastos(l.queda)}", if (l.pasada) color.warn else color.ink2)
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

/** [gastado]: null si solo hay un gasto, que ya se ve en su fila. */
@Composable
fun DiaGastos(dia: String, gastado: Long?, hoy: LocalDate, modifier: Modifier = Modifier) {
    Column(modifier.padding(top = 18.dp).semantics(mergeDescendants = true) { heading() }) {
        Row(Modifier.fillMaxWidth().padding(bottom = Medida.s1), Arrangement.spacedBy(12.dp), Alignment.Bottom) {
            Etiqueta(runCatching { diaCercano(LocalDate.parse(dia), hoy) }.getOrDefault(dia), Modifier.weight(1f))
            if (gastado != null) Text(eurosGastos(gastado), style = Estilo.cifra, color = color.muted)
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
            ).joinToString(" · "), if (sinEnviar) "por mandar" else null,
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
            if (s.cobrando) "cobro por mandar" else if (sinEnviar) "por mandar" else null,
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
    NoQuerida(titulo, x.r.motivo, modifier) {
        if (mia != null && ahora != null && x.eligiendo) {
            Text("Ahora: ${fichaGastos(ahora, hoy)}", Modifier.padding(top = Medida.s1), style = Estilo.cuerpo, color = color.ink)
            Text("Lo tuyo: ${fichaGastos(mia, hoy)}", style = Estilo.cuerpo, color = color.ink)
            Botones {
                Boton("Poner lo mío", onClick = ponLoMio)
                Boton("Dejar lo que hay", onClick = descarta)
            }
        } else Botones { Boton("Vale", onClick = descarta) }
    }
}
