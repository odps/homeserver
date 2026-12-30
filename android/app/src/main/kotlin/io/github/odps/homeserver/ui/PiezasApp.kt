package io.github.odps.homeserver.ui

import android.net.ConnectivityManager
import android.net.Network
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.statusBarsPadding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyItemScope
import androidx.compose.foundation.lazy.LazyListState
import androidx.compose.foundation.lazy.grid.LazyGridState
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.text.input.InputTransformation
import androidx.compose.foundation.text.input.TextFieldLineLimits
import androidx.compose.foundation.text.input.TextFieldState
import androidx.compose.foundation.text.input.maxLength
import androidx.compose.foundation.text.input.rememberTextFieldState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.ModalBottomSheet
import androidx.compose.material3.Text
import androidx.compose.material3.rememberModalBottomSheetState
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.produceState
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.runtime.staticCompositionLocalOf
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.focus.onFocusChanged
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.layout.onSizeChanged
import androidx.compose.ui.semantics.clearAndSetSemantics
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.unit.dp
import androidx.core.content.getSystemService
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.compose.LocalLifecycleOwner
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import androidx.lifecycle.repeatOnLifecycle
import io.github.odps.homeserver.nucleo.Estado
import io.github.odps.homeserver.nucleo.Fallo
import io.github.odps.homeserver.nucleo.AppConCola
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch

// Lo que tienen en común las pantallas de las apps; lo más pequeño, en Piezas.kt.

/** Lo de arriba de una app. [enLaWeb]: qué más se hace allí; con [aLaWeb], sale en el menú. */
@Composable
fun AltoApp(titulo: String, estado: String, vuelve: () -> Unit, enLaWeb: String = "Todo lo demás", aLaWeb: (() -> Unit)? = null) {
    var menu by remember { mutableStateOf(false) }
    Row(Modifier.fillMaxWidth().heightIn(min = 64.dp).padding(horizontal = 4.dp, vertical = 8.dp), verticalAlignment = Alignment.CenterVertically) {
        BotonIcono(Iconos.vuelve, "Volver al inicio", onClick = vuelve)
        Column(Modifier.weight(1f).padding(horizontal = 4.dp)) {
            Text(titulo, Modifier.semantics { heading() }, style = Estilo.seccion, color = color.ink)
            if (estado.isNotEmpty()) Text(estado, style = Estilo.menor, color = color.muted)
        }
        if (aLaWeb != null) Box {
            BotonIcono(Iconos.puntos, "Más opciones") { menu = true }
            DropdownMenu(menu, { menu = false }, shape = RoundedCornerShape(Medida.r), containerColor = color.card) {
                DropdownMenuItem(
                    text = {
                        Column(Modifier.padding(vertical = 8.dp)) {
                            Text("Abrir en la web", style = Estilo.fila, color = color.ink)
                            Text(enLaWeb, style = Estilo.menor, color = color.muted)
                        }
                    },
                    onClick = {
                        menu = false
                        aLaWeb()
                    },
                )
            }
        }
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
fun ServidorAnterior(app: String, web: Web) = Vacio("Aquí todavía no", Fallo.ServidorAnterior.texto, boton = "Abrir en la web") { web.abre(app = app) }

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

/** Algo que el servidor no ha querido, con su [motivo]. [cambia]: abre su hoja. */
@Composable
fun NoQuerida(texto: String, motivo: String, otraVez: () -> Unit, descarta: () -> Unit, modifier: Modifier = Modifier, cambia: (() -> Unit)? = null) {
    Row(modifier.fillMaxWidth().padding(vertical = 10.dp)) {
        Column(Modifier.weight(1f), Arrangement.spacedBy(3.dp)) {
            Text(texto, style = Estilo.fila.copy(fontWeight = FontWeight.Medium), color = color.ink)
            Text(motivo, style = Estilo.menor, color = color.danger)
            Botones {
                Boton("Otra vez", onClick = otraVez)
                Boton("Descartar", onClick = descarta)
            }
        }
        if (cambia != null) BotonIcono(Iconos.puntos, "Cambiar $texto", tinta = color.muted, onClick = cambia)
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
    LaunchedEffect(cuantas) {
        val mas = cuantas > antes
        antes = cuantas
        if (!mas) return@LaunchedEffect
        delay(200) // a que la fila esté: entra por encima, y la lista se queda en la que era la primera
        // Lo nuevo son una cabecera y sus filas: si justo debajo está lo que se ve, se estaba arriba del todo.
        if (porDonde() <= cuantas + 1) arriba()
        else voz.di("Hay un cambio que no se ha podido guardar.", "Ver", { ambito.launch { arriba() } })
    }
}

/** El título de una sección de la lista. */
@Composable
fun Cabecera(titulo: String, modifier: Modifier = Modifier, cuantas: Int = 0, de: String = "") {
    Column(modifier.padding(top = 22.dp).semantics(mergeDescendants = true) { heading() }) {
        Row(Modifier.fillMaxWidth().padding(bottom = Medida.s1), Arrangement.spacedBy(12.dp), Alignment.CenterVertically) {
            Etiqueta(titulo, Modifier.weight(1f))
            if (cuantas > 0) Text("$cuantas", Modifier.semantics { contentDescription = "$cuantas $de".trim() }, style = Estilo.cifra, color = color.muted)
        }
        Linea(tinta = color.rule)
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
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun Hoja(
    titulo: String, cierra: () -> Unit, guarda: () -> Unit, vale: Boolean, quita: (() -> Unit)? = null, siQuita: String = "Quitar", siGuarda: String = "Guardar",
    dentro: @Composable () -> Unit,
) {
    val hoja = rememberModalBottomSheetState(skipPartiallyExpanded = true)
    val ambito = rememberCoroutineScope()
    var bajando by remember { mutableStateOf(false) }
    fun baja(que: () -> Unit) {
        if (bajando) return // otro toque mientras se va lo haría dos veces
        bajando = true
        que()
        ambito.launch { hoja.hide() }.invokeOnCompletion { cierra() }
    }
    // Sin entrar en la barra de estado: una hoja casi tan alta como la pantalla se hacía sitio ahí y metía sus botones bajo la de gestos.
    ModalBottomSheet(cierra, Modifier.statusBarsPadding(), hoja, containerColor = color.card, contentColor = color.ink) {
        Column(
            Modifier.verticalScroll(rememberScrollState()).padding(horizontal = Medida.s3).padding(bottom = Medida.s3),
            Arrangement.spacedBy(Medida.s3),
        ) {
            Text(titulo, Modifier.semantics { heading() }, style = Estilo.seccion, color = color.ink)
            dentro()
            Boton(siGuarda, Modifier.fillMaxWidth(), Clase.PRINCIPAL, ocupado = !vale) { baja(guarda) }
            if (quita != null) Boton(siQuita, Modifier.fillMaxWidth(), Clase.PELIGRO) { baja(quita) }
        }
    }
}

/** [mal]: por qué no vale lo escrito. */
@Composable
fun Campo(
    nombre: String, texto: TextFieldState, tope: Int?, ejemplo: String = "", lineas: TextFieldLineLimits = TextFieldLineLimits.SingleLine,
    teclado: KeyboardType = KeyboardType.Unspecified, mal: String? = null,
) {
    var dentro by remember { mutableStateOf(false) }
    val forma = RoundedCornerShape(Medida.rS)
    Column(verticalArrangement = Arrangement.spacedBy(Medida.s1)) {
        Text(nombre, Modifier.clearAndSetSemantics {}, style = Estilo.boton, color = color.ink2)
        BasicTextField(
            texto, Modifier.fillMaxWidth().onFocusChanged { dentro = it.isFocused }.semantics { contentDescription = nombre },
            inputTransformation = tope?.let { InputTransformation.maxLength(it) }, lineLimits = lineas,
            textStyle = Estilo.texto.copy(color = color.ink), cursorBrush = SolidColor(aspecto.accent),
            keyboardOptions = KeyboardOptions(keyboardType = teclado, imeAction = if (lineas == TextFieldLineLimits.SingleLine) ImeAction.Next else ImeAction.Default),
            decorator = { campo ->
                Box(
                    Modifier.fillMaxWidth().heightIn(min = 52.dp).background(color.paper, forma)
                        .border(if (dentro) 2.dp else 1.dp, if (mal != null) color.danger else if (dentro) aspecto.accent else color.field, forma).padding(horizontal = 14.dp, vertical = 12.dp),
                    Alignment.CenterStart,
                ) {
                    if (texto.text.isEmpty()) Text(ejemplo, Modifier.clearAndSetSemantics {}, style = Estilo.texto, color = color.muted)
                    campo()
                }
            },
        )
        if (mal != null) Text(mal, style = Estilo.menor, color = color.danger)
    }
}
