package io.github.odps.homeserver.ui

import androidx.activity.compose.BackHandler
import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.animateColorAsState
import androidx.compose.animation.animateContentSize
import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.animation.expandVertically
import androidx.compose.animation.shrinkVertically
import androidx.compose.foundation.ExperimentalFoundationApi
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.IntrinsicSize
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.offset
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.lazy.itemsIndexed
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.selection.selectable
import androidx.compose.foundation.selection.selectableGroup
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.material3.Icon
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.saveable.rememberSaveableStateHolder
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.rotate
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.clearAndSetSemantics
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.stateDescription
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.text.withStyle
import androidx.compose.ui.unit.dp
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import io.github.odps.homeserver.Tareas
import io.github.odps.homeserver.abre
import io.github.odps.homeserver.aplicacion
import io.github.odps.homeserver.comparte
import io.github.odps.homeserver.nucleo.BloqueResumen
import io.github.odps.homeserver.nucleo.Digest
import io.github.odps.homeserver.nucleo.Guardado
import io.github.odps.homeserver.nucleo.Homeserver
import io.github.odps.homeserver.nucleo.Noticia
import io.github.odps.homeserver.nucleo.fallo
import java.time.LocalDate
import java.time.ZonedDateTime
import kotlinx.coroutines.launch

private enum class SeccionNoticias(val nombre: String) { HOY("Hoy"), GUARDADOS("Guardados"), ARCHIVO("Archivo") }

/** [vuelve]: a donde estaba el enlace que ha abierto Guardados. Al tocar una solapa, [olvida]. */
@Composable
fun PantallaNoticias(nucleo: Homeserver, vuelve: (() -> Unit)?, olvida: () -> Unit, alDia: (String) -> Unit) {
    val inicio by nucleo.inicio.estado.collectAsStateWithLifecycle()
    val conGuardados = inicio.valor?.dentroDe("leer") == "noticias"
    val app = LocalContext.current.aplicacion
    val tocada by app.seccionTocada.collectAsStateWithLifecycle()
    var elegida by rememberSaveable { mutableStateOf(if (tocada == "leer") SeccionNoticias.GUARDADOS else SeccionNoticias.HOY) }
    val esta = if (elegida == SeccionNoticias.GUARDADOS && !conGuardados) SeccionNoticias.HOY else elegida
    var articulo by rememberSaveable { mutableStateOf<String?>(null) }
    // A la lista, y no al que se dejó abierto. Se mira aquí, antes de que Guardados abra el que se haya tocado en un widget.
    val aLaLista = remember { tocada == "leer" && app.cosaTocada.value == null }
    LaunchedEffect(Unit) { if (aLaLista) articulo = null }
    LaunchedEffect(tocada) {
        elegida = when (tocada) {
            "leer" -> SeccionNoticias.GUARDADOS
            "noticias" -> SeccionNoticias.HOY.also { articulo = null }
            else -> return@LaunchedEffect
        }
        app.seccionTocada.value = null
    }
    BackHandler(esta != SeccionNoticias.HOY) { if (vuelve != null && esta == SeccionNoticias.GUARDADOS) vuelve() else elegida = SeccionNoticias.HOY }
    val web = web(nucleo)
    Column(Modifier.fillMaxSize()) {
        // Un artículo se lee sin nada encima.
        AnimatedVisibility(esta != SeccionNoticias.GUARDADOS || articulo == null, enter = expandVertically(corto()), exit = shrinkVertically(corto())) {
            Column {
                Row(Modifier.fillMaxWidth().padding(start = Medida.s3, end = 4.dp)) {
                    FlowRow(Modifier.weight(1f).selectableGroup(), Arrangement.spacedBy(22.dp)) {
                        SeccionNoticias.entries.filter { it != SeccionNoticias.GUARDADOS || conGuardados }.forEach { s -> Solapa(s.nombre, s == esta) {
                            olvida()
                            elegida = s
                        } }
                    }
                    if (esta == SeccionNoticias.GUARDADOS) MenuALaWeb(GUARDADOS_EN_LA_WEB) { web.abre(app = "leer") }
                    else BotonIcono(Iconos.ajustes, "Ajustes de Noticias, en el navegador") { web.abre(ruta = "/noticias/ajustes") }
                }
                Linea()
            }
        }
        // Cada solapa guarda por dónde iba.
        rememberSaveableStateHolder().SaveableStateProvider(esta) {
            when (esta) {
                SeccionNoticias.HOY -> UnDigest(nucleo, null)
                SeccionNoticias.GUARDADOS -> Guardados(nucleo, articulo, { articulo = it }, null)
                SeccionNoticias.ARCHIVO -> ListaArchivo(nucleo, alDia)
            }
        }
    }
}

/** [dicho]: para TalkBack, si el texto lleva una cuenta. */
@Composable
fun Solapa(texto: String, esta: Boolean, dicho: String? = null, onClick: () -> Unit) {
    val tinta by animateColorAsState(if (esta) color.ink else color.muted, corto(), label = "tinta")
    val raya by animateFloatAsState(if (esta) 1f else 0f, corto(), label = "raya")
    Box(Modifier.heightIn(min = if (bajo) Medida.tap else 52.dp).width(IntrinsicSize.Max).selectable(esta, role = Role.Tab, onClick = onClick), Alignment.Center) {
        Text(texto, Modifier.padding(horizontal = 2.dp, vertical = 10.dp).semantics { if (dicho != null) contentDescription = dicho }, style = Estilo.fila, color = tinta, maxLines = 1)
        Box(Modifier.align(Alignment.BottomCenter).fillMaxWidth(raya).height(3.dp).background(aspecto.accent, CircleShape))
    }
}

/** Un día del archivo. */
@Composable
fun PantallaDia(nucleo: Homeserver, dia: String, vuelve: () -> Unit) {
    Column(Modifier.fillMaxSize()) {
        Row(Modifier.fillMaxWidth().padding(start = 4.dp).heightIn(min = 52.dp), verticalAlignment = Alignment.CenterVertically) {
            BotonIcono(Iconos.vuelve, "Volver al archivo", onClick = vuelve)
            Text("Archivo", Modifier.clearAndSetSemantics {}, style = Estilo.fila, color = color.ink)
        }
        Linea()
        UnDigest(nucleo, dia)
    }
}

@Composable
private fun ListaArchivo(nucleo: Homeserver, alDia: (String) -> Unit) {
    val e = mira(nucleo.archivo)
    val ahora = ahora()
    Tirable({ nucleo.archivo.refresca() }) {
        LazyColumn(Modifier.fillMaxSize(), contentPadding = PaddingValues(horizontal = Medida.s3)) {
            item {
                Titulo("Días anteriores", Modifier.padding(top = aire, bottom = Medida.s1))
                Text("Se guardan los dos últimos meses", Modifier.padding(bottom = Medida.s3), style = Estilo.cuerpo, color = color.muted)
                NotaVieja(e, ahora, Modifier.padding(bottom = Medida.s3))
            }
            val dias = e.valor?.dias?.filter { it.dia != ahora.toLocalDate().toString() } // el de hoy está en «Hoy»
            when {
                dias == null && e.fallo != null && !e.cargando -> item { SinNada(e.fallo!!.texto) { nucleo.archivo.refresca() } }
                dias == null -> item { Esperando() }
                dias.isEmpty() -> item { Vacio("Aún no hay ningún día guardado") }
                else -> items(dias, { it.dia }) { d ->
                    Row(
                        Modifier.fillMaxWidth().clickable(role = Role.Button) { alDia(d.dia) }.heightIn(min = 64.dp).padding(vertical = 12.dp),
                        Arrangement.spacedBy(12.dp), Alignment.CenterVertically,
                    ) {
                        Column(Modifier.weight(1f), Arrangement.spacedBy(2.dp)) {
                            val todo = d.noticias > 0 && d.leidas >= d.noticias
                            Text(diaLargo(d.dia), style = if (todo) Estilo.titular.copy(fontWeight = FontWeight.Normal) else Estilo.titular, color = if (todo) color.muted else color.ink)
                            Text(
                                when {
                                    todo -> "Todas leídas"
                                    d.leidas > 0 -> "${d.leidas} de ${d.noticias} leídas"
                                    d.noticias == 1 -> "1 noticia"
                                    else -> "${d.noticias} noticias"
                                },
                                style = Estilo.menor, color = color.muted,
                            )
                        }
                        Icon(Iconos.sigue, null, Modifier.size(18.dp), color.muted)
                    }
                    Linea()
                }
            }
            item { Spacer(Modifier.height(Medida.s4)) }
        }
    }
}

@Composable
private fun SinNada(texto: String, otraVez: suspend () -> Unit) {
    val ambito = rememberCoroutineScope()
    Vacio("No han llegado", texto = texto, boton = "Probar otra vez") { ambito.launch { otraVez() } }
}

private const val SE_VEN = 5 // de cada sección, como en la web

/** Una sección: cada noticia, con su puesto, y de todas, las que se [ven]. */
private class Trozo(val titulo: String, val red: Boolean, val noticias: List<IndexedValue<Noticia>>, abierta: Boolean, entera: Boolean) {
    // Por una sola no se pliega.
    val ven = if (!abierta) emptyList() else if (entera || noticias.size <= SE_VEN + 1) noticias else noticias.take(SE_VEN)
    val quedan = if (abierta) noticias.size - ven.size else 0
}

@OptIn(ExperimentalFoundationApi::class)
@Composable
private fun UnDigest(nucleo: Homeserver, dia: String?) {
    val dato = nucleo.digest(dia)
    val e = mira(dato)
    val inicio by nucleo.inicio.estado.collectAsStateWithLifecycle()
    val guardadas by nucleo.guardadas.collectAsStateWithLifecycle()
    val conLeer = inicio.valor?.apps?.any { it.id == "leer" } == true
    val ahora = ahora()
    val lista = rememberLazyListState()
    val ambito = rememberCoroutineScope()
    val hace = acciones(nucleo)
    var soloSinLeer by rememberSaveable { mutableStateOf(false) }
    var resumen by rememberSaveable { mutableStateOf(false) }
    var plegadas by rememberSaveable { mutableStateOf(listOf<String>()) }
    var enteras by rememberSaveable { mutableStateOf(listOf<String>()) }
    var vez by remember { mutableIntStateOf(0) }

    val d = e.valor
    // Con el filtro puesto, lo que se lee ahora se queda en su sitio hasta actualizar: que
    // no se mueva la lista bajo el dedo, y que se pueda desmarcar.
    val enlaces = d?.secciones?.sumOf { it.noticias.size }
    val fuera = remember(soloSinLeer, vez, d?.dia, enlaces) {
        if (!soloSinLeer) emptySet() else d?.secciones.orEmpty().flatMap { s -> s.noticias.filter { it.leida }.map { it.enlace } }.toSet()
    }
    val trozos = remember(d, fuera, plegadas, enteras) {
        d?.secciones.orEmpty().map { s -> Trozo(s.titulo, s.tipo == "network", s.noticias.withIndex().filter { it.value.enlace !in fuera }, s.titulo !in plegadas, s.titulo in enteras) }
            .filter { it.noticias.isNotEmpty() }
    }
    val conResumen = d != null && d.resumen.any { it.lineas.isNotEmpty() }
    // Dónde empieza cada sección: la cabecera, las pastillas y el resumen van antes.
    val sitios = remember(trozos, conResumen) { trozos.runningFold(if (conResumen) 3 else 2) { n, t -> n + 1 + t.ven.size + if (t.quedan > 0) 1 else 0 } }

    Tirable({ dato.refresca(); vez++ }) {
        LazyColumn(Modifier.fillMaxSize(), lista) {
            item("alto") { Mancheta(e.valor, dia, ahora) { NotaVieja(e, ahora, Modifier.padding(top = Medida.s3)) } }
            when {
                d == null && e.fallo != null && !e.cargando -> item { Box(Modifier.padding(horizontal = Medida.s3)) { SinNada(e.fallo!!.texto) { dato.refresca() } } }
                d == null -> item { Esperando(Modifier.padding(horizontal = Medida.s3)) }
                d.total == 0 -> item {
                    val otraVez = { ambito.launch { dato.refresca() }; Unit }
                    val sitio = Modifier.padding(horizontal = Medida.s3)
                    if (d.todoLeido) Vacio("Ya has leído todo lo que hay", modifier = sitio, boton = "Ver si ha salido algo nuevo", onClick = otraVez)
                    else if (dia == null) Vacio("Se están recogiendo las noticias: vuelve en un par de minutos", modifier = sitio, boton = "Probar otra vez", onClick = otraVez)
                    else Vacio("De este día no se guardó nada", modifier = sitio)
                }
                else -> {
                    stickyHeader("indice") {
                        Column(Modifier.background(color.paper)) {
                            Row(
                                Modifier.fillMaxWidth().horizontalScroll(rememberScrollState()).padding(horizontal = Medida.s3, vertical = 4.dp),
                                Arrangement.spacedBy(7.dp), Alignment.CenterVertically,
                            ) {
                                Pildora("Solo sin leer", soloSinLeer, Iconos.hecho) { soloSinLeer = !soloSinLeer }
                                Box(Modifier.padding(horizontal = 3.dp).width(1.dp).height(20.dp).background(color.rule))
                                trozos.forEachIndexed { i, t ->
                                    Pildora(t.titulo, null) {
                                        plegadas -= t.titulo
                                        ambito.launch {
                                            // Justo debajo de esta fila, que se queda arriba.
                                            val alto = lista.layoutInfo.visibleItemsInfo.firstOrNull { it.key == "indice" }?.size ?: 0
                                            lista.animateScrollToItem(sitios[i], -alto)
                                        }
                                    }
                                }
                            }
                            Linea()
                        }
                    }
                    if (conResumen) item("resumen") { Resumen(d.resumen, resumen, Modifier.padding(start = Medida.s3, end = Medida.s3, top = Medida.s3)) { resumen = !resumen } }
                    trozos.forEachIndexed { i, t ->
                        item("s$i ${t.titulo}") { CabeceraSeccion(t.titulo, t.noticias.size, t.titulo !in plegadas, Modifier.animateItem()) { if (t.titulo in plegadas) plegadas -= t.titulo else plegadas += t.titulo } }
                        itemsIndexed(t.ven, { _, x -> "${t.titulo} ${x.index} ${x.value.enlace}" }) { n, x ->
                            UnaNoticia(
                                x.value, x.index + 1, t.red, portada = i == 0 && x.index == 0 && !t.red, ahora = ahora,
                                guardada = if (conLeer) x.value.enlace in guardadas else null, hace = hace, dia = d.dia,
                                ultima = n == t.ven.lastIndex && t.quedan == 0, modifier = Modifier.animateItem(),
                            )
                        }
                        if (t.quedan > 0) item("m$i ${t.titulo}") { YMas(t.quedan, Modifier.animateItem()) { enteras += t.titulo } }
                    }
                    if (trozos.isEmpty()) item("nada") {
                        Vacio("No queda nada sin leer", modifier = Modifier.padding(horizontal = Medida.s3), boton = "Ver todas") { soloSinLeer = false }
                    }
                }
            }
            item("pie") { Spacer(Modifier.height(Medida.s5)) }
        }
    }
}

/** La mancheta: la fecha y, debajo, el filete doble, que no lo lleva ninguna otra app. */
@Composable
private fun Mancheta(d: Digest?, dia: String?, ahora: ZonedDateTime, nota: @Composable () -> Unit) {
    Column(Modifier.padding(horizontal = Medida.s3).padding(top = if (bajo) Medida.s1 else Medida.s3)) {
        // Sin red puede quedar el de otro día: manda el suyo.
        Titulo(diaLargo(d?.dia ?: dia ?: LocalDate.now(ahora.zone).toString()))
        if (d != null && d.total > 0) {
            Text(
                listOfNotNull(
                    d.creado?.let { hace(it, ahora.toInstant()).mayuscula() },
                    if (d.leidas > 0) "${d.leidas} de ${d.total} leídas" else if (d.total == 1) "1 noticia" else "${d.total} noticias",
                ).joinToString(" · "),
                Modifier.padding(top = Medida.s1), style = Estilo.menor, color = color.muted,
            )
        }
        Linea(Modifier.padding(top = Medida.s2), color.ink, 2.dp)
        Linea(Modifier.padding(top = 3.dp), color.ink)
        nota()
    }
}

/** Dos líneas por bloque, para que la primera noticia se vea al abrir; tocando, entero. */
@Composable
private fun Resumen(bloques: List<BloqueResumen>, abierto: Boolean, modifier: Modifier, cambia: () -> Unit) {
    val giro by animateFloatAsState(if (abierto) 180f else 0f, corto(), label = "giro")
    val hay = bloques.filter { it.lineas.isNotEmpty() }
    Column(modifier.fillMaxWidth()) {
        Row(
            Modifier.fillMaxWidth().clickable(role = Role.Button, onClickLabel = if (abierto) "Plegar" else "Ver entero", onClick = cambia).heightIn(min = Medida.tap)
                .semantics { heading(); stateDescription = if (abierto) "Entero" else "Abreviado" },
            Arrangement.SpaceBetween, Alignment.CenterVertically,
        ) {
            Etiqueta("En resumen")
            Icon(Iconos.abre, null, Modifier.size(20.dp * crece).rotate(giro), color.muted)
        }
        Column(Modifier.animateContentSize(corto()).padding(bottom = Medida.s2), Arrangement.spacedBy(if (abierto) 14.dp else Medida.s2)) {
            hay.forEach { b ->
                if (!abierto) {
                    val titulo = SpanStyle(aspecto.accent, Estilo.menor.fontSize, FontWeight.Bold, fontFamily = Estilo.menor.fontFamily)
                    Text(
                        buildAnnotatedString {
                            if (b.titulo.isNotBlank()) withStyle(titulo) { append(b.titulo + "  ") }
                            append(b.lineas.joinToString(" "))
                        },
                        style = Estilo.lectura, color = color.ink, maxLines = if (letraGrande) 4 else 2, overflow = TextOverflow.Ellipsis,
                    )
                } else Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
                    if (b.titulo.isNotBlank()) Text(b.titulo, style = Estilo.menor.copy(fontWeight = FontWeight.Bold), color = aspecto.accent)
                    b.lineas.forEach { l -> Text(l, style = Estilo.lectura, color = color.ink) }
                }
            }
        }
    }
}

@Composable
private fun CabeceraSeccion(titulo: String, cuantas: Int, abierta: Boolean, modifier: Modifier, cambia: () -> Unit) {
    val giro by animateFloatAsState(if (abierta) 180f else 0f, corto(), label = "giro")
    Column(modifier.padding(horizontal = Medida.s3).padding(top = Medida.s3)) {
        Linea(tinta = color.ink, alto = 2.dp)
        Row(
            Modifier.fillMaxWidth().clickable(role = Role.Button, onClickLabel = if (abierta) "Plegar" else "Desplegar", onClick = cambia).heightIn(min = 52.dp)
                .semantics(mergeDescendants = true) { heading(); stateDescription = if (abierta) "Desplegada" else "Plegada" },
            Arrangement.spacedBy(10.dp), Alignment.CenterVertically,
        ) {
            Text(titulo, Modifier.weight(1f), style = Estilo.seccion, color = color.ink)
            Text("$cuantas", Modifier.semantics { contentDescription = if (cuantas == 1) "1 noticia" else "$cuantas noticias" }, style = Estilo.menor, color = color.muted)
            Icon(Iconos.abre, null, Modifier.size(20.dp * crece).rotate(giro), color.ink2)
        }
    }
}

/** Las que no se ven hasta pedirlas. */
@Composable
private fun YMas(n: Int, modifier: Modifier, ve: () -> Unit) = Box(
    modifier.fillMaxWidth().clickable(role = Role.Button, onClickLabel = "Verlas", onClick = ve).heightIn(min = 52.dp).padding(horizontal = Medida.s3), Alignment.CenterStart,
) { Text("y $n más", style = Estilo.boton, color = aspecto.accent) }

/** Lo que se puede hacer con una noticia, y cómo se cuenta. */
private class Acciones(val nucleo: Homeserver, val contexto: android.content.Context, val voz: Voz, val aLeer: () -> Unit) {
    private val ambito = contexto.aplicacion.ambito // que marcar no dependa de seguir en esta pantalla

    fun abre(dia: String, n: Noticia) {
        contexto.abre(n.enlace, compartir = true)
        if (!n.leida) marca(dia, n, true)
    }

    fun marca(dia: String, n: Noticia, leida: Boolean) {
        ambito.launch { nucleo.marca(dia, n.enlace, leida) }
    }

    fun guarda(n: Noticia) {
        ambito.launch {
            val r = nucleo.guarda(n.enlace, n.titulo)
            if (r.isSuccess) Tareas.bajaLeer(contexto)
            when (r.getOrNull()) {
                Guardado.GUARDADO -> voz.di("Guardada. Está en Guardados.", "Ver", aLeer)
                Guardado.YA_ESTABA -> voz.di("Ya estaba en Guardados.", "Ver", aLeer)
                Guardado.EN_COLA -> voz.di("Se guardará en cuanto responda tu servidor.")
                null -> voz.di(r.fallo()?.texto.orEmpty())
            }
        }
    }
}

@Composable
private fun acciones(nucleo: Homeserver): Acciones {
    val contexto = LocalContext.current
    val voz = LocalVoz.current
    return remember(nucleo, contexto, voz) { Acciones(nucleo, contexto, voz) { contexto.aplicacion.appTocada.value = "leer" } }
}

@Composable
private fun UnaNoticia(
    n: Noticia, puesto: Int, red: Boolean, portada: Boolean, ahora: ZonedDateTime, guardada: Boolean?, hace: Acciones, dia: String, ultima: Boolean, modifier: Modifier,
) {
    val tinta by animateColorAsState(if (n.leida) color.muted else color.ink, corto(), label = "tinta")
    val grande = letraGrande
    val base = when {
        portada -> Estilo.portada
        red -> Estilo.titular.copy(fontSize = Letra.text)
        else -> Estilo.titular
    }
    Column(
        modifier.fillMaxWidth().clickable(onClickLabel = "Leer en el navegador") { hace.abre(dia, n) }
            .semantics { stateDescription = if (n.leida) "Leída" else "Sin leer" }.padding(horizontal = Medida.s3),
    ) {
        Row(Modifier.padding(top = if (portada) 20.dp else 16.dp)) {
            // El puesto, solo en las listas de una red: en las demás no dice nada.
            if (red && !grande) Text("$puesto", Modifier.width(34.dp).clearAndSetSemantics {}, style = Estilo.seccion.copy(fontSize = Letra.value), color = aspecto.accent)
            Column(Modifier.weight(1f)) {
                Text(n.titulo, style = if (n.leida) base.copy(fontWeight = FontWeight.Normal) else base, color = tinta)
                n.extracto?.takeIf { it.isNotBlank() }?.let {
                    Text(
                        it, Modifier.padding(top = 6.dp), style = if (red) Estilo.menor else Estilo.cuerpo, color = if (n.leida || red) color.muted else color.ink2,
                        maxLines = if (grande) 8 else if (portada) 4 else 3, overflow = TextOverflow.Ellipsis,
                    )
                }
                if (grande) {
                    Medio(n, ahora, Modifier.padding(top = 8.dp))
                    Row(Modifier.offset(x = (-12).dp)) { Botones(n, guardada, hace, dia) }
                } else {
                    Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically) {
                        Medio(n, ahora, Modifier.weight(1f).padding(vertical = 8.dp))
                        Row(Modifier.offset(x = 12.dp)) { Botones(n, guardada, hace, dia) }
                    }
                }
            }
        }
        Spacer(Modifier.height(5.dp))
        if (!ultima) Linea()
    }
}

@Composable
private fun Medio(n: Noticia, ahora: ZonedDateTime, modifier: Modifier) {
    val cuando = n.publicada?.let { hace(it, ahora.toInstant()) }
    val medio = n.medio.ifEmpty { null }
    Text(
        listOfNotNull(medio, "${n.otros.size + 1} medios".takeIf { n.otros.isNotEmpty() }, cuando).joinToString(" · "),
        modifier.semantics { if (n.otros.isNotEmpty()) contentDescription = listOfNotNull(medio, tambien(n.otros), cuando).joinToString(", ") },
        style = Estilo.menor.copy(fontWeight = FontWeight.Medium), color = if (n.leida) color.muted else color.ink2,
    )
}

/** «También en El Diario y 2 más». */
fun tambien(otros: List<String>): String = when (otros.size) {
    1 -> "También en ${otros[0]}"
    2 -> "También en ${otros[0]} y ${otros[1]}"
    else -> "También en ${otros[0]} y ${otros.size - 1} más"
}

@Composable
private fun Botones(n: Noticia, guardada: Boolean?, hace: Acciones, dia: String) {
    BotonIcono(
        if (n.leida) Iconos.leida else Iconos.sinLeer, if (n.leida) "Marcar como no leída" else "Marcar como leída",
        tinta = if (n.leida) aspecto.accent else color.ink2,
    ) { hace.marca(dia, n, !n.leida) }
    if (guardada != null) {
        BotonIcono(
            if (guardada) Iconos.guardada else Iconos.guardar, if (guardada) "Guardada" else "Guardar",
            tinta = if (guardada) aspecto.accent else color.ink2,
        ) { if (guardada) hace.voz.di("Ya está en Guardados.", "Ver", hace.aLeer) else hace.guarda(n) }
    }
    BotonIcono(Iconos.compartir, "Compartir") { hace.contexto.comparte(n.titulo, n.enlace) }
}
