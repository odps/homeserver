package io.github.odps.homeserver.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.selection.selectable
import androidx.compose.foundation.selection.selectableGroup
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.input.TextFieldLineLimits
import androidx.compose.foundation.text.input.clearText
import androidx.compose.foundation.text.input.rememberTextFieldState
import androidx.compose.foundation.text.input.setTextAndPlaceCursorAtEnd
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.focus.onFocusChanged
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.input.KeyboardCapitalization
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.compose.LifecycleEventEffect
import io.github.odps.homeserver.nucleo.HabitosDiario
import io.github.odps.homeserver.nucleo.HabitosNo
import java.time.LocalDate
import kotlinx.coroutines.delay

private val CARAS = listOf("😣" to "Muy mal", "🙁" to "Mal", "😐" to "Normal", "🙂" to "Bien", "😄" to "Muy bien")
private const val MAX_NOTA = 4000
private const val MAX_ETIQUETAS = 10
private const val MAX_ETIQUETA = 30

/** El ánimo, a un toque; lo demás, plegado. [conocidas]: las etiquetas de estos días. [no]: la nota que no ha querido el servidor. */
@Composable
fun DiarioHabitos(d: HabitosDiario, conocidas: List<String>, no: HabitosNo.DelDiario?, manos: ManosHabitos, modifier: Modifier) {
    var abierto by rememberSaveable { mutableStateOf(false) }
    // Al arreglar la nota deja de haber [no]: que no se cierre mientras se escribe.
    LaunchedEffect(no != null) { if (no != null) abierto = true }
    Column(modifier) {
        Cabecera("¿Qué tal el día?")
        Row(Modifier.fillMaxWidth().padding(top = Medida.s2).selectableGroup(), Arrangement.spacedBy(6.dp)) {
            CARAS.forEachIndexed { i, (cara, nombre) ->
                val esta = d.animo == i + 1
                val forma = RoundedCornerShape(Medida.r)
                Box(
                    Modifier.weight(1f).clip(forma).background(if (esta) aspecto.accentSoft else Color.Transparent).border(if (esta) 2.dp else 1.dp, if (esta) aspecto.accent else color.rule, forma)
                        .selectable(esta, role = Role.RadioButton) { manos.toca { animo(d.dia, if (esta) null else i + 1) } }
                        .semantics { contentDescription = nombre }.heightIn(min = 56.dp),
                    Alignment.Center,
                ) { EmojiHabitos(cara, 28.dp) }
            }
        }
        Plegable(resumen(d), abierto || no != null, Modifier.padding(top = Medida.s1)) { abierto = !abierto }
        if (abierto || no != null) Column(Modifier.padding(top = Medida.s1), Arrangement.spacedBy(Medida.s3)) {
            Column {
                Text("Energía, de agotado a tope", style = Estilo.boton, color = color.ink2)
                FlowRow(Modifier.selectableGroup(), Arrangement.spacedBy(7.dp)) {
                    (1..5).forEach { n -> Pildora("$n", d.energia == n, papel = Role.RadioButton) { manos.toca { energia(d.dia, n.takeIf { it != d.energia }) } } }
                }
            }
            Column {
                Text("Horas de sueño", style = Estilo.boton, color = color.ink2)
                val h = d.sueno
                FlowRow(horizontalArrangement = Arrangement.spacedBy(Medida.s2), itemVerticalAlignment = Alignment.CenterVertically) {
                    fun pon(n: Double) = manos.toca { sueno(d.dia, n.coerceIn(0.0, 24.0)) }
                    PasoHabitos("−", "Media hora menos") { pon((h ?: 8.0) - .5) }
                    Text(h?.let { "${numeroHabitos(it)} h" } ?: "—", style = Estilo.seccion, color = color.ink)
                    PasoHabitos("+", "Media hora más") { pon((h ?: 7.0) + .5) }
                    if (h != null) Pildora("Quitar", null) { manos.toca { sueno(d.dia, null) } }
                }
            }
            NotaDelDia(d.dia, d.nota.orEmpty(), no, manos)
            Etiquetas(d, conocidas, manos)
        }
    }
}

private fun resumen(d: HabitosDiario): String {
    val hay = listOfNotNull(d.energia?.let { "Energía $it" }, d.sueno?.let { "${numeroHabitos(it)} h de sueño" }, d.etiquetas.takeIf { it.isNotEmpty() }?.joinToString(", "), d.nota?.lineSequence()?.first()?.take(80))
    return if (hay.isEmpty()) "Energía, sueño, nota y etiquetas" else hay.joinToString(" · ")
}

/**
 * Se manda sola: al parar de escribir, al salir del campo o de la pantalla. [guardada]: la que se ve ahora, que puede
 * cambiar en otro sitio. Con [no], aquí sigue la que no ha querido el servidor, y se elige qué queda.
 */
@Composable
private fun NotaDelDia(dia: LocalDate, guardada: String, no: HabitosNo.DelDiario?, manos: ManosHabitos) {
    val suya = no?.nota
    val texto = rememberTextFieldState(suya ?: guardada)
    var dicha by rememberSaveable { mutableStateOf(suya ?: guardada) } // la última que se ha mandado, o que ha llegado
    var era by rememberSaveable { mutableStateOf(guardada) } // la que había al empezar a escribir
    fun manda() {
        val t = "${texto.text}"
        if (t == dicha) return
        val antes = era
        dicha = t
        era = t.trim()
        manos.haz { nota(dia, t.trim(), antes) }
    }
    LaunchedEffect(guardada, suya) {
        // Con una rechazada, la que hay es la guardada, y no la que se mandó.
        if (suya != null) era = guardada
        if ("${texto.text}" != dicha) return@LaunchedEffect // se está escribiendo
        era = guardada
        val pon = suya ?: guardada
        if (pon != dicha.trim()) {
            texto.setTextAndPlaceCursorAtEnd(pon)
            dicha = pon
        }
    }
    LaunchedEffect("${texto.text}") {
        delay(2_000)
        manda()
    }
    LifecycleEventEffect(Lifecycle.Event.ON_STOP) { manda() }
    DisposableEffect(Unit) { onDispose { manda() } }
    Column(verticalArrangement = Arrangement.spacedBy(Medida.s1)) {
        Box(Modifier.onFocusChanged { if (!it.hasFocus) manda() }) {
            Campo("Nota", texto, MAX_NOTA, "Lo que quieras recordar", TextFieldLineLimits.MultiLine(minHeightInLines = 3, maxHeightInLines = 12), mal = no?.motivo)
        }
        if (no != null && guardada.isNotEmpty()) {
            Text("La que hay guardada:", style = Estilo.boton, color = color.ink2)
            Text(guardada, style = Estilo.cuerpo, color = color.ink2, maxLines = 12, overflow = TextOverflow.Ellipsis)
        }
    }
}

@Composable
private fun Etiquetas(d: HabitosDiario, conocidas: List<String>, manos: ManosHabitos) {
    val otra = rememberTextFieldState()
    val foco = remember { FocusRequester() }
    val caben = d.etiquetas.size < MAX_ETIQUETAS
    fun anade() {
        val nuevas = "${otra.text}".split(',').map { it.trim().removePrefix("#").trim().take(MAX_ETIQUETA) }.filter { it.isNotEmpty() }
        otra.clearText()
        val todas = (d.etiquetas + nuevas).distinctBy { it.lowercase() }.take(MAX_ETIQUETAS)
        if (todas != d.etiquetas) manos.haz { etiquetas(d.dia, todas) }
    }
    Column(verticalArrangement = Arrangement.spacedBy(Medida.s1)) {
        Text("Etiquetas", style = Estilo.boton, color = color.ink2)
        FlowRow(horizontalArrangement = Arrangement.spacedBy(7.dp)) {
            (d.etiquetas + conocidas).distinct().take(24).forEach { t ->
                val esta = t in d.etiquetas
                Pildora(t, esta) { if (esta || caben) manos.toca { etiquetas(d.dia, if (esta) d.etiquetas - t else d.etiquetas + t) } }
            }
        }
        if (caben) Row(horizontalArrangement = Arrangement.spacedBy(Medida.s1), verticalAlignment = Alignment.Bottom) {
            Caja(otra, foco, "Otra etiqueta", Modifier.weight(1f), mayusculas = KeyboardCapitalization.None, alIntro = { anade() })
            Redondo(Iconos.mas, "Añadir la etiqueta", ocupado = otra.text.isBlank(), onClick = { anade() })
        }
    }
}
