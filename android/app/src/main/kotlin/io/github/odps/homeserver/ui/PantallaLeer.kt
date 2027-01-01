package io.github.odps.homeserver.ui

import android.content.Context
import androidx.activity.compose.BackHandler
import androidx.compose.animation.Crossfade
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyListScope
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.lazy.itemsIndexed
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.selection.selectableGroup
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.input.TextFieldState
import androidx.compose.foundation.text.input.clearText
import androidx.compose.foundation.text.input.rememberTextFieldState
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.SwipeToDismissBox
import androidx.compose.material3.SwipeToDismissBoxState
import androidx.compose.material3.SwipeToDismissBoxValue
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.produceState
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.saveable.rememberSaveableStateHolder
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.hapticfeedback.HapticFeedback
import androidx.compose.ui.hapticfeedback.HapticFeedbackType
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalFocusManager
import androidx.compose.ui.platform.LocalHapticFeedback
import androidx.compose.ui.semantics.CustomAccessibilityAction
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.clearAndSetSemantics
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.customActions
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.stateDescription
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.KeyboardCapitalization
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.compose.LocalLifecycleOwner
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import androidx.lifecycle.repeatOnLifecycle
import io.github.odps.homeserver.Tareas
import io.github.odps.homeserver.abre
import io.github.odps.homeserver.aplicacion
import io.github.odps.homeserver.comparte
import io.github.odps.homeserver.nucleo.Estado
import io.github.odps.homeserver.nucleo.Fallo
import io.github.odps.homeserver.nucleo.Guardado
import io.github.odps.homeserver.nucleo.Homeserver
import io.github.odps.homeserver.nucleo.Leer
import io.github.odps.homeserver.nucleo.LeerFila
import io.github.odps.homeserver.nucleo.LeerLista
import io.github.odps.homeserver.nucleo.LeerPorGuardar
import io.github.odps.homeserver.nucleo.LeerSitio
import io.github.odps.homeserver.nucleo.Rechazada
import io.github.odps.homeserver.nucleo.fallo
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch

private val RATOS = listOf(5, 15) // minutos que se tienen para leer
const val GUARDADOS_EN_LA_WEB = "Favoritos, etiquetas y buscar dentro de los textos"
private const val PARA_BUSCAR = 8 // con menos se ven de un vistazo

/** Lo que se hace con un artículo. En el ámbito de la app: no depende de seguir en la pantalla. */
class ManosLeer(val leer: Leer, private val ambito: CoroutineScope, private val contexto: Context, private val voz: Voz, private val toque: HapticFeedback) {
    fun haz(que: suspend () -> Unit) {
        ambito.launch { que() }
    }

    fun archiva(f: LeerFila) = cambia(f, "Archivado") { leer.archiva(f.id) }

    fun aPendientes(f: LeerFila) = cambia(f, "Otra vez en pendientes") { leer.aPendientes(f.id) }

    fun lee(f: LeerFila, leido: Boolean) = cambia(f, if (leido) "Marcado como leído" else "Marcado sin leer") { leer.lee(f.id, leido) }

    private fun cambia(f: LeerFila, dice: String, que: suspend () -> Unit) {
        toque.performHapticFeedback(HapticFeedbackType.ContextClick)
        haz(que)
        voz.di(dice, "Deshacer", { haz { leer.comoEstaba(f) } })
    }

    fun quita(f: LeerFila) {
        haz { leer.quita(f.id) }
        voz.di("Borrado", "Deshacer", { haz { if (!leer.noQuita(f.id)) voz.di("Ya se ha borrado: no se puede deshacer.") } })
    }

    fun descarta(p: LeerPorGuardar) = haz { if (!leer.noGuarda(p.enlace)) voz.di("Ya ha salido hacia tu servidor. Cuando salga en la lista, lo puedes borrar.") }

    /** false: no es un enlace, o no se ha podido; ya se ha dicho. */
    suspend fun guarda(nucleo: Homeserver, escrito: String): Boolean {
        val r = nucleo.guarda(enlaceEscrito(escrito), null)
        when (r.getOrNull()) {
            Guardado.GUARDADO -> voz.di("Guardado")
            Guardado.YA_ESTABA -> voz.di("Ya lo tenías guardado")
            Guardado.EN_COLA -> voz.di("Se guardará en cuanto responda tu servidor.")
            null -> voz.di(r.fallo()?.texto.orEmpty())
        }
        if (r.isFailure) return false
        Tareas.bajaLeer(contexto)
        haz { leer.lista.refresca() }
        return true
    }

    fun original(f: LeerFila) = contexto.abre(f.enlace, compartir = true)

    fun comparte(f: LeerFila) = contexto.comparte(f.titulo, f.enlace)
}

/** Suelta, para quien no la tiene dentro de Noticias. */
@Composable
fun PantallaLeer(nucleo: Homeserver, vuelve: () -> Unit) {
    var abierto by rememberSaveable { mutableStateOf<String?>(null) }
    Guardados(nucleo, abierto, { abierto = it }, vuelve)
}

/** Lo guardado o, con [abierto], uno para leerlo. [vuelve]: null dentro de Noticias, que ya lleva lo de arriba. */
@Composable
fun Guardados(nucleo: Homeserver, abierto: String?, abre: (String?) -> Unit, vuelve: (() -> Unit)?) {
    val leer = nucleo.leer
    val contexto = LocalContext.current
    val voz = LocalVoz.current
    val toque = LocalHapticFeedback.current
    val manos = remember(leer, contexto, voz, toque) { ManosLeer(leer, contexto.aplicacion.ambito, contexto, voz, toque) }
    val e = mira(leer.lista)
    AlVolverLaRed { leer.lista.refresca() }
    LaunchedEffect(leer) { leer.leeSitios() }
    LaunchedEffect(e.de) { manos.haz { leer.preparaTextos() } } // sigue aunque se cierre la pantalla: es para el metro
    MiraLoQueBaja(leer, e.valor?.pendientes.orEmpty().any { !it.listo && !it.fallido })

    // Se ha quitado, aquí o en otro sitio.
    val falta = abierto != null && e.valor?.filas?.none { it.id == abierto } == true
    LaunchedEffect(falta) { if (falta) abre(null) }
    BackHandler(abierto != null) { abre(null) }

    // Desde el widget. Antes de abrirlo hay que saber por dónde iba.
    val app = contexto.aplicacion
    val tocada by app.cosaTocada.collectAsStateWithLifecycle()
    LaunchedEffect(tocada) {
        val id = tocada?.takeIf { it.first == "leer" }?.second ?: return@LaunchedEffect
        leer.leeSitios()
        if (leer.lista.loGuardado()?.filas?.any { it.id == id } == true) abre(id)
        app.cosaTocada.value = null
    }

    val sitios = rememberSaveableStateHolder()
    Crossfade(abierto, animationSpec = corto(), label = "lector") { id ->
        if (id == null) sitios.SaveableStateProvider("lista") { ListaLeer(nucleo, e, manos, vuelve, abre) }
        else e.valor?.filas?.find { it.id == id }?.let { LectorLeer(it, manos) { abre(null) } }
    }
}

/** El servidor no avisa de que ya ha bajado una página: se le pregunta, cada vez con menos prisa. */
@Composable
private fun MiraLoQueBaja(leer: Leer, hay: Boolean) {
    val quien = LocalLifecycleOwner.current
    LaunchedEffect(hay, quien) {
        if (hay) quien.repeatOnLifecycle(Lifecycle.State.STARTED) {
            var espera = 4_000L
            while (true) {
                delay(espera)
                espera = (espera * 2).coerceAtMost(60_000)
                leer.lista.refresca()
            }
        }
    }
}

@Composable
private fun ListaLeer(nucleo: Homeserver, e: Estado<LeerLista>, manos: ManosLeer, vuelve: (() -> Unit)?, abre: (String) -> Unit) {
    val leer = manos.leer
    val web = web(nucleo)
    val v = e.valor
    val rechazadas by leer.rechazadas.collectAsStateWithLifecycle()
    val sitios by leer.sitios.collectAsStateWithLifecycle()
    var archivo by rememberSaveable { mutableStateOf(false) }
    var rato by rememberSaveable { mutableStateOf<Int?>(null) }
    val busca = rememberTextFieldState()
    val enlace = rememberTextFieldState()
    val foco = remember { FocusRequester() }
    val dedo = LocalFocusManager.current
    val ahora = ahora()
    val sinRed = e.fallo == Fallo.SinRed
    val enElMovil by produceState<Set<String>?>(null, sinRed, e.de) { value = if (sinRed) leer.enElMovil() else null }

    val todas = remember(v, archivo) { if (archivo) v?.archivo.orEmpty() else v?.pendientes.orEmpty() }
    val texto = busca.text.toString()
    // Una vez que sale, se queda: si no, al archivar la octava se movería todo bajo el dedo.
    var conBusca by rememberSaveable { mutableStateOf(false) }
    var buscando by rememberSaveable { mutableStateOf(false) }
    LaunchedEffect(todas.size) { if (todas.size >= PARA_BUSCAR) conBusca = true }
    val filas = remember(todas, texto, rato) { filtraLeer(todas, texto, rato) }
    val porGuardar = v?.porGuardar.orEmpty().takeIf { !archivo }.orEmpty()
    val hayMas = v != null && if (archivo) v.masArchivo else v.masPendientes

    Column(Modifier.fillMaxSize().imePadding()) {
        // Por qué se ve lo de antes va en su nota, con la hora.
        val comoVa = comoVa(leer, e.copy(fallo = null)).orEmpty()
        if (vuelve != null) {
            AltoApp("Guardados", comoVa, vuelve, GUARDADOS_EN_LA_WEB) { web.abre(app = "leer") }
            if (e.de != null) Row(Modifier.fillMaxWidth().padding(horizontal = Medida.s3).selectableGroup(), Arrangement.spacedBy(22.dp)) {
                Solapa("Pendientes", !archivo) { archivo = false }
                Solapa("Archivados", archivo) { archivo = true }
            }
            Linea()
        } else if (e.de != null) {
            // Debajo de las solapas de Noticias, otras iguales se confundían.
            FlowRow(Modifier.fillMaxWidth().padding(horizontal = Medida.s3).padding(top = if (bajo) 0.dp else Medida.s1).selectableGroup(), Arrangement.spacedBy(7.dp), itemVerticalAlignment = Alignment.CenterVertically) {
                Pildora("Pendientes", !archivo, papel = Role.RadioButton) { archivo = false }
                Pildora("Archivados", archivo, papel = Role.RadioButton) { archivo = true }
                if (comoVa.isNotEmpty()) Text(comoVa, Modifier.padding(start = 5.dp), style = Estilo.menor, color = color.muted)
            }
        }
        Tirable({ leer.lista.refresca() }, Modifier.weight(1f)) {
            // Cada una guarda por dónde iba.
            rememberSaveableStateHolder().SaveableStateProvider(archivo) {
                val lista = rememberLazyListState()
                DiceLoNoQuerido(rechazadas.size, lista)
                LazyColumn(Modifier.fillMaxSize(), lista) {
                    item("alto") {
                        Column(Modifier.padding(horizontal = Medida.s3)) {
                            if (e.de != null) NotaVieja(e, ahora, Modifier.padding(top = Medida.s3))
                            if (!archivo && v != null && v.pendientes.isNotEmpty()) CuantoHay(v, sitios)
                            if (!archivo && e.de != null) GuardaEnlace(enlace, nucleo, manos)
                            // Plegado, como en la web: dos cajas seguidas se confunden, y lo guardado quedaría a media pantalla.
                            if (conBusca) {
                                Plegable("Buscar", buscando, Modifier.padding(top = Medida.s1)) {
                                    buscando = !buscando
                                    if (!buscando) busca.clearText()
                                }
                                if (buscando) {
                                    Caja(busca, foco, "Título, sitio o extracto", Modifier.padding(bottom = Medida.s1).fillMaxWidth(), nombre = "Buscar por título, sitio o extracto", alIntro = { dedo.clearFocus() })
                                    SacaElTeclado(foco)
                                }
                            }
                        }
                    }
                    // Aparte, que corre de borde a borde.
                    if (todas.any { it.minutos > 0 } || rato != null) item("rato") { CuantoTengo(rato) { rato = it } }
                    sinMandar(rechazadas, porGuardar, manos)
                    when {
                        e.de == null && e.fallo == Fallo.ServidorAnterior -> dentro("anterior") { ServidorAnterior("leer", web) }
                        e.de == null && e.fallo != null && !e.cargando -> dentro("mal") {
                            Vacio("Lo guardado no ha llegado", texto = e.fallo!!.texto, boton = "Probar otra vez") { manos.haz { leer.lista.refresca() } }
                        }
                        e.de == null -> dentro("espera") { Esperando() }
                        todas.isEmpty() && archivo -> dentro("vacio") { Vacio("Aquí queda lo que archivas al terminar", boton = "Ver pendientes") { archivo = false } }
                        todas.isEmpty() && porGuardar.isEmpty() -> dentro("vacio") {
                            // El botón es el de arriba: guardar un enlace.
                            Vacio(if (v!!.archivo.isEmpty()) "Pega un enlace, o comparte una página desde cualquier app" else "Nada por leer")
                        }
                        filas.isEmpty() && todas.isNotEmpty() -> dentro("nada") {
                            Vacio(if (texto.isBlank()) "Nada tan corto" else "No ha salido nada", boton = "Ver todo") {
                                rato = null
                                busca.clearText()
                            }
                        }
                    }
                    itemsIndexed(filas, { _, f -> f.id }, { _, _ -> "fila" }) { i, f ->
                        Desliza(if (f.archivado) "A pendientes" else "Archivar", { if (f.archivado) manos.aPendientes(f) else manos.archiva(f) }, Modifier.seMueve(this)) {
                            UnaDeLeer(f, sitios[f.id], enElMovil?.contains(f.id) == false, i == filas.lastIndex, manos) { abre(f.id) }
                        }
                    }
                    if (hayMas) item("mas $archivo ${todas.size}") { TraeMas(leer, archivo, aMano = filas.size < todas.size) }
                    item("pie") { Spacer(Modifier.height(Medida.s5)) }
                }
            }
        }
    }
}

private fun LazyListScope.dentro(clave: String, que: @Composable () -> Unit) = item(clave) { Box(Modifier.padding(horizontal = Medida.s3)) { que() } }

/** Lo que se haya copiado, a mano: compartir desde otra app no siempre se puede. */
@Composable
private fun GuardaEnlace(enlace: TextFieldState, nucleo: Homeserver, manos: ManosLeer) {
    val foco = remember { FocusRequester() }
    val dedo = LocalFocusManager.current
    var ocupado by remember { mutableStateOf(false) }
    fun guarda() {
        val escrito = enlace.text.toString()
        if (escrito.isNotBlank() && !ocupado) {
            ocupado = true
            manos.haz {
                try {
                    if (manos.guarda(nucleo, escrito) && enlace.text.toString() == escrito) {
                        enlace.clearText()
                        dedo.clearFocus()
                    }
                } finally {
                    ocupado = false
                }
            }
        }
    }
    CajaConMas(enlace, foco, "Pega aquí un enlace", "Guardar el enlace", Modifier.padding(top = Medida.s3), nombre = "Enlace para guardar", mayusculas = KeyboardCapitalization.None, ocupado = ocupado) { guarda() }
}

@Composable
private fun CuantoTengo(rato: Int?, tengo: (Int?) -> Unit) = Row(
    Modifier.padding(top = Medida.s2).fillMaxWidth().horizontalScroll(rememberScrollState()).padding(horizontal = Medida.s3).selectableGroup(), Arrangement.spacedBy(7.dp),
) {
    Pildora("Todo", rato == null, papel = Role.RadioButton) { tengo(null) }
    RATOS.forEach { n -> Pildora("Hasta $n min", rato == n, papel = Role.RadioButton) { tengo(n) } }
}

/** Lo que manda aquí: el tiempo que piden las que esperan. */
@Composable
private fun CuantoHay(v: LeerLista, sitios: Map<String, LeerSitio>) {
    val minutos = v.pendientes.filter { !it.leido }.sumOf { quedaPorLeer(it.minutos, sitios[it.id]?.parte) }
    val titulo = when {
        v.sinLeer == 0 -> "Todo leído"
        minutos == 0 -> porLeer(v.sinLeer)
        else -> "${if (v.masPendientes) "Más de " else ""}${duraLeer(minutos)} de lectura"
    }
    Column(Modifier.padding(top = aire, bottom = Medida.s1)) {
        Manda(titulo, Modifier.semantics { heading() })
        if (v.sinLeer > 0 && minutos > 0) Text(porLeer(v.sinLeer), style = Estilo.menor, color = color.muted)
    }
}

private fun LazyListScope.sinMandar(rechazadas: List<Rechazada>, porGuardar: List<LeerPorGuardar>, manos: ManosLeer) {
    items(rechazadas, { "r ${it.clave}" }) { r ->
        Column(Modifier.seMueve(this).padding(horizontal = Medida.s3)) {
            NoQuerida(manos.leer.nombreDe(r), r.motivo, { manos.haz { manos.leer.reintenta(r.clave) } }, { manos.haz { manos.leer.descarta(r.clave) } })
            Linea()
        }
    }
    items(porGuardar, { "g ${it.enlace}" }) { p ->
        Column(Modifier.seMueve(this).padding(horizontal = Medida.s3)) {
            Column(Modifier.padding(vertical = 14.dp), Arrangement.spacedBy(3.dp)) {
                Text(p.titulo ?: p.enlace, style = Estilo.titular, color = color.ink, maxLines = 2, overflow = TextOverflow.Ellipsis)
                Text(if (p.saliendo) "Guardándose en tu servidor" else "Se guardará cuando haya red", style = Estilo.menor, color = color.muted)
                if (!p.saliendo) Boton("Descartar", Modifier.padding(top = Medida.s1)) { manos.descarta(p) }
            }
            Linea()
        }
    }
}

@Composable
private fun UnaDeLeer(f: LeerFila, sitio: LeerSitio?, sinTexto: Boolean, ultima: Boolean, manos: ManosLeer, abre: () -> Unit) {
    val grande = letraGrande
    val queda = quedaPorLeer(f.minutos, sitio?.parte)
    val dura = when {
        f.fallido -> "No se ha podido leer"
        !f.listo -> "Tu servidor la está bajando"
        f.minutos == 0 -> null
        sitio != null -> "${faltaLeer(queda)} de ${duraLeer(f.minutos)}"
        else -> "${duraLeer(f.minutos)} de lectura"
    }
    Column(
        Modifier.fillMaxWidth().clickable(onClickLabel = "Leer", onClick = abre).semantics {
            stateDescription = if (f.leido) "Leído" else "Sin leer"
            customActions = listOf(CustomAccessibilityAction(if (f.archivado) "Volver a pendientes" else "Archivar") {
                if (f.archivado) manos.aPendientes(f) else manos.archiva(f)
                true
            })
        }.padding(start = Medida.s3, end = 4.dp),
    ) {
        Row(Modifier.padding(top = 14.dp, bottom = 14.dp)) {
            if (!grande) Minutos(f, queda, sitio?.parte)
            Column(Modifier.weight(1f), Arrangement.spacedBy(4.dp)) {
                Text(
                    f.titulo, style = if (f.leido) Estilo.titular.copy(fontWeight = FontWeight.Normal) else Estilo.titular,
                    color = if (f.leido) color.muted else color.ink, maxLines = if (grande) 5 else 2, overflow = TextOverflow.Ellipsis,
                )
                // El número grande ya lo dice; para TalkBack y con la letra muy grande, aquí en palabras.
                val aLaVista = listOfNotNull(f.sitio.takeIf { it.isNotEmpty() && it != f.titulo }, dura.takeIf { grande || !f.listo }, "sin bajar al móvil".takeIf { sinTexto && f.listo })
                Text(
                    aLaVista.joinToString(" · "), Modifier.semantics { contentDescription = listOfNotNull(f.sitio.ifEmpty { null }, dura, "sin bajar al móvil".takeIf { sinTexto && f.listo }).joinToString(", ") },
                    style = Estilo.menor.copy(fontWeight = FontWeight.Medium), color = if (f.fallido) color.warn else color.muted,
                )
            }
            MenuLeer(f, manos, enElLector = false)
        }
        if (!ultima) Linea(Modifier.padding(end = 12.dp))
    }
}

/** Lo que se tarda, en grande: es lo que se mira para elegir. Si está empezado, lo que falta. */
@Composable
private fun Minutos(f: LeerFila, queda: Int, parte: Float?) {
    val tinta = if (f.leido || !f.listo) color.muted else aspecto.accent
    Column(Modifier.width(54.dp * crece).padding(end = 10.dp).clearAndSetSemantics {}) {
        Text(if (f.listo && queda > 0) "$queda" else "–", style = Estilo.portada, color = tinta, maxLines = 1, softWrap = false, overflow = TextOverflow.Visible)
        if (f.listo && queda > 0) Text("min", style = Estilo.menor, color = color.muted)
        if (parte != null) AvanceLeer({ parte }, Modifier.padding(top = 6.dp))
    }
}

@Composable
fun MenuLeer(f: LeerFila, manos: ManosLeer, enElLector: Boolean) {
    var menu by remember { mutableStateOf(false) }
    Box {
        BotonIcono(Iconos.puntos, if (enElLector) "Más opciones" else "Opciones de ${f.titulo}", tinta = if (enElLector) color.ink2 else color.muted) { menu = true }
        DropdownMenu(menu, { menu = false }, shape = RoundedCornerShape(Medida.r), containerColor = color.card) {
            @Composable
            fun Una(texto: String, tinta: Color = color.ink, haz: () -> Unit) = DropdownMenuItem({ Text(texto, style = Estilo.texto, color = tinta) }, {
                menu = false
                haz()
            })
            Una(if (f.leido) "Marcar sin leer" else "Marcar como leído") { manos.lee(f, !f.leido) }
            if (!enElLector) Una(if (f.archivado) "Volver a pendientes" else "Archivar") { if (f.archivado) manos.aPendientes(f) else manos.archiva(f) }
            Una("Abrir el original") { manos.original(f) }
            if (!enElLector) Una("Compartir") { manos.comparte(f) }
            Una("Borrar", color.danger) { manos.quita(f) }
        }
    }
}

/** Deslizar la fila a un lado u otro. */
@Composable
private fun Desliza(dice: String, haz: () -> Unit, modifier: Modifier, dentro: @Composable () -> Unit) {
    // Sin rememberSaveable: al deshacer, la fila vuelve en su sitio y no deslizada.
    val e = remember { SwipeToDismissBoxState(SwipeToDismissBoxValue.Settled) { it * .4f } }
    val ambito = rememberCoroutineScope()
    // SwipeToDismissBox repite onDismiss si le llega otro: que sea siempre el mismo.
    val hace by rememberUpdatedState(haz)
    SwipeToDismissBox(
        e, modifier = modifier,
        backgroundContent = {
            Box(
                Modifier.fillMaxSize().background(aspecto.accentSoft).padding(horizontal = 22.dp).clearAndSetSemantics {},
                if (e.dismissDirection == SwipeToDismissBoxValue.StartToEnd) Alignment.CenterStart else Alignment.CenterEnd,
            ) { Text(dice, style = Estilo.boton, color = aspecto.accent) }
        },
        onDismiss = {
            hace()
            ambito.launch {
                delay(1_000) // si aún está aquí, es que ha vuelto
                e.snapTo(SwipeToDismissBoxValue.Settled)
            }
        },
    ) { Box(Modifier.fillMaxWidth().background(color.paper)) { dentro() } }
}

/** Al llegar abajo se trae solo. [aMano]: con un filtro siempre se ve el final, y bajaría todas seguidas. */
@Composable
private fun TraeMas(leer: Leer, archivo: Boolean, aMano: Boolean) {
    var parada by remember { mutableStateOf(aMano) }
    LaunchedEffect(parada) { if (!parada) parada = !leer.mas(archivo) }
    Box(Modifier.fillMaxWidth().padding(Medida.s3), Alignment.Center) {
        if (parada) Boton("Ver más") { parada = false } else Text("Trayendo más…", style = Estilo.menor, color = color.muted)
    }
}
