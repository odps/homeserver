package io.github.odps.homeserver.ui

import android.content.ClipData
import android.content.ClipDescription
import android.content.ClipboardManager
import android.content.Context
import android.os.Build
import android.os.PersistableBundle
import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.aspectRatio
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.input.rememberTextFieldState
import androidx.compose.foundation.text.input.setTextAndPlaceCursorAtEnd
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.Icon
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.key
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.semantics.LiveRegionMode
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.liveRegion
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.core.content.getSystemService
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import io.github.odps.homeserver.nucleo.Fallo
import io.github.odps.homeserver.nucleo.Papeles
import io.github.odps.homeserver.nucleo.PapelesDoc
import io.github.odps.homeserver.nucleo.PapelesFichero
import io.github.odps.homeserver.nucleo.PapelesLista
import io.github.odps.homeserver.nucleo.esProvisional
import io.github.odps.homeserver.nucleo.estado
import io.github.odps.homeserver.nucleo.fallo
import io.github.odps.homeserver.nucleo.fechaPapeles
import io.github.odps.homeserver.nucleo.tipo
import java.time.Instant
import java.time.LocalDate
import kotlinx.coroutines.launch

/** Lo de arriba de lo que cuelga de la lista. */
@Composable
fun AltoPapeles(titulo: String, estado: String = "", vuelve: () -> Unit, alFinal: @Composable () -> Unit = {}) {
    Row(Modifier.fillMaxWidth().heightIn(min = 64.dp).padding(horizontal = 4.dp, vertical = 8.dp), verticalAlignment = Alignment.CenterVertically) {
        BotonIcono(Iconos.vuelve, "Volver", onClick = vuelve)
        Column(Modifier.weight(1f).padding(horizontal = 4.dp)) {
            Text(titulo, Modifier.semantics { heading() }, style = Estilo.fila, color = color.ink, maxLines = 2, overflow = TextOverflow.Ellipsis)
            if (estado.isNotEmpty()) Text(estado, style = Estilo.menor, color = color.muted)
        }
        alFinal()
    }
}

@Composable
fun FichaPapeles(p: Papeles, id: String, l: PapelesLista, hoy: LocalDate, manos: ManosPapeles, web: Web, vuelve: () -> Unit) {
    val e = mira(p.fichas[id])
    AlVolverLaRed { p.fichas[id].refresca() }
    val fila = l.docs.find { it.id == id }
    val entera = e.de != null || esProvisional(id)
    // Sin haberla abierto antes está solo lo de su fila, y los ficheros que esperan.
    val d = if (entera) e.valor?.conFila(fila) ?: fila else fila?.copy(ficheros = e.valor?.ficheros.orEmpty())
    val yaNo = e.fallo == Fallo.NoEsta
    // Se estaba creando y el servidor no lo ha querido: aquí ya no hay nada que enseñar.
    val malas by p.rechazadas.collectAsStateWithLifecycle()
    val mala = malas.find { it.op == "doc.create" && it.cosa == id }
    LaunchedEffect(yaNo) { if (yaNo) p.lista.refresca() }

    Column(Modifier.fillMaxSize()) {
        AltoPapeles(d?.takeIf { mala == null }?.let { l.tipo(it.tipo).nombre } ?: "Papeles", comoVa(p, e).orEmpty(), vuelve) {
            if (d != null && !esProvisional(id)) BotonIcono(Iconos.ajustes, "Cambiar o borrar en la web") { web.abre(app = "papeles") }
        }
        Linea()
        Tirable({ p.fichas[id].refresca() }, Modifier.weight(1f)) {
            Column(Modifier.fillMaxSize().verticalScroll(rememberScrollState()).padding(horizontal = Medida.s3), Arrangement.spacedBy(Medida.s3)) {
                if (yaNo) Vacio("Ya no está", "Lo habrás borrado en otro sitio.", boton = "Volver", onClick = vuelve)
                else if (mala != null) Vacio("No se ha guardado", "${mala.motivo.trimEnd('.')}. Está arriba del todo en Papeles, para corregirlo.", boton = "Volver", onClick = vuelve)
                else if (d == null) Esperando()
                else {
                    Titulo(d.titulo, Modifier.padding(top = Medida.s3))
                    Vigencia(d, l, hoy) { manos.renueva(id) }
                    if (d.tieneNumero) Numero(p, id)
                    Datos(d)
                    if (!entera && !e.cargando) Nota("Lo demás no se ha abierto nunca en este móvil: hace falta conexión.")
                    // Aún no se sabe si tiene número ni qué ficheros: no se dice que no hay.
                    if (entera || d.ficheros.isNotEmpty()) Ficheros(p, d, e.de, manos)
                    else if (e.cargando) Esperando()
                    Spacer(Modifier.padding(bottom = Medida.s3))
                }
            }
        }
    }
}

/** Hasta cuándo vale: es a lo que se viene. */
@Composable
private fun Vigencia(d: PapelesDoc, l: PapelesLista, hoy: LocalDate, renueva: () -> Unit) {
    val (tinta, fondo) = tintaPapeles(d.estado(hoy, l.pronto))
    val caduca = d.caduca
    Column(Modifier.fillMaxWidth().background(fondo, RoundedCornerShape(Medida.rL)).padding(Medida.s3), Arrangement.spacedBy(Medida.s2)) {
        val texto = @Composable { Text(cuandoCaducaPapeles(d, hoy), style = Estilo.titular, color = color.ink) }
        if (caduca == null) texto()
        else if (letraGrande) {
            CuentaAtrasPapeles(cuentaPapeles(caduca, hoy), tinta)
            texto()
        } else Row(horizontalArrangement = Arrangement.spacedBy(Medida.s3), verticalAlignment = Alignment.CenterVertically) {
            CuentaAtrasPapeles(cuentaPapeles(caduca, hoy), tinta, Modifier.widthIn(min = 72.dp))
            Box(Modifier.weight(1f)) { texto() }
        }
        Boton(if (caduca == null) "Ponerle caducidad" else "Renovar", Modifier.fillMaxWidth(), onClick = renueva)
    }
}

/** Solo al pedirlo, y solo mientras se ve la ficha: no va a lo que Android guarda ni al disco. */
@Composable
private fun Numero(p: Papeles, id: String) {
    val contexto = LocalContext.current
    val voz = LocalVoz.current
    val aqui = rememberCoroutineScope()
    var numero by remember { mutableStateOf<String?>(null) }
    var pidiendo by remember { mutableStateOf(false) }
    val n = numero
    if (n == null) {
        Boton(if (pidiendo) "Un momento…" else "Ver el número", Modifier.fillMaxWidth(), ocupado = pidiendo) {
            pidiendo = true
            aqui.launch {
                val r = p.numero(id)
                pidiendo = false
                r.onSuccess { numero = it }.onFailure { voz.di(if (r.fallo() == Fallo.SinRed) "Para ver el número hace falta conexión." else r.fallo()!!.texto) }
            }
        }
        return
    }
    val forma = RoundedCornerShape(Medida.r)
    Column(Modifier.fillMaxWidth().background(color.card, forma).border(1.dp, color.rule, forma).padding(Medida.s3), Arrangement.spacedBy(Medida.s1)) {
        Etiqueta("Número")
        Text(n.ifEmpty { "Ya no tiene" }, Modifier.semantics { liveRegion = LiveRegionMode.Polite }, style = Estilo.portada.copy(fontFamily = FontFamily.Monospace), color = color.ink)
        Botones {
            if (n.isNotEmpty()) Boton("Copiar") {
                contexto.copiaEnSecreto(n)
                // Desde Android 13 lo dice el sistema.
                if (Build.VERSION.SDK_INT < Build.VERSION_CODES.TIRAMISU) voz.di("Número copiado")
            }
            Boton("Ocultar") { numero = null }
        }
    }
}

/** Sin que se vea en el aviso de Android ni lo enseñe el teclado. */
private fun Context.copiaEnSecreto(texto: String) {
    val clip = ClipData.newPlainText("", texto)
    clip.description.extras = PersistableBundle().apply {
        putBoolean(if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) ClipDescription.EXTRA_IS_SENSITIVE else "android.content.extra.IS_SENSITIVE", true)
    }
    getSystemService<ClipboardManager>()?.setPrimaryClip(clip)
}

@Composable
private fun Datos(d: PapelesDoc) {
    val datos = listOfNotNull(
        d.titular?.let { "Titular" to it },
        d.emisor?.let { "Lo emite" to it },
        d.emitido?.let { "Expedido" to fechaLargaPapeles(it) },
        d.meses.takeIf { it > 0 }?.let { "Se renueva" to cadaCuantoPapeles(it) },
        d.avisos.takeIf { it.isNotEmpty() && d.caduca != null }?.let { "La Agenda avisa" to avisosPapeles(it) },
        d.centimos?.let { "Importe" to eurosPapeles(it) },
        d.notas?.let { "Notas" to it },
    )
    if (datos.isEmpty()) return
    Column {
        datos.forEachIndexed { i, (que, dato) ->
            if (i > 0) Linea()
            Column(Modifier.fillMaxWidth().semantics(mergeDescendants = true) {}.padding(vertical = 10.dp)) {
                Text(que, style = Estilo.menor, color = color.muted)
                Text(dato, style = Estilo.texto, color = color.ink)
            }
        }
    }
}

@Composable
private fun Ficheros(p: Papeles, d: PapelesDoc, de: Instant?, manos: ManosPapeles) = Column {
    Cabecera("Fotos y PDF", cuantas = d.ficheros.size, de = "archivos")
    val columnas = if (letraGrande) 1 else 2
    // Dos por fila; el hueco de añadir, el último.
    val huecos: List<PapelesFichero?> = if (d.ficheros.size < MAX_FICHEROS_PAPELES) d.ficheros + null else d.ficheros
    huecos.chunked(columnas).forEach { fila ->
        Row(Modifier.fillMaxWidth().padding(top = 10.dp), Arrangement.spacedBy(10.dp)) {
            fila.forEach { f ->
                key(f?.id) { // cada una, con su miniatura
                    if (f == null) Hueco(Modifier.weight(1f)) { manos.anade(d.id) }
                    else Cuadro(p, f, de, Modifier.weight(1f)) { manos.ve(d.id, f.id) }
                }
            }
            repeat(columnas - fila.size) { Spacer(Modifier.weight(1f)) }
        }
    }
}

@Composable
private fun Cuadro(p: Papeles, f: PapelesFichero, de: Instant?, modifier: Modifier, abre: () -> Unit) {
    val forma = RoundedCornerShape(Medida.r)
    val mini = miniPapeles(p, f, de)
    Column(
        modifier.clip(forma).clickable(role = Role.Button, onClickLabel = "Ver", onClick = abre).semantics(mergeDescendants = true) {},
        Arrangement.spacedBy(4.dp),
    ) {
        Dibujo(Iconos.pdf.takeIf { f.esPdf } ?: Iconos.foto) {
            if (mini != null) Image(mini, null, Modifier.fillMaxSize(), contentScale = ContentScale.Crop)
        }
        Text(f.nombre, Modifier.padding(start = 4.dp, end = 4.dp, bottom = 4.dp), style = Estilo.menor, color = color.ink, maxLines = 2, overflow = TextOverflow.Ellipsis)
        if (f.porSubir) Text("Por subir", Modifier.padding(start = 4.dp, bottom = 4.dp), style = Estilo.menor, color = color.warn)
    }
}

@Composable
private fun Hueco(modifier: Modifier, anade: () -> Unit) = Column(modifier.clip(RoundedCornerShape(Medida.r)).clickable(role = Role.Button, onClick = anade), Arrangement.spacedBy(4.dp)) {
    Dibujo(Iconos.mas) {}
    Text("Añadir una foto o un PDF", Modifier.padding(horizontal = 4.dp).padding(bottom = 4.dp), style = Estilo.menor, color = color.ink2)
}

@Composable
private fun Dibujo(icono: ImageVector, encima: @Composable () -> Unit) = Box(
    Modifier.fillMaxWidth().aspectRatio(4 / 3f).clip(RoundedCornerShape(Medida.r)).background(aspecto.accentSoft), Alignment.Center,
) {
    Icon(icono, null, Modifier.size(30.dp), aspecto.accent)
    encima()
}

private val plazos = listOf(6 to "6 meses más", 12 to "1 año más", 24 to "2 años más", 60 to "5 años más", 120 to "10 años más")

/** Una fecha, y ya está: si se renueva cada cierto tiempo, viene puesta. */
@Composable
fun HojaRenovarPapeles(d: PapelesDoc, hoy: LocalDate, cierra: () -> Unit, renueva: (LocalDate) -> Unit) {
    val texto = rememberTextFieldState(d.siguiente?.takeIf { it >= hoy }?.let(::fechaEscritaPapeles).orEmpty())
    val dia = fechaPapeles("${texto.text}")
    val emitido = d.emitido
    val antes = dia != null && emitido != null && dia < emitido
    val mal = if (antes) "Es antes de que se expidiera, el ${fechaLargaPapeles(emitido)}." else malaFechaPapeles("${texto.text}")
    val vale = dia != null && !antes
    Hoja(
        if (d.caduca == null) "¿Hasta cuándo vale?" else "Renovar", cierra, { dia?.let(renueva) }, vale,
        siGuarda = if (vale) "Vale hasta el ${fechaCortaPapeles(dia)}" else "Pon la fecha nueva",
    ) {
        Text(listOf(d.titulo, cuandoCaducaPapeles(d, hoy)).joinToString("\n"), style = Estilo.cuerpo, color = color.ink2)
        FlowRow(horizontalArrangement = Arrangement.spacedBy(7.dp)) {
            plazos.forEach { (meses, nombre) ->
                val hasta = (d.caduca ?: hoy).plusMonths(meses.toLong())
                if (hasta < hoy) return@forEach // caducó hace tanto que seguiría caducado
                Pildora(nombre, dia == hasta, papel = Role.RadioButton) { texto.setTextAndPlaceCursorAtEnd(fechaEscritaPapeles(hasta)) }
            }
        }
        Campo("Caducidad nueva", texto, 10, "15/01/2028", teclado = KeyboardType.Number, mal = mal)
    }
}

/** Mientras se escribe no se riñe: solo cuando ya está entera y no es una fecha. */
fun malaFechaPapeles(escrita: String): String? =
    if (escrita.count { it.isDigit() } >= 8 && fechaPapeles(escrita) == null) "Esa fecha no existe. Escríbela como 15/01/2028." else null
