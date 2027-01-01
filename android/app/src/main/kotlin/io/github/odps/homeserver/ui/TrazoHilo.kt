package io.github.odps.homeserver.ui

import androidx.compose.foundation.Canvas
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.aspectRatio
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.remember
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.drawBehind
import androidx.compose.ui.draw.drawWithContent
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.Matrix
import androidx.compose.ui.graphics.Path
import androidx.compose.ui.graphics.PathEffect
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.graphics.StrokeJoin
import androidx.compose.ui.graphics.drawscope.DrawScope
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.role
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import androidx.core.graphics.scale
import io.github.odps.homeserver.abre
import io.github.odps.homeserver.nucleo.HiloMadriguera
import io.github.odps.homeserver.nucleo.HiloPaso
import io.github.odps.homeserver.nucleo.en
import kotlin.math.abs
import kotlin.math.max
import kotlinx.coroutines.flow.map

// El hilo es el objeto de la app: un trazo que no se corta, con un nudo por paso. Relleno, leído; aro, abierto; de
// puntos, todavía no. Las medidas son las de apps/hilo/web_hilo.go. El garabato sale del id, siempre el mismo.

private const val ANCHO = 336f
private const val ALTO = 76f
private const val MARGEN = 15f // para que quepa el halo en los extremos
private const val COLUMNA = 88f // la del hilo de pie
private const val CABEZA = 22f // a qué altura va el nudo en su fila

fun semillaHilo(id: String) = id.hashCode().toLong()

/** Un número entre -1 y 1, siempre el mismo para la misma semilla y el mismo nudo. */
fun vaivenHilo(semilla: Long, i: Int): Float {
    var x = semilla.toULong() * 0x9e3779b97f4a7c15uL + i.toULong() * 0xbf58476d1ce4e5b9uL
    x = x xor (x shr 31)
    x *= 0x94d049bb133111ebuL
    x = x xor (x shr 29)
    return (x % 2001uL).toFloat() / 1000f - 1f
}

/** Solo se enreda en lo andado: de puntos, una lazada parece otro nudo. */
private fun lazada(semilla: Long, i: Int, andado: Boolean): Boolean {
    val resto = (i + semilla).mod(3)
    return andado && (resto == 0 || resto == 1 && vaivenHilo(semilla, 50 + i) > .4f)
}

/** Está andado si se ha leído y el que viene ya se puede abrir. */
private fun andado(de: HiloPaso, a: HiloPaso) = de.leido && !a.cerrado

private class Tintas(val hilo: Color, val falta: Color, val papel: Color)

@Composable
private fun tintas(dejada: Boolean = false) = Tintas(if (dejada) color.ink2 else aspecto.accent, color.field, color.paper)

private fun DrawScope.trazo(p: Path, t: Tintas, puntos: Boolean, grueso: Float = 3.dp.toPx()) = drawPath(
    p, if (puntos) t.falta else t.hilo,
    style = Stroke(grueso, cap = StrokeCap.Round, join = StrokeJoin.Round, pathEffect = if (puntos) PathEffect.dashPathEffect(floatArrayOf(.1f, grueso * 2.5f)) else null),
)

private enum class Nudo { LEIDO, ABIERTO, ESCRIBIENDOSE, CERRADO }

private fun nudo(p: HiloPaso) = if (p.leido) Nudo.LEIDO else if (p.cerrado) Nudo.CERRADO else if (p.seEscribe) Nudo.ESCRIBIENDOSE else Nudo.ABIERTO

/** [u]: lo que mide aquí una unidad del dibujo. */
private fun DrawScope.nudo(c: Offset, como: Nudo, toca: Boolean, t: Tintas, u: Float) {
    val r = (if (toca) 8.5f else 7f) * u
    val grueso = 3 * u
    if (toca) drawCircle(t.hilo.copy(alpha = .16f), 14.5f * u, c)
    if (como == Nudo.CERRADO) {
        drawCircle(t.papel, 11 * u, c)
        drawCircle(t.falta, r, c, style = Stroke(2.2f * u, cap = StrokeCap.Round, pathEffect = PathEffect.dashPathEffect(floatArrayOf(.1f, 5.4f * u))))
        return
    }
    drawCircle(if (como == Nudo.LEIDO) t.hilo else t.papel, r, c)
    if (como == Nudo.ESCRIBIENDOSE) drawArc(t.hilo, 0f, 180f, true, c - Offset(r, r), Size(2 * r, 2 * r))
    drawCircle(t.hilo, r, c, style = Stroke(grueso))
}

/** De un nudo al siguiente, de izquierda a derecha. Sale y llega en horizontal: los trozos casan. */
private fun Path.cruza(a: Offset, b: Offset, lazada: Boolean) {
    moveTo(a.x, a.y)
    if (!lazada) {
        val d = (b.x - a.x) * .45f
        return cubicTo(a.x + d, a.y, b.x - d, b.y, b.x, b.y)
    }
    val r = minOf((b.x - a.x) / 46, 1.25f)
    val m = Offset((a.x + b.x) / 2, (a.y + b.y) / 2 + 4)
    cubicTo(a.x + 8 * r, a.y, m.x - 14 * r, m.y + 8 * r, m.x - 3 * r, m.y)
    cubicTo(m.x + 36 * r, m.y - 28 * r, m.x - 36 * r, m.y - 28 * r, m.x + 3 * r, m.y)
    cubicTo(m.x + 14 * r, m.y + 8 * r, b.x - 8 * r, b.y, b.x, b.y)
}

private fun Path.a(u: Float) = apply { transform(Matrix().apply { scale(u, u) }) }

/** Una madriguera entera, a lo ancho. Es un dibujo y no se toca: a cada paso se va por el hilo de pie. */
@Composable
fun HiloTumbado(pasos: List<HiloPaso>, semilla: Long, modifier: Modifier = Modifier, toca: String? = null, dejada: Boolean = false) {
    if (pasos.isEmpty()) return
    val t = tintas(dejada)
    val dicho = remember(pasos) { dichoHilo(pasos) }
    Canvas(modifier.widthIn(max = 480.dp).fillMaxWidth().aspectRatio(ANCHO / ALTO).semantics { contentDescription = dicho }) {
        val u = size.width / ANCHO
        val hueco = (ANCHO - 2 * MARGEN) / maxOf(pasos.size - 1, 1)
        val sitios = pasos.indices.map { Offset(if (pasos.size == 1) ANCHO / 2 else MARGEN + hueco * it, 44 + 9 * vaivenHilo(semilla, it)) }
        for (i in 1..pasos.lastIndex) {
            val ya = andado(pasos[i - 1], pasos[i])
            trazo(Path().apply { cruza(sitios[i - 1], sitios[i], lazada(semilla, i - 1, ya)) }.a(u), t, !ya, 3 * u)
        }
        pasos.forEachIndexed { i, p -> nudo(sitios[i] * u, nudo(p), p.id == toca, t, u) }
    }
}

/** El cabo de una puerta: un nudo y un hilo por andar. [hay]: false mientras se busca la que irá ahí. */
@Composable
fun CaboHilo(semilla: Long, modifier: Modifier = Modifier, hay: Boolean = true) {
    val t = tintas()
    Canvas(modifier.widthIn(max = 240.dp).fillMaxWidth().aspectRatio(240f / 44)) {
        val u = size.width / 240
        val cabo = Offset(14f, 26f)
        var a = cabo
        repeat(3) { i ->
            var y = 29 + 8 * abs(vaivenHilo(semilla, i))
            if ((i + semilla).mod(2) != 0) y = 44 - y
            val b = Offset(a.x + 74, y)
            trazo(Path().apply { cruza(a, b, false) }.a(u), t, true, 3 * u)
            a = b
        }
        nudo(cabo * u, if (hay) Nudo.ABIERTO else Nudo.CERRADO, false, t, u)
    }
}

private fun cruce(semilla: Long, i: Int): Float {
    val x = 27 + 11 * vaivenHilo(semilla, i)
    return if ((i + semilla).mod(2) != 0) COLUMNA - x else x
}

/** De un nudo al de la fila de abajo: se estira hasta donde llegue el texto de al lado. Sale y llega en vertical. */
private fun baja(x0: Float, x1: Float, lazada: Boolean, u: Float, alto: Float, desde: Float) = Path().apply {
    fun c(ax: Float, ay: Float, bx: Float, by: Float, x: Float, y: Float) =
        cubicTo(ax * u, desde + ay * alto / 100, bx * u, desde + by * alto / 100, x * u, desde + y * alto / 100)
    moveTo(x0 * u, desde)
    if (!lazada) {
        c(x0, 46f, x1, 54f, x1, 100f)
        return@apply
    }
    val m = COLUMNA / 2
    val s = if (x0 < x1) -14f else 14f // la lazada se abre hacia el lado del que viene
    c(x0, 22f, m + s * .7f, 39f, m, 47f)
    c(m - s * 2.4f, 74f, m - s * 2.4f, 24f, m, 53f)
    c(m + s * .7f, 61f, x1, 78f, x1, 100f)
}

/** El hilo de pie: una fila por paso, que se toca. Van todas juntas, que el trozo de una acaba en la siguiente. */
@Composable
fun HiloDePie(m: HiloMadriguera, parado: Boolean, abre: (HiloPaso) -> Unit, modifier: Modifier = Modifier) {
    val semilla = semillaHilo(m.id)
    val t = tintas(m.dejada)
    val toca = m.siguiente?.id
    // Con la letra grande, el sitio es para el texto; los nudos no encogen.
    val columna = if (letraGrande) 58.dp else COLUMNA.dp
    Column(modifier.fillMaxWidth()) {
        m.pasos.forEachIndexed { i, p ->
            val sigue = m.pasos.getOrNull(i + 1)
            val ahora = p.id == toca && m.abierta
            Row(
                Modifier.fillMaxWidth().drawBehind {
                    val u = columna.toPx() / COLUMNA
                    val y = CABEZA.dp.toPx()
                    val x = cruce(semilla, i)
                    if (sigue != null) {
                        val ya = andado(p, sigue)
                        trazo(baja(x, cruce(semilla, i + 1), lazada(semilla, i, ya), u, size.height, y), t, !ya)
                    }
                }.drawWithContent {
                    drawContent()
                    nudo(Offset(cruce(semilla, i) * columna.toPx() / COLUMNA, CABEZA.dp.toPx()), nudo(p), ahora, t, 1.dp.toPx())
                }.clip(RoundedCornerShape(Medida.rS)).clickable(role = Role.Button) { abre(p) }.heightIn(min = 88.dp),
            ) {
                Spacer(Modifier.width(columna + 10.dp))
                Column(Modifier.weight(1f).padding(top = 8.dp, bottom = 18.dp, end = 4.dp), Arrangement.spacedBy(3.dp)) {
                    Text(
                        p.pregunta, style = Estilo.titular.copy(fontWeight = if (p.leido || p.cerrado) FontWeight.Normal else FontWeight.SemiBold),
                        color = if (p.cerrado) color.muted else if (p.leido) color.ink2 else color.ink,
                    )
                    Text(
                        comoVaHilo(p, parado), style = if (ahora) Estilo.menor.copy(fontWeight = FontWeight.SemiBold) else Estilo.menor,
                        color = if (ahora) aspecto.accent else color.muted,
                    )
                }
            }
        }
    }
}
