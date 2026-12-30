package io.github.odps.homeserver.ui

import android.content.Context
import android.graphics.Bitmap
import android.graphics.Color
import android.graphics.ImageDecoder
import android.graphics.pdf.PdfRenderer
import android.os.Handler
import android.os.HandlerThread
import android.os.ParcelFileDescriptor
import android.os.ProxyFileDescriptorCallback
import android.os.storage.StorageManager
import androidx.compose.foundation.Image
import androidx.compose.foundation.gestures.detectTapGestures
import androidx.compose.foundation.gestures.rememberTransformableState
import androidx.compose.foundation.gestures.transformable
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.pager.HorizontalPager
import androidx.compose.foundation.pager.rememberPagerState
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableFloatStateOf
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.produceState
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clipToBounds
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.isSpecified
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.graphics.asImageBitmap
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.layout.onSizeChanged
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalView
import androidx.compose.ui.unit.IntSize
import androidx.core.content.getSystemService
import androidx.core.graphics.createBitmap
import io.github.odps.homeserver.aplicacion
import io.github.odps.homeserver.cabe
import io.github.odps.homeserver.nucleo.Fallo
import io.github.odps.homeserver.nucleo.Papeles
import io.github.odps.homeserver.nucleo.PapelesFichero
import io.github.odps.homeserver.nucleo.fallo
import java.io.IOException
import java.nio.ByteBuffer
import java.time.Instant
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.awaitCancellation
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext

private const val LADO_MINI = 480
private const val LADO_HOJA = 2600 // para poder acercarse a leer la letra pequeña
private const val MAX_ESCALA = 6f

internal fun imagen(datos: ByteArray, lado: Int): Bitmap = ImageDecoder.decodeBitmap(ImageDecoder.createSource(ByteBuffer.wrap(datos))) { d, info, _ ->
    val (w, h) = cabe(info.size.width, info.size.height, lado)
    d.setTargetSize(w, h)
}

/** La miniatura, que solo está en memoria mientras se ve la ficha. [de]: si cambia, hay red, y se pide la que falte. */
@Composable
fun miniPapeles(p: Papeles, f: PapelesFichero, de: Instant?): ImageBitmap? = produceState<ImageBitmap?>(null, f.id, de) {
    if (value != null || !f.mini || f.esPdf) return@produceState
    value = p.contenido(f, mini = true).getOrNull()?.let { b ->
        withContext(Dispatchers.Default) { runCatching { imagen(b, LADO_MINI).asImageBitmap() }.getOrNull() }
    }
}.value

/** Un fichero abierto: una foto es una sola hoja. */
private interface PapelesHojas {
    val cuantas: Int

    /** null: esa hoja no se puede enseñar, o ya se ha cerrado. */
    fun pinta(i: Int): Bitmap?
    fun cierra() {}
}

private class PapelesPdf(datos: ByteArray, contexto: Context) : PapelesHojas {
    private val fichero = contexto.descriptorDe(datos)
    private var pdf: PdfRenderer? = try {
        PdfRenderer(fichero)
    } catch (e: Exception) {
        fichero.close()
        throw e
    }
    override val cuantas = pdf!!.pageCount

    // Android solo deja tener una hoja abierta a la vez.
    @Synchronized
    override fun pinta(i: Int): Bitmap? = pdf?.openPage(i)?.use { hoja ->
        val k = LADO_HOJA.toFloat() / maxOf(hoja.width, hoja.height, 1)
        createBitmap((hoja.width * k).toInt().coerceAtLeast(1), (hoja.height * k).toInt().coerceAtLeast(1)).also {
            it.eraseColor(Color.WHITE)
            hoja.render(it, null, null, PdfRenderer.Page.RENDER_MODE_FOR_DISPLAY)
        }
    }

    @Synchronized
    override fun cierra() {
        pdf?.close()
        pdf = null
    }
}

/** Lo que pide PdfRenderer, que quiere un fichero, sin que lo haya: lee de la memoria. */
private fun Context.descriptorDe(datos: ByteArray): ParcelFileDescriptor {
    val hilo = HandlerThread("papeles").apply { start() }
    return try {
        getSystemService<StorageManager>()!!.openProxyFileDescriptor(ParcelFileDescriptor.MODE_READ_ONLY, object : ProxyFileDescriptorCallback() {
            override fun onGetSize() = datos.size.toLong()

            override fun onRead(offset: Long, size: Int, data: ByteArray): Int {
                val n = minOf(size.toLong(), datos.size - offset).coerceAtLeast(0).toInt()
                datos.copyInto(data, 0, offset.toInt(), offset.toInt() + n)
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

private class PapelesVisto(val hojas: PapelesHojas? = null, val mal: String? = null)

/** Dentro de la app y en memoria: ni se abre con otra ni se queda en Descargas. */
@Composable
fun VisorPapeles(p: Papeles, doc: String, id: String, vuelve: () -> Unit) {
    TodoElAncho()
    val contexto = LocalContext.current
    val vista = LocalView.current
    val e = mira(p.fichas[doc])
    val f = e.valor?.ficheros?.find { it.id == id }
    var vez by remember { mutableIntStateOf(0) }
    val visto by produceState<PapelesVisto?>(null, f != null, vez) {
        value = null
        if (f == null) return@produceState
        var hojas: PapelesHojas? = null
        try {
            val r = p.contenido(f)
            val datos = r.getOrNull()
            value = if (datos == null) {
                PapelesVisto(mal = if (r.fallo() == Fallo.SinRed) "Los archivos no se guardan en el móvil: para verlos hace falta conexión." else r.fallo()!!.texto)
            } else try {
                withContext(Dispatchers.IO) {
                    // Se apunta dentro: si se cancela justo al volver, también hay que cerrarlo.
                    hojas = if (f.esPdf) PapelesPdf(datos, contexto) else imagen(datos, LADO_HOJA).let { b ->
                        object : PapelesHojas {
                            override val cuantas = 1
                            override fun pinta(i: Int) = b
                        }
                    }
                }
                PapelesVisto(hojas)
            } catch (_: SecurityException) {
                PapelesVisto(mal = "Este PDF tiene contraseña. Ábrelo en la web.")
            } catch (c: CancellationException) {
                throw c
            } catch (_: Exception) {
                PapelesVisto(mal = "Este archivo no se puede enseñar aquí. Ábrelo en la web.")
            }
            awaitCancellation()
        } finally {
            // Si está dibujando una página hay que esperarla, y aquí se pararía la pantalla.
            hojas?.let { h -> contexto.aplicacion.ambito.launch(Dispatchers.IO) { h.cierra() } }
        }
    }
    // Se le está enseñando a alguien.
    DisposableEffect(vista) {
        vista.keepScreenOn = true
        onDispose { vista.keepScreenOn = false }
    }

    val v = visto
    val hojas = v?.hojas
    val van = rememberPagerState { hojas?.cuantas ?: 0 }
    Column(Modifier.fillMaxSize()) {
        AltoFicha(f?.nombre.orEmpty(), if (hojas != null && hojas.cuantas > 1) "Página ${van.currentPage + 1} de ${hojas.cuantas}" else "", vuelve)
        Linea()
        when {
            v?.mal != null -> Vacio("No se puede ver", texto = v.mal, modifier = Modifier.padding(horizontal = Medida.s3), boton = "Probar otra vez") { vez++ }
            f == null && !e.cargando -> Vacio("No se puede ver", texto = e.fallo?.texto ?: "Ya no está: lo habrás borrado en otro sitio.", modifier = Modifier.padding(horizontal = Medida.s3), boton = "Volver", onClick = vuelve)
            hojas == null -> Esperando(Modifier.padding(horizontal = Medida.s3))
            else -> HorizontalPager(van, Modifier.weight(1f)) { i ->
                val dibujo by produceState<Result<ImageBitmap?>?>(null, hojas, i) {
                    value = withContext(Dispatchers.IO) { runCatching { hojas.pinta(i)?.asImageBitmap() } }
                }
                val b = dibujo?.getOrNull()
                when {
                    b != null -> UnaHoja(b, if (hojas.cuantas > 1) "Página ${i + 1} de ${f?.nombre}" else f?.nombre.orEmpty(), i == van.currentPage)
                    dibujo != null -> Vacio("Esta página no se puede ver", texto = "Ábrelo en la web.", modifier = Modifier.padding(horizontal = Medida.s3))
                    else -> Box(Modifier.fillMaxSize())
                }
            }
        }
    }
}

/** Se acerca con dos dedos o con dos toques. Sin acercar, un dedo pasa de página. */
@Composable
private fun UnaHoja(b: ImageBitmap, nombre: String, aLaVista: Boolean) {
    var escala by remember(aLaVista) { mutableFloatStateOf(1f) }
    var sitio by remember(aLaVista) { mutableStateOf(Offset.Zero) }
    var caja by remember { mutableStateOf(IntSize.Zero) }
    fun pon(e: Float, s: Offset) {
        escala = e.coerceIn(1f, MAX_ESCALA)
        val x = caja.width * (escala - 1) / 2
        val y = caja.height * (escala - 1) / 2
        sitio = Offset(s.x.coerceIn(-x, x), s.y.coerceIn(-y, y))
    }
    // [t], desde el centro, se queda donde está.
    fun acerca(e: Float, t: Offset, mueve: Offset = Offset.Zero) = pon(e, t - (t - sitio) * (e.coerceIn(1f, MAX_ESCALA) / escala) + mueve)
    fun desdeElCentro(t: Offset) = if (t.isSpecified) Offset(t.x - caja.width / 2f, t.y - caja.height / 2f) else Offset.Zero
    val dedos = rememberTransformableState { donde, zoom, mueve, _ -> acerca(escala * zoom, desdeElCentro(donde), mueve) }
    Box(
        Modifier.fillMaxSize().clipToBounds().onSizeChanged { caja = it }
            .pointerInput(aLaVista) {
                detectTapGestures(onDoubleTap = { t -> if (escala > 1f) pon(1f, Offset.Zero) else acerca(3f, desdeElCentro(t)) })
            }
            .transformable(dedos, canPan = { escala > 1f }),
        Alignment.Center,
    ) {
        Image(b, nombre, Modifier.fillMaxSize().graphicsLayer {
            scaleX = escala
            scaleY = escala
            translationX = sitio.x
            translationY = sitio.y
        })
    }
}
