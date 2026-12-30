package io.github.odps.homeserver.ui

import android.Manifest
import android.content.ActivityNotFoundException
import android.content.pm.PackageManager
import android.net.Uri
import android.os.SystemClock
import android.text.format.Formatter
import androidx.activity.compose.BackHandler
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.PickVisualMediaRequest
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.animateColorAsState
import androidx.compose.animation.core.RepeatMode
import androidx.compose.animation.core.animateFloat
import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.animation.core.infiniteRepeatable
import androidx.compose.animation.core.rememberInfiniteTransition
import androidx.compose.animation.core.tween
import androidx.compose.animation.expandVertically
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.shrinkVertically
import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.IntrinsicSize
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.text.input.KeyboardActionHandler
import androidx.compose.foundation.text.input.TextFieldLineLimits
import androidx.compose.foundation.text.input.TextFieldState
import androidx.compose.foundation.text.input.clearText
import androidx.compose.material3.Icon
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.produceState
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.focus.focusRequester
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.input.key.Key
import androidx.compose.ui.input.key.KeyEventType
import androidx.compose.ui.input.key.isShiftPressed
import androidx.compose.ui.input.key.key
import androidx.compose.ui.input.key.onPreviewKeyEvent
import androidx.compose.ui.input.key.type
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalFocusManager
import androidx.compose.ui.platform.LocalView
import androidx.compose.ui.semantics.LiveRegionMode
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.liveRegion
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.input.KeyboardCapitalization
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import io.github.odps.homeserver.AMano
import io.github.odps.homeserver.Grabacion
import io.github.odps.homeserver.Listo
import io.github.odps.homeserver.NoVale
import io.github.odps.homeserver.aplicacion
import io.github.odps.homeserver.dondeEstoy
import io.github.odps.homeserver.nucleo.Adjunto
import io.github.odps.homeserver.nucleo.TipoAdjunto
import io.github.odps.homeserver.ubicacionEncendida
import kotlinx.coroutines.Job
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch

private enum class Negado(val texto: String) {
    MICRO("Para mandar notas de voz, abre Ajustes y deja a Homeserver usar el micrófono."),
    SITIO("Para compartir dónde estás, abre Ajustes y deja a Homeserver ver tu ubicación. Vale la aproximada."),
}

/** Donde se escribe: el texto, la nota de voz, y lo que se añade con «+». */
@Composable
fun Redactor(
    texto: TextFieldState, foco: FocusRequester, aMano: AMano,
    escribe: suspend (String) -> Boolean, manda: suspend (Adjunto) -> Boolean, ubicacion: suspend (Double, Double) -> Unit,
) {
    val contexto = LocalContext.current
    val voz = LocalVoz.current
    val ambito = contexto.aplicacion.ambito
    val aqui = rememberCoroutineScope()
    var menu by rememberSaveable { mutableStateOf(false) }
    var negado by rememberSaveable { mutableStateOf<Negado?>(null) }
    var mandando by remember { mutableStateOf(false) }
    var leyendo by remember { mutableStateOf(false) }
    var buscando by remember { mutableStateOf<Job?>(null) }

    // ---- Mandar ----
    fun manda(que: suspend () -> Boolean, bien: () -> Unit) {
        if (mandando) return
        mandando = true
        ambito.launch {
            try {
                if (que()) bien()
            } finally {
                mandando = false
            }
        }
    }
    fun mandaLoEscrito() {
        val escrito = texto.text.toString()
        val a = aMano.listo
        // Si se ha seguido escribiendo mientras se guardaba, eso se queda.
        fun limpia() {
            if (texto.text.toString() == escrito) texto.clearText()
        }
        if (a != null) {
            manda({ manda(Adjunto(a.tipo, a.datos, a.nombre, escrito.trim().ifEmpty { null })) }) {
                aMano.listo = null
                limpia()
            }
        } else if (escrito.isNotBlank()) {
            manda({ escribe(escrito.trim()) }, ::limpia)
        }
    }

    // ---- La voz ----
    val g = aMano.grabadora
    fun graba() {
        negado = null
        menu = false
        if (!g.empieza()) voz.di("El micrófono está ocupado. Prueba otra vez en un momento.")
    }
    val micro = rememberLauncherForActivityResult(ActivityResultContracts.RequestPermission()) { si -> if (si) graba() else negado = Negado.MICRO }
    fun mandaLaVoz() {
        g.para()
        val datos = g.estado?.datos
        if (datos == null || datos.isEmpty()) {
            g.descarta()
            voz.di("No se ha oído nada. Prueba otra vez.")
        } else {
            manda({ manda(Adjunto(TipoAdjunto.VOZ, datos, "voz.ogg")) }) { g.descarta() }
        }
    }

    // ---- Los ficheros ----
    fun lee(que: suspend () -> Listo?) {
        leyendo = true
        ambito.launch {
            try {
                que()?.let { aMano.listo = it }
            } finally {
                leyendo = false
            }
        }
    }
    fun foto(que: suspend () -> Listo?) = lee { que().also { if (it == null) voz.di("Esa foto no se puede leer.") } }
    val camara = rememberLauncherForActivityResult(ActivityResultContracts.TakePicture()) { si ->
        if (si) foto { aMano.deLaCamara() } else aMano.borraCamara()
    }
    val galeria = rememberLauncherForActivityResult(ActivityResultContracts.PickVisualMedia()) { u: Uri? -> if (u != null) foto { aMano.deLaGaleria(u) } }
    val pdf = rememberLauncherForActivityResult(ActivityResultContracts.OpenDocument()) { u: Uri? ->
        if (u != null) lee { aMano.pdf(u).onFailure { voz.di((it as NoVale).texto) }.getOrNull() }
    }

    // ---- El sitio ----
    fun busca() {
        negado = null
        if (!contexto.ubicacionEncendida()) {
            voz.di("La ubicación del móvil está apagada. Enciéndela y prueba otra vez.")
            return
        }
        buscando = aqui.launch {
            val sitio = contexto.dondeEstoy()
            buscando = null
            when (sitio) {
                null -> voz.di("No se ha podido saber dónde estás. Prueba otra vez en un momento.")
                else -> ubicacion(sitio.latitude, sitio.longitude)
            }
        }
    }
    val sitio = rememberLauncherForActivityResult(ActivityResultContracts.RequestMultiplePermissions()) { r ->
        if (r.values.any { it }) busca() else negado = Negado.SITIO
    }

    BackHandler(menu) { menu = false }
    fun desdeElMenu(que: () -> Unit) {
        menu = false
        negado = null
        try {
            que()
        } catch (_: ActivityNotFoundException) {
            voz.di("Este móvil no tiene con qué hacerlo.")
        }
    }

    Column(Modifier.fillMaxWidth().background(color.paper)) {
        Linea()
        Column(Modifier.padding(horizontal = 10.dp, vertical = Medida.s2)) {
            Sale(menu) {
                Menu(
                    listOf(
                        Opcion("Cámara", Iconos.camara) { desdeElMenu { camara.launch(aMano.paraLaCamara()) } },
                        Opcion("Foto", Iconos.foto) { desdeElMenu { galeria.launch(PickVisualMediaRequest(ActivityResultContracts.PickVisualMedia.ImageOnly)) } },
                        Opcion("PDF", Iconos.pdf) { desdeElMenu { pdf.launch(arrayOf("application/pdf")) } },
                        Opcion("Ubicación", Iconos.lugar) {
                            // Con la aproximada basta: no se vuelve a preguntar por la exacta.
                            val puede = contexto.checkSelfPermission(Manifest.permission.ACCESS_COARSE_LOCATION) == PackageManager.PERMISSION_GRANTED
                            desdeElMenu {
                                if (puede) busca() else sitio.launch(arrayOf(Manifest.permission.ACCESS_COARSE_LOCATION, Manifest.permission.ACCESS_FINE_LOCATION))
                            }
                        },
                        // Lo mismo que «/ayuda» en Telegram.
                        Opcion("Qué sé hacer", Iconos.talia) { desdeElMenu { manda({ escribe("/ayuda") }) {} } },
                    ),
                )
            }
            negado?.let { n ->
                Aparte {
                    Text(n.texto, style = Estilo.cuerpo, color = color.ink)
                    Botones {
                        Boton("Abrir Ajustes", clase = Clase.PRINCIPAL) {
                            negado = null
                            contexto.ajustesDeLaApp()
                        }
                        Boton("Ahora no") { negado = null }
                    }
                }
            }
            if (buscando != null) {
                Ficha("Buscando dónde estás…", null, "Dejarlo", null) {
                    buscando?.cancel()
                    buscando = null
                }
            }
            if (leyendo) Ficha("Un momento…", null, null, null) {}
            aMano.listo?.let { FichaListo(it) { aMano.listo = null } }

            val grabacion = g.estado
            if (grabacion != null) {
                Grabando(grabacion, mandando, cancela = g::descarta, envia = ::mandaLaVoz)
            } else {
                Row(horizontalArrangement = Arrangement.spacedBy(Medida.s1), verticalAlignment = Alignment.Bottom) {
                    val giro by animateFloatAsState(if (menu) 45f else 0f, corto(), label = "mas")
                    BotonIcono(
                        Iconos.mas, if (menu) "Cerrar" else "Añadir una foto, un PDF o tu ubicación, o ver qué sabe hacer Talia",
                        Modifier.graphicsLayer { rotationZ = giro }, color.ink2,
                    ) { menu = !menu }
                    val pista = if (aMano.listo == null) "Escribe a Talia" else if (letraGrande) "Añade algo" else "Añade algo, si quieres"
                    Caja(texto, foco, pista, Modifier.weight(1f))
                    val hay = texto.text.isNotBlank() || aMano.listo != null
                    Redondo(if (hay) Iconos.manda else Iconos.micro, if (hay) "Enviar" else "Grabar una nota de voz", mandando) {
                        if (hay) mandaLoEscrito() else micro.launch(Manifest.permission.RECORD_AUDIO)
                    }
                }
            }
        }
    }
}

/** [alIntro]: lo que hace el «intro» del teclado. Sin él, otra línea. */
@Composable
fun Caja(
    texto: TextFieldState, foco: FocusRequester, pista: String, modifier: Modifier, nombre: String = pista,
    mayusculas: KeyboardCapitalization = KeyboardCapitalization.Sentences, alIntro: (() -> Unit)? = null,
) {
    BasicTextField(
        texto,
        modifier.focusRequester(foco).semantics { contentDescription = nombre }.onPreviewKeyEvent {
            // El de un teclado de verdad no llega como acción.
            val intro = alIntro != null && (it.key == Key.Enter || it.key == Key.NumPadEnter) && !it.isShiftPressed
            if (intro && it.type == KeyEventType.KeyDown) alIntro()
            intro
        },
        textStyle = Estilo.texto.copy(color = color.ink),
        cursorBrush = SolidColor(aspecto.accent),
        keyboardOptions = KeyboardOptions(mayusculas, imeAction = if (alIntro == null) ImeAction.Default else ImeAction.Send),
        onKeyboardAction = alIntro?.let { haz -> KeyboardActionHandler { haz() } },
        lineLimits = TextFieldLineLimits.MultiLine(maxHeightInLines = 5),
        decorator = { dentro ->
            Box(
                Modifier.defaultMinSize(minHeight = Medida.tap).background(color.card, RoundedCornerShape(24.dp))
                    .border(1.dp, color.field, RoundedCornerShape(24.dp)).padding(horizontal = Medida.s3, vertical = 11.dp),
                Alignment.CenterStart,
            ) {
                if (texto.text.isEmpty()) Text(pista, style = Estilo.texto, color = color.muted, maxLines = 1, overflow = TextOverflow.Ellipsis)
                dentro()
            }
        },
    )
}

@Composable
fun Redondo(icono: ImageVector, nombre: String, ocupado: Boolean, onClick: () -> Unit) {
    val fondo by animateColorAsState(aspecto.accent.copy(alpha = if (ocupado) .6f else 1f), corto(), label = "redondo")
    Box(
        Modifier.size(Medida.tap).clip(CircleShape).background(fondo).clickable(enabled = !ocupado, role = Role.Button, onClick = onClick)
            .semantics { contentDescription = nombre },
        Alignment.Center,
    ) { Icon(icono, null, Modifier.size(23.dp), aspecto.accentInk) }
}

@Composable
private fun Sale(si: Boolean, dentro: @Composable () -> Unit) =
    AnimatedVisibility(si, enter = fadeIn(corto()) + expandVertically(corto()), exit = fadeOut(corto(120)) + shrinkVertically(corto())) { dentro() }

private class Opcion(val nombre: String, val icono: ImageVector, val haz: () -> Unit)

@Composable
private fun Menu(opciones: List<Opcion>) {
    val enFila = if (bajo) opciones.size else if (letraGrande) 2 else 3
    Column(Modifier.padding(bottom = Medida.s2), Arrangement.spacedBy(Medida.s1)) {
        opciones.chunked(enFila).forEach { fila ->
            Row(Modifier.height(IntrinsicSize.Min), Arrangement.spacedBy(Medida.s1)) {
                fila.forEach { o ->
                    Column(
                        Modifier.weight(1f).fillMaxHeight().clip(RoundedCornerShape(Medida.r)).clickable(role = Role.Button, onClick = o.haz).padding(vertical = 10.dp),
                        Arrangement.spacedBy(6.dp), Alignment.CenterHorizontally,
                    ) {
                        Box(Modifier.size(46.dp).background(aspecto.accentSoft, CircleShape), Alignment.Center) { Icon(o.icono, null, Modifier.size(23.dp), aspecto.accent) }
                        Text(o.nombre, style = Estilo.menor, color = color.ink2, textAlign = TextAlign.Center)
                    }
                }
                repeat(enFila - fila.size) { Spacer(Modifier.weight(1f)) }
            }
        }
    }
}

@Composable
private fun Aparte(dentro: @Composable () -> Unit) {
    Column(
        Modifier.padding(bottom = Medida.s2).fillMaxWidth().background(color.warnSoft, RoundedCornerShape(Medida.r)).padding(14.dp)
            .semantics { liveRegion = LiveRegionMode.Polite },
        Arrangement.spacedBy(Medida.s1),
    ) { dentro() }
}

@Composable
private fun FichaListo(l: Listo, quita: () -> Unit) {
    val contexto = LocalContext.current
    val (que, boton) = if (l.tipo == TipoAdjunto.FOTO) "Foto" to "Quitar la foto" else (l.nombre ?: "PDF") to "Quitar el PDF"
    Ficha(que, Formatter.formatShortFileSize(contexto, l.datos.size.toLong()), boton, l, quita)
}

/** Lo que se va a mandar, o lo que se está haciendo para poder mandarlo. */
@Composable
private fun Ficha(que: String, dato: String?, boton: String?, l: Listo?, quita: () -> Unit) {
    val forma = RoundedCornerShape(Medida.r)
    Row(
        Modifier.padding(bottom = Medida.s2).fillMaxWidth().background(color.card, forma).border(1.dp, color.rule, forma)
            .padding(start = if (l == null) 15.dp else 8.dp, top = 8.dp, bottom = 8.dp, end = 4.dp),
        Arrangement.spacedBy(12.dp), Alignment.CenterVertically,
    ) {
        if (l != null) {
            Box(Modifier.size(64.dp).clip(RoundedCornerShape(Medida.rS)).background(aspecto.accentSoft), Alignment.Center) {
                val mini = l.mini
                if (mini != null) Image(mini, "La foto que vas a mandar", Modifier.size(64.dp), contentScale = ContentScale.Crop)
                else Icon(Iconos.pdf, null, Modifier.size(28.dp), aspecto.accent)
            }
        }
        Column(Modifier.weight(1f).semantics { if (l == null) liveRegion = LiveRegionMode.Polite }) {
            Text(que, style = Estilo.fila, color = color.ink, maxLines = 2, overflow = TextOverflow.Ellipsis)
            if (dato != null) Text(dato, style = Estilo.menor, color = color.muted)
        }
        if (boton != null) BotonIcono(Iconos.cierra, boton, onClick = quita)
    }
}

/** Grabando, con el tiempo a la vista; o parada, y a la espera de que se decida. */
@Composable
private fun Grabando(g: Grabacion, mandando: Boolean, cancela: () -> Unit, envia: () -> Unit) {
    val viva = g.datos == null
    // Diez minutos dictando sin tocar nada: que no se apague la pantalla, que pararía la grabación.
    val vista = LocalView.current
    val teclado = LocalFocusManager.current
    DisposableEffect(viva) {
        vista.keepScreenOn = viva
        if (viva) teclado.clearFocus()
        onDispose { vista.keepScreenOn = false }
    }
    val lleva by produceState(g.dura, g) {
        while (viva) {
            value = SystemClock.elapsedRealtime() - g.desde
            delay(200)
        }
    }
    val tiempo = "%d:%02d".format(lleva / 60_000, lleva / 1000 % 60)
    Column(Modifier.fillMaxWidth(), Arrangement.spacedBy(Medida.s2)) {
        Row(
            Modifier.fillMaxWidth().padding(horizontal = 6.dp).semantics(mergeDescendants = true) { contentDescription = if (viva) "Grabando" else "Nota de voz de $tiempo" },
            Arrangement.spacedBy(10.dp), Alignment.CenterVertically,
        ) {
            if (viva) Late() else Icon(Iconos.micro, null, Modifier.size(20.dp), color.ink2)
            Text(if (viva) "Grabando" else "Grabación parada. ¿La envías?", Modifier.weight(1f), style = Estilo.fila, color = color.ink)
            Text(tiempo, style = Estilo.texto.copy(fontFeatureSettings = "tnum"), color = if (viva) color.danger else color.muted)
        }
        Row(Modifier.fillMaxWidth(), Arrangement.spacedBy(10.dp)) {
            Boton("Cancelar", Modifier.weight(1f), onClick = cancela)
            Boton("Enviar", Modifier.weight(1f), Clase.PRINCIPAL, mandando, envia)
        }
    }
}

@Composable
private fun Late() {
    val luz by rememberInfiniteTransition(label = "graba").animateFloat(1f, .3f, infiniteRepeatable(tween(800), RepeatMode.Reverse), label = "graba")
    Box(Modifier.size(10.dp).graphicsLayer { alpha = luz }.background(color.danger, CircleShape))
}
