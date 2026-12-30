package io.github.odps.homeserver.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ColumnScope
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.RowScope
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.statusBarsPadding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.selection.selectableGroup
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.text.input.InputTransformation
import androidx.compose.foundation.text.input.KeyboardActionHandler
import androidx.compose.foundation.text.input.TextFieldLineLimits
import androidx.compose.foundation.text.input.TextFieldState
import androidx.compose.foundation.text.input.maxLength
import androidx.compose.foundation.text.input.rememberTextFieldState
import androidx.compose.foundation.text.input.setTextAndPlaceCursorAtEnd
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.DatePicker
import androidx.compose.material3.DatePickerDialog
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.Icon
import androidx.compose.material3.ModalBottomSheet
import androidx.compose.material3.SelectableDates
import androidx.compose.material3.Text
import androidx.compose.material3.rememberDatePickerState
import androidx.compose.material3.rememberModalBottomSheetState
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.runtime.snapshotFlow
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.focus.focusRequester
import androidx.compose.ui.focus.onFocusChanged
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.platform.LocalSoftwareKeyboardController
import androidx.compose.ui.platform.LocalWindowInfo
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.clearAndSetSemantics
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.stateDescription
import androidx.compose.ui.text.TextStyle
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
import kotlinx.coroutines.launch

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

    HojaDeGastos(if (m == null) "Apuntar" else "Corregir", cierra) { sal ->
        fun acaba() {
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
        if (m == null) SacaElTeclado(alImporte)
        DentroDeGastos {
            if (no != null && no.campo !in setOf("amount_cents", "concept")) Nota(no.motivo, mal = true)
            ImporteGastos(importe, alImporte, no?.motivo?.takeIf { no.campo == "amount_cents" })
            TextoGastos("Concepto", concepto, 120, alConcepto, "Supermercado, gasolina, cena…", no?.motivo?.takeIf { no.campo == "concept" }) { acaba() }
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
                EligeGastos("Tipo", listOf(false to "Gasto", true to "Ingreso"), ingreso) { ingreso = it }
                EligeDiaGastos("Día", dia, hoy, listOf(hoy, hoy.minusDays(1)), LocalDate.of(2000, 1, 1)..hoy) { dia = it }
                EligeGastos("Categoría", conAutomatica(hay.categorias, categoria, nombre), categoria) { categoria = it }
                CuentaGastos(cuenta, hay.cuentas)
                TextoGastos("Nota", nota, 300) { acaba() }
            }
        }
        PieDeHoja {
            if (borra != null) Boton("Borrar", Modifier.weight(1f), Clase.PELIGRO) { sal(borra) }
            Boton("Guardar", Modifier.weight(anchoGuardar), Clase.PRINCIPAL) { acaba() }
        }
    }
}

/** Con la letra muy grande, «Borrar» no cabe en un tercio. */
private val anchoGuardar @Composable get() = if (letraGrande) 1f else 2f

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

    HojaDeGastos(if (s == null) "Nueva suscripción" else "Suscripción", cierra) { sal ->
        fun puesta(): GastosSuscripcion = (s ?: GastosSuscripcion("", "", 0, proximo = proximo)).copy(
            nombre = "${nombre.text}".trim(), centimos = centimosGastos(importe.text), cada = cada, proximo = proximo, aviso = aviso,
            categoriaId = categoria, categoria = suya, cuenta = "${cuenta.text}".trim().ifEmpty { null }, nota = "${nota.text}".trim().ifEmpty { null },
        )
        fun acaba() {
            val x = puesta()
            when {
                x.nombre.isEmpty() -> alNombre.requestFocus()
                x.centimos == 0L -> alImporte.requestFocus()
                else -> sal { guarda(x) }
            }
        }
        if (s == null) SacaElTeclado(alNombre)
        DentroDeGastos {
            if (no != null && no.campo !in setOf("amount_cents", "name")) Nota(no.motivo, mal = true)
            TextoGastos("Nombre", nombre, 60, alNombre, "El gimnasio, el seguro, una plataforma…", no?.motivo?.takeIf { no.campo == "name" }) { alImporte.requestFocus() }
            ImporteGastos(importe, alImporte, no?.motivo?.takeIf { no.campo == "amount_cents" }, "Importe de cada cobro")
            // Con algo cambiado, primero se guarda: registrarlo no se lo lleva por delante.
            if (cobra != null && puesta() == s) Boton("Registrar el cobro ${if (proximo <= "$hoy") "que toca" else "ya"}", Modifier.fillMaxWidth()) { sal(cobra) }
            EligeGastos("Cada cuánto", GASTOS_CADA.keys.map { it to cadaGastos(it) }, cada) { cada = it }
            EligeDiaGastos("Próximo cobro", proximo, hoy, emptyList(), LocalDate.of(2000, 1, 1)..hoy.plusYears(3)) { proximo = it }
            EligeGastos("Avisar", (listOf(-1, 0, 1, 3, 7) + aviso).distinct().sorted().map { it to avisoGastos(it) }, aviso) { aviso = it }
            EligeGastos("Categoría", conAutomatica(hay.categorias, categoria, suya, "Suscripciones"), categoria) { categoria = it }
            CuentaGastos(cuenta, hay.cuentas)
            TextoGastos("Nota", nota, 300) { acaba() }
        }
        PieDeHoja {
            if (borra != null) Boton("Borrar", Modifier.weight(1f), Clase.PELIGRO) { sal(borra) }
            Boton("Guardar", Modifier.weight(anchoGuardar), Clase.PRINCIPAL) { acaba() }
        }
    }
}

/** Sin elegir ninguna la pone el servidor; en una suscripción, la suya, que ya sale en la lista. */
private fun conAutomatica(todas: List<GastosCategoria>, elegida: String?, nombre: String?, deSerie: String = "Automática"): List<Pair<String?, String>> {
    val suyas = todas.filter { it.nombre != deSerie || it.id == elegida }.map { it.id to it.nombre }
    val sinCargar = if (elegida != null && nombre != null && suyas.none { it.first == elegida }) listOf(elegida to nombre) else emptyList()
    return listOf(null to deSerie).filter { deSerie == "Automática" || suyas.none { it.second == deSerie } } + sinCargar + suyas
}

private fun diaGastos(dia: String, hoy: LocalDate) = runCatching { diaCercano(LocalDate.parse(dia), hoy) }.getOrDefault(dia)

/**
 * Como [Hoja], pero lo de abajo no se va con el teclado abierto: guardar está siempre a mano.
 * [dentro] recibe con qué se acaba, que solo vale una vez: dos toques no apuntan dos gastos.
 */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
private fun HojaDeGastos(titulo: String, cierra: () -> Unit, dentro: @Composable ColumnScope.((() -> Unit) -> Unit) -> Unit) {
    val hoja = rememberModalBottomSheetState(skipPartiallyExpanded = true)
    val ambito = rememberCoroutineScope()
    var acabada by rememberSaveable { mutableStateOf(false) }
    // Se giró mientras se iba, ya guardada: abierta otra vez, se guardaría dos.
    val yaEstaba = remember { acabada }
    LaunchedEffect(Unit) { if (yaEstaba) cierra() }
    if (yaEstaba) return
    ModalBottomSheet(cierra, Modifier.statusBarsPadding(), hoja, containerColor = color.card, contentColor = color.ink) {
        Column(Modifier.imePadding().padding(horizontal = Medida.s3).padding(bottom = Medida.s2)) {
            Text(titulo, Modifier.padding(bottom = Medida.s2).semantics { heading() }, style = Estilo.seccion, color = color.ink)
            dentro { que ->
                if (!acabada) {
                    acabada = true
                    que()
                    ambito.launch { hoja.hide() }.invokeOnCompletion { cierra() }
                }
            }
        }
    }
}

@Composable
private fun ColumnScope.DentroDeGastos(dentro: @Composable () -> Unit) =
    Column(Modifier.weight(1f, fill = false).verticalScroll(rememberScrollState()), Arrangement.spacedBy(Medida.s3)) { dentro() }

@Composable
private fun PieDeHoja(dentro: @Composable RowScope.() -> Unit) =
    Row(Modifier.fillMaxWidth().padding(top = Medida.s2), Arrangement.spacedBy(10.dp), content = dentro)

/** En cuanto la ventana de la hoja puede sacarlo. */
@Composable
fun SacaElTeclado(foco: FocusRequester) {
    val ventana = LocalWindowInfo.current
    val teclado = LocalSoftwareKeyboardController.current
    var sacado by rememberSaveable { mutableStateOf(false) }
    LaunchedEffect(Unit) {
        if (sacado) return@LaunchedEffect
        snapshotFlow { ventana.isWindowFocused }.first { it }
        foco.requestFocus()
        teclado?.show()
        sacado = true
    }
}

private val cifraGrande = Estilo.titulo.copy(fontSize = 40.sp, textAlign = TextAlign.End)

/** Lo que manda en la hoja: grande y pegado a su €, como en una caja. */
@Composable
private fun ImporteGastos(texto: TextFieldState, foco: FocusRequester, mal: String?, nombre: String = "Importe") {
    EscribeGastos(
        nombre, texto, foco, "0", mal, cifraGrande, { if (!importeGastosVale(asCharSequence())) revertAllChanges() },
        KeyboardOptions(keyboardType = KeyboardType.Decimal, imeAction = ImeAction.Next), null, sufijo = "€",
    )
}

@Composable
private fun TextoGastos(nombre: String, texto: TextFieldState, tope: Int, foco: FocusRequester? = null, ejemplo: String = "", mal: String? = null, alIntro: () -> Unit) = EscribeGastos(
    nombre, texto, foco, ejemplo, mal, Estilo.texto, InputTransformation.maxLength(tope),
    KeyboardOptions(capitalization = KeyboardCapitalization.Sentences, imeAction = ImeAction.Done), { alIntro() },
)

@Composable
private fun EscribeGastos(
    nombre: String, texto: TextFieldState, foco: FocusRequester?, ejemplo: String, mal: String?, estilo: TextStyle,
    vale: InputTransformation, teclado: KeyboardOptions, alIntro: KeyboardActionHandler?, sufijo: String? = null,
) {
    var dentro by remember { mutableStateOf(false) }
    val forma = RoundedCornerShape(Medida.rS)
    Column(verticalArrangement = Arrangement.spacedBy(Medida.s1)) {
        Text(nombre, Modifier.clearAndSetSemantics {}, style = Estilo.boton, color = color.ink2)
        BasicTextField(
            texto,
            Modifier.fillMaxWidth().then(if (foco != null) Modifier.focusRequester(foco) else Modifier).onFocusChanged { dentro = it.isFocused }
                .semantics { contentDescription = if (sufijo != null) "$nombre, en euros" else nombre },
            inputTransformation = vale, lineLimits = TextFieldLineLimits.SingleLine, textStyle = estilo.copy(color = color.ink), cursorBrush = SolidColor(aspecto.accent),
            keyboardOptions = teclado, onKeyboardAction = alIntro,
            decorator = { campo ->
                Row(
                    Modifier.fillMaxWidth().heightIn(min = 52.dp).background(color.paper, forma)
                        .border(if (dentro) 2.dp else 1.dp, if (mal != null) color.danger else if (dentro) aspecto.accent else color.field, forma).padding(horizontal = 14.dp, vertical = 10.dp),
                    Arrangement.spacedBy(8.dp), Alignment.CenterVertically,
                ) {
                    Box(Modifier.weight(1f), if (sufijo != null) Alignment.CenterEnd else Alignment.CenterStart) {
                        if (texto.text.isEmpty()) Text(ejemplo, Modifier.clearAndSetSemantics {}, style = estilo, color = color.muted)
                        campo()
                    }
                    if (sufijo != null) Text(sufijo, Modifier.clearAndSetSemantics {}, style = estilo, color = color.muted)
                }
            },
        )
        if (mal != null) Text(mal, style = Estilo.menor, color = color.danger)
    }
}

/** Lo plegado, con lo que hay puesto. */
@Composable
private fun MasGastos(puesto: String, abre: () -> Unit) {
    Row(
        Modifier.fillMaxWidth().clip(RoundedCornerShape(Medida.rS)).clickable(role = Role.Button, onClickLabel = "Cambiar", onClick = abre).heightIn(min = Medida.tap),
        Arrangement.spacedBy(8.dp), Alignment.CenterVertically,
    ) {
        Text(puesto, Modifier.weight(1f), style = Estilo.cuerpo, color = color.ink2)
        Icon(Iconos.abre, null, Modifier.size(20.dp * crece), color.muted)
    }
}

@Composable
private fun <T> EligeGastos(titulo: String, opciones: List<Pair<T, String>>, elegida: T, elige: (T) -> Unit) = Column {
    Text(titulo, style = Estilo.boton, color = color.ink2)
    FlowRow(Modifier.selectableGroup(), Arrangement.spacedBy(7.dp)) {
        opciones.forEach { (x, nombre) -> Pildora(nombre, x == elegida, papel = Role.RadioButton) { elige(x) } }
    }
}

@Composable
private fun CuentaGastos(cuenta: TextFieldState, usadas: List<String>) = Column {
    Campo("Cuenta o medio de pago", cuenta, 40, "Tarjeta, efectivo…")
    if (usadas.isNotEmpty()) FlowRow(horizontalArrangement = Arrangement.spacedBy(7.dp)) {
        usadas.forEach { c -> Pildora(c, "${cuenta.text}" == c, papel = Role.RadioButton) { cuenta.setTextAndPlaceCursorAtEnd(c) } }
    }
}

/** [cerca]: los que están a un toque; los demás, en el calendario. */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
private fun EligeDiaGastos(titulo: String, dia: String, hoy: LocalDate, cerca: List<LocalDate>, vale: ClosedRange<LocalDate>, elige: (String) -> Unit) {
    var abierto by rememberSaveable { mutableStateOf(false) }
    val suyo = runCatching { LocalDate.parse(dia) }.getOrDefault(hoy)
    Column {
        Text(titulo, style = Estilo.boton, color = color.ink2)
        FlowRow(horizontalArrangement = Arrangement.spacedBy(7.dp)) {
            cerca.forEach { d -> Pildora(diaCercano(d, hoy), d == suyo, papel = Role.RadioButton) { elige("$d") } }
            if (suyo in cerca) Pildora("Otro día", null) { abierto = true }
            else Box(Modifier.semantics { stateDescription = "Toca para cambiarlo" }) { Pildora(fechaGastos(suyo, hoy), true, papel = Role.Button) { abierto = true } }
        }
    }
    if (!abierto) return
    val calendario = rememberDatePickerState(
        // Uno de fuera (el reloj del móvil va por detrás en Nochevieja) lo haría fallar.
        suyo.coerceIn(vale.start, vale.endInclusive).toEpochDay() * UN_DIA, yearRange = vale.start.year..vale.endInclusive.year,
        selectableDates = remember(vale) {
            object : SelectableDates {
                override fun isSelectableDate(utcTimeMillis: Long) = LocalDate.ofEpochDay(Math.floorDiv(utcTimeMillis, UN_DIA)) in vale
            }
        },
    )
    DatePickerDialog(
        onDismissRequest = { abierto = false },
        confirmButton = {
            Boton("Poner", Modifier.padding(end = 12.dp, bottom = 12.dp), Clase.PRINCIPAL) {
                calendario.selectedDateMillis?.let { elige("${LocalDate.ofEpochDay(Math.floorDiv(it, UN_DIA))}") }
                abierto = false
            }
        },
        dismissButton = { Boton("Cancelar", Modifier.padding(bottom = 12.dp)) { abierto = false } },
    ) { DatePicker(calendario, Modifier.verticalScroll(rememberScrollState())) }
}

private const val UN_DIA = 86_400_000L
