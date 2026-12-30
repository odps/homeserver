package io.github.odps.homeserver.ui

import android.os.SystemClock
import androidx.compose.foundation.BorderStroke
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.interaction.collectIsPressedAsState
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxScope
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.relocation.BringIntoViewRequester
import androidx.compose.foundation.relocation.bringIntoViewRequester
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicText
import androidx.compose.foundation.text.TextAutoSize
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.Icon
import androidx.compose.material3.Text
import androidx.compose.material3.pulltorefresh.PullToRefreshBox
import androidx.compose.material3.pulltorefresh.PullToRefreshDefaults
import androidx.compose.material3.pulltorefresh.rememberPullToRefreshState
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableLongStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.produceState
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.runtime.withFrameNanos
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.shadow
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.LocalWindowInfo
import androidx.compose.ui.semantics.LiveRegionMode
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.liveRegion
import androidx.compose.ui.semantics.selected
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.stateDescription
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.intl.LocaleList
import androidx.compose.ui.text.style.Hyphens
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.compose.LocalLifecycleOwner
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import androidx.lifecycle.repeatOnLifecycle
import io.github.odps.homeserver.nucleo.Dato
import io.github.odps.homeserver.nucleo.Estado
import java.time.ZonedDateTime
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlinx.coroutines.withTimeoutOrNull

/** Con la letra muy grande, lo que iba al lado pasa debajo. */
val letraGrande: Boolean @Composable get() = LocalDensity.current.fontScale > 1.4f

/** Con el móvil tumbado casi no hay alto: títulos más pequeños y poco relleno. */
val bajo: Boolean @Composable get() = with(LocalDensity.current) { LocalWindowInfo.current.containerSize.height.toDp() } < 480.dp

/** Lo que va por encima de un título. */
val aire: Dp @Composable get() = if (bajo) Medida.s2 else Medida.s4

/** Con el móvil en otro idioma, los guiones se pondrían con sus reglas: «si-ete». */
val ESPANOL = LocaleList("es")

/** El de una página: con [Titular]. */
val estiloTitulo: TextStyle @Composable get() = Estilo.titulo.copy(fontSize = if (bajo) Letra.bajo else Letra.title)

/** Si alguna línea acaba en mitad de una palabra. [finales]: dónde acaba cada una. */
fun partePalabra(texto: CharSequence, finales: List<Int>) = finales.any { it in 1..<texto.length && texto[it - 1].isLetterOrDigit() && texto[it].isLetterOrDigit() }

/**
 * Un texto grande. La palabra que no cabe ni sola en su línea se parte con su guion; las demás pasan enteras
 * a la siguiente: pedir guiones siempre daba «Buenas tar-des».
 */
@Composable
fun Titular(texto: CharSequence, modifier: Modifier = Modifier, estilo: TextStyle = estiloTitulo, tinta: Color = color.ink, lineas: Int = Int.MAX_VALUE) {
    var noCabe by remember("$texto", letraGrande, bajo) { mutableStateOf(false) }
    Text(
        texto as? AnnotatedString ?: AnnotatedString("$texto"), modifier, color = tinta, maxLines = lineas, overflow = TextOverflow.Ellipsis,
        style = estilo.copy(hyphens = if (noCabe) Hyphens.Auto else Hyphens.None, localeList = ESPANOL),
        onTextLayout = { l -> if (!noCabe) noCabe = partePalabra(texto, List(l.lineCount) { l.getLineEnd(it) }) },
    )
}

/**
 * La frase o la cifra que contesta a por qué se ha abierto la app: una por pantalla. [numero]: es solo un número;
 * va más grande, y se encoge antes que partirse. [lineas]: las que puede ocupar si lo escribe la persona. [compara]: en sans, como en Entreno y Cartera.
 */
@Composable
fun Manda(texto: String, modifier: Modifier = Modifier, numero: Boolean = false, compara: Boolean = false, lineas: Int = Int.MAX_VALUE) {
    val tope = if (numero) (if (bajo) Letra.manda else Letra.numero) else if (bajo) Letra.bajo else Letra.manda
    val estilo = (if (compara) Estilo.marcador else Estilo.manda).copy(color = color.ink, fontSize = tope)
    if (numero) BasicText(texto, modifier, style = estilo, maxLines = 1, autoSize = TextAutoSize.StepBased(minFontSize = 20.sp, maxFontSize = tope, stepSize = 1.sp))
    else Titular(texto, modifier, estilo, lineas = lineas)
}

@Composable
fun Titulo(texto: String, modifier: Modifier = Modifier, sobre: String? = null) {
    Column(modifier) {
        if (sobre != null) Etiqueta(sobre, Modifier.padding(bottom = Medida.s1), aspecto.accent)
        Titular(texto, Modifier.semantics { heading() })
    }
}

/** En versalitas; TalkBack la lee como está escrita. */
@Composable
fun Etiqueta(texto: String, modifier: Modifier = Modifier, tinta: Color = color.muted) {
    Text(texto.uppercase(), modifier.semantics { contentDescription = texto }, style = Estilo.etiqueta, color = tinta)
}

/**
 * [PRINCIPAL]: guardar o confirmar, uno por pantalla. [ACENTO]: el gesto de la app; si está, no hay otro relleno.
 * [LISTA]: el que se repite en cada fila.
 */
enum class Clase { PRINCIPAL, ACENTO, LISTA, NORMAL, PELIGRO }

@Composable
fun Boton(texto: String, modifier: Modifier = Modifier, clase: Clase = Clase.NORMAL, ocupado: Boolean = false, onClick: () -> Unit) {
    val toque = remember { MutableInteractionSource() }
    val pulsado by toque.collectIsPressedAsState()
    val gesto = clase == Clase.ACENTO
    val forma = RoundedCornerShape(if (gesto) 12.dp else Medida.rS)
    val c = color
    val acento = aspecto.accent
    val (fondo, tinta, borde) = when (clase) {
        Clase.PRINCIPAL -> Triple(c.ink, c.paper, c.ink)
        Clase.ACENTO -> Triple(acento, aspecto.accentInk, acento)
        Clase.LISTA -> Triple(c.card, acento, acento)
        Clase.NORMAL -> Triple(c.card, c.ink, c.field)
        Clase.PELIGRO -> Triple(Color.Transparent, c.danger, c.danger.copy(alpha = .75f))
    }
    val escala = if (pulsado) .98f else 1f
    Box(
        // Con `graphicsLayer`, no con `scale` ni `alpha`: a 1 quitan su capa, y al soltarlo el botón se quedaba sin caja.
        modifier.graphicsLayer { scaleX = escala; scaleY = escala }.defaultMinSize(minHeight = if (gesto) 54.dp else Medida.tap).clip(forma).background(fondo)
            .border(BorderStroke(1.dp, borde), forma)
            .clickable(toque, androidx.compose.material3.ripple(), enabled = !ocupado, role = Role.Button, onClick = onClick)
            .graphicsLayer { alpha = if (ocupado) .7f else 1f }.padding(horizontal = 18.dp, vertical = 10.dp),
        Alignment.Center,
    ) { Text(texto, style = if (gesto) Estilo.boton.copy(fontSize = 17.sp) else Estilo.boton, color = tinta, textAlign = TextAlign.Center) }
}

/** [BotonAlPie] cuando no hay alto para él: solo el «+», que lo que lleva debajo se tiene que leer. Va con [alPie]. */
@Composable
fun Flotante(nombre: String, modifier: Modifier = Modifier, toca: () -> Unit) {
    val forma = RoundedCornerShape(Medida.rL)
    Box(
        modifier.shadow(6.dp, forma).clip(forma).background(aspecto.accent).clickable(role = Role.Button, onClick = toca).size(56.dp).semantics { contentDescription = nombre },
        Alignment.Center,
    ) { Icon(Iconos.mas, null, Modifier.size(24.dp), aspecto.accentInk) }
}

/** Lo que [Flotante] ocupa abajo: el sitio que deja la lista, para que lo último se pueda sacar de debajo. */
val DEBAJO_DEL_MAS = 88.dp

/** Y lo que ocupa a la derecha, para lo que no se puede sacar de debajo. */
val AL_LADO_DEL_MAS = 72.dp

/** Borrar en dos pasos, en la ficha o en su hoja: el primer toque solo pregunta. [que]: «Quitar esta serie». */
@Composable
fun Borrar(que: String, modifier: Modifier = Modifier, pregunta: String = "¿$que?", si: String = que.substringBefore(' '), borra: () -> Unit) {
    var desde by rememberSaveable { mutableLongStateOf(0) }
    if (desde == 0L) return Boton(que, modifier.fillMaxWidth(), Clase.PELIGRO) { desde = SystemClock.uptimeMillis() }
    // La pregunta es más alta que el botón: al final de una hoja, las respuestas quedaban debajo de «Guardar».
    val aLaVista = remember { BringIntoViewRequester() }
    LaunchedEffect(Unit) {
        withFrameNanos {} // ya colocada
        aLaVista.bringIntoView()
    }
    Column(modifier.fillMaxWidth().bringIntoViewRequester(aLaVista), Arrangement.spacedBy(Medida.s2)) {
        Text(pregunta, Modifier.semantics { liveRegion = LiveRegionMode.Polite }, style = Estilo.fila, color = color.ink)
        Row(Modifier.fillMaxWidth(), Arrangement.spacedBy(12.dp)) {
            Boton("No", Modifier.weight(1f)) { desde = 0 }
            Boton(si, Modifier.weight(1f), Clase.PELIGRO) {
                // Sale donde estaba el otro: el segundo de dos toques seguidos no es una respuesta.
                if (SystemClock.uptimeMillis() - desde in 0..400) return@Boton
                desde = 0
                borra()
            }
        }
    }
}

/** Preguntar antes de algo que no tiene ficha donde preguntarlo. */
@Composable
fun Confirma(pregunta: String, texto: String, si: String, cierra: () -> Unit, no: String = "No", clase: Clase = Clase.PELIGRO, haz: () -> Unit) = AlertDialog(
    onDismissRequest = cierra,
    title = { Text(pregunta) },
    text = { Text(texto) },
    confirmButton = {
        Boton(si, Modifier.padding(start = 4.dp), clase) { // con los 8 del diálogo, 12
            cierra()
            haz()
        }
    },
    dismissButton = { Boton(no, onClick = cierra) },
    shape = RoundedCornerShape(Medida.rL), containerColor = color.card, titleContentColor = color.ink, textContentColor = color.ink2,
)

/** Un botón que es solo un dibujo: [nombre] es lo que dice TalkBack. */
@Composable
fun BotonIcono(icono: ImageVector, nombre: String, modifier: Modifier = Modifier, tinta: Color = color.ink2, estado: String? = null, onClick: () -> Unit) {
    Box(
        modifier.size(Medida.tap).clip(CircleShape).clickable(role = Role.Button, onClick = onClick).semantics {
            contentDescription = nombre
            if (estado != null) stateDescription = estado
        },
        Alignment.Center,
    ) { Icon(icono, null, Modifier.size(23.dp * crece), tinta) }
}

@Composable
fun Pildora(texto: String, elegida: Boolean?, icono: ImageVector? = null, papel: Role = Role.Switch, onClick: () -> Unit) {
    val si = elegida == true
    Box(
        Modifier.defaultMinSize(minHeight = Medida.tap).clip(CircleShape).clickable(role = if (elegida == null) Role.Button else papel, onClick = onClick)
            .semantics { if (elegida != null) selected = si },
        Alignment.Center,
    ) {
        Row(
            Modifier.clip(CircleShape).background(if (si) aspecto.accentSoft else Color.Transparent)
                .border(1.dp, if (si) aspecto.accent else color.rule, CircleShape).padding(horizontal = 13.dp, vertical = 7.dp),
            Arrangement.spacedBy(5.dp), Alignment.CenterVertically,
        ) {
            if (icono != null && si) Icon(icono, null, Modifier.size(15.dp), aspecto.accent)
            Text(texto, style = Estilo.menor, color = if (si) aspecto.accent else color.ink2)
        }
    }
}

/** Un punto a la altura de la primera línea de lo que lleva al lado. */
@Composable
fun Punto(tinta: Color, lado: Dp, de: TextStyle) {
    val linea = with(LocalDensity.current) { (de.fontSize * de.lineHeight.value).toDp() }
    Box(Modifier.height(linea), Alignment.Center) { Box(Modifier.size(lado).background(tinta, CircleShape)) }
}

/** Un icono crece con la letra, pero dentro de su botón. */
val crece: Float @Composable get() = LocalDensity.current.fontScale.coerceIn(1f, 1.4f)

/** Una frase con su punto de color, como las notas de la web. */
@Composable
fun Nota(texto: String, modifier: Modifier = Modifier, mal: Boolean = false) {
    val c = color
    Row(
        modifier.fillMaxWidth().background(if (mal) c.dangerSoft else c.warnSoft, RoundedCornerShape(12.dp))
            .padding(horizontal = 14.dp, vertical = 11.dp).semantics { liveRegion = LiveRegionMode.Polite },
        Arrangement.spacedBy(10.dp),
    ) {
        Punto(if (mal) c.danger else c.warn, 8.dp, Estilo.cuerpo)
        Text(texto, Modifier.weight(1f), style = Estilo.cuerpo, color = c.ink)
    }
}

/** Por qué se ve lo de antes, y de cuándo es. */
@Composable
fun NotaVieja(e: Estado<*>, ahora: ZonedDateTime, modifier: Modifier = Modifier) {
    val fallo = e.fallo ?: return
    if (e.valor == null) return
    // Qué pasa, sin el consejo: aquí ya hay algo que leer.
    Nota(listOfNotNull(fallo.texto.substringBefore(". ").trimEnd('.'), e.de?.let { deCuando(it, ahora) }).joinToString(". ", postfix = "."), modifier)
}

/** Una frase y, si se puede hacer algo, su botón. [texto], solo si algo ha fallado: por qué. */
@Composable
fun Vacio(frase: String, modifier: Modifier = Modifier, texto: String? = null, boton: String? = null, onClick: () -> Unit = {}) {
    Column(modifier.fillMaxWidth().padding(top = aire, bottom = Medida.s3), Arrangement.spacedBy(Medida.s2)) {
        Titular(frase, Modifier.semantics { heading() })
        if (texto != null) Text(texto, style = Estilo.texto, color = color.ink2)
        if (boton != null) Boton(boton, Modifier.padding(top = Medida.s2), onClick = onClick)
    }
}

/** Mientras no hay nada que enseñar. Tarda un poco en salir: lo guardado llega antes. */
@Composable
fun Esperando(modifier: Modifier = Modifier) {
    val sale by produceState(false) {
        delay(300)
        value = true
    }
    if (!sale) return
    Column(modifier.fillMaxWidth().padding(vertical = Medida.s4).semantics { contentDescription = "Cargando" }, Arrangement.spacedBy(12.dp)) {
        for (ancho in listOf(.9f, .7f, .35f, 0f, .85f, .55f, .3f)) Renglon(ancho, if (ancho < .4f) 12.dp else 20.dp)
    }
}

@Composable
private fun Renglon(ancho: Float, alto: Dp) =
    Box(Modifier.fillMaxWidth(ancho).height(alto).background(color.ruleSoft, RoundedCornerShape(6.dp)))

@Composable
fun Linea(modifier: Modifier = Modifier, tinta: Color = color.ruleSoft, alto: Dp = 1.dp) =
    Box(modifier.fillMaxWidth().height(alto).background(tinta))

/** Lo que hay, y pedirlo de nuevo cada vez que la pantalla vuelve a verse. */
@Composable
fun <T> mira(dato: Dato<T>): Estado<T> {
    val quien = LocalLifecycleOwner.current
    LaunchedEffect(dato, quien) {
        quien.repeatOnLifecycle(Lifecycle.State.STARTED) { dato.refresca() }
    }
    return dato.estado.collectAsStateWithLifecycle().value
}

/** La hora, que pasa mientras se mira. */
@Composable
fun ahora(): ZonedDateTime {
    val quien = LocalLifecycleOwner.current
    return produceState(ZonedDateTime.now(), quien) {
        // Al volver, en el acto: con el móvil dormido la espera no corre, y seguiría siendo ayer.
        quien.repeatOnLifecycle(Lifecycle.State.STARTED) {
            while (true) {
                value = ZonedDateTime.now()
                delay(60_000)
            }
        }
    }.value
}

private const val TIRANDO = 8_000L

@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun Tirable(refresca: suspend () -> Unit, modifier: Modifier = Modifier, dentro: @Composable BoxScope.() -> Unit) {
    val ambito = rememberCoroutineScope()
    var tirando by remember { mutableStateOf(false) }
    val estado = rememberPullToRefreshState()
    PullToRefreshBox(
        tirando,
        {
            ambito.launch {
                // Si el servidor pide esperar, sigue por detrás: la rueda no se queda dando vueltas un minuto.
                val va = launch { refresca() }
                tirando = true
                try {
                    withTimeoutOrNull(TIRANDO) { va.join() }
                } finally {
                    tirando = false
                }
            }
        },
        modifier, estado,
        indicator = {
            PullToRefreshDefaults.Indicator(estado, tirando, Modifier.align(Alignment.TopCenter), containerColor = color.card, color = aspecto.accent)
        },
        content = dentro,
    )
}
