package io.github.odps.homeserver.ui

import android.graphics.Bitmap
import android.graphics.BitmapFactory
import android.util.LruCache
import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.aspectRatio
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.produceState
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.drawBehind
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.graphics.asImageBitmap
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.semantics.clearAndSetSemantics
import androidx.compose.ui.text.style.Hyphens
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import io.github.odps.homeserver.nucleo.Fallo
import io.github.odps.homeserver.nucleo.Libro
import io.github.odps.homeserver.nucleo.Libros
import io.github.odps.homeserver.nucleo.fallo
import java.io.IOException
import kotlin.math.roundToInt
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.delay
import kotlinx.coroutines.sync.Semaphore
import kotlinx.coroutines.sync.withPermit
import kotlinx.coroutines.withContext

private const val ANCHO = 360 // puntos; una portada ocupa como mucho media pantalla
private const val EN_MEMORIA = 24 shl 20

fun Double.librosPct() = "${(this * 100).roundToInt()} %"

/** Las portadas que se ven: del móvil o, si no están, del servidor, pocas a la vez. */
class LibrosPortadas(private val libros: Libros) {
    private val hechas = object : LruCache<String, Bitmap>(EN_MEMORIA) {
        override fun sizeOf(key: String, value: Bitmap) = value.byteCount
    }
    private val pocas = Semaphore(4)

    fun ya(l: Libro): ImageBitmap? = l.portada?.let { hechas["${l.id} $it"] }?.asImageBitmap()

    suspend fun trae(l: Libro): ImageBitmap? {
        val cual = l.portada ?: return null
        repeat(3) {
            val r = pocas.withPermit { libros.portada(l.id, cual) }
            r.onSuccess { f ->
                val b = withContext(Dispatchers.IO) { runCatching { f.flujo().use { dibuja(it.readBytes()) } }.getOrNull() } ?: return null
                hechas.put("${l.id} $cual", b)
                return b.asImageBitmap()
            }
            if (r.fallo() != Fallo.Limite) return null
            delay(20_000) // hojear una biblioteca grande gasta las del minuto
        }
        return null
    }

    private fun dibuja(datos: ByteArray): Bitmap {
        val o = BitmapFactory.Options().apply { inJustDecodeBounds = true }
        BitmapFactory.decodeByteArray(datos, 0, datos.size, o)
        o.inJustDecodeBounds = false
        o.inSampleSize = 1
        while (o.outWidth / (o.inSampleSize * 2) >= ANCHO) o.inSampleSize *= 2
        return BitmapFactory.decodeByteArray(datos, 0, datos.size, o) ?: throw IOException("no es una imagen")
    }
}

/** La portada, o su título impreso si no tiene o no ha llegado. [vez]: al cambiar, se vuelve a pedir. */
@Composable
fun PortadaLibro(l: Libro, portadas: LibrosPortadas, modifier: Modifier = Modifier, vez: Any? = null) {
    val dibujo by produceState(portadas.ya(l), l.id, l.portada, vez) { value = portadas.ya(l) ?: portadas.trae(l) }
    val forma = RoundedCornerShape(topStart = 3.dp, topEnd = 8.dp, bottomEnd = 2.dp, bottomStart = 2.dp) // el lomo, a la izquierda; abajo, recta: se apoya
    Box(modifier.aspectRatio(2 / 3f).clip(forma).background(aspecto.accentSoft).border(1.dp, color.rule, forma).clearAndSetSemantics {}, Alignment.Center) {
        val d = dibujo
        if (d != null) Image(d, null, Modifier.fillMaxSize(), contentScale = ContentScale.Crop)
        else Text(l.titulo, Modifier.padding(10.dp), style = Estilo.titular.copy(hyphens = Hyphens.Auto, localeList = ESPANOL), color = aspecto.accent, maxLines = 6, overflow = TextOverflow.Ellipsis)
    }
}

/**
 * El estante: una raya que cruza la pantalla entera bajo cada portada. La de cada libro llega de lado a lado, y así
 * no se corta en los huecos ni en una fila a medias; lo que sobra lo recorta quien enseña la lista.
 */
@Composable
fun Modifier.apoyada(): Modifier {
    val raya = color.rule
    return drawBehind {
        val alto = 1.dp.toPx()
        val largo = 4_000.dp.toPx()
        drawRect(raya, Offset(-largo, size.height), Size(2 * largo, alto))
    }
}

/** Lo leído, como una cinta. */
@Composable
fun CintaLibro(parte: Double, modifier: Modifier = Modifier) = Box(modifier.fillMaxWidth().height(4.dp).clip(RoundedCornerShape(2.dp)).background(color.ruleSoft)) {
    Box(Modifier.fillMaxWidth(parte.toFloat().coerceIn(0f, 1f)).height(4.dp).background(aspecto.accent))
}
