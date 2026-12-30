package io.github.odps.homeserver.ui

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.selection.selectableGroup
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.DatePicker
import androidx.compose.material3.DatePickerDialog
import androidx.compose.material3.DisplayMode
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.SelectableDates
import androidx.compose.material3.Text
import androidx.compose.material3.rememberDatePickerState
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.stateDescription
import androidx.compose.ui.unit.dp
import java.time.LocalDate

private const val UN_DIA = 24 * 3600_000L // el calendario los cuenta en UTC

private fun deMs(ms: Long) = LocalDate.ofEpochDay(Math.floorDiv(ms, UN_DIA))

/** Elegir un día de los que valen. [no]: lo que dice el otro botón si, además de cerrar, hace [alNo]. */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun Calendario(
    dia: LocalDate, cierra: () -> Unit, vale: ClosedRange<LocalDate> = LocalDate.of(1900, 1, 1)..LocalDate.of(2100, 12, 31),
    no: String = "Cancelar", alNo: () -> Unit = {}, elige: (LocalDate) -> Unit,
) {
    val estado = rememberDatePickerState(
        // Uno de fuera (el reloj del móvil va por detrás en Nochevieja) lo haría fallar.
        dia.coerceIn(vale.start, vale.endInclusive).toEpochDay() * UN_DIA, yearRange = vale.start.year..vale.endInclusive.year,
        // Con la letra muy grande el calendario no cabe: se escribe.
        initialDisplayMode = if (letraGrande) DisplayMode.Input else DisplayMode.Picker,
        selectableDates = remember(vale) {
            object : SelectableDates {
                override fun isSelectableDate(utcTimeMillis: Long) = deMs(utcTimeMillis) in vale
            }
        },
    )
    val elegido = estado.selectedDateMillis
    DatePickerDialog(
        onDismissRequest = cierra,
        confirmButton = {
            Boton("Elegir", Modifier.padding(end = Medida.s2, bottom = Medida.s2), Clase.PRINCIPAL, ocupado = elegido == null) {
                elegido?.let { elige(deMs(it)) }
                cierra()
            }
        },
        dismissButton = {
            Boton(no, Modifier.padding(bottom = Medida.s2)) {
                alNo()
                cierra()
            }
        },
    ) { DatePicker(estado, Modifier.verticalScroll(rememberScrollState()), title = null, headline = null, showModeToggle = false) }
}

/** Un día a un toque: los de [cerca] o, con el calendario, otro. [dicho]: cómo se escribe ese otro. */
@Composable
fun QueDia(
    titulo: String, dia: LocalDate, hoy: LocalDate, vale: ClosedRange<LocalDate>, dicho: (LocalDate) -> String,
    cerca: List<LocalDate> = listOf(hoy, hoy.minusDays(1)), elige: (LocalDate) -> Unit,
) {
    var otro by rememberSaveable { mutableStateOf(false) }
    Column {
        Text(titulo, style = Estilo.boton, color = color.ink2)
        FlowRow(Modifier.selectableGroup(), Arrangement.spacedBy(7.dp)) {
            cerca.forEach { d -> Pildora(diaCercano(d, hoy), d == dia, papel = Role.RadioButton) { elige(d) } }
            if (dia in cerca) Pildora("Otro día", null) { otro = true }
            else Box(Modifier.semantics { stateDescription = "Toca para cambiarlo" }) { Pildora(dicho(dia), true, papel = Role.Button) { otro = true } }
        }
    }
    if (otro) Calendario(dia, { otro = false }, vale, elige = elige)
}
