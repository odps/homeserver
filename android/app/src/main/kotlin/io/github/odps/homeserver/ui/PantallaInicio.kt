package io.github.odps.homeserver.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.IntrinsicSize
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.text.input.TextFieldLineLimits
import androidx.compose.foundation.text.input.TextFieldState
import androidx.compose.foundation.text.input.clearText
import androidx.compose.foundation.text.input.rememberTextFieldState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.CircularProgressIndicator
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
import androidx.compose.ui.focus.onFocusChanged
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.graphics.StrokeJoin
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.graphics.vector.addPathNodes
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.clearAndSetSemantics
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.input.KeyboardCapitalization
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.compose.LocalLifecycleOwner
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import androidx.lifecycle.repeatOnLifecycle
import io.github.odps.homeserver.aplicacion
import io.github.odps.homeserver.nucleo.AppInicio
import io.github.odps.homeserver.nucleo.Homeserver
import io.github.odps.homeserver.nucleo.LineaHoy
import io.github.odps.homeserver.nucleo.deOtroDia
import io.github.odps.homeserver.nucleo.fallo
import io.github.odps.homeserver.nucleo.lineasDeHoy
import java.time.ZonedDateTime
import kotlinx.coroutines.flow.Flow
import kotlinx.coroutines.flow.collectLatest
import kotlinx.coroutines.launch

/** [otraVez]: se ha tocado su pestaña estando ya aquí, y vuelve a su principio. */
@Composable
fun PantallaInicio(nucleo: Homeserver, otraVez: Flow<Unit>, aNoticias: () -> Unit, aAvisos: () -> Unit, aTalia: () -> Unit, aApp: (String) -> Unit) {
    val web = web(nucleo)
    var buscando by rememberSaveable { mutableStateOf(false) }
    val pregunta = rememberTextFieldState() // aquí, para que siga al volver de buscar
    val lista = rememberScrollState()
    LaunchedEffect(otraVez) {
        otraVez.collectLatest {
            buscando = false
            lista.animateScrollTo(0, corto(260))
        }
    }
    if (buscando) return BuscarInicio(nucleo, { buscando = false }) { h ->
        when {
            h.enlace != null -> web.fuera(h.enlace!!)
            h.app == "avisos" -> aAvisos()
            else -> aApp(h.app)
        }
    }
    val e = mira(nucleo.inicio)
    val vinculo by nucleo.vinculo.collectAsStateWithLifecycle()
    val ahora = ahora()
    val ambito = rememberCoroutineScope()
    // En cuanto se sabe qué apps hay, y cada vez que se vuelve.
    val quien = LocalLifecycleOwner.current
    val suyas = e.valor?.apps?.mapTo(HashSet()) { it.id }
    LaunchedEffect(suyas, quien) { if (suyas != null) quien.repeatOnLifecycle(Lifecycle.State.STARTED) { nucleo.refrescaHoy() } }
    suspend fun refresca() {
        nucleo.inicio.refresca()
        nucleo.refrescaHoy(ya = true)
    }

    Tirable({ refresca() }) {
        Column(Modifier.fillMaxSize().imePadding().verticalScroll(lista).padding(horizontal = Medida.s3)) {
            val nombre = (e.valor?.nombre ?: vinculo?.nombre).orEmpty()
            Row(Modifier.padding(top = aire, bottom = Medida.s3), verticalAlignment = Alignment.Bottom) {
                Titulo(listOf(saludo(ahora), nombre).filter { it.isNotBlank() }.joinToString(", "), Modifier.weight(1f), diaLargo(ahora.toLocalDate()))
                if (e.valor != null) BotonIcono(Lupa, "Buscar en este móvil") { buscando = true }
            }
            NotaVieja(e, ahora, Modifier.padding(bottom = Medida.s3))
            val v = e.valor
            when {
                v == null && e.fallo != null && !e.cargando ->
                    Vacio("No se ha podido abrir", texto = e.fallo!!.texto, boton = "Probar otra vez") { ambito.launch { refresca() } }
                v == null -> Esperando()
                v.apps.isEmpty() -> Vacio("Todavía no tienes ninguna app: te las da quien lleva el servidor.")
                else -> {
                    Hoy(nucleo, suyas.orEmpty(), ahora, aApp)
                    if (v.chat) Pregunta(nucleo, pregunta, aTalia)
                    val aqui = buildMap {
                        put("noticias", aNoticias)
                        AppsNativas.keys.forEach { id -> put(id) { aApp(id) } }
                        if (v.chat) put("asistente", aTalia)
                    }
                    Rejilla(v.apps.filter { v.dentroDe(it.id) == null }, web.abriendo, aqui.keys) { app -> aqui[app.id]?.invoke() ?: web.abre(app = app.id, seVe = true) }
                }
            }
            Spacer(Modifier.height(Medida.s4))
        }
    }
}

/** La lupa solo sale aquí. */
private val Lupa = ImageVector.Builder("", 24.dp, 24.dp, 24f, 24f).addPath(
    addPathNodes("M10.5 4a6.5 6.5 0 1 1 0 13 6.5 6.5 0 0 1 0-13M15.3 15.3L20 20"), stroke = SolidColor(Color.Black),
    strokeLineWidth = 1.7f, strokeLineCap = StrokeCap.Round, strokeLineJoin = StrokeJoin.Round,
).build()

/** Qué te espera: tres líneas como mucho, y ninguna si no hay nada que decir. */
@Composable
private fun Hoy(nucleo: Homeserver, suyas: Set<String>, ahora: ZonedDateTime, aApp: (String) -> Unit) {
    val agenda by nucleo.agenda.hoy.estado.collectAsStateWithLifecycle()
    val entreno by nucleo.entreno.hoy.estado.collectAsStateWithLifecycle()
    val habitos by nucleo.habitos.pantalla.estado.collectAsStateWithLifecycle()
    val libros by nucleo.libros.inicio.estado.collectAsStateWithLifecycle()
    val lineas = remember(agenda, entreno, habitos, libros, suyas, ahora) { lineasDeHoy(agenda, entreno, habitos, libros, suyas, ahora.toInstant()) }
    if (lineas.isEmpty()) return
    Column(Modifier.padding(bottom = Medida.s3)) {
        lineas.forEach { l ->
            Linea(tinta = color.rule)
            LineaDeHoy(l) { aApp(l.app) }
        }
        Linea(tinta = color.rule)
        lineas.deOtroDia(ahora.toInstant())?.let { Text("${deCuando(it, ahora)}. Puede haber cambiado.", Modifier.padding(top = Medida.s1), style = Estilo.menor, color = color.muted) }
    }
}

@Composable
private fun LineaDeHoy(l: LineaHoy, onClick: () -> Unit) {
    val app = AppsNativas[l.app]?.titulo.orEmpty()
    val tinta = if (l.mal) color.danger else color.muted
    val cuando = Estilo.menor.copy(fontWeight = FontWeight.SemiBold, fontFeatureSettings = "tnum")
    val toca = Modifier.fillMaxWidth().clickable(onClickLabel = "Abrir $app", role = Role.Button, onClick = onClick).heightIn(min = 56.dp).padding(vertical = 9.dp)
    if (letraGrande) return Column(toca) {
        Text(listOf(l.cuando, app).filter { it.isNotEmpty() }.joinToString(" · "), style = cuando, color = tinta)
        Text(l.texto, style = Estilo.titular, color = color.ink)
    }
    Row(toca, Arrangement.spacedBy(10.dp), Alignment.CenterVertically) {
        Box(Modifier.widthIn(min = 56.dp * LocalDensity.current.fontScale)) { if (l.cuando.isEmpty()) Punto(tinta, 8.dp, cuando) else Text(l.cuando, style = cuando, color = tinta) }
        Text(l.texto, Modifier.weight(1f), style = Estilo.titular, color = color.ink, maxLines = 2, overflow = TextOverflow.Ellipsis)
        Text(app, style = Estilo.menor, color = color.muted)
    }
}

/** Lo que se escribe aquí sale en el chat, que es donde contesta. */
@Composable
private fun Pregunta(nucleo: Homeserver, texto: TextFieldState, aTalia: () -> Unit) {
    val voz = LocalVoz.current
    // Con el de la app: si se gira o se cambia de pantalla justo al mandarlo, no se pierde.
    val ambito = LocalContext.current.aplicacion.ambito
    val aMano = LocalContext.current.aplicacion.aMano
    var mandando by remember { mutableStateOf(false) }
    var dentro by remember { mutableStateOf(false) }
    fun manda() {
        val escrito = texto.text.toString()
        if (mandando) return
        if (escrito.isBlank()) return aTalia()
        if (pideBorrar(escrito)) {
            aMano.vaciar = true
            texto.clearText()
            return aTalia()
        }
        mandando = true
        ambito.launch {
            val r = nucleo.chat.escribe(escrito.trim())
            mandando = false
            r.onSuccess {
                texto.clearText()
                aTalia()
            }.onFailure { voz.di(r.fallo()!!.texto) }
        }
    }
    val forma = RoundedCornerShape(Medida.r)
    Row(
        Modifier.padding(bottom = Medida.s3).fillMaxWidth().heightIn(min = 52.dp).background(color.card, forma)
            .border(if (dentro) 2.dp else 1.dp, if (dentro) aspecto.accent else color.field, forma).padding(start = 14.dp, end = 2.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        BasicTextField(
            texto, Modifier.weight(1f).heightIn(min = Medida.tap).onFocusChanged { dentro = it.isFocused }.semantics { contentDescription = "Pregúntale a Talia" },
            lineLimits = TextFieldLineLimits.MultiLine(maxHeightInLines = 4), textStyle = Estilo.texto.copy(color = color.ink), cursorBrush = SolidColor(aspecto.accent),
            keyboardOptions = KeyboardOptions(KeyboardCapitalization.Sentences, imeAction = ImeAction.Send), onKeyboardAction = { manda() },
            decorator = { campo ->
                Box(Modifier.padding(vertical = 12.dp), Alignment.CenterStart) {
                    if (texto.text.isEmpty()) Text("Pregúntale a Talia", Modifier.clearAndSetSemantics {}, style = Estilo.texto, color = color.muted)
                    campo()
                }
            },
        )
        BotonIcono(Iconos.manda, if (texto.text.isBlank()) "Abrir el chat" else "Mandar a Talia", tinta = aspecto.accent) { manda() }
    }
}

@Composable
private fun Rejilla(apps: List<AppInicio>, abriendo: String?, aqui: Set<String>, onClick: (AppInicio) -> Unit) {
    BoxWithConstraints {
        // Cuatro en un móvil normal, y dos con la letra al doble.
        val celda: Dp = 84.dp * LocalDensity.current.fontScale.coerceIn(1f, 2f)
        val columnas = (maxWidth / celda).toInt().coerceAtLeast(2)
        Column {
            apps.chunked(columnas).forEach { fila ->
                Row(Modifier.fillMaxWidth().height(IntrinsicSize.Min)) {
                    fila.forEach { app -> App(app, abriendo == app.id, app.id in aqui, Modifier.weight(1f).fillMaxHeight()) { onClick(app) } }
                    repeat(columnas - fila.size) { Spacer(Modifier.weight(1f)) }
                }
            }
        }
    }
}

@Composable
private fun App(app: AppInicio, abriendo: Boolean, aqui: Boolean, modifier: Modifier, onClick: () -> Unit) {
    Column(
        modifier.clip(RoundedCornerShape(Medida.r))
            .clickable(onClickLabel = if (aqui) "Abrir" else "Abrir en el navegador", role = Role.Button, onClick = onClick)
            .padding(horizontal = 3.dp, vertical = 11.dp),
        Arrangement.spacedBy(1.dp), Alignment.CenterHorizontally,
    ) {
        if (abriendo) {
            Box(Modifier.size(58.dp).clip(RoundedCornerShape(percent = 22)).background(color.ruleSoft), Alignment.Center) {
                CircularProgressIndicator(Modifier.size(24.dp).semantics { contentDescription = "Abriendo" }, color.ink2, 2.5.dp)
            }
        } else {
            IconoApp(app.id, app.titulo, 58.dp)
        }
        Text(
            app.titulo, Modifier.padding(top = 6.dp), textAlign = TextAlign.Center, color = color.ink,
            style = Estilo.menor.copy(fontWeight = FontWeight.SemiBold),
        )
        app.nota?.let { Text(it, style = Estilo.menor.copy(fontSize = Letra.label), color = color.muted, textAlign = TextAlign.Center) }
    }
}
