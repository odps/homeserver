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
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.hideFromAccessibility
import androidx.compose.ui.semantics.progressBarRangeInfo
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.setProgress
import androidx.compose.ui.semantics.stateDescription
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.drawText
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.rememberTextMeasurer
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.text.withStyle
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
import io.github.odps.homeserver.nucleo.CasaTramo
import io.github.odps.homeserver.nucleo.CasaZona
import io.github.odps.homeserver.nucleo.Fallo
import io.github.odps.homeserver.nucleo.Homeserver
import io.github.odps.homeserver.nucleo.Rechazada
import java.time.Duration
import java.time.Instant
import java.time.LocalDate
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

    fun apunta(contador: String, dia: LocalDate, valor: Double, vista: Double?, enVezDe: String?) {
        toque()
        haz {
            casa.apunta(contador, dia, valor, vista)
            if (enVezDe != null) casa.descarta(enVezDe) // con otro día, la de antes seguiría ahí
        }
    }

    fun lecturaDe(r: Rechazada) = casa.lectura(r)
    fun laQueHay(r: Rechazada) = casa.laQueHay(r)
    fun sustituye(r: Rechazada) = haz { casa.sustituye(r) }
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
            como != null -> listOfNotNull(como, e.de?.takeIf { e.fallo != null }?.let { deCuando(it, ahora).replaceFirstChar(Char::lowercase) }).joinToString(" · ")
            else -> casaPendiente(v.tareas.filter { it.id !in esperan }, hoy)
        }
        AltoApp("Casa", estado, vuelve, enLaWeb = "Tareas, historial, lecturas antiguas y avisos del precio") { web.abre(app = "casa") }
        Linea()
        Tirable({ casa.hoy.refresca() }, Modifier.weight(1f)) {
            val lista = rememberLazyListState()
            DiceLoNoQuerido(malas.size, lista)
            LazyColumn(Modifier.fillMaxSize(), lista, contentPadding = PaddingValues(horizontal = Medida.s3)) {
                if (malas.isNotEmpty()) {
                    item("s malas") { Cabecera("No se ha guardado", Modifier.seMueve(this)) }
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
                        Vacio("La casa no ha llegado", texto = e.fallo!!.texto, boton = "Probar otra vez") { aqui.launch { casa.hoy.refresca() } }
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
            val mala = remember { malas.find { it.clave == clave } }
            fun cierra() {
                contador = null
                corrige = null
            }
            if (c == null) LaunchedEffect(Unit) { cierra() }
            else HojaCasaLectura(c, mala?.let(casa::lectura), mala?.let(casa::laQueHay), hoy, ::cierra) { dia, valor, vista -> manos.apunta(id, dia, valor, vista, clave) }
        }
    }
}

@Composable
private fun NoSalio(r: Rechazada, v: CasaHoy?, hoy: LocalDate, manos: ManosCasa, modifier: Modifier) {
    val lectura = remember(r) { manos.lecturaDe(r) }
    val c = v?.contadores?.find { it.id == r.cosa }
    val hay = remember(r) { manos.laQueHay(r) }
    if (lectura != null && hay != null) Column(modifier.fillMaxWidth().padding(vertical = 10.dp), Arrangement.spacedBy(3.dp)) {
        val u = c?.let { " ${it.unidad}" }.orEmpty()
        Text("${casaContador(r.cosa)}: ya hay una lectura de${casaDe(lectura.dia, hoy)}, ${casaCifra(hay.valor)}$u", style = Estilo.fila, color = color.ink)
        Text("Has apuntado ${casaCifra(lectura.valor)}$u. Si la cambias, la otra se pierde.", style = Estilo.menor, color = color.ink2)
        Botones {
            Boton("Sustituir ${casaCifra(hay.valor)} por ${casaCifra(lectura.valor)}") { manos.sustituye(r) }
            Boton("Dejar ${casaCifra(hay.valor)}") { manos.descarta(r) }
        }
    } else if (lectura != null) NoQuerida(
        "${casaContador(r.cosa)}: ${casaCifra(lectura.valor)}${c?.let { " ${it.unidad}" }.orEmpty()}, ${casaDia(lectura.dia, hoy)}", r.motivo,
        { manos.reintenta(r) }, { manos.descarta(r) }, modifier, cambia = if (c != null && !r.enDuda) ({ manos.corrige(r) }) else null,
    ) else NoQuerida("Hecho: ${v?.tareas?.find { it.id == r.cosa }?.nombre ?: "una tarea"}", r.motivo, { manos.reintenta(r) }, { manos.descarta(r) }, modifier)
}

// ---- La luz ----

@Composable
private fun tintaDe(n: CasaNivel): Color = when (n) {
    CasaNivel.BARATA -> color.ok
    CasaNivel.MEDIA -> color.field
    CasaNivel.CARA -> color.warn
}

@Composable
private fun Luz(v: CasaHoy, ahora: Instant, hoy: LocalDate, sinRed: Boolean) = Column(Modifier.padding(top = Medida.s3)) {
    val deHoy = v.dia(hoy)
    if (deHoy != null) Ahora(deHoy, ahora, v.dia(hoy.plusDays(1))?.tramo(Instant.MIN))
    var manana by rememberSaveable(hoy.toEpochDay()) { mutableStateOf(false) } // pasada la medianoche, otra vez hoy
    Row(Modifier.padding(top = Medida.s2).selectableGroup(), Arrangement.spacedBy(7.dp)) {
        Pildora("Hoy", !manana, papel = Role.RadioButton) { manana = false }
        Pildora("Mañana", manana, papel = Role.RadioButton) { manana = true }
    }
    val d = if (manana) v.dia(hoy.plusDays(1)) else deHoy
    if (d == null) {
        Text(casaSinPrecios(manana, ahora, sinRed), Modifier.padding(vertical = Medida.s3), style = Estilo.titular, color = color.ink2)
    } else {
        if (manana) d.tramo(ahora)?.let { Text(casaSinPartir(casaManana(it)), Modifier.padding(top = Medida.s2), style = Estilo.titular, color = color.ink) }
        key(d.dia) { Tira(d, ahora.takeIf { !manana }) }
        d.deDosHoras(ahora)?.let { Text(casaSinPartir(casaSiBastanDos(it, ahora)), Modifier.padding(top = Medida.s2), style = Estilo.cuerpo, color = color.ink2) }
    }
    Text("Red Eléctrica (PVPC, sin impuestos)", Modifier.padding(top = Medida.s2), style = Estilo.menor, color = color.muted)
}

/** Lo primero que se busca: si se pone ya o se espera. Y debajo, a cuánto está. */
@Composable
private fun Ahora(d: CasaDia, ahora: Instant, manana: CasaTramo?) {
    val h = d.enCurso(ahora) ?: return
    Column(Modifier.semantics(mergeDescendants = true) { heading() }, Arrangement.spacedBy(Medida.s1)) {
        Manda(casaSinPartir(casaVeredicto(d, ahora)))
        Text(
            buildAnnotatedString {
                append("Ahora ")
                withStyle(SpanStyle(color.ink, 18.sp, FontWeight.SemiBold)) { append(casaSinPartir("${casaPrecio(h.precio)} €/kWh")) }
                append(", ${casaNivel(h.nivel)}")
                casaYLuego(d, ahora, manana)?.let { append(" · ${casaSinPartir(it)}") }
            },
            style = Estilo.cuerpo, color = color.ink2,
        )
    }
}

/**
 * Las horas del día, con el color de lo que cuestan. El dedo por encima dice el precio de cada una. [ahora]: solo
 * si es hoy; lo que ya ha pasado se apaga. La raya de debajo es el tramo que se recomienda.
 */
@Composable
private fun Tira(d: CasaDia, ahora: Instant?) {
    val hs = d.horas
    val tramo = casaRecomienda(d, ahora ?: Instant.MIN)
    val enCurso = ahora?.let { t -> hs.indexOfLast { it.desde <= t } } ?: -1
    var elegida by rememberSaveable(enCurso) { mutableStateOf<Int?>(null) } // al cambiar la hora, otra vez la de ahora
    val tocada = elegida?.takeIf { it in hs.indices }
    val i = tocada ?: enCurso.takeIf { it >= 0 } ?: hs.indexOfFirst { it.desde == tramo?.desde }.coerceAtLeast(0)

    val toque = LocalHapticFeedback.current
    val ahoraVa by rememberUpdatedState(i)
    fun elige(x: Float, ancho: Int) {
        val n = (x / ancho * hs.size).toInt().coerceIn(hs.indices)
        if (n != ahoraVa) toque.performHapticFeedback(HapticFeedbackType.SegmentFrequentTick)
        elegida = n
    }
    val leida = (if (i == enCurso) "Ahora, " else "") + casaHora(hs[i])

    val tintas = CasaNivel.entries.associateWith { tintaDe(it) }
    val c = color
    val acento = aspecto.accent
    val mide = rememberTextMeasurer()
    val letra = Estilo.menor.copy(color = c.muted, fontSize = 11.sp, fontFeatureSettings = "tnum")
    val renglon = with(LocalDensity.current) { mide.measure("0", letra).size.height.toDp() }
    Canvas(
        Modifier.padding(top = Medida.s2).fillMaxWidth().height(48.dp + renglon + 9.dp)
            .pointerInput(hs) { detectTapGestures { elige(it.x, size.width) } }
            .pointerInput(hs) { detectHorizontalDragGestures(onDragStart = { elige(it.x, size.width) }) { x, _ -> elige(x.position.x, size.width) } }
            .semantics {
                contentDescription = "Precio por horas"
                stateDescription = leida
                progressBarRangeInfo = ProgressBarRangeInfo(i.toFloat(), 0f..hs.lastIndex.coerceAtLeast(1).toFloat(), (hs.size - 2).coerceAtLeast(0))
                setProgress { p -> elegida = p.roundToInt().coerceIn(hs.indices); true }
            },
    ) {
        val alto = 48.dp.toPx()
        val paso = size.width / hs.size
        val hueco = .75.dp.toPx()
        val redonda = CornerRadius(3.dp.toPx())
        hs.forEachIndexed { n, h ->
            drawRoundRect(tintas.getValue(h.nivel), Offset(n * paso + hueco, 0f), Size(paso - 2 * hueco, alto), redonda, alpha = if (n < enCurso) .32f else 1f)
        }
        // La de ahora, y la que se lee si es otra. Antes que el rótulo del tramo, que si no lo cruza la raya.
        for (n in setOf(enCurso, tocada ?: enCurso)) if (n >= 0) {
            val raya = 2.dp.toPx()
            drawRoundRect(c.ink, Offset(n * paso + raya / 2, raya / 2), Size(paso - raya, alto - raya), redonda, style = Stroke(raya))
        }
        if (tramo != null) {
            val suyas = hs.indices.filter { hs[it].desde >= tramo.desde && hs[it].desde < tramo.hasta }
            if (suyas.isNotEmpty()) {
                val x = suyas.first() * paso
                val ancho = suyas.size * paso
                drawRect(acento, Offset(x + hueco, alto + 2.dp.toPx()), Size(ancho - 2 * hueco, 3.dp.toPx()))
                // Sobre su propio fondo, que debajo puede haber cualquiera de los tres.
                val t = mide.measure(casaCorto(tramo), letra.copy(color = c.ink, fontWeight = FontWeight.Bold))
                val aire = 4.dp.toPx()
                if (t.size.width + 2 * aire <= ancho) {
                    val de = Offset(x + (ancho - t.size.width) / 2, (alto - t.size.height) / 2)
                    drawRoundRect(c.card, de - Offset(aire, 1.dp.toPx()), Size(t.size.width + 2 * aire, t.size.height + 2.dp.toPx()), CornerRadius(5.dp.toPx()))
                    drawText(t, topLeft = de)
                }
            }
        }
        var libre = 0f
        hs.forEachIndexed { n, h ->
            val hora = h.desde.atZone(CasaZona).hour
            if (hora % 3 != 0) return@forEachIndexed
            val t = mide.measure("$hora", letra)
            val x = (n * paso + paso / 2 - t.size.width / 2).coerceIn(0f, size.width - t.size.width)
            if (x < libre) return@forEachIndexed
            drawText(t, topLeft = Offset(x, alto + 7.dp.toPx()))
            libre = x + t.size.width + 6.dp.toPx()
        }
    }
    // Sin tocar nada, las cifras del día: la hora de ahora ya está arriba.
    Text(
        casaSinPartir(if (tocada != null) leida else casaCifras(d)), Modifier.padding(top = Medida.s1).semantics { if (tocada != null) hideFromAccessibility() },
        style = Estilo.cuerpo, color = if (tocada != null) color.ink else color.ink2,
    )
}

// ---- El mantenimiento ----

private fun LazyListScope.mantenimiento(
    tareas: List<CasaTarea>, hoy: LocalDate, esperan: Set<String>, abierto: Boolean, abre: () -> Unit, manos: ManosCasa, aLaWeb: () -> Unit,
) {
    val (luego, ya) = tareas.partition { it.alDia(hoy) }
    item("s tareas") { Cabecera("Toca en casa", Modifier.seMueve(this), ya.count { it.id !in esperan }, "por hacer") }
    if (tareas.isEmpty()) item("sin tareas") {
        Column(Modifier.padding(vertical = Medida.s2), Arrangement.spacedBy(Medida.s2)) {
            Text("Aún no hay tareas, como limpiar los filtros o revisar la caldera.", style = Estilo.cuerpo, color = color.ink2)
            Boton("Crear la primera en la web", onClick = aLaWeb)
        }
    } else if (ya.isEmpty()) item("nada") {
        Text("Nada por ahora.", Modifier.padding(vertical = Medida.s3), style = Estilo.titular, color = color.ink2)
    }
    itemsIndexed(ya, { _, t -> t.id }, { _, _ -> "tarea" }) { i, t -> UnaTarea(t, hoy, t.id in esperan, i == ya.lastIndex, manos, Modifier.seMueve(this)) }
    if (luego.isEmpty()) return
    item("al dia") {
        Plegable("Al día · ${luego.size}", abierto, Modifier.seMueve(this), abre)
    }
    if (abierto) itemsIndexed(luego, { _, t -> t.id }, { _, _ -> "tarea" }) { i, t ->
        UnaTarea(t, hoy, t.id in esperan, i == luego.lastIndex, manos, Modifier.seMueve(this), aMano = false)
    }
}

/** Tocarla la abre: la nota entera y «otro día». [aMano]: con su «Hecha» al lado. */
@Composable
private fun UnaTarea(t: CasaTarea, hoy: LocalDate, hecha: Boolean, ultima: Boolean, manos: ManosCasa, modifier: Modifier, aMano: Boolean = true) = Column(modifier) {
    val boton: @Composable () -> Unit = {
        if (hecha) Boton("Deshacer") { manos.noHecha(t.id) }
        else if (aMano) Boton("Hecha", Modifier.semantics { contentDescription = "Hecha: ${t.nombre}" }, Clase.LISTA) { manos.hecha(t, LocalDate.now(CasaZona)) } // el de tocar: `hoy` puede ir un minuto por detrás
    }
    Row(Modifier.fillMaxWidth().padding(vertical = 4.dp), Arrangement.spacedBy(10.dp), Alignment.CenterVertically) {
        Column(
            Modifier.weight(1f).clip(RoundedCornerShape(Medida.rS)).clickable(enabled = !hecha, onClickLabel = "Ver y poner otro día", role = Role.Button) { manos.abreTarea(t.id) }
                .heightIn(min = 56.dp).padding(vertical = 8.dp),
            Arrangement.spacedBy(2.dp, Alignment.CenterVertically),
        ) {
            Text(t.nombre, style = Estilo.fila, color = if (hecha) color.muted else color.ink)
            if (hecha) {
                // Con red sale en nada: lo de «por mandar», solo si se queda.
                val tarda by produceState(false) {
                    delay(PARA_DESHACER + 1_500)
                    value = true
                }
                Text(if (tarda) "Hecha, por mandar" else "Hecha", style = Estilo.menor, color = aspecto.accent)
            } else {
                val falta = t.faltan(hoy)
                Text(
                    sinPartir(listOf(casaPlazo(t, hoy), casaCada(t)).filter { it.isNotEmpty() }.joinToString(" · ")), style = Estilo.menor,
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
                    Text(listOfNotNull(casaLeido(c, hoy), "por mandar".takeIf { c.id in esperan }).joinToString(" · "), style = Estilo.menor, color = color.muted)
                }
                Row(Modifier.size(32.dp * crece).background(aspecto.accentSoft, CircleShape), Arrangement.Center, Alignment.CenterVertically) {
                    Icon(Iconos.mas, null, Modifier.size(19.dp * crece), aspecto.accent)
                }
            }
            if (i < cs.lastIndex) Linea()
        }
    }
}
