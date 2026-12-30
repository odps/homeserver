package io.github.odps.homeserver.ui

import android.content.Context
import android.content.Intent
import android.content.res.Configuration
import android.media.AudioManager
import android.os.Bundle
import android.os.SystemClock
import android.view.KeyEvent
import android.view.accessibility.AccessibilityManager
import androidx.activity.ComponentActivity
import androidx.activity.compose.LocalActivity
import androidx.activity.compose.setContent
import androidx.activity.enableEdgeToEdge
import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.isSystemInDarkTheme
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxScope
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.WindowInsetsSides
import androidx.compose.foundation.layout.displayCutout
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.only
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.safeDrawing
import androidx.compose.foundation.layout.safeDrawingPadding
import androidx.compose.foundation.layout.windowInsetsPadding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.foundation.pager.PagerState
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.LinearProgressIndicator
import androidx.compose.material3.ModalBottomSheet
import androidx.compose.material3.Slider
import androidx.compose.material3.SliderDefaults
import androidx.compose.material3.SnackbarDuration
import androidx.compose.material3.SnackbarHostState
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.key
import androidx.compose.runtime.mutableFloatStateOf
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.runtime.snapshotFlow
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.layout.onSizeChanged
import androidx.compose.ui.platform.LocalConfiguration
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.LocalView
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.stateDescription
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.viewinterop.AndroidView
import androidx.core.content.getSystemService
import androidx.core.net.toUri
import androidx.core.view.WindowCompat
import androidx.core.view.WindowInsetsCompat
import androidx.core.view.WindowInsetsControllerCompat
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.compose.LifecycleEventEffect
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import io.github.odps.homeserver.Aplicacion
import io.github.odps.homeserver.abre
import io.github.odps.homeserver.aplicacion
import io.github.odps.homeserver.nucleo.Libro
import io.github.odps.homeserver.nucleo.LibroEstado
import io.github.odps.homeserver.nucleo.LibroSitio
import io.github.odps.homeserver.nucleo.Libros
import io.github.odps.homeserver.nucleo.LibrosAjustes
import io.github.odps.homeserver.nucleo.lugarDePagina
import io.github.odps.homeserver.nucleo.paginaDe
import io.github.odps.homeserver.nucleo
import java.time.Instant
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.async
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.drop
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import kotlinx.coroutines.withTimeoutOrNull

private const val LIBRO = "libro"
private const val DESPIERTA = 15 * 60_000L // sin tocar nada, la pantalla se apaga como siempre
private const val A_LA_RED = 1_500L // lo que se espera por si en otro aparato se ha seguido leyendo
private const val ACABADO = .995
private const val OTRA_VEZ = 60_000L // si Android lo vuelve a cerrar antes, es que no cabe
private const val NO_LLEGA = 40_000L // el más gordo se abre en unos segundos

/** Cómo se ve: los temas del lector de la web. [tema] null, el de fábrica: como la app, que va con el móvil ([noche]). */
data class LibrosComo(val tema: String?, val noche: Boolean, val letra: Int) {
    private val colores: List<Color> get() = when (tema) {
        "claro" -> listOf(Color.White, Color(0xff1d1c1a), Color(0xff2f6f5e))
        "sepia" -> listOf(Color(0xfff4ecd8), Color(0xff5b4636), Color(0xff8a5a2b))
        "oscuro" -> listOf(Color(0xff121212), Color(0xffd7d4cd), Color(0xff6cc3a7))
        else -> (if (noche) Oscuro else Claro).let { listOf(it.paper, it.ink, if (noche) AcentoLibros.oscuro else AcentoLibros.claro) }
    }
    val fondo get() = colores[0]
    val tinta get() = colores[1]
    val enlace get() = colores[2]
    val oscuro get() = if (tema == null) noche else tema == "oscuro"

    /** Manda sobre los colores que traiga el libro: muchos fijan texto negro sobre blanco. */
    val impone get() = oscuro || tema == "sepia"
}

class LibrosCapitulo(val texto: String, val a: String, val nivel: Int)

/** Lo que se le manda a lo que enseña el libro, sea lo que sea. */
interface LibrosMando : AutoCloseable {
    fun sigue()
    fun vuelve()
    fun aParte(parte: Double)
    fun aSitio(s: LibroSitio)
    fun a(capitulo: LibrosCapitulo) {}
    fun ajusta(como: LibrosComo) {}
}

/** Y lo que cuenta. */
interface LibrosOye {
    /** [suya]: lo ha movido la persona. */
    fun va(lugar: String, parte: Double, texto: String?, suya: Boolean, capitulo: String? = null)
    fun abierto(indice: List<LibrosCapitulo> = emptyList())
    fun centro()
    fun enlace(url: String)

    /** [seFue]: lo ha cerrado Android para ahorrar memoria. */
    fun mal(seFue: Boolean = false)
}

/** Un libro a pantalla completa. Aparte de la principal: es otra ventana, sin barras y con las teclas de volumen. */
class LibrosLectorActivity : ComponentActivity() {
    internal var mando: LibrosMando? = null

    override fun onCreate(savedInstanceState: Bundle?) {
        enableEdgeToEdge()
        super.onCreate(savedInstanceState)
        val id = intent.getStringExtra(LIBRO)
        if (id == null || nucleo.vinculo.value == null) return finish()
        setContent {
            Tema(AcentoLibros) {
                val unido by nucleo.vinculo.collectAsStateWithLifecycle()
                LaunchedEffect(unido) { if (unido == null) finish() }
                Lector(id)
            }
        }
    }

    /** El volumen pasa página, salvo que esté sonando algo. */
    private fun pasa(tecla: Int): (() -> Unit)? = mando?.let { m ->
        when (tecla) {
            KeyEvent.KEYCODE_VOLUME_DOWN -> m::sigue
            KeyEvent.KEYCODE_VOLUME_UP -> m::vuelve
            else -> null
        }
    }?.takeIf { getSystemService<AudioManager>()?.isMusicActive != true }

    override fun onKeyDown(keyCode: Int, event: KeyEvent): Boolean {
        val haz = pasa(keyCode) ?: return super.onKeyDown(keyCode, event)
        if (event.repeatCount == 0) haz()
        return true
    }

    // Si no, Android enseña el volumen al soltarla.
    override fun onKeyUp(keyCode: Int, event: KeyEvent) = pasa(keyCode) != null || super.onKeyUp(keyCode, event)

    companion object {
        /** Una sola, aunque se toque dos veces: la de debajo se quedaría en una página vieja, y al volver a ella la guardaría. */
        fun abre(contexto: Context, id: String) = contexto.startActivity(Intent(contexto, LibrosLectorActivity::class.java).putExtra(LIBRO, id).addFlags(Intent.FLAG_ACTIVITY_SINGLE_TOP))
    }
}

/** Lo que pasa mientras se lee. */
private class LibrosLectura(private val id: String, private val app: Aplicacion, private val voz: Voz, private val ambito: CoroutineScope, private val abreFuera: (String) -> Unit) : LibrosOye {
    private val libros = app.nucleo.libros
    var parte by mutableFloatStateOf(0f)
    var texto by mutableStateOf("")
    var capitulo by mutableStateOf<String?>(null)
    var indice by mutableStateOf(emptyList<LibrosCapitulo>())
    var barras by mutableStateOf(true)
    var abierto by mutableStateOf(false)
    var roto by mutableStateOf(false)
    var seFue by mutableStateOf(false)

    /** Cambia cuando hay que abrirlo otra vez sin que nadie lo pida. */
    var vuelve by mutableIntStateOf(0)
        private set
    private var cerrado = -OTRA_VEZ

    /** Cambia con cada gesto. */
    var gestos by mutableIntStateOf(0)

    var lugar: String? = null
        private set

    /** De cuándo es la posición que se ve. */
    var hora: Instant = Instant.EPOCH
    var pregunta: Job? = null
    private var sinGuardar = false
    private var espera: Job? = null
    var guardando: Job? = null
        private set

    override fun va(lugar: String, parte: Double, texto: String?, suya: Boolean, capitulo: String?) {
        this.lugar = lugar
        this.parte = parte.toFloat()
        this.texto = texto.orEmpty()
        this.capitulo = capitulo
        if (!suya) return
        gestos++
        hora = Instant.now()
        pregunta?.cancel() // ha seguido por aquí
        sinGuardar = true
        espera?.cancel()
        espera = ambito.launch {
            delay(1_000) // al hojear no se apunta cada página
            guarda(ya = false)
        }
    }

    /** [ya]: se cierra o se deja la app. */
    fun guarda(ya: Boolean) {
        espera?.cancel()
        val l = lugar
        val (p, t) = parte.toDouble() to texto
        val hay = sinGuardar && l != null
        sinGuardar = false
        guardando = app.ambito.launch { if (hay) libros.lee(id, l, p, t, ya) else if (ya) libros.acaba(id) }
    }

    override fun abierto(indice: List<LibrosCapitulo>) {
        this.indice = indice
        abierto = true
    }

    override fun centro() {
        barras = !barras
        gestos++
    }

    override fun mal(seFue: Boolean) {
        // Lo normal al volver de otra app: se abre donde estaba, sin decir nada.
        val ya = SystemClock.uptimeMillis()
        if (seFue && ya - cerrado >= OTRA_VEZ) {
            cerrado = ya
            guarda(ya = false)
            vuelve++
            return
        }
        this.seFue = seFue
        roto = true
    }

    /** Se va a abrir otra vez. */
    fun deNuevo() {
        roto = false
        seFue = false
        abierto = false
    }

    override fun enlace(url: String) {
        val u = url.toUri()
        if (u.scheme?.lowercase() in setOf("http", "https")) voz.di("Es un enlace a ${u.host}", "Abrir", { abreFuera(url) })
    }
}

@Composable
private fun Lector(id: String) {
    val contexto = LocalContext.current
    val app = contexto.aplicacion
    val libros = app.nucleo.libros
    val barra = remember { SnackbarHostState() }
    val ambito = rememberCoroutineScope()
    val voz = remember { Voz(barra, ambito) }
    val va = remember { LibrosLectura(id, app, voz, ambito) { contexto.abre(it) } }
    val actividad = LocalActivity.current as LibrosLectorActivity

    var ajustes by remember { mutableStateOf<LibrosAjustes?>(null) }
    var libro by remember { mutableStateOf<Libro?>(null) }
    var mando by remember { mutableStateOf<LibrosMando?>(null) }
    var fallo by remember { mutableStateOf<String?>(null) }
    var otraVez by remember { mutableIntStateOf(0) }
    val delMovil = isSystemInDarkTheme()
    val como = LibrosComo(ajustes?.tema, delMovil, ajustes?.letra ?: 100)

    val ficha = mira(libros.fichas[id])
    val bajando by libros.bajando.collectAsStateWithLifecycle()
    var sinBajar by remember { mutableStateOf(false) }
    AlVolverLaRed { if (sinBajar) otraVez++ }
    LaunchedEffect(otraVez, va.vuelve) {
        fallo = null
        sinBajar = false
        mando = null
        va.deNuevo()
        va.guardando?.join() // la última página, que se busca ahora
        val a = libros.ajustes()
        ajustes = a
        val l = libros.libro(id) ?: return@LaunchedEffect run { fallo = "Este libro ya no está en tu biblioteca." }
        libro = l
        if (!l.seLee) return@LaunchedEffect run { fallo = "Este libro se lee en la web." }
        // En el ámbito de la app: si se sale antes de que acabe, sigue bajando.
        val nuevo = app.ambito.async { libros.fichas[id].refresca() }
        if (libros.abre(id)?.close() == null && !app.ambito.async { libros.baja(l) }.await()) {
            sinBajar = true
            return@LaunchedEffect run { fallo = libros.bajando.value[id]?.texto ?: "Se ha parado la descarga." }
        }
        withTimeoutOrNull(A_LA_RED) { nuevo.join() }
        val con = libros.libro(id) ?: l
        libro = con
        va.hora = con.sitio?.hora ?: Instant.EPOCH
        try {
            val tema = LibrosComo(a.tema, delMovil, a.letra)
            mando = abreLibro(contexto, app, con, tema, va) ?: return@LaunchedEffect run { fallo = "El libro ya no está en el móvil." }
        } catch (e: CancellationException) {
            throw e
        } catch (_: Exception) {
            return@LaunchedEffect run { fallo = "Este libro no se puede abrir aquí. Prueba en la web." }
        }
        con.sitio?.takeIf { it.aparato != libros.aparato() && it.donde.isNotEmpty() }?.let { voz.di("Sigues donde lo dejaste en ${it.donde} (${it.parte.librosPct()})") }
    }
    DisposableEffect(mando) {
        val este = mando
        actividad.mando = este
        onDispose {
            actividad.mando = null
            este?.close()
        }
    }
    LaunchedEffect(como, mando) { mando?.ajusta(como) }
    // Si el WebView no arranca, no avisa: que no se quede en «Abriendo…».
    LaunchedEffect(mando) {
        if (mando == null) return@LaunchedEffect
        delay(NO_LLEGA)
        if (!va.abierto) va.mal()
    }
    LaunchedEffect(mando) { (mando as? LibrosMandoPaginas)?.vive(this) }
    LifecycleEventEffect(Lifecycle.Event.ON_STOP) { va.guarda(ya = true) }
    if (va.roto && fallo == null) fallo = if (va.seFue) "Android lo ha cerrado para ahorrar memoria. Se abre donde lo dejaste." else "Este libro no se puede abrir aquí. Prueba en la web."

    // Con el libro abierto no se salta de página solo: se pregunta.
    val otro = ficha.valor?.libro?.sitio
    LaunchedEffect(otro, va.abierto) {
        if (!va.abierto || otro == null || otro.hora <= va.hora || otro.lugar == va.lugar || otro.aparato == libros.aparato()) return@LaunchedEffect
        va.pregunta?.cancel()
        va.pregunta = voz.di("En ${otro.donde.ifEmpty { "otro aparato" }} vas por el ${otro.parte.librosPct()}", "Ir allí", {
            va.hora = otro.hora
            mando?.aSitio(otro)
        }, SnackbarDuration.Indefinite)
    }

    PantallaEntera(va, como)
    var abajo by remember { mutableIntStateOf(0) }
    val barras = va.barras || fallo != null || !va.abierto
    // Lo de alrededor, con el tema del libro y no con el del móvil.
    val configuracion = LocalConfiguration.current
    val suya = remember(configuracion, como.oscuro) {
        Configuration(configuracion).apply { uiMode = uiMode and Configuration.UI_MODE_NIGHT_MASK.inv() or if (como.oscuro) Configuration.UI_MODE_NIGHT_YES else Configuration.UI_MODE_NIGHT_NO }
    }
    CompositionLocalProvider(LocalConfiguration provides suya, LocalVoz provides voz) {
        Tema(AcentoLibros) {
            Box(Modifier.fillMaxSize().background(como.fondo)) {
                val m = mando.takeIf { fallo == null } // de uno que se ha cerrado, el navegador deja pintada la última página
                Box(Modifier.fillMaxSize().windowInsetsPadding(WindowInsets.displayCutout)) {
                    when (m) {
                        is LibrosWebView -> key(m) { AndroidView({ m.vista }, Modifier.fillMaxSize()) }
                        is LibrosMandoPaginas -> PaginasDelLibro(m.paginas, m.donde, como, if (libro?.formato == "pdf") tintePdf(como) else null, m::toca)
                        null -> {}
                    }
                }
                val l = libro
                when {
                    // Con la letra grande o girado, un título largo dejaría el botón fuera.
                    fallo != null -> Box(Modifier.align(Alignment.Center).safeDrawingPadding().padding(top = 56.dp).verticalScroll(rememberScrollState()).padding(horizontal = Medida.s3)) {
                        val web = web(app.nucleo)
                        val seArregla = bajando[id] != null || va.seFue
                        Vacio(l?.titulo ?: "No está", texto = fallo!!, boton = if (seArregla) "Probar otra vez" else "Abrir en la web".takeIf { l != null }) {
                            if (seArregla) {
                                va.guarda(ya = false) // la última página, si aún no se había apuntado
                                otraVez++
                            } else l?.let { web.abre(ruta = it.ruta) }
                        }
                    }
                    !va.abierto && l != null -> Abriendo(id, l, libros, Modifier.align(Alignment.Center))
                }
                Barras(barras, va, m, l, como, ajustes ?: LibrosAjustes(), actividad::finish, { app.ambito.launch { libros.marca(id, LibroEstado.LEIDO) } }, { abajo = it }) { nuevos ->
                    ajustes = nuevos
                    app.ambito.launch { libros.ajusta(nuevos) }
                }
                // Encima de lo que haya abajo, que con la letra grande es más alto.
                Box(Modifier.align(Alignment.BottomCenter).then(if (abajo > 0) Modifier.padding(bottom = with(LocalDensity.current) { abajo.toDp() }) else Modifier.safeDrawingPadding())) { LoQueDice(barra) }
            }
        }
    }
}

private suspend fun abreLibro(contexto: Context, app: Aplicacion, l: Libro, como: LibrosComo, va: LibrosLectura): LibrosMando? {
    val f = app.nucleo.libros.abre(l.id) ?: return null
    if (l.formato != "pdf" && l.formato != "cbz") return LibrosWebView(contexto, l, f, l.sitio, como, va)
    val paginas = withContext(Dispatchers.IO) {
        try {
            if (l.formato == "pdf") LibrosPdf(contexto, f) else LibrosTebeo(f)
        } catch (e: Exception) {
            f.close()
            throw e
        }
    }
    return LibrosMandoPaginas(paginas, l.sitio, app.ambito, va)
}

/** Un PDF o un cómic: cada página, un sitio, escrito como lo escribe la web. */
private class LibrosMandoPaginas(val paginas: LibrosPaginas, abre: LibroSitio?, private val app: CoroutineScope, private val va: LibrosLectura) : LibrosMando {
    private fun pagina(s: LibroSitio) = paginaDe(s.lugar, paginas.cuantas) ?: paginas.paginaEn(s.parte)
    val donde = PagerState(abre?.let(::pagina) ?: 0) { paginas.cuantas }

    // En el hilo de la pantalla, y con el reloj de sus animaciones: lo pone quien lo enseña.
    private var ambito: CoroutineScope? = null

    suspend fun vive(ambito: CoroutineScope) {
        this.ambito = ambito
        cuenta(suya = false)
        va.abierto()
        snapshotFlow { donde.settledPage }.drop(1).collect { cuenta(suya = true) }
    }

    private fun cuenta(suya: Boolean) = donde.settledPage.let { i ->
        va.va(lugarDePagina(i), paginas.parte(i), "pág. ${i + 1} de ${paginas.cuantas}", suya)
    }

    fun toca(x: Float) = if (x <= .3f) vuelve() else if (x >= .7f) sigue() else va.centro()

    private fun ve(i: Int, deGolpe: Boolean = false) {
        val a = i.coerceIn(0, paginas.cuantas - 1)
        ambito?.launch { if (deGolpe) donde.scrollToPage(a) else donde.animateScrollToPage(a) }
    }

    override fun sigue() = ve(donde.targetPage + 1)
    override fun vuelve() = ve(donde.targetPage - 1)
    override fun aParte(parte: Double) = ve(paginas.paginaEn(parte), deGolpe = true)
    override fun aSitio(s: LibroSitio) = ve(pagina(s), deGolpe = true)
    override fun close() {
        app.launch { paginas.cierra() }
    }
}

/** Sin las barras del móvil mientras se lee, y con la pantalla encendida si se está leyendo. */
@Composable
private fun PantallaEntera(va: LibrosLectura, como: LibrosComo) {
    val vista = LocalView.current
    val ventana = LocalActivity.current!!.window
    val conBarras = va.barras || !va.abierto
    LaunchedEffect(conBarras, como.oscuro) {
        WindowCompat.getInsetsController(ventana, vista).apply {
            systemBarsBehavior = WindowInsetsControllerCompat.BEHAVIOR_SHOW_TRANSIENT_BARS_BY_SWIPE
            isAppearanceLightStatusBars = !como.oscuro
            isAppearanceLightNavigationBars = !como.oscuro
            if (conBarras) show(WindowInsetsCompat.Type.systemBars()) else hide(WindowInsetsCompat.Type.systemBars())
        }
    }
    LaunchedEffect(va.gestos, va.abierto) {
        vista.keepScreenOn = true
        delay(DESPIERTA)
        vista.keepScreenOn = false
    }
    // Al entrar se ven un momento, para orientarse. Con TalkBack se quedan: es con lo que se pasa página.
    val hablado = vista.context.getSystemService<AccessibilityManager>()?.isTouchExplorationEnabled == true
    LaunchedEffect(va.abierto) {
        if (!va.abierto || hablado) return@LaunchedEffect
        delay(2_500)
        va.barras = false
    }
}

@Composable
private fun Abriendo(id: String, l: Libro, libros: Libros, modifier: Modifier) {
    val guardados by LocalContext.current.nucleo.ficheros.guardados.collectAsState()
    val e = libros.enElMovil(id, guardados)?.takeIf { !it.completo }
    val parte = e?.let { it.hay.toDouble() / (it.total ?: l.tamano).coerceAtLeast(1) }
    Column(modifier.padding(horizontal = Medida.s4), Arrangement.spacedBy(Medida.s2), Alignment.CenterHorizontally) {
        Text(l.titulo, style = Estilo.seccion, color = color.ink, maxLines = 3, overflow = TextOverflow.Ellipsis)
        Text(if (parte != null) "Descargando · ${parte.librosPct()}" else "Abriendo…", style = Estilo.cuerpo, color = color.muted)
        if (parte != null) LinearProgressIndicator({ parte.toFloat() }, Modifier.fillMaxWidth(), color = aspecto.accent, trackColor = color.ruleSoft)
    }
}

@Composable
private fun BoxScope.Barras(
    seVen: Boolean, va: LibrosLectura, mando: LibrosMando?, libro: Libro?, como: LibrosComo, ajustes: LibrosAjustes,
    cierra: () -> Unit, acabado: () -> Unit, mide: (Int) -> Unit, ajusta: (LibrosAjustes) -> Unit,
) {
    var hoja by remember { mutableStateOf<String?>(null) }
    var arrastra by remember { mutableStateOf<Float?>(null) }

    AnimatedVisibility(seVen, Modifier.align(Alignment.TopCenter), fadeIn(corto()), fadeOut(corto())) {
        Column(Modifier.background(color.card)) {
            Row(Modifier.fillMaxWidth().safeDrawingArriba().padding(4.dp), verticalAlignment = Alignment.CenterVertically) {
                BotonIcono(Iconos.vuelve, "Cerrar el libro", onClick = cierra)
                Text(libro?.titulo.orEmpty(), Modifier.weight(1f).padding(horizontal = 4.dp).semantics { heading() }, style = Estilo.fila, color = color.ink, maxLines = 1, overflow = TextOverflow.Ellipsis)
            }
            Linea()
        }
    }
    if (mando == null || !va.abierto) return

    Column(Modifier.align(Alignment.BottomCenter).onSizeChanged { mide(it.height) }) {
        if (va.parte >= ACABADO && libro?.estado != LibroEstado.LEIDO) {
            var hecho by remember { mutableStateOf(false) }
            if (!hecho) Boton("Lo he terminado", Modifier.align(Alignment.CenterHorizontally).padding(bottom = Medida.s3), Clase.PRINCIPAL) {
                hecho = true
                acabado()
                cierra()
            }
        }
        AnimatedVisibility(seVen, enter = fadeIn(corto()), exit = fadeOut(corto())) {
            Column(Modifier.background(color.card)) {
                Linea()
                Column(Modifier.fillMaxWidth().safeDrawingAbajo().padding(horizontal = Medida.s3, vertical = Medida.s1)) {
                    val parte = arrastra ?: va.parte
                    Slider(
                        parte, { arrastra = it }, Modifier.heightIn(min = Medida.tap).semantics {
                            contentDescription = "Por dónde vas"
                            stateDescription = parte.toDouble().librosPct()
                        },
                        onValueChangeFinished = {
                            arrastra?.let { mando.aParte(it.toDouble()) }
                            arrastra = null
                        },
                        colors = SliderDefaults.colors(thumbColor = aspecto.accent, activeTrackColor = aspecto.accent, inactiveTrackColor = color.rule),
                    )
                    Row(Modifier.fillMaxWidth(), Arrangement.spacedBy(12.dp)) {
                        Text(va.texto, Modifier.weight(1f), style = Estilo.menor, color = color.ink2, maxLines = 1, overflow = TextOverflow.Ellipsis)
                        Text(parte.toDouble().librosPct(), style = Estilo.cifra, color = color.ink2)
                    }
                    Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically) {
                        BotonIcono(Iconos.vuelve, "Página anterior", onClick = mando::vuelve)
                        // Con la letra al doble no caben en una línea, y se comerían «Página siguiente».
                        FlowRow(Modifier.weight(1f), Arrangement.spacedBy(12.dp, Alignment.CenterHorizontally)) {
                            if (va.indice.isNotEmpty()) Pildora("Índice", null) { hoja = "indice" }
                            Pildora(if (mando is LibrosWebView) "Letra y color" else "Color", null) { hoja = "ajustes" }
                        }
                        BotonIcono(Iconos.sigue, "Página siguiente", onClick = mando::sigue)
                    }
                }
            }
        }
    }

    when (hoja) {
        "ajustes" -> HojaAjustes(ajustes, como, mando is LibrosWebView, { hoja = null }, ajusta)
        "indice" -> HojaIndice(va, { hoja = null }) { mando.a(it) }
    }
}

@Composable
private fun Modifier.safeDrawingArriba() = windowInsetsPadding(WindowInsets.safeDrawing.only(WindowInsetsSides.Top + WindowInsetsSides.Horizontal))

@Composable
private fun Modifier.safeDrawingAbajo() = windowInsetsPadding(WindowInsets.safeDrawing.only(WindowInsetsSides.Bottom + WindowInsetsSides.Horizontal))

@OptIn(ExperimentalMaterial3Api::class)
@Composable
private fun HojaAjustes(ajustes: LibrosAjustes, como: LibrosComo, conLetra: Boolean, cierra: () -> Unit, ajusta: (LibrosAjustes) -> Unit) {
    ModalBottomSheet(cierra, containerColor = color.card, contentColor = color.ink) {
        Column(Modifier.verticalScroll(rememberScrollState()).padding(horizontal = Medida.s3).padding(bottom = Medida.s4), Arrangement.spacedBy(Medida.s3)) {
            Column(verticalArrangement = Arrangement.spacedBy(Medida.s1)) {
                Etiqueta("Color")
                FlowRow(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                    listOf(null to "Como la app", "claro" to "Claro", "sepia" to "Sepia", "oscuro" to "Oscuro").forEach { (t, nombre) ->
                        Pildora(nombre, como.tema == t, Iconos.hecho, Role.RadioButton) { ajusta(ajustes.copy(tema = t)) }
                    }
                }
            }
            if (conLetra) Column(verticalArrangement = Arrangement.spacedBy(Medida.s1)) {
                Etiqueta("Tamaño de la letra")
                Row(horizontalArrangement = Arrangement.spacedBy(Medida.s3), verticalAlignment = Alignment.CenterVertically) {
                    Boton("A−", Modifier.semantics { contentDescription = "Letra más pequeña" }, ocupado = ajustes.letra <= 70) { ajusta(ajustes.copy(letra = ajustes.letra - 10)) }
                    Text("${ajustes.letra} %", style = Estilo.fila, color = color.ink)
                    Boton("A+", Modifier.semantics { contentDescription = "Letra más grande" }, ocupado = ajustes.letra >= 200) { ajusta(ajustes.copy(letra = ajustes.letra + 10)) }
                }
            }
        }
    }
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
private fun HojaIndice(va: LibrosLectura, cierra: () -> Unit, ve: (LibrosCapitulo) -> Unit) {
    val aqui = va.indice.indexOfFirst { it.a == va.capitulo }
    ModalBottomSheet(cierra, containerColor = color.card, contentColor = color.ink) {
        Text("Índice", Modifier.padding(horizontal = Medida.s3).semantics { heading() }, style = Estilo.seccion, color = color.ink)
        LazyColumn(Modifier.fillMaxWidth(), rememberLazyListState((aqui - 2).coerceAtLeast(0))) {
            items(va.indice) { c ->
                val esta = c.a == va.capitulo
                Box(
                    Modifier.fillMaxWidth().clickable(role = Role.Button) {
                        cierra()
                        ve(c)
                    }.heightIn(min = Medida.tap).padding(start = Medida.s3 + 16.dp * c.nivel.coerceAtMost(4), end = Medida.s3, top = 8.dp, bottom = 8.dp)
                        .semantics { if (esta) stateDescription = "Vas por aquí" },
                    Alignment.CenterStart,
                ) { Text(c.texto, style = Estilo.texto.copy(fontWeight = if (esta) FontWeight.Bold else FontWeight.Normal), color = if (esta) aspecto.accent else color.ink) }
            }
        }
    }
}
