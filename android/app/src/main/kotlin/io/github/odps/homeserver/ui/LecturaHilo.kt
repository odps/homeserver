package io.github.odps.homeserver.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.offset
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyListState
import androidx.compose.foundation.lazy.itemsIndexed
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.selection.selectableGroup
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.ModalBottomSheet
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.derivedStateOf
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.drawBehind
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.PathEffect
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.semantics.LiveRegionMode
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.liveRegion
import androidx.compose.ui.semantics.role
import androidx.compose.ui.semantics.selected
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.LinkAnnotation
import androidx.compose.ui.text.TextLayoutResult
import androidx.compose.ui.text.TextLinkStyles
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.Hyphens
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.em
import androidx.compose.ui.unit.sp
import io.github.odps.homeserver.nucleo.Boton
import io.github.odps.homeserver.nucleo.Dato
import io.github.odps.homeserver.nucleo.HiloDinero
import io.github.odps.homeserver.nucleo.HiloFicha
import io.github.odps.homeserver.nucleo.HiloHoy
import io.github.odps.homeserver.nucleo.HiloLectura
import io.github.odps.homeserver.nucleo.HiloOpinion
import io.github.odps.homeserver.nucleo.HiloPalabra
import io.github.odps.homeserver.nucleo.HiloPaso
import io.github.odps.homeserver.nucleo.HiloPrevia
import io.github.odps.homeserver.nucleo.dice
import io.github.odps.homeserver.nucleo.en
import kotlin.math.max
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.flow.map

private val ANCHO_LECTURA = 620.dp // unas 65 letras por línea

/** Una lectura: la pregunta de antes, el texto, qué tal y por dónde sigue. */
@Composable
fun LecturaHilo(f: HiloFicha, l: HiloLectura, pasos: List<HiloPaso>, v: HiloHoy?, abriendo: String?, manos: ManosHilo) {
    val texto = remember(l) { TextoHilo(l) }
    val lista = rememberLazyListState()
    val visto by remember(lista, texto) { derivedStateOf { vistoEn(lista, texto) } }
    var letra by rememberLetraLeer()
    var palabra by rememberSaveable { mutableStateOf<Int?>(null) }
    EncendidaMientrasLee(lista)

    val sitio = Modifier.widthIn(max = ANCHO_LECTURA).fillMaxWidth().padding(horizontal = Medida.s3)
    Column(Modifier.fillMaxSize()) {
        Row(Modifier.fillMaxWidth().heightIn(min = if (bajo) Medida.tap else 56.dp).padding(horizontal = 4.dp), verticalAlignment = Alignment.CenterVertically) {
            BotonIcono(Iconos.vuelve, "Volver", onClick = manos.vuelve)
            val queda by remember(l) { derivedStateOf { if (visto >= 1f) 0 else quedaPorLeer(l.minutos, visto) } }
            Text(if (queda > 0) faltaLeer(queda) else "", Modifier.weight(1f).padding(horizontal = 4.dp), style = Estilo.menor, color = color.muted)
            EligeLetra(letra) { letra = it }
        }
        AvanceLeer({ visto })
        LazyColumn(Modifier.weight(1f).fillMaxWidth(), lista, horizontalAlignment = Alignment.CenterHorizontally) {
            item("alto") { AltoLectura(f, l, letra.cuerpo, sitio, manos) }
            itemsIndexed(texto.trozos, contentType = { _, t -> t.tipo }) { _, t -> UnTrozoHilo(t, l.palabras, letra.cuerpo, sitio) { palabra = it } }
            if (l.palabras.isNotEmpty()) item("palabras") { PalabrasHilo(l.palabras, sitio) }
            item("fin") { FinHilo(f, l, pasos, v, abriendo, sitio, manos) }
            if (l.fuentes.isNotEmpty()) item("fuentes") { FuentesHilo(l, sitio, manos) }
        }
    }
    palabra?.let(l.palabras::getOrNull)?.let { PalabraHilo(it) { palabra = null } }
}

/** Cuánto se ha visto ya: hasta lo último que asoma por abajo. La cabecera es la fila 0. */
private fun vistoEn(lista: LazyListState, texto: TextoHilo): Float {
    val hay = lista.layoutInfo
    val u = hay.visibleItemsInfo.lastOrNull() ?: return 0f
    if (u.index == 0) return 0f
    return texto.visto(u.index - 1, (hay.viewportEndOffset - u.offset).toFloat() / u.size.coerceAtLeast(1))
}

@Composable
private fun letraHilo(cuerpo: Float) = Estilo.lectura.copy(fontSize = cuerpo.sp, lineHeight = 1.62.em, hyphens = Hyphens.Auto, localeList = ESPANOL)

@Composable
private fun AltoLectura(f: HiloFicha, l: HiloLectura, cuerpo: Float, modifier: Modifier, manos: ManosHilo) = Column(modifier.padding(top = Medida.s2, bottom = Medida.s2), Arrangement.spacedBy(Medida.s2)) {
    Column(
        Modifier.fillMaxWidth().clip(RoundedCornerShape(Medida.rS)).clickable(role = Role.Button, onClickLabel = "Ver la madriguera") { manos.abreMadriguera(f.madriguera.id) }.heightIn(min = Medida.tap),
        Arrangement.Center,
    ) {
        Text(f.madriguera.grande, style = Estilo.menor.copy(fontWeight = FontWeight.SemiBold), color = aspecto.accent)
        if (l.minutos > 0) Text("${l.minutos} min", style = Estilo.menor, color = color.muted)
    }
    Titular(l.titulo, Modifier.semantics { heading() })
    val letra = letraHilo(cuerpo)
    if (l.entradilla.isNotEmpty()) Text(pegaHilo(l.entradilla), style = letra.copy(fontSize = (cuerpo * 1.08f).sp, lineHeight = 1.45.em), color = color.ink2)
    if (l.antes.isNotEmpty()) Text(pegaHilo(l.antes), style = letra.copy(fontSize = (cuerpo * .95f).sp, lineHeight = 1.5.em), color = color.muted)
    if (l.previa.opciones.isNotEmpty()) PreviaHilo(f.paso.id, l.previa)
}

/** La pregunta de antes: se toca una y dice si es esa y por qué. Se puede tocar otra. */
@Composable
private fun PreviaHilo(paso: String, p: HiloPrevia) {
    var elegida by rememberSaveable(paso) { mutableStateOf<Int?>(null) }
    Column(Modifier.padding(top = Medida.s2), Arrangement.spacedBy(Medida.s2)) {
        Text(p.pregunta, Modifier.semantics { heading() }, style = Estilo.titular, color = color.ink)
        p.opciones.forEachIndexed { i, o ->
            val esta = elegida == i
            val buena = elegida != null && i == p.buena
            val forma = RoundedCornerShape(Medida.rS)
            val tinta = if (buena) aspecto.accent else if (esta) color.ink2 else color.field
            Column(
                Modifier.fillMaxWidth().clip(forma).background(color.card).border(1.dp, if (elegida != null && !esta && !buena) color.rule else tinta, forma)
                    .clickable(role = Role.Button) { elegida = if (esta) null else i }.semantics { if (elegida != null) selected = esta }.heightIn(min = 52.dp).padding(horizontal = 14.dp, vertical = 12.dp),
                Arrangement.spacedBy(6.dp, Alignment.CenterVertically),
            ) {
                Row(horizontalArrangement = Arrangement.spacedBy(12.dp)) {
                    val lleno = buena || esta
                    val linea = with(LocalDensity.current) { (Estilo.texto.fontSize * Estilo.texto.lineHeight.value).toDp() }
                    Box(Modifier.height(linea), Alignment.Center) { Box(Modifier.size(15.dp).background(if (lleno) tinta else Color.Transparent, CircleShape).border(2.dp, tinta, CircleShape)) }
                    Text(o, Modifier.weight(1f), style = if (buena) Estilo.texto.copy(fontWeight = FontWeight.SemiBold) else Estilo.texto, color = if (buena) aspecto.accent else color.ink)
                }
                if (esta) Text(
                    "${if (i == p.buena) "Eso es." else "No: «${p.opciones.getOrNull(p.buena).orEmpty()}»."} ${p.porque}",
                    Modifier.padding(start = 27.dp).semantics { liveRegion = LiveRegionMode.Polite }, style = Estilo.cuerpo, color = color.ink2,
                )
            }
        }
    }
}

@Composable
private fun UnTrozoHilo(t: TrozoHilo, palabras: List<HiloPalabra>, cuerpo: Float, modifier: Modifier, dice: (Int) -> Unit) {
    val letra = letraHilo(cuerpo)
    val aire = cuerpo.dp
    val c = color
    val acento = aspecto.accent
    val titulo = letra.copy(fontSize = (cuerpo * 1.32f).sp, lineHeight = 1.25.em, fontWeight = FontWeight.SemiBold, hyphens = Hyphens.None)
    // La objeción va con su raya, que no se corta entre párrafos.
    val conRaya = Modifier.drawBehind { drawRect(acento, size = Size(3.dp.toPx(), size.height)) }.padding(start = if (letraGrande) 12.dp else 18.dp)
    when (t.tipo) {
        TrozoHilo.Tipo.TITULO -> Column(modifier.padding(top = aire * 2f, bottom = aire * .3f), Arrangement.spacedBy(aire * .6f)) {
            Box(Modifier.size(11.dp).border(2.5.dp, acento, CircleShape))
            Text(t.texto, Modifier.semantics { heading() }, style = titulo, color = c.ink)
        }
        TrozoHilo.Tipo.TITULO_OBJECION -> Column(modifier.padding(top = aire * 2f).then(conRaya).padding(bottom = aire * .3f), Arrangement.spacedBy(aire * .25f)) {
            RotuloHilo("La mejor objeción")
            Text(t.texto, Modifier.semantics { heading() }, style = titulo, color = c.ink)
        }
        TrozoHilo.Tipo.PRUEBA -> Column(modifier.padding(top = aire * 2f, bottom = aire), Arrangement.spacedBy(aire * .25f)) {
            RotuloHilo("Pruébalo hoy", Modifier.semantics { heading() })
            SelectionContainer { Text(t.texto, style = letra, color = c.ink) }
        }
        else -> ParrafoHilo(t, palabras, letra, (if (t.tipo == TrozoHilo.Tipo.PARRAFO_OBJECION) modifier.then(conRaya) else modifier).padding(vertical = aire * .45f), dice)
    }
}

/** El párrafo, con sus palabras del glosario subrayadas de puntos. */
@Composable
private fun ParrafoHilo(t: TrozoHilo, palabras: List<HiloPalabra>, letra: TextStyle, modifier: Modifier, dice: (Int) -> Unit) {
    val di by rememberUpdatedState(dice)
    val texto = remember(t, palabras) {
        buildAnnotatedString {
            append(t.texto)
            t.palabras.forEach { (donde, n) -> addLink(LinkAnnotation.Clickable("palabra $n", TextLinkStyles()) { di(n) }, donde.first, donde.last + 1) }
        }
    }
    var puesto by remember { mutableStateOf<TextLayoutResult?>(null) }
    val acento = aspecto.accent
    SelectionContainer(modifier) {
        Text(
            texto, Modifier.drawBehind {
                val como = puesto ?: return@drawBehind
                val grueso = 2.dp.toPx()
                val puntos = PathEffect.dashPathEffect(floatArrayOf(.1f, grueso * 2.2f))
                t.palabras.forEach { (donde, _) ->
                    // Una palabra partida al acabar la línea lleva dos rayas.
                    donde.groupBy { como.getLineForOffset(it) }.forEach { (linea, letras) ->
                        val y = como.getLineBaseline(linea) + letra.fontSize.toPx() * .24f
                        val cajas = letras.map { como.getBoundingBox(it) }
                        drawLine(acento, Offset(cajas.minOf { it.left } + grueso / 2, y), Offset(cajas.maxOf { it.right }, y), grueso, StrokeCap.Round, puntos)
                    }
                }
            },
            style = letra, color = color.ink, onTextLayout = { puesto = it },
        )
    }
}

@Composable
private fun RotuloHilo(texto: String, modifier: Modifier = Modifier) = Text(texto, modifier, style = Estilo.menor.copy(fontWeight = FontWeight.Bold), color = aspecto.accent)

/** Qué significa la que se ha tocado. */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
private fun PalabraHilo(p: HiloPalabra, cierra: () -> Unit) {
    ModalBottomSheet(cierra, containerColor = color.card, contentColor = color.ink) {
        Column(Modifier.verticalScroll(rememberScrollState()).padding(horizontal = Medida.s3).padding(bottom = Medida.s4), Arrangement.spacedBy(Medida.s1)) {
            Text(p.palabra, Modifier.semantics { heading() }, style = Estilo.seccion, color = color.ink)
            Text(p.significa, style = Estilo.texto, color = color.ink2)
        }
    }
}

@Composable
private fun PalabrasHilo(palabras: List<HiloPalabra>, modifier: Modifier) {
    var abiertas by rememberSaveable { mutableStateOf(false) }
    Column(modifier) {
        Plegable("Palabras nuevas", abiertas) { abiertas = !abiertas }
        if (abiertas) palabras.forEach { p ->
            Column(Modifier.fillMaxWidth().padding(bottom = Medida.s2).semantics(mergeDescendants = true) {}) {
                Text(p.palabra, style = Estilo.titular, color = color.ink)
                Text(p.significa, style = Estilo.cuerpo, color = color.ink2)
            }
        }
    }
}

// ---- El final ----

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun FinHilo(f: HiloFicha, l: HiloLectura, pasos: List<HiloPaso>, v: HiloHoy?, abriendo: String?, modifier: Modifier, manos: ManosHilo) = Column(modifier.padding(top = Medida.s3), Arrangement.spacedBy(Medida.s2)) {
    val p = f.paso
    val s = f.siguiente
    Linea(tinta = color.rule)
    RotuloHilo("¿Qué tal?", Modifier.padding(top = Medida.s2).semantics { heading() })
    FlowRow(Modifier.selectableGroup(), Arrangement.spacedBy(7.dp)) {
        listOf(HiloOpinion.GUSTO to "Me ha gustado", HiloOpinion.PERDIDA to "Me he perdido", HiloOpinion.SABIDA to "Ya lo sabía").forEach { (o, texto) ->
            Pildora(texto, p.opinion == o.clave, papel = Role.RadioButton) { if (p.opinion != o.clave) manos.opina(p.id, o) }
        }
    }
    val dicho = if (p.opinion.isNotEmpty()) apuntadoHilo(p.opinion, s) else (if (p.leido) "" else "Con esto queda leída. ") + "Sirve para ajustar las siguientes."
    Text(
        dicho, Modifier.semantics { liveRegion = LiveRegionMode.Polite }, style = if (p.opinion.isNotEmpty()) Estilo.menor.copy(fontWeight = FontWeight.SemiBold) else Estilo.menor,
        color = if (p.opinion.isNotEmpty()) color.ink else color.muted,
    )

    HiloTumbado(pasos, semillaHilo(f.madriguera.id), Modifier.padding(top = Medida.s2), toca = s?.id, dejada = f.madriguera.dejada)
    Titular(if (s != null) "¿Por dónde sigues?" else "Aquí acaba este hilo", Modifier.semantics { heading() }, Estilo.portada)
    // Si la siguiente aún no se puede leer, lo que manda es dejarlo por hoy.
    val basta = s != null && !s.lista
    if (basta) Basta(p, manos, true)
    MasAdentro(f, l, v, manos)
    val c = l.contraria
    if (c.pregunta.isNotEmpty()) SalidaHilo("La contraria", c.pregunta) { Boton("Abre Talia y pregúntaselo") { manos.aTalia() } }
    val b = l.puente
    if (b.pregunta.isNotEmpty()) SalidaHilo("Un puente", b.pregunta) {
        val puerta = b.puerta
        val madriguera = b.madriguera
        if (puerta != null && v?.llenas != true) Boton("Abrir esa puerta", ocupado = abriendo != null) { manos.elige(puerta) }
        else if (madriguera != null) Boton("Ir a su madriguera") { manos.abreMadriguera(madriguera) }
    }
    if (!basta) Basta(p, manos, false)
}

/** Dejarlo por hoy. */
@Composable
private fun Basta(p: HiloPaso, manos: ManosHilo, manda: Boolean) {
    val clase = if (manda) Clase.ACENTO else Clase.NORMAL
    if (p.leido) Boton("Volver a hoy", Modifier.fillMaxWidth(), clase, onClick = manos.aHoy) else Boton("Por hoy, ya está", Modifier.fillMaxWidth(), clase) { manos.porHoy(p.id) }
}

@Composable
private fun SalidaHilo(rotulo: String, pregunta: String, porque: String = "", dentro: @Composable () -> Unit) = Column(Modifier.fillMaxWidth(), Arrangement.spacedBy(Medida.s1)) {
    Linea(Modifier.padding(bottom = Medida.s1), color.rule)
    RotuloHilo(rotulo)
    Text(pregunta, style = Estilo.titular, color = color.ink)
    if (porque.isNotEmpty()) Text(porque, style = Estilo.cuerpo, color = color.ink2)
    Column(Modifier.padding(top = Medida.s1), Arrangement.spacedBy(Medida.s1)) { dentro() }
}

@Composable
private fun MasAdentro(f: HiloFicha, l: HiloLectura, v: HiloHoy?, manos: ManosHilo) {
    val s = f.siguiente ?: return SalidaHilo("La pregunta grande", f.madriguera.grande, "Ya tienes con qué contestarla. Lo leído se queda en el mapa.") {
        Boton("Ver otras puertas", Modifier.fillMaxWidth(), Clase.ACENTO) {
            if (!f.paso.leido) manos.haz { acaba(f.paso.id) }
            manos.aPuertas()
        }
    }
    val salta = s.n != f.paso.n + 1
    val dentro = l.masAdentro.takeIf { !salta && it.pregunta.isNotEmpty() }
    SalidaHilo(if (salta) "Sigues en el paso ${s.n}" else "Más adentro", dentro?.pregunta ?: s.pregunta, dentro?.porque ?: s.deQueVa) {
        val d = v?.dinero ?: HiloDinero()
        val sigue = { manos.sigue(f.paso.id, s) }
        // Cerrado, lo que cuenta es cómo va escribirlo: al acabar esta se abre.
        val (boton, dato) = when {
            s.escritura == "ready" -> return@SalidaHilo GestoHilo("Seguir", "Ya está escrita" + if (s.minutos > 0) ": ${s.minutos} minutos" else "", toca = sigue)
            f.madriguera.dejada -> return@SalidaHilo Dato("Volver a ella", "Dejaste aquí esta madriguera: para que se escriba, vuelve a ella") { manos.vuelveA(f.madriguera.id) }
            s.escritura == "writing" -> "Ver cómo va" to "Se está escribiendo. Suele tardar unos 20 minutos."
            d.alcanzado -> "Ver el paso ${s.n}" to (if (s.escritura == "failed") "No ha salido. " else "") + porQueParaHilo(d)
            s.escritura == "queued" -> "Ver cómo va" to "Está en la cola para escribirse. Suele tardar unos 20 minutos."
            s.escritura == "failed" -> "Probar otra vez" to "No ha salido"
            else -> "Escribirla ahora" to "Suele tardar unos 20 minutos"
        }
        Dato(boton, dato, sigue)
    }
}

@Composable
private fun Dato(boton: String, dato: String, toca: () -> Unit) {
    Boton(boton, clase = Clase.LISTA, onClick = toca)
    Text(dato, style = Estilo.menor, color = color.muted)
}

private const val LICENCIA = "https://creativecommons.org/licenses/by-sa/4.0/deed.es"

@Composable
private fun FuentesHilo(l: HiloLectura, modifier: Modifier, manos: ManosHilo) {
    var abiertas by rememberSaveable { mutableStateOf(false) }
    val (wiki, otras) = remember(l) { fuentesHilo(l.fuentes) }
    Column(modifier.padding(top = Medida.s4, bottom = Medida.s4)) {
        Linea(tinta = color.rule)
        Plegable("De dónde sale", abiertas) { abiertas = !abiertas }
        if (abiertas) {
            if (wiki.isNotEmpty()) {
                Text("De estos artículos de Wikipedia, traducidos y adaptados, con la misma licencia que este texto:", style = Estilo.cuerpo, color = color.ink2)
                wiki.forEach { UnaFuente(it, manos) }
                UnaFuente(FuenteHilo("CC BY-SA 4.0", LICENCIA, "la licencia"), manos)
            }
            if (otras.isNotEmpty()) {
                Text("Contrastado con:", Modifier.padding(top = Medida.s2), style = Estilo.cuerpo, color = color.ink2)
                otras.forEach { UnaFuente(it, manos) }
            }
        }
        Text(
            "Lo ha escrito una IA a partir de esas fuentes. " +
                if (l.contrastada) "Los datos se han contrastado fuera de Wikipedia." else "No se ha contrastado fuera de Wikipedia: tómalo con esa reserva.",
            Modifier.padding(top = Medida.s1), style = Estilo.menor, color = color.muted,
        )
    }
}

@Composable
private fun UnaFuente(f: FuenteHilo, manos: ManosHilo) {
    val enlace = f.enlace
    val toca = if (enlace == null) Modifier else Modifier.clip(RoundedCornerShape(Medida.rS)).clickable(role = Role.Button, onClickLabel = "Abrir en el navegador") { manos.web.fuera(enlace) }
    Column(Modifier.fillMaxWidth().then(toca).heightIn(min = Medida.tap).padding(vertical = 6.dp), Arrangement.Center) {
        Text(f.titulo, style = Estilo.cuerpo.copy(fontWeight = FontWeight.Medium), color = if (enlace == null) color.ink else aspecto.accent)
        f.nota?.let { Text(it, style = Estilo.menor, color = color.muted) }
    }
}
