package io.github.odps.homeserver.ui

import android.content.ActivityNotFoundException
import android.net.Uri
import android.text.format.Formatter
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.input.TextFieldState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.Icon
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.SideEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.semantics.LiveRegionMode
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.clearAndSetSemantics
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.liveRegion
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.stateDescription
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import io.github.odps.homeserver.Listo
import io.github.odps.homeserver.aplicacion
import io.github.odps.homeserver.nucleo.Papeles
import io.github.odps.homeserver.nucleo.PapelesLista
import io.github.odps.homeserver.nucleo.PapelesNuevo
import io.github.odps.homeserver.nucleo.PapelesTipo
import io.github.odps.homeserver.nucleo.TipoAdjunto
import io.github.odps.homeserver.nucleo.esProvisional
import io.github.odps.homeserver.nucleo.fallo
import io.github.odps.homeserver.nucleo.fechaPapeles
import io.github.odps.homeserver.nucleo.tipo
import java.time.LocalDate
import kotlinx.coroutines.launch

/** Uno nuevo; con [de], más ficheros para ese documento, o la clave de uno rechazado que se corrige. */
@Composable
fun AnadePapeles(p: Papeles, de: String, l: PapelesLista, hoy: LocalDate, vuelve: () -> Unit) {
    val app = LocalContext.current.aplicacion
    val voz = LocalVoz.current
    val malas by p.rechazadas.collectAsStateWithLifecycle()
    val mala = malas.find { it.clave == de }
    val b = remember { MesaPapeles.de(de, app).also { it.corrigeSiHace(p, mala) } }
    LaunchedEffect(mala) { b.corrigeSiHace(p, mala) } // si la app ha muerto entre medias, se sabe después
    LaunchedEffect(b) { if (b.corrige == null) MesaPapeles.recupera(de, app) }
    val doc = l.docs.find { it.id == de }
    val soloFicheros = de.isNotEmpty() && b.corrige == null
    val nadie = soloFicheros && mala == null && !esProvisional(de) && l.tipos.isNotEmpty() && doc == null
    LaunchedEffect(nadie) {
        if (!nadie) return@LaunchedEffect
        if (!b.vacio) voz.di("Ese documento ya no está: se habrá borrado en otro sitio.")
        b.olvida()
        vuelve()
    }
    // Si se guardó con la pantalla apagada, quien tenía que volver era una pantalla que ya no está.
    LaunchedEffect(b.guardado) { if (b.guardado) vuelve() }
    val ya = doc?.cuantos ?: 0
    val caben = MAX_FICHEROS_PAPELES - ya

    val tipo = b.tipo?.let(l::tipo)
    val caduca = fechaPapeles("${b.caduca.text}")
    val malaCaduca = malaFechaPapeles("${b.caduca.text}") ?: "Escríbela entera, como 15/01/2028.".takeIf { b.caduca.text.isNotBlank() && caduca == null && b.guardarSinFecha }
    val meses = "${b.meses.text}".trim().toIntOrNull()
    val malosMeses = "De 1 a 120.".takeIf { b.meses.text.isNotBlank() && (meses == null || meses !in 1..120) }

    fun guarda() {
        if (!soloFicheros && b.caduca.text.isNotBlank() && caduca == null) {
            b.guardarSinFecha = true
            return voz.di("Esa caducidad no se entiende.").let {}
        }
        fun dicho(c: TextFieldState) = "${c.text}".trim().ifEmpty { null }
        val nuevo = tipo?.let { PapelesNuevo(it.clave, dicho(b.titulo) ?: it.nombre, dicho(b.titular), dicho(b.numero), caduca, meses) }
        val corrige = b.corrige
        b.guardando = true
        app.ambito.launch {
            if (corrige != null) {
                b.olvida()
                b.guardando = false
                b.guardado = true
                p.corrige(corrige, nuevo!!)
                return@launch
            }
            val r = if (soloFicheros) p.sube(de, b.subidas(ya)) else p.anade(nuevo!!, b.subidas(0))
            b.guardando = false
            r.onFailure { voz.di(r.fallo()!!.texto) }.onSuccess {
                b.olvida()
                b.guardado = true
                app.nucleo.vaciaCola()
            }
        }
    }

    Column(Modifier.fillMaxSize().imePadding()) {
        val sobran = b.ficheros.size - caben
        val falta = when {
            sobran > 0 && b.corrige == null -> if (sobran == 1) "Quita 1 archivo: no cabe" else "Quita $sobran archivos: no caben"
            soloFicheros -> "Elige una foto o un PDF".takeIf { b.ficheros.isEmpty() }
            tipo == null -> "Di qué es"
            else -> null
        }
        val siGuarda = falta ?: if (b.guardando) "Guardando…" else if (b.leyendo) "Un momento…" else "Guardar"
        val ocupado = falta != null || b.guardando || b.leyendo || malosMeses != null
        val arriba = bajo // tumbado y con el teclado, abajo no dejaba sitio ni para el campo
        AltoFicha(if (soloFicheros) "Más fotos o PDF" else if (b.corrige != null) "Corregir" else "Un papel nuevo", if (soloFicheros) doc?.titulo.orEmpty() else "", vuelve) {
            if (arriba) Boton(siGuarda, Modifier.padding(end = Medida.s2), Clase.PRINCIPAL, ocupado) { guarda() }
        }
        Linea()
        Column(Modifier.weight(1f).verticalScroll(rememberScrollState()).padding(horizontal = Medida.s3, vertical = Medida.s3), Arrangement.spacedBy(Medida.s3)) {
            // Con el papel en la mano, lo primero es la foto.
            if (b.corrige == null) LosFicheros(b, de, caben, seSabe = !soloFicheros || doc != null)
            if (!soloFicheros) {
                ElTipo(tipo, l.tipos) { b.tipo = it }
                Campo(
                    if (tipo?.avisos.isNullOrEmpty()) "Caduca el" else "Caduca el (la Agenda avisa ${avisosPapeles(tipo.avisos)})",
                    b.caduca, 10, "15/01/2028, o nada si no caduca", teclado = KeyboardType.Number, mal = malaCaduca,
                )
                if (caduca != null) Text(
                    "${fechaCortaPapeles(caduca)}. ${if (caduca < hoy) "Ya ha caducado." else cuentaPapeles(caduca, hoy).seguido + "."}",
                    Modifier.semantics { liveRegion = LiveRegionMode.Polite }, style = Estilo.menor, color = if (caduca < hoy) color.danger else color.muted,
                )
            }
            if (b.corrige != null) Text("Sus fotos y sus PDF esperan aquí, y suben con él.", style = Estilo.menor, color = color.muted)
            if (!soloFicheros) {
                var mas by rememberSaveable { mutableStateOf(b.conDetalles) }
                if (mas || b.faltaNumero) {
                    Campo("Cómo se llama", b.titulo, 120, tipo?.nombre ?: "DNI de Ana")
                    Campo("De quién es", b.titular, 80)
                    // De contraseña, para que el teclado no se lo aprenda; se ve igual.
                    Campo("Número", b.numero, 60, teclado = KeyboardType.Password, mal = "Escríbelo otra vez: a medias no se guarda.".takeIf { b.faltaNumero && b.numero.text.isEmpty() })
                    Campo("Se renueva cada cuántos meses", b.meses, 3, "12", teclado = KeyboardType.Number, mal = malosMeses)
                } else Boton("Más datos", Modifier.fillMaxWidth()) { mas = true }
            }
            if (!b.vacio) Borrar("Descartar lo que has puesto") {
                b.olvida()
                vuelve()
            }
        }
        if (!arriba) BotonAlPie(siGuarda, clase = Clase.PRINCIPAL, ocupado = ocupado) { guarda() }
    }
}

@Composable
private fun ElTipo(tipo: PapelesTipo?, tipos: List<PapelesTipo>, elige: (String) -> Unit) {
    var abierto by remember { mutableStateOf(false) }
    val forma = RoundedCornerShape(Medida.rS)
    Column(verticalArrangement = Arrangement.spacedBy(Medida.s1)) {
        Text("Qué es", Modifier.clearAndSetSemantics {}, style = Estilo.boton, color = color.ink2)
        Box {
            Row(
                Modifier.fillMaxWidth().heightIn(min = 52.dp).clip(forma).background(color.paper).border(1.dp, color.field, forma)
                    .clickable(role = Role.DropdownList) { abierto = true }.semantics(mergeDescendants = true) {
                        contentDescription = "Qué es"
                        stateDescription = tipo?.nombre ?: "Sin elegir"
                    }
                    .padding(horizontal = 14.dp, vertical = 12.dp),
                Arrangement.spacedBy(8.dp), Alignment.CenterVertically,
            ) {
                Text(tipo?.nombre ?: "DNI, ITV, un seguro…", Modifier.weight(1f), style = Estilo.texto, color = if (tipo == null) color.muted else color.ink)
                Icon(Iconos.abre, null, Modifier.size(20.dp), color.ink2)
            }
            DropdownMenu(abierto, { abierto = false }, Modifier.heightIn(max = 420.dp), shape = RoundedCornerShape(Medida.r), containerColor = color.card) {
                tipos.forEach { t ->
                    DropdownMenuItem(text = { Text(t.nombre, style = Estilo.texto, color = color.ink) }, onClick = {
                        abierto = false
                        elige(t.clave)
                    })
                }
            }
        }
    }
}

@Composable
private fun LosFicheros(b: BorradorPapeles, doc: String, caben: Int, seSabe: Boolean) {
    val app = LocalContext.current.aplicacion
    val voz = LocalVoz.current
    val di: (String) -> Unit = { voz.di(it) }
    val camara = rememberLauncherForActivityResult(ActivityResultContracts.TakePicture()) { MesaPapeles.recoge(app) } // casi siempre ya está: en MainActivity
    SideEffect { if (seSabe) b.caben = caben }
    LaunchedEffect(b.dice) {
        b.dice?.let(di)
        b.dice = null
    }
    val archivos = rememberLauncherForActivityResult(ActivityResultContracts.OpenMultipleDocuments()) { u: List<Uri> -> if (u.isNotEmpty()) b.archivos(u, caben, di) }
    fun abre(que: () -> Unit) = try {
        que()
    } catch (_: ActivityNotFoundException) {
        di("Este móvil no tiene con qué hacerlo.")
    }
    Column(verticalArrangement = Arrangement.spacedBy(Medida.s2)) {
        Text("Fotos y PDF", style = Estilo.boton, color = color.ink2)
        b.ficheros.forEachIndexed { i, f -> UnListo(f, i + 1) { b.ficheros -= f } }
        if (b.leyendo) Text("Un momento…", Modifier.semantics { liveRegion = LiveRegionMode.Polite }, style = Estilo.menor, color = color.muted)
        if (b.ficheros.size < caben) Botones {
            Boton(if (b.ficheros.any { it.tipo == TipoAdjunto.FOTO }) "Otra foto" else "Hacer foto", ocupado = b.leyendo || b.guardando) { abre { camara.launch(app.aMano.paraLaCamara(doc)) } }
            Boton("Elegir archivo", ocupado = b.leyendo || b.guardando) { abre { archivos.launch(arrayOf("image/*", "application/pdf")) } }
        } else Text("No caben más: son $MAX_FICHEROS_PAPELES por documento.", style = Estilo.menor, color = color.muted)
    }
}

@Composable
private fun UnListo(f: Listo, numero: Int, quita: () -> Unit) {
    val forma = RoundedCornerShape(Medida.r)
    val nombre = f.nombre?.takeIf { f.tipo == TipoAdjunto.PDF } ?: "Foto $numero"
    Row(
        Modifier.fillMaxWidth().background(color.card, forma).border(1.dp, color.rule, forma).padding(start = 8.dp, top = 8.dp, bottom = 8.dp, end = 4.dp),
        Arrangement.spacedBy(12.dp), Alignment.CenterVertically,
    ) {
        Box(Modifier.size(64.dp).clip(RoundedCornerShape(Medida.rS)).background(aspecto.accentSoft), Alignment.Center) {
            val mini = f.mini
            if (mini != null) Image(mini, null, Modifier.size(64.dp), contentScale = ContentScale.Crop) else Icon(Iconos.pdf, null, Modifier.size(28.dp), aspecto.accent)
        }
        Column(Modifier.weight(1f)) {
            Text(nombre, style = Estilo.fila, color = color.ink, maxLines = 2, overflow = TextOverflow.Ellipsis)
            Text(Formatter.formatShortFileSize(LocalContext.current, f.datos.size.toLong()), style = Estilo.menor, color = color.muted)
        }
        BotonIcono(Iconos.cierra, "Quitar $nombre", onClick = quita)
    }
}
