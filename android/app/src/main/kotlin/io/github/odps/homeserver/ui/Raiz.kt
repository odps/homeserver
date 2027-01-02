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
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.runtime.staticCompositionLocalOf
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.layout.layout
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
import io.github.odps.homeserver.nucleo.Dato
import io.github.odps.homeserver.nucleo.Homeserver
import io.github.odps.homeserver.nucleo.aMedias
import io.github.odps.homeserver.nucleo.fallo
import io.github.odps.homeserver.ui.Rutas.APP
import io.github.odps.homeserver.ui.Rutas.AVISOS
import io.github.odps.homeserver.ui.Rutas.DIA
import io.github.odps.homeserver.ui.Rutas.INICIO
import io.github.odps.homeserver.ui.Rutas.NOTICIAS
import io.github.odps.homeserver.ui.Rutas.TALIA
import io.github.odps.homeserver.ui.Rutas.YO
import java.time.Instant
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Job
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.MutableSharedFlow
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.launch
import kotlinx.coroutines.withTimeoutOrNull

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
            if (unido) Dentro(nucleo, union) else Box(Modifier.centrado()) { Bienvenida(union) }
        }
    }
}

/** A [Medida.ancho] como mucho. Lo que manda [entero] se mira al medir, para que no se vea estrecho ni un momento. */
private fun Modifier.centrado(entero: () -> Boolean = { false }) = layout { cosa, sitio ->
    val ancho = if (entero()) sitio.maxWidth else minOf(sitio.maxWidth, Medida.ancho.roundToPx())
    val puesta = cosa.measure(sitio.copy(minWidth = minOf(sitio.minWidth, ancho), maxWidth = ancho))
    layout(sitio.maxWidth, puesta.height) { puesta.place((sitio.maxWidth - puesta.width) / 2, 0) }
}

/** Las que cuelgan de otra: entran de lado. */
private val DENTRO = setOf(DIA, APP)

/** Las pestañas. */
private val RAICES = setOf(INICIO, NOTICIAS, TALIA, AVISOS, YO)

/** Lo que hay y, si aún no se ha leído del disco, un momento para leerlo. */
suspend fun <T> Dato<T>.loQueHaya(ambito: CoroutineScope): T? {
    if (estado.value.valor == null) ambito.launch { refresca() }
    return withTimeoutOrNull(1_500) { estado.first { it.valor != null } }?.valor
}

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

    val contexto = LocalContext.current
    val app = contexto.aplicacion
    val hayChat = inicio.valor?.chat ?: (ruta == TALIA)
    // Del núcleo, y no de lo que se ve: al arrancar puede ir un dibujo por delante.
    fun suyas() = nucleo.inicio.estado.value.valor?.apps?.mapTo(HashSet()) { it.id }
    fun dentroDe(id: String) = nucleo.inicio.estado.value.valor?.dentroDe(id)
    fun sitio(enlace: String) = sitioDe(enlace, suyas(), nucleo.inicio.estado.value.valor?.chat == true)

    /** A Guardados se ha entrado por un enlace de aquí, y «atrás» vuelve. */
    var vuelveA by rememberSaveable { mutableStateOf<String?>(null) }

    fun ve(a: String) {
        vuelveA = null
        // Las apps cuelgan de donde se abrieron: no se guardan, o su pestaña volvería a ellas en vez de a lo suyo.
        if (nav.popBackStack(APP, inclusive = true) && nav.currentDestination?.route == a) return
        nav.navigate(a) {
            popUpTo(nav.graph.findStartDestination().id) { saveState = true }
            launchSingleTop = true
            restoreState = true
        }
    }
    /** A su portada, y no al día que se dejó abierto. [seccion]: la suya o la de la app que lleva dentro. */
    fun aNoticias(seccion: String) {
        app.seccionTocada.value = seccion
        vuelveA = null
        if (nav.currentDestination?.route == NOTICIAS) return
        ve(NOTICIAS)
        nav.popBackStack(NOTICIAS, inclusive = false)
    }
    /** Desde el inicio o desde fuera. La que va dentro de otra se abre allí. false: no es de esta cuenta, y se ha dicho. */
    fun aApp(id: String): Boolean {
        if (suyas()?.contains(id) == false) {
            voz.di("${AppsNativas[id]?.titulo ?: "Esa app"} no está en tu cuenta.")
            return false
        }
        val donde = dentroDe(id) ?: id
        if (donde == NOTICIAS) {
            aNoticias(id)
            return true
        }
        app.seccionTocada.value = id
        if (nav.currentBackStackEntry?.arguments?.getString("id") == donde) return true
        nav.popBackStack(APP, inclusive = true)
        nav.popBackStack(INICIO, inclusive = false, saveState = true)
        nav.navigate(Rutas.app(donde)) { launchSingleTop = true }
        return true
    }
    fun abre(ruta: String) {
        val id = ruta.substringAfter("app/", "")
        val donde = dentroDe(id)
        if (ruta == NOTICIAS || donde == NOTICIAS) {
            val de = nav.currentDestination?.route
            aNoticias(id.ifEmpty { NOTICIAS })
            if (donde == NOTICIAS && (de == AVISOS || de == TALIA)) vuelveA = de
            return
        }
        if (ruta in RAICES) return ve(ruta)
        if (ruta.startsWith("$NOTICIAS/")) ve(NOTICIAS) // un día cuelga de su pestaña
        if (id.isNotEmpty()) app.seccionTocada.value = id
        nav.navigate(donde?.let(Rutas::app) ?: ruta) { launchSingleTop = true }
    }
    /** Un enlace de un aviso o de Talia. Encima de donde se estaba: «atrás» vuelve ahí. false: es de la web. */
    fun enlaza(enlace: String): Boolean {
        when (val s = sitio(enlace)) {
            is Sitio.Aqui -> abre(s.ruta)
            Sitio.Ninguno -> voz.di("Ese enlace no se puede abrir.")
            Sitio.EnLaWeb -> return false
        }
        return true
    }

    // Lo que se ha tocado fuera de la app espera a saber qué hay en la cuenta: recién abierta, aún se está leyendo del disco.
    // Se lee aquí, y no en el inicio, porque se puede volver a otra pestaña.
    var listo by remember { mutableStateOf(false) }
    LaunchedEffect(Unit) {
        nucleo.inicio.loQueHaya(ambito)
        listo = true
    }
    // Una notificación: a la pantalla de su app. Si no la tiene, o no enseñaba lo que dice, a la bandeja, que lo abre entero.
    val tocado by app.avisoTocado.collectAsStateWithLifecycle()
    var aVer by rememberSaveable { mutableStateOf<String?>(null) }
    LaunchedEffect(tocado, listo) {
        val id = tocado ?: return@LaunchedEffect
        if (!listo) return@LaunchedEffect
        val aviso = if (id.isEmpty()) null else nucleo.avisos.loQueHaya(ambito)?.avisos?.find { it.id == id }
        val donde = aviso?.let(::enlaceDe)?.let(::sitio) as? Sitio.Aqui
        app.avisoTocado.value = null
        // Si la notificación no ha dicho qué era, se lee antes de ir a ningún sitio.
        if (donde == null || app.notificaciones.oculto) {
            aVer = id
            return@LaunchedEffect ve(AVISOS)
        }
        app.ambito.launch { nucleo.leeAviso(id) }
        if (donde.ruta in RAICES || donde.ruta.startsWith("$NOTICIAS/")) abre(donde.ruta) else aApp(donde.ruta.substringAfter('/'))
    }

    val aTalia by app.chatTocado.collectAsStateWithLifecycle()
    LaunchedEffect(aTalia, listo) {
        if (!aTalia || !listo) return@LaunchedEffect
        app.chatTocado.value = false
        if (nucleo.inicio.estado.value.valor?.chat != false) return@LaunchedEffect ve(TALIA)
        app.aMano.compartido = null
        voz.di("Talia no está en tu cuenta.")
    }
    // Desde el widget. Con [CompraTocada.ANADIR], el teclado lo saca la pantalla.
    val compraTocada by app.compraTocada.collectAsStateWithLifecycle()
    LaunchedEffect(compraTocada, listo) {
        if (compraTocada == null || !listo) return@LaunchedEffect
        val esta = aApp("compra")
        if (compraTocada == CompraTocada.LISTA || !esta) app.compraTocada.value = null
    }
    val appTocada by app.appTocada.collectAsStateWithLifecycle()
    LaunchedEffect(appTocada, listo) {
        val id = appTocada ?: return@LaunchedEffect
        if (!listo) return@LaunchedEffect
        app.appTocada.value = null
        if (id == INICIO) ve(id)
        else if (id == NOTICIAS && suyas()?.contains(id) != false) aNoticias(id)
        else if (!aApp(id)) {
            app.anadirEn.value = null
            app.cosaTocada.value = null
        }
        // Lo de Guardados lo abre su pantalla. Lo demás, encima, y solo si está en lo guardado.
        val (de, cosa) = app.cosaTocada.value?.takeIf { it.first != "leer" } ?: return@LaunchedEffect
        app.cosaTocada.value = null
        ambito.launch {
            nucleo.cargaGuardado()
            if (de == "libros") aMedias(nucleo.libros.inicio.estado.value.valor, null).find { it.id == cosa && it.seLee }?.let { LibrosLectorActivity.abre(contexto, it.id) }
            val d = nucleo.digest(null).estado.value.valor?.takeIf { de == NOTICIAS } ?: return@launch
            val n = d.secciones.flatMap { it.noticias }.find { it.enlace == cosa } ?: return@launch
            contexto.abre(n.enlace, compartir = true)
            if (!n.leida) app.ambito.launch { nucleo.marca(d.dia, n.enlace, true) }
        }
    }
    val seguir by app.seguirLeyendo.collectAsStateWithLifecycle()
    LaunchedEffect(seguir, listo) {
        if (!seguir || !listo) return@LaunchedEffect
        if (aApp("libros")) {
            // El que se dejó a medias, si se lee aquí; y si no, la biblioteca.
            aMedias(nucleo.libros.inicio.loGuardado(), nucleo.libros.biblioteca.loGuardado()).firstOrNull()?.takeIf { it.seLee }?.let { LibrosLectorActivity.abre(contexto, it.id) }
        }
        app.seguirLeyendo.value = false // al final: al cambiar, esto se corta
    }
    // Ha dejado de ser de esta cuenta con la conversación abierta: sin pestaña, no habría cómo salir.
    LaunchedEffect(hayChat, ruta) { if (!hayChat && ruta == TALIA) ve(INICIO) }

    val inicioOtraVez = remember { MutableSharedFlow<Unit>(extraBufferCapacity = 1) }
    var altoBarra by remember { mutableIntStateOf(0) }
    val hayNoticias = inicio.valor?.apps?.any { it.id == NOTICIAS } ?: true
    val pie = remember { mutableStateMapOf<Any, Int>() }
    val enteros = remember { mutableStateMapOf<Any, Unit>() }
    CompositionLocalProvider(LocalVoz provides voz, LocalAltoPie provides pie, LocalTodoElAncho provides enteros) {
        Column(Modifier.fillMaxSize()) {
            Box(Modifier.weight(1f).statusBarsPadding()
                .windowInsetsPadding(aLosLados)
                // El teclado tapa la barra: a la pantalla solo le quita lo que pase de ahí.
                .consumeWindowInsets(PaddingValues(bottom = with(LocalDensity.current) { altoBarra.toDp() }))) {
                NavHost(
                    nav, INICIO, Modifier.centrado { enteros.isNotEmpty() }.fillMaxSize(),
                    enterTransition = { if (targetState.destination.route in DENTRO) entraDeLado() else fadeIn(corto()) },
                    exitTransition = { fadeOut(corto(120)) },
                    popEnterTransition = { fadeIn(corto()) },
                    popExitTransition = { if (initialState.destination.route in DENTRO) saleDeLado() else fadeOut(corto(120)) },
                ) {
                    composable(INICIO) { PantallaInicio(nucleo, inicioOtraVez, { ve(NOTICIAS) }, { ve(AVISOS) }, { ve(TALIA) }) { aApp(it) } }
                    composable(NOTICIAS) { Tema(AcentoNoticias) { PantallaNoticias(nucleo, vuelveA?.let { { ve(it) } }, { vuelveA = null }) { nav.navigate(Rutas.dia(it)) } } }
                    composable(DIA) { e ->
                        Tema(AcentoNoticias) { PantallaDia(nucleo, e.arguments?.getString("dia").orEmpty()) { nav.popBackStack(DIA, inclusive = true) } }
                    }
                    composable(APP) { e ->
                        AppsNativas[e.arguments?.getString("id")]?.let { PantallaApp(it, nucleo) { nav.popBackStack(APP, inclusive = true) } }
                    }
                    composable(TALIA) { Tema(AcentoTalia) { PantallaTalia(nucleo, ::enlaza) } }
                    composable(AVISOS) { PantallaAvisos(nucleo, ::enlaza, aVer) { aVer = null } }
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
                if (ruta == DIA) NOTICIAS else if (ruta == APP) nav.previousBackStackEntry?.destination?.route ?: INICIO else ruta, Modifier.onSizeChanged { altoBarra = it.height },
            ) { if (it == INICIO && ruta == INICIO) inicioOtraVez.tryEmit(Unit) else ve(it) }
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

/** Tumbado, lo que se comen la cámara y los botones del sistema. */
private val aLosLados @Composable get() = WindowInsets.displayCutout.union(WindowInsets.navigationBars).only(WindowInsetsSides.Horizontal)

@Composable
private fun Barra(destinos: List<Destino>, actual: String?, modifier: Modifier, ve: (String) -> Unit) {
    // Cinco pestañas en el ancho de un móvil: aquí la letra crece hasta donde cabe.
    val d = LocalDensity.current
    CompositionLocalProvider(LocalDensity provides Density(d.density, d.fontScale.coerceAtMost(1.3f))) {
        Column(modifier.background(color.card)) {
            Linea()
            // Lo mismo que se le quita a la pantalla: con la cámara a un lado, la barra se iba de su centro.
            Row(Modifier.windowInsetsPadding(aLosLados).centrado().fillMaxWidth().navigationBarsPadding().padding(top = if (bajo) 2.dp else 7.dp, bottom = if (bajo) 0.dp else 5.dp).selectableGroup(), Arrangement.SpaceEvenly) {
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
