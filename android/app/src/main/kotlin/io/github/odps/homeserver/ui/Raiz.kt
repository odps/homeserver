package io.github.odps.homeserver.ui

import android.content.Context
import androidx.compose.animation.Crossfade
import androidx.compose.animation.EnterTransition
import androidx.compose.animation.ExitTransition
import androidx.compose.animation.animateColorAsState
import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.slideInHorizontally
import androidx.compose.animation.slideOutHorizontally
import androidx.compose.foundation.background
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.WindowInsetsSides
import androidx.compose.foundation.layout.consumeWindowInsets
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.displayCutout
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.navigationBars
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.offset
import androidx.compose.foundation.layout.only
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.statusBarsPadding
import androidx.compose.foundation.layout.union
import androidx.compose.foundation.layout.windowInsetsPadding
import androidx.compose.foundation.selection.selectable
import androidx.compose.foundation.selection.selectableGroup
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.Icon
import androidx.compose.material3.Snackbar
import androidx.compose.material3.SnackbarDuration
import androidx.compose.material3.SnackbarHost
import androidx.compose.material3.SnackbarHostState
import androidx.compose.material3.SnackbarResult
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateMapOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.runtime.staticCompositionLocalOf
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.layout.onSizeChanged
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.clearAndSetSemantics
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.Density
import androidx.compose.ui.unit.dp
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import androidx.navigation.NavGraph.Companion.findStartDestination
import androidx.navigation.compose.NavHost
import androidx.navigation.compose.composable
import androidx.navigation.compose.currentBackStackEntryAsState
import androidx.navigation.compose.rememberNavController
import io.github.odps.homeserver.CompraTocada
import io.github.odps.homeserver.Union
import io.github.odps.homeserver.abre
import io.github.odps.homeserver.aplicacion
import io.github.odps.homeserver.nucleo.Homeserver
import io.github.odps.homeserver.nucleo.fallo
import java.time.Instant
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Job
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch

/** Lo que se le dice a la persona al pie, desde cualquier pantalla. */
class Voz(private val barra: SnackbarHostState, private val ambito: CoroutineScope) {
    fun di(texto: String, boton: String? = null, accion: () -> Unit = {}, dura: SnackbarDuration = loQueSeTarda(texto, boton)): Job = ambito.launch {
        barra.currentSnackbarData?.dismiss()
        val r = barra.showSnackbar(texto, boton, duration = dura)
        if (r == SnackbarResult.ActionPerformed) accion()
    }
}

private fun loQueSeTarda(texto: String, boton: String?) =
    if (boton != null || texto.length > 60) SnackbarDuration.Long else SnackbarDuration.Short

val LocalVoz = staticCompositionLocalOf<Voz> { error("fuera de Raiz") }

/**
 * Abre una app o una página del servidor en el navegador, ya con la sesión. De una en una: el
 * servidor puede tardar, y mientras se dice al pie.
 */
class Web(private val nucleo: Homeserver, private val contexto: Context, private val voz: Voz, private val ambito: CoroutineScope) {
    /** La app o la ruta que se está abriendo. */
    var abriendo by mutableStateOf<String?>(null)
        private set

    /** Una página que no es de aquí. */
    fun fuera(url: String) = contexto.abre(url)

    /** [seVe]: quien llama ya lo enseña con [abriendo]. */
    fun abre(app: String? = null, ruta: String? = null, seVe: Boolean = false) {
        if (abriendo != null) return
        abriendo = app ?: ruta
        ambito.launch {
            var dicho: Job? = null
            val espera = launch {
                delay(400)
                if (!seVe) dicho = voz.di("Abriendo…", dura = SnackbarDuration.Indefinite)
            }
            val r = try {
                nucleo.abreWeb(app, ruta)
            } finally {
                espera.cancel()
                dicho?.cancel()
                abriendo = null
            }
            r.onSuccess { contexto.abre(it) }.onFailure { voz.di(r.fallo()!!.texto) }
        }
    }
}

@Composable
fun web(nucleo: Homeserver): Web {
    val contexto = LocalContext.current
    val voz = LocalVoz.current
    val ambito = rememberCoroutineScope()
    return remember(nucleo, contexto, voz) { Web(nucleo, contexto, voz, ambito) }
}

@Composable
fun Raiz(nucleo: Homeserver, union: Union) {
    val vinculo by nucleo.vinculo.collectAsStateWithLifecycle()
    Box(Modifier.fillMaxSize().background(color.paper)) {
        Crossfade(vinculo != null, animationSpec = corto(260), label = "unido") { unido ->
            if (unido) Dentro(nucleo, union) else Bienvenida(union)
        }
    }
}

private const val INICIO = "inicio"
private const val NOTICIAS = "noticias"
private const val DIA = "noticias/{dia}"
private const val TALIA = "talia"
private const val APP = "app/{id}"
private const val AVISOS = "avisos"
private const val YO = "yo"

/** Las que cuelgan de otra: entran de lado. */
private val DENTRO = setOf(DIA, APP)

@Composable
private fun Dentro(nucleo: Homeserver, union: Union) {
    val nav = rememberNavController()
    val barra = remember { SnackbarHostState() }
    val ambito = rememberCoroutineScope()
    val voz = remember { Voz(barra, ambito) }
    val inicio by nucleo.inicio.estado.collectAsStateWithLifecycle()
    val avisos by nucleo.avisos.estado.collectAsStateWithLifecycle()
    // Lo cuentan los dos, y vale el último: un push baja los avisos y no el inicio.
    val sinLeer = if ((avisos.de ?: Instant.MIN) > (inicio.de ?: Instant.MIN)) avisos.valor?.sinLeer else inicio.valor?.sinLeer
    val entrada = nav.currentBackStackEntryAsState().value
    val ruta = entrada?.destination?.route

    val dice by union.dice.collectAsStateWithLifecycle()
    LaunchedEffect(dice) {
        dice?.let {
            union.dice.value = null
            voz.di(it)
        }
    }

    fun ve(a: String) {
        // Las apps cuelgan del inicio: no se guardan, o «Inicio» volvería a ellas en vez de al inicio.
        if (nav.popBackStack(APP, inclusive = true) && a == INICIO) return
        nav.navigate(a) {
            popUpTo(nav.graph.findStartDestination().id) { saveState = true }
            launchSingleTop = true
            restoreState = true
        }
    }
    fun aApp(id: String) {
        nav.popBackStack(INICIO, inclusive = false, saveState = true)
        nav.navigate("app/$id") { launchSingleTop = true }
    }

    // Se ha tocado una notificación: su aviso está en la bandeja.
    val tocado by LocalContext.current.aplicacion.avisoTocado.collectAsStateWithLifecycle()
    LaunchedEffect(tocado) { if (tocado != null) ve(AVISOS) }

    val app = LocalContext.current.aplicacion
    val aTalia by app.chatTocado.collectAsStateWithLifecycle()
    LaunchedEffect(aTalia) {
        if (!aTalia) return@LaunchedEffect
        app.chatTocado.value = false
        ve(TALIA)
    }
    // Desde el widget. Con [CompraTocada.ANADIR], el teclado lo saca la pantalla.
    val compraTocada by app.compraTocada.collectAsStateWithLifecycle()
    LaunchedEffect(compraTocada) {
        if (compraTocada == null) return@LaunchedEffect
        if (compraTocada == CompraTocada.LISTA) app.compraTocada.value = null
        if (entrada?.arguments?.getString("id") != "compra") aApp("compra")
    }
    val appTocada by app.appTocada.collectAsStateWithLifecycle()
    LaunchedEffect(appTocada) {
        val id = appTocada ?: return@LaunchedEffect
        app.appTocada.value = null
        if (entrada?.arguments?.getString("id") != id) aApp(id)
    }
    // Al volver a otra pestaña que no sea el inicio, nadie más lo lee del disco.
    LaunchedEffect(Unit) { if (inicio.valor == null) nucleo.inicio.refresca() }
    val hayChat = inicio.valor?.chat ?: (ruta == TALIA)
    // Ha dejado de ser de esta cuenta con la conversación abierta: sin pestaña, no habría cómo salir.
    LaunchedEffect(hayChat, ruta) { if (!hayChat && ruta == TALIA) ve(INICIO) }

    var altoBarra by remember { mutableIntStateOf(0) }
    val hayNoticias = inicio.valor?.apps?.any { it.id == NOTICIAS } ?: true
    val pie = remember { mutableStateMapOf<Any, Int>() }
    CompositionLocalProvider(LocalVoz provides voz, LocalAltoPie provides pie) {
        Column(Modifier.fillMaxSize()) {
            Box(Modifier.weight(1f).statusBarsPadding()
                .windowInsetsPadding(WindowInsets.displayCutout.union(WindowInsets.navigationBars).only(WindowInsetsSides.Horizontal))
                // El teclado tapa la barra: a la pantalla solo le quita lo que pase de ahí.
                .consumeWindowInsets(PaddingValues(bottom = with(LocalDensity.current) { altoBarra.toDp() }))) {
                NavHost(
                    nav, INICIO, Modifier.fillMaxSize(),
                    enterTransition = { if (targetState.destination.route in DENTRO) entraDeLado() else fadeIn(corto()) },
                    exitTransition = { fadeOut(corto(120)) },
                    popEnterTransition = { fadeIn(corto()) },
                    popExitTransition = { if (initialState.destination.route in DENTRO) saleDeLado() else fadeOut(corto(120)) },
                ) {
                    composable(INICIO) { PantallaInicio(nucleo, { ve(NOTICIAS) }, { ve(AVISOS) }, { ve(TALIA) }, ::aApp) }
                    composable(NOTICIAS) { Tema(AcentoNoticias) { PantallaNoticias(nucleo) { nav.navigate("noticias/$it") } } }
                    composable(DIA) { e ->
                        Tema(AcentoNoticias) { PantallaDia(nucleo, e.arguments?.getString("dia").orEmpty()) { nav.popBackStack(DIA, inclusive = true) } }
                    }
                    composable(APP) { e ->
                        AppsNativas[e.arguments?.getString("id")]?.let { PantallaApp(it, nucleo) { nav.popBackStack(APP, inclusive = true) } }
                    }
                    composable(TALIA) { Tema(AcentoTalia) { PantallaTalia(nucleo) } }
                    composable(AVISOS) { PantallaAvisos(nucleo) }
                    composable(YO) { PantallaYo(nucleo, union) }
                }
                LoQueDice(barra, Modifier.align(Alignment.BottomCenter).padding(bottom = with(LocalDensity.current) { (pie.values.maxOrNull() ?: 0).toDp() }))
            }
            Barra(
                listOfNotNull(
                    Destino(INICIO, "Inicio", Iconos.inicio, AcentoInicio),
                    Destino(NOTICIAS, "Noticias", Iconos.noticias, AcentoNoticias).takeIf { hayNoticias },
                    Destino(TALIA, "Talia", Iconos.talia, AcentoTalia).takeIf { hayChat },
                    Destino(AVISOS, "Avisos", Iconos.avisos, AcentoInicio, sinLeer ?: 0),
                    Destino(YO, "Yo", Iconos.yo, AcentoInicio),
                ),
                if (ruta == DIA) NOTICIAS else if (ruta == APP) INICIO else ruta, Modifier.onSizeChanged { altoBarra = it.height }, ::ve,
            )
        }
    }
}

@Composable
fun LoQueDice(barra: SnackbarHostState, modifier: Modifier = Modifier) = SnackbarHost(barra, modifier) { d ->
    Snackbar(d, shape = RoundedCornerShape(Medida.rS), containerColor = color.ink, contentColor = color.paper, actionColor = if (color === Oscuro) AcentoInicio.claro else AcentoInicio.oscuro)
}

private fun entraDeLado(): EnterTransition = fadeIn(corto(220)) + slideInHorizontally(corto(260)) { it / 8 }
private fun saleDeLado(): ExitTransition = fadeOut(corto()) + slideOutHorizontally(corto(220)) { it / 8 }

private class Destino(val ruta: String, val nombre: String, val icono: ImageVector, val acento: Acento, val cuenta: Int = 0)

@Composable
private fun Barra(destinos: List<Destino>, actual: String?, modifier: Modifier, ve: (String) -> Unit) {
    // Cinco pestañas en el ancho de un móvil: aquí la letra crece hasta donde cabe.
    val d = LocalDensity.current
    CompositionLocalProvider(LocalDensity provides Density(d.density, d.fontScale.coerceAtMost(1.3f))) {
        Column(modifier.background(color.card)) {
            Linea()
            Row(Modifier.fillMaxWidth().navigationBarsPadding().padding(top = 7.dp, bottom = 5.dp).selectableGroup(), Arrangement.SpaceEvenly) {
                destinos.forEach { x -> Tema(x.acento) { Pestana(x, x.ruta == actual, Modifier.weight(1f)) { ve(x.ruta) } } }
            }
        }
    }
}

@Composable
private fun Pestana(x: Destino, esta: Boolean, modifier: Modifier, onClick: () -> Unit) {
    val tinta by animateColorAsState(if (esta) aspecto.accent else color.muted, corto(), label = "tinta")
    val lleno by animateFloatAsState(if (esta) 1f else 0f, corto(), label = "pildora")
    Column(
        modifier.defaultMinSize(minHeight = Medida.tap)
            .selectable(esta, remember { MutableInteractionSource() }, indication = null, role = Role.Tab, onClick = onClick)
            .semantics(mergeDescendants = true) { if (x.cuenta > 0) contentDescription = "${x.nombre}, ${x.cuenta} sin leer" },
        Arrangement.spacedBy(2.dp), Alignment.CenterHorizontally,
    ) {
        Box {
            Box(
                Modifier.clip(CircleShape).background(aspecto.accentSoft.copy(alpha = lleno)).padding(horizontal = 17.dp, vertical = 3.dp),
            ) { Icon(x.icono, null, Modifier.size(24.dp), tinta) }
            if (x.cuenta > 0) {
                Text(
                    if (x.cuenta > 99) "99+" else "${x.cuenta}",
                    // Por la izquierda: «99+» crece hacia fuera, y no encima del dibujo.
                    Modifier.align(Alignment.TopStart).offset(x = 34.dp).clip(CircleShape).background(aspecto.accent).defaultMinSize(minWidth = 17.dp)
                        .padding(horizontal = 4.dp).clearAndSetSemantics {},
                    style = Estilo.etiqueta.copy(letterSpacing = androidx.compose.ui.unit.TextUnit.Unspecified, textAlign = androidx.compose.ui.text.style.TextAlign.Center),
                    color = aspecto.accentInk,
                )
            }
        }
        Text(
            x.nombre, if (x.cuenta > 0) Modifier.clearAndSetSemantics {} else Modifier,
            style = Estilo.menor.copy(fontSize = Letra.label, fontWeight = if (esta) FontWeight.Bold else FontWeight.Medium), color = tinta, maxLines = 1,
        )
    }
}
