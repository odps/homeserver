package io.github.odps.homeserver.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.focusGroup
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.interaction.collectIsPressedAsState
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.selection.selectable
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.input.rememberTextFieldState
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableDoubleStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.saveable.Saver
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.focus.focusRequester
import androidx.compose.ui.hapticfeedback.HapticFeedbackType
import androidx.compose.ui.platform.LocalHapticFeedback
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.clearAndSetSemantics
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.stateDescription
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.em
import androidx.compose.ui.unit.sp
import io.github.odps.homeserver.nucleo.EntrenoPeso
import io.github.odps.homeserver.nucleo.EntrenoSerie
import io.github.odps.homeserver.nucleo.EntrenoTipo

// Para tocar con un pulgar y las manos sudadas: teclas de 60 dp, y los números a la vista.

val CifraEntreno = Estilo.titulo.copy(fontFamily = FontFamily.SansSerif, fontWeight = FontWeight.Bold, fontFeatureSettings = "tnum", lineHeight = 1.1.em)

/** Para que sobreviva a girar. */
val GuardaAjuste = Saver<AjusteEntreno, List<Double>>({ listOf(it.cantidad, it.kg, it.rir?.toDouble() ?: -1.0) }, { (c, k, r) -> AjusteEntreno(c, k, r.toInt().takeIf { it >= 0 }) })

/** El de cada pantalla: uno, y abajo. */
@Composable
fun BotonEntreno(texto: String, modifier: Modifier = Modifier, vale: Boolean = true, onClick: () -> Unit) {
    val toque = remember { MutableInteractionSource() }
    val pulsado by toque.collectIsPressedAsState()
    val forma = RoundedCornerShape(Medida.r)
    Box(
        modifier.fillMaxWidth().heightIn(min = 64.dp).clip(forma).background(if (!vale) color.ruleSoft else aspecto.accent.copy(alpha = if (pulsado) .85f else 1f))
            .clickable(toque, androidx.compose.material3.ripple(), enabled = vale, role = Role.Button, onClick = onClick).padding(horizontal = 18.dp, vertical = 12.dp),
        Alignment.Center,
    ) { Text(texto, style = Estilo.boton.copy(fontSize = 20.sp), color = if (vale) aspecto.accentInk else color.muted, textAlign = TextAlign.Center) }
}

/** Un número con su − y su +. Tocarlo deja escribirlo. */
@Composable
fun RuedaEntreno(nombre: String, valor: String, unidad: String, menos: () -> Unit, mas: () -> Unit, escribe: (Double) -> Unit, modifier: Modifier = Modifier) {
    var escribiendo by rememberSaveable { mutableStateOf(false) }
    val dicho = "$valor $unidad"
    Column(modifier, Arrangement.spacedBy(Medida.s1), Alignment.CenterHorizontally) {
        Column(
            Modifier.fillMaxWidth().clip(RoundedCornerShape(Medida.rS)).clickable(onClickLabel = "Escribirlo", role = Role.Button) { escribiendo = true }
                .heightIn(min = 56.dp).clearAndSetSemantics { contentDescription = "$nombre, $dicho" },
            Arrangement.Center, Alignment.CenterHorizontally,
        ) {
            Text(valor, style = CifraEntreno, color = color.ink, textAlign = TextAlign.Center)
            Text(unidad, style = Estilo.menor, color = color.muted)
        }
        Row(Modifier.fillMaxWidth(), Arrangement.spacedBy(8.dp)) {
            Tecla("−", "Menos $nombre", dicho, Modifier.weight(1f), menos)
            Tecla("+", "Más $nombre", dicho, Modifier.weight(1f), mas)
        }
    }
    if (escribiendo) {
        val texto = rememberTextFieldState()
        val n = leeNumEntreno("${texto.text}")
        Hoja(nombre.mayuscula(), { escribiendo = false }, { n?.let(escribe) }, n != null, siGuarda = "Poner") {
            // Se ha tocado el número para escribirlo: que no haya que tocar otra vez.
            val foco = remember { FocusRequester() }
            SacaElTeclado(foco)
            Box(Modifier.focusRequester(foco).focusGroup()) { Campo(if (unidad in nombre) unidad else "${nombre.mayuscula()}, en $unidad", texto, 7, valor, teclado = KeyboardType.Decimal) }
        }
    }
}

@Composable
private fun Tecla(signo: String, nombre: String, valor: String, modifier: Modifier, onClick: () -> Unit) {
    val toque = LocalHapticFeedback.current
    val forma = RoundedCornerShape(Medida.r)
    Box(
        modifier.heightIn(min = 60.dp).clip(forma).background(color.card).border(1.dp, color.field, forma)
            .clickable(role = Role.Button) {
                toque.performHapticFeedback(HapticFeedbackType.SegmentTick)
                onClick()
            }.semantics { contentDescription = nombre; stateDescription = valor },
        Alignment.Center,
    ) { Text(signo, Modifier.clearAndSetSemantics {}, style = CifraEntreno.copy(fontSize = 28.sp, fontWeight = FontWeight.Medium), color = color.ink) }
}

/** Peso, cantidad y lo que quedaba en reserva. Con la letra grande, uno debajo de otro. */
@Composable
fun AjustesEntreno(a: AjusteEntreno, tipo: EntrenoTipo, cambia: (AjusteEntreno) -> Unit) {
    val paso = pasoEntreno(tipo)
    val peso = @Composable { m: Modifier ->
        RuedaEntreno(
            "peso", if (a.kg > 0) numEntreno(a.kg) else "—", if (a.kg > 0) "kg" else "sin peso",
            { cambia(a.copy(kg = menosPeso(a.kg))) }, { cambia(a.copy(kg = masPeso(a.kg).coerceAtMost(1000.0))) }, { cambia(a.copy(kg = it.coerceAtMost(1000.0))) }, m,
        )
    }
    val cantidad = @Composable { m: Modifier ->
        val tope = when (tipo) { // los del servidor
            EntrenoTipo.REPES -> 1000.0
            EntrenoTipo.TIEMPO -> 7200.0
            EntrenoTipo.DISTANCIA -> 100_000.0
        }
        RuedaEntreno(
            when (tipo) {
                EntrenoTipo.REPES -> "repeticiones"
                EntrenoTipo.TIEMPO -> "segundos"
                EntrenoTipo.DISTANCIA -> "metros"
            },
            numEntreno(a.cantidad), unidadEntreno(tipo),
            { cambia(a.copy(cantidad = (a.cantidad - paso).coerceAtLeast(1.0))) }, { cambia(a.copy(cantidad = (a.cantidad + paso).coerceAtMost(tope))) },
            { cambia(a.copy(cantidad = it.coerceAtMost(tope).let { n -> if (tipo == EntrenoTipo.DISTANCIA) n else Math.rint(n) })) }, m,
        )
    }
    Column(verticalArrangement = Arrangement.spacedBy(Medida.s2)) {
        if (letraGrande) {
            peso(Modifier)
            cantidad(Modifier)
        } else Row(horizontalArrangement = Arrangement.spacedBy(Medida.s3)) {
            peso(Modifier.weight(1f))
            cantidad(Modifier.weight(1f))
        }
        FlowRow(Modifier.fillMaxWidth(), Arrangement.SpaceBetween, itemVerticalAlignment = Alignment.CenterVertically) {
            Text("RIR", Modifier.semantics { contentDescription = "Repeticiones en reserva" }, style = Estilo.boton, color = color.ink2)
            (0..maxOf(4, a.rir ?: 0)).forEach { n -> Reserva(n, n == a.rir) { cambia(a.copy(rir = n.takeIf { it != a.rir })) } }
        }
    }
}

@Composable
private fun Reserva(n: Int, es: Boolean, onClick: () -> Unit) {
    Box(
        Modifier.size(Medida.tap).clip(CircleShape).selectable(es, role = Role.RadioButton, onClick = onClick)
            .semantics { contentDescription = "$n en reserva" },
        Alignment.Center,
    ) {
        Box(
            Modifier.size(38.dp).background(if (es) aspecto.accentSoft else color.card, CircleShape).border(if (es) 2.dp else 1.dp, if (es) aspecto.accent else color.rule, CircleShape),
            Alignment.Center,
        ) { Text("$n", Modifier.clearAndSetSemantics {}, style = Estilo.boton, color = if (es) aspecto.accent else color.ink2) }
    }
}

/** Una serie ya hecha: corregirla o quitarla. */
@Composable
fun HojaSerieEntreno(nombre: String, s: EntrenoSerie, tipo: EntrenoTipo, cierra: () -> Unit, guarda: (EntrenoSerie) -> Unit, quita: (() -> Unit)?) {
    var a by rememberSaveable(s.id, stateSaver = GuardaAjuste) { mutableStateOf(s.ajuste()) }
    val suyo = s.tipo(tipo)
    Hoja("Corregir la serie", cierra, { guarda(a.serie(suyo, s)) }, a.cantidad > 0, quita, "Quitar esta serie") {
        Text(nombre, style = Estilo.cuerpo, color = color.ink2)
        AjustesEntreno(a, suyo) { a = it }
    }
}

/** El peso de hoy, con el último ya puesto. */
@Composable
fun HojaPesoEntreno(p: EntrenoPeso?, cierra: () -> Unit, guarda: (Double) -> Unit) {
    var kg by rememberSaveable { mutableDoubleStateOf(p?.kg ?: 0.0) }
    fun pon(v: Double) {
        kg = Math.round(v * 10) / 10.0
    }
    Hoja("Peso de hoy", cierra, { guarda(kg) }, kg in 20.0..400.0) {
        RuedaEntreno(
            "peso", if (kg > 0) numEntreno(kg) else "—", if (kg > 0) "kg" else "toca para escribirlo",
            { pon((kg - .1).coerceAtLeast(0.0)) }, { pon(if (kg > 0) kg + .1 else 70.0) }, ::pon,
        )
    }
}
