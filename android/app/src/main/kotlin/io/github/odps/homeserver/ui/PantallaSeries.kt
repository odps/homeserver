package io.github.odps.homeserver.ui

import android.graphics.BitmapFactory
import android.os.SystemClock
import android.util.LruCache
import androidx.activity.compose.BackHandler
import androidx.compose.animation.AnimatedContent
import androidx.compose.animation.Crossfade
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.slideInVertically
import androidx.compose.animation.togetherWith
import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.isSystemInDarkTheme
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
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
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.lazy.itemsIndexed
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.foundation.selection.selectableGroup
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.input.TextFieldState
import androidx.compose.foundation.text.input.rememberTextFieldState
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.produceState
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.saveable.rememberSaveableStateHolder
import androidx.compose.runtime.setValue
import androidx.compose.runtime.staticCompositionLocalOf
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.graphics.asImageBitmap
import androidx.compose.ui.graphics.compositeOver
import androidx.compose.ui.hapticfeedback.HapticFeedback
import androidx.compose.ui.hapticfeedback.HapticFeedbackType
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.LocalHapticFeedback
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.clearAndSetSemantics
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.text.withStyle
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.em
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import io.github.odps.homeserver.aplicacion
import io.github.odps.homeserver.nucleo.Fallo
import io.github.odps.homeserver.nucleo.Homeserver
import io.github.odps.homeserver.nucleo.Rechazada
import io.github.odps.homeserver.nucleo.Series
import io.github.odps.homeserver.nucleo.SeriesAhora
import io.github.odps.homeserver.nucleo.SeriesCapitulo
import io.github.odps.homeserver.nucleo.SeriesEstado
import io.github.odps.homeserver.nucleo.SeriesFila
import io.github.odps.homeserver.nucleo.SeriesMarca
import io.github.odps.homeserver.nucleo.SeriesSale
import io.github.odps.homeserver.nucleo.SeriesTeToca
import io.github.odps.homeserver.nucleo.SeriesZona
import java.time.Instant
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext

private const val SE_ORDENA = 4_000L // tras el último toque: que no se muevan bajo el dedo
private const val REBOTE = 500L // dos toques seguidos en el mismo sitio marcarían dos capítulos
private const val CON_FILTRO = 8 // con menos series, sobra

/** Lo que se hace con las series. En el ámbito de la app: no depende de seguir en la pantalla. */
class ManosSeries(private val series: Series, private val ambito: CoroutineScope, private val toque: HapticFeedback, private val voz: Voz, val abre: (String) -> Unit) {
    private var ultima = "" to 0L
    private var recien = emptySet<Long>() to 0L

    fun haz(que: suspend () -> Unit) {
        ambito.launch { que() }
    }

    /** El que le toca. Tras el toque, en ese sitio hay ya otro capítulo. */
    fun visto(s: SeriesFila, c: SeriesCapitulo) {
        val ya = SystemClock.uptimeMillis()
        if (ultima.first == s.id && ya - ultima.second < REBOTE) return
        ultima = s.id to ya
        marca(SeriesMarca(s, listOf(c)))
    }

    fun marca(m: SeriesMarca) {
        // Tras «He visto la temporada», en ese sitio está ya «Desmarcar»: el segundo toque quitaría también lo de antes.
        val ya = SystemClock.uptimeMillis()
        if (m.capitulos.isEmpty() || ya - recien.second < REBOTE && m.capitulos.any { it.id in recien.first }) return
        recien = m.capitulos.mapTo(HashSet()) { it.id } to ya
        toque.performHapticFeedback(HapticFeedbackType.ContextClick)
        val antes = series.rechazadas.value.mapTo(HashSet()) { it.clave }
        haz {
            series.marca(m)
            if (series.rechazadas.value.any { it.cosa == m.serie.id && it.clave !in antes }) voz.di(dichoAlFallar(m))
        }
        voz.di(dichoAlMarcar(m), "Deshacer", { haz { series.deshaz(m) } })
    }

    fun estado(id: String, estado: SeriesEstado) = haz { series.estado(id, estado) }
    fun reintenta(clave: String) = haz { series.reintenta(clave) }
    fun descarta(clave: String) = haz { series.descarta(clave) }
}

@Composable
fun PantallaSeries(nucleo: Homeserver, vuelve: () -> Unit) {
    val app = LocalContext.current.aplicacion
    val series = nucleo.series
    val e = mira(series.lista)
    AlVolverLaRed { series.lista.refresca() }
    val web = web(nucleo)
    val voz = LocalVoz.current
    val toque = LocalHapticFeedback.current
    var abierta by rememberSaveable { mutableStateOf<String?>(null) }
    var todas by rememberSaveable { mutableStateOf(false) }
    val nombre = rememberTextFieldState()
    val manos = remember(series, toque, voz) { ManosSeries(series, app.ambito, toque, voz) { abierta = it } }
    val carteles = remember(series) { CartelesSeries(series) }
    val ahora = ahora()
    val t = ahora.toInstant()
    val lista = e.valor
    val vista = remember(lista, t) { lista?.ahora(t) }
    val tocan = enSuSitio(vista?.teToca.orEmpty())
    val rechazadas = series.rechazadas.collectAsStateWithLifecycle().value
    val aqui = rememberCoroutineScope()
    BackHandler(abierta != null) { abierta = null }

    CompositionLocalProvider(LocalCarteles provides carteles) {
        val guarda = rememberSaveableStateHolder()
        Crossfade(abierta, animationSpec = corto(), label = "ficha") { id ->
            if (id != null) {
                PantallaFichaSeries(id, series, lista, t, manos, web) { abierta = null }
                return@Crossfade
            }
            Column(Modifier.fillMaxSize().imePadding()) {
                val anterior = e.fallo == Fallo.ServidorAnterior && e.de == null
                AltoApp(
                    "Series",
                    listOfNotNull(vista?.takeIf { lista!!.series.isNotEmpty() }?.let { v -> porVerSeries(v.teToca.sumOf { it.quedan }) }, comoVa(series, e.copy(fallo = null))).joinToString(" · "),
                    vuelve, enLaWeb = "Buscar series, las pelis y los juegos",
                ) { web.abre(app = "series") }
                if (!anterior) Row(Modifier.padding(horizontal = Medida.s3).selectableGroup(), Arrangement.spacedBy(22.dp)) {
                    Solapa("Ahora", !todas) { todas = false }
                    Solapa("Mis series", todas) { todas = true }
                }
                Linea()
                // Cada solapa guarda por dónde iba.
                guarda.SaveableStateProvider(todas) {
                    Tirable({ series.lista.refresca() }, Modifier.weight(1f)) {
                        val suLista = rememberLazyListState()
                        DiceLoNoQuerido(rechazadas.size, suLista)
                        LazyColumn(Modifier.fillMaxSize(), suLista, contentPadding = PaddingValues(horizontal = Medida.s3)) {
                            item("alto") {
                                Spacer(Modifier.height(1.dp)) // siempre el primero: al reordenarse, la lista no se va detrás de una fila
                                NotaVieja(e, ahora, Modifier.padding(top = Medida.s3))
                            }
                            noQuiso(rechazadas, lista?.series.orEmpty(), manos)
                            when {
                                anterior -> item("anterior") { ServidorAnterior("series", web) }
                                vista == null && e.fallo != null && !e.cargando -> item("mal") {
                                    Vacio("Tus series no han llegado", texto = e.fallo!!.texto, boton = "Probar otra vez") { aqui.launch { series.lista.refresca() } }
                                }
                                vista == null -> item("espera") { Esperando() }
                                lista!!.series.isEmpty() -> item("vacia") {
                                    Vacio("Aún no sigues ninguna", boton = "Añadir una serie") { web.abre(ruta = SERIES_WEB) }
                                }
                                todas -> mias(lista.series, nombre, t, manos) { web.abre(ruta = SERIES_WEB) }
                                else -> deAhora(vista, tocan, t, manos)
                            }
                            item("pie") { Spacer(Modifier.height(Medida.s4)) }
                        }
                    }
                }
            }
        }
    }
}

/** Donde se buscan y se siguen. */
const val SERIES_WEB = "/series/series"

fun LazyListScope.noQuiso(suyas: List<Rechazada>, series: List<SeriesFila>, manos: ManosSeries) {
    if (suyas.isEmpty()) return
    item("s no") { Cabecera("No se ha guardado", Modifier.seMueve(this)) }
    itemsIndexed(suyas, { _, r -> r.clave }) { _, r ->
        val que = if (r.op == "show.state") "Cambiar el estado" else "Marcar capítulos"
        val nombre = series.find { it.id == r.cosa }?.nombre
        NoQuerida(listOfNotNull(que, nombre).joinToString(" de "), r.motivo, { manos.reintenta(r.clave) }, { manos.descarta(r.clave) }, Modifier.seMueve(this))
    }
}

// ---- Ahora ----

private fun LazyListScope.deAhora(v: SeriesAhora, tocan: List<SeriesTeToca>, ahora: Instant, manos: ManosSeries) {
    if (v.teToca.isEmpty()) item("al dia") { AlDia(v.alDia, ahora) }
    items(tocan.take(1), { it.serie.id }) { LaQueToca(it, manos, Modifier.seMueve(this)) }
    if (tocan.size > 1) item("s te toca") { Cabecera("También te toca", cuantas = tocan.size - 1, de = "series") }
    itemsIndexed(tocan.drop(1), { _, t -> t.serie.id }) { i, t -> OtraQueToca(t, i == tocan.size - 2, manos, Modifier.seMueve(this)) }
    if (v.proximos.isNotEmpty()) {
        item("s proximos") { Cabecera("Próximos") }
        v.proximos.forEach { (dia, suyos) -> item("dia $dia") { UnDiaDeSeries(dia, suyos, ahora, manos, Modifier.seMueve(this)) } }
    }
}

/** Todo visto: lo que manda es cuándo sale algo. */
@Composable
private fun AlDia(alDia: List<SeriesFila>, ahora: Instant) {
    val primera = alDia.firstOrNull()
    val c = primera?.proximo(ahora)
    Column(Modifier.padding(top = aire).semantics(mergeDescendants = true) { heading() }, Arrangement.spacedBy(Medida.s1)) {
        Manda(if (alDia.isEmpty()) "Ninguna serie a medias" else "Vas al día")
        if (alDia.isNotEmpty()) Text(
            if (c == null) "Aún no hay fecha para lo siguiente." else "Lo siguiente es ${listOfNotNull(primera.nombre, cuandoSale(c, ahora)).joinToString(", ")}.",
            style = Estilo.texto, color = color.ink2,
        )
    }
}

/** El orden cambia al marcar: que lo haga cuando se deja de tocar. */
@Composable
private fun enSuSitio(todas: List<SeriesTeToca>): List<SeriesTeToca> {
    val ids = todas.map { it.serie.id }
    var orden by remember { mutableStateOf(ids) }
    LaunchedEffect(ids) {
        if (orden == ids) return@LaunchedEffect
        delay(SE_ORDENA)
        orden = ids
    }
    return todas.sortedBy { t -> orden.indexOf(t.serie.id).let { if (it < 0) Int.MAX_VALUE else it } }
}

private fun pieDe(t: SeriesTeToca) = listOfNotNull(if (t.capitulo == null) "Te quedan ${t.quedan}" else quedanSeries(t.quedan), t.capitulo?.let(::estrenoDe)).joinToString(" · ")

/** La primera, en grande, que suele ser la que se va a ver. */
@Composable
private fun LaQueToca(t: SeriesTeToca, manos: ManosSeries, modifier: Modifier) {
    val s = t.serie
    val c = t.capitulo
    Row(modifier.fillMaxWidth().padding(top = Medida.s3, bottom = Medida.s1), Arrangement.spacedBy(Medida.s3)) {
        if (!letraGrande) CartelSeries(s, CARTEL_GRANDE, Modifier.clearAndSetSemantics {}.clickable { manos.abre(s.id) })
        Column(Modifier.weight(1f), Arrangement.spacedBy(Medida.s2)) {
            Column(
                Modifier.fillMaxWidth().clip(RoundedCornerShape(Medida.rS)).clickable(role = Role.Button, onClickLabel = "Abrir") { manos.abre(s.id) },
                Arrangement.spacedBy(2.dp),
            ) {
                Text(s.nombre, style = Estilo.titular, color = color.ink, maxLines = 3, overflow = TextOverflow.Ellipsis)
                CapituloQueToca(c)
                Text(pieDe(t), style = Estilo.menor, color = color.muted)
            }
            if (c == null) Text("Ábrela para seguir marcando.", style = Estilo.menor, color = color.ink2)
            else Boton("Visto", Modifier.fillMaxWidth().semantics { contentDescription = "Visto: ${c.codigo} de ${s.nombre}" }, Clase.ACENTO) { manos.visto(s, c) }
        }
    }
}

@Composable
private fun OtraQueToca(t: SeriesTeToca, ultima: Boolean, manos: ManosSeries, modifier: Modifier) = Column(modifier) {
    val s = t.serie
    val c = t.capitulo
    val visto = @Composable { if (c != null) Boton("Visto", Modifier.semantics { contentDescription = "Visto: ${c.codigo} de ${s.nombre}" }, Clase.LISTA) { manos.visto(s, c) } }
    Row(Modifier.fillMaxWidth().padding(vertical = 10.dp), Arrangement.spacedBy(12.dp), Alignment.CenterVertically) {
        Row(
            Modifier.weight(1f).clip(RoundedCornerShape(Medida.rS)).clickable(role = Role.Button, onClickLabel = "Abrir") { manos.abre(s.id) },
            Arrangement.spacedBy(14.dp), Alignment.CenterVertically,
        ) {
            if (!letraGrande) CartelSeries(s, 72.dp)
            Column(Modifier.weight(1f), Arrangement.spacedBy(2.dp)) {
                Text(s.nombre, style = Estilo.fila, color = color.ink, maxLines = 3, overflow = TextOverflow.Ellipsis)
                AlCambiar(c) { Text(conCodigo(it), style = Estilo.cuerpo, color = color.ink, maxLines = 2, overflow = TextOverflow.Ellipsis) }
                Text(pieDe(t), style = Estilo.menor, color = color.muted)
            }
        }
        if (!letraGrande) visto()
    }
    if (letraGrande) Box(Modifier.padding(bottom = 10.dp)) { visto() }
    if (!ultima) Linea()
}

/** Al marcarlo, el siguiente entra desde abajo. */
@Composable
private fun AlCambiar(c: SeriesCapitulo?, dentro: @Composable (SeriesCapitulo) -> Unit) = AnimatedContent(
    c, transitionSpec = { (fadeIn(corto()) + slideInVertically(corto(220)) { it / 2 }) togetherWith fadeOut(corto(90)) }, contentKey = { it?.id }, label = "capítulo",
) { x -> if (x == null) Spacer(Modifier) else dentro(x) }

/** Lo que manda en la pantalla: «5×09». */
@Composable
fun CapituloQueToca(c: SeriesCapitulo?) = AlCambiar(c) { x ->
    Column {
        Manda(x.aLaVista, Modifier.semantics { contentDescription = x.codigo })
        x.titulo?.let { Text(it, style = Estilo.cuerpo, color = color.ink, maxLines = 3, overflow = TextOverflow.Ellipsis) }
    }
}

@Composable
private fun conCodigo(c: SeriesCapitulo) = buildAnnotatedString {
    withStyle(SpanStyle(aspecto.accent, fontWeight = FontWeight.Bold)) { append(c.aLaVista) }
    c.titulo?.let { append("  $it") }
}

@Composable
private fun UnDiaDeSeries(dia: String, suyos: List<SeriesSale>, ahora: Instant, manos: ManosSeries, modifier: Modifier) = Column(modifier.padding(top = Medida.s3)) {
    Text(diaDeEstreno(dia, ahora), Modifier.semantics { heading() }, style = Estilo.boton, color = color.ink2)
    suyos.forEach { x ->
        val c = x.capitulo
        Row(
            Modifier.fillMaxWidth().clip(RoundedCornerShape(Medida.rS)).clickable(role = Role.Button, onClickLabel = "Abrir") { manos.abre(x.serie.id) }
                .heightIn(min = 56.dp).padding(vertical = 8.dp),
            Arrangement.spacedBy(12.dp), Alignment.CenterVertically,
        ) {
            val hora = c.hora?.let { horaDe(it, SeriesZona) }
            val como = if (c.visto) "visto" else if (c.haSalido(ahora)) "ya ha salido" else hora.orEmpty()
            Column(Modifier.weight(1f), Arrangement.spacedBy(1.dp)) {
                Text(x.serie.nombre, style = Estilo.fila.copy(fontWeight = FontWeight.Medium), color = color.ink, maxLines = 2, overflow = TextOverflow.Ellipsis)
                Text(conCodigo(c), style = Estilo.menor, color = color.ink2)
                estrenoDe(c)?.let { Text(it, style = Estilo.menor, color = aspecto.accent) }
                if (letraGrande && como.isNotEmpty()) Text(como, style = Estilo.menor, color = color.muted)
            }
            if (!letraGrande) Text(como, style = Estilo.menor, color = color.muted)
        }
    }
}

// ---- Mis series ----

private fun LazyListScope.mias(todas: List<SeriesFila>, nombre: TextFieldState, ahora: Instant, manos: ManosSeries, anade: () -> Unit) {
    item("anade") { Boton("Añadir una serie", Modifier.padding(top = Medida.s3).fillMaxWidth(), onClick = anade) }
    if (todas.size > CON_FILTRO) item("filtro") { Box(Modifier.padding(top = Medida.s3)) { Campo("Buscar en las tuyas", nombre, 80, "Nombre") } }
    val busca = if (todas.size > CON_FILTRO) llanoSeries("${nombre.text}") else ""
    val salen = todas.filter { busca in llanoSeries(it.nombre) }
    if (salen.isEmpty()) item("ninguna") { Text("Ninguna de las tuyas se llama así.", Modifier.padding(vertical = Medida.s4), style = Estilo.texto, color = color.ink2) }
    // Al final, sin título, las de un estado que esta versión no conoce.
    (SeriesEstado.entries + null).forEach { estado ->
        val suyas = salen.filter { it.comoVa == estado }.ifEmpty { return@forEach }
        item("s $estado") { if (estado == null) Spacer(Modifier.height(22.dp)) else Cabecera(estado.nombre, Modifier, suyas.size, "series") }
        itemsIndexed(suyas, { _, s -> s.id }) { i, s -> FilaSerie(s, vaPor(s, ahora), i == suyas.lastIndex, manos, Modifier.seMueve(this)) }
    }
}

@Composable
private fun FilaSerie(s: SeriesFila, pie: String, ultima: Boolean, manos: ManosSeries, modifier: Modifier) = Column(modifier) {
    Row(
        Modifier.fillMaxWidth().clip(RoundedCornerShape(Medida.rS)).clickable(role = Role.Button, onClickLabel = "Abrir") { manos.abre(s.id) }.padding(vertical = 8.dp),
        Arrangement.spacedBy(14.dp), Alignment.CenterVertically,
    ) {
        CartelSeries(s, 40.dp)
        Column(Modifier.weight(1f), Arrangement.spacedBy(2.dp)) {
            Text(s.nombre, style = Estilo.fila.copy(fontWeight = FontWeight.Medium), color = color.ink, maxLines = 2, overflow = TextOverflow.Ellipsis)
            Text(pie, style = Estilo.menor, color = color.muted)
        }
    }
    if (!ultima) Linea()
}

// ---- Los carteles ----

val LocalCarteles = staticCompositionLocalOf<CartelesSeries> { error("fuera de Series") }

/** Los que ya se han abierto, para que no parpadeen al bajar por la lista. */
class CartelesSeries(private val series: Series) {
    private val hechos = object : LruCache<String, ImageBitmap>(16 shl 20) {
        override fun sizeOf(key: String, value: ImageBitmap) = value.width * value.height * 4
    }

    fun ya(clave: String): ImageBitmap? = hechos[clave]

    suspend fun trae(s: SeriesFila, entero: Boolean, clave: String): Result<ImageBitmap?> = series.cartel(s).map { jpeg ->
        withContext(Dispatchers.Default) {
            jpeg?.let { BitmapFactory.decodeByteArray(it, 0, it.size, BitmapFactory.Options().apply { inSampleSize = if (entero) 1 else 2 }) }?.asImageBitmap()
        }?.also { hechos.put(clave, it) }
    }
}

/** El de lo que manda, en la lista y en su ficha. */
val CARTEL_GRANDE = 104.dp

/** El fondo de la que no tiene cartel, siempre el mismo para la misma serie. Como en la web (`.poster.none`). */
@Composable
private fun tonoSeries(id: String): Color {
    val a = aspecto.accent
    val tono = when (id.hashCode().mod(4)) {
        1 -> a.copy(alpha = .7f).compositeOver(color.danger)
        2 -> a.copy(alpha = .62f).compositeOver(color.ink)
        3 -> a.copy(alpha = .45f).compositeOver(color.warn)
        else -> a
    }
    return if (isSystemInDarkTheme()) tono.copy(alpha = .36f).compositeOver(color.card) else tono
}

/** Es un adorno: el nombre va siempre al lado. Mientras no llega, o si no tiene, una portada de color con el título dentro. */
@Composable
fun CartelSeries(s: SeriesFila, ancho: Dp, modifier: Modifier = Modifier) {
    val carteles = LocalCarteles.current
    val entero = ancho > 50.dp
    val clave = "${s.id} ${s.cartel} $entero"
    val foto by produceState(carteles.ya(clave), clave) {
        value = carteles.ya(clave)
        while (value == null && s.cartel != null) {
            val r = carteles.trae(s, entero, clave)
            value = r.getOrNull()
            if (r.isSuccess) break
            delay(30_000) // sin red, o demasiadas seguidas
        }
    }
    val fondo = tonoSeries(s.id)
    Box(modifier.size(ancho, ancho * if (ancho >= CARTEL_GRANDE) 1.5f else 1.44f).clip(RoundedCornerShape(if (entero) Medida.rS else 6.dp)).background(if (foto == null) fondo else color.ruleSoft)) {
        val f = foto
        if (f != null) Image(f, null, Modifier.fillMaxSize(), contentScale = ContentScale.Crop)
        else {
            val tinta = if (isSystemInDarkTheme()) color.ink else color.paper
            // Pintado, y no escrito: no crece con la letra, que se saldría.
            val letra = with(LocalDensity.current) { (if (ancho >= CARTEL_GRANDE) 16.dp else if (entero) 12.dp else 18.dp).toSp() }
            Text(
                if (entero) s.nombre else s.nombre.take(1).uppercase(), Modifier.clearAndSetSemantics {}.align(if (entero) Alignment.BottomStart else Alignment.Center).padding(if (entero) 8.dp else 0.dp),
                style = Estilo.titular.copy(fontSize = letra, lineHeight = 1.15.em), color = tinta, maxLines = if (entero) 5 else 1, overflow = TextOverflow.Ellipsis,
            )
        }
    }
}
