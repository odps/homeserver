package io.github.odps.homeserver.ui

import androidx.compose.foundation.focusGroup
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.selection.selectableGroup
import androidx.compose.foundation.text.input.rememberTextFieldState
import androidx.compose.material3.DatePicker
import androidx.compose.material3.DatePickerDialog
import androidx.compose.material3.DisplayMode
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.SelectableDates
import androidx.compose.material3.Text
import androidx.compose.material3.rememberDatePickerState
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableLongStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.produceState
import androidx.compose.runtime.remember
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.focus.focusRequester
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.unit.dp
import io.github.odps.homeserver.nucleo.CasaContador
import io.github.odps.homeserver.nucleo.CasaLectura
import io.github.odps.homeserver.nucleo.CasaTarea
import java.time.LocalDate
import kotlinx.coroutines.delay

private const val UN_DIA = 24 * 3600_000L
private val EL_PRIMERO = LocalDate.of(1990, 1, 1) // antes, el servidor lo acerca a este

/** La tarea entera, con su nota, y el día en que se hizo si no ha sido hoy. */
@Composable
fun HojaCasaTarea(t: CasaTarea, hoy: LocalDate, cierra: () -> Unit, hecha: (LocalDate) -> Unit) {
    var dia by rememberSaveable { mutableLongStateOf(hoy.toEpochDay()) }
    val cual = LocalDate.ofEpochDay(dia)
    Hoja(t.nombre, cierra, { hecha(cual) }, true, siGuarda = if (cual == hoy) "Hecho hoy" else "Hecho ${casaDia(cual, hoy)}") {
        Column(verticalArrangement = Arrangement.spacedBy(Medida.s1)) {
            Text(listOf(casaPlazo(t, hoy), casaCada(t)).filter { it.isNotEmpty() }.joinToString(" · "), style = Estilo.cuerpo, color = color.ink2)
            t.ultima?.let { Text("La última vez, ${casaDia(it, hoy)}", style = Estilo.menor, color = color.muted) }
        }
        t.nota?.let { Text(it, style = Estilo.texto, color = color.ink) }
        QueDia("Cuándo se ha hecho", cual, hoy, EL_PRIMERO) { dia = it.toEpochDay() }
    }
}

/** [era]: la que el servidor no ha querido, para corregirla. */
@Composable
fun HojaCasaLectura(c: CasaContador, era: CasaLectura?, hoy: LocalDate, cierra: () -> Unit, apunta: (LocalDate, Double) -> Unit) {
    val texto = rememberTextFieldState(era?.let { casaEscrito(it.valor) }.orEmpty())
    var dia by rememberSaveable { mutableLongStateOf((era?.dia ?: hoy).toEpochDay()) }
    val cual = LocalDate.ofEpochDay(dia)
    val valor = casaValor("${texto.text}")
    val baja = valor != null && c.baja(cual, valor)
    // Mientras se teclea siempre marca menos: se pregunta al parar.
    val pregunta by produceState(false, baja, "${texto.text}") {
        value = false
        if (baja) {
            delay(800)
            value = true
        }
    }
    Hoja(
        "Contador ${deCasa(c.id)}", cierra, { if (valor != null) apunta(cual, valor) }, valor != null,
        siGuarda = if (baja) "Sí, es nuevo: apuntar" else "Apuntar",
    ) {
        c.ultima?.let { Text("La última vez marcaba ${casaCifra(it.valor)} ${c.unidad}, ${casaDia(it.dia, hoy)}.", style = Estilo.cuerpo, color = color.ink2) }
        Column(verticalArrangement = Arrangement.spacedBy(Medida.s1)) {
            val foco = remember { FocusRequester() }
            SacaElTeclado(foco)
            Box(Modifier.focusRequester(foco).focusGroup()) {
                Campo(
                    "Lo que marca, en ${if (c.unidad == "m³") "metros cúbicos" else c.unidad}", texto, 16, c.ultima?.let { casaEscrito(it.valor) }.orEmpty(), teclado = KeyboardType.Decimal,
                    mal = if (valor == null && texto.text.isNotBlank()) "Escribe solo el número, con coma si tiene decimales." else null,
                )
            }
            // Un punto puede ser de miles o de decimales: que se vea cómo se ha entendido.
            if (valor != null && '.' in texto.text) Text("Se apunta ${casaCifra(valor)} ${c.unidad}", style = Estilo.menor, color = color.muted)
        }
        if (baja && pregunta) Nota("Marca menos que la última vez. ¿Es un contador nuevo?")
        QueDia("Cuándo lo has leído", cual, hoy, hoy.minusYears(5)) { dia = it.toEpochDay() }
    }
}

private fun deCasa(id: String) = when (id) {
    "electricity" -> "de la luz"
    "water" -> "del agua"
    "gas" -> "del gas"
    else -> id
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
private fun QueDia(titulo: String, dia: LocalDate, hoy: LocalDate, primero: LocalDate, elige: (LocalDate) -> Unit) {
    var otro by rememberSaveable { mutableStateOf(false) }
    val ayer = hoy.minusDays(1)
    Column {
        Text(titulo, Modifier.semantics { heading() }, style = Estilo.boton, color = color.ink2)
        FlowRow(Modifier.selectableGroup(), Arrangement.spacedBy(7.dp)) {
            Pildora("Hoy", dia == hoy, papel = Role.RadioButton) { elige(hoy) }
            Pildora("Ayer", dia == ayer, papel = Role.RadioButton) { elige(ayer) }
            val suyo = dia != hoy && dia != ayer
            Pildora(if (suyo) casaDia(dia, hoy).mayuscula() else "Otro día…", suyo, papel = Role.RadioButton) { otro = true }
        }
    }
    if (!otro) return
    val estado = rememberDatePickerState(
        dia.toEpochDay() * UN_DIA, yearRange = primero.year..hoy.year,
        // Con la letra muy grande el calendario no cabe: se escribe.
        initialDisplayMode = if (letraGrande) DisplayMode.Input else DisplayMode.Picker,
        selectableDates = object : SelectableDates {
            override fun isSelectableDate(utcTimeMillis: Long) = utcTimeMillis / UN_DIA in primero.toEpochDay()..hoy.toEpochDay()
        },
    )
    val elegido = estado.selectedDateMillis
    DatePickerDialog(
        { otro = false },
        confirmButton = {
            Boton("Elegir", Modifier.padding(end = Medida.s2, bottom = Medida.s2), Clase.PRINCIPAL, ocupado = elegido == null) {
                if (elegido != null) elige(LocalDate.ofEpochDay(elegido / UN_DIA))
                otro = false
            }
        },
        dismissButton = { Boton("Cancelar", Modifier.padding(bottom = Medida.s2)) { otro = false } },
    ) { DatePicker(estado) }
}
