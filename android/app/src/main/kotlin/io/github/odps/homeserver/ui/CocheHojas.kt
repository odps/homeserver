package io.github.odps.homeserver.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.text.input.InputTransformation
import androidx.compose.foundation.text.input.OutputTransformation
import androidx.compose.foundation.text.input.TextFieldLineLimits
import androidx.compose.foundation.text.input.TextFieldState
import androidx.compose.foundation.text.input.insert
import androidx.compose.foundation.text.input.maxLength
import androidx.compose.foundation.text.input.rememberTextFieldState
import androidx.compose.material3.DatePicker
import androidx.compose.material3.DatePickerDialog
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.SelectableDates
import androidx.compose.material3.Text
import androidx.compose.material3.rememberDatePickerState
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.produceState
import androidx.compose.runtime.remember
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.focus.focusRequester
import androidx.compose.ui.focus.onFocusChanged
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.platform.LocalSoftwareKeyboardController
import androidx.compose.ui.semantics.LiveRegionMode
import androidx.compose.ui.semantics.clearAndSetSemantics
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.error
import androidx.compose.ui.semantics.liveRegion
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import io.github.odps.homeserver.nucleo.CocheApunte
import io.github.odps.homeserver.nucleo.CocheCampo
import io.github.odps.homeserver.nucleo.CocheHecho
import io.github.odps.homeserver.nucleo.CocheTarea
import io.github.odps.homeserver.nucleo.CocheVehiculo
import io.github.odps.homeserver.nucleo.cocheCentimos
import io.github.odps.homeserver.nucleo.cocheCifra
import io.github.odps.homeserver.nucleo.cocheDia
import io.github.odps.homeserver.nucleo.cocheHoy
import io.github.odps.homeserver.nucleo.cocheNumero
import io.github.odps.homeserver.nucleo.cochePrecio
import io.github.odps.homeserver.nucleo.pegas
import java.time.Instant
import java.time.LocalDate
import java.time.ZoneOffset
import kotlinx.coroutines.delay

private const val NO_SE_ENTIENDE = "Ese número no se entiende."

/** Sin ceros de más: para volver a escribirlo. */
private fun escrito(v: Double) = v.toBigDecimal().stripTrailingZeros().toPlainString().replace('.', ',')

/** El [ahora] de la pantalla puede ir un minuto por detrás al despertar el móvil, y ser aún ayer. */
private fun hoyMismo() = cocheHoy(Instant.now())

private fun TextFieldState.km() = text.filter { it.isDigit() }.toString().toIntOrNull()

/** En la gasolinera, con una mano: tres números, como los del surtidor. [antes]: uno que no se quiso, para corregirlo. */
@Composable
fun HojaCocheRepostaje(c: CocheVehiculo, hoy: LocalDate, antes: CocheApunte?, cierra: () -> Unit, guarda: (CocheApunte) -> Unit) {
    val km = rememberTextFieldState(antes?.km?.toString().orEmpty())
    val litros = rememberTextFieldState(antes?.litros?.let(::escrito).orEmpty())
    val total = rememberTextFieldState(antes?.centimos?.let { escrito(it / 100.0) }.orEmpty())
    // null es hoy: si se queda abierta al pasar la medianoche, el día en que se pulsa.
    var otroDia by rememberSaveable { mutableStateOf(antes?.dia?.toString()) }
    var aMedias by rememberSaveable { mutableStateOf(antes?.lleno == false) }
    var calendario by rememberSaveable { mutableStateOf(false) }
    val dia = otroDia?.let(LocalDate::parse) ?: hoy
    val (k, l, t) = Triple(km.km(), cocheNumero("${litros.text}"), cocheCentimos("${total.text}"))
    val pegas = c.pegas(dia, hoy, k, l, t)
    val vale = k != null && l != null && t != null && pegas.none { it.impide }
    // Lo que no cuadra se dice al parar de escribir: a medio número, nada cuadra.
    val quieto by produceState(antes != null, "${km.text} ${litros.text} ${total.text}") {
        if (antes != null && value) return@produceState
        value = false
        delay(900)
        value = true
    }
    fun mal(campo: CocheCampo, que: TextFieldState, sale: Boolean): String? =
        if (!quieto || que.text.isEmpty()) null else pegas.find { it.campo == campo }?.texto ?: NO_SE_ENTIENDE.takeIf { !sale }

    // Una sola vez: ni con dos toques mientras baja la hoja, ni si la app muere entonces y vuelve con ella abierta.
    var apuntado by rememberSaveable { mutableStateOf(false) }
    LaunchedEffect(Unit) { if (apuntado) cierra() }
    fun apunta() {
        if (apuntado) return
        apuntado = true
        guarda(CocheApunte(c.id, otroDia?.let(LocalDate::parse) ?: hoyMismo(), k!!, l!!, t!!, !aMedias))
    }
    Hoja("${if (c.electrico) "Carga" else "Repostaje"} · ${c.nombre}", cierra, { apunta() }, vale, siGuarda = if (antes == null) "Apuntar" else "Apuntar otra vez") {
        val foco = remember { FocusRequester() }
        val teclado = LocalSoftwareKeyboardController.current
        LaunchedEffect(Unit) {
            delay(250) // la hoja aún sube
            foco.requestFocus()
            teclado?.show()
        }
        Column(verticalArrangement = Arrangement.spacedBy(Medida.s2)) {
            Surtidor("Cuentakilómetros", "km", km, "≈ ${cocheCifra(c.kmEl(dia))}", mal(CocheCampo.KM, km, k != null), Modifier.focusRequester(foco), entero = true)
            if (k != null && k > c.ultimoKm && dia >= c.ultimoDia) {
                Text("${cocheCifra(k - c.ultimoKm)} km más que ${if (c.ultimoDia == hoy) "antes" else "el ${cocheDia(c.ultimoDia, hoy)}"}", style = Estilo.menor, color = color.muted)
            }
            Surtidor(if (c.electrico) "Cargado" else "Litros", c.unidad, litros, "0,00", mal(CocheCampo.LITROS, litros, l != null))
            Surtidor("Total", "€", total, "0,00", mal(CocheCampo.TOTAL, total, t != null)) {
                if (vale) {
                    apunta()
                    cierra()
                }
                vale
            }
            if (l != null && l > 0 && t != null && t > 0) {
                Text(
                    "Sale a ${cocheCifra(cochePrecio(t, l), 3)} €/${c.unidad}", Modifier.fillMaxWidth().semantics { liveRegion = LiveRegionMode.Polite },
                    style = Estilo.fila, color = aspecto.accent, textAlign = TextAlign.End,
                )
            }
        }
        Column {
            FlowRow(horizontalArrangement = Arrangement.spacedBy(7.dp)) {
                Pildora(if (dia == hoy) "Fecha: hoy" else "Fecha: ${cocheDia(dia, hoy)}", null) { calendario = true }
                Pildora(if (c.electrico) "No cargué del todo" else "No llené el depósito", aMedias) { aMedias = !aMedias }
            }
            if (aMedias) Text("El consumo saldrá la próxima vez que lo llenes.", style = Estilo.menor, color = color.muted)
        }
    }
    if (calendario) CocheCalendario(dia, null, hoy, { calendario = false }) { otroDia = it.takeIf { d -> d != hoy }?.toString() }
}

/** Un número grande, a la derecha y con su unidad. Con [alAcabar] es el último: el teclado dice «Listo», y con un false solo se quita, para ver qué falta. */
@Composable
private fun Surtidor(
    nombre: String, unidad: String, texto: TextFieldState, ejemplo: String, mal: String?, modifier: Modifier = Modifier, entero: Boolean = false, alAcabar: (() -> Boolean)? = null,
) {
    var dentro by remember { mutableStateOf(false) }
    val forma = RoundedCornerShape(Medida.rS)
    val cifra = Estilo.cifra.copy(fontFamily = FontFamily.Monospace, fontSize = if (letraGrande) 22.sp else 26.sp, fontWeight = FontWeight.SemiBold, textAlign = TextAlign.End)
    Column(verticalArrangement = Arrangement.spacedBy(3.dp)) {
        BasicTextField(
            texto,
            modifier.fillMaxWidth().onFocusChanged { dentro = it.isFocused }.semantics {
                contentDescription = "$nombre, en $unidad"
                if (mal != null) error(mal)
            },
            inputTransformation = InputTransformation.maxLength(if (entero) 9 else 8), lineLimits = TextFieldLineLimits.SingleLine,
            // Los miles se ven mientras se escribe. Con uno pegado que ya los traiga, tal cual.
            outputTransformation = if (!entero) null else OutputTransformation {
                if ((0 until length).all { charAt(it).isDigit() }) for (i in (length - 3) downTo 1 step 3) insert(i, ".")
            },
            textStyle = cifra.copy(color = color.ink), cursorBrush = SolidColor(aspecto.accent),
            keyboardOptions = KeyboardOptions(
                keyboardType = if (entero) KeyboardType.Number else KeyboardType.Decimal, imeAction = if (alAcabar == null) ImeAction.Next else ImeAction.Done,
            ),
            onKeyboardAction = if (alAcabar == null) null else { quitaElTeclado -> if (!alAcabar()) quitaElTeclado() },
            decorator = { campo ->
                Column(
                    Modifier.fillMaxWidth().background(color.paper, forma)
                        .border(if (dentro) 2.dp else 1.dp, if (mal != null) color.danger else if (dentro) aspecto.accent else color.field, forma)
                        .padding(horizontal = 14.dp, vertical = 7.dp),
                ) {
                    Text(nombre, Modifier.clearAndSetSemantics {}, style = Estilo.menor, color = color.ink2)
                    Row(verticalAlignment = Alignment.CenterVertically) {
                        Box(Modifier.weight(1f), Alignment.CenterEnd) {
                            if (texto.text.isEmpty()) Text(ejemplo, Modifier.clearAndSetSemantics {}, style = cifra.copy(fontWeight = FontWeight.Normal), color = color.muted, maxLines = 1)
                            campo()
                        }
                        Text(unidad, Modifier.padding(start = 10.dp).clearAndSetSemantics {}, style = Estilo.fila, color = color.muted)
                    }
                }
            },
        )
        if (mal != null) Text(mal, Modifier.semantics { liveRegion = LiveRegionMode.Polite }, style = Estilo.menor, color = color.danger)
    }
}

/** «Se hizo ese día.» [antes]: lo que ya se había dicho, sin enviar o rechazado. [deshaz]: aún se puede quitar. */
@Composable
fun HojaCocheHecho(
    t: CocheTarea, c: CocheVehiculo, hoy: LocalDate, antes: CocheHecho?, cierra: () -> Unit, guarda: (CocheHecho) -> Unit, deshaz: (() -> Unit)?,
) {
    val km = rememberTextFieldState(antes?.km?.toString().orEmpty())
    val coste = rememberTextFieldState(antes?.centimos?.let { escrito(it / 100.0) }.orEmpty())
    var otroDia by rememberSaveable { mutableStateOf(antes?.dia?.toString()) }
    var proxima by rememberSaveable { mutableStateOf(antes?.proxima?.toString()) }
    var calendario by rememberSaveable { mutableStateOf<String?>(null) }
    val dia = otroDia?.let(LocalDate::parse) ?: hoy
    val otra = proxima?.let(LocalDate::parse)
    val k = km.km()
    val e = cocheCentimos("${coste.text}")
    val kmMal = when {
        km.text.isEmpty() -> null
        k == null -> NO_SE_ENTIENDE
        k > 5_000_000 -> "Esos km no son válidos."
        k < c.kmIniciales -> "Son menos km que los iniciales del vehículo (${cocheCifra(c.kmIniciales)} km)."
        else -> null
    }
    val costeMal = NO_SE_ENTIENDE.takeIf { coste.text.isNotEmpty() && e == null }
    val otraMal = "La próxima vez tiene que ser después de esta.".takeIf { otra != null && otra <= dia }
    Hoja(
        t.nombre, cierra, { guarda(CocheHecho(otroDia?.let(LocalDate::parse) ?: hoyMismo(), k, e?.takeIf { it > 0 }, otra)) }, kmMal == null && costeMal == null && otraMal == null,
        deshaz, "Aún no está hecho", "Hecho",
    ) {
        FlowRow { Pildora(if (dia == hoy) "Se hizo hoy" else "Se hizo el ${cocheDia(dia, hoy)}", null) { calendario = "dia" } }
        Campo("Lo que costó, en euros", coste, 9, "Si lo sabes", teclado = KeyboardType.Decimal, mal = costeMal)
        Campo("Kilómetros", km, 9, "≈ ${cocheCifra(c.kmEl(dia))}", teclado = KeyboardType.Number, mal = kmMal)
        Column {
            Text("La próxima", style = Estilo.boton, color = color.ink2)
            FlowRow(horizontalArrangement = Arrangement.spacedBy(7.dp)) {
                val anos = listOf(1L to "En 1 año", 2L to "En 2 años").map { (n, texto) -> dia.plusYears(n) to texto }
                anos.forEach { (d, texto) -> Pildora(texto, otra == d) { proxima = if (otra == d) null else "$d" } }
                val suya = otra != null && anos.none { it.first == otra }
                Pildora(if (suya) "El ${cocheDia(otra, hoy)}" else "Otra fecha", suya) { if (suya) proxima = null else calendario = "proxima" }
            }
            when {
                otraMal != null -> Text(otraMal, style = Estilo.menor, color = color.danger)
                otra != null -> Text("El ${cocheDia(otra, hoy)}", style = Estilo.menor, color = color.muted)
                t.suelta -> Nota("Sin la próxima fecha no te volverá a avisar.", Modifier.padding(top = Medida.s1))
                else -> Text("Si no la pones, sale de cada cuánto toca.", style = Estilo.menor, color = color.muted)
            }
        }
    }
    when (calendario) {
        "dia" -> CocheCalendario(dia, null, hoy, { calendario = null }) { otroDia = it.takeIf { d -> d != hoy }?.toString() }
        "proxima" -> CocheCalendario(dia.plusYears(1), dia.plusDays(1), null, { calendario = null }) { proxima = "$it" }
    }
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
private fun CocheCalendario(dia: LocalDate, desde: LocalDate?, hasta: LocalDate?, cierra: () -> Unit, elige: (LocalDate) -> Unit) {
    // El calendario cuenta los días en UTC.
    fun deMs(ms: Long) = Instant.ofEpochMilli(ms).atZone(ZoneOffset.UTC).toLocalDate()
    val estado = rememberDatePickerState(
        dia.atStartOfDay(ZoneOffset.UTC).toInstant().toEpochMilli(),
        yearRange = (desde?.year ?: (dia.year - 20))..(hasta?.year ?: (dia.year + 20)),
        selectableDates = object : SelectableDates {
            override fun isSelectableDate(utcTimeMillis: Long) = deMs(utcTimeMillis).let { (desde == null || it >= desde) && (hasta == null || it <= hasta) }
        },
    )
    DatePickerDialog(
        cierra,
        confirmButton = {
            Boton("Poner", Modifier.padding(end = Medida.s2, bottom = Medida.s2), Clase.PRINCIPAL, ocupado = estado.selectedDateMillis == null) {
                estado.selectedDateMillis?.let { elige(deMs(it)) }
                cierra()
            }
        },
        dismissButton = { Boton("Cancelar", Modifier.padding(bottom = Medida.s2), onClick = cierra) },
    ) { DatePicker(estado) }
}
