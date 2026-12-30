package io.github.odps.homeserver.ui

import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.animateColorAsState
import androidx.compose.animation.core.Animatable
import androidx.compose.animation.expandVertically
import androidx.compose.animation.shrinkVertically
import androidx.compose.foundation.Canvas
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyListScope
import androidx.compose.foundation.lazy.itemsIndexed
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.foundation.selection.toggleable
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.input.clearText
import androidx.compose.foundation.text.input.rememberTextFieldState
import androidx.compose.material3.Icon
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.key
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
import androidx.compose.ui.draw.drawWithContent
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.geometry.CornerRadius
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Path
import androidx.compose.ui.graphics.PathMeasure
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.graphics.StrokeJoin
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.graphics.drawscope.clipRect
import androidx.compose.ui.hapticfeedback.HapticFeedback
import androidx.compose.ui.hapticfeedback.HapticFeedbackType
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalFocusManager
import androidx.compose.ui.platform.LocalHapticFeedback
import androidx.compose.ui.platform.LocalSoftwareKeyboardController
import androidx.compose.ui.platform.LocalView
import androidx.compose.ui.platform.LocalWindowInfo
import androidx.compose.ui.semantics.LiveRegionMode
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.hideFromAccessibility
import androidx.compose.ui.semantics.liveRegion
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.KeyboardCapitalization
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextDecoration
import androidx.compose.ui.text.withStyle
import androidx.compose.ui.unit.dp
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.compose.LifecycleEventEffect
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import io.github.odps.homeserver.CompraTocada
import io.github.odps.homeserver.aplicacion
import io.github.odps.homeserver.nucleo.Compra
import io.github.odps.homeserver.nucleo.Cosa
import io.github.odps.homeserver.nucleo.Fallo
import io.github.odps.homeserver.nucleo.Homeserver
import io.github.odps.homeserver.nucleo.Lista
import io.github.odps.homeserver.nucleo.PorMandar
import io.github.odps.homeserver.nucleo.SeccionCompra
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.launch

private const val SE_QUEDA = 2_000L // lo tachado, bajo el dedo, antes de bajar

/** Lo que se hace con la lista. En el ámbito de la app: no depende de seguir en la pantalla. */
private class ManosCompra(private val compra: Compra, private val ambito: CoroutineScope, private val toque: HapticFeedback, val abre: (String) -> Unit) {
    fun haz(que: suspend () -> Unit) {
        ambito.launch { que() }
    }

    fun marca(id: String, hecha: Boolean) {
        toque.performHapticFeedback(HapticFeedbackType.ContextClick)
        haz { compra.marca(id, hecha) }
    }

    fun entendido(id: String) = haz { compra.entendido(id) }

    fun quita(id: String) = haz { compra.quita(id) }

    fun reintenta(id: String) = haz { compra.reintenta(id) }

    fun anadeNombre(nombre: String) {
        toque.performHapticFeedback(HapticFeedbackType.ContextClick)
        haz { compra.anadeNombre(nombre) }
    }
}

@Composable
fun PantallaCompra(nucleo: Homeserver, vuelve: () -> Unit) {
    val app = LocalContext.current.aplicacion
    val compra = nucleo.compra
    val e = mira(compra)
    AlVolverLaRed { compra.refresca() }
    val v = e.valor
    val web = web(nucleo)
    val voz = LocalVoz.current
    val aqui = rememberCoroutineScope()
    val toque = LocalHapticFeedback.current
    var cambiando by rememberSaveable { mutableStateOf<String?>(null) }
    val manos = remember(compra, toque) { ManosCompra(compra, app.ambito, toque) { cambiando = it } }
    val texto = rememberTextFieldState()
    val foco = remember { FocusRequester() }
    // Si sigue en la caja, Android saca el teclado al volver, y tapa la lista a quien viene a tachar.
    val enfocado = LocalFocusManager.current
    LifecycleEventEffect(Lifecycle.Event.ON_PAUSE) { enfocado.clearFocus() } // en ON_STOP ya no se esconde bien, y al volver se pierde el primer «atrás»
    val teclado = LocalSoftwareKeyboardController.current
    val lista = rememberLazyListState()
    var pregunta by rememberSaveable { mutableStateOf(false) }
    var fin by rememberSaveable { mutableIntStateOf(0) } // cuántas eran, al acabar con todo

    val abajo = seQueda(v) { mueven ->
        snapshotFlow { lista.isScrollInProgress }.first { !it } // moverla ahora la pararía bajo el dedo
        // La lista sigue a la primera fila que se ve: si es de las que se mueven, se iría con ella.
        if (lista.layoutInfo.visibleItemsInfo.any { it.index == lista.firstVisibleItemIndex && it.key in mueven }) {
            lista.requestScrollToItem(lista.firstVisibleItemIndex, lista.firstVisibleItemScrollOffset)
        }
    }
    val vacia = v != null && v.porMandar.isEmpty() && v.secciones.all { it.cosas.isEmpty() }
    LaunchedEffect(vacia) { if (!vacia) fin = 0 }

    val enElCarro = v?.enElCarro ?: 0
    val vista = LocalView.current
    DisposableEffect(enElCarro > 0) {
        vista.keepScreenOn = enElCarro > 0
        onDispose { vista.keepScreenOn = false }
    }

    fun anade() {
        if (texto.text.isBlank()) return
        val escrito = texto.text.toString()
        texto.clearText()
        manos.haz { compra.anade(escrito) }
        lista.requestScrollToItem(0) // ahí sale, hasta que se sabe su sección
    }
    fun termina() {
        pregunta = false
        if (v == null) return
        if (v.faltan == 0 && v.porMandar.none { it.motivo != null }) fin = enElCarro
        else voz.di(if (enElCarro == 1) "1 cosa comprada. El resto sigue en la lista." else "$enElCarro cosas compradas. El resto sigue en la lista.")
        manos.haz {
            compra.termina()
            compra.refresca() // las sugerencias cambian con cada compra
        }
    }

    val anterior = e.fallo == Fallo.ServidorAnterior && e.de == null
    DesdeElMas(foco.takeIf { !anterior })
    Column(Modifier.fillMaxSize().imePadding()) {
        AltoApp(
            "Compra", listOfNotNull(v?.takeIf { e.de != null }?.let { porComprar(it.faltan, it.enElCarro) }, comoVa(compra.cambios.collectAsStateWithLifecycle().value, e)).joinToString(" · "), vuelve,
            enLaWeb = "Vaciar la lista y ordenar las secciones",
        ) { web.abre(app = "compra") }
        if (!anterior) CajaConMas(
            texto, foco, if (vacia) "leche, 2 kg de patatas y pan" else "Añadir a la lista", "Añadir", Modifier.padding(horizontal = Medida.s3).padding(bottom = Medida.s2),
            nombre = "Qué hay que comprar", mayusculas = KeyboardCapitalization.None,
        ) { anade() }
        Linea()
        Tirable({ compra.refresca() }, Modifier.weight(1f)) {
            LazyColumn(Modifier.fillMaxSize(), lista, contentPadding = PaddingValues(horizontal = Medida.s3)) {
                item("alto") { Spacer(Modifier.height(Medida.s2)) } // siempre el primero: lo nuevo entra debajo, a la vista
                if (v != null && v.sinJuntar.isNotEmpty()) sinJuntar(v, manos)
                if (v != null && v.porMandar.isNotEmpty()) porMandar(v.porMandar, manos)
                when {
                    anterior -> item("anterior") {
                        ServidorAnterior("compra", web)
                    }
                    e.de == null && e.fallo != null && !e.cargando -> item("mal") {
                        Vacio("La lista no ha llegado", texto = e.fallo!!.texto, boton = "Probar otra vez") { aqui.launch { compra.refresca() } }
                    }
                    e.de == null -> item("espera") { Esperando() }
                    vacia && fin > 0 -> item("fin") { Fin(fin) }
                    else -> {
                        if (vacia) item("vacia") {
                            Vacio("La lista está vacía", boton = "Apuntar algo") {
                                foco.requestFocus()
                                teclado?.show()
                            }
                        }
                        secciones(v!!, abajo, manos)
                        sugerencias(v, manos)
                    }
                }
                item("pie") { Spacer(Modifier.height(Medida.s4)) }
            }
        }
        val ultimas = remember { intArrayOf(0) }.also { if (enElCarro > 0) it[0] = enElCarro } // para cuando se va
        AnimatedVisibility(enElCarro > 0 && !escribiendo, enter = expandVertically(corto()), exit = shrinkVertically(corto(120))) {
            BotonAlPie("He terminado · ${ultimas[0]} en el carro") { if (v != null && v.faltan > 0) pregunta = true else termina() }
        }
    }

    if (pregunta && v != null) Confirma("¿Has terminado?", quedan(v.faltan), "He terminado", { pregunta = false }, "Seguir comprando", Clase.PRINCIPAL) { termina() }

    // Tras matar Android la app, hasta leer la lista del disco no se sabe si aún está.
    cambiando?.takeIf { v != null || !e.cargando }?.let { id ->
        key(id) {
            // Como estaba al abrirla: si mientras tanto llega al servidor, no se pierde lo que se escribe.
            val cosa = remember { v?.secciones?.firstNotNullOfOrNull { s -> s.cosas.find { it.id == id } } }
            val suelta = remember { v?.porMandar?.find { it.id == id } }
            val cierra = { cambiando = null }
            when {
                cosa != null -> HojaCosa(
                    cosa, v?.secciones.orEmpty(), cierra,
                    guarda = { c -> manos.haz { compra.cambia(id, c.nombre, c.cantidad, c.nota, c.seccion) } }, quita = { manos.quita(id) },
                )
                suelta != null -> HojaPorMandar(suelta, cierra, guarda = { t -> if (t != suelta.texto) manos.haz { compra.corrige(id, t) } }, quita = { manos.quita(id) })
                else -> LaunchedEffect(Unit) { cierra() } // ya no está
            }
        }
    }
}

/**
 * Las que ya se enseñan al final de su sección. Lo recién tachado se queda en su sitio hasta que
 * se deja de tachar un momento, o hasta volver a la pantalla. [antes]: justo antes de mover esas.
 */
@Composable
private fun seQueda(v: Lista?, antes: suspend (Set<String>) -> Unit): Set<String> {
    val hechas = remember(v) { v?.secciones.orEmpty().flatMap { s -> s.cosas.filter { it.hecha }.map { it.id } }.toSet() }
    var abajo by remember(v == null) { mutableStateOf(hechas) }
    LaunchedEffect(hechas) {
        if (abajo == hechas) return@LaunchedEffect
        delay(SE_QUEDA)
        antes((hechas - abajo) + (abajo - hechas))
        abajo = hechas
    }
    LifecycleEventEffect(Lifecycle.Event.ON_START) { abajo = hechas }
    return abajo
}

/** El «+» del widget: a escribir, en cuanto la ventana puede sacar el teclado. */
@Composable
private fun DesdeElMas(foco: FocusRequester?) {
    val app = LocalContext.current.aplicacion
    val tocada by app.compraTocada.collectAsStateWithLifecycle()
    val ventana = LocalWindowInfo.current
    val teclado = LocalSoftwareKeyboardController.current
    LaunchedEffect(tocada) {
        if (tocada != CompraTocada.ANADIR) return@LaunchedEffect
        snapshotFlow { ventana.isWindowFocused }.first { it }
        foco?.requestFocus()
        teclado?.show()
        app.compraTocada.value = null
    }
}

/** Una sola tarjeta, con una tira por sección: cada fila dibuja su trozo. */
private fun LazyListScope.secciones(v: Lista, abajo: Set<String>, manos: ManosCompra) {
    val llenas = v.secciones.filter { it.cosas.isNotEmpty() }
    llenas.forEachIndexed { n, s ->
        item("s ${s.clave}", "seccion") { TiraSeccion(s, Modifier.seMueve(this).trozo(primero = n == 0)) }
        itemsIndexed(colocadas(s.cosas, abajo), { _, c -> c.id }, { _, _ -> "cosa" }) { i, c ->
            val ultima = i == s.cosas.lastIndex
            UnaCosa(c, ultima, manos, Modifier.seMueve(this).trozo(ultimo = ultima && n == llenas.lastIndex))
        }
    }
}

@Composable
private fun Modifier.trozo(primero: Boolean = false, ultimo: Boolean = false): Modifier {
    val fondo = color.card
    val borde = color.rule
    val r = if (primero || ultimo) Medida.r else 0.dp
    val forma = RoundedCornerShape(if (primero) r else 0.dp, if (primero) r else 0.dp, if (ultimo) r else 0.dp, if (ultimo) r else 0.dp)
    return clip(forma).background(fondo).drawWithContent {
        drawContent()
        // El marco sigue por fuera donde la tarjeta sigue.
        val raya = 1.dp.toPx()
        val redonda = Medida.r.toPx()
        val sube = if (primero) 0f else 2 * redonda
        val baja = if (ultimo) 0f else 2 * redonda
        clipRect {
            drawRoundRect(borde, Offset(raya / 2, raya / 2 - sube), Size(size.width - raya, size.height - raya + sube + baja), CornerRadius(redonda), Stroke(raya))
        }
    }
}

@Composable
private fun TiraSeccion(s: SeccionCompra, modifier: Modifier) {
    val faltan = s.cosas.count { !it.hecha }
    Row(
        modifier.fillMaxWidth().background(color.ruleSoft).heightIn(min = 28.dp).padding(horizontal = 12.dp, vertical = 4.dp).semantics(mergeDescendants = true) { heading() },
        Arrangement.spacedBy(8.dp), Alignment.CenterVertically,
    ) {
        Text(s.nombre, Modifier.weight(1f), style = Estilo.menor.copy(fontWeight = FontWeight.Bold), color = color.ink2)
        if (faltan > 0) Text("$faltan", Modifier.semantics { contentDescription = "$faltan por comprar" }, style = Estilo.menor.copy(fontFeatureSettings = "tnum"), color = color.ink2)
    }
}

@Composable
private fun UnaCosa(c: Cosa, ultima: Boolean, manos: ManosCompra, modifier: Modifier) = Column(modifier) {
    val tinta by animateColorAsState(if (c.hecha) color.muted else color.ink, corto(), label = "tinta")
    val acento = if (c.hecha) color.muted else aspecto.accent
    val suya = Estilo.cuerpo.copy(fontWeight = FontWeight.Bold, fontFeatureSettings = "tnum")
    val aparte = !letraGrande && (c.cantidad?.length ?: 0) <= 14 // la larga, seguida: al lado no dejaría sitio al nombre
    Fila(c.hecha, { manos.marca(c.id, it) }, c.nombre, { manos.abre(c.id) }, alFinal = { if (aparte) c.cantidad?.let { Text(it, style = suya, color = acento) } }) {
        Text(
            buildAnnotatedString {
                withStyle(SpanStyle(textDecoration = if (c.hecha) TextDecoration.LineThrough else null)) { append(c.nombre.mayuscula()) }
                if (!aparte) c.cantidad?.let {
                    append("  ")
                    withStyle(SpanStyle(acento, suya.fontSize, suya.fontWeight)) { append(it) }
                }
            },
            style = nombreCosa, color = tinta,
        )
        val pie = listOfNotNull(c.nota, c.de)
        if (pie.isNotEmpty()) Text(pie.joinToString(" · "), style = Estilo.menor, color = color.muted)
    }
    if (!ultima) Linea()
}

private val nombreCosa = Estilo.fila.copy(fontWeight = FontWeight.Medium)

/** Lo que se apuntó y ya estaba con otra cantidad u otra nota: no se ha guardado, y se decide aquí. */
private fun LazyListScope.sinJuntar(v: Lista, manos: ManosCompra) {
    item("s sin juntar", "seccion") { Cabecera("Ya estaba en la lista", Modifier.seMueve(this)) }
    val suyas = v.sinJuntar.groupBy { it.cosa }.entries.toList()
    itemsIndexed(suyas, { _, x -> "sin juntar ${x.key}" }, { _, _ -> "sin juntar" }) { i, (id, que) ->
        val c = v.secciones.firstNotNullOfOrNull { s -> s.cosas.find { it.id == id } } ?: return@itemsIndexed
        Column(Modifier.seMueve(this).fillMaxWidth().padding(vertical = 10.dp), Arrangement.spacedBy(3.dp)) {
            Text(yaEstaba(c), style = nombreCosa, color = color.ink)
            Text(noJuntado(que), style = Estilo.menor, color = color.ink2)
            Botones {
                Boton("Cambiar") { manos.abre(id) }
                Boton("Está bien así") { manos.entendido(id) }
            }
        }
        if (i < suyas.lastIndex) Linea()
    }
}

private fun LazyListScope.porMandar(suyas: List<PorMandar>, manos: ManosCompra) {
    item("s", "seccion") { Cabecera("Por mandar", Modifier.seMueve(this)) }
    itemsIndexed(suyas, { _, p -> p.id }, { _, p -> if (p.motivo == null) "suelta" else "rechazada" }) { i, p ->
        UnaSuelta(p, i == suyas.lastIndex, manos, Modifier.seMueve(this))
    }
}

@Composable
private fun UnaSuelta(p: PorMandar, ultima: Boolean, manos: ManosCompra, modifier: Modifier) = Column(modifier) {
    val motivo = p.motivo
    if (motivo == null) {
        Fila(p.hecha, { manos.marca(p.id, it) }, p.texto, { manos.abre(p.id) }) {
            Text(
                p.texto, style = nombreCosa.copy(textDecoration = if (p.hecha) TextDecoration.LineThrough else null),
                color = if (p.hecha) color.muted else color.ink,
            )
        }
    } else {
        NoQuerida(p.texto, motivo, { manos.reintenta(p.id) }, { manos.quita(p.id) }) { manos.abre(p.id) }
    }
    if (!ultima) Linea()
}

/** Toda ella es la casilla, menos el botón del final. */
@Composable
private fun Fila(hecha: Boolean, marca: (Boolean) -> Unit, nombre: String, cambia: () -> Unit, alFinal: @Composable () -> Unit = {}, dentro: @Composable () -> Unit) {
    Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically) {
        Row(
            Modifier.weight(1f).clip(RoundedCornerShape(Medida.rS)).toggleable(hecha, role = Role.Checkbox, onValueChange = marca)
                .heightIn(min = 52.dp).padding(start = 12.dp, top = 7.dp, bottom = 7.dp),
            Arrangement.spacedBy(12.dp), Alignment.CenterVertically,
        ) {
            val lleno by animateColorAsState(if (hecha) aspecto.accent else color.card, corto(120), label = "casilla")
            val forma = RoundedCornerShape(7.dp)
            Box(Modifier.size(24.dp * crece).background(lleno, forma).border(2.dp, if (hecha) aspecto.accent else color.field, forma), Alignment.Center) {
                if (hecha) Icon(Iconos.hecho, null, Modifier.size(18.dp * crece), aspecto.accentInk)
            }
            Column(Modifier.weight(1f), Arrangement.spacedBy(1.dp)) { dentro() }
            alFinal()
        }
        BotonIcono(Iconos.puntos, "Cambiar $nombre", tinta = color.muted, onClick = cambia)
    }
}

private fun LazyListScope.sugerencias(v: Lista, manos: ManosCompra) {
    if (v.seAcaba.isNotEmpty()) {
        item("s acaba", "siempre") {
            Pastillas("Se te estará acabando", Modifier.seMueve(this)) {
                v.seAcaba.forEach { x -> key(x.nombre) { Sugerencia(x.nombre.mayuscula(), "hace ${enDias(x.hace)}", cadaCuanto(x)) { manos.anadeNombre(x.nombre) } } }
            }
        }
    }
    if (v.deSiempre.isNotEmpty()) item("s siempre", "siempre") {
        Pastillas("Lo de siempre", Modifier.seMueve(this)) {
            v.deSiempre.forEach { x -> key(x.nombre) { Sugerencia(x.nombre.mayuscula()) { manos.anadeNombre(x.nombre) } } }
        }
    }
}

@Composable
private fun Pastillas(titulo: String, modifier: Modifier, dentro: @Composable () -> Unit) = Column(modifier) {
    Cabecera(titulo, Modifier)
    FlowRow(Modifier.padding(top = Medida.s1), Arrangement.spacedBy(7.dp)) { dentro() }
}

@Composable
private fun Sugerencia(nombre: String, hace: String? = null, dicho: String? = null, anade: () -> Unit) {
    Box(
        Modifier.semantics(mergeDescendants = true) { if (dicho != null) contentDescription = "$nombre. $dicho" }.heightIn(min = Medida.tap).clip(CircleShape).clickable(role = Role.Button, onClickLabel = "Añadir", onClick = anade)
            .padding(vertical = 3.dp), // con la letra grande, que no se toquen
        Alignment.Center,
    ) {
        Row(
            Modifier.background(color.card, CircleShape).border(1.dp, color.rule, CircleShape).padding(start = 10.dp, end = 14.dp, top = 9.dp, bottom = 9.dp),
            Arrangement.spacedBy(6.dp), Alignment.CenterVertically,
        ) {
            Icon(Iconos.mas, null, Modifier.size(16.dp * crece), aspecto.accent)
            Text(nombre, style = Estilo.cuerpo, color = color.ink)
            if (hace != null) Text(hace, Modifier.semantics { hideFromAccessibility() }, style = Estilo.menor, color = color.muted)
        }
    }
}

/** Todo comprado: una marca que se dibuja sola, una vez. */
@Composable
private fun Fin(cuantas: Int) {
    val traza = remember { Animatable(0f) }
    LaunchedEffect(Unit) { traza.animateTo(1f, corto(600)) }
    Column(
        Modifier.fillMaxWidth().padding(vertical = 64.dp).semantics(mergeDescendants = true) { liveRegion = LiveRegionMode.Polite },
        Arrangement.spacedBy(Medida.s2), Alignment.CenterHorizontally,
    ) {
        val tinta = aspecto.accent
        val marca = remember { Path() }
        val trozo = remember { Path() }
        val regla = remember { PathMeasure() }
        Canvas(Modifier.padding(bottom = Medida.s2).size(84.dp).background(aspecto.accentSoft, CircleShape)) {
            val u = size.width / 24
            marca.rewind()
            listOf(Offset(7.2f, 12.6f), Offset(10.6f, 16f), Offset(17f, 8.6f)).forEachIndexed { i, p ->
                if (i == 0) marca.moveTo(p.x * u, p.y * u) else marca.lineTo(p.x * u, p.y * u)
            }
            regla.setPath(marca, false)
            trozo.rewind()
            regla.getSegment(0f, regla.length * traza.value, trozo, true)
            drawPath(trozo, tinta, style = Stroke(1.5f * u, cap = StrokeCap.Round, join = StrokeJoin.Round))
        }
        Text("Todo comprado", Modifier.semantics { heading() }, style = Estilo.portada, color = color.ink, textAlign = TextAlign.Center)
        Text(finDeLaCompra(cuantas), style = Estilo.texto, color = color.ink2, textAlign = TextAlign.Center)
    }
}
