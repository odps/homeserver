package io.github.odps.homeserver.ui

import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.animateColorAsState
import androidx.compose.animation.expandVertically
import androidx.compose.animation.shrinkVertically
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.focusGroup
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
import androidx.compose.foundation.selection.toggleable
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.input.rememberTextFieldState
import androidx.compose.material3.Icon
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
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import io.github.odps.homeserver.nucleo.EntrenoAviso
import io.github.odps.homeserver.nucleo.EntrenoPaso
import io.github.odps.homeserver.nucleo.EntrenoPeso
import io.github.odps.homeserver.nucleo.EntrenoSerie
import io.github.odps.homeserver.nucleo.EntrenoTipo

// Para tocar con un pulgar y las manos sudadas: teclas de 60 dp (48 de lado, donde no cabe más), y los números a la vista.

val CifraEntreno = Estilo.marcador.copy(fontSize = Letra.title)

/** Para que sobreviva a girar. */
val GuardaAjuste = Saver<AjusteEntreno, List<Double>>({ listOf(it.cantidad, it.kg, it.rir?.toDouble() ?: -1.0) }, { (c, k, r) -> AjusteEntreno(c, k, r.toInt().takeIf { it >= 0 }) })

/** El de cada pantalla: uno, y abajo. */
@Composable
fun BotonEntreno(texto: String, modifier: Modifier = Modifier, vale: Boolean = true, onClick: () -> Unit) =
    Boton(texto, modifier.fillMaxWidth().heightIn(min = if (bajo) 56.dp else 64.dp), Clase.ACENTO, ocupado = !vale, onClick = onClick)

/** Un número con su − y su +. Tocarlo deja escribirlo. */
@Composable
fun RuedaEntreno(nombre: String, valor: String, unidad: String, menos: () -> Unit, mas: () -> Unit, escribe: (Double) -> Unit, modifier: Modifier = Modifier) {
    var escribiendo by rememberSaveable { mutableStateOf(false) }
    val dicho = "$valor $unidad"
    Column(modifier, Arrangement.spacedBy(Medida.s1), Alignment.CenterHorizontally) {
        val cifra = Modifier.fillMaxWidth().clip(RoundedCornerShape(Medida.rS)).clickable(onClickLabel = "Escribirlo", role = Role.Button) { escribiendo = true }
            .heightIn(min = if (bajo) Medida.tap else 56.dp).clearAndSetSemantics { contentDescription = "$nombre, $dicho" }
        // De lado, en una línea: así se ve también la reserva.
        if (bajo) Row(cifra, Arrangement.spacedBy(6.dp, Alignment.CenterHorizontally), Alignment.CenterVertically) {
            Text(valor, Modifier.alignByBaseline(), style = CifraEntreno, color = color.ink)
            Text(unidad, Modifier.alignByBaseline(), style = Estilo.menor, color = color.muted)
        } else Column(cifra, Arrangement.Center, Alignment.CenterHorizontally) {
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
        modifier.heightIn(min = if (bajo) Medida.tap else 60.dp).clip(forma).background(color.card).border(1.dp, color.field, forma)
            .clickable(role = Role.Button) {
                toque.performHapticFeedback(HapticFeedbackType.SegmentTick)
                onClick()
            }.semantics { contentDescription = nombre; stateDescription = valor },
        Alignment.Center,
    ) { Text(signo, Modifier.clearAndSetSemantics {}, style = CifraEntreno.copy(fontSize = 28.sp, fontWeight = FontWeight.Medium), color = color.ink) }
}

/** Peso, cantidad y, [conRir], lo que quedaba en reserva. Con la letra grande, uno debajo de otro. */
@Composable
fun AjustesEntreno(a: AjusteEntreno, tipo: EntrenoTipo, cadaLado: Boolean = false, conRir: Boolean = true, cambia: (AjusteEntreno) -> Unit) {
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
            numEntreno(a.cantidad), unidadEntreno(tipo) + if (cadaLado) " por lado" else "",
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
        if (conRir) FlowRow(Modifier.fillMaxWidth(), Arrangement.SpaceBetween, itemVerticalAlignment = Alignment.CenterVertically) {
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
fun HojaSerieEntreno(
    nombre: String, s: EntrenoSerie, tipo: EntrenoTipo, cierra: () -> Unit, guarda: (EntrenoSerie) -> Unit, quita: (() -> Unit)?, cadaLado: Boolean = false, conRir: Boolean = true,
) {
    var a by rememberSaveable(s.id, stateSaver = GuardaAjuste) { mutableStateOf(s.ajuste()) }
    var aprox by rememberSaveable(s.id) { mutableStateOf(s.deAproximacion) }
    val suyo = s.tipo(tipo)
    Hoja("Corregir la serie", cierra, { guarda(a.serie(suyo, s).comoAproximacion(aprox)) }, a.cantidad > 0, quita, "Quitar esta serie") {
        Text(nombre, style = Estilo.cuerpo, color = color.ink2)
        AjustesEntreno(a, suyo, cadaLado, conRir || s.rir != null) { a = it }
        PasoEntreno(aprox, { aprox = it }, Modifier.fillMaxWidth()) {
            Text("De aproximación", style = Estilo.fila, color = color.ink)
            Text("No cuenta en las series ni en tu progreso.", style = Estilo.menor, color = color.ink2)
        }
    }
}

/** Algo que solo se marca: un paso, o que una serie es de aproximación. Todo ello es la casilla. */
@Composable
fun PasoEntreno(hecho: Boolean, marca: (Boolean) -> Unit, modifier: Modifier = Modifier, que: @Composable () -> Unit) = Row(
    modifier.clip(RoundedCornerShape(Medida.rS)).toggleable(hecho, role = Role.Checkbox, onValueChange = marca).heightIn(min = Medida.tap).padding(vertical = 7.dp),
    Arrangement.spacedBy(12.dp), Alignment.CenterVertically,
) {
    val lleno by animateColorAsState(if (hecho) aspecto.accent else color.card, corto(120), label = "casilla")
    val forma = RoundedCornerShape(7.dp)
    Box(Modifier.size(24.dp * crece).background(lleno, forma).border(2.dp, if (hecho) aspecto.accent else color.field, forma), Alignment.Center) {
        if (hecho) Icon(Iconos.hecho, null, Modifier.size(18.dp * crece), aspecto.accentInk)
    }
    Column(Modifier.weight(1f, fill = false), Arrangement.spacedBy(1.dp)) { que() }
}

/** El calentamiento o la movilidad, plegable. [marca]: cómo se apunta cada paso en lo [hecho]. */
@Composable
fun PasosEntreno(
    titulo: String, pasos: List<EntrenoPaso>, hecho: Set<String>, cambia: (String, Boolean) -> Unit, abierto: Boolean, abre: (Boolean) -> Unit,
    marca: (EntrenoPaso) -> String = { it.id }, empieza: (() -> Unit)? = null,
) {
    Column(Modifier.fillMaxWidth().background(color.card, RoundedCornerShape(Medida.r)).padding(horizontal = 14.dp, vertical = Medida.s1)) {
        val van = pasos.count { marca(it) in hecho }
        Plegable("$titulo · " + if (van == pasos.size) "hecho" else "$van de ${pasos.size}", abierto) { abre(!abierto) }
        AnimatedVisibility(abierto, enter = expandVertically(corto()), exit = shrinkVertically(corto(120))) {
            Column {
                pasos.forEach { x ->
                    Linea()
                    PasoEntreno(marca(x) in hecho, { cambia(marca(x), it) }, Modifier.fillMaxWidth()) {
                        FlowRow(Modifier.fillMaxWidth(), Arrangement.SpaceBetween) {
                            Text(x.nombre, Modifier.padding(end = Medida.s2), style = Estilo.fila, color = color.ink)
                            if (x.cantidad.isNotEmpty()) Text(x.cantidad, style = Estilo.cuerpo, color = aspecto.accent)
                        }
                        x.como?.let { Text(it, style = Estilo.menor, color = color.ink2) }
                    }
                }
                if (empieza != null) Boton("Empezar", Modifier.fillMaxWidth().padding(vertical = Medida.s2), onClick = empieza)
            }
        }
    }
}

/** Un aviso del servidor, en una línea con su punto. Tal cual: sus números ya van con coma, y los miles, con punto. */
@Composable
fun AvisoEnEntreno(a: EntrenoAviso, modifier: Modifier = Modifier) = Row(modifier.fillMaxWidth(), Arrangement.spacedBy(10.dp)) {
    Punto(if (a.que == "idle") color.muted else color.warn, 8.dp, Estilo.cuerpo)
    Text(a.texto, Modifier.weight(1f), style = Estilo.cuerpo, color = color.ink2)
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
