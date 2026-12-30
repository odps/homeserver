package io.github.odps.homeserver.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyListScope
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.selection.selectable
import androidx.compose.foundation.selection.selectableGroup
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.Icon
import androidx.compose.material3.ModalBottomSheet
import androidx.compose.material3.Text
import androidx.compose.material3.rememberModalBottomSheetState
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import io.github.odps.homeserver.nucleo.Dossier
import io.github.odps.homeserver.nucleo.DossierEstado
import io.github.odps.homeserver.nucleo.DossierFicha
import io.github.odps.homeserver.nucleo.DossierOferta
import io.github.odps.homeserver.nucleo.DossierRequisito
import io.github.odps.homeserver.nucleo.Fallo
import java.time.Instant
import java.time.LocalDate
import kotlinx.coroutines.launch

/** Una candidatura. Mientras llega su ficha, lo que ya se sabe por la lista. */
@Composable
fun FichaDossier(id: String, dossier: Dossier, manos: ManosDossier, web: Web, cierra: () -> Unit) {
    val e = mira(dossier.fichas[id])
    AlVolverLaRed { dossier.fichas[id].refresca() }
    val inicio by dossier.inicio.estado.collectAsStateWithLifecycle()
    // Ya no está: que tampoco siga en la lista.
    LaunchedEffect(e.fallo) { if (e.fallo == Fallo.NoEsta) dossier.inicio.refresca() }
    val rechazadas by dossier.rechazadas.collectAsStateWithLifecycle()
    val f = e.valor
    val c = inicio.valor?.candidaturas?.find { it.id == id }
    val o = inicio.valor?.ofertas?.find { it.id == id }
    // Sin red pueden ser de distinto día: vale el último.
    val estado = when {
        f != null && (c == null || (e.de ?: Instant.MIN) >= (inicio.de ?: Instant.MIN)) -> f.estado
        c != null -> c.estado
        o != null -> DossierEstado.BORRADOR
        else -> null
    }
    val aqui = rememberCoroutineScope()
    val ahora = ahora()
    var cambiando by rememberSaveable { mutableStateOf(false) }
    val puesto = puestoDossier(f?.puesto ?: c?.puesto ?: o?.titulo.orEmpty(), f?.titulo ?: c?.titulo.orEmpty())
    val empresa = f?.empresa ?: c?.empresa ?: o?.empresa.orEmpty()

    Column(Modifier.fillMaxSize()) {
        AltoDossier("Volver a las candidaturas", empresa.ifBlank { "Candidatura" }, comoVaDossier(dossier), cierra)
        Linea()
        Tirable({ dossier.fichas[id].refresca() }, Modifier.weight(1f)) {
            LazyColumn(Modifier.fillMaxSize(), contentPadding = PaddingValues(horizontal = Medida.s3)) {
                item("puesto") {
                    Column(Modifier.padding(top = Medida.s3), Arrangement.spacedBy(Medida.s1)) {
                        if (f != null || c != null || o != null) Text(puesto, Modifier.semantics { heading() }, style = Estilo.portada, color = color.ink)
                        val pie = listOfNotNull(f?.sitio ?: c?.sitio, f?.modalidad, f?.sueldo).filter { it.isNotBlank() }
                        if (pie.isNotEmpty()) Text(pie.joinToString(" · "), style = Estilo.cuerpo, color = color.ink2)
                    }
                }
                item("vieja") { NotaVieja(e, ahora, Modifier.padding(top = Medida.s3)) }
                // El estado acaba de cambiar solo delante de quien lo ha tocado: que sepa por qué.
                rechazadas.find { it.cosa == id }?.let { r -> item("no apuntada") { NoApuntada(r, puesto, estado, dossier, manos) } }
                if (o != null) item("oferta") { PorQue(o, ahora.toLocalDate(), estado, manos) }
                if (estado != null) item("estado") { DondeEsta(estado, { manos.marca(id, estado, it) }) { cambiando = true } }
                when {
                    f != null -> loDemas(f, manos, web)
                    e.fallo == Fallo.NoEsta && o == null && c == null -> item("no") { Vacio("Ya no está", "Se habrá borrado o archivado en la web.", boton = "Volver", onClick = cierra) }
                    e.fallo != null && !e.cargando -> item("mal") {
                        val no = e.fallo == Fallo.NoEsta // Dossier aún no da la ficha de las que no se han validado
                        Vacio(if (no) "Lo demás, en la web" else "El resto no ha llegado", if (no) "Aquí aún no salen los documentos ni el texto de esta oferta." else e.fallo!!.texto, boton = if (no) "Abrir en la web" else "Probar otra vez") {
                            if (no) web.abre(app = "dossier") else aqui.launch { dossier.fichas[id].refresca() }
                        }
                    }
                    else -> item("espera") { Esperando() }
                }
                item("pie") { Spacer(Modifier.height(Medida.s4)) }
            }
        }
    }
    if (cambiando && estado != null) HojaEstadoDossier(estado, { cambiando = false }) { manos.marca(id, estado, it) }
}

/** Lo de arriba cuando no se vuelve al inicio, sino a la lista. */
@Composable
fun AltoDossier(vuelveA: String, titulo: String, estado: String, vuelve: () -> Unit, boton: @Composable () -> Unit = {}) {
    Row(Modifier.fillMaxWidth().heightIn(min = 64.dp).padding(horizontal = 4.dp, vertical = 8.dp), verticalAlignment = Alignment.CenterVertically) {
        BotonIcono(Iconos.vuelve, vuelveA, onClick = vuelve)
        Column(Modifier.weight(1f).padding(horizontal = 4.dp)) {
            Text(titulo, style = Estilo.titular, color = color.ink, maxLines = 2, overflow = TextOverflow.Ellipsis)
            if (estado.isNotEmpty()) Text(estado, style = Estilo.menor, color = color.muted)
        }
        boton()
    }
}

/** La nota y de dónde sale, y la web donde se envía. */
@Composable
private fun PorQue(o: DossierOferta, hoy: LocalDate, estado: String?, manos: ManosDossier) {
    Column(Modifier.padding(top = Medida.s3).fillMaxWidth().background(color.card, RoundedCornerShape(Medida.r)).padding(Medida.s3), Arrangement.spacedBy(Medida.s2)) {
        ConNotaDossier(o.nota) {
            Text(o.porque.ifBlank { if (o.nota == null) "No hay datos para ponerle nota." else "Sin más explicación." }, style = Estilo.texto, color = color.ink)
            AvisosDossier(o, hoy)
        }
        val sitio = sitioDossier(o.web)
        if (sitio != null) {
            Boton("Ir a enviarla en $sitio", Modifier.fillMaxWidth()) { manos.aSuWeb(o.id, estado ?: DossierEstado.BORRADOR, o.web) }
            Text("Se abre su web en el navegador. Allí la rellenas y la envías tú.", style = Estilo.menor, color = color.muted)
        }
    }
}

/** En qué punto está, y lo de cada día: apuntar que se ha movido. */
@Composable
private fun DondeEsta(estado: String, marca: (String) -> Unit, cambia: () -> Unit) = Column(Modifier.padding(top = Medida.s4), Arrangement.spacedBy(Medida.s2)) {
    val paso = DossierEstado.EN_MARCHA.indexOf(estado)
    if (paso >= 0) Row(Modifier.fillMaxWidth(), Arrangement.spacedBy(5.dp)) {
        DossierEstado.EN_MARCHA.indices.forEach { i -> Box(Modifier.weight(1f).height(6.dp).background(if (i <= paso) aspecto.accent else color.rule, CircleShape)) }
    }
    Text(estadoDossier(estado), Modifier.semantics { heading() }, style = Estilo.portada, color = if (paso >= 0) aspecto.accent else color.ink)
    Botones {
        if (estado == DossierEstado.BORRADOR) {
            Boton("Ya la he enviado", clase = Clase.PRINCIPAL) { marca(DossierEstado.ENVIADA) }
            Boton("La descarto") { marca(DossierEstado.DESCARTADA) }
        }
        Boton("Cambiar de estado", onClick = cambia)
    }
    Text(NADA_SE_ENVIA_DOSSIER, style = Estilo.menor, color = color.muted)
}

private fun LazyListScope.loDemas(f: DossierFicha, manos: ManosDossier, web: Web) {
    if (f.documentos.isNotEmpty()) item("pdf") {
        Column {
            Cabecera("Tus documentos")
            Botones(Modifier.padding(top = Medida.s1)) {
                listOf("resume", "letter").filter { it in f.documentos }.forEach { d -> Boton(if (d == "letter") "Ver la carta" else "Ver el currículum") { manos.abrePdf(f.id, d) } }
            }
        }
    }
    if (f.pide.isNotEmpty()) {
        item("pide") {
            Column {
                Cabecera("Lo que piden")
                Text(cubreDossier(f.pide), Modifier.padding(top = Medida.s2), style = Estilo.seccion, color = color.ink)
            }
        }
        items(f.pide, contentType = { "requisito" }) { Requisito(it) }
    }
    val sitio = sitioDossier(f.web)
    if (f.oferta.isNotBlank() || sitio != null) item("texto") {
        Column {
            Cabecera("La oferta")
            Text("Lo ha escrito la empresa. Aquí es solo texto: ningún enlace se abre.", Modifier.padding(top = Medida.s1), style = Estilo.menor, color = color.muted)
        }
    }
    // Por párrafos: son hasta 20.000 letras. Y sin buscar enlaces ni formato, que el texto es de otro.
    items(f.oferta.split(Regex("\\n\\s*\\n")).filter { it.isNotBlank() }, contentType = { "parrafo" }) {
        Text(it.trim(), Modifier.padding(top = Medida.s2), style = Estilo.texto, color = color.ink2)
    }
    if (sitio != null) item("web") { Boton("Verla en $sitio", Modifier.padding(top = Medida.s3)) { web.fuera(f.web) } }
}

@Composable
private fun Requisito(r: DossierRequisito) = Row(Modifier.fillMaxWidth().padding(top = Medida.s2).semantics(mergeDescendants = true) {}, Arrangement.spacedBy(12.dp)) {
    val lado = Modifier.padding(top = 1.dp).size(20.dp * crece)
    when (r.resultado) {
        "covered" -> Icon(Iconos.hecho, null, lado, color.ok)
        "gap" -> Icon(Iconos.cierra, null, lado, color.muted)
        else -> Box(lado, Alignment.Center) { Box(Modifier.size(9.dp).background(color.warn, CircleShape)) }
    }
    Column(Modifier.weight(1f)) {
        Text(r.texto, style = Estilo.texto, color = color.ink)
        Text(requisitoDossier(r), style = Estilo.menor, color = color.muted)
    }
}

/** Los nueve. Con tocar uno basta: después hay un rato para deshacerlo. */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
private fun HojaEstadoDossier(actual: String, cierra: () -> Unit, elige: (String) -> Unit) {
    val hoja = rememberModalBottomSheetState(skipPartiallyExpanded = true)
    val ambito = rememberCoroutineScope()
    ModalBottomSheet(cierra, sheetState = hoja, containerColor = color.card, contentColor = color.ink) {
        Column(Modifier.verticalScroll(rememberScrollState()).padding(horizontal = Medida.s3).padding(bottom = Medida.s3)) {
            Text("¿Cómo va?", Modifier.semantics { heading() }, style = Estilo.seccion, color = color.ink)
            Text(
                NADA_SE_ENVIA_DOSSIER + if (actual == DossierEstado.BORRADOR) " Al dejar de ser un borrador, Dossier guarda tu currículum como está y apunta la fecha; volver atrás no lo quita." else "",
                Modifier.padding(vertical = Medida.s2), style = Estilo.menor, color = color.muted,
            )
            Column(Modifier.selectableGroup()) {
                DossierEstado.TODOS.forEach { x ->
                    val si = x == actual
                    Row(
                        Modifier.fillMaxWidth().clip(RoundedCornerShape(Medida.rS)).background(if (si) aspecto.accentSoft else color.card)
                            .selectable(si, role = Role.RadioButton) {
                                elige(x)
                                ambito.launch { hoja.hide() }.invokeOnCompletion { cierra() }
                            }.heightIn(min = 52.dp).padding(horizontal = 12.dp, vertical = 8.dp),
                        Arrangement.spacedBy(12.dp), Alignment.CenterVertically,
                    ) {
                        Text(if (x == DossierEstado.ENVIADA) "Ya la he enviado" else estadoDossier(x), Modifier.weight(1f), style = Estilo.fila, color = if (si) aspecto.accent else color.ink)
                        if (si) Icon(Iconos.hecho, null, Modifier.size(20.dp * crece), aspecto.accent)
                    }
                }
            }
        }
    }
}
