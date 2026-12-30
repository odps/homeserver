package io.github.odps.homeserver.ui

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.selection.selectableGroup
import androidx.compose.foundation.text.input.rememberTextFieldState
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.unit.dp
import io.github.odps.homeserver.nucleo.CarteraActivo
import io.github.odps.homeserver.nucleo.carteraCantidad
import io.github.odps.homeserver.nucleo.carteraDeDonde
import io.github.odps.homeserver.nucleo.carteraEuros
import io.github.odps.homeserver.nucleo.carteraLeePrecio
import io.github.odps.homeserver.nucleo.carteraMoneda
import io.github.odps.homeserver.nucleo.carteraPct
import io.github.odps.homeserver.nucleo.carteraPrecio
import io.github.odps.homeserver.nucleo.carteraPrecioExacto
import java.time.ZonedDateTime

/** Lo que se sabe de un activo, y ponerle una alerta de precio. [cuando]: de qué día es lo del día. [apunta]: si se tiene. */
@Composable
fun HojaCartera(a: CarteraActivo, cuando: String, ahora: ZonedDateTime, cierra: () -> Unit, apunta: (() -> Unit)?, avisa: (porEncima: Boolean, precio: Double, cadaVez: Boolean) -> Unit) {
    // Fuera de la hoja, que es otra ventana: así sobreviven a girar.
    val escrito = rememberTextFieldState()
    var porEncima by rememberSaveable { mutableStateOf(true) }
    var cadaVez by rememberSaveable { mutableStateOf(false) }
    val precio = carteraLeePrecio("${escrito.text}")
    var puesta by remember { mutableStateOf(false) } // la hoja tarda en bajar: otro toque pondría otra
    fun pon() {
        if (precio == null || puesta) return
        puesta = true
        avisa(porEncima, precio, cadaVez)
    }
    Hoja(a.simbolo, cierra, { pon() }, precio != null && !puesta, siGuarda = "Poner la alerta") {
        Column {
            if (a.nombre.isNotEmpty() && a.nombre != a.simbolo) Text(a.nombre, Modifier.padding(bottom = Medida.s2), style = Estilo.cuerpo, color = color.ink2)
            a.cantidad?.let { CifraCartera("Tienes", carteraCantidad(it)) }
            a.vale?.let { CifraCartera("Vale", carteraEuros(it)) }
            CifraCartera("Precio", a.precio?.let { carteraPrecio(it, a.moneda) } ?: "No se sabe", pie = carteraDeDonde(a, ahora))
            a.delDiaPct?.let { CifraCartera(cuando.mayuscula(), carteraPct(it), tintaCartera(it)) }
            a.gana?.let { g -> CifraCartera("Ganancia", listOfNotNull(carteraEuros(g, signo = true), a.ganaPct?.let(::carteraPct)).joinToString(" · "), tintaCartera(g.toDouble())) }
            if (apunta != null) Boton("Apuntar una operación", Modifier.fillMaxWidth().padding(top = Medida.s2), onClick = apunta)
        }
        Column(verticalArrangement = Arrangement.spacedBy(Medida.s2)) {
            Text("Avísame si el precio pasa", Modifier.semantics { heading() }, style = Estilo.fila, color = color.ink)
            FlowRow(Modifier.selectableGroup(), Arrangement.spacedBy(7.dp)) {
                Pildora("Por encima de", porEncima, papel = Role.RadioButton) { porEncima = true }
                Pildora("Por debajo de", !porEncima, papel = Role.RadioButton) { porEncima = false }
            }
            val aMedias = escrito.text.all { it in "0,. " } // vacío, o «0,» de camino a «0,25»
            Campo(
                "Precio en ${carteraMoneda(a.moneda)}", escrito, 24, teclado = KeyboardType.Decimal,
                mal = if (precio == null && !aMedias) "Escribe un precio, como 70.000 o 0,25." else null,
            )
            Pildora("Cada vez", cadaVez, Iconos.hecho) { cadaVez = !cadaVez }
            // Lo que se ha entendido: «1.500» son mil quinientos.
            Text(
                "Te avisa ${if (cadaVez) "cada vez que" else "una vez, cuando"} ${a.simbolo} ${if (porEncima) "suba de" else "baje de"} " +
                    "${precio?.let { carteraPrecioExacto(it, a.moneda) } ?: "ese precio"}.",
                style = Estilo.menor, color = color.muted,
            )
        }
    }
}

/** Un dato y su cifra. Con la letra grande, la cifra pasa debajo. */
@Composable
fun CifraCartera(nombre: String, cifra: String, tinta: Color = color.ink, pie: String? = null) {
    Column(Modifier.fillMaxWidth().semantics(mergeDescendants = true) {}.padding(vertical = 5.dp)) {
        FlowRow(Modifier.fillMaxWidth(), Arrangement.SpaceBetween) {
            Text(nombre, Modifier.padding(end = Medida.s3), style = Estilo.cuerpo, color = color.ink2)
            Text(cifra, style = cifraCartera, color = tinta)
        }
        if (pie != null) Text(pie, style = Estilo.menor, color = color.muted)
    }
}

/** Una columna de cifras: todas igual de anchas. */
val cifraCartera = Estilo.fila.copy(fontFeatureSettings = "tnum")

/** El color acompaña al signo, que va siempre. */
@Composable
fun tintaCartera(v: Double): Color = if (v > 0) color.ok else if (v < 0) color.danger else color.ink2
