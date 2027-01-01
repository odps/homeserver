package io.github.odps.homeserver.ui

import android.content.Context
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyListState
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.selection.selectable
import androidx.compose.foundation.selection.selectableGroup
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.MutableState
import androidx.compose.runtime.State
import androidx.compose.runtime.derivedStateOf
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.setValue
import androidx.compose.runtime.snapshotFlow
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.drawBehind
import androidx.compose.ui.geometry.CornerRadius
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.LocalView
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.clearAndSetSemantics
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.font.FontStyle
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.intl.LocaleList
import androidx.compose.ui.text.style.Hyphens
import androidx.compose.ui.text.withStyle
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.em
import androidx.compose.ui.unit.sp
import androidx.core.content.edit
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.compose.LifecycleEventEffect
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import io.github.odps.homeserver.nucleo.Fallo
import io.github.odps.homeserver.nucleo.LeerArticulo
import io.github.odps.homeserver.nucleo.LeerFila
import io.github.odps.homeserver.nucleo.LeerSitio
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.collectLatest

private const val QUIETO = 3 * 60_000L // sin mover el texto, se deja apagar la pantalla
private val MEDIDA = 620.dp // unas 65 letras por línea

/** Los tamaños de la web. Encima va la letra que se haya elegido en Ajustes de Android. */
enum class LetraLeer(val nombre: String, val cuerpo: Float) {
    PEQUENA("Letra pequeña", 16f), NORMAL("Letra normal", 18.4f), GRANDE("Letra grande", 21f), ENORME("Letra muy grande", 25f)
}

/** La elegida, que se queda para la próxima vez y vale también en Hilo. */
@Composable
fun rememberLetraLeer(): MutableState<LetraLeer> {
    val ajustes = LocalContext.current.let { c -> remember(c) { c.getSharedPreferences("leer", Context.MODE_PRIVATE) } }
    val letra = remember { mutableStateOf(LetraLeer.entries.find { it.name == ajustes.getString("letra", null) } ?: LetraLeer.NORMAL) }
    LaunchedEffect(letra.value) { ajustes.edit { putString("letra", letra.value.name) } }
    return letra
}

/** Un artículo, solo con su texto. */
@Composable
fun LectorLeer(f: LeerFila, manos: ManosLeer, cierra: () -> Unit) {
    val leer = manos.leer
    val dato = remember(leer, f.id, f.textoDe) { leer.texto(f) }
    val e by dato.estado.collectAsStateWithLifecycle()
    LaunchedEffect(dato) { if (f.listo) leer.trae(f) }
    val esta by rememberUpdatedState(f)
    AlVolverLaRed { if (esta.listo) leer.trae(esta) }
    val articulo = e.valor
    val texto = remember(articulo) { articulo?.let { TextoLeer(it.bloques) }?.takeIf { it.trozos.isNotEmpty() } }

    var letra by rememberLetraLeer()

    @Composable
    fun Alto(queda: String, avance: () -> Float) {
        Row(Modifier.fillMaxWidth().heightIn(min = if (bajo) Medida.tap else 56.dp).padding(horizontal = 4.dp), verticalAlignment = Alignment.CenterVertically) {
            BotonIcono(Iconos.vuelve, "Volver a la lista", onClick = cierra)
            Text(queda, Modifier.weight(1f).padding(horizontal = 4.dp), style = Estilo.menor, color = color.muted)
            if (texto != null) EligeLetra(letra) { letra = it }
            BotonIcono(Iconos.compartir, "Compartir") { manos.comparte(f) }
            MenuLeer(f, manos, enElLector = true)
        }
        AvanceLeer(avance)
    }
    val termina = {
        if (f.archivado) manos.aPendientes(f) else manos.archiva(f)
        cierra()
    }

    Column(Modifier.fillMaxSize()) {
        if (texto != null && articulo != null) {
            // Dentro de aquí: con el texto aún sin leer del disco, la lista no sabría volver a su sitio.
            val lista = remember { leer.sitios.value[f.id] }.let { rememberLazyListState(it?.trozo ?: 0, it?.tapado ?: 0) }
            val visto = remember(lista, texto) { derivedStateOf { vistoEn(lista, texto) } }
            RecuerdaSitio(lista, visto) { manos.haz { leer.quedaEn(f.id, it) } }
            EncendidaMientrasLee(lista)
            val queda by remember(visto, f.minutos) { derivedStateOf { if (visto.value >= 1f) 0 else quedaPorLeer(f.minutos, visto.value) } }
            Alto(if (queda > 0) faltaLeer(queda) else "") { visto.value }
            LazyColumn(Modifier.weight(1f).fillMaxWidth(), lista, horizontalAlignment = Alignment.CenterHorizontally) {
                item("alto") { CabeceraLeer(f, articulo) }
                items(texto.trozos, contentType = { it.tipo }) { UnTrozo(it, letra.cuerpo, articulo.idioma) }
                item("pie") {
                    Column(Modifier.widthIn(max = MEDIDA).fillMaxWidth().padding(Medida.s3).padding(top = Medida.s3, bottom = Medida.s4), Arrangement.spacedBy(Medida.s2)) {
                        if (articulo.cortado) Nota("Era muy largo: el resto, en el original.")
                        Boton(if (f.archivado) "Volver a pendientes" else "Terminado: archivar", Modifier.fillMaxWidth().heightIn(min = 56.dp), Clase.PRINCIPAL, onClick = termina)
                        Boton("Abrir el original", Modifier.fillMaxWidth()) { manos.original(f) }
                    }
                }
            }
        } else {
            Alto("") { 0f }
            Column(Modifier.fillMaxSize().verticalScroll(rememberScrollState()), horizontalAlignment = Alignment.CenterHorizontally) {
                CabeceraLeer(f, null)
                Column(Modifier.widthIn(max = MEDIDA).fillMaxWidth().padding(horizontal = Medida.s3), Arrangement.spacedBy(Medida.s2)) {
                    val fallo = e.fallo
                    when {
                        f.fallido -> Nota(listOfNotNull("No se ha podido leer la página.", f.error).joinToString(" "))
                        !f.listo -> Nota("Tu servidor la está bajando. En un momento la tienes aquí.")
                        articulo != null -> Nota("No ha quedado texto que enseñar.")
                        fallo != null && !e.cargando -> {
                            Nota(if (fallo == Fallo.SinRed) "Este texto aún no está en el móvil, y no hay conexión." else fallo.texto)
                            Boton("Probar otra vez", Modifier.fillMaxWidth()) { manos.haz { leer.trae(f) } }
                        }
                        else -> Esperando()
                    }
                    if (!f.listo || articulo != null || fallo != null) {
                        Boton("Abrir el original", Modifier.fillMaxWidth(), Clase.PRINCIPAL) { manos.original(f) }
                        Boton(if (f.archivado) "Volver a pendientes" else "Archivar", Modifier.fillMaxWidth(), onClick = termina)
                    }
                }
            }
        }
    }
}

/** Cuánto se ha visto ya: hasta lo último que asoma por abajo. La cabecera es la fila 0. */
private fun vistoEn(lista: LazyListState, texto: TextoLeer): Float {
    val hay = lista.layoutInfo
    val u = hay.visibleItemsInfo.lastOrNull() ?: return 0f
    if (u.index == 0) return 0f
    return texto.visto(u.index - 1, (hay.viewportEndOffset - u.offset).toFloat() / u.size.coerceAtLeast(1))
}

/** Al salir y al dejar la app. Lo que no se ha empezado, o ya se ha acabado, se abre por el principio. */
@Composable
private fun RecuerdaSitio(lista: LazyListState, visto: State<Float>, guarda: (LeerSitio?) -> Unit) {
    val ahora by rememberUpdatedState {
        val i = lista.firstVisibleItemIndex
        guarda(if (i == 0 || visto.value >= 1f) null else LeerSitio(i, visto.value, lista.firstVisibleItemScrollOffset))
    }
    DisposableEffect(lista) { onDispose { ahora() } }
    LifecycleEventEffect(Lifecycle.Event.ON_STOP) { ahora() }
}

@Composable
fun EncendidaMientrasLee(lista: LazyListState) {
    val vista = LocalView.current
    LaunchedEffect(lista) {
        snapshotFlow { lista.firstVisibleItemIndex to lista.firstVisibleItemScrollOffset }.collectLatest {
            vista.keepScreenOn = true
            delay(QUIETO)
            vista.keepScreenOn = false
        }
    }
    DisposableEffect(vista) { onDispose { vista.keepScreenOn = false } }
}

/** Una raya que se llena. */
@Composable
fun AvanceLeer(parte: () -> Float, modifier: Modifier = Modifier) {
    val tinta = aspecto.accent
    Box(modifier.fillMaxWidth().height(2.dp).background(color.ruleSoft, CircleShape).drawBehind {
        drawRoundRect(tinta, size = Size(size.width * parte().coerceIn(0f, 1f), size.height), cornerRadius = CornerRadius(size.height / 2))
    })
}

@Composable
fun EligeLetra(letra: LetraLeer, elige: (LetraLeer) -> Unit) {
    var abierta by remember { mutableStateOf(false) }
    Box {
        Box(
            Modifier.size(Medida.tap).clip(CircleShape).clickable(role = Role.Button) { abierta = true }.semantics { contentDescription = "Tamaño de la letra" },
            Alignment.Center,
        ) { Text("Aa", Modifier.clearAndSetSemantics {}, style = Estilo.titular, color = color.ink2, maxLines = 1, softWrap = false) }
        DropdownMenu(abierta, { abierta = false }, shape = RoundedCornerShape(Medida.r), containerColor = color.card) {
            Row(Modifier.padding(horizontal = Medida.s2).selectableGroup(), Arrangement.spacedBy(6.dp)) {
                LetraLeer.entries.forEach { l ->
                    val forma = RoundedCornerShape(Medida.rS)
                    Box(
                        Modifier.size(54.dp).clip(forma).background(if (l == letra) aspecto.accentSoft else color.card)
                            .border(if (l == letra) 2.dp else 1.dp, if (l == letra) aspecto.accent else color.rule, forma)
                            .selectable(l == letra, role = Role.RadioButton) { elige(l) }.semantics { contentDescription = l.nombre },
                        Alignment.Center,
                    ) {
                        // Es una muestra en una caja que no crece: sin la letra del sistema.
                        val lado = with(LocalDensity.current) { l.cuerpo.dp.toSp() }
                        Text("A", Modifier.clearAndSetSemantics {}, style = Estilo.titular.copy(fontSize = lado), color = if (l == letra) aspecto.accent else color.ink2)
                    }
                }
            }
        }
    }
}

@Composable
private fun CabeceraLeer(f: LeerFila, a: LeerArticulo?) {
    Column(Modifier.widthIn(max = MEDIDA).fillMaxWidth().padding(horizontal = Medida.s3).padding(top = aire, bottom = Medida.s2)) {
        if (f.sitio.isNotEmpty()) Etiqueta(f.sitio, Modifier.padding(bottom = Medida.s2), aspecto.accent)
        Titular(enIdioma(f.titulo, a?.idioma), Modifier.semantics { heading() }, if (f.titulo.length > 90) Estilo.portada else estiloTitulo)
        a?.autor?.let { Text(it, Modifier.padding(top = Medida.s2), style = Estilo.cuerpo.copy(fontWeight = FontWeight.SemiBold), color = color.ink2) }
        val pie = listOfNotNull(publicadoLeer(a?.publicado), f.minutos.takeIf { it > 0 }?.let { "${duraLeer(it)} de lectura" }, "archivado".takeIf { f.archivado })
        if (pie.isNotEmpty()) Text(pie.joinToString(" · "), Modifier.padding(top = 3.dp), style = Estilo.menor, color = color.muted)
        Linea(Modifier.padding(top = Medida.s3), color.rule)
    }
}

/** Con su idioma, para partir las palabras y para que TalkBack lo lea con su voz. */
private fun enIdioma(texto: String, idioma: String?) = buildAnnotatedString {
    if (idioma.isNullOrEmpty()) append(texto) else withStyle(SpanStyle(localeList = LocaleList(idioma))) { append(texto) }
}

@Composable
private fun UnTrozo(t: TrozoLeer, cuerpo: Float, idioma: String) {
    // Todo va con el tamaño elegido, también el aire.
    val letra: TextStyle = Estilo.lectura.copy(fontSize = cuerpo.sp, lineHeight = 1.62.em, hyphens = Hyphens.Auto, localeList = idioma.ifEmpty { null }?.let { LocaleList(it) })
    val aire = cuerpo.dp
    val sitio = Modifier.widthIn(max = MEDIDA).fillMaxWidth().padding(horizontal = Medida.s3)
    val texto = remember(t, idioma) { enIdioma(t.texto, idioma) }
    val c = color
    SelectionContainer {
        when (t.tipo) {
            "h2", "h3" -> Text(
                texto, sitio.padding(top = aire * 1.4f, bottom = aire * .35f).semantics { heading() },
                style = letra.copy(fontSize = (cuerpo * if (t.tipo == "h2") 1.32f else 1.12f).sp, lineHeight = 1.25.em, fontWeight = FontWeight.SemiBold, hyphens = Hyphens.None), color = c.ink,
            )
            "li" -> Row(sitio.padding(vertical = aire * .25f).semantics(mergeDescendants = true) {}, Arrangement.spacedBy(aire * .5f)) {
                Text(t.marca.orEmpty(), Modifier.widthIn(min = aire * .9f), style = letra.copy(fontWeight = FontWeight.SemiBold), color = aspecto.accent)
                Text(texto, Modifier.weight(1f), style = letra, color = c.ink)
            }
            "quote" -> {
                val raya = aspecto.accent
                Text(
                    texto, sitio.padding(vertical = aire * .7f).drawBehind { drawRect(raya, size = Size(3.dp.toPx(), size.height)) }.padding(start = aire),
                    style = letra.copy(fontStyle = FontStyle.Italic), color = c.ink2,
                )
            }
            "pre" -> {
                val forma = RoundedCornerShape(Medida.rS)
                Text(
                    t.texto, sitio.padding(vertical = aire * .6f).clip(forma).background(c.card).border(1.dp, c.ruleSoft, forma).horizontalScroll(rememberScrollState()).padding(aire * .8f),
                    style = Estilo.cifra.copy(fontSize = (cuerpo * .78f).sp, lineHeight = 1.5.em), color = c.ink, softWrap = false,
                )
            }
            "caption" -> Text(texto, sitio.padding(bottom = aire * .6f), style = Estilo.menor.copy(fontSize = (cuerpo * .8f).sp), color = c.muted)
            else -> Text(texto, sitio.padding(vertical = aire * .5f), style = letra, color = c.ink)
        }
    }
}
