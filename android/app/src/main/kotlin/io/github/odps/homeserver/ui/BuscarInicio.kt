package io.github.odps.homeserver.ui

import androidx.activity.compose.BackHandler
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.text.input.rememberTextFieldState
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.produceState
import androidx.compose.runtime.remember
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.platform.LocalSoftwareKeyboardController
import androidx.compose.ui.semantics.LiveRegionMode
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.liveRegion
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import io.github.odps.homeserver.nucleo.DONDE_SE_BUSCA
import io.github.odps.homeserver.nucleo.Hallazgo
import io.github.odps.homeserver.nucleo.Homeserver
import io.github.odps.homeserver.nucleo.busca
import io.github.odps.homeserver.nucleo.paraBuscar
import java.time.LocalDate
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext

private const val DE_CADA_UNA = 8

/** Buscar en lo guardado en este móvil, sin red. [abre]: su app, su noticia o la bandeja. */
@Composable
fun BuscarInicio(nucleo: Homeserver, cierra: () -> Unit, abre: (Hallazgo) -> Unit) {
    val texto = rememberTextFieldState()
    val foco = remember { FocusRequester() }
    val teclado = LocalSoftwareKeyboardController.current
    val todo by produceState<List<Hallazgo>?>(null) { value = withContext(Dispatchers.Default) { nucleo.paraBuscar() } }
    val escrito = texto.text.toString().trim()
    val sale by produceState(emptyList<Pair<String, List<Hallazgo>>>(), todo, escrito) {
        value = withContext(Dispatchers.Default) {
            val hay = todo.orEmpty().busca(escrito).groupBy { it.app }
            DONDE_SE_BUSCA.mapNotNull { app -> hay[app]?.let { app to it } }
        }
    }
    val hoy = ahora().toLocalDate()
    BackHandler(onBack = cierra)
    SacaElTeclado(foco)

    Column(Modifier.fillMaxSize().imePadding()) {
        Row(Modifier.fillMaxWidth().padding(start = 4.dp, end = Medida.s3, top = Medida.s2, bottom = Medida.s2), verticalAlignment = Alignment.Bottom) {
            BotonIcono(Iconos.vuelve, "Dejar de buscar", Modifier.padding(bottom = 2.dp), onClick = cierra)
            Column(Modifier.weight(1f)) {
                Campo(
                    "Buscar en este móvil", texto, 100, foco = foco,
                    opciones = KeyboardOptions(autoCorrectEnabled = false, imeAction = ImeAction.Search), alIntro = { teclado?.hide() },
                )
            }
        }
        LazyColumn(Modifier.weight(1f), contentPadding = PaddingValues(start = Medida.s3, end = Medida.s3, bottom = Medida.s4)) {
            if (sale.isEmpty()) item {
                // Con una letra saldría casi todo.
                val nada = todo != null && escrito.length > 1
                Text(
                    (if (nada) "No hay nada con «$escrito». " else "") +
                        "Se busca en lo que ya se ha bajado a este móvil, también sin conexión. Lo de Papeles, Cartera, Gastos y Dossier no sale aquí: búscalo en su app.",
                    Modifier.padding(top = Medida.s2).semantics { liveRegion = LiveRegionMode.Polite }, style = Estilo.cuerpo, color = color.muted,
                )
            }
            sale.forEach { (app, hay) ->
                item(app) { Cabecera(nombreDe(app), cuantas = hay.size, de = if (hay.size == 1) "resultado" else "resultados") }
                items(hay.take(DE_CADA_UNA)) { h -> Resultado(h, hoy) { abre(h) } }
                if (hay.size > DE_CADA_UNA) item { Text("Y ${hay.size - DE_CADA_UNA} más. Escribe otra palabra para afinar.", Modifier.padding(vertical = 10.dp), style = Estilo.menor, color = color.muted) }
            }
        }
    }
}

internal fun nombreDe(app: String) = if (app == "asistente") "Talia" else AppsNativas[app]?.titulo ?: app.mayuscula()

@Composable
private fun Resultado(h: Hallazgo, hoy: LocalDate, onClick: () -> Unit) {
    Column(
        Modifier.fillMaxWidth().clickable(onClickLabel = if (h.enlace != null) "Leer" else "Abrir ${nombreDe(h.app)}", role = Role.Button, onClick = onClick)
            .heightIn(min = 56.dp).padding(vertical = 9.dp),
        Arrangement.Center,
    ) {
        Text(h.titulo, style = Estilo.fila, color = color.ink, maxLines = 3, overflow = TextOverflow.Ellipsis)
        val dia = h.dia?.let { d -> runCatching { diaCercano(LocalDate.parse(d), hoy) }.getOrNull() }
        val pie = listOfNotNull(dia, h.detalle.ifEmpty { null }).joinToString(" · ")
        if (pie.isNotEmpty()) Text(pie, style = Estilo.menor, color = color.muted, maxLines = 2, overflow = TextOverflow.Ellipsis)
    }
    Linea()
}
