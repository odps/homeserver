package io.github.odps.homeserver.ui

import androidx.compose.animation.animateColorAsState
import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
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
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyListScope
import androidx.compose.foundation.lazy.itemsIndexed
import androidx.compose.foundation.selection.toggleable
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.Icon
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.rotate
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.clearAndSetSemantics
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.selected
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.stateDescription
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import io.github.odps.homeserver.nucleo.Fallo
import io.github.odps.homeserver.nucleo.Series
import io.github.odps.homeserver.nucleo.SeriesCapitulo
import io.github.odps.homeserver.nucleo.SeriesEstado
import io.github.odps.homeserver.nucleo.SeriesFicha
import io.github.odps.homeserver.nucleo.SeriesFila
import io.github.odps.homeserver.nucleo.SeriesLista
import io.github.odps.homeserver.nucleo.SeriesMarca
import java.time.Instant
import kotlinx.coroutines.launch

/** Una serie. Sin haberla abierto nunca con red, lo que dice su fila. */
@Composable
fun PantallaFichaSeries(id: String, series: Series, lista: SeriesLista?, ahora: Instant, manos: ManosSeries, web: Web, vuelve: () -> Unit) {
    val dato = remember(series, id) { series.fichas[id] }
    val e = mira(dato)
    AlVolverLaRed { dato.refresca() }
    val rechazadas = series.rechazadas.collectAsStateWithLifecycle().value.filter { it.cosa == id }
    val aqui = rememberCoroutineScope()
    val fila = lista?.series?.find { it.id == id }
    val ficha = e.valor
    val s = if (ficha == null) fila else ficha.fila.copy(estado = fila?.estado ?: ficha.serie.estado)
    val yaNo = e.fallo == Fallo.NoEsta || lista != null && fila == null

    // La que se está viendo, abierta; luego, las que diga la persona.
    var abiertas by rememberSaveable(id) { mutableStateOf<List<Int>?>(null) }
    LaunchedEffect(ficha != null) {
        if (abiertas == null && ficha != null) abiertas = listOfNotNull((s?.teToca(ahora) ?: s?.proximo(ahora) ?: ficha.capitulos.lastOrNull())?.temporada)
    }

    Column(Modifier.fillMaxSize()) {
        Row(Modifier.fillMaxWidth().padding(horizontal = 4.dp).heightIn(min = 52.dp), verticalAlignment = Alignment.CenterVertically) {
            BotonIcono(Iconos.vuelve, "Volver a Series", onClick = vuelve)
            Text(comoVa(series, e) ?: "Series", Modifier.weight(1f).padding(end = Medida.s3), style = Estilo.menor, color = color.muted)
        }
        Linea()
        Tirable({ dato.refresca() }, Modifier.weight(1f)) {
            LazyColumn(Modifier.fillMaxSize(), contentPadding = PaddingValues(horizontal = Medida.s3)) {
                if (yaNo || s == null) {
                    item("nada") {
                        if (yaNo) Vacio("Ya no la sigues", "La has quitado en otro sitio.", boton = "Volver a Series", onClick = vuelve) else Esperando()
                    }
                    return@LazyColumn
                }
                item("alto") { AltoFicha(s, manos) }
                noQuiso(rechazadas, listOf(s), manos)
                item("avance") { Avance(s, ahora, manos) }
                if (s.resumen != null || s.nota != null) item("resumen") { ResumenSeries(s) }
                when {
                    ficha != null -> temporadas(ficha, s, ahora, abiertas.orEmpty(), manos) { t -> abiertas = abiertas.orEmpty().let { if (t in it) it - t else it + t } }
                    e.fallo != null && !e.cargando -> item("mal") {
                        Vacio("Faltan los capítulos", if (e.fallo == Fallo.SinRed) "Hace falta conexión para verlos la primera vez." else e.fallo!!.texto, boton = "Probar otra vez") {
                            aqui.launch { dato.refresca() }
                        }
                    }
                    else -> item("espera") { Esperando() }
                }
                item("pie") { PieFicha(s, web) }
            }
        }
    }
}

@Composable
private fun AltoFicha(s: SeriesFila, manos: ManosSeries) {
    Row(Modifier.padding(top = Medida.s3), Arrangement.spacedBy(Medida.s3)) {
        if (!letraGrande) CartelSeries(s, 116.dp)
        Column(Modifier.weight(1f), Arrangement.spacedBy(Medida.s1)) {
            Text(s.nombre, Modifier.semantics { heading() }, style = if (s.nombre.length > 40) Estilo.titular else Estilo.portada, color = color.ink)
            val anos = s.estreno?.take(4)?.let { a -> s.final?.take(4)?.takeIf { it != a }?.let { "$a–$it" } ?: a }
            Text(listOfNotNull(anos, emisionDe(s), s.canal, s.minutos?.let { "$it min" }).joinToString(" · "), style = Estilo.menor, color = color.muted)
            s.valoracion?.takeIf { it in 1..5 }?.let { n ->
                Text("★".repeat(n) + "☆".repeat(5 - n), Modifier.semantics { contentDescription = "Tu valoración: $n de 5" }, style = Estilo.cuerpo, color = aspecto.accent)
            }
            Estado(s, manos)
        }
    }
}

/** El de la persona. Se cambia aquí mismo. */
@Composable
private fun Estado(s: SeriesFila, manos: ManosSeries) {
    var abierto by remember { mutableStateOf(false) }
    val nombre = s.comoVa?.nombre ?: "Cambiar el estado"
    Box {
        Box(
            Modifier.heightIn(min = Medida.tap).clip(CircleShape).clickable(role = Role.DropdownList) { abierto = true }.clearAndSetSemantics { contentDescription = "Estado: $nombre" },
            Alignment.CenterStart,
        ) {
            Row(
                Modifier.background(aspecto.accentSoft, CircleShape).padding(start = 14.dp, end = 9.dp, top = 7.dp, bottom = 7.dp),
                Arrangement.spacedBy(5.dp), Alignment.CenterVertically,
            ) {
                Text(nombre, style = Estilo.boton, color = aspecto.accent)
                Icon(Iconos.abre, null, Modifier.size(17.dp * crece), aspecto.accent)
            }
        }
        DropdownMenu(abierto, { abierto = false }, shape = RoundedCornerShape(Medida.r), containerColor = color.card) {
            SeriesEstado.entries.forEach { x ->
                DropdownMenuItem(
                    text = { Text(x.nombre, style = Estilo.fila, color = color.ink) },
                    onClick = {
                        abierto = false
                        if (x != s.comoVa) manos.estado(s.id, x)
                    },
                    modifier = Modifier.semantics { selected = x == s.comoVa },
                    trailingIcon = { if (x == s.comoVa) Icon(Iconos.hecho, null, Modifier.size(20.dp), aspecto.accent) },
                )
            }
        }
    }
}

@Composable
private fun Avance(s: SeriesFila, ahora: Instant, manos: ManosSeries) {
    val quedan = s.quedan(ahora)
    val c = s.teToca(ahora)
    Column(
        Modifier.padding(top = Medida.s3).fillMaxWidth().background(color.card, RoundedCornerShape(Medida.r)).border(1.dp, color.rule, RoundedCornerShape(Medida.r)).padding(Medida.s3),
        Arrangement.spacedBy(Medida.s2),
    ) {
        if (c != null) {
            Etiqueta(if (s.vistos == 0) "Empieza por aquí" else "Te toca")
            CapituloQueToca(c, grande = true)
            Boton("Visto", Modifier.fillMaxWidth().semantics { contentDescription = "Visto: ${c.codigo}" }, Clase.PRINCIPAL) { manos.visto(s, c) }
        } else if (quedan == 0) {
            Text(if (s.acabada && s.vistos > 0 && s.proximo(ahora) == null) "Vista entera" else "Al día", style = Estilo.portada, color = color.ink)
            s.proximo(ahora)?.let { Text("Lo siguiente: ${loSiguiente(s, ahora)}.", style = Estilo.cuerpo, color = color.ink2) }
        }
        val total = s.vistos + quedan
        if (total > 0) {
            Text("${s.vistos} de $total vistos", style = Estilo.menor, color = color.muted)
            val parte by animateFloatAsState(s.vistos.toFloat() / total, corto(260), label = "avance")
            Box(Modifier.fillMaxWidth().height(5.dp).background(color.ruleSoft, CircleShape)) { Box(Modifier.fillMaxWidth(parte).height(5.dp).background(aspecto.accent, CircleShape)) }
        }
    }
}

@Composable
private fun ResumenSeries(s: SeriesFila) = Column(Modifier.padding(top = Medida.s3), Arrangement.spacedBy(Medida.s2)) {
    var entero by rememberSaveable { mutableStateOf(false) }
    s.resumen?.let {
        Text(
            it, Modifier.clip(RoundedCornerShape(Medida.rS)).clickable(onClickLabel = if (entero) "Recoger" else "Leer entero") { entero = !entero },
            style = Estilo.cuerpo, color = color.ink2, maxLines = if (entero) Int.MAX_VALUE else 4, overflow = TextOverflow.Ellipsis,
        )
    }
    s.nota?.let { Text("Tu nota: $it", style = Estilo.cuerpo, color = color.ink) }
}

private fun LazyListScope.temporadas(f: SeriesFicha, s: SeriesFila, ahora: Instant, abiertas: List<Int>, manos: ManosSeries, alterna: (Int) -> Unit) {
    val primero = s.teToca(ahora)?.id
    if (f.capitulos.isEmpty()) item("sin capitulos") { Text("Aún no se conoce ningún capítulo.", Modifier.padding(top = Medida.s4), style = Estilo.texto, color = color.ink2) }
    f.capitulos.groupBy { it.temporada }.forEach { (n, suyos) ->
        val abierta = n in abiertas
        item("t $n", "temporada") { CabeceraTemporada(n, suyos, abierta, ahora) { alterna(n) } }
        if (!abierta) return@forEach
        itemsIndexed(suyos, { _, c -> c.id }, { _, _ -> "capitulo" }) { _, c ->
            Column(Modifier.seMueve(this)) {
                UnCapitulo(
                    c, ahora, marca = { manos.marca(SeriesMarca(s, listOf(c), it)) },
                    // Si es el que toca, «hasta aquí» es lo mismo que marcarlo.
                    hasta = { manos.marca(SeriesMarca(s, f.hasta(c, ahora))) }.takeIf { !c.visto && c.haSalido(ahora) && c.id != primero },
                )
                Linea()
            }
        }
        item("fin $n", "fin") {
            val faltan = suyos.filter { !it.visto && it.haSalido(ahora) }
            val vistos = suyos.filter { it.visto }
            Box(Modifier.padding(vertical = Medida.s2)) {
                if (faltan.isNotEmpty()) Boton("He visto la temporada $n", Modifier.fillMaxWidth()) { manos.marca(SeriesMarca(s, faltan)) }
                else if (vistos.isNotEmpty()) Boton("Desmarcar la temporada $n", Modifier.fillMaxWidth()) { manos.marca(SeriesMarca(s, vistos, visto = false)) }
            }
        }
    }
}

@Composable
private fun CabeceraTemporada(n: Int, suyos: List<SeriesCapitulo>, abierta: Boolean, ahora: Instant, alterna: () -> Unit) {
    val giro by animateFloatAsState(if (abierta) 180f else 0f, corto(), label = "giro")
    val salidos = suyos.count { it.visto || it.haSalido(ahora) }
    val como = when {
        salidos == 0 -> if (suyos.size == 1) "1 anunciado" else "${suyos.size} anunciados"
        suyos.all { it.visto } -> "Vista"
        else -> "${suyos.count { it.visto }} de $salidos"
    }
    Column(Modifier.padding(top = Medida.s2)) {
        Row(
            Modifier.fillMaxWidth().clip(RoundedCornerShape(Medida.rS)).clickable(role = Role.Button, onClick = alterna).heightIn(min = 56.dp)
                .semantics { heading(); stateDescription = if (abierta) "Abierta" else "Cerrada" },
            Arrangement.spacedBy(12.dp), Alignment.CenterVertically,
        ) {
            Column(Modifier.weight(1f)) {
                Text("Temporada $n", style = Estilo.titular, color = color.ink)
                if (letraGrande) Text(como, style = Estilo.menor, color = color.muted)
            }
            if (!letraGrande) Text(como, style = Estilo.menor, color = color.muted)
            Icon(Iconos.abre, null, Modifier.size(20.dp * crece).rotate(giro), color.muted)
        }
        Linea(tinta = color.rule)
    }
}

/** Toda ella es la casilla, menos «Hasta aquí». Lo que no ha salido no se puede marcar. */
@Composable
private fun UnCapitulo(c: SeriesCapitulo, ahora: Instant, marca: (Boolean) -> Unit, hasta: (() -> Unit)?) {
    val salido = c.haSalido(ahora)
    val boton = @Composable { if (hasta != null) HastaAqui(c, hasta) }
    Row(Modifier.fillMaxWidth(), Arrangement.spacedBy(8.dp), Alignment.CenterVertically) {
        Row(
            Modifier.weight(1f).clip(RoundedCornerShape(Medida.rS)).toggleable(c.visto, enabled = salido || c.visto, role = Role.Checkbox, onValueChange = marca)
                .heightIn(min = 56.dp).padding(vertical = 8.dp),
            Arrangement.spacedBy(14.dp), Alignment.CenterVertically,
        ) {
            val lleno by animateColorAsState(if (c.visto) aspecto.accent else color.card, corto(120), label = "casilla")
            val forma = RoundedCornerShape(8.dp)
            if (salido || c.visto) Box(Modifier.size(26.dp * crece).background(lleno, forma).border(2.dp, if (c.visto) aspecto.accent else color.field, forma), Alignment.Center) {
                if (c.visto) Icon(Iconos.hecho, null, Modifier.size(20.dp * crece), aspecto.accentInk)
            } else Spacer(Modifier.size(26.dp * crece))
            Column(Modifier.weight(1f), Arrangement.spacedBy(1.dp)) {
                Text(
                    listOfNotNull("${c.numero}.", c.titulo ?: "Capítulo ${c.numero}".takeIf { salido } ?: "Sin título aún").joinToString(" "),
                    style = Estilo.cuerpo.copy(fontWeight = FontWeight.Medium), color = if (c.visto || !salido) color.muted else color.ink,
                )
                Text(cuandoSale(c, ahora)?.mayuscula() ?: "Sin fecha", style = Estilo.menor, color = color.muted)
                if (letraGrande) boton()
            }
        }
        if (!letraGrande) boton()
    }
}

@Composable
private fun HastaAqui(c: SeriesCapitulo, marca: () -> Unit) = Box(
    Modifier.heightIn(min = Medida.tap).clip(CircleShape).clickable(role = Role.Button, onClick = marca).semantics { contentDescription = "Vistos hasta el ${c.codigo}" },
    Alignment.Center,
) { Text("Hasta aquí", Modifier.border(1.dp, color.rule, CircleShape).padding(horizontal = 12.dp, vertical = 7.dp), style = Estilo.menor, color = color.ink2) }

@Composable
private fun PieFicha(s: SeriesFila, web: Web) = Column(Modifier.padding(vertical = Medida.s4), Arrangement.spacedBy(Medida.s2)) {
    Text("Valorarla, escribir una nota o dejar de seguirla se hace en la web.", style = Estilo.cuerpo, color = color.ink2)
    Boton("Abrir en la web") { web.abre(ruta = SERIES_WEB) }
    // Lo pide su licencia.
    s.url?.let { url ->
        Box(Modifier.heightIn(min = Medida.tap).clip(RoundedCornerShape(Medida.rS)).clickable(role = Role.Button, onClickLabel = "Abrir su página") { web.fuera(url) }, Alignment.CenterStart) {
            Text("Datos de TVmaze (CC BY-SA)", style = Estilo.menor, color = color.muted)
        }
    }
}
