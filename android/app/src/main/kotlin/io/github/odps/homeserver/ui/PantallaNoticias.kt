package io.github.odps.homeserver.ui

import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.animateColorAsState
import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.animation.expandVertically
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.shrinkVertically
import androidx.compose.foundation.ExperimentalFoundationApi
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.IntrinsicSize
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxHeight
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
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.Icon
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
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
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.rotate
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.clearAndSetSemantics
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.stateDescription
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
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

@Composable
fun PantallaNoticias(nucleo: Homeserver, alDia: (String) -> Unit) {
    var archivo by rememberSaveable { mutableStateOf(false) }
    val web = web(nucleo)
    Column(Modifier.fillMaxSize()) {
        Row(Modifier.fillMaxWidth().padding(start = Medida.s3, end = 4.dp), verticalAlignment = Alignment.CenterVertically) {
            Row(Modifier.weight(1f).selectableGroup(), Arrangement.spacedBy(22.dp)) {
                Solapa("Hoy", !archivo) { archivo = false }
                Solapa("Archivo", archivo) { archivo = true }
            }
            BotonIcono(Iconos.ajustes, "Ajustes de Noticias, en el navegador") { web.abre(ruta = "/noticias/ajustes") }
        }
        Linea()
        // Cada solapa guarda por dónde iba.
        rememberSaveableStateHolder().SaveableStateProvider(archivo) {
            if (archivo) ListaArchivo(nucleo, alDia) else UnDigest(nucleo, null)
        }
    }
}

@Composable
fun Solapa(texto: String, esta: Boolean, onClick: () -> Unit) {
    val tinta by animateColorAsState(if (esta) color.ink else color.muted, corto(), label = "tinta")
    val raya by animateFloatAsState(if (esta) 1f else 0f, corto(), label = "raya")
    Box(Modifier.heightIn(min = 52.dp).width(IntrinsicSize.Max).selectable(esta, role = Role.Tab, onClick = onClick), Alignment.Center) {
        Text(texto, Modifier.padding(horizontal = 2.dp, vertical = 10.dp), style = Estilo.fila, color = tinta, maxLines = 1)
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
                Titulo("Días anteriores", Modifier.padding(top = Medida.s4, bottom = Medida.s1))
                Text("Se guardan los dos últimos meses", Modifier.padding(bottom = Medida.s3), style = Estilo.cuerpo, color = color.muted)
                NotaVieja(e, ahora, Modifier.padding(bottom = Medida.s3))
            }
            val dias = e.valor?.dias?.filter { it.dia != ahora.toLocalDate().toString() } // el de hoy está en «Hoy»
            when {
                dias == null && e.fallo != null && !e.cargando -> item { SinNada(e.fallo!!.texto) { nucleo.archivo.refresca() } }
                dias == null -> item { Esperando() }
                dias.isEmpty() -> item { Vacio("Aún no hay ningún día", "Cada mañana se guarda aquí el digest.") }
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
    Vacio("No han llegado", texto, boton = "Probar otra vez") { ambito.launch { otraVez() } }
}

/** Una sección con lo que se enseña de ella: cada noticia, con su puesto. */
private class Trozo(val titulo: String, val red: Boolean, val noticias: List<IndexedValue<Noticia>>)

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
    var resumen by rememberSaveable { mutableStateOf(true) }
    var vez by remember { mutableIntStateOf(0) }

    val d = e.valor
    // Con el filtro puesto, lo que se lee ahora se queda en su sitio hasta actualizar: que
    // no se mueva la lista bajo el dedo, y que se pueda desmarcar.
    val enlaces = d?.secciones?.sumOf { it.noticias.size }
    val fuera = remember(soloSinLeer, vez, d?.dia, enlaces) {
        if (!soloSinLeer) emptySet() else d?.secciones.orEmpty().flatMap { s -> s.noticias.filter { it.leida }.map { it.enlace } }.toSet()
    }
    val trozos = remember(d, fuera) {
        d?.secciones.orEmpty().map { s -> Trozo(s.titulo, s.tipo == "network", s.noticias.withIndex().filter { it.value.enlace !in fuera }) }
            .filter { it.noticias.isNotEmpty() }
    }
    val conResumen = d != null && d.resumen.any { it.lineas.isNotEmpty() }
    // Dónde empieza cada sección: la cabecera, las pastillas y el resumen van antes.
    val sitios = remember(trozos, conResumen) { trozos.runningFold(if (conResumen) 3 else 2) { n, t -> n + 1 + t.noticias.size } }

    Tirable({ dato.refresca(); vez++ }) {
        LazyColumn(Modifier.fillMaxSize(), lista) {
            item("alto") { Cabecera(e.valor, dia, ahora) { NotaVieja(e, ahora, Modifier.padding(top = Medida.s3)) } }
            when {
                d == null && e.fallo != null && !e.cargando -> item { Box(Modifier.padding(horizontal = Medida.s3)) { SinNada(e.fallo!!.texto) { dato.refresca() } } }
                d == null -> item { Esperando(Modifier.padding(horizontal = Medida.s3)) }
                d.total == 0 -> item {
                    if (d.todoLeido) {
                        Vacio("Ya has leído todo lo que hay", "Tira hacia abajo para ver si ha salido algo nuevo.", Modifier.padding(horizontal = Medida.s3))
                    } else {
                        Vacio("Aún no hay noticias", if (dia == null) "Se están recogiendo los medios; vuelve en un par de minutos." else "De este día no se guardó nada.", Modifier.padding(horizontal = Medida.s3))
                    }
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
                        item("s$i ${t.titulo}") { CabeceraSeccion(t.titulo, t.noticias.size, Modifier.animateItem()) }
                        itemsIndexed(t.noticias, { _, x -> "${t.titulo} ${x.index} ${x.value.enlace}" }) { n, x ->
                            UnaNoticia(
                                x.value, x.index + 1, t.red, portada = i == 0 && x.index == 0 && !t.red, ahora = ahora,
                                guardada = if (conLeer) x.value.enlace in guardadas else null, hace = hace, dia = d.dia,
                                ultima = n == t.noticias.lastIndex, modifier = Modifier.animateItem(),
                            )
                        }
                    }
                    if (trozos.isEmpty()) item("nada") {
                        Vacio("No queda nada sin leer", "Quita el filtro para volver a ver las de hoy.".takeIf { dia == null } ?: "Quita el filtro para volver a verlas.", Modifier.padding(horizontal = Medida.s3))
                    }
                }
            }
            item("pie") { Spacer(Modifier.height(Medida.s5)) }
        }
    }
}

@Composable
private fun Cabecera(d: Digest?, dia: String?, ahora: ZonedDateTime, nota: @Composable () -> Unit) {
    Column(Modifier.padding(horizontal = Medida.s3).padding(top = Medida.s4, bottom = Medida.s3)) {
        // Sin red puede quedar el de otro día: manda el suyo.
        Titulo(diaLargo(d?.dia ?: dia ?: LocalDate.now(ahora.zone).toString()))
        if (d != null && d.total > 0) {
            Text(
                listOfNotNull(
                    d.creado?.let { "Preparado ${hace(it, ahora.toInstant())}" },
                    if (d.leidas > 0) "${d.leidas} de ${d.total} leídas" else "${d.total} noticias",
                ).joinToString(" · "),
                Modifier.padding(top = Medida.s2), style = Estilo.cuerpo, color = color.muted,
            )
        }
        nota()
    }
}

@Composable
private fun Resumen(bloques: List<BloqueResumen>, abierto: Boolean, modifier: Modifier, cambia: () -> Unit) {
    val forma = RoundedCornerShape(Medida.r)
    val giro by animateFloatAsState(if (abierto) 180f else 0f, corto(), label = "giro")
    Row(modifier.fillMaxWidth().height(IntrinsicSize.Min).clip(forma).background(color.card).border(1.dp, color.ruleSoft, forma)) {
        Box(Modifier.padding(vertical = 14.dp).width(3.dp).fillMaxHeight().background(aspecto.accent, CircleShape))
        Column(Modifier.weight(1f)) {
            Row(
                Modifier.fillMaxWidth().clickable(role = Role.Button, onClickLabel = if (abierto) "Plegar" else "Desplegar", onClick = cambia)
                    .heightIn(min = 52.dp).padding(horizontal = Medida.s3)
                    .semantics { heading(); stateDescription = if (abierto) "Desplegado" else "Plegado" },
                Arrangement.SpaceBetween, Alignment.CenterVertically,
            ) {
                Etiqueta("En resumen")
                Icon(Iconos.abre, null, Modifier.size(20.dp).rotate(giro), color.muted)
            }
            AnimatedVisibility(abierto, enter = fadeIn(corto()) + expandVertically(corto()), exit = fadeOut(corto(90)) + shrinkVertically(corto())) {
                Column(Modifier.padding(start = Medida.s3, end = Medida.s3, bottom = 18.dp), Arrangement.spacedBy(14.dp)) {
                    bloques.filter { it.lineas.isNotEmpty() }.forEach { b ->
                        Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
                            if (b.titulo.isNotBlank()) Text(b.titulo, style = Estilo.menor.copy(fontWeight = FontWeight.Bold), color = aspecto.accent)
                            b.lineas.forEach { l ->
                                Row(Modifier.semantics(mergeDescendants = true) {}, Arrangement.spacedBy(10.dp)) {
                                    Punto(color.muted, 4.dp, Estilo.lectura)
                                    Text(l, style = Estilo.lectura, color = color.ink)
                                }
                            }
                        }
                    }
                }
            }
        }
    }
}

@Composable
private fun CabeceraSeccion(titulo: String, cuantas: Int, modifier: Modifier) {
    Column(modifier.padding(horizontal = Medida.s3).padding(top = Medida.s4)) {
        Row(Modifier.fillMaxWidth().padding(bottom = 10.dp).semantics(mergeDescendants = true) { heading() }, Arrangement.spacedBy(12.dp), Alignment.Bottom) {
            Text(titulo, Modifier.weight(1f), style = Estilo.seccion, color = color.ink)
            Text("$cuantas", Modifier.padding(bottom = 3.dp).semantics { contentDescription = if (cuantas == 1) "1 noticia" else "$cuantas noticias" }, style = Estilo.cifra, color = color.muted)
        }
        Linea(tinta = color.ink, alto = 2.dp)
    }
}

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
                Guardado.GUARDADO -> voz.di("Guardada en Leer después", "Ver", aLeer)
                Guardado.YA_ESTABA -> voz.di("Ya estaba en Leer después", "Ver", aLeer)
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
            if (!portada && !grande) {
                Text(
                    if (red) "$puesto" else "%02d".format(puesto),
                    Modifier.width(34.dp).padding(top = if (red) 0.dp else 3.dp).clearAndSetSemantics {},
                    style = if (red) Estilo.seccion.copy(fontSize = Letra.value) else Estilo.cifra, color = if (red) aspecto.accent else color.muted,
                )
            }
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
    Column(modifier) {
        Text(
            listOfNotNull(n.medio.ifEmpty { null }, n.publicada?.let { hace(it, ahora.toInstant()) }).joinToString(" · "),
            style = Estilo.menor.copy(fontWeight = FontWeight.Medium), color = if (n.leida) color.muted else color.ink2,
        )
        if (n.otros.isNotEmpty()) Text(tambien(n.otros), style = Estilo.menor, color = color.muted)
    }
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
            if (guardada) Iconos.guardada else Iconos.guardar, if (guardada) "Guardada en Leer después" else "Guardar en Leer después",
            tinta = if (guardada) aspecto.accent else color.ink2,
        ) { if (guardada) hace.voz.di("Ya está en Leer después", "Ver", hace.aLeer) else hace.guarda(n) }
    }
    BotonIcono(Iconos.compartir, "Compartir") { hace.contexto.comparte(n.titulo, n.enlace) }
}
