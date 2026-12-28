package io.github.odps.homeserver.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Icon
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.produceState
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import io.github.odps.homeserver.BuildConfig
import io.github.odps.homeserver.Union
import io.github.odps.homeserver.aplicacion
import io.github.odps.homeserver.nucleo.Homeserver
import io.github.odps.homeserver.nucleo.Novedad
import kotlinx.coroutines.launch

@Composable
fun PantallaYo(nucleo: Homeserver, union: Union) {
    // Al desvincular se queda un momento lo de antes, mientras se va la pantalla.
    val vinculo by nucleo.vinculo.collectAsStateWithLifecycle()
    val pendientes by nucleo.pendientes.collectAsStateWithLifecycle()
    val novedad by produceState<Novedad?>(null) { value = nucleo.novedad() }
    val web = web(nucleo)
    val ambito = LocalContext.current.aplicacion.ambito
    var pregunta by rememberSaveable { mutableStateOf(false) }
    var quitando by rememberSaveable { mutableStateOf(false) }

    Column(Modifier.fillMaxSize().verticalScroll(rememberScrollState()).padding(horizontal = Medida.s3)) {
        Titulo(vinculo?.nombre?.ifBlank { null } ?: "Tu cuenta", Modifier.padding(top = Medida.s4, bottom = Medida.s3), "Tu cuenta")
        novedad?.let { Nueva(it) { web.abre(ruta = "/descargas/") } }
        Linea(tinta = color.rule)
        Fila("Servidor", vinculo?.servidor?.removePrefix("https://").orEmpty())
        Fila("Usuario", vinculo?.usuario.orEmpty())
        Fila("Mi cuenta", "Contraseña, código, sesiones y móviles", { web.abre(ruta = "/_cuenta") })
        Fila("Versión", BuildConfig.VERSION_NAME)
        if (pendientes > 0) {
            Fila("Por enviar", if (pendientes == 1) "1 cambio, en cuanto haya conexión" else "$pendientes cambios, en cuanto haya conexión")
        }
        Spacer(Modifier.height(Medida.s4))
        Boton(if (quitando) "Desvinculando…" else "Desvincular este móvil", clase = Clase.PELIGRO, ocupado = quitando) { pregunta = true }
        Text(
            "Las notificaciones te siguen llegando por el navegador, no por esta app.",
            Modifier.padding(vertical = Medida.s4), style = Estilo.menor, color = color.muted,
        )
    }

    if (pregunta) {
        AlertDialog(
            onDismissRequest = { pregunta = false },
            title = { Text("¿Desvincular este móvil?") },
            text = {
                Text(
                    "Se borra de aquí todo lo tuyo; en tu servidor no se toca nada. Para volver, tendrás que unirlo otra vez." +
                        if (pendientes > 0) " Lo que está por enviar se pierde." else "",
                )
            },
            confirmButton = {
                Boton("Desvincular", clase = Clase.PELIGRO) {
                    pregunta = false
                    quitando = true
                    ambito.launch { union.desvincula() }
                }
            },
            dismissButton = { Boton("Cancelar") { pregunta = false } },
            shape = RoundedCornerShape(Medida.rL), containerColor = color.card, titleContentColor = color.ink, textContentColor = color.ink2,
        )
    }
}

@Composable
private fun Nueva(n: Novedad, onClick: () -> Unit) {
    val forma = RoundedCornerShape(Medida.rL)
    Column(
        Modifier.padding(bottom = Medida.s4).fillMaxWidth().background(aspecto.accentSoft, forma).padding(18.dp),
        Arrangement.spacedBy(Medida.s2),
    ) {
        Text("Hay una versión nueva", style = Estilo.seccion.copy(fontSize = Letra.value), color = color.ink)
        n.cambios.take(5).forEach { Text("– $it", style = Estilo.cuerpo, color = color.ink2) }
        Boton("Descargar", Modifier.padding(top = Medida.s1), Clase.PRINCIPAL, onClick = onClick)
    }
}

@Composable
private fun Fila(titulo: String, detalle: String, onClick: (() -> Unit)? = null) {
    Row(
        Modifier.fillMaxWidth().then(if (onClick != null) Modifier.clickable(role = Role.Button, onClickLabel = "Abrir en el navegador", onClick = onClick) else Modifier.semantics(mergeDescendants = true) {})
            .heightIn(min = 64.dp).padding(vertical = 11.dp),
        Arrangement.spacedBy(12.dp), Alignment.CenterVertically,
    ) {
        Column(Modifier.weight(1f), Arrangement.spacedBy(1.dp)) {
            Text(titulo, style = Estilo.fila.copy(fontWeight = FontWeight.Bold), color = color.ink)
            Text(detalle, style = Estilo.cuerpo, color = color.muted)
        }
        if (onClick != null) Icon(Iconos.sigue, null, Modifier.size(18.dp), aspecto.accent)
    }
    Linea()
}
