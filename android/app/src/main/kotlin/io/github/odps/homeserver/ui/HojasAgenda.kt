package io.github.odps.homeserver.ui

import android.content.ActivityNotFoundException
import android.content.Context
import android.content.Intent
import android.net.Uri
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.input.TextFieldLineLimits
import androidx.compose.foundation.text.input.rememberTextFieldState
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.Text
import androidx.compose.material3.TimeInput
import androidx.compose.material3.TimePicker
import androidx.compose.material3.rememberTimePickerState
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.unit.dp
import androidx.core.net.toUri
import io.github.odps.homeserver.aplicacion
import io.github.odps.homeserver.nucleo.AgendaEscrito
import io.github.odps.homeserver.nucleo.AgendaSuceso
import io.github.odps.homeserver.nucleo.esProvisional
import io.github.odps.homeserver.nucleo.finAgenda
import java.time.LocalDate
import java.time.LocalTime
import java.time.temporal.ChronoUnit

private const val MAX_TITULO = 300
private const val MAX_NOTAS = 1000 // más, y el servidor ya no las daría enteras

/** Qué se está eligiendo en su diálogo. */
private enum class Eligiendo { DIA, HORA }

/**
 * El día y la hora, a un toque. El elegido se quita tocándolo, menos con [conDia]: entonces tiene que haber uno.
 * Va suelto, sin su fila: cada sitio pone la suya.
 */
@Composable
fun EligeCuandoAgenda(dia: LocalDate?, hora: LocalTime?, hoy: LocalDate, conDia: Boolean = false, elige: (LocalDate?, LocalTime?) -> Unit) {
    var que by rememberSaveable { mutableStateOf<Eligiendo?>(null) }
    for ((nombre, d) in listOf("Hoy" to hoy, "Mañana" to hoy.plusDays(1))) {
        Pildora(nombre, dia == d) { if (dia != d) elige(d, hora) else if (!conDia) elige(null, null) }
    }
    val otro = dia?.takeIf { it != hoy && it != hoy.plusDays(1) }
    Pildora(otro?.let(::diaBreveAgenda) ?: "Otro día", otro != null) { que = Eligiendo.DIA }
    Pildora(hora?.let { horaAgenda("$it") } ?: "Hora", hora != null) { que = Eligiendo.HORA }
    when (que) {
        Eligiendo.DIA -> {
            val seQuita = dia != null && !conDia
            Calendario(dia ?: hoy, { que = null }, no = if (seQuita) "Sin fecha" else "Cancelar", alNo = { if (seQuita) elige(null, null) }) { elige(it, hora) }
        }
        Eligiendo.HORA -> RelojAgenda(hora, { que = null }, quita = { elige(dia, null) }.takeIf { hora != null }) { elige(dia ?: hoy, it) } // una hora sin día es de hoy
        null -> {}
    }
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
private fun RelojAgenda(hora: LocalTime?, cierra: () -> Unit, quita: (() -> Unit)?, siQuita: String = "Sin hora", elige: (LocalTime) -> Unit) {
    val estado = rememberTimePickerState(hora?.hour ?: 9, hora?.minute ?: 0, is24Hour = true)
    AlertDialog(
        onDismissRequest = cierra,
        text = { Column(Modifier.verticalScroll(rememberScrollState())) { if (letraGrande) TimeInput(estado) else TimePicker(estado) } },
        confirmButton = {
            Boton("Elegir", clase = Clase.PRINCIPAL) {
                elige(LocalTime.of(estado.hour, estado.minute))
                cierra()
            }
        },
        dismissButton = {
            Boton(if (quita == null) "Cancelar" else siQuita) {
                quita?.invoke()
                cierra()
            }
        },
        shape = RoundedCornerShape(Medida.rL), containerColor = color.card,
    )
}

/** Una tarea, para cambiarla o crearla. [cortada]: sus notas siguen en la web, y aquí no se tocan. */
@Composable
fun HojaTareaAgenda(
    titulo: String, x: AgendaEscrito, hoy: LocalDate, cierra: () -> Unit, guarda: (AgendaEscrito) -> Unit, quita: (() -> Unit)? = null,
    lugar: String? = null, cortada: String? = null, sigueEnLaWeb: () -> Unit = {},
) {
    // Fuera de la hoja, que es otra ventana: así sobreviven a girar.
    val que = rememberTextFieldState(x.titulo)
    val notas = rememberTextFieldState(x.notas.orEmpty())
    var dia by rememberSaveable { mutableStateOf(x.dia) }
    var hora by rememberSaveable { mutableStateOf(x.hora) }
    Hoja(titulo, cierra, { guarda(AgendaEscrito("${que.text}", dia, hora, "${notas.text}")) }, que.text.isNotBlank(), quita, "Borrar la tarea") {
        Campo("Qué hay que hacer", que, MAX_TITULO)
        FlowRow(horizontalArrangement = Arrangement.spacedBy(7.dp)) {
            EligeCuandoAgenda(dia, hora, hoy) { d, h ->
                dia = d
                hora = h
            }
        }
        if (lugar != null) Text(lugar, style = Estilo.cuerpo, color = color.ink2)
        if (cortada == null) Campo("Notas", notas, MAX_NOTAS, lineas = TextFieldLineLimits.MultiLine(maxHeightInLines = 8))
        else {
            Text(cortada, style = Estilo.cuerpo, color = color.ink2)
            Boton("Seguir en la web", onClick = sigueEnLaWeb)
        }
    }
}

/** Qué se está eligiendo del final de un evento. */
private enum class Fin { HORA, DIA }

/**
 * Un evento, para crearlo o cambiarlo. [entero]: también sus notas y el último día, que al crearlo no se
 * preguntan. [cortada]: sus notas siguen en la web, y aquí no se tocan.
 */
@Composable
fun HojaEventoAgenda(
    titulo: String, x: AgendaEscrito, hoy: LocalDate, cierra: () -> Unit, guarda: (AgendaEscrito) -> Unit,
    entero: Boolean = false, cortada: String? = null, sigueEnLaWeb: () -> Unit = {},
) {
    val que = rememberTextFieldState(x.titulo)
    val lugar = rememberTextFieldState(x.lugar)
    val notas = rememberTextFieldState(x.notas.orEmpty())
    var dia by rememberSaveable { mutableStateOf(x.dia ?: hoy) }
    var hora by rememberSaveable { mutableStateOf(x.hora) }
    var acaba by rememberSaveable { mutableStateOf(x.acaba) }
    var ultimo by rememberSaveable { mutableStateOf(x.ultimo) }
    var elige by rememberSaveable { mutableStateOf<Fin?>(null) }
    val conNotas = entero && cortada == null
    fun escrito() = AgendaEscrito("${que.text}", dia, hora, "${notas.text}".takeIf { conNotas }, acaba.takeIf { hora != null }, "${lugar.text}", ultimo)
    Hoja(titulo, cierra, { guarda(escrito()) }, que.text.isNotBlank()) {
        Campo("Qué es", que, MAX_TITULO, "Dentista")
        Column {
            FlowRow(horizontalArrangement = Arrangement.spacedBy(7.dp)) {
                EligeCuandoAgenda(dia, hora, hoy, conDia = true) { d, h ->
                    // El fin va detrás del comienzo: dura lo mismo.
                    if (d != null) {
                        ultimo = ultimo?.plusDays(ChronoUnit.DAYS.between(dia, d))
                        dia = d
                    }
                    val (de, a) = hora to acaba
                    if (h != null && de != null && a != null && ultimo == null) acaba = finAgenda(de, a, h)
                    else if (h != null && de == null && entero) acaba = h.plusHours(1)
                    hora = h
                }
                if (hora != null) Pildora(acaba?.let { "Hasta ${aLasAgenda("$it").removePrefix("a ")}" } ?: if (entero) "Sin hora de acabar" else "Una hora", acaba != null) { elige = Fin.HORA }
                if (entero) Pildora(ultimo?.let { "Hasta el ${diaBreveAgenda(it)}" } ?: "Varios días", ultimo != null) { elige = Fin.DIA }
            }
            val (h, a) = hora to acaba
            val dice = when {
                h == null -> "Todo el día".takeIf { ultimo == null }
                ultimo != null -> null
                a != null && a <= h -> "Acaba ${diaAgenda(dia.plusDays(1), hoy)}"
                entero -> null
                else -> "Avisa con la antelación de tus ajustes"
            }
            if (dice != null) Text(dice, style = Estilo.menor, color = color.muted)
        }
        Campo("Lugar", lugar, MAX_TITULO, "Si quieres, para saber cómo llegar")
        if (conNotas) Campo("Notas", notas, MAX_NOTAS, lineas = TextFieldLineLimits.MultiLine(maxHeightInLines = 8))
        if (cortada != null) {
            Text(cortada, style = Estilo.cuerpo, color = color.ink2)
            Boton("Seguir en la web", onClick = sigueEnLaWeb)
        }
    }
    when (elige) {
        Fin.HORA -> RelojAgenda(acaba ?: hora?.plusHours(1), { elige = null }, siQuita = if (entero) "Sin ella" else "Una hora", quita = {
            acaba = null
            ultimo = null
        }.takeIf { acaba != null }) { acaba = it }
        Fin.DIA -> Calendario(ultimo ?: dia.plusDays(1), { elige = null }, no = if (ultimo != null) "Un solo día" else "Cancelar", alNo = { ultimo = null }) {
            ultimo = it.takeIf { d -> d > dia }
            if (ultimo != null) acaba = acaba ?: hora
        }
        null -> {}
    }
}

/** Un evento, o una vez de una tarea que se repite. Los de [AgendaSuceso.cambiable] se cambian y se borran aquí; los de Papeles, allí; los demás, en la web. */
@Composable
fun FichaAgenda(s: AgendaSuceso, web: Web, cierra: () -> Unit, cambia: () -> Unit, borra: () -> Unit) {
    val contexto = LocalContext.current
    val suelta = esProvisional(s.id)
    fun aLaWeb() = web.abre(ruta = s.ruta)
    Hoja(
        s.titulo, cierra, { if (s.cambiable) cambia() else if (s.esDePapeles) contexto.aPapeles() else aLaWeb() }, true, borra.takeIf { s.cambiable }, "Borrar el evento",
        if (s.cambiable) "Cambiar" else if (s.esDePapeles) "Cambiar en Papeles" else if (s.esTarea) "Hacerla o cambiarla en la web" else "Cambiar en la web",
    ) {
        Column(verticalArrangement = Arrangement.spacedBy(3.dp)) {
            Text(cuandoAgenda(s), style = Estilo.texto, color = color.ink)
            s.repite?.let { Text("Se repite $it", style = Estilo.cuerpo, color = color.muted) }
            if (suelta) Text("Se creará en cuanto haya conexión con tu servidor.", style = Estilo.cuerpo, color = color.muted)
        }
        s.lugar?.let { l ->
            Column {
                SelectionContainer { Text(l, style = Estilo.texto, color = color.ink) }
                // Una videollamada viene como lugar.
                val enlace = l.startsWith("https://")
                Botones { Boton(if (enlace) "Abrir el enlace" else "Cómo llegar") { if (enlace) web.fuera(l) else contexto.comoLlegar(l, web) } }
            }
        }
        s.notas?.let { SelectionContainer { Text(it, style = Estilo.cuerpo, color = color.ink2) } }
        if (s.cambiable && !suelta) Boton("Avisos y repetición, en la web", onClick = ::aLaWeb)
        else if (s.cortadas) Boton("Seguir en la web", onClick = ::aLaWeb)
    }
}

/** Un vencimiento se cambia en su documento: aquí, Papeles lo volvería a poner como estaba. */
internal fun Context.aPapeles() {
    aplicacion.appTocada.value = "papeles"
}

/** En la app de mapas que tenga; si no hay ninguna, donde lo abre la web. */
private fun Context.comoLlegar(lugar: String, web: Web) {
    try {
        startActivity(Intent(Intent.ACTION_VIEW, "geo:0,0?q=${Uri.encode(lugar)}".toUri()))
    } catch (_: ActivityNotFoundException) {
        web.fuera("https://www.google.com/maps/dir/?api=1&destination=${Uri.encode(lugar)}")
    }
}
