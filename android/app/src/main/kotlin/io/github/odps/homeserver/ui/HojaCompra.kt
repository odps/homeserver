package io.github.odps.homeserver.ui

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.selection.selectableGroup
import androidx.compose.foundation.text.input.TextFieldLineLimits
import androidx.compose.foundation.text.input.rememberTextFieldState
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.unit.dp
import io.github.odps.homeserver.nucleo.Cosa
import io.github.odps.homeserver.nucleo.PorMandar
import io.github.odps.homeserver.nucleo.SeccionCompra

/** Cómo ha quedado una cosa en su hoja. */
class Cambio(val nombre: String, val cantidad: String, val nota: String, val seccion: String)

@Composable
fun HojaCosa(c: Cosa, secciones: List<SeccionCompra>, cierra: () -> Unit, guarda: (Cambio) -> Unit, quita: () -> Unit) {
    // Fuera de la hoja, que es otra ventana: así sobreviven a girar.
    val nombre = rememberTextFieldState(c.nombre)
    val cantidad = rememberTextFieldState(c.cantidad.orEmpty())
    val nota = rememberTextFieldState(c.nota.orEmpty())
    var seccion by rememberSaveable { mutableStateOf(c.seccion) }
    Hoja("Cambiar", cierra, { guarda(Cambio("${nombre.text}", "${cantidad.text}", "${nota.text}", seccion)) }, nombre.text.isNotBlank(), quita, "Quitar de la lista") {
        Campo("Nombre", nombre, 80)
        Campo("Cantidad", cantidad, 30, "2 l, 1 kg, x6")
        Campo("Nota", nota, 200, "Marca, tamaño…")
        Column {
            Text("Sección", Modifier.semantics { heading() }, style = Estilo.boton, color = color.ink2)
            FlowRow(Modifier.selectableGroup(), Arrangement.spacedBy(7.dp)) {
                secciones.forEach { s -> Pildora(s.nombre, s.clave == seccion, papel = Role.RadioButton) { seccion = s.clave } }
            }
        }
    }
}

/** Lo que aún no ha separado el servidor es solo un texto. */
@Composable
fun HojaPorMandar(p: PorMandar, cierra: () -> Unit, guarda: (String) -> Unit, quita: () -> Unit) {
    val texto = rememberTextFieldState(p.texto)
    Hoja("Cambiar", cierra, { guarda("${texto.text}") }, texto.text.isNotBlank(), quita, "Quitar de la lista") {
        Campo("Qué hay que comprar", texto, null, lineas = TextFieldLineLimits.MultiLine(maxHeightInLines = 8))
    }
}
