package io.github.odps.homeserver.ui

import android.text.format.Formatter
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ColumnScope
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyRow
import androidx.compose.foundation.lazy.grid.GridCells
import androidx.compose.foundation.lazy.grid.GridItemSpan
import androidx.compose.foundation.lazy.grid.LazyGridItemScope
import androidx.compose.foundation.lazy.grid.LazyGridScope
import androidx.compose.foundation.lazy.grid.LazyVerticalGrid
import androidx.compose.foundation.lazy.grid.items
import androidx.compose.foundation.lazy.grid.rememberLazyGridState
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.text.input.rememberTextFieldState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.LinearProgressIndicator
import androidx.compose.material3.ModalBottomSheet
import androidx.compose.material3.Text
import androidx.compose.material3.rememberModalBottomSheetState
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.derivedStateOf
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clipToBounds
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.clearAndSetSemantics
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import io.github.odps.homeserver.aplicacion
import io.github.odps.homeserver.nucleo.EnElMovil
import io.github.odps.homeserver.nucleo.Fallo
import io.github.odps.homeserver.nucleo.Homeserver
import io.github.odps.homeserver.nucleo.Libro
import io.github.odps.homeserver.nucleo.LibroEstado
import io.github.odps.homeserver.nucleo.LibroSerie
import io.github.odps.homeserver.nucleo.LibrosOrden
import io.github.odps.homeserver.nucleo.aMedias
import io.github.odps.homeserver.nucleo.busca
import java.time.Instant
import java.time.ZonedDateTime
import kotlinx.coroutines.launch

private enum class LibrosFiltro(val nombre: String) { TODOS("Todos"), LEYENDO("Leyendo"), PENDIENTES("Pendientes"), LEIDOS("Leídos"), AQUI("En el móvil") }

private val NOMBRES = mapOf(LibrosOrden.RECIENTES to "Los últimos", LibrosOrden.TITULO to "Por título", LibrosOrden.AUTOR to "Por autoría")

@Composable
fun PantallaLibros(nucleo: Homeserver, vuelve: () -> Unit) {
    val libros = nucleo.libros
    val contexto = LocalContext.current
    val app = contexto.aplicacion
    val inicio = mira(libros.inicio)
    val e = mira(libros.biblioteca)
    val web = web(nucleo)
    val aqui = rememberCoroutineScope()
    val portadas = remember(libros) { LibrosPortadas(libros) }
    LaunchedEffect(Unit) { nucleo.ficheros.carga() }
    suspend fun refresca() {
        libros.inicio.refresca()
        libros.biblioteca.refresca()
    }
    AlVolverLaRed {
        refresca()
        app.ambito.launch { libros.sigueBajando() }
    }
    val guardados by nucleo.ficheros.guardados.collectAsStateWithLifecycle()
    val rechazadas by libros.rechazadas.collectAsStateWithLifecycle()

    val texto = rememberTextFieldState()
    var filtro by rememberSaveable { mutableStateOf(LibrosFiltro.TODOS) }
    var orden by rememberSaveable { mutableStateOf(LibrosOrden.RECIENTES) }
    var elegido by rememberSaveable { mutableStateOf<String?>(null) }
    val todos = e.valor?.libros.orEmpty()
    // Mientras se baja uno, [guardados] cambia a cada momento; cuáles están enteros, no.
    val enteros = remember(guardados) { guardados.filterValues { it.completo } }
    fun enElMovil(id: String) = libros.enElMovil(id, enteros) != null
    val seVen by remember(todos, enteros) {
        derivedStateOf {
            todos.filter {
                when (filtro) {
                    LibrosFiltro.TODOS -> true
                    LibrosFiltro.LEYENDO -> it.estado == LibroEstado.LEYENDO
                    LibrosFiltro.PENDIENTES -> it.estado == LibroEstado.PENDIENTE
                    LibrosFiltro.LEIDOS -> it.estado == LibroEstado.LEIDO
                    LibrosFiltro.AQUI -> enElMovil(it.id)
                }
            }.busca(texto.text.toString(), orden)
        }
    }
    val leyendo = remember(inicio.valor, e.valor) { aMedias(inicio.valor, e.valor) }
    val series = inicio.valor?.series.orEmpty()
    val anterior = e.de == null && e.fallo == Fallo.ServidorAnterior
    // Lo que no se lee aquí se abre en la web; lo demás, en su sitio.
    val lee = { l: Libro -> if (l.seLee) LibrosLectorActivity.abre(contexto, l.id) else web.abre(ruta = l.ruta) }

    val voz = LocalVoz.current
    val leido = { l: Libro ->
        app.ambito.launch { libros.marca(l.id, LibroEstado.LEIDO) }
        voz.di("Leído: ${l.titulo}", "Deshacer", { app.ambito.launch { libros.marca(l.id, LibroEstado.LEYENDO) } })
        Unit
    }

    // Al buscar, lo que sale va justo debajo de la caja: lo de encima se quita, y el teclado no la tapa.
    val buscando by remember { derivedStateOf { texto.text.isNotEmpty() } }
    Column(Modifier.fillMaxSize().imePadding()) {
        AltoApp(
            "Libros", listOfNotNull(cuantosLibros(todos, enteros.keys.count { it.startsWith("libros/file/book/") }), comoVa(libros, e.copy(fallo = null))).joinToString(" · "), vuelve, // el fallo ya lo dice la nota de debajo
            enLaWeb = "Añadir libros, compartirlos y leer cómics por capítulos",
        ) { web.abre(app = "libros") }
        Linea()
        Tirable({ refresca() }, Modifier.weight(1f)) {
            // Dos portadas por fila en un móvil estrecho, y las que quepan girado.
            val lista = rememberLazyGridState()
            DiceLoNoQuerido(rechazadas.size, lista)
            LazyVerticalGrid(
                GridCells.Adaptive(if (letraGrande) 220.dp else 146.dp), Modifier.fillMaxSize().clipToBounds(), lista, contentPadding = PaddingValues(start = Medida.s3, end = Medida.s3, bottom = Medida.s4),
                horizontalArrangement = Arrangement.spacedBy(Medida.s3), verticalArrangement = Arrangement.spacedBy(20.dp),
            ) {
                // Siempre la primera: si no, lo que llega después se pondría encima, donde no se ve.
                entera("cima") { Spacer(Modifier.height(1.dp)) }
                if (rechazadas.isNotEmpty()) entera("rechazadas") {
                    rechazadas.forEach { r ->
                        NoQuerida(todos.find { it.id == r.cosa }?.titulo ?: "Un libro", r.motivo, { app.ambito.launch { libros.reintenta(r.clave) } }, { app.ambito.launch { libros.descarta(r.clave) } })
                    }
                }
                when {
                    anterior -> entera("anterior") { ServidorAnterior("libros", web) }
                    e.de == null && e.fallo != null && !e.cargando -> entera("mal") {
                        Vacio("La biblioteca no ha llegado", texto = e.fallo!!.texto, boton = "Probar otra vez") { aqui.launch { refresca() } }
                    }
                    e.de == null -> entera("espera") { Esperando() }
                    todos.isEmpty() && series.isEmpty() -> entera("vacia") {
                        Vacio("Tu estantería está vacía", boton = "Añadir libros en la web") { web.abre(app = "libros") }
                    }
                    else -> {
                        if (e.fallo != null) entera("nota") { NotaVieja(e, ahora(), Modifier.padding(top = Medida.s2)) }
                        if (leyendo.isNotEmpty() && !buscando) entera("sigue") { SeguirLeyendo(leyendo, portadas, e.de, ahora(), { enElMovil(it) }, lee, leido) }
                        if (series.isNotEmpty() && !buscando) entera("series") { Series(series) { web.abre(ruta = it.ruta) } }
                        entera("biblioteca") {
                            Cabecera("Biblioteca", cuantas = todos.size, de = "libros")
                            Column(Modifier.padding(top = Medida.s3), Arrangement.spacedBy(Medida.s1)) {
                                Campo("Buscar", texto, 80, "Título, autoría o serie")
                                FlowRow(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                                    LibrosFiltro.entries.forEach { f -> Pildora(f.nombre, filtro == f, papel = Role.RadioButton) { filtro = f } }
                                    Pildora("Orden: ${NOMBRES.getValue(orden).lowercase()}", null) { orden = LibrosOrden.entries[(orden.ordinal + 1) % LibrosOrden.entries.size] }
                                }
                            }
                        }
                        if (seVen.isEmpty()) entera("nada") {
                            Text(if (texto.text.isNotBlank()) "Nada con «${texto.text}»." else "Aquí no hay ninguno.", Modifier.padding(vertical = Medida.s3), style = Estilo.texto, color = color.ink2)
                        }
                        items(seVen, { it.id }) { l -> Tomo(l, portadas, e.de, enElMovil(l.id)) { elegido = l.id } }
                    }
                }
            }
        }
    }

    val delante = elegido?.let { id -> todos.find { it.id == id } ?: leyendo.find { it.id == id } }
    if (delante != null) FichaLibro(delante, e.de, nucleo, portadas, { elegido = null }, lee) { web.abre(ruta = it) }
}

private fun cuantosLibros(todos: List<Libro>, aqui: Int): String? = todos.size.takeIf { it > 0 }?.let { n ->
    listOfNotNull(if (n == 1) "1 libro" else "$n libros", if (aqui > 0) "$aqui en el móvil" else null).joinToString(" · ")
}

private fun LazyGridScope.entera(clave: String, dentro: @Composable ColumnScope.(LazyGridItemScope) -> Unit) =
    item(clave, { GridItemSpan(maxLineSpan) }) { Column { dentro(this@item) } }

/** El último, en grande y a un toque; los demás, al lado. */
@Composable
private fun SeguirLeyendo(leyendo: List<Libro>, portadas: LibrosPortadas, vez: Any?, ahora: ZonedDateTime, aqui: (String) -> Boolean, lee: (Libro) -> Unit, leido: (Libro) -> Unit) {
    val l = leyendo.first()
    val estrecha = letraGrande || bajo
    Row(Modifier.fillMaxWidth().padding(top = Medida.s2), Arrangement.spacedBy(Medida.s3), Alignment.CenterVertically) {
        // También se abre tocando la portada; para TalkBack basta con el botón.
        Box(Modifier.clearAndSetSemantics {}.clickable { lee(l) }) { PortadaLibro(l, portadas, Modifier.width(if (estrecha) 96.dp else 124.dp), vez) }
        Column(Modifier.weight(1f), Arrangement.spacedBy(Medida.s1)) {
            Titular(l.titulo, Modifier.semantics { heading() }, lineas = 3)
            if (l.autores.isNotEmpty()) Text(l.autores.joinToString(", "), style = Estilo.menor, color = color.muted, maxLines = 1, overflow = TextOverflow.Ellipsis)
            l.sitio?.let { CintaLibro(it.parte, Modifier.padding(top = Medida.s1)) }
            Text(
                puntosPegados(listOfNotNull(porDondeLibro(l), l.sitio?.texto, l.sitio?.let { hace(it.hora, ahora.toInstant()) }, "en el móvil".takeIf { aqui(l.id) }).joinToString(" · ")),
                style = Estilo.menor, color = color.ink2, maxLines = 3, overflow = TextOverflow.Ellipsis,
            )
            if (!estrecha) Continuar(l, lee, leido)
        }
    }
    if (estrecha) Continuar(l, lee, leido)
    if (leyendo.size > 1) {
        Cabecera("Seguir leyendo", cuantas = leyendo.size - 1, de = "libros más a medias")
        LazyRow(Modifier.fillMaxWidth().padding(top = Medida.s3), horizontalArrangement = Arrangement.spacedBy(Medida.s3)) {
            items(leyendo.drop(1), { it.id }) { o ->
                Column(Modifier.width(if (letraGrande) 140.dp else 100.dp).clickable(role = Role.Button, onClickLabel = "Continuar") { lee(o) }, Arrangement.spacedBy(4.dp)) {
                    PortadaApoyada(o, portadas, vez)
                    Text(o.titulo, Modifier.padding(top = 4.dp), style = Estilo.menor, color = color.ink, maxLines = 2, overflow = TextOverflow.Ellipsis)
                    Text(porDondeLibro(o), style = Estilo.menor, color = color.muted)
                }
            }
        }
    }
}

/** Al que se ha llegado al final solo le falta darlo por leído. */
@Composable
private fun Continuar(l: Libro, lee: (Libro) -> Unit, leido: (Libro) -> Unit) {
    val sobre = Modifier.padding(top = Medida.s1)
    val marca = @Composable { m: Modifier -> if (l.acabado) Boton("Marcar como leído", m, Clase.ACENTO) { leido(l) } }
    val sigue = @Composable { m: Modifier -> Boton("Continuar", m, if (l.acabado) Clase.NORMAL else Clase.ACENTO) { lee(l) } }
    // Tumbado no hay alto para uno debajo de otro.
    if (bajo && !letraGrande) Row(sobre, Arrangement.spacedBy(Medida.s2), Alignment.CenterVertically) {
        sigue(Modifier.weight(1f))
        marca(Modifier.weight(1f))
    } else Column(sobre, Arrangement.spacedBy(Medida.s2)) {
        marca(Modifier.fillMaxWidth())
        sigue(Modifier.fillMaxWidth())
    }
}

/** Uno marcado «leyendo» puede no haberse abierto nunca. */
private fun porDondeLibro(l: Libro) = l.sitio?.parte?.librosPct() ?: "Sin abrir aún"

/** En su estante, y con lo leído en el canto de abajo. */
@Composable
private fun PortadaApoyada(l: Libro, portadas: LibrosPortadas, vez: Any?) = Box(Modifier.fillMaxWidth().apoyada()) {
    PortadaLibro(l, portadas, Modifier.fillMaxWidth(), vez)
    if (l.estado == LibroEstado.LEYENDO) l.sitio?.let { CintaLibro(it.parte, Modifier.align(Alignment.BottomCenter)) }
}

@Composable
private fun Series(series: List<LibroSerie>, abre: (LibroSerie) -> Unit) {
    val nuevas = series.filter { it.sinLeer > 0 }
    var todas by rememberSaveable { mutableStateOf(false) }
    Cabecera("Cómics que sigues", cuantas = nuevas.sumOf { it.sinLeer }, de = "capítulos sin leer")
    (if (todas) series else nuevas.take(5)).forEach { s ->
        Row(
            Modifier.fillMaxWidth().clickable(role = Role.Button, onClickLabel = "Leer en la web") { abre(s) }.heightIn(min = 56.dp).padding(vertical = 8.dp),
            Arrangement.spacedBy(12.dp), Alignment.CenterVertically,
        ) {
            Column(Modifier.weight(1f)) {
                Text(s.titulo, style = Estilo.fila, color = color.ink, maxLines = 2, overflow = TextOverflow.Ellipsis)
                Text(s.toca?.let { "Toca: ${it.titulo.ifEmpty { "capítulo ${numeroLibro(it.numero)}" }}" } ?: "Al día", style = Estilo.menor, color = color.muted, maxLines = 1, overflow = TextOverflow.Ellipsis)
            }
            if (s.sinLeer > 0) Text(if (s.sinLeer == 1) "1 sin leer" else "${s.sinLeer} sin leer", style = Estilo.cifra, color = aspecto.accent)
        }
        Linea()
    }
    if (!todas && series.size > minOf(nuevas.size, 5)) Boton("Ver las ${series.size}", Modifier.padding(top = Medida.s2)) { todas = true }
}

private fun numeroLibro(n: Double) = if (n % 1.0 == 0.0) "${n.toLong()}" else "$n".replace('.', ',')

@Composable
private fun Tomo(l: Libro, portadas: LibrosPortadas, vez: Any?, aqui: Boolean, abre: () -> Unit) {
    Column(Modifier.clickable(role = Role.Button, onClickLabel = "Ver la ficha", onClick = abre).padding(bottom = Medida.s1), Arrangement.spacedBy(4.dp)) {
        PortadaApoyada(l, portadas, vez)
        Text(l.titulo, Modifier.padding(top = 5.dp), style = Estilo.fila, color = color.ink, maxLines = 2, overflow = TextOverflow.Ellipsis)
        if (l.autores.isNotEmpty()) Text(l.autores.joinToString(", "), style = Estilo.menor, color = color.muted, maxLines = 1, overflow = TextOverflow.Ellipsis)
        val que = listOfNotNull(
            when (l.estado) {
                LibroEstado.LEIDO -> "Leído"
                LibroEstado.LEYENDO -> porDondeLibro(l)
                LibroEstado.PENDIENTE -> null
            },
            "En el móvil".takeIf { aqui },
        )
        if (que.isNotEmpty()) Text(que.joinToString(" · "), style = Estilo.menor, color = aspecto.accent)
    }
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
private fun FichaLibro(deLista: Libro, vez: Instant?, nucleo: Homeserver, portadas: LibrosPortadas, cierra: () -> Unit, lee: (Libro) -> Unit, enLaWeb: (String) -> Unit) {
    val contexto = LocalContext.current
    val app = contexto.aplicacion
    val libros = nucleo.libros
    val e = mira(libros.fichas[deLista.id])
    // Sin red, la ficha guardada puede ser más vieja que la lista: de ella, solo lo que la lista no trae.
    val l = e.valor?.libro?.let { f ->
        if (vez == null || e.de?.isBefore(vez) != true) f else deLista.copy(sinopsis = f.sinopsis, generos = f.generos, editorial = f.editorial, publicado = f.publicado)
    } ?: deLista
    val guardados by nucleo.ficheros.guardados.collectAsStateWithLifecycle()
    val bajando by libros.bajando.collectAsStateWithLifecycle()
    val rechazadas by libros.rechazadas.collectAsStateWithLifecycle()
    val va: EnElMovil? = libros.enElMovil(l.id, guardados)
    val tamano = Formatter.formatShortFileSize(contexto, l.tamano)
    ModalBottomSheet(cierra, sheetState = rememberModalBottomSheetState(skipPartiallyExpanded = true), containerColor = color.card, contentColor = color.ink) {
        Column(Modifier.weight(1f, fill = false).verticalScroll(rememberScrollState()).padding(horizontal = Medida.s3), Arrangement.spacedBy(Medida.s3)) {
            Row(horizontalArrangement = Arrangement.spacedBy(Medida.s3)) {
                PortadaLibro(l, portadas, Modifier.width(if (letraGrande) 80.dp else 108.dp))
                Column(Modifier.weight(1f), Arrangement.spacedBy(Medida.s1)) {
                    Text(l.titulo, Modifier.semantics { heading() }, style = Estilo.seccion, color = color.ink)
                    if (l.autores.isNotEmpty()) Text(l.autores.joinToString(", "), style = Estilo.cuerpo, color = color.ink2)
                    l.serie?.let { s -> Text(listOfNotNull(s, l.numero?.let(::numeroLibro)).joinToString(" · "), style = Estilo.menor, color = color.muted) }
                    l.sitio?.let { s ->
                        CintaLibro(s.parte, Modifier.padding(top = 4.dp))
                        Text(listOfNotNull(s.parte.librosPct(), s.texto).joinToString(" · "), style = Estilo.menor, color = color.muted)
                    }
                }
            }
            FlowRow(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                listOf(LibroEstado.PENDIENTE to "Pendiente", LibroEstado.LEYENDO to "Leyendo", LibroEstado.LEIDO to "Leído").forEach { (que, nombre) ->
                    Pildora(nombre, l.estado == que, Iconos.hecho, Role.RadioButton) { if (l.estado != que) app.ambito.launch { libros.marca(l.id, que) } }
                }
            }
            rechazadas.filter { it.cosa == l.id }.forEach { r -> NoQuerida("No se ha guardado", r.motivo, { app.ambito.launch { libros.reintenta(r.clave) } }, { app.ambito.launch { libros.descarta(r.clave) } }) }
            if (l.sinopsis.isNotEmpty()) Text(l.sinopsis, style = Estilo.texto, color = color.ink2)
            else if (e.valor == null && e.fallo != null) Text("La sinopsis se verá cuando haya conexión.", style = Estilo.menor, color = color.muted)
            val datos = listOf(l.generos.joinToString(", "), l.editorial, l.publicado, l.formato.uppercase()).filter { it.isNotEmpty() }
            Text(datos.joinToString(" · "), style = Estilo.menor, color = color.muted)
        }
        // Las acciones, abajo y siempre a la vista.
        Column(Modifier.padding(Medida.s3), Arrangement.spacedBy(Medida.s2)) {
            val enMarcha = l.id in bajando && bajando[l.id] == null && va?.completo != true
            if (enMarcha) {
                val parte = (va?.hay ?: 0).toDouble() / (va?.total ?: l.tamano).coerceAtLeast(1)
                Text("Descargando · ${parte.librosPct()} de $tamano", style = Estilo.menor, color = color.ink2)
                LinearProgressIndicator({ parte.toFloat() }, Modifier.fillMaxWidth(), color = aspecto.accent, trackColor = color.ruleSoft)
            }
            bajando[l.id]?.let { Text(it.texto, style = Estilo.menor, color = color.danger) }
            Boton(if (!l.seLee) "Leer en la web" else if (l.estado == LibroEstado.LEIDO) "Releer" else if (l.sitio != null || l.estado == LibroEstado.LEYENDO) "Continuar" else "Empezar a leer", Modifier.fillMaxWidth(), Clase.ACENTO) {
                cierra()
                lee(l)
            }
            if (l.seLee) when {
                va?.completo == true -> Boton("Quitar del móvil · $tamano", Modifier.fillMaxWidth()) { app.ambito.launch { libros.quitaDelMovil(l.id) } }
                enMarcha -> Boton("Parar la descarga", Modifier.fillMaxWidth()) { app.ambito.launch { libros.quitaDelMovil(l.id) } }
                else -> Boton(if ((va?.hay ?: 0) > 0) "Seguir descargando · $tamano" else "Descargar · $tamano", Modifier.fillMaxWidth()) { app.ambito.launch { libros.baja(l) } }
            }
            Box(Modifier.fillMaxWidth(), Alignment.Center) { Pildora("Abrir en la web", null) { enLaWeb(l.ruta) } }
        }
    }
}
