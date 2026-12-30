package io.github.odps.homeserver.ui

import androidx.compose.foundation.focusGroup
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.text.input.rememberTextFieldState
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableLongStateOf
import androidx.compose.runtime.produceState
import androidx.compose.runtime.remember
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.focus.focusRequester
import androidx.compose.ui.text.input.KeyboardType
import io.github.odps.homeserver.nucleo.CasaContador
import io.github.odps.homeserver.nucleo.CasaLectura
import io.github.odps.homeserver.nucleo.CasaTarea
import java.time.LocalDate
import kotlinx.coroutines.delay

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
        QueDia("Cuándo se ha hecho", cual, hoy, EL_PRIMERO..hoy, { casaDia(it, hoy).mayuscula() }) { dia = it.toEpochDay() }
    }
}

/** [era]: la que el servidor no ha querido, para corregirla; [hay]: la que tenía él. [apunta] dice también la que se pierde, si se ha visto. */
@Composable
fun HojaCasaLectura(c: CasaContador, era: CasaLectura?, hay: CasaLectura?, hoy: LocalDate, cierra: () -> Unit, apunta: (LocalDate, Double, Double?) -> Unit) {
    val texto = rememberTextFieldState(era?.let { casaEscrito(it.valor) }.orEmpty())
    var dia by rememberSaveable { mutableLongStateOf((era?.dia ?: hoy).toEpochDay()) }
    val cual = LocalDate.ofEpochDay(dia)
    val valor = casaValor("${texto.text}")
    val otra = hay?.takeIf { it.dia == cual } ?: c.deEseDia(cual)
    val pisa = valor != null && otra != null && otra.valor != valor
    val vecina = valor?.let { c.noCuadra(cual, it) }
    // Mientras se teclea siempre marca menos: se pregunta al parar.
    val pregunta by produceState(false, vecina, "${texto.text}") {
        value = false
        if (vecina != null) {
            delay(800)
            value = true
        }
    }
    Hoja(
        "Contador ${deCasa(c.id)}", cierra, { if (valor != null) apunta(cual, valor, otra?.valor) }, valor != null,
        siGuarda = when {
            pisa -> "Sustituir ${casaCifra(otra.valor)} por ${casaCifra(valor)}"
            vecina != null -> "Sí, está bien: apuntar"
            else -> "Apuntar"
        },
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
        if (otra != null) Nota("Ya hay una lectura de${casaDe(cual, hoy)}: ${casaCifra(otra.valor)} ${c.unidad}." + if (pisa) " Si la cambias, se pierde." else "")
        if (vecina != null && pregunta) Nota(
            if (vecina.dia < cual) "Marca menos que ${casaDia(vecina.dia, hoy)}. ¿Es un contador nuevo?"
            else "Marca más que ${casaDia(vecina.dia, hoy)}, que es después. ¿Es ese el día?",
        )
        QueDia("Cuándo lo has leído", cual, hoy, hoy.minusYears(5)..hoy, { casaDia(it, hoy).mayuscula() }) { dia = it.toEpochDay() }
    }
}

private fun deCasa(id: String) = when (id) {
    "electricity" -> "de la luz"
    "water" -> "del agua"
    "gas" -> "del gas"
    else -> id
}
