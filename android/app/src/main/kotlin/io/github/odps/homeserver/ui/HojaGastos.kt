package io.github.odps.homeserver.ui

import androidx.compose.foundation.clickable
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.text.input.TextFieldState
import androidx.compose.foundation.text.input.rememberTextFieldState
import androidx.compose.foundation.text.input.setTextAndPlaceCursorAtEnd
import androidx.compose.material3.Icon
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.input.KeyboardCapitalization
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import io.github.odps.homeserver.nucleo.GASTOS_CADA
import io.github.odps.homeserver.nucleo.GastosCategoria
import io.github.odps.homeserver.nucleo.GastosMovimiento
import io.github.odps.homeserver.nucleo.GastosSuscripcion
import io.github.odps.homeserver.nucleo.Rechazada
import java.time.LocalDate
import kotlinx.coroutines.flow.first

/** Lo que hace falta para elegir. */
class EleccionesGastos(val categorias: List<GastosCategoria>, val cuentas: List<String>, val sugerencias: List<GastosMovimiento>)

/**
 * Apuntar o, con [m], corregir. Se abre escribiendo el importe, y lo de siempre está a un toque; lo
 * demás, plegado. [no]: por qué no la quiso el servidor.
 */
@Composable
fun HojaMovimientoGastos(
    m: GastosMovimiento?, no: Rechazada?, hoy: LocalDate, hay: EleccionesGastos, cierra: () -> Unit, guarda: (GastosMovimiento) -> Unit, borra: (() -> Unit)?,
) {
    // Fuera de la hoja, que es otra ventana: así sobreviven a girar.
    val importe = rememberTextFieldState(importeGastos(m?.centimos ?: 0))
    val concepto = rememberTextFieldState(m?.nombre.orEmpty())
    val cuenta = rememberTextFieldState(m?.cuenta.orEmpty())
    val nota = rememberTextFieldState(m?.nota.orEmpty())
    var ingreso by rememberSaveable { mutableStateOf(m?.ingreso == true) }
    var dia by rememberSaveable { mutableStateOf(m?.dia ?: "$hoy") }
    var categoria by rememberSaveable { mutableStateOf(m?.categoriaId) }
    var todo by rememberSaveable { mutableStateOf(m != null) }
    val alImporte = remember { FocusRequester() }
    val alConcepto = remember { FocusRequester() }
    val nombre = hay.categorias.find { it.id == categoria }?.nombre ?: m?.categoria?.takeIf { categoria == m.categoriaId }

    fun acaba(sal: (() -> Unit) -> Unit) {
        val centimos = centimosGastos(importe.text)
        when {
            centimos == 0L -> alImporte.requestFocus()
            concepto.text.isBlank() -> alConcepto.requestFocus()
            else -> sal {
                guarda(
                    (m ?: GastosMovimiento("", dia, 0, "")).copy(
                        dia = dia, centimos = centimos, nombre = "${concepto.text}".trim(), tipo = if (ingreso) "income" else "expense",
                        categoriaId = categoria, categoria = nombre, cuenta = "${cuenta.text}".trim().ifEmpty { null }, nota = "${nota.text}".trim().ifEmpty { null },
                    ),
                )
            }
        }
    }
    HojaQueSale(if (m == null) "Apuntar gasto" else "Corregir", cierra, if (m == null) "Apuntar" else "Guardar", guarda = ::acaba) { sal ->
        if (m == null) SacaElTeclado(alImporte)
        if (no != null && no.campo !in setOf("amount_cents", "concept")) Nota(no.motivo, mal = true)
        ImporteGastos(importe, alImporte, no?.motivo?.takeIf { no.campo == "amount_cents" })
        TextoGastos("Concepto", concepto, 120, alConcepto, "Supermercado, gasolina, cena…", no?.motivo?.takeIf { no.campo == "concept" }) { acaba(sal) }
        if (m == null && !ingreso && hay.sugerencias.isNotEmpty()) {
            Row(Modifier.horizontalScroll(rememberScrollState()), Arrangement.spacedBy(7.dp)) {
                hay.sugerencias.forEach { s ->
                    Pildora(s.nombre, null) {
                        concepto.setTextAndPlaceCursorAtEnd(s.nombre)
                        cuenta.setTextAndPlaceCursorAtEnd(s.cuenta.orEmpty())
                        categoria = s.categoriaId?.takeIf { id -> hay.categorias.any { it.id == id } }
                        // Con el importe puesto, ya está todo.
                        if (centimosGastos(importe.text) > 0) sal {
                            guarda(
                                GastosMovimiento(
                                    "", dia, centimosGastos(importe.text), s.nombre, categoriaId = categoria,
                                    categoria = hay.categorias.find { it.id == categoria }?.nombre, cuenta = s.cuenta, nota = "${nota.text}".trim().ifEmpty { null },
                                ),
                            )
                        } else alImporte.requestFocus()
                    }
                }
            }
        }
        if (!todo) MasGastos("${if (ingreso) "Ingreso" else "Gasto"} · ${diaGastos(dia, hoy)} · ${nombre ?: "categoría automática"}") { todo = true }
        else {
            Elige("Tipo", listOf(false to "Gasto", true to "Ingreso"), ingreso) { ingreso = it }
            QueDia("Día", deGastos(dia, hoy), hoy, LocalDate.of(2000, 1, 1)..hoy, { fechaGastos(it, hoy) }) { dia = "$it" }
            Elige("Categoría", conAutomatica(hay.categorias, categoria, nombre), categoria) { categoria = it }
            CuentaGastos(cuenta, hay.cuentas)
            TextoGastos("Nota", nota, 300) { acaba(sal) }
        }
        if (borra != null) Borrar(if (m?.ingreso == true) "Borrar este ingreso" else "Borrar este gasto") { sal(borra) }
    }
}

/** [cobra]: null si se está creando. */
@Composable
fun HojaSuscripcionGastos(
    s: GastosSuscripcion?, no: Rechazada?, hoy: LocalDate, hay: EleccionesGastos,
    cierra: () -> Unit, guarda: (GastosSuscripcion) -> Unit, borra: (() -> Unit)?, cobra: (() -> Unit)?,
) {
    val nombre = rememberTextFieldState(s?.nombre.orEmpty())
    val importe = rememberTextFieldState(importeGastos(s?.centimos ?: 0))
    val cuenta = rememberTextFieldState(s?.cuenta.orEmpty())
    val nota = rememberTextFieldState(s?.nota.orEmpty())
    var cada by rememberSaveable { mutableStateOf(s?.cada ?: "monthly") }
    var proximo by rememberSaveable { mutableStateOf(s?.proximo ?: "$hoy") }
    var aviso by rememberSaveable { mutableIntStateOf(s?.aviso ?: 3) }
    var categoria by rememberSaveable { mutableStateOf(s?.categoriaId) }
    val alNombre = remember { FocusRequester() }
    val alImporte = remember { FocusRequester() }
    val suya = hay.categorias.find { it.id == categoria }?.nombre ?: s?.categoria?.takeIf { categoria == s.categoriaId }

    fun puesta(): GastosSuscripcion = (s ?: GastosSuscripcion("", "", 0, proximo = proximo)).copy(
        nombre = "${nombre.text}".trim(), centimos = centimosGastos(importe.text), cada = cada, proximo = proximo, aviso = aviso,
        categoriaId = categoria, categoria = suya, cuenta = "${cuenta.text}".trim().ifEmpty { null }, nota = "${nota.text}".trim().ifEmpty { null },
    )
    fun acaba(sal: (() -> Unit) -> Unit) {
        val x = puesta()
        when {
            x.nombre.isEmpty() -> alNombre.requestFocus()
            x.centimos == 0L -> alImporte.requestFocus()
            else -> sal { guarda(x) }
        }
    }
    HojaQueSale(if (s == null) "Nueva suscripción" else "Suscripción", cierra, if (s == null) "Apuntar" else "Guardar", guarda = ::acaba) { sal ->
        if (s == null) SacaElTeclado(alNombre)
        if (no != null && no.campo !in setOf("amount_cents", "name")) Nota(no.motivo, mal = true)
        TextoGastos("Nombre", nombre, 60, alNombre, "El gimnasio, el seguro, una plataforma…", no?.motivo?.takeIf { no.campo == "name" }) { alImporte.requestFocus() }
        ImporteGastos(importe, alImporte, no?.motivo?.takeIf { no.campo == "amount_cents" }, "Importe de cada cobro")
        // Con algo cambiado, primero se guarda: registrarlo no se lo lleva por delante.
        if (cobra != null && puesta() == s && proximo <= "$hoy") Boton("Registrar el cobro que toca", Modifier.fillMaxWidth()) { sal(cobra) }
        Elige("Cada cuánto", GASTOS_CADA.keys.map { it to cadaGastos(it) }, cada) { cada = it }
        QueDia("Próximo cobro", deGastos(proximo, hoy), hoy, LocalDate.of(2000, 1, 1)..hoy.plusYears(3), { fechaGastos(it, hoy) }, emptyList()) { proximo = "$it" }
        Elige("Te avisa", (listOf(-1, 0, 1, 3, 7) + aviso).distinct().sorted().map { it to avisoGastos(it) }, aviso) { aviso = it }
        Elige("Categoría", conAutomatica(hay.categorias, categoria, suya, "Suscripciones"), categoria) { categoria = it }
        CuentaGastos(cuenta, hay.cuentas)
        TextoGastos("Nota", nota, 300) { acaba(sal) }
        if (borra != null) Borrar("Borrar esta suscripción") { sal(borra) }
    }
}

/** Sin elegir ninguna la pone el servidor; en una suscripción, la suya, que ya sale en la lista. */
private fun conAutomatica(todas: List<GastosCategoria>, elegida: String?, nombre: String?, deSerie: String = "Automática"): List<Pair<String?, String>> {
    val suyas = todas.filter { it.nombre != deSerie || it.id == elegida }.map { it.id to it.nombre }
    val sinCargar = if (elegida != null && nombre != null && suyas.none { it.first == elegida }) listOf(elegida to nombre) else emptyList()
    return listOf(null to deSerie).filter { deSerie == "Automática" || suyas.none { it.second == deSerie } } + sinCargar + suyas
}

private fun deGastos(dia: String, hoy: LocalDate) = runCatching { LocalDate.parse(dia) }.getOrDefault(hoy)

private fun diaGastos(dia: String, hoy: LocalDate) = runCatching { diaCercano(LocalDate.parse(dia), hoy) }.getOrDefault(dia)

private val cifraGrande = Estilo.titulo.copy(fontSize = 28.sp, textAlign = TextAlign.End)

/** Lo que manda en la hoja: grande y pegado a su €, como en una caja. */
@Composable
private fun ImporteGastos(texto: TextFieldState, foco: FocusRequester, mal: String?, nombre: String = "Importe") = Campo(
    nombre, texto, null, "0", teclado = KeyboardType.Decimal, mal = mal, foco = foco, estilo = cifraGrande, unidad = "€", dicho = "$nombre, en euros",
    filtro = { if (!importeGastosVale(asCharSequence())) revertAllChanges() },
)

@Composable
private fun TextoGastos(nombre: String, texto: TextFieldState, tope: Int, foco: FocusRequester? = null, ejemplo: String = "", mal: String? = null, alIntro: () -> Unit) = Campo(
    nombre, texto, tope, ejemplo, mal = mal, foco = foco, alIntro = alIntro,
    opciones = KeyboardOptions(capitalization = KeyboardCapitalization.Sentences, imeAction = ImeAction.Done),
)

/** Lo plegado, con lo que hay puesto. */
@Composable
private fun MasGastos(puesto: String, abre: () -> Unit) {
    Row(
        Modifier.fillMaxWidth().clip(RoundedCornerShape(Medida.rS)).clickable(role = Role.Button, onClickLabel = "Cambiar", onClick = abre).heightIn(min = Medida.tap),
        Arrangement.spacedBy(8.dp), Alignment.CenterVertically,
    ) {
        Column(Modifier.weight(1f)) {
            Text("Más datos", style = Estilo.boton, color = color.ink)
            Text(puesto, style = Estilo.menor, color = color.muted)
        }
        Icon(Iconos.abre, null, Modifier.size(20.dp * crece), color.muted)
    }
}

@Composable
private fun CuentaGastos(cuenta: TextFieldState, usadas: List<String>) = Column {
    Campo("Cuenta o medio de pago", cuenta, 40, "Tarjeta, efectivo…")
    if (usadas.isNotEmpty()) FlowRow(horizontalArrangement = Arrangement.spacedBy(7.dp)) {
        usadas.forEach { c -> Pildora(c, "${cuenta.text}" == c, papel = Role.RadioButton) { cuenta.setTextAndPlaceCursorAtEnd(c) } }
    }
}
