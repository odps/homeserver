package io.github.odps.homeserver.ui

import android.content.ActivityNotFoundException
import android.content.Context
import android.graphics.Color
import android.graphics.pdf.PdfRenderer
import android.net.Uri
import android.os.Build
import android.os.Handler
import android.os.HandlerThread
import android.os.ParcelFileDescriptor
import android.os.ProxyFileDescriptorCallback
import android.os.storage.StorageManager
import android.provider.DocumentsContract
import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.gestures.Orientation
import androidx.compose.foundation.gestures.detectTapGestures
import androidx.compose.foundation.gestures.rememberScrollableState
import androidx.compose.foundation.gestures.rememberTransformableState
import androidx.compose.foundation.gestures.scrollable
import androidx.compose.foundation.gestures.transformable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.aspectRatio
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.offset
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.wrapContentWidth
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableFloatStateOf
import androidx.compose.runtime.produceState
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clipToBounds
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.graphics.asImageBitmap
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.semantics.LiveRegionMode
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.liveRegion
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.unit.IntOffset
import androidx.compose.ui.unit.dp
import androidx.core.content.getSystemService
import androidx.core.graphics.createBitmap
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import io.github.odps.homeserver.aplicacion
import io.github.odps.homeserver.nucleo.Dossier
import io.github.odps.homeserver.nucleo.DossierPdf
import io.github.odps.homeserver.nucleo.Fallo
import java.io.IOException
import kotlin.math.roundToInt
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.NonCancellable
import kotlinx.coroutines.awaitCancellation
import kotlinx.coroutines.launch
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import kotlinx.coroutines.withContext

private const val ANCHO_MAXIMO = 2200 // píxeles de una página: más no se nota y ocupa mucho

/** El currículum o la carta, según lo ha impreso Dossier. Lleva el teléfono y la dirección: no pasa por el disco. */
@Composable
fun VisorDossier(p: DossierPdf, dossier: Dossier, manos: ManosDossier, guarda: (String) -> Unit) {
    val voz = LocalVoz.current
    val inicio by dossier.inicio.estado.collectAsStateWithLifecycle()
    val datos = p.datos
    Column(Modifier.fillMaxSize()) {
        AltoDossier("Cerrar", documentoDossier(p.doc), if (datos != null) "Al cerrarlo no queda copia en el móvil" else "", dossier::cierraPdf) {
            if (datos != null) BotonIcono(Iconos.baja, "Guardar una copia en el móvil") {
                val empresa = inicio.valor?.let { v -> v.candidaturas.find { it.id == p.id }?.empresa ?: v.ofertas?.find { it.id == p.id }?.empresa }.orEmpty()
                try {
                    guarda(ficheroDossier(p.doc, empresa))
                } catch (_: ActivityNotFoundException) {
                    voz.di("Este móvil no tiene dónde guardarlo.")
                }
            }
        }
        Linea()
        if (datos != null) return@Column Paginas(datos)
        Column(Modifier.verticalScroll(rememberScrollState()).padding(horizontal = Medida.s3)) {
            when (val f = p.fallo) {
                null -> Column(Modifier.padding(vertical = Medida.s5).semantics { liveRegion = LiveRegionMode.Polite }, Arrangement.spacedBy(Medida.s2)) {
                    CircularProgressIndicator(Modifier.padding(bottom = Medida.s2).size(32.dp), color = aspecto.accent)
                    Text("Preparando el PDF…", Modifier.semantics { heading() }, style = Estilo.portada, color = color.ink)
                    Text("Dossier lo imprime en este momento. Suele tardar unos segundos, y a veces más de un minuto.", style = Estilo.texto, color = color.ink2)
                    Boton("Cancelar", Modifier.padding(top = Medida.s2), onClick = dossier::cierraPdf)
                }
                Fallo.NoEsta -> Vacio("Ese documento ya no está", "Se habrá quitado en la web de Dossier.", boton = "Volver", onClick = dossier::cierraPdf)
                else -> Vacio(
                    "El PDF no ha llegado", if (f == Fallo.SinRed) "No hay conexión, y los PDF no se guardan en el móvil: llevan tus datos." else f.texto, boton = "Probar otra vez",
                ) { manos.abrePdf(p.id, p.doc) }
            }
        }
    }
}

/** Con dos dedos, o dos toques, se acerca. */
@Composable
private fun Paginas(datos: ByteArray) {
    val app = LocalContext.current.aplicacion
    val abierto by produceState<Result<HojasDossier>?>(null, datos) {
        // Sin poder cancelarse: uno a medio abrir no lo cerraría nadie.
        val r = withContext(NonCancellable + Dispatchers.IO) { runCatching { HojasDossier(app, datos) } }
        value = r
        try {
            awaitCancellation()
        } finally {
            app.ambito.launch(Dispatchers.IO) { r.getOrNull()?.cierra() }
        }
    }
    val hojas = abierto?.getOrNull()
    if (abierto?.isFailure == true) return Vacio("Este PDF no se puede ver aquí", "Guarda una copia con la flecha de arriba y ábrela con otra app.", Modifier.padding(horizontal = Medida.s3))
    if (hojas == null) return

    var zoom by rememberSaveable { mutableFloatStateOf(1f) }
    var lado by rememberSaveable { mutableFloatStateOf(0f) } // lo corrido hacia la derecha, en píxeles
    val lista = rememberLazyListState()
    BoxWithConstraints(Modifier.fillMaxSize().clipToBounds()) {
        val ancho = maxWidth
        val cabe = constraints.maxWidth.toFloat()
        // Lo que está bajo los dedos, [en] de la página [i], se queda donde está.
        fun acerca(a: Float, i: Int, en: Offset) {
            val nuevo = a.coerceIn(1f, 4f)
            val crece = nuevo / zoom
            val alto = lista.layoutInfo.visibleItemsInfo.find { it.index == i }?.offset ?: 0
            lista.requestScrollToItem(i, (en.y * (crece - 1) - alto).roundToInt())
            lado = (lado + en.x * (crece - 1)).coerceIn(0f, cabe * (nuevo - 1))
            zoom = nuevo
        }
        val deLado = rememberScrollableState { d ->
            val antes = lado
            lado = (lado - d).coerceIn(0f, cabe * (zoom - 1))
            antes - lado
        }
        val pixeles = with(LocalDensity.current) { (ancho.toPx() * if (zoom > 1.1f) 2 else 1).roundToInt().coerceAtMost(ANCHO_MAXIMO) }
        Box(Modifier.fillMaxSize().scrollable(deLado, Orientation.Horizontal)) {
            LazyColumn(
                Modifier.wrapContentWidth(Alignment.Start, unbounded = true).offset { IntOffset(-lado.coerceIn(0f, cabe * (zoom - 1)).roundToInt(), 0) }.width(ancho * zoom).fillMaxHeight(), lista, verticalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                items(hojas.formas.size) { i ->
                    val hoja by produceState<Pair<ImageBitmap, String>?>(null, hojas, i, pixeles) { value = hojas.pinta(i, pixeles) ?: value }
                    val pellizco = rememberTransformableState { centro, cuanto, _, _ -> acerca(zoom * cuanto, i, centro) }
                    val dosToques by rememberUpdatedState { en: Offset -> acerca(if (zoom > 1.1f) 1f else 2.2f, i, en) }
                    // En cada página, y no fuera: así los dos dedos llegan antes que el desplazamiento.
                    val gestos = Modifier.fillMaxWidth().aspectRatio(hojas.formas[i]).background(androidx.compose.ui.graphics.Color.White)
                        .transformable(pellizco, canPan = { false }).pointerInput(Unit) { detectTapGestures(onDoubleTap = { dosToques(it) }) }
                    val h = hoja
                    if (h == null) Box(gestos) else Image(h.first, "Página ${i + 1} de ${hojas.formas.size}. ${h.second}", gestos, contentScale = ContentScale.FillBounds)
                }
            }
        }
    }
}

/** El PDF abierto, desde la memoria. PdfRenderer solo deja una página cada vez. */
private class HojasDossier(contexto: Context, datos: ByteArray) {
    private val uno = Mutex()
    private val pdf = descriptor(contexto, datos).let { d ->
        try {
            PdfRenderer(d)
        } catch (e: Exception) {
            d.close()
            throw e
        }
    }
    private var cerrado = false

    /** De cada página, el ancho entre el alto. */
    val formas = List(pdf.pageCount) { i -> pdf.openPage(i).use { it.width.toFloat() / it.height } }

    /** La página y, desde Android 15, lo que dice, para quien no la ve. null: no se puede. */
    suspend fun pinta(i: Int, ancho: Int): Pair<ImageBitmap, String>? = withContext(Dispatchers.IO) {
        uno.withLock {
            if (cerrado) return@withLock null
            try {
                pdf.openPage(i).use { p ->
                    val b = createBitmap(ancho, (ancho / formas[i]).roundToInt().coerceAtLeast(1))
                    b.eraseColor(Color.WHITE)
                    p.render(b, null, null, PdfRenderer.Page.RENDER_MODE_FOR_DISPLAY)
                    val dice = if (Build.VERSION.SDK_INT >= 35) p.textContents.joinToString(" ") { it.text } else ""
                    b.asImageBitmap() to dice
                }
            } catch (_: Exception) { // una página rota no se lleva la app
                null
            } catch (_: OutOfMemoryError) {
                null
            }
        }
    }

    suspend fun cierra() = uno.withLock {
        cerrado = true
        pdf.close()
    }
}

/** Lo que pide PdfRenderer, sin que haya un fichero. */
private fun descriptor(contexto: Context, datos: ByteArray): ParcelFileDescriptor {
    val hilo = HandlerThread("pdf").apply { start() }
    return try {
        contexto.getSystemService<StorageManager>()!!.openProxyFileDescriptor(ParcelFileDescriptor.MODE_READ_ONLY, object : ProxyFileDescriptorCallback() {
            override fun onGetSize() = datos.size.toLong()

            override fun onRead(offset: Long, size: Int, data: ByteArray): Int {
                val n = minOf(size.toLong(), datos.size - offset).coerceAtLeast(0).toInt()
                if (n > 0) datos.copyInto(data, 0, offset.toInt(), offset.toInt() + n)
                return n
            }

            override fun onRelease() {
                hilo.quitSafely()
            }
        }, Handler(hilo.looper))
    } catch (e: IOException) {
        hilo.quitSafely()
        throw e
    }
}

/** Donde ha elegido la persona. Si no sale, no se deja ahí un fichero a medias. */
suspend fun guardaEn(contexto: Context, uri: Uri, datos: ByteArray?): Boolean = withContext(Dispatchers.IO) {
    try {
        contexto.contentResolver.openOutputStream(uri)!!.use { it.write(datos!!) }
        true
    } catch (_: Exception) { // el sitio es de otra app, y puede fallar como quiera
        try {
            DocumentsContract.deleteDocument(contexto.contentResolver, uri)
        } catch (_: Exception) {
        }
        false
    }
}
