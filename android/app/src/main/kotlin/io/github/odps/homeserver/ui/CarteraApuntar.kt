package io.github.odps.homeserver.ui

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.selection.selectableGroup
import androidx.compose.foundation.text.input.TextFieldState
import androidx.compose.foundation.text.input.rememberTextFieldState
import androidx.compose.foundation.text.input.setTextAndPlaceCursorAtEnd
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.unit.dp
import io.github.odps.homeserver.nucleo.CarteraActivo
import io.github.odps.homeserver.nucleo.CarteraClase
import io.github.odps.homeserver.nucleo.CarteraOperacion
import io.github.odps.homeserver.nucleo.Rechazada
import io.github.odps.homeserver.nucleo.carteraApunte
import io.github.odps.homeserver.nucleo.carteraDia
import io.github.odps.homeserver.nucleo.carteraEscribe
import io.github.odps.homeserver.nucleo.carteraFalta
import io.github.odps.homeserver.nucleo.carteraLeeCantidad
import io.github.odps.homeserver.nucleo.carteraLeePrecio
import io.github.odps.homeserver.nucleo.carteraMoneda
import io.github.odps.homeserver.nucleo.carteraTodo
import java.time.LocalDate
import java.time.ZonedDateTime

/**
 * Escribir algo ya hecho en otro sitio, sobre [a], que ya se tiene. Primero qué ha sido, y solo salen sus
 * campos. [o] y [no]: lo que se quiso apuntar, y por qué no lo quiso el servidor.
 */
@Composable
fun HojaApuntarCartera(
    a: CarteraActivo, o: CarteraOperacion?, no: Rechazada?, hoy: LocalDate, ahora: ZonedDateTime, cierra: () -> Unit, apunta: (CarteraOperacion) -> Unit,
) {
    // Fuera de la hoja, que es otra ventana: así sobreviven a girar.
    val cantidad = rememberTextFieldState(carteraEscribe(o?.cantidad))
    val importe = rememberTextFieldState(carteraEscribe(o?.precio ?: o?.total))
    val comision = rememberTextFieldState(carteraEscribe(o?.comision))
    val plataforma = rememberTextFieldState(if (o != null) o.plataforma.orEmpty() else a.plataformas.singleOrNull().orEmpty())
    val nota = rememberTextFieldState(o?.nota.orEmpty())
    var clase by rememberSaveable { mutableStateOf(o?.clase ?: CarteraClase.COMPRA) }
    var enTotal by rememberSaveable { mutableStateOf(o != null && o.precio == null && o.total != null) }
    var dia by rememberSaveable { mutableStateOf(o?.dia ?: "$hoy") }
    var moneda by rememberSaveable { mutableStateOf(o?.moneda ?: a.moneda) }
    var mas by rememberSaveable { mutableStateOf(o != null) }
    var hecha by rememberSaveable { mutableStateOf(false) }
    // Se giró mientras se iba, ya apuntada: abierta otra vez, se apuntarían dos.
    val yaEstaba = remember { hecha }
    LaunchedEffect(Unit) { if (yaEstaba) cierra() }
    if (yaEstaba) return

    val compraventa = clase == CarteraClase.COMPRA || clase == CarteraClase.VENTA
    val suTotal = clase == CarteraClase.DIVIDENDO || clase == CarteraClase.COMISION
    val conUnidades = clase != CarteraClase.DIVIDENDO
    val conComision = compraventa || clase == CarteraClase.DIVIDENDO
    val leido = carteraLeePrecio("${importe.text}")
    val puesta = CarteraOperacion(
        a.id, clase, dia, moneda,
        cantidad = if (conUnidades) carteraLeeCantidad("${cantidad.text}") else null,
        precio = leido.takeIf { !suTotal && !enTotal },
        total = leido.takeIf { suTotal || enTotal },
        comision = if (conComision) carteraLeePrecio("${comision.text}") else null,
        plataforma = "${plataforma.text}".trim().ifEmpty { null },
        nota = "${nota.text}".trim().ifEmpty { null },
    )
    val malCantidad = conUnidades && puesta.cantidad == null && cantidad.malEscrito
    val malImporte = leido == null && importe.malEscrito
    val malComision = conComision && puesta.comision == null && comision.malEscrito
    val falta = if (malCantidad || malImporte || malComision) "Hay un número que no se entiende." else carteraFalta(puesta)

    // Lo que dijo el servidor, bajo su campo mientras no se toque.
    fun dijo(campo: String, igual: Boolean) = no?.motivo?.takeIf { no.campo == campo && igual }

    Hoja(if (o == null) "Apuntar en ${a.simbolo}" else "Corregir lo de ${a.simbolo}", cierra, {
        hecha = true
        apunta(puesta)
    }, falta == null && !hecha, siGuarda = "Apuntar") {
        Text("Esto es un cuaderno: escribe lo que ya has hecho en otro sitio. Aquí no se compra ni se vende nada.", style = Estilo.menor, color = color.muted)
        if (no != null && no.campo !in setOf("quantity", "price", "total", "fee")) Nota(no.motivo, mal = true)
        Elige("Qué ha sido", CarteraClase.entries.map { it to it.nombre }, clase) { clase = it }
        if (compraventa || clase == CarteraClase.RECOMPENSA) Column(verticalArrangement = Arrangement.spacedBy(Medida.s1)) {
            Unidades("Cantidad de ${a.simbolo}", cantidad, malCantidad, dijo("quantity", puesta.cantidad == o?.cantidad && clase == o?.clase))
            // Con todas sus cifras: la que se ve va redondeada.
            if (clase == CarteraClase.VENTA) a.cantidad?.let { todo -> Pildora("Todo lo que tenías", null) { cantidad.setTextAndPlaceCursorAtEnd(carteraTodo(todo)) } }
        }
        val como = when {
            clase == CarteraClase.DIVIDENDO -> "Importe bruto"
            clase == CarteraClase.COMISION -> "Importe"
            enTotal -> "Importe total"
            else -> "Precio por unidad"
        } + if (clase == CarteraClase.RECOMPENSA) " (si lo sabes)" else ""
        Column(verticalArrangement = Arrangement.spacedBy(Medida.s1)) {
            Dinero(como, importe, moneda, malImporte, dijo(if (puesta.total != null) "total" else "price", leido == (o?.precio ?: o?.total) && clase == o?.clase))
            if (!suTotal) FlowRow(Modifier.selectableGroup(), Arrangement.spacedBy(7.dp)) {
                Pildora("Por unidad", !enTotal, papel = Role.RadioButton) { enTotal = false }
                Pildora("En total", enTotal, papel = Role.RadioButton) { enTotal = true }
            }
        }
        if (clase == CarteraClase.COMISION) Unidades("O las unidades de ${a.simbolo} que se cobraron", cantidad, malCantidad, dijo("quantity", puesta.cantidad == o?.cantidad))
        if (conComision) {
            Dinero(if (compraventa) "Comisión, si la hubo" else "Retención, si la hubo", comision, moneda, malComision, dijo("fee", puesta.comision == o?.comision))
        }
        QueDia("Día", runCatching { LocalDate.parse(dia) }.getOrDefault(hoy), hoy, LocalDate.of(1990, 1, 1)..hoy, { carteraDia(it, ahora).mayuscula() }) { dia = "$it" }
        Plegable(listOfNotNull("Más datos", carteraMoneda(moneda).ifEmpty { null }, puesta.plataforma).joinToString(" · "), mas) { mas = !mas }
        if (mas) {
            val monedas = listOf(a.moneda, "EUR", moneda).filter { it.isNotEmpty() }.distinct()
            if (monedas.size > 1) Elige("Moneda de los importes", monedas.map { it to it }, moneda) { moneda = it }
            Column {
                Campo("Plataforma", plataforma, 40, "Dónde lo tienes")
                if (a.plataformas.isNotEmpty()) FlowRow(Modifier.selectableGroup(), Arrangement.spacedBy(7.dp)) {
                    a.plataformas.forEach { p -> Pildora(p, puesta.plataforma == p, papel = Role.RadioButton) { plataforma.setTextAndPlaceCursorAtEnd(p) } }
                }
            }
            Campo("Nota", nota, 300)
        }
        // Lo que se ha entendido, o lo que falta para poder apuntarlo.
        Text(
            falta ?: "Se apunta: ${carteraApunte(puesta, a.simbolo)}, ${carteraDia(LocalDate.parse(dia), ahora)}.",
            style = Estilo.cuerpo, color = color.ink2,
        )
    }
}

/** Hay algo que no es un número; «0,» de camino a «0,25» aún no lo es. */
private val TextFieldState.malEscrito get() = !text.all { it in "0,. " }

@Composable
private fun Unidades(nombre: String, texto: TextFieldState, mal: Boolean, dijo: String?) =
    Campo(nombre, texto, 24, "10 o 0,25", teclado = KeyboardType.Decimal, mal = if (mal) "Escribe una cantidad, como 10 o 0,25." else dijo)

@Composable
private fun Dinero(nombre: String, texto: TextFieldState, moneda: String, mal: Boolean, dijo: String?) = Campo(
    nombre, texto, 24, "0", teclado = KeyboardType.Decimal, mal = if (mal) "Escribe un importe, como 70.000 o 0,25." else dijo, unidad = carteraMoneda(moneda), dicho = "$nombre, en ${carteraMoneda(moneda)}",
)
