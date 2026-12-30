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
import androidx.compose.foundation.lazy.LazyRow
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.lazy.itemsIndexed
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.foundation.pager.HorizontalPager
import androidx.compose.foundation.pager.PagerState
import androidx.compose.foundation.pager.rememberPagerState
import androidx.compose.foundation.selection.selectable
import androidx.compose.foundation.selection.selectableGroup
import androidx.compose.foundation.shape.CircleShape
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
import androidx.compose.ui.draw.rotate
import androidx.compose.ui.geometry.Offset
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
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.withStyle
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.compose.LocalLifecycleOwner
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import androidx.lifecycle.repeatOnLifecycle
import io.github.odps.homeserver.aplicacion
import io.github.odps.homeserver.nucleo.Fallo
import io.github.odps.homeserver.nucleo.Habito
import io.github.odps.homeserver.nucleo.Habitos
import io.github.odps.homeserver.nucleo.HabitosNo
import io.github.odps.homeserver.nucleo.HabitosPantalla
import io.github.odps.homeserver.nucleo.Homeserver
import java.time.DayOfWeek
import java.time.LocalDate
import java.time.temporal.TemporalAdjusters
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch

private const val DIAS = 14 // los que trae el servidor
private const val NUEVO = "nuevo"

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

@OptIn(ExperimentalLayoutApi::class)
@Composable
fun PantallaHabitos(nucleo: Homeserver, vuelve: () -> Unit) {
    val app = LocalContext.current.aplicacion
    val habitos = nucleo.habitos
    val e = mira(habitos.pantalla)
    AlVolverLaRed { habitos.pantalla.refresca() }
    val v = e.valor
    val web = web(nucleo)
    val aqui = rememberCoroutineScope()
    val toque = LocalHapticFeedback.current
    val hoy = hoy(habitos)
    val rechazadas by habitos.rechazadas.collectAsStateWithLifecycle()
    val noes = remember(rechazadas) { rechazadas.mapNotNull(habitos::no) }

    /** «nuevo», el id del que se cambia, «= id» si es lo de un día, o «! clave» si es uno rechazado. */
    var hoja by rememberSaveable { mutableStateOf<String?>(null) }
    val manos = remember(habitos, toque) { ManosHabitos(habitos, app.ambito, toque) { hoja = it } }

    val dias = remember(hoy) { List(DIAS) { hoy.minusDays(DIAS - 1L - it) } }
    val pagina = rememberPagerState(DIAS - 1) { DIAS }
    var eraHoy by rememberSaveable { mutableStateOf("$hoy") }
    val escribe = WindowInsets.isImeVisible
    LaunchedEffect(hoy, escribe) {
        if (eraHoy == "$hoy" || escribe) return@LaunchedEffect // a quien acaba el diario a las doce no se le quita de delante
        eraHoy = "$hoy" // ha pasado la medianoche con ella abierta: que un toque no caiga en otro día
        pagina.scrollToPage(DIAS - 1)
    }

    val deCuando = e.de?.takeIf { e.fallo != null }?.let { deCuando(it, ahora()).replaceFirstChar(Char::lowercase) }
    Column(Modifier.fillMaxSize().imePadding()) {
        AltoApp("Hábitos", listOfNotNull(comoVa(habitos, e), deCuando).joinToString(" · "), vuelve, "Archivar, borrar, el calendario y los meses del diario") { web.abre(app = "habitos") }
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
                        e.fallo != null && !e.cargando -> Vacio("Tus hábitos no han llegado", e.fallo!!.texto, boton = "Probar otra vez") { aqui.launch { habitos.pantalla.refresca() } }
                        else -> Esperando()
                    }
                }
            }
        }
    }

    val h = hoja ?: return
    if (v == null) return // Android cerró la app con la hoja abierta: aún se está leyendo del disco
    key(h) {
        val cierra = { hoja = null }
        // Como estaba al abrirla: si mientras tanto llega otra cosa, no se pierde lo que se escribe.
        val visto = remember { v.habitos.find { it.id == h.removePrefix("= ") } }
        val no = remember { noes.filterIsInstance<HabitosNo.DeHabito>().find { "! ${it.clave}" == h } }
        // Los campos aguantan un giro, así que también la revisión que se vio: si no, se pisaría lo cambiado en otro sitio.
        val rev = rememberSaveable { no?.rev ?: visto?.rev ?: 0 }
        val dia = LocalDate.ofEpochDay(rememberSaveable { dias[pagina.currentPage].toEpochDay() })
        fun otros(id: String?) = v.habitos.filter { it.id != id }.map { it.nombre }
        when {
            h == NUEVO -> HojaHabito("Nuevo hábito", null, otros(null), cierra) { d -> manos.haz { nuevo(d) } }
            no != null -> HojaHabito("Cambiar", no.datos, otros(no.id), cierra) { d -> manos.haz { cambia(no.id, rev, d) } }
            visto == null -> LaunchedEffect(Unit) { cierra() } // ya no está
            h.startsWith("= ") -> HojaCantidadHabito(visto, diaCercano(dia, hoy), dia, cierra, { hoja = visto.id }) { n -> manos.toca { pon(visto.id, dia, n) } }
            else -> HojaHabito("Cambiar", visto.datos, otros(visto.id), cierra) { d -> if (d != visto.datos) manos.haz { cambia(visto.id, rev, d) } }
        }
    }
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

/** Los días de atrás, a mano: cada uno con lo que se hizo dibujado alrededor. */
@Composable
private fun TiraHabitos(dias: List<LocalDate>, hoy: LocalDate, v: HabitosPantalla, pagina: PagerState) {
    val ambito = rememberCoroutineScope()
    val lista = rememberLazyListState(DIAS - 1)
    LaunchedEffect(pagina.targetPage) { lista.animateScrollToItem(maxOf(pagina.targetPage - 3, 0)) }
    LazyRow(
        Modifier.fillMaxWidth().selectableGroup(), lista, contentPadding = PaddingValues(horizontal = 10.dp, vertical = 4.dp),
        horizontalArrangement = Arrangement.spacedBy(if (letraGrande) 6.dp else 0.dp), // con la letra grande los anillos llenan su sitio y se tocarían
    ) {
        itemsIndexed(dias, { _, d -> d.toEpochDay() }) { i, d ->
            val (hechos, total) = v.cuenta(d)
            val esta = i == pagina.targetPage
            val parte by animateFloatAsState(if (total == 0) 0f else hechos.toFloat() / total, corto(260), label = "parte")
            val (tinta, riel, fondo) = Triple(aspecto.accent, color.rule, if (esta) aspecto.accentSoft else color.paper)
            Column(
                Modifier.widthIn(min = 49.dp).clip(RoundedCornerShape(Medida.r)).selectable(esta, role = Role.Tab) { ambito.launch { pagina.animateScrollToPage(i) } }
                    .clearAndSetSemantics { contentDescription = "${diaCercano(d, hoy)}, $hechos de $total" }.padding(vertical = 5.dp),
                Arrangement.spacedBy(4.dp), Alignment.CenterHorizontally,
            ) {
                Text(DiasHabitos[d.dayOfWeek.value - 1], style = Estilo.menor, color = if (d == hoy) aspecto.accent else color.muted)
                Box(
                    Modifier.size(38.dp * crece).drawBehind {
                        val g = 2.5.dp.toPx()
                        drawCircle(fondo)
                        drawCircle(riel, size.minDimension / 2 - g / 2, style = Stroke(g))
                        drawArc(tinta, -90f, 360 * parte, false, Offset(g / 2, g / 2), size.copy(size.width - g, size.height - g), style = Stroke(g))
                    },
                    Alignment.Center,
                ) { Text("${d.dayOfMonth}", style = Estilo.menor.copy(fontWeight = if (esta) FontWeight.Bold else FontWeight.Medium), color = if (esta) color.ink else color.ink2, maxLines = 1) }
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
        item("dia") { Portada(v, dia, hoy) }
        items(noes, { "no ${it.clave}" }, { "no" }) { NoHabitos(it, v, hoy, manos, Modifier.seMueve(this)) }
        if (v.habitos.isEmpty()) item("vacia") {
            Vacio("Aún no tienes hábitos", "Empieza con uno pequeño: beber agua, leer 20 minutos, estirar…", boton = "Crear un hábito") { manos.abre(NUEVO) }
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
            Column(Modifier.padding(top = Medida.s4), Arrangement.spacedBy(Medida.s2)) {
                Text("Mantén pulsado un hábito para cambiarlo o corregir la cantidad.", style = Estilo.menor, color = color.muted)
                Boton("Nuevo hábito") { manos.abre(NUEVO) }
            }
        }
        item("fin") { Spacer(Modifier.height(Medida.s4)) }
    }
}

/** Qué día es y cómo va: la cifra que manda. */
@Composable
private fun Portada(v: HabitosPantalla, dia: LocalDate, hoy: LocalDate) {
    val (hechos, total) = v.cuenta(dia)
    val hecho = total > 0 && hechos == total
    Row(Modifier.fillMaxWidth().padding(top = Medida.s3, bottom = Medida.s2), Arrangement.spacedBy(Medida.s3), Alignment.CenterVertically) {
        Column(Modifier.weight(1f), Arrangement.spacedBy(2.dp)) {
            Text(diaCercano(dia, hoy), Modifier.semantics { heading() }, style = Estilo.portada, color = color.ink)
            if (v.habitos.isNotEmpty()) Text(fraseHabitos(hechos, total, dia == hoy), style = Estilo.cuerpo, color = if (hecho) aspecto.accent else color.ink2)
        }
        if (total > 0) Text(
            buildAnnotatedString {
                append("$hechos")
                withStyle(SpanStyle(color.muted, Estilo.seccion.fontSize)) { append(" de $total") }
            },
            style = Estilo.titulo, color = aspecto.accent,
        )
    }
}

/** Toda la fila es el botón, y se va llenando. */
@Composable
private fun UnHabito(h: Habito, dia: LocalDate, hoy: LocalDate, manos: ManosHabitos, modifier: Modifier) {
    val hecho = h.hecho(dia)
    val parte by animateFloatAsState((h.cantidad(dia) / h.meta).toFloat().coerceIn(0f, 1f), corto(260), label = "parte")
    val borde by animateColorAsState(if (hecho) aspecto.accent.copy(alpha = .45f) else color.rule, corto(), label = "borde")
    val lleno = aspecto.accentSoft
    val forma = RoundedCornerShape(Medida.r)
    Row(
        modifier.fillMaxWidth().padding(vertical = 4.dp).clip(forma).background(color.card)
            .drawBehind { drawRect(lleno, size = size.copy(width = size.width * parte)) }.border(1.dp, borde, forma)
            .combinedClickable(
                role = if (h.mide) Role.Button else Role.Checkbox,
                onClickLabel = if (h.mide) "Sumar ${numeroHabitos(h.paso ?: 1.0)}" else if (hecho) "Desmarcar" else "Marcar",
                onLongClickLabel = if (h.mide) "Corregir la cantidad o cambiarlo" else "Cambiarlo",
                onLongClick = { manos.abre(if (h.mide) "= ${h.id}" else h.id) },
            ) { manos.toca { toca(h.id, dia) } }
            .semantics {
                stateDescription = if (hecho) "Hecho" else "Sin hacer"
                if (!h.mide) toggleableState = ToggleableState(hecho)
            }
            .heightIn(min = 64.dp).padding(horizontal = 12.dp, vertical = 10.dp),
        Arrangement.spacedBy(12.dp), Alignment.CenterVertically,
    ) {
        EmojiHabitos(dibujoHabito(h), 24.dp * crece, Modifier.widthIn(min = 30.dp * crece))
        Column(Modifier.weight(1f), Arrangement.spacedBy(3.dp)) {
            Text(h.nombre, style = Estilo.fila, color = color.ink)
            FlowRow(horizontalArrangement = Arrangement.spacedBy(10.dp), itemVerticalAlignment = Alignment.CenterVertically) {
                Text(pieHabito(h, dia, hoy), style = Estilo.menor, color = color.ink2)
                Semana(h, dia, hoy)
            }
        }
        val marca by animateColorAsState(if (hecho) aspecto.accent else color.card, corto(120), label = "marca")
        Box(Modifier.size(32.dp * crece).background(marca, CircleShape).border(2.dp, if (hecho) aspecto.accent else color.field, CircleShape), Alignment.Center) {
            if (hecho || h.mide) Icon(if (hecho) Iconos.hecho else Iconos.mas, null, Modifier.size(20.dp * crece), if (hecho) aspecto.accentInk else aspecto.accent)
        }
    }
}

/** Un dibujo, y no letra: crece hasta donde cabe. */
@Composable
fun EmojiHabitos(texto: String, lado: Dp, modifier: Modifier = Modifier) = Box(modifier.clearAndSetSemantics {}, Alignment.Center) {
    Text(texto, style = Estilo.texto.copy(fontSize = with(LocalDensity.current) { lado.toSp() }, lineHeight = androidx.compose.ui.unit.TextUnit.Unspecified), color = aspecto.accent, maxLines = 1)
}

/** Los siete días de esa semana: llenos, los hechos; con borde, los que tocaban; un punto, los demás. */
@Composable
private fun Semana(h: Habito, dia: LocalDate, hoy: LocalDate) {
    val lunes = dia.with(TemporalAdjusters.previousOrSame(DayOfWeek.MONDAY))
    val (hecho, borde, nada) = Triple(aspecto.accent, color.field, color.field)
    Canvas(Modifier.padding(vertical = 5.dp).size(82.dp, 10.dp)) {
        repeat(7) { i ->
            val d = lunes.plusDays(i.toLong())
            val donde = Offset(5.dp.toPx() + i * 12.dp.toPx(), center.y)
            when {
                h.hecho(d) -> drawCircle(hecho, 4.5.dp.toPx(), donde)
                d <= hoy && d >= h.desde && h.seSabe(d) && !h.semanal && h.toca(d) -> drawCircle(borde, 3.8.dp.toPx(), donde, style = Stroke(1.4.dp.toPx()))
                else -> drawCircle(nada, 1.6.dp.toPx(), donde)
            }
        }
    }
}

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
                Text("Allí: ${enUnaLinea(ahora.datos)}", style = Estilo.menor, color = color.ink2)
                Text("Aquí: ${enUnaLinea(no.datos)}", style = Estilo.menor, color = color.ink2)
                Botones {
                    Boton("Poner lo de aquí") { manos.haz { dejaLoMio(no) } }
                    Boton("Dejar lo de allí", onClick = descarta)
                }
            }
        }
        is HabitosNo.DeMarca -> {
            val nombre = v.habitos.find { it.id == no.id }?.nombre ?: "Una marca"
            NoQuerida("$nombre · ${diaCercano(no.dia, hoy)}", no.motivo, otraVez, descarta, modifier)
        }
        // La nota sigue escrita en su sitio, con la guardada debajo. Repetirla tal cual volvería a juntarlas.
        is HabitosNo.DelDiario -> if (no.nota != null) Column(modifier.fillMaxWidth().padding(vertical = 10.dp), Arrangement.spacedBy(3.dp)) {
            val hay = v.diario(no.dia).nota.orEmpty()
            Text("Tu nota · ${diaCercano(no.dia, hoy)}", style = Estilo.fila, color = color.ink)
            Text(no.motivo, style = Estilo.menor, color = color.danger)
            Botones {
                Boton(if (hay.isEmpty()) "Otra vez" else "Poner la de aquí") { manos.haz { dejaMiNota(no, hay) } }
                Boton(if (hay.isEmpty()) "Descartar" else "Dejar la guardada", onClick = descarta)
            }
        } else NoQuerida("El diario · ${diaCercano(no.dia, hoy)}", no.motivo, otraVez, descarta, modifier)
    }
}
