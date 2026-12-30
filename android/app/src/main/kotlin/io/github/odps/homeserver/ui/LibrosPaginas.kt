package io.github.odps.homeserver.ui

import android.content.Context
import android.graphics.Bitmap
import android.graphics.BitmapFactory
import android.graphics.pdf.PdfRenderer
import android.icu.text.Collator
import android.icu.text.RuleBasedCollator
import androidx.compose.foundation.Image
import androidx.compose.foundation.gestures.awaitEachGesture
import androidx.compose.foundation.gestures.awaitFirstDown
import androidx.compose.foundation.gestures.calculatePan
import androidx.compose.foundation.gestures.calculateZoom
import androidx.compose.foundation.gestures.detectTapGestures
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.pager.HorizontalPager
import androidx.compose.foundation.pager.PagerState
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableFloatStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.produceState
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.graphics.ColorFilter
import androidx.compose.ui.graphics.ColorMatrix
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.graphics.asImageBitmap
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.input.pointer.positionChanged
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.style.TextAlign
import androidx.core.graphics.createBitmap
import io.github.odps.homeserver.descriptor
import io.github.odps.homeserver.nucleo.Fichero
import io.github.odps.homeserver.nucleo.LibroComic
import java.io.IOException
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import kotlinx.coroutines.withContext

private const val MAS_CERCA = 5f
private const val MAX_PUNTOS = 8_000_000 // 32 MB por página, y hay tres a la vez

/** Un libro que es una fila de dibujos: un PDF o un cómic. */
abstract class LibrosPaginas(private val fichero: Fichero) {
    private val uno = Mutex() // PdfRenderer solo abre una página cada vez
    private var cerrado = false
    abstract val cuantas: Int
    abstract fun parte(i: Int): Double
    abstract fun paginaEn(parte: Double): Int

    /** [ancho]: el de la pantalla. Sale más grande, para que al acercarse se lea. */
    protected abstract fun dibuja(i: Int, ancho: Int): Bitmap
    protected open fun suelta() = fichero.close()

    suspend fun pinta(i: Int, ancho: Int): Result<ImageBitmap> = withContext(Dispatchers.IO) {
        try {
            uno.withLock { if (cerrado) throw IOException("cerrado") else Result.success(dibuja(i, ancho).asImageBitmap()) }
        } catch (e: CancellationException) {
            throw e
        } catch (e: Exception) { // PdfRenderer lanza de todo con un PDF roto
            Result.failure(e)
        } catch (e: OutOfMemoryError) {
            Result.failure(e)
        }
    }

    suspend fun cierra() = uno.withLock {
        cerrado = true
        suelta()
    }
}

/** Falla con IOException si no se entiende, y con SecurityException si pide contraseña. */
class LibrosPdf(contexto: Context, fichero: Fichero) : LibrosPaginas(fichero) {
    private val pdf = fichero.descriptor(contexto).let { d ->
        try {
            PdfRenderer(d)
        } catch (e: Exception) {
            d.close()
            throw e
        }
    }
    override val cuantas = pdf.pageCount
    override fun parte(i: Int) = (i + 1.0) / cuantas
    override fun paginaEn(parte: Double) = (Math.round(parte * cuantas).toInt() - 1).coerceIn(0, cuantas - 1)
    override fun suelta() = pdf.close() // cierra también el descriptor, y con él el fichero

    override fun dibuja(i: Int, ancho: Int): Bitmap = pdf.openPage(i).use { p ->
        val w = ancho * 2.0
        val h = w * p.height / p.width
        val menos = minOf(1.0, Math.sqrt(MAX_PUNTOS / (w * h)))
        createBitmap((w * menos).toInt().coerceAtLeast(1), (h * menos).toInt().coerceAtLeast(1)).also {
            it.eraseColor(android.graphics.Color.WHITE)
            p.render(it, null, null, PdfRenderer.Page.RENDER_MODE_FOR_DISPLAY)
        }
    }
}

class LibrosTebeo(fichero: Fichero) : LibrosPaginas(fichero) {
    private val comic = LibroComic(fichero, porNumero())
    override val cuantas = comic.paginas
    override fun parte(i: Int) = comic.parte(i)
    override fun paginaEn(parte: Double) = comic.paginaEn(parte)

    override fun dibuja(i: Int, ancho: Int): Bitmap {
        val datos = comic.pagina(i)
        val o = BitmapFactory.Options().apply { inJustDecodeBounds = true }
        BitmapFactory.decodeByteArray(datos, 0, datos.size, o)
        o.inJustDecodeBounds = false
        o.inSampleSize = 1
        while (o.outWidth / (o.inSampleSize * 2) >= ancho || o.outWidth.toLong() / o.inSampleSize * (o.outHeight / o.inSampleSize) > MAX_PUNTOS) o.inSampleSize *= 2
        return BitmapFactory.decodeByteArray(datos, 0, datos.size, o) ?: throw IOException("no es una imagen que se pueda ver")
    }
}

/** «2.jpg» antes que «10.jpg», como `Intl.Collator` en la web: el orden es el número de página. */
private fun porNumero(): Comparator<String> {
    val c = (Collator.getInstance() as RuleBasedCollator).apply { numericCollation = true }
    return Comparator { a, b -> c.compare(a, b) }
}

/** El blanco del papel, del color del tema. Un cómic se deja como es. */
fun tintePdf(como: LibrosComo): ColorFilter? {
    if (como.tema == "claro") return null
    val (p, t) = como.fondo to como.tinta
    // El blanco pasa a ser el fondo, y el negro, la letra.
    return ColorFilter.colorMatrix(ColorMatrix(floatArrayOf(
        p.red - t.red, 0f, 0f, 0f, t.red * 255,
        0f, p.green - t.green, 0f, 0f, t.green * 255,
        0f, 0f, p.blue - t.blue, 0f, t.blue * 255,
        0f, 0f, 0f, 1f, 0f,
    )))
}

@Composable
fun PaginasDelLibro(paginas: LibrosPaginas, donde: PagerState, como: LibrosComo, tinte: ColorFilter?, toca: (Float) -> Unit) {
    var cerca by remember { mutableStateOf(false) }
    HorizontalPager(donde, Modifier.fillMaxSize(), beyondViewportPageCount = 1, userScrollEnabled = !cerca) { i ->
        val esta = donde.settledPage == i
        Pagina(paginas, i, como, tinte, esta, { cerca = it }, toca)
    }
}

@Composable
private fun Pagina(paginas: LibrosPaginas, i: Int, como: LibrosComo, tinte: ColorFilter?, esta: Boolean, seAcerca: (Boolean) -> Unit, toca: (Float) -> Unit) = BoxWithConstraints(Modifier.fillMaxSize(), Alignment.Center) {
    val ancho = constraints.maxWidth
    val dibujo by produceState<Result<ImageBitmap>?>(null, paginas, i, ancho) { value = paginas.pinta(i, ancho) }
    var escala by remember { mutableFloatStateOf(1f) }
    var corrida by remember { mutableStateOf(Offset.Zero) }
    val alTocar by rememberUpdatedState(toca)
    LaunchedEffect(esta) {
        if (!esta) {
            escala = 1f
            corrida = Offset.Zero
        }
    }
    LaunchedEffect(esta, escala > 1f) { if (esta) seAcerca(escala > 1f) }
    val gestos = Modifier.fillMaxSize()
        .pointerInput(Unit) { detectTapGestures { alTocar(it.x / size.width) } }
        .pointerInput(Unit) {
            // Con dos dedos se acerca; ya cerca, con uno se mueve. Lo demás es del que pasa las páginas.
            awaitEachGesture {
                awaitFirstDown(requireUnconsumed = false)
                do {
                    val e = awaitPointerEvent()
                    if (e.changes.count { it.pressed } > 1 || escala > 1f) {
                        escala = (escala * e.calculateZoom()).coerceIn(1f, MAS_CERCA)
                        val x = size.width * (escala - 1) / 2
                        val y = size.height * (escala - 1) / 2
                        val a = corrida + e.calculatePan()
                        corrida = Offset(a.x.coerceIn(-x, x), a.y.coerceIn(-y, y))
                        e.changes.forEach { if (it.positionChanged()) it.consume() }
                    }
                } while (e.changes.any { it.pressed })
                // Casi del todo alejada es del todo: si no, deslizar movería la página en vez de pasarla.
                if (escala < 1.1f) {
                    escala = 1f
                    corrida = Offset.Zero
                }
            }
        }
        .semantics { contentDescription = "Página ${i + 1} de ${paginas.cuantas}" }
    val d = dibujo
    when {
        d == null -> Box(gestos)
        d.isFailure -> Box(gestos, Alignment.Center) {
            Text("La página ${i + 1} no se puede ver aquí.", style = Estilo.texto, color = como.tinta, textAlign = TextAlign.Center)
        }
        else -> Image(
            d.getOrThrow(), null, gestos.graphicsLayer {
                scaleX = escala
                scaleY = escala
                translationX = corrida.x
                translationY = corrida.y
            },
            contentScale = ContentScale.Fit, colorFilter = tinte,
        )
    }
}
