package io.github.odps.homeserver.ui

import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.text.input.rememberTextFieldState
import androidx.compose.material3.Icon
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.platform.LocalSoftwareKeyboardController
import androidx.compose.ui.semantics.LiveRegionMode
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.liveRegion
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.stateDescription
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.unit.dp
import io.github.odps.homeserver.nucleo.EntrenoCatalogo
import io.github.odps.homeserver.nucleo.EntrenoConocido
import io.github.odps.homeserver.nucleo.EntrenoHoy
import io.github.odps.homeserver.nucleo.EntrenoRutina
import io.github.odps.homeserver.nucleo.Estado
import io.github.odps.homeserver.nucleo.Fallo
import java.time.LocalDate

private const val CABEN = 60 // más no se miran: se escribe otra palabra

/** Elegir un ejercicio para [r]. Tocar uno que ya está va a él. */
@Composable
fun BuscaEntreno(e: Estado<EntrenoCatalogo>, v: EntrenoHoy, r: EntrenoRutina, hoy: LocalDate, estado: String, otraVez: () -> Unit, aLaWeb: () -> Unit, vuelve: () -> Unit, elige: (EntrenoConocido) -> Unit) {
    val texto = rememberTextFieldState()
    val foco = remember { FocusRequester() }
    val teclado = LocalSoftwareKeyboardController.current
    val indice = remember(v.rutinas, e.valor) { IndiceEntreno(conocidosEntreno(v, e.valor)) }
    val escrito = "${texto.text}"
    val salen = remember(indice, escrito) { indice.busca(escrito).take(CABEN) }
    val lista = rememberLazyListState()
    var buscado by rememberSaveable { mutableStateOf(escrito) }
    LaunchedEffect(escrito) {
        if (buscado != escrito) lista.scrollToItem(0)
        buscado = escrito
    }
    Column(Modifier.fillMaxSize().imePadding()) {
        AltoApp("Añadir ejercicio", estado, vuelve)
        Box(Modifier.padding(horizontal = Medida.s3).padding(bottom = Medida.s2)) {
            Campo(
                "Cuál", texto, 60, "Sentadilla, remo, pecho…", foco = foco,
                opciones = KeyboardOptions(imeAction = ImeAction.Search), alIntro = { teclado?.hide() },
            )
        }
        Linea()
        LazyColumn(Modifier.weight(1f).fillMaxWidth(), lista, PaddingValues(horizontal = Medida.s3)) {
            if (e.valor == null) item("falta") { SinCatalogo(e, otraVez) }
            if (escrito.isBlank() && salen.isNotEmpty()) item("ultimos") { Cabecera("Los últimos que has hecho") }
            items(salen, { it.clave }, { "ejercicio" }) { x -> UnConocido(x, r.ejercicios.any { it.clave == x.clave }, hoy) { elige(x) } }
            if (escrito.isNotBlank() && salen.isEmpty()) item("ninguno") {
                Vacio("Ninguno se llama así", modifier = Modifier.semantics { liveRegion = LiveRegionMode.Polite }, boton = "Apuntarlo en la web", onClick = aLaWeb)
            }
        }
    }
    // Quien no ha hecho nada aún solo puede escribir.
    if (salen.isEmpty() && escrito.isEmpty() && e.valor != null) SacaElTeclado(foco)
}

@Composable
private fun UnConocido(x: EntrenoConocido, esta: Boolean, hoy: LocalDate, onClick: () -> Unit) {
    Column {
        Row(
            Modifier.fillMaxWidth().clickable(onClickLabel = if (esta) "Ir a él" else "Añadirlo", role = Role.Button, onClick = onClick)
                .semantics { if (esta) stateDescription = "Ya está en la sesión" }.heightIn(min = 60.dp).padding(vertical = 8.dp),
            Arrangement.spacedBy(12.dp), Alignment.CenterVertically,
        ) {
            Column(Modifier.weight(1f), Arrangement.spacedBy(2.dp)) {
                Text(x.nombre, style = Estilo.fila, color = color.ink)
                val pie = x.ultima?.let { sinPartir("${diaEntreno(it.dia, hoy).mayuscula()} · ${conComas(it.texto)}") } ?: x.que
                if (pie.isNotEmpty()) Text(pie, style = Estilo.menor, color = color.muted)
            }
            Icon(if (esta) Iconos.hecho else Iconos.mas, null, Modifier.size(22.dp * crece), aspecto.accent)
        }
        Linea()
    }
}

/** No ha llegado nunca: qué se puede hacer mientras. */
@Composable
private fun SinCatalogo(e: Estado<EntrenoCatalogo>, otraVez: () -> Unit) {
    val fallo = e.fallo
    if (fallo == null || e.cargando) return Esperando()
    Column(Modifier.padding(top = Medida.s3), Arrangement.spacedBy(Medida.s2)) {
        Nota(
            if (fallo == Fallo.ServidorAnterior) "Tu servidor aún no manda la lista entera: aquí están los de tus rutinas."
            else "La lista entera no ha llegado. Con abrirla una vez con red, luego vale sin ella.",
        )
        if (fallo != Fallo.ServidorAnterior) Boton("Probar otra vez", onClick = otraVez)
    }
}
