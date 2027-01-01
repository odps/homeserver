package io.github.odps.homeserver.ui

import android.net.ConnectivityManager
import android.net.Network
import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ColumnScope
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.ime
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.statusBarsPadding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyItemScope
import androidx.compose.foundation.lazy.LazyListState
import androidx.compose.foundation.lazy.grid.LazyGridState
import androidx.compose.foundation.relocation.BringIntoViewRequester
import androidx.compose.foundation.relocation.bringIntoViewRequester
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
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.BottomSheetDefaults
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.Icon
import androidx.compose.material3.ModalBottomSheet
import androidx.compose.material3.Text
import androidx.compose.material3.rememberModalBottomSheetState
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.derivedStateOf
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.produceState
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.runtime.snapshotFlow
import androidx.compose.runtime.snapshots.Snapshot
import androidx.compose.runtime.staticCompositionLocalOf
import androidx.compose.runtime.withFrameNanos
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.rotate
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.focus.focusRequester
import androidx.compose.ui.focus.onFocusChanged
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Rect
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.layout.LayoutCoordinates
import androidx.compose.ui.layout.onSizeChanged
import androidx.compose.ui.node.ModifierNodeElement
import androidx.compose.ui.node.requireDensity
import androidx.compose.ui.node.requireLayoutCoordinates
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.LocalSoftwareKeyboardController
import androidx.compose.ui.platform.LocalWindowInfo
import androidx.compose.ui.relocation.BringIntoViewModifierNode
import androidx.compose.ui.relocation.bringIntoView
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.clearAndSetSemantics
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.error
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.role
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.stateDescription
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.input.KeyboardCapitalization
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.core.content.getSystemService
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.compose.LocalLifecycleOwner
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import androidx.lifecycle.repeatOnLifecycle
import io.github.odps.homeserver.nucleo.AppConCola
import io.github.odps.homeserver.nucleo.Estado
import io.github.odps.homeserver.nucleo.Fallo
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.collectLatest
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.launch

// Lo que tienen en común las pantallas de las apps; lo más pequeño, en Piezas.kt.

/** Lo de arriba de una app. [enLaWeb]: qué más se hace allí; con [aLaWeb], sale en el menú. */
@Composable
fun AltoApp(titulo: String, estado: String, vuelve: () -> Unit, enLaWeb: String = "Todo lo demás", aLaWeb: (() -> Unit)? = null) {
    val juntos = bajo && !letraGrande // en una fila, y queda sitio para lo que se ha venido a ver
    Row(Modifier.fillMaxWidth().heightIn(min = if (bajo) Medida.tap else 64.dp).padding(horizontal = 4.dp, vertical = if (bajo) 0.dp else 8.dp), verticalAlignment = Alignment.CenterVertically) {
        BotonIcono(Iconos.vuelve, "Volver", onClick = vuelve)
        if (juntos) Row(Modifier.weight(1f).padding(horizontal = 4.dp), Arrangement.spacedBy(12.dp)) {
            Text(titulo, Modifier.weight(1f, fill = false).alignByBaseline().semantics { heading() }, style = Estilo.seccion, color = color.ink, maxLines = 1, overflow = TextOverflow.Ellipsis)
            if (estado.isNotEmpty()) Text(estado, Modifier.alignByBaseline(), style = Estilo.menor, color = color.muted, maxLines = 1)
        } else Column(Modifier.weight(1f).padding(horizontal = 4.dp)) {
            Text(titulo, Modifier.semantics { heading() }, style = Estilo.seccion, color = color.ink)
            if (estado.isNotEmpty()) Text(estado, style = Estilo.menor, color = color.muted)
        }
        if (aLaWeb != null) MenuALaWeb(enLaWeb, aLaWeb)
    }
}

/** El «⋯» de lo que se hace en la web: [que]. */
@Composable
fun MenuALaWeb(que: String, aLaWeb: () -> Unit) = Box {
    var menu by remember { mutableStateOf(false) }
    BotonIcono(Iconos.puntos, "Más opciones") { menu = true }
    DropdownMenu(menu, { menu = false }, shape = RoundedCornerShape(Medida.r), containerColor = color.card) {
        DropdownMenuItem(
            text = {
                Column(Modifier.padding(vertical = 8.dp)) {
                    Text("Abrir en la web", style = Estilo.fila, color = color.ink)
                    Text(que, style = Estilo.menor, color = color.muted)
                }
            },
            onClick = {
                menu = false
                aLaWeb()
            },
        )
    }
}

/** Lo de arriba de lo que cuelga de una app: una ficha, un documento. [vuelveA]: lo que dice TalkBack. */
@Composable
fun AltoFicha(titulo: String, estado: String, vuelve: () -> Unit, vuelveA: String = "Volver", alFinal: @Composable () -> Unit = {}) {
    Row(Modifier.fillMaxWidth().heightIn(min = if (bajo) Medida.tap else 64.dp).padding(horizontal = 4.dp, vertical = if (bajo) 0.dp else 8.dp), verticalAlignment = Alignment.CenterVertically) {
        BotonIcono(Iconos.vuelve, vuelveA, onClick = vuelve)
        Column(Modifier.weight(1f).padding(horizontal = 4.dp)) {
            Text(titulo, Modifier.semantics { heading() }, style = Estilo.titular, color = color.ink, maxLines = 2, overflow = TextOverflow.Ellipsis)
            if (estado.isNotEmpty()) Text(estado, style = Estilo.menor, color = color.muted)
        }
        alFinal()
    }
}

/** Lo que se dice en [AltoApp] de cómo va: lo que espera de esta app o, si se ve lo de antes, por qué. null: todo bien. */
@Composable
fun comoVa(app: AppConCola, e: Estado<*>): String? = comoVa(app.cambios.collectAsStateWithLifecycle().value, e)

@Composable
fun comoVa(cambios: Int, e: Estado<*>): String? {
    // Con red salen en nada: solo se cuentan si se quedan.
    val esperan by produceState(false, cambios > 0) {
        value = false
        if (cambios > 0) {
            delay(1_500)
            value = true
        }
    }
    return if (esperan && cambios > 0) cambiosPorMandar(cambios) else e.fallo?.takeIf { e.de != null }?.texto?.substringBefore(". ")?.trimEnd('.')
}

fun cambiosPorMandar(n: Int) = if (n == 1) "1 cambio por mandar" else "$n cambios por mandar"

/** Con [Fallo.ServidorAnterior] y nada guardado. */
@Composable
fun ServidorAnterior(app: String, web: Web) = Vacio("Aquí todavía no", texto = Fallo.ServidorAnterior.texto, boton = "Abrir en la web") { web.abre(app = app) }

/**
 * Lo que ocupa abajo lo que una pantalla tiene fijo: lo que se dice al pie sale encima. Lo lee [Raiz]. Por
 * dueño: entre dos pantallas están las dos un momento, y la que se va no borra lo de la otra.
 */
val LocalAltoPie = staticCompositionLocalOf<MutableMap<Any, Int>> { error("fuera de Raiz") }

/** Para el botón que una pantalla tiene siempre abajo, con lo que lo rodea. */
@Composable
fun Modifier.alPie(): Modifier {
    val pie = LocalAltoPie.current
    val yo = remember { Any() }
    DisposableEffect(pie) { onDispose { pie -= yo } }
    return onSizeChanged { pie[yo] = it.height }
}

/** El botón de una pantalla, fijo abajo: su gesto o, con [Clase.PRINCIPAL], guardar. */
@Composable
fun BotonAlPie(texto: String, modifier: Modifier = Modifier, clase: Clase = Clase.ACENTO, ocupado: Boolean = false, onClick: () -> Unit) = Column(modifier.alPie()) {
    Linea()
    Boton(texto, Modifier.fillMaxWidth().padding(horizontal = Medida.s3, vertical = Medida.s2), clase, ocupado, onClick)
}

/** Con el teclado abierto: el sitio de lo que está fijo abajo es para la lista. */
val escribiendo: Boolean
    @Composable get() {
        val teclado = WindowInsets.ime
        val densidad = LocalDensity.current
        return remember(teclado, densidad) { derivedStateOf { teclado.getBottom(densidad) > 0 } }.value
    }

/** Quien necesita todo el ancho ahora mismo. Lo lee [Raiz]. */
val LocalTodoElAncho = staticCompositionLocalOf<MutableMap<Any, Unit>> { error("fuera de Raiz") }

/** Para lo que se mira y no se lee, como un PDF o una foto: que no se quede en [Medida.ancho]. */
@Composable
fun TodoElAncho() {
    val quienes = LocalTodoElAncho.current
    DisposableEffect(quienes) {
        val yo = Any()
        quienes[yo] = Unit
        onDispose { quienes -= yo }
    }
}

/** Algo que el servidor no ha querido, con su [motivo]. [cambia]: abre su hoja. */
@Composable
fun NoQuerida(texto: String, motivo: String, otraVez: () -> Unit, descarta: () -> Unit, modifier: Modifier = Modifier, cambia: (() -> Unit)? = null) {
    Row(modifier.fillMaxWidth()) {
        NoQuerida(texto, motivo, Modifier.weight(1f)) {
            Botones {
                Boton("Otra vez", onClick = otraVez)
                Boton("Descartar", onClick = descarta)
            }
        }
        if (cambia != null) BotonIcono(Iconos.puntos, "Cambiar $texto", Modifier.padding(top = 10.dp), color.muted, onClick = cambia)
    }
}

/** La que no se arregla repitiéndola: [salidas] dice qué se puede hacer. */
@Composable
fun NoQuerida(texto: String, motivo: String, modifier: Modifier = Modifier, salidas: @Composable ColumnScope.() -> Unit) {
    Column(modifier.fillMaxWidth().padding(vertical = 10.dp), Arrangement.spacedBy(3.dp)) {
        Text(texto, style = Estilo.fila.copy(fontWeight = FontWeight.Medium), color = color.ink)
        Text(motivo, style = Estilo.menor, color = color.danger)
        salidas()
    }
}

/** Lo que no ha querido el servidor sale arriba del todo, y lo cambiado vuelve a como estaba: a quien esté más abajo hay que decírselo. */
@Composable
fun DiceLoNoQuerido(cuantas: Int, lista: LazyListState) = DiceLoNoQuerido(cuantas, { lista.firstVisibleItemIndex }) { lista.animateScrollToItem(0) }

@Composable
fun DiceLoNoQuerido(cuantas: Int, lista: LazyGridState) = DiceLoNoQuerido(cuantas, { lista.firstVisibleItemIndex }) { lista.animateScrollToItem(0) }

@Composable
private fun DiceLoNoQuerido(cuantas: Int, porDonde: () -> Int, arriba: suspend () -> Unit) {
    val voz = LocalVoz.current
    val ambito = rememberCoroutineScope()
    var antes by remember { mutableIntStateOf(cuantas) }
    // Al componer aún no se ha colocado lo nuevo: es por dónde iba.
    val iba = remember(cuantas) { Snapshot.withoutReadObservation(porDonde) }
    LaunchedEffect(cuantas) {
        val mas = cuantas > antes
        antes = cuantas
        if (!mas) return@LaunchedEffect
        delay(200) // a que la fila esté: entra por encima, y la lista se queda en la que era la primera
        // Lo nuevo son una cabecera y sus filas, y a veces lo deshecho, que vuelve a su sitio: si justo debajo está lo que se ve, se estaba arriba del todo.
        if (iba <= 1 || porDonde() <= cuantas + 1) arriba()
        else voz.di("Hay un cambio que no se ha podido guardar.", "Ver", { ambito.launch { arriba() } })
    }
}

/** El título de una sección de la lista. */
@Composable
fun Cabecera(titulo: String, modifier: Modifier = Modifier, cuantas: Int = 0, de: String = "", tinta: Color = color.ink) {
    Column(modifier.padding(top = 22.dp).semantics(mergeDescendants = true) { heading() }) {
        Row(Modifier.fillMaxWidth().padding(bottom = Medida.s1), Arrangement.spacedBy(12.dp), Alignment.CenterVertically) {
            Text(titulo, Modifier.weight(1f), style = Estilo.titular, color = tinta)
            if (cuantas > 0) Text("$cuantas", Modifier.semantics { contentDescription = "$cuantas $de".trim() }, style = Estilo.cifra, color = color.muted)
        }
        Linea(tinta = color.rule)
    }
}

/** Lo que está guardado bajo una línea hasta que se pide. */
@Composable
fun Plegable(texto: String, abierto: Boolean, modifier: Modifier = Modifier, cambia: () -> Unit) {
    Row(
        modifier.fillMaxWidth().clip(RoundedCornerShape(Medida.rS)).clickable(role = Role.Button, onClick = cambia).semantics { stateDescription = if (abierto) "Abierto" else "Plegado" }
            .heightIn(min = Medida.tap).padding(vertical = 8.dp),
        Arrangement.spacedBy(Medida.s2), Alignment.CenterVertically,
    ) {
        Text(texto, Modifier.weight(1f), style = Estilo.cuerpo, color = color.ink2)
        val giro by animateFloatAsState(if (abierto) 180f else 0f, corto(), label = "giro")
        Icon(Iconos.abre, null, Modifier.size(20.dp * crece).rotate(giro), color.muted)
    }
}

/** Además de al volver a la pantalla, que ya lo hace [mira]. */
@Composable
fun AlVolverLaRed(haz: suspend () -> Unit) {
    val redes = LocalContext.current.getSystemService<ConnectivityManager>()
    val quien = LocalLifecycleOwner.current
    LaunchedEffect(quien) {
        quien.repeatOnLifecycle(Lifecycle.State.STARTED) {
            val hay = Channel<Unit>(Channel.CONFLATED)
            val vuelve = object : ConnectivityManager.NetworkCallback() {
                override fun onAvailable(network: Network) {
                    hay.trySend(Unit)
                }
            }
            redes?.registerDefaultNetworkCallback(vuelve)
            try {
                for (x in hay) haz()
            } finally {
                redes?.unregisterNetworkCallback(vuelve)
            }
        }
    }
}

/** Las filas de una LazyColumn, al cambiar de sitio. */
fun Modifier.seMueve(en: LazyItemScope) = with(en) { animateItem(fadeInSpec = corto(), placementSpec = corto(260), fadeOutSpec = corto(120)) }

/**
 * Desde abajo, para poner o cambiar algo. Los campos, fuera de ella, con rememberTextFieldState: es otra
 * ventana, y así sobreviven a girar.
 *
 * [guarda], entre llaves, `{ pon() }`, y no `::pon`: dos referencias a la misma función son iguales
 * aunque lo que miran haya cambiado, y Compose se quedaría con la primera, con los campos vacíos.
 */
@Composable
fun Hoja(
    titulo: String, cierra: () -> Unit, guarda: () -> Unit, vale: Boolean, quita: (() -> Unit)? = null, siQuita: String = "Quitar", siGuarda: String = "Guardar",
    dentro: @Composable () -> Unit,
) = HojaQueSale(titulo, cierra, siGuarda, vale, { sal -> sal(guarda) }) { sal ->
    dentro()
    if (quita != null) Borrar(siQuita) { sal(quita) }
}

/**
 * La de debajo de [Hoja], para la que mira al guardar si está todo. Guardar no se va con lo que se desplaza, tampoco
 * con el teclado abierto: abajo o, con el móvil tumbado, arriba con el título, que debajo no quedaba sitio para el campo.
 * [guarda] y [dentro] reciben con qué se acaba, que solo vale una vez: dos toques no apuntan dos gastos.
 */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun HojaQueSale(titulo: String, cierra: () -> Unit, siGuarda: String, vale: Boolean = true, guarda: ((() -> Unit) -> Unit) -> Unit, dentro: @Composable ((() -> Unit) -> Unit) -> Unit) {
    val hoja = rememberModalBottomSheetState(skipPartiallyExpanded = true)
    val ambito = rememberCoroutineScope()
    var acabada by rememberSaveable { mutableStateOf(false) }
    // Se giró mientras se iba, ya guardada: abierta otra vez, se guardaría dos.
    val yaEstaba = remember { acabada }
    LaunchedEffect(Unit) { if (yaEstaba) cierra() }
    if (yaEstaba) return
    fun sal(que: () -> Unit) {
        if (acabada) return
        acabada = true
        que()
        ambito.launch { hoja.hide() }.invokeOnCompletion { cierra() }
    }
    val tumbado = bajo
    // Sin entrar en la barra de estado: una hoja casi tan alta como la pantalla se hacía sitio ahí y metía sus botones bajo la de gestos.
    ModalBottomSheet(
        cierra, Modifier.statusBarsPadding(), hoja, containerColor = color.card, contentColor = color.ink,
        dragHandle = if (tumbado) null else ({ BottomSheetDefaults.DragHandle() }),
    ) {
        val boton = @Composable { m: Modifier -> Boton(siGuarda, m, Clase.PRINCIPAL, ocupado = !vale) { guarda(::sal) } }
        Column(Modifier.imePadding().padding(horizontal = Medida.s3).padding(bottom = if (tumbado) 0.dp else Medida.s2)) {
            Row(Modifier.fillMaxWidth().padding(top = if (tumbado) Medida.s1 else 0.dp), Arrangement.spacedBy(12.dp), Alignment.CenterVertically) {
                Text(
                    titulo, Modifier.weight(1f).semantics { heading() }, style = Estilo.seccion, color = color.ink,
                    maxLines = if (tumbado) 1 else Int.MAX_VALUE, overflow = TextOverflow.Ellipsis,
                )
                if (tumbado) boton(Modifier)
            }
            Column(
                Modifier.weight(1f, fill = false).verticalScroll(rememberScrollState()).then(ConMargenAlVerse).padding(vertical = Medida.s2),
                Arrangement.spacedBy(if (tumbado) Medida.s2 else Medida.s3),
            ) { dentro(::sal) }
            if (!tumbado) boton(Modifier.fillMaxWidth().padding(top = Medida.s1))
        }
    }
}

/** Dentro de algo que se desplaza: al escribir se trae a la vista solo el cursor, y con el teclado al borde el campo quedaba cortado. */
private object ConMargenAlVerse : ModifierNodeElement<MargenAlVerse>() {
    override fun create() = MargenAlVerse()
    override fun update(node: MargenAlVerse) = Unit
    override fun hashCode() = 0
    override fun equals(other: Any?) = other === this
}

private class MargenAlVerse : Modifier.Node(), BringIntoViewModifierNode {
    override suspend fun bringIntoView(childCoordinates: LayoutCoordinates, boundsProvider: () -> Rect?) = bringIntoView {
        boundsProvider()?.translate(requireLayoutCoordinates().localPositionOf(childCoordinates, Offset.Zero))?.let { it.copy(bottom = it.bottom + with(requireDensity()) { 20.dp.toPx() }) }
    }
}

/**
 * Una línea y su «+»: una tarea, un enlace, algo que comprar. El «+» va sin relleno, que lo lleva el gesto de la app;
 * sin nada escrito, lleva a escribirlo. [pon]: también con el «intro».
 */
@Composable
fun CajaConMas(
    texto: TextFieldState, foco: FocusRequester, pista: String, anade: String, modifier: Modifier = Modifier, nombre: String = pista,
    mayusculas: KeyboardCapitalization = KeyboardCapitalization.Sentences, ocupado: Boolean = false, pon: () -> Unit,
) = Row(modifier, Arrangement.spacedBy(Medida.s2), Alignment.Bottom) {
    Caja(texto, foco, pista, Modifier.weight(1f).heightIn(min = ALTO_CAJA), nombre = nombre, mayusculas = mayusculas, alIntro = pon)
    val nada = texto.text.isBlank()
    val forma = RoundedCornerShape(12.dp)
    val tinta = if (nada || ocupado) color.muted else aspecto.accent
    Box(
        Modifier.size(ALTO_CAJA).clip(forma).background(color.card).border(1.dp, if (nada || ocupado) color.field else tinta, forma)
            .clickable(enabled = !ocupado, role = Role.Button) { if (nada) foco.requestFocus() else pon() }.semantics { contentDescription = anade },
        Alignment.Center,
    ) { Icon(Iconos.mas, null, Modifier.size(24.dp), tinta) }
}

private val ALTO_CAJA = 54.dp

/** Una de unas pocas, todas a la vista. */
@Composable
fun <T> Elige(titulo: String, opciones: List<Pair<T, String>>, elegida: T, elige: (T) -> Unit) = Column {
    Text(titulo, style = Estilo.boton, color = color.ink2)
    FlowRow(Modifier.selectableGroup(), Arrangement.spacedBy(7.dp)) {
        opciones.forEach { (x, nombre) -> Pildora(nombre, x == elegida, papel = Role.RadioButton) { elige(x) } }
    }
}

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

/**
 * [mal]: por qué no vale lo escrito, nombrando el campo («Falta el título»). Al guardar con algo mal, el foco va al
 * primero que falle, con su [foco]. [unidad]: detrás de lo escrito; entonces [dicho] es lo que lee TalkBack.
 */
@Composable
fun Campo(
    nombre: String, texto: TextFieldState, tope: Int?, ejemplo: String = "", lineas: TextFieldLineLimits = TextFieldLineLimits.SingleLine,
    teclado: KeyboardType = KeyboardType.Unspecified, mal: String? = null, foco: FocusRequester? = null,
    estilo: TextStyle = Estilo.texto, unidad: String? = null, dicho: String = nombre, filtro: InputTransformation? = tope?.let { InputTransformation.maxLength(it) },
    opciones: KeyboardOptions = KeyboardOptions(keyboardType = teclado, imeAction = if (lineas == TextFieldLineLimits.SingleLine) ImeAction.Next else ImeAction.Default),
    alIntro: (() -> Unit)? = null,
) {
    var dentro by remember { mutableStateOf(false) }
    val forma = RoundedCornerShape(Medida.rS)
    // Al salir el teclado, Compose solo trae a la vista la línea, y el campo quedaba cortado por abajo.
    val entero = remember { BringIntoViewRequester() }
    val alturaTeclado = WindowInsets.ime
    val densidad = LocalDensity.current
    if (dentro && lineas == TextFieldLineLimits.SingleLine) LaunchedEffect(alturaTeclado, densidad) {
        snapshotFlow { alturaTeclado.getBottom(densidad) }.collectLatest {
            repeat(6) { // la hoja tarda unos fotogramas en encogerse; si ya se ve, no hace nada
                withFrameNanos {}
                entero.bringIntoView()
            }
        }
    }
    Column(verticalArrangement = Arrangement.spacedBy(Medida.s1)) {
        Text(nombre, Modifier.clearAndSetSemantics {}, style = Estilo.boton, color = color.ink2)
        BasicTextField(
            texto,
            Modifier.fillMaxWidth().bringIntoViewRequester(entero).then(if (foco != null) Modifier.focusRequester(foco) else Modifier).onFocusChanged { dentro = it.isFocused }.semantics {
                contentDescription = dicho
                if (mal != null) error(mal)
            },
            inputTransformation = filtro, lineLimits = lineas,
            // El campo mide al menos diez letras: sin esto, una cifra corta quedaba lejos de su unidad.
            textStyle = estilo.copy(color = color.ink, textAlign = if (unidad != null) TextAlign.End else estilo.textAlign), cursorBrush = SolidColor(aspecto.accent),
            keyboardOptions = opciones, onKeyboardAction = alIntro?.let { haz -> KeyboardActionHandler { haz() } },
            decorator = { campo ->
                Row(
                    Modifier.fillMaxWidth().heightIn(min = 52.dp).background(color.paper, forma)
                        .border(if (dentro) 2.dp else 1.dp, if (mal != null) color.danger else if (dentro) aspecto.accent else color.field, forma).padding(horizontal = 14.dp, vertical = 12.dp),
                    Arrangement.spacedBy(8.dp), Alignment.CenterVertically,
                ) {
                    Box(Modifier.weight(1f), if (unidad != null) Alignment.CenterEnd else Alignment.CenterStart) {
                        if (texto.text.isEmpty()) Text(ejemplo, Modifier.clearAndSetSemantics {}, style = estilo, color = color.muted)
                        campo()
                    }
                    if (unidad != null) Text(unidad, Modifier.clearAndSetSemantics {}, style = estilo, color = color.muted)
                }
            },
        )
        // TalkBack ya lo dice con el campo.
        if (mal != null) Text(mal.mayuscula(), Modifier.clearAndSetSemantics {}, style = Estilo.menor.copy(fontWeight = FontWeight.SemiBold), color = color.danger)
    }
}
