package io.github.odps.homeserver.ui

import androidx.compose.animation.animateColorAsState
import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.foundation.Canvas
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.combinedClickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.isImeVisible
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyListScope
import androidx.compose.foundation.lazy.LazyRow
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.lazy.itemsIndexed
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.foundation.pager.HorizontalPager
import androidx.compose.foundation.pager.PagerState
import androidx.compose.foundation.pager.rememberPagerState
import androidx.compose.foundation.selection.selectable
import androidx.compose.foundation.selection.selectableGroup
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.Icon
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.key
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.produceState
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.drawBehind
import androidx.compose.ui.geometry.CornerRadius
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.hapticfeedback.HapticFeedback
import androidx.compose.ui.hapticfeedback.HapticFeedbackType
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.LocalHapticFeedback
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.clearAndSetSemantics
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.stateDescription
import androidx.compose.ui.semantics.toggleableState
import androidx.compose.ui.state.ToggleableState
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.compose.LocalLifecycleOwner
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import androidx.lifecycle.repeatOnLifecycle
import io.github.odps.homeserver.aplicacion
import io.github.odps.homeserver.nucleo.Estado
import io.github.odps.homeserver.nucleo.Fallo
import io.github.odps.homeserver.nucleo.Habito
import io.github.odps.homeserver.nucleo.HabitoDatos
import io.github.odps.homeserver.nucleo.Habitos
import io.github.odps.homeserver.nucleo.HabitosNo
import io.github.odps.homeserver.nucleo.HabitosPantalla
import io.github.odps.homeserver.nucleo.Homeserver
import java.time.LocalDate
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch

private const val DIAS = 14 // los que trae el servidor
const val NUEVO_HABITO = "nuevo"
const val HABITOS_EN_LA_WEB = "Archivar, borrar, el calendario y los meses del diario"

/** Lo que se hace. En el ámbito de la app: no depende de seguir en la pantalla. */
class ManosHabitos(val habitos: Habitos, private val ambito: CoroutineScope, private val toque: HapticFeedback, val abre: (String) -> Unit) {
    fun haz(que: suspend Habitos.() -> Unit) {
        ambito.launch { habitos.que() }
    }

    fun toca(que: suspend Habitos.() -> Unit) {
        toque.performHapticFeedback(HapticFeedbackType.ContextClick)
        haz(que)
    }
}

/** Suelta, para quien no la tiene dentro de Agenda. */
@Composable
fun PantallaHabitos(nucleo: Homeserver, vuelve: () -> Unit) {
    val habitos = nucleo.habitos
    val e = mira(habitos.pantalla)
    AlVolverLaRed { habitos.pantalla.refresca() }
    val web = web(nucleo)
    Column(Modifier.fillMaxSize().imePadding()) {
        AltoApp("Hábitos", comoVanHabitos(habitos, e), vuelve, HABITOS_EN_LA_WEB) { web.abre(app = "habitos") }
        SeccionHabitos(habitos, e, web, Modifier.weight(1f))
    }
}

/** Lo que va arriba, en [AltoApp]. */
@Composable
fun comoVanHabitos(habitos: Habitos, e: Estado<HabitosPantalla>): String {
    val deCuando = e.de?.takeIf { e.fallo != null }?.let { deCuando(it, ahora()).replaceFirstChar(Char::lowercase) }
    return listOfNotNull(comoVa(habitos, e), deCuando).joinToString(" · ")
}

/** Los días, sus hábitos y el diario, sin lo de arriba. */
@OptIn(ExperimentalLayoutApi::class)
@Composable
fun SeccionHabitos(habitos: Habitos, e: Estado<HabitosPantalla>, web: Web, modifier: Modifier) {
    val v = e.valor
    val aqui = rememberCoroutineScope()
    val hoy = hoy(habitos)
    val noes = noHabitos(habitos)
    var hoja by rememberSaveable { mutableStateOf<String?>(null) }
    val manos = manosHabitos(habitos) { hoja = it }

    val dias = remember(hoy) { List(DIAS) { hoy.minusDays(DIAS - 1L - it) } }
    val pagina = rememberPagerState(DIAS - 1) { DIAS }
    var eraHoy by rememberSaveable { mutableStateOf("$hoy") }
    val escribe = WindowInsets.isImeVisible
    LaunchedEffect(hoy, escribe) {
        if (eraHoy == "$hoy" || escribe) return@LaunchedEffect // a quien acaba el diario a las doce no se le quita de delante
        eraHoy = "$hoy" // ha pasado la medianoche con ella abierta: que un toque no caiga en otro día
        pagina.scrollToPage(DIAS - 1)
    }

    Column(modifier) {
        val anterior = e.fallo == Fallo.ServidorAnterior && e.de == null
        if (v != null && !anterior) TiraHabitos(dias, hoy, v, pagina)
        Linea()
        Tirable({ habitos.pantalla.refresca() }, Modifier.weight(1f)) {
            if (v != null && !anterior) HorizontalPager(pagina, Modifier.fillMaxSize(), key = { dias[it].toEpochDay() }, verticalAlignment = Alignment.Top) { i ->
                UnDia(v, dias[i], hoy, noes, manos, i == pagina.currentPage)
            } else LazyColumn(Modifier.fillMaxSize(), contentPadding = PaddingValues(horizontal = Medida.s3)) {
                item {
                    when {
                        anterior -> ServidorAnterior("habitos", web)
                        e.fallo != null && !e.cargando -> Vacio("Tus hábitos no han llegado", texto = e.fallo!!.texto, boton = "Probar otra vez") { aqui.launch { habitos.pantalla.refresca() } }
                        else -> Esperando()
                    }
                }
            }
        }
    }
    // Android cerró la app con la hoja abierta: aún se está leyendo del disco.
    if (v != null) hoja?.let { HojasHabitos(it, { h -> hoja = h }, v, noes, dias[pagina.currentPage], hoy, manos) }
}

@Composable
fun manosHabitos(habitos: Habitos, abre: (String) -> Unit): ManosHabitos {
    val ambito = LocalContext.current.aplicacion.ambito
    val toque = LocalHapticFeedback.current
    return remember(habitos, toque) { ManosHabitos(habitos, ambito, toque, abre) }
}

@Composable
fun noHabitos(habitos: Habitos): List<HabitosNo> {
    val rechazadas by habitos.rechazadas.collectAsStateWithLifecycle()
    return remember(rechazadas) { rechazadas.mapNotNull(habitos::no) }
}

/** La que toca a lo que pide [ManosHabitos.abre]: [NUEVO_HABITO], el id del que se cambia, «= id» si es lo de un día, o «! clave» si es uno rechazado. */
@Composable
fun HojasHabitos(
    h: String, abre: (String?) -> Unit, v: HabitosPantalla, noes: List<HabitosNo>, mirado: LocalDate, hoy: LocalDate, manos: ManosHabitos, creado: (HabitoDatos) -> Unit = {},
) = key(h) {
    val cierra = { abre(null) }
    // Como estaba al abrirla: si mientras tanto llega otra cosa, no se pierde lo que se escribe.
    val visto = remember { v.habitos.find { it.id == h.removePrefix("= ") } }
    val no = remember { noes.filterIsInstance<HabitosNo.DeHabito>().find { "! ${it.clave}" == h } }
    // Los campos aguantan un giro, así que también la revisión que se vio: si no, se pisaría lo cambiado en otro sitio.
    val rev = rememberSaveable { no?.rev ?: visto?.rev ?: 0 }
    val dia = LocalDate.ofEpochDay(rememberSaveable { mirado.toEpochDay() })
    fun otros(id: String?) = v.habitos.filter { it.id != id }.map { it.nombre }
    when {
        h == NUEVO_HABITO -> HojaHabito("Nuevo hábito", null, otros(null), cierra) { d ->
            manos.haz { nuevo(d) }
            creado(d)
        }
        no != null -> HojaHabito("Cambiar", no.datos, otros(no.id), cierra) { d -> manos.haz { cambia(no.id, rev, d) } }
        visto == null -> LaunchedEffect(Unit) { cierra() } // ya no está
        h.startsWith("= ") -> HojaCantidadHabito(visto, diaCercano(dia, hoy), dia, sobreHabito(visto, hoy), cierra, { abre(visto.id) }) { n -> manos.toca { pon(visto.id, dia, n) } }
        else -> HojaHabito(visto.nombre, visto.datos, otros(visto.id), cierra, sobreHabito(visto, hoy)) { d -> if (d != visto.datos) manos.haz { cambia(visto.id, rev, d) } }
    }
}

/** Los de hoy, en el día de Agenda: se marcan ahí mismo. [ve]: a la sección entera. */
fun LazyListScope.habitosDeHoy(e: Estado<HabitosPantalla>, noes: Int, hoy: LocalDate, manos: ManosHabitos, ve: () -> Unit) {
    val v = e.valor ?: HabitosPantalla()
    val tocan = v.deHoy(hoy)
    if (tocan.isNotEmpty() || noes > 0) item("habitos") { CabeceraHabitos(v, hoy, Modifier.seMueve(this), ve) }
    if (noes > 0) item("habitos no") {
        LineaDeHabitos(if (noes == 1) "Un cambio no se ha podido guardar" else "$noes cambios no se han podido guardar", color.danger, Modifier.seMueve(this), ve)
    }
    items(tocan, { "h ${it.id}" }, { "habito" }) { UnHabito(it, hoy, hoy, manos, Modifier.seMueve(this)) }
    if (e.de == null && e.fallo != null && !e.cargando && tocan.isEmpty()) item("sin habitos") { LineaDeHabitos("Tus hábitos aún no han llegado al móvil", color.muted, Modifier, ve) }
    else if (e.de != null && v.habitos.isEmpty()) item("sin habitos") { LineaDeHabitos("Crea tu primer hábito, y lo marcas desde aquí", aspecto.accent, Modifier) { manos.abre(NUEVO_HABITO) } }
}

@Composable
private fun CabeceraHabitos(v: HabitosPantalla, hoy: LocalDate, modifier: Modifier, ve: () -> Unit) {
    val (hechos, total) = v.cuenta(hoy)
    Column(modifier.padding(top = Medida.s2)) {
        Row(
            Modifier.fillMaxWidth().clip(RoundedCornerShape(Medida.rS)).clickable(role = Role.Button, onClickLabel = "Ver todos", onClick = ve).heightIn(min = Medida.tap)
                .semantics(mergeDescendants = true) { heading() },
            Arrangement.spacedBy(12.dp), Alignment.CenterVertically,
        ) {
            Text(listOfNotNull("Hábitos", "$hechos de $total".takeIf { total > 0 }).joinToString(" · "), Modifier.weight(1f), style = Estilo.titular, color = color.ink)
            Icon(Iconos.sigue, null, Modifier.size(18.dp * crece), color.muted)
        }
        Linea(tinta = color.rule)
    }
}

@Composable
private fun LineaDeHabitos(texto: String, tinta: Color, modifier: Modifier, onClick: () -> Unit) = Row(
    modifier.padding(top = Medida.s2).fillMaxWidth().clip(RoundedCornerShape(Medida.rS)).clickable(role = Role.Button, onClick = onClick).heightIn(min = Medida.tap).padding(vertical = 6.dp),
    Arrangement.spacedBy(12.dp), Alignment.CenterVertically,
) {
    Text(texto, Modifier.weight(1f), style = Estilo.cuerpo, color = tinta)
    Icon(Iconos.sigue, null, Modifier.size(18.dp * crece), color.muted)
}

/** El día de hoy en Madrid. Se mira nada más volver a la pantalla: la app pudo quedarse abierta desde ayer. */
@Composable
private fun hoy(habitos: Habitos): LocalDate {
    val quien = LocalLifecycleOwner.current
    return produceState(habitos.hoy, quien) {
        quien.repeatOnLifecycle(Lifecycle.State.STARTED) {
            while (true) {
                value = habitos.hoy
                delay(10_000)
            }
        }
    }.value
}

/** Los días de atrás, a mano: cada cuadro, lleno hasta donde se hizo. */
@Composable
private fun TiraHabitos(dias: List<LocalDate>, hoy: LocalDate, v: HabitosPantalla, pagina: PagerState) {
    val ambito = rememberCoroutineScope()
    val lista = rememberLazyListState(DIAS - 1)
    LaunchedEffect(pagina.targetPage) { lista.animateScrollToItem(maxOf(pagina.targetPage - 3, 0)) }
    LazyRow(
        Modifier.fillMaxWidth().selectableGroup(), lista, contentPadding = PaddingValues(horizontal = 10.dp, vertical = if (bajo) 0.dp else 4.dp),
        horizontalArrangement = Arrangement.spacedBy(if (letraGrande) 6.dp else 0.dp), // con la letra grande los cuadros llenan su sitio y se tocarían
    ) {
        itemsIndexed(dias, { _, d -> d.toEpochDay() }) { i, d ->
            val (hechos, total) = v.cuenta(d)
            val esta = i == pagina.targetPage
            val todo = total > 0 && hechos == total
            val parte by animateFloatAsState(if (total == 0) 0f else hechos.toFloat() / total, corto(260), label = "parte")
            val lleno = if (todo) aspecto.accent else aspecto.accent.copy(alpha = .35f)
            val forma = RoundedCornerShape(6.dp)
            Column(
                Modifier.widthIn(min = 49.dp).heightIn(min = Medida.tap).clip(RoundedCornerShape(Medida.r)).background(if (esta) aspecto.accentSoft else color.paper)
                    .selectable(esta, role = Role.Tab) { ambito.launch { pagina.animateScrollToPage(i) } }
                    .clearAndSetSemantics { contentDescription = "${diaCercano(d, hoy)}, $hechos de $total" }.padding(vertical = 5.dp),
                Arrangement.spacedBy(4.dp, Alignment.CenterVertically), Alignment.CenterHorizontally,
            ) {
                if (!bajo) Text(DiasHabitos[d.dayOfWeek.value - 1], style = Estilo.menor, color = if (d == hoy) aspecto.accent else color.muted)
                Box(
                    Modifier.size(36.dp * crece).clip(forma).background(color.card)
                        .drawBehind { drawRect(lleno, Offset(0f, size.height * (1 - parte)), size.copy(height = size.height * parte)) }
                        .border(if (d == hoy && !todo) 2.dp else 1.dp, if (todo || d == hoy) aspecto.accent else if (total == 0) color.rule else color.field, forma),
                    Alignment.Center,
                ) {
                    Text("${d.dayOfMonth}", style = Estilo.menor.copy(fontWeight = if (esta) FontWeight.Bold else FontWeight.Medium), color = if (todo) aspecto.accentInk else color.ink, maxLines = 1)
                }
            }
        }
    }
}

@Composable
private fun UnDia(v: HabitosPantalla, dia: LocalDate, hoy: LocalDate, noes: List<HabitosNo>, manos: ManosHabitos, seVe: Boolean) {
    val (tocan, otros) = remember(v, dia) { v.en(dia).partition { it.toca(dia) } }
    var abiertos by rememberSaveable { mutableStateOf(false) }
    val lista = rememberLazyListState()
    if (seVe) DiceLoNoQuerido(noes.size, lista)
    LazyColumn(Modifier.fillMaxSize(), lista, contentPadding = PaddingValues(horizontal = Medida.s3)) {
        item("dia") { Portada(v, dia, hoy, tocan.isEmpty()) }
        items(noes, { "no ${it.clave}" }, { "no" }) { NoHabitos(it, v, hoy, manos, Modifier.seMueve(this)) }
        if (v.habitos.isEmpty()) item("vacia") {
            Vacio("Empieza con un hábito pequeño", boton = "Crear un hábito") { manos.abre(NUEVO_HABITO) }
        }
        items(tocan, { it.id }, { "habito" }) { UnHabito(it, dia, hoy, manos, Modifier.seMueve(this)) }
        if (otros.isNotEmpty()) {
            item("otros") {
                Plegable("${if (dia == hoy) "Hoy no toca" else "Ese día no tocaba"} · ${otros.size}", abiertos, Modifier.seMueve(this)) { abiertos = !abiertos }
            }
            if (abiertos) items(otros, { it.id }, { "habito" }) { UnHabito(it, dia, hoy, manos, Modifier.seMueve(this)) }
        }
        item("diario") {
            val etiquetas = remember(v) { v.diario.sortedByDescending { it.dia }.flatMap { it.etiquetas }.distinct() }
            val no = noes.filterIsInstance<HabitosNo.DelDiario>().lastOrNull { it.dia == dia && it.nota != null }
            DiarioHabitos(v.diario(dia), etiquetas, no, manos, Modifier.seMueve(this))
        }
        if (v.habitos.isNotEmpty()) item("pie") {
            Column(Modifier.padding(top = aire), Arrangement.spacedBy(Medida.s2)) {
                Text("Mantén pulsado un hábito para ver su racha, cambiarlo o corregir la cantidad.", style = Estilo.menor, color = color.muted)
                Boton("Nuevo hábito") { manos.abre(NUEVO_HABITO) }
            }
        }
        item("fin") { Spacer(Modifier.height(Medida.s4)) }
    }
}

/** Qué día es y cómo va: la cifra que manda. */
@Composable
private fun Portada(v: HabitosPantalla, dia: LocalDate, hoy: LocalDate, nada: Boolean) {
    val (hechos, total) = v.cuenta(dia)
    Column(Modifier.fillMaxWidth().padding(top = if (bajo) Medida.s1 else Medida.s3, bottom = Medida.s2)) {
        FlowRow(Modifier.fillMaxWidth(), Arrangement.SpaceBetween) {
            Titular(diaCercano(dia, hoy), Modifier.padding(end = Medida.s3).semantics { heading() })
            if (total > 0) Text("$hechos de $total", Modifier.semantics { contentDescription = "$hechos de $total hechos" }, style = estiloTitulo, color = aspecto.accent)
        }
        if (nada && v.habitos.isNotEmpty()) Text(if (dia == hoy) "Hoy no toca nada" else "Ese día no tocaba nada", style = Estilo.cuerpo, color = color.ink2)
    }
}

/** Toda la fila es el botón. El cuadro de la derecha dice qué hará el toque, o que está hecho. */
@Composable
private fun UnHabito(h: Habito, dia: LocalDate, hoy: LocalDate, manos: ManosHabitos, modifier: Modifier) {
    val hecho = h.hecho(dia)
    val suma = numeroHabitos(h.paso ?: 1.0)
    Column(modifier) {
        Row(
            Modifier.fillMaxWidth()
                .combinedClickable(
                    role = if (h.mide) Role.Button else Role.Checkbox,
                    onClickLabel = if (h.mide) "Sumar $suma" else if (hecho) "Desmarcar" else "Marcar",
                    onLongClickLabel = if (h.mide) "Corregir la cantidad o cambiarlo" else "Ver su racha o cambiarlo",
                    onLongClick = { manos.abre(if (h.mide) "= ${h.id}" else h.id) },
                ) { manos.toca { toca(h.id, dia) } }
                .semantics {
                    stateDescription = if (hecho) "Hecho" else "Sin hacer"
                    if (!h.mide) toggleableState = ToggleableState(hecho)
                }
                .heightIn(min = 72.dp).padding(vertical = 10.dp),
            Arrangement.spacedBy(12.dp), Alignment.CenterVertically,
        ) {
            if (h.emoji != null) EmojiHabitos(dibujoHabito(h), 24.dp * crece, Modifier.widthIn(min = 32.dp * crece))
            else Box(Modifier.size(32.dp * crece).background(aspecto.accentSoft, RoundedCornerShape(Medida.rS)), Alignment.Center) { EmojiHabitos(dibujoHabito(h), 17.dp * crece) }
            Column(Modifier.weight(1f), Arrangement.spacedBy(4.dp)) {
                Text(h.nombre, style = Estilo.fila, color = color.ink)
                FlowRow(horizontalArrangement = Arrangement.spacedBy(10.dp), itemVerticalAlignment = Alignment.CenterVertically) {
                    Semana(h, dia, hoy)
                    val pie = pieHabito(h, dia, hoy)
                    if (pie.isNotEmpty()) Text(pie, style = Estilo.menor, color = color.ink2)
                }
            }
            val fondo by animateColorAsState(if (hecho) aspecto.accent else color.card, corto(120), label = "marca")
            val forma = RoundedCornerShape(Medida.r)
            Box(Modifier.size(Medida.tap * crece).background(fondo, forma).border(if (hecho) 0.dp else 1.5.dp, if (hecho) aspecto.accent else color.field, forma), Alignment.Center) {
                if (hecho) Icon(Iconos.hecho, null, Modifier.size(24.dp * crece), aspecto.accentInk)
                else if (h.mide) Text("+$suma", Modifier.clearAndSetSemantics {}, style = Estilo.boton, color = aspecto.accent, maxLines = 1) // ya lo dice la acción
            }
        }
        Linea()
    }
}

/** Un dibujo, y no letra: crece hasta donde cabe. */
@Composable
fun EmojiHabitos(texto: String, lado: Dp, modifier: Modifier = Modifier) = Box(modifier.clearAndSetSemantics {}, Alignment.Center) {
    Text(texto, style = Estilo.texto.copy(fontSize = with(LocalDensity.current) { lado.toSp() }, lineHeight = androidx.compose.ui.unit.TextUnit.Unspecified), color = aspecto.accent, maxLines = 1)
}

/** Los siete días de esa semana. Lo de uno semanal ya lo dice su pie. */
@Composable
private fun Semana(h: Habito, dia: LocalDate, hoy: LocalDate) {
    val dias = semanaHabito(h, dia, hoy)
    val (acento, borde) = aspecto.accent to color.field
    val lado = 12.dp * crece
    val hueco = 4.dp
    val cuantos = dias.count { it == CuadroHabito.HECHO }
    Canvas(
        Modifier.padding(vertical = 3.dp).size(lado * 7 + hueco * 6, lado)
            .semantics { if (!h.semanal) contentDescription = if (cuantos == 1) "1 día hecho esa semana" else "$cuantos días hechos esa semana" },
    ) {
        val l = lado.toPx()
        val radio = CornerRadius(3.dp.toPx())
        fun marco(x: Float, tinta: Color, g: Float) = drawRoundRect(tinta, Offset(x + g / 2, g / 2), Size(l - g, l - g), radio, Stroke(g))
        dias.forEachIndexed { i, c ->
            val x = i * (l + hueco.toPx())
            when (c) {
                CuadroHabito.HECHO -> drawRoundRect(acento, Offset(x, 0f), Size(l, l), radio)
                CuadroHabito.A_MEDIAS -> drawRoundRect(acento, Offset(x, 0f), Size(l, l), radio, alpha = .35f)
                CuadroHabito.PENDIENTE -> marco(x, acento, 2.dp.toPx())
                CuadroHabito.SIN_HACER -> marco(x, borde, 1.5.dp.toPx())
                CuadroHabito.NO_TOCA -> drawCircle(borde, 2.dp.toPx(), Offset(x + l / 2, l / 2))
            }
        }
    }
}

/** Lo que el servidor no ha querido. No se tira nada sin que lo diga la persona. */
@Composable
private fun NoHabitos(no: HabitosNo, v: HabitosPantalla, hoy: LocalDate, manos: ManosHabitos, modifier: Modifier) {
    val otraVez = { manos.haz { reintenta(no.clave) } }
    val descarta = { manos.haz { descarta(no.clave) } }
    when (no) {
        is HabitosNo.DeHabito -> {
            val ahora = no.ahora
            if (ahora == null) return NoQuerida(no.datos.nombre, no.motivo, otraVez, descarta, modifier) { manos.abre("! ${no.clave}") }
            Column(modifier.fillMaxWidth().padding(vertical = 10.dp), Arrangement.spacedBy(3.dp)) {
                Text("«${ahora.nombre}» ha cambiado en otro sitio", style = Estilo.fila, color = color.ink)
                Text("Ahora: ${enUnaLinea(ahora.datos)}", style = Estilo.menor, color = color.ink2)
                Text("Lo tuyo: ${enUnaLinea(no.datos)}", style = Estilo.menor, color = color.ink2)
                Botones {
                    Boton("Poner lo mío") { manos.haz { dejaLoMio(no) } }
                    Boton("Dejar lo que hay", onClick = descarta)
                }
            }
        }
        is HabitosNo.DeMarca -> {
            val nombre = v.habitos.find { it.id == no.id }?.nombre ?: "Una marca"
            NoQuerida("$nombre · ${diaCercano(no.dia, hoy)}", no.motivo, otraVez, descarta, modifier)
        }
        // La nota sigue escrita en su sitio, con la guardada debajo. Repetirla tal cual volvería a juntarlas.
        is HabitosNo.DelDiario -> if (no.nota != null) NoQuerida("Tu nota · ${diaCercano(no.dia, hoy)}", no.motivo, modifier) {
            val hay = v.diario(no.dia).nota.orEmpty()
            Botones {
                Boton(if (hay.isEmpty()) "Otra vez" else "Poner la mía") { manos.haz { dejaMiNota(no, hay) } }
                Boton(if (hay.isEmpty()) "Descartar" else "Dejar la que hay", onClick = descarta)
            }
        } else NoQuerida("El diario · ${diaCercano(no.dia, hoy)}", no.motivo, otraVez, descarta, modifier)
    }
}
