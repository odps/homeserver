package io.github.odps.homeserver.ui

import androidx.activity.compose.BackHandler
import androidx.compose.animation.AnimatedContent
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.togetherWith
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.safeDrawingPadding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.text.KeyboardActions
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.focus.onFocusChanged
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.semantics.LiveRegionMode
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.liveRegion
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.input.KeyboardCapitalization
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.unit.dp
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import io.github.odps.homeserver.Paso
import io.github.odps.homeserver.Union
import io.github.odps.homeserver.abre
import kotlinx.coroutines.launch

/** La primera vez: con qué servidor, y a la vista antes de conectar con nada. */
@Composable
fun Bienvenida(union: Union) {
    val paso by union.paso.collectAsStateWithLifecycle()
    val error by union.error.collectAsStateWithLifecycle()
    val contexto = LocalContext.current
    val ambito = rememberCoroutineScope()
    fun empieza(servidor: String) {
        ambito.launch { union.empieza(servidor)?.let { contexto.abre(it) } }
    }
    BackHandler(paso is Paso.Confirmar || paso is Paso.EnNavegador, union::otraDireccion)
    Column(
        Modifier.fillMaxSize().safeDrawingPadding().imePadding().verticalScroll(rememberScrollState()).padding(horizontal = 24.dp),
    ) {
        Spacer(Modifier.height(if (letraGrande) Medida.s4 else 72.dp))
        IconoApp(SERVIDOR, "", 64.dp)
        Spacer(Modifier.height(Medida.s4))
        AnimatedContent(paso, transitionSpec = { fadeIn(corto()) togetherWith fadeOut(corto(120)) }, label = "paso") { p ->
            Column(verticalArrangement = Arrangement.spacedBy(Medida.s3)) {
                when (p) {
                    Paso.Direccion -> Direccion(union.escrita, error, union::propone)
                    is Paso.Confirmar -> {
                        Titulo("¿Es este tu servidor?")
                        Text(p.servidor, Modifier.padding(vertical = Medida.s1), style = Estilo.seccion.copy(fontFamily = FontFamily.Monospace, fontSize = Letra.value), color = aspecto.accent)
                        Text("Se abrirá en el navegador para que entres con tu cuenta y digas que sí.", style = Estilo.texto, color = color.ink2)
                        error?.let { Nota(it, mal = true) }
                        Boton("Unir este móvil", Modifier.fillMaxWidth(), Clase.PRINCIPAL) { empieza(p.servidor) }
                        Boton("Otra dirección", Modifier.fillMaxWidth(), onClick = union::otraDireccion)
                    }
                    is Paso.EnNavegador -> {
                        Titulo("Sigue en el navegador")
                        Text("Entra con tu cuenta y toca «Unir». Al terminar, vuelves aquí.", style = Estilo.texto, color = color.ink2)
                        Boton("Abrir otra vez", Modifier.fillMaxWidth(), Clase.PRINCIPAL) { empieza(p.servidor) }
                        Boton("Otra dirección", Modifier.fillMaxWidth(), onClick = union::otraDireccion)
                    }
                    Paso.Uniendo -> {
                        Titulo("Uniendo este móvil…", Modifier.semantics { liveRegion = LiveRegionMode.Polite })
                        Text("Es un momento.", style = Estilo.texto, color = color.ink2)
                    }
                }
            }
        }
        Spacer(Modifier.height(Medida.s4))
    }
}

@Composable
private fun Direccion(escrita: String, error: String?, propone: (String) -> Unit) {
    var texto by rememberSaveable { mutableStateOf(escrita) }
    Titulo("Tu servidor, a mano")
    Text("Tus noticias, tus avisos y tus apps, desde tu propio servidor.", style = Estilo.texto, color = color.ink2)
    error?.let { Nota(it, mal = true) }
    Spacer(Modifier.height(Medida.s1))
    Etiqueta("Para empezar")
    Text("Abre en este móvil la página de descargas de tu servidor y toca «Abrir la app».", style = Estilo.texto, color = color.ink)
    Linea(Modifier.padding(vertical = Medida.s1), color.rule)
    Text("O escribe su dirección", style = Estilo.boton, color = color.ink2)
    Campo(texto, { texto = it }, "Dirección de tu servidor", "nombre.ejemplo.net") { propone(texto) }
    Boton("Seguir", Modifier.fillMaxWidth(), Clase.PRINCIPAL) { propone(texto) }
}

@Composable
private fun Campo(texto: String, cambia: (String) -> Unit, nombre: String, ejemplo: String, sigue: () -> Unit) {
    var dentro by remember { mutableStateOf(false) }
    val forma = RoundedCornerShape(Medida.rS)
    BasicTextField(
        texto, cambia,
        Modifier.fillMaxWidth().onFocusChanged { dentro = it.isFocused }.semantics { contentDescription = nombre },
        singleLine = true, textStyle = Estilo.texto.copy(color = color.ink), cursorBrush = SolidColor(aspecto.accent),
        keyboardOptions = KeyboardOptions(KeyboardCapitalization.None, autoCorrectEnabled = false, KeyboardType.Uri, ImeAction.Go),
        keyboardActions = KeyboardActions(onGo = { sigue() }),
    ) { campo ->
        Row(
            Modifier.heightIn(min = 52.dp).background(color.card, forma)
                .border(if (dentro) 2.dp else 1.dp, if (dentro) aspecto.accent else color.field, forma).padding(horizontal = 14.dp, vertical = 12.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Box {
                if (texto.isEmpty()) Text(ejemplo, style = Estilo.texto, color = color.muted)
                campo()
            }
        }
    }
}
