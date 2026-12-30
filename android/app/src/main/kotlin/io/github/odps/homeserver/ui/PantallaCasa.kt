package io.github.odps.homeserver.ui

import androidx.compose.foundation.Canvas
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.gestures.detectHorizontalDragGestures
import androidx.compose.foundation.gestures.detectTapGestures
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyListScope
import androidx.compose.foundation.lazy.itemsIndexed
import androidx.compose.foundation.lazy.rememberLazyListState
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
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.rotate
import androidx.compose.ui.geometry.CornerRadius
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.hapticfeedback.HapticFeedbackType
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.platform.LocalAccessibilityManager
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.LocalHapticFeedback
import androidx.compose.ui.semantics.ProgressBarRangeInfo
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.clearAndSetSemantics
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.progressBarRangeInfo
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.setProgress
import androidx.compose.ui.semantics.stateDescription
import androidx.compose.ui.text.drawText
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.rememberTextMeasurer
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import io.github.odps.homeserver.aplicacion
import io.github.odps.homeserver.nucleo.Casa
import io.github.odps.homeserver.nucleo.CasaContador
import io.github.odps.homeserver.nucleo.CasaDia
import io.github.odps.homeserver.nucleo.CasaHoy
import io.github.odps.homeserver.nucleo.CasaNivel
import io.github.odps.homeserver.nucleo.CasaTarea
import io.github.odps.homeserver.nucleo.CasaZona
import io.github.odps.homeserver.nucleo.Fallo
import io.github.odps.homeserver.nucleo.Homeserver
import io.github.odps.homeserver.nucleo.Rechazada
import java.time.Duration
import java.time.Instant
import java.time.LocalDate
import kotlin.math.abs
import kotlin.math.roundToInt
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch

private const val PARA_DESHACER = 5_000L // en Casa.kt es lo mismo
private const val OTRA_VEZ = 5_000L // lo que tarda el servidor en pedir los precios que faltan

/** Lo que se hace. En el ámbito de la app: no depende de seguir en la pantalla. */
private class ManosCasa(
    private val casa: Casa, private val ambito: CoroutineScope, private val voz: Voz, private val espera: Duration, private val toque: () -> Unit,
    val abreTarea: (String) -> Unit, val abreContador: (String) -> Unit, val corrige: (Rechazada) -> Unit,
) {
    private fun haz(que: suspend () -> Unit) {
        ambito.launch { que() }
    }

    fun hecha(t: CasaTarea, dia: LocalDate) {
        toque()
        haz {
            casa.hecha(t.id, dia, espera)?.let { voz.di(casaHecha(it, LocalDate.now(CasaZona))) }
        }
    }

    fun noHecha(id: String) = haz { if (!casa.noHecha(id)) voz.di("Ya se ha mandado. La fecha se cambia en la web.") }

    fun apunta(contador: String, dia: LocalDate, valor: Double, enVezDe: String?) {
        toque()
        haz {
            casa.apunta(contador, dia, valor)
            if (enVezDe != null) casa.descarta(enVezDe) // con otro día, la de antes seguiría ahí
        }
    }

    fun lecturaDe(r: Rechazada) = casa.lectura(r)
    fun reintenta(r: Rechazada) = haz { casa.reintenta(r.clave) }
    fun descarta(r: Rechazada) = haz { casa.descarta(r.clave) }
}

@Composable
fun PantallaCasa(nucleo: Homeserver, vuelve: () -> Unit) {
    val casa = nucleo.casa
    val e = mira(casa.hoy)
    AlVolverLaRed { casa.hoy.refresca() }
    val v = e.valor
    val web = web(nucleo)
    val voz = LocalVoz.current
    val aqui = rememberCoroutineScope()
    val toque = LocalHapticFeedback.current
    val app = LocalContext.current.aplicacion
    // Con TalkBack se tarda más en llegar al botón: Android dice cuánto.
    val espera = LocalAccessibilityManager.current?.calculateRecommendedTimeoutMillis(PARA_DESHACER, containsControls = true) ?: PARA_DESHACER

    var tarea by rememberSaveable { mutableStateOf<String?>(null) }
    var contador by rememberSaveable { mutableStateOf<String?>(null) }
    var corrige by rememberSaveable { mutableStateOf<String?>(null) }
    val manos = remember(casa, voz, toque, espera) {
        ManosCasa(
            casa, app.ambito, voz, Duration.ofMillis(espera.coerceAtMost(50_000)), { toque.performHapticFeedback(HapticFeedbackType.ContextClick) },
            { tarea = it }, { contador = it }, { corrige = it.clave; contador = it.cosa },
        )
    }

    val ahora = ahora().withZoneSameInstant(CasaZona)
    val hoy = ahora.toLocalDate()
    val esperan by casa.porMandar.collectAsStateWithLifecycle()
    val malas by casa.rechazadas.collectAsStateWithLifecycle()

    // Si faltan precios, el servidor los está pidiendo: se mira otra vez, y solo una.
    val falta = v?.falta(ahora.toInstant())?.toString()
    var mirado by rememberSaveable { mutableStateOf<String?>(null) }
    LaunchedEffect(falta, e.cargando, e.fallo) {
        if (falta == null || falta == mirado || e.cargando || e.fallo != null) return@LaunchedEffect
        delay(OTRA_VEZ)
        mirado = falta
        aqui.launch { casa.hoy.refresca() } // fuera de aquí, que `cargando` cambia y lo cortaría
    }

    var alDia by rememberSaveable { mutableStateOf(false) }
    Column(Modifier.fillMaxSize()) {
        val como = comoVa(casa, e)
        val estado = when {
            v == null -> ""
            como != null -> listOfNotNull(como, e.de?.takeIf { e.fallo != null }?.let { deCuando(it, ahora) }).joinToString(" · ")
            else -> casaPendiente(v.tareas.filter { it.id !in esperan }, hoy)
        }
        AltoApp("Casa", estado, vuelve, enLaWeb = "Tareas, historial, lecturas antiguas y avisos del precio") { web.abre(app = "casa") }
        Linea()
        Tirable({ casa.hoy.refresca() }, Modifier.weight(1f)) {
            val lista = rememberLazyListState()
            DiceLoNoQuerido(malas.size, lista)
            LazyColumn(Modifier.fillMaxSize(), lista, contentPadding = PaddingValues(horizontal = Medida.s3)) {
                if (malas.isNotEmpty()) {
                    item("s malas") { Cabecera("No ha salido", Modifier.seMueve(this)) }
                    itemsIndexed(malas, { _, r -> r.clave }) { _, r -> NoSalio(r, v, hoy, manos, Modifier.seMueve(this)) }
                }
                when {
                    v != null -> {
                        item("luz") { Luz(v, ahora.toInstant(), hoy, e.fallo != null) }
                        mantenimiento(v.tareas, hoy, esperan, alDia, { alDia = !alDia }, manos) { web.abre(app = "casa") }
                        contadores(v.contadores, hoy, esperan, manos)
                    }
                    e.fallo == Fallo.ServidorAnterior -> item("anterior") { ServidorAnterior("casa", web) }
                    e.fallo != null && !e.cargando -> item("mal") {
                        Vacio("La casa no ha llegado", e.fallo!!.texto, boton = "Probar otra vez") { aqui.launch { casa.hoy.refresca() } }
                    }
                    else -> item("espera") { Esperando() }
                }
                item("pie") { Spacer(Modifier.height(Medida.s4)) }
            }
        }
    }

    if (v == null) return
    tarea?.let { id ->
        key(id) {
            // Como estaba al abrirla, aunque mientras tanto cambie.
            val t = remember { v.tareas.find { it.id == id } }
            if (t == null) LaunchedEffect(Unit) { tarea = null } else HojaCasaTarea(t, hoy, { tarea = null }) { manos.hecha(t, it) }
        }
    }
    contador?.let { id ->
        key(id) {
            val c = remember { v.contadores.find { it.id == id } }
            val clave = remember { corrige }
            val era = remember { malas.find { it.clave == clave }?.let(casa::lectura) }
            fun cierra() {
                contador = null
                corrige = null
            }
            if (c == null) LaunchedEffect(Unit) { cierra() }
            else HojaCasaLectura(c, era, hoy, ::cierra) { dia, valor -> manos.apunta(id, dia, valor, clave) }
        }
    }
}

@Composable
private fun NoSalio(r: Rechazada, v: CasaHoy?, hoy: LocalDate, manos: ManosCasa, modifier: Modifier) {
    val lectura = remember(r) { manos.lecturaDe(r) }
    val c = v?.contadores?.find { it.id == r.cosa }
    if (lectura != null) NoQuerida(
        "${casaContador(r.cosa)}: ${casaCifra(lectura.valor)}${c?.let { " ${it.unidad}" }.orEmpty()}, ${casaDia(lectura.dia, hoy)}", r.motivo,
        { manos.reintenta(r) }, { manos.descarta(r) }, modifier, cambia = if (c != null && !r.enDuda) ({ manos.corrige(r) }) else null,
    ) else NoQuerida("Hecho: ${v?.tareas?.find { it.id == r.cosa }?.nombre ?: "una tarea"}", r.motivo, { manos.reintenta(r) }, { manos.descarta(r) }, modifier)
}

// ---- La luz ----

@Composable
private fun tintaDe(n: CasaNivel): Color = when (n) {
    CasaNivel.BARATA -> color.ok
    CasaNivel.MEDIA -> color.warn
    CasaNivel.CARA -> color.danger
}

@Composable
private fun Luz(v: CasaHoy, ahora: Instant, hoy: LocalDate, sinRed: Boolean) = Column(Modifier.padding(top = Medida.s3)) {
    val deHoy = v.dia(hoy)
    if (deHoy != null) Ahora(deHoy, ahora)
    var manana by rememberSaveable(hoy.toEpochDay()) { mutableStateOf(false) } // pasada la medianoche, otra vez hoy
    Row(Modifier.padding(top = Medida.s2).selectableGroup(), Arrangement.spacedBy(7.dp)) {
        Pildora("Hoy", !manana, papel = Role.RadioButton) { manana = false }
        Pildora("Mañana", manana, papel = Role.RadioButton) { manana = true }
    }
    val d = if (manana) v.dia(hoy.plusDays(1)) else deHoy
    if (d == null) {
        Text(casaSinPrecios(manana, ahora, sinRed), Modifier.padding(vertical = Medida.s3), style = Estilo.titular, color = color.ink2)
    } else {
        val t = d.tramo(ahora)
        if (t != null) Text(casaSinPartir(casaLoMejor(t, ahora)), Modifier.padding(top = Medida.s2), style = Estilo.titular, color = color.ink)
        key(d.dia) { Barras(d, ahora.takeIf { !manana }) }
        d.deDosHoras(ahora)?.let { Text(casaSinPartir(casaSiBastanDos(it, ahora)), Modifier.padding(top = Medida.s2), style = Estilo.cuerpo, color = color.ink2) }
    }
    Text("Red Eléctrica (PVPC, sin impuestos)", Modifier.padding(top = Medida.s2), style = Estilo.menor, color = color.muted)
}

/** Lo primero que se busca: a cuánto está, y si se pone ya o se espera. */
@Composable
private fun Ahora(d: CasaDia, ahora: Instant) {
    val h = d.enCurso(ahora) ?: return
    val tinta = tintaDe(h.nivel)
    Column(Modifier.semantics(mergeDescendants = true) { heading() }) {
        Etiqueta("La luz, ahora")
        FlowRow(
            Modifier.clearAndSetSemantics { contentDescription = "${casaPrecio(h.precio)} euros el kilovatio hora, ${casaNivel(h.nivel)}" },
            Arrangement.spacedBy(8.dp), itemVerticalAlignment = Alignment.Bottom,
        ) {
            // Enorme, pero que con la letra al doble siga cabiendo de un lado a otro.
            Text(casaPrecio(h.precio), style = Estilo.titulo.copy(fontSize = if (letraGrande) 40.sp else 64.sp), color = tinta, maxLines = 1)
            Text("€/kWh · ${casaNivel(h.nivel)}", Modifier.padding(bottom = if (letraGrande) 0.dp else 13.dp), style = Estilo.fila, color = tinta)
        }
        Text(casaVeredicto(d, ahora), style = Estilo.portada, color = color.ink)
    }
}

/**
 * Las horas del día. El dedo por encima dice el precio de cada una. [ahora]: solo si es hoy; lo
 * que ya ha pasado se apaga. La banda de detrás es el tramo que se recomienda.
 */
@Composable
private fun Barras(d: CasaDia, ahora: Instant?) {
    val hs = d.horas
    val tramo = d.tramo(ahora ?: Instant.MIN)
    val enCurso = ahora?.let { t -> hs.indexOfLast { it.desde <= t } } ?: -1
    var elegida by rememberSaveable(enCurso) { mutableStateOf<Int?>(null) } // al cambiar la hora, otra vez la de ahora
    val i = elegida?.takeIf { it in hs.indices } ?: enCurso.takeIf { it >= 0 } ?: hs.indexOfFirst { it.desde == tramo?.desde }.coerceAtLeast(0)

    val toque = LocalHapticFeedback.current
    val ahoraVa by rememberUpdatedState(i)
    fun elige(x: Float, ancho: Int) {
        val n = (x / ancho * hs.size).toInt().coerceIn(hs.indices)
        if (n != ahoraVa) toque.performHapticFeedback(HapticFeedbackType.SegmentFrequentTick)
        elegida = n
    }
    val leida = (if (i == enCurso) "Ahora, " else "") + casaHora(hs[i])
    Text(casaSinPartir(leida), Modifier.padding(top = Medida.s3, bottom = Medida.s1).clearAndSetSemantics {}, style = Estilo.cuerpo.copy(fontWeight = FontWeight.SemiBold), color = color.ink)

    val tintas = CasaNivel.entries.associateWith { tintaDe(it) }
    val c = color
    val banda = aspecto.accentSoft
    val acento = aspecto.accent
    val mide = rememberTextMeasurer()
    val letra = Estilo.cifra.copy(color = c.muted)
    val pie = with(LocalDensity.current) { mide.measure("0", letra).size.height.toDp() } + 6.dp
    Canvas(
        Modifier.fillMaxWidth().height(136.dp + pie)
            .pointerInput(hs) { detectTapGestures { elige(it.x, size.width) } }
            .pointerInput(hs) { detectHorizontalDragGestures(onDragStart = { elige(it.x, size.width) }) { x, _ -> elige(x.position.x, size.width) } }
            .semantics {
                contentDescription = "Precio por horas"
                stateDescription = leida
                progressBarRangeInfo = ProgressBarRangeInfo(i.toFloat(), 0f..hs.lastIndex.coerceAtLeast(1).toFloat(), (hs.size - 2).coerceAtLeast(0))
                setProgress { p -> elegida = p.roundToInt().coerceIn(hs.indices); true }
            },
    ) {
        val alto = size.height - pie.toPx()
        val paso = size.width / hs.size
        val techo = maxOf(hs.maxOf { it.precio }, .01)
        val suelo = minOf(hs.minOf { it.precio }, 0.0)
        val margen = 8.dp.toPx() // para que la más alta no toque el borde de la banda
        fun y(p: Double) = margen + ((techo - p) / (techo - suelo) * (alto - margen)).toFloat()
        val cero = y(0.0)
        val redonda = CornerRadius(3.dp.toPx())

        if (tramo != null) {
            val suyas = hs.indices.filter { hs[it].desde >= tramo.desde && hs[it].desde < tramo.hasta }
            if (suyas.isNotEmpty()) {
                val de = Offset(suyas.first() * paso, 0f)
                val ancho = suyas.size * paso
                drawRoundRect(banda, de, Size(ancho, alto), redonda)
                drawRect(acento, de.copy(y = alto), Size(ancho, 3.dp.toPx())) // y con color parecido, la raya la dice
            }
        }
        val hueco = 1.dp.toPx()
        val minima = 2.dp.toPx() // un precio de cero también se ve
        hs.forEachIndexed { n, h ->
            val punta = y(h.precio)
            val largo = maxOf(abs(cero - punta), minima)
            val arriba = if (h.precio < 0) cero else cero - largo
            val pasada = n < enCurso
            drawRoundRect(tintas.getValue(h.nivel), Offset(n * paso + hueco, arriba), Size(paso - 2 * hueco, largo), redonda, alpha = if (pasada && n != i) .32f else 1f)
            if (n == i) {
                // La que se lee: un marco, para no quitarle su color.
                val x = n * paso + paso / 2
                drawLine(c.ink, Offset(x, 0f), Offset(x, (arriba - 3.dp.toPx()).coerceAtLeast(0f)), 1.5.dp.toPx())
                drawRoundRect(
                    c.ink, Offset(n * paso + hueco, arriba), Size(paso - 2 * hueco, largo), redonda,
                    style = Stroke(1.5.dp.toPx()),
                )
            }
        }
        if (suelo < 0) drawLine(c.field, Offset(0f, cero), Offset(size.width, cero), 1.dp.toPx())
        var libre = 0f
        hs.forEachIndexed { n, h ->
            val hora = h.desde.atZone(CasaZona).hour
            if (hora % 6 != 0) return@forEachIndexed
            val t = mide.measure("$hora", letra)
            val x = (n * paso + paso / 2 - t.size.width / 2).coerceIn(0f, size.width - t.size.width)
            if (x < libre) return@forEachIndexed
            drawText(t, topLeft = Offset(x, alto + 5.dp.toPx()))
            libre = x + t.size.width + 6.dp.toPx()
        }
    }
}

// ---- El mantenimiento ----

private fun LazyListScope.mantenimiento(
    tareas: List<CasaTarea>, hoy: LocalDate, esperan: Set<String>, abierto: Boolean, abre: () -> Unit, manos: ManosCasa, aLaWeb: () -> Unit,
) {
    val (luego, ya) = tareas.partition { it.alDia(hoy) }
    item("s tareas") { Cabecera("Mantenimiento", Modifier.seMueve(this), ya.count { it.id !in esperan }, "por hacer") }
    if (tareas.isEmpty()) item("sin tareas") {
        Column(Modifier.padding(vertical = Medida.s2), Arrangement.spacedBy(Medida.s2)) {
            Text("No hay tareas. Los filtros, la caldera, el detector de humo… se apuntan en la web, y aquí sale lo que toca.", style = Estilo.cuerpo, color = color.ink2)
            Boton("Abrir en la web", onClick = aLaWeb)
        }
    } else if (ya.isEmpty()) item("nada") {
        Text("Nada que hacer por ahora.", Modifier.padding(vertical = Medida.s3), style = Estilo.titular, color = color.ink2)
    }
    itemsIndexed(ya, { _, t -> t.id }, { _, _ -> "tarea" }) { i, t -> UnaTarea(t, hoy, t.id in esperan, i == ya.lastIndex, manos, Modifier.seMueve(this)) }
    if (luego.isEmpty()) return
    item("al dia") {
        val gira = if (abierto) 180f else 0f
        Row(
            Modifier.seMueve(this).fillMaxWidth().clip(RoundedCornerShape(Medida.rS)).clickable(role = Role.Button, onClick = abre).heightIn(min = Medida.tap)
                .semantics { stateDescription = if (abierto) "desplegado" else "plegado" },
            Arrangement.spacedBy(8.dp), Alignment.CenterVertically,
        ) {
            Text("Al día (${luego.size})", Modifier.weight(1f), style = Estilo.boton, color = color.ink2)
            Icon(Iconos.abre, null, Modifier.size(20.dp * crece).rotate(gira), color.muted)
        }
    }
    if (abierto) itemsIndexed(luego, { _, t -> t.id }, { _, _ -> "tarea" }) { i, t ->
        UnaTarea(t, hoy, t.id in esperan, i == luego.lastIndex, manos, Modifier.seMueve(this), aMano = false)
    }
}

/** Tocarla la abre: la nota entera y «otro día». [aMano]: con su «Hecho» al lado. */
@Composable
private fun UnaTarea(t: CasaTarea, hoy: LocalDate, hecha: Boolean, ultima: Boolean, manos: ManosCasa, modifier: Modifier, aMano: Boolean = true) = Column(modifier) {
    val boton: @Composable () -> Unit = {
        if (hecha) Boton("Deshacer") { manos.noHecha(t.id) }
        else if (aMano) Boton("Hecho", Modifier.semantics { contentDescription = "Hecho: ${t.nombre}" }) { manos.hecha(t, LocalDate.now(CasaZona)) } // el de tocar: `hoy` puede ir un minuto por detrás
    }
    Row(Modifier.fillMaxWidth().padding(vertical = 4.dp), Arrangement.spacedBy(10.dp), Alignment.CenterVertically) {
        Column(
            Modifier.weight(1f).clip(RoundedCornerShape(Medida.rS)).clickable(enabled = !hecha, onClickLabel = "Ver y poner otro día", role = Role.Button) { manos.abreTarea(t.id) }
                .heightIn(min = 56.dp).padding(vertical = 8.dp),
            Arrangement.spacedBy(2.dp, Alignment.CenterVertically),
        ) {
            Text(t.nombre, style = Estilo.fila, color = if (hecha) color.muted else color.ink)
            if (hecha) {
                // Con red sale en nada: lo de «sin enviar», solo si se queda.
                val tarda by produceState(false) {
                    delay(PARA_DESHACER + 1_500)
                    value = true
                }
                Text(if (tarda) "Hecha, sin enviar" else "Hecha", style = Estilo.menor, color = aspecto.accent)
            } else {
                val falta = t.faltan(hoy)
                Text(
                    listOf(casaPlazo(t, hoy), casaCada(t)).filter { it.isNotEmpty() }.joinToString(" · "), style = Estilo.menor,
                    color = if (falta < 0) color.danger else if (falta == 0L) color.warn else color.muted,
                )
                if (aMano) t.nota?.let { Text(it, style = Estilo.menor, color = color.muted, maxLines = 2, overflow = TextOverflow.Ellipsis) }
            }
        }
        if (!letraGrande) boton()
    }
    if (letraGrande && (hecha || aMano)) Row(Modifier.padding(bottom = 10.dp)) { boton() }
    if (!ultima) Linea()
}

// ---- Los contadores ----

private fun LazyListScope.contadores(cs: List<CasaContador>, hoy: LocalDate, esperan: Set<String>, manos: ManosCasa) {
    if (cs.isEmpty()) return
    item("s contadores") { Cabecera("Contadores", Modifier.seMueve(this)) }
    itemsIndexed(cs, { _, c -> "c ${c.id}" }, { _, _ -> "contador" }) { i, c ->
        Column(Modifier.seMueve(this)) {
            Row(
                Modifier.fillMaxWidth().clip(RoundedCornerShape(Medida.rS)).clickable(role = Role.Button, onClickLabel = "Apuntar lo que marca") { manos.abreContador(c.id) }
                    .heightIn(min = 64.dp).padding(vertical = 10.dp),
                Arrangement.spacedBy(14.dp), Alignment.CenterVertically,
            ) {
                Column(Modifier.weight(1f), Arrangement.spacedBy(2.dp)) {
                    FlowRow(horizontalArrangement = Arrangement.spacedBy(10.dp), itemVerticalAlignment = Alignment.CenterVertically) {
                        Text(casaContador(c.id), style = Estilo.fila, color = color.ink)
                        c.ultima?.let { Text("${casaCifra(it.valor)} ${c.unidad}", style = Estilo.cifra.copy(fontSize = 15.sp), color = color.ink2) }
                    }
                    Text(listOfNotNull(casaLeido(c, hoy), "sin enviar".takeIf { c.id in esperan }).joinToString(" · "), style = Estilo.menor, color = color.muted)
                }
                Row(Modifier.size(32.dp * crece).background(aspecto.accentSoft, CircleShape), Arrangement.Center, Alignment.CenterVertically) {
                    Icon(Iconos.mas, null, Modifier.size(19.dp * crece), aspecto.accent)
                }
            }
            if (i < cs.lastIndex) Linea()
        }
    }
}
