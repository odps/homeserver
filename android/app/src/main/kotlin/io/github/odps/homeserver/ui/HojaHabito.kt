package io.github.odps.homeserver.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.selection.selectableGroup
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.text.input.rememberTextFieldState
import androidx.compose.foundation.text.input.setTextAndPlaceCursorAtEnd
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.clearAndSetSemantics
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.unit.dp
import io.github.odps.homeserver.nucleo.Habito
import io.github.odps.homeserver.nucleo.HabitoDatos
import io.github.odps.homeserver.nucleo.HabitosCada
import io.github.odps.homeserver.nucleo.HabitosTipo
import java.time.LocalDate

/** «6 vasos, cada día». */
fun enUnaLinea(d: HabitoDatos) = listOfNotNull(
    d.nombre, d.objetivo?.let { listOfNotNull(numeroHabitos(it), d.unidad).joinToString(" ") }, cadaHabito(d).replaceFirstChar(Char::lowercase), d.aviso?.let { "aviso a las $it" },
).joinToString(", ")

/** Lo de un día de uno de cantidad: aquí se corrige cuando se ha tocado de más. */
@Composable
fun HojaCantidadHabito(h: Habito, cuando: String, dia: LocalDate, sobre: String, cierra: () -> Unit, cambia: () -> Unit, guarda: (Double) -> Unit) {
    val texto = rememberTextFieldState(numeroHabitos(h.cantidad(dia)))
    val n = aNumeroHabitos("${texto.text}")
    val paso = h.paso ?: 1.0
    fun suma(cuanto: Double) = texto.setTextAndPlaceCursorAtEnd(numeroHabitos(((n ?: 0.0) + cuanto).coerceIn(0.0, 999_999.0)))
    Hoja(h.nombre, cierra, { n?.let(guarda) }, n != null) {
        Text("$cuando, de ${metaHabito(h)}", style = Estilo.cuerpo, color = color.ink2)
        Row(horizontalArrangement = Arrangement.spacedBy(Medida.s2), verticalAlignment = Alignment.Bottom) {
            PasoHabitos("−", "Quitar ${numeroHabitos(paso)}") { suma(-paso) }
            Box(Modifier.weight(1f)) { Campo(h.unidad?.mayuscula() ?: "Cantidad", texto, 10, "0", teclado = KeyboardType.Decimal) }
            PasoHabitos("+", "Sumar ${numeroHabitos(paso)}") { suma(paso) }
        }
        Text(sobre, style = Estilo.menor, color = color.muted)
        Botones {
            Boton("Hecho: ${metaHabito(h)}") {
                guarda(h.meta)
                cierra()
            }
            Boton("Cambiar el hábito", onClick = cambia)
        }
    }
}

/** Un − o un + de los que se tocan varias veces seguidas. */
@Composable
fun PasoHabitos(signo: String, nombre: String, onClick: () -> Unit) = Box(
    Modifier.size(52.dp).clip(CircleShape).background(color.card).border(1.dp, color.field, CircleShape).clickable(role = Role.Button, onClick = onClick)
        .semantics { contentDescription = nombre },
    Alignment.Center,
) { Text(signo, Modifier.clearAndSetSemantics {}, style = Estilo.seccion, color = aspecto.accent) }

/** [otros]: los nombres que ya hay. [sobre]: su racha. */
@Composable
fun HojaHabito(titulo: String, de: HabitoDatos?, otros: List<String>, cierra: () -> Unit, sobre: String? = null, guarda: (HabitoDatos) -> Unit) {
    val nombre = rememberTextFieldState(de?.nombre.orEmpty())
    val emoji = rememberTextFieldState(de?.emoji.orEmpty())
    val objetivo = rememberTextFieldState(de?.objetivo?.let(::numeroHabitos).orEmpty())
    val unidad = rememberTextFieldState(de?.unidad.orEmpty())
    val aviso = rememberTextFieldState(de?.aviso.orEmpty())
    var tipo by rememberSaveable { mutableStateOf(de?.tipo ?: HabitosTipo.SI_NO) }
    var cada by rememberSaveable { mutableStateOf(de?.cada ?: HabitosCada.DIA) }
    var dias by rememberSaveable { mutableStateOf(de?.dias.orEmpty().toIntArray()) }
    var veces by rememberSaveable { mutableIntStateOf(de?.veces ?: 3) }

    val hora = aHoraHabitos("${aviso.text}")
    val malaHora = aviso.text.isNotBlank() && hora == null
    val d = HabitoDatos("${nombre.text}", "${emoji.text}", tipo, aNumeroHabitos("${objetivo.text}"), "${unidad.text}", cada, dias.toList(), veces, hora).limpio()
    val falla = fallaHabito(d, otros)
    // Lo que aún está por poner no se riñe: solo lo escrito.
    fun mal(c: CampoHabito, escrito: CharSequence) = falla?.takeIf { it.first == c && escrito.isNotEmpty() }?.second

    Hoja(titulo, cierra, { guarda(d) }, falla == null && !malaHora) {
        if (sobre != null) Text(sobre, style = Estilo.cuerpo, color = color.ink2)
        Campo("Nombre", nombre, 60, "Leer, beber agua, estirar…", mal = mal(CampoHabito.NOMBRE, nombre.text))
        Campo("Emoji", emoji, 16, "Uno, si quieres", mal = mal(CampoHabito.EMOJI, emoji.text))
        Eleccion("Cómo se marca") {
            Pildora("Hecho o no", tipo == HabitosTipo.SI_NO, papel = Role.RadioButton) { tipo = HabitosTipo.SI_NO }
            Pildora("Una cantidad", tipo == HabitosTipo.CANTIDAD, papel = Role.RadioButton) { tipo = HabitosTipo.CANTIDAD }
        }
        if (tipo == HabitosTipo.CANTIDAD) {
            Campo("Cuánto al día", objetivo, 10, "8", teclado = KeyboardType.Decimal, mal = mal(CampoHabito.OBJETIVO, objetivo.text))
            Campo("En qué se mide", unidad, 20, "vasos, min, páginas")
        }
        Eleccion("Cuándo toca") {
            Pildora("Cada día", cada == HabitosCada.DIA, papel = Role.RadioButton) { cada = HabitosCada.DIA }
            Pildora("Unos días", cada == HabitosCada.DIAS, papel = Role.RadioButton) { cada = HabitosCada.DIAS }
            Pildora("Unas veces por semana", cada == HabitosCada.SEMANA, papel = Role.RadioButton) { cada = HabitosCada.SEMANA }
        }
        if (cada == HabitosCada.DIAS) Eleccion("Qué días") {
            DiasCortosHabitos.forEachIndexed { i, letra -> Pildora(letra, i + 1 in dias) { dias = if (i + 1 in dias) dias.filter { it != i + 1 }.toIntArray() else dias + (i + 1) } }
        }
        if (falla?.first == CampoHabito.DIAS) Text(falla.second, style = Estilo.menor, color = color.ink2)
        if (cada == HabitosCada.SEMANA) Eleccion("Cuántas veces") {
            (1..6).forEach { n -> Pildora("$n", veces == n, papel = Role.RadioButton) { veces = n } }
        }
        Campo("Si no está hecho, avisar a las", aviso, 5, "21:30 (vacío, no avisa)", teclado = KeyboardType.Decimal, mal = "Una hora, como 21:30.".takeIf { malaHora })
    }
}

@Composable
private fun Eleccion(titulo: String, dentro: @Composable () -> Unit) = Column(Modifier.fillMaxWidth()) {
    Text(titulo, Modifier.semantics { heading() }, style = Estilo.boton, color = color.ink2)
    FlowRow(Modifier.selectableGroup(), Arrangement.spacedBy(5.dp)) { dentro() } // así caben los siete días
}
