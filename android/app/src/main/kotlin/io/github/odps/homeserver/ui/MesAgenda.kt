package io.github.odps.homeserver.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.selection.selectable
import androidx.compose.foundation.selection.selectableGroup
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.clearAndSetSemantics
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.dp
import io.github.odps.homeserver.nucleo.AgendaFila
import io.github.odps.homeserver.nucleo.AgendaUnDia
import java.time.LocalDate
import java.time.YearMonth

/** El mes de un vistazo: un punto en los días con algo, apagado si solo hay rutinas. */
@Composable
fun MesDeAgenda(mes: YearMonth, dias: List<AgendaUnDia>, elegido: LocalDate, hoy: LocalDate, elige: (LocalDate) -> Unit, modifier: Modifier = Modifier, ve: (YearMonth) -> Unit) = Column(modifier.padding(top = Medida.s2)) {
    // Con la letra muy grande no cabe al lado de los botones, y se partiría.
    if (letraGrande) Text(mesAgenda(mes, hoy), Modifier.semantics { heading() }, style = Estilo.portada, color = color.ink)
    Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically) {
        if (letraGrande) Spacer(Modifier.weight(1f))
        else Text(mesAgenda(mes, hoy), Modifier.weight(1f).semantics { heading() }, style = Estilo.portada, color = color.ink)
        if (mes != YearMonth.from(hoy)) Pildora("Hoy", null) { ve(YearMonth.from(hoy)) }
        BotonIcono(Iconos.vuelve, "Mes anterior") { ve(mes.minusMonths(1)) }
        BotonIcono(Iconos.sigue, "Mes siguiente") { ve(mes.plusMonths(1)) }
    }
    Row(Modifier.fillMaxWidth().padding(vertical = Medida.s1).clearAndSetSemantics {}) {
        "LMXJVSD".forEach { Text("$it", Modifier.weight(1f), style = Estilo.etiqueta, color = color.muted, textAlign = TextAlign.Center) }
    }
    val huecos = mes.atDay(1).dayOfWeek.value - 1
    Column(Modifier.selectableGroup()) {
        (List(huecos) { null } + dias).chunked(7).forEach { semana ->
            Row(Modifier.fillMaxWidth()) {
                semana.forEach { d -> if (d == null) Box(Modifier.weight(1f)) else Celda(d, d.dia == elegido, hoy, Modifier.weight(1f)) { elige(d.dia) } }
                repeat(7 - semana.size) { Box(Modifier.weight(1f)) }
            }
        }
    }
}

@Composable
private fun Celda(d: AgendaUnDia, elegida: Boolean, hoy: LocalDate, modifier: Modifier, elige: () -> Unit) {
    val forma = RoundedCornerShape(Medida.rS)
    val esHoy = d.dia == hoy
    Column(
        modifier.heightIn(min = Medida.tap).clip(forma).background(if (elegida) aspecto.accent else Color.Transparent)
            .then(if (esHoy && !elegida) Modifier.border(1.5.dp, aspecto.accent, forma) else Modifier)
            .selectable(elegida, role = Role.Button, onClick = elige).semantics { contentDescription = celdaAgenda(d, hoy) }.padding(vertical = 5.dp),
        Arrangement.spacedBy(3.dp, Alignment.CenterVertically), Alignment.CenterHorizontally,
    ) {
        Text(
            "${d.dia.dayOfMonth}", Modifier.clearAndSetSemantics {}, maxLines = 1, softWrap = false,
            style = Estilo.texto.copy(fontWeight = if (esHoy) FontWeight.Bold else FontWeight.Normal),
            color = if (elegida) aspecto.accentInk else if (esHoy) aspecto.accent else if (d.dia < hoy) color.muted else color.ink,
        )
        val soloRutinas = d.cumples.isEmpty() && d.filas.all { it is AgendaFila.Suceso && it.suceso.rutina }
        val punto = when {
            d.vacio -> Color.Transparent
            elegida -> aspecto.accentInk
            soloRutinas -> color.field
            else -> aspecto.accent
        }
        Box(Modifier.size(5.dp).background(punto, CircleShape))
    }
}
