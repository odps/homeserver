package io.github.odps.homeserver.ui

import androidx.compose.foundation.Canvas
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.Path
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.graphics.StrokeJoin
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.semantics.clearAndSetSemantics
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.unit.dp
import io.github.odps.homeserver.nucleo.CarteraPunto
import io.github.odps.homeserver.nucleo.carteraDia
import io.github.odps.homeserver.nucleo.carteraEscala
import io.github.odps.homeserver.nucleo.carteraEuros
import io.github.odps.homeserver.nucleo.carteraTrazo
import java.time.ZonedDateTime

/**
 * Lo que vale y, más suave, lo que costó: el valor sube también al comprar, y sin la otra línea
 * parecería ganancia. Se mira, no se toca.
 */
@Composable
fun GraficaCartera(puntos: List<CarteraPunto>, ahora: ZonedDateTime, modifier: Modifier = Modifier) {
    val t = remember(puntos) { carteraTrazo(puntos) } ?: return
    val desde = carteraDia(t.desde, ahora)
    val hasta = carteraDia(t.hasta, ahora)
    val (vale, costo) = aspecto.accent to color.field
    val (regla, papel) = color.rule to color.paper
    val primero = puntos.minBy { it.dia }
    val ultimo = puntos.maxBy { it.dia }
    Column(
        modifier.fillMaxWidth().clearAndSetSemantics {
            contentDescription = "Gráfica. Primer día, $desde: valía ${carteraEuros(primero.vale)} y había costado ${carteraEuros(primero.costo)}. " +
                "Último, $hasta: ${carteraEuros(ultimo.vale)} y ${carteraEuros(ultimo.costo)}."
        },
        Arrangement.spacedBy(Medida.s1),
    ) {
        Row(Modifier.fillMaxWidth().height(148.dp), Arrangement.spacedBy(Medida.s2)) {
            Canvas(Modifier.weight(1f).fillMaxHeight()) {
                val aire = 6.dp.toPx() // para el punto del final, que si no se cortaría
                fun punto(i: Int, y: List<Float>) = Offset(t.x[i] * (size.width - aire), aire + y[i] * (size.height - 2 * aire))
                fun linea(y: List<Float>) = Path().apply {
                    y.indices.forEach { i -> punto(i, y).let { if (i == 0) moveTo(it.x, it.y) else lineTo(it.x, it.y) } }
                }
                for (y in listOf(aire, size.height - aire)) drawLine(regla, Offset(0f, y), Offset(size.width, y), 1.dp.toPx())
                val suya = linea(t.vale)
                val fin = punto(t.x.lastIndex, t.vale)
                drawPath(Path().apply { addPath(suya); lineTo(fin.x, size.height - aire); lineTo(0f, size.height - aire); close() }, vale.copy(alpha = .1f))
                drawPath(linea(t.costo), costo, style = Stroke(1.5.dp.toPx(), cap = StrokeCap.Round, join = StrokeJoin.Round))
                drawPath(suya, vale, style = Stroke(2.dp.toPx(), cap = StrokeCap.Round, join = StrokeJoin.Round))
                drawCircle(papel, 6.dp.toPx(), fin)
                drawCircle(vale, 4.dp.toPx(), fin)
            }
            Column(Modifier.fillMaxHeight(), Arrangement.SpaceBetween, Alignment.End) {
                for (v in listOf(t.alto, t.bajo)) Text(carteraEscala(v), style = Estilo.cifra, color = color.muted)
            }
        }
        FlowRow(Modifier.fillMaxWidth(), Arrangement.SpaceBetween) {
            Text("Desde $desde", Modifier.padding(end = Medida.s3), style = Estilo.menor, color = color.muted)
            Text("Hasta $hasta", style = Estilo.menor, color = color.muted)
        }
        FlowRow(Modifier.padding(top = 2.dp), Arrangement.spacedBy(Medida.s3)) {
            Clave("Lo que vale", vale)
            Clave("Lo que costó", costo)
        }
    }
}

@Composable
private fun Clave(texto: String, tinta: Color) = Row(horizontalArrangement = Arrangement.spacedBy(7.dp), verticalAlignment = Alignment.CenterVertically) {
    Box(Modifier.size(width = 16.dp, height = 3.dp).background(tinta, CircleShape))
    Text(texto, style = Estilo.menor, color = color.ink2)
}
