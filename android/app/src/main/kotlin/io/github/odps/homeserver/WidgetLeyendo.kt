package io.github.odps.homeserver

import android.graphics.Bitmap
import android.graphics.BitmapFactory
import android.graphics.BitmapShader
import android.graphics.Canvas
import android.graphics.Matrix
import android.graphics.Paint
import android.graphics.Path
import android.graphics.RectF
import android.graphics.Shader
import android.os.Build
import android.util.SizeF
import android.view.View
import android.widget.RemoteViews
import androidx.annotation.RequiresApi
import androidx.core.graphics.createBitmap
import io.github.odps.homeserver.nucleo.FormaLeyendo
import io.github.odps.homeserver.nucleo.Homeserver
import io.github.odps.homeserver.nucleo.Leyendo
import io.github.odps.homeserver.nucleo.Libro
import io.github.odps.homeserver.nucleo.SitioPortada
import io.github.odps.homeserver.nucleo.formasLeyendo
import io.github.odps.homeserver.nucleo.widgetLeyendo
import java.time.Instant
import kotlin.math.roundToInt
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.flow.Flow
import kotlinx.coroutines.withContext

private const val ANCHO = 240 // puntos: viaja a la pantalla de inicio con cada cambio
private const val ALTO = 360

/** El libro o el artículo que se dejó a medias. Al tocarlo, se abre por donde iba. */
@RequiresApi(Build.VERSION_CODES.S)
class WidgetLeyendo : WidgetGuardado(WidgetLeyendo) {
    companion object : Pintor(WidgetLeyendo::class.java, R.string.leyendo) {
        private var portada: Pair<String, Bitmap>? = null

        override fun hecho(nucleo: Homeserver): List<Flow<Any?>> = nucleo.run { listOf(libros.inicio.estado, leer.lista.estado, leer.sitios) }

        private fun hay(nucleo: Homeserver) = nucleo.run { widgetLeyendo(libros.inicio.estado.value, leer.lista.estado.value, leer.sitios.value, suyas, Instant.now()) }

        override suspend fun prepara(app: Aplicacion) {
            val l = hay(app.nucleo).filas.firstOrNull()?.libro
            if (l == null) portada = null else if (portada?.first != clave(l)) portada = trae(app.nucleo, l)?.let { clave(l) to it }
        }

        override fun olvida() {
            portada = null
        }

        private fun clave(l: Libro) = "${l.id} ${l.portada}"

        /** Solo si ya está en el móvil: la bajan las pantallas de Libros. */
        private suspend fun trae(nucleo: Homeserver, l: Libro): Bitmap? {
            val f = nucleo.libros.takeIf { l.portada != null }?.portadaGuardada(l.id) ?: return null
            return withContext(Dispatchers.IO) { runCatching { f.flujo().use { dibuja(it.readBytes()) } }.getOrNull() }
        }

        override fun pinta(app: Aplicacion, id: Int): Pintado {
            val v = hay(app.nucleo)
            val suyas = app.nucleo.suyas
            val l = v.filas.firstOrNull()
                ?: return Pintado(app.unaFrase(R.string.leyendo, null, v.frase.orEmpty(), app.abreDesdeWidget(VER_APP, listOf("libros", "leer").firstOrNull { suyas == null || it in suyas } ?: "inicio")), v.hasta)
            val dibujo = l.libro?.let { x -> portada?.takeIf { it.first == clave(x) }?.second }
            return Pintado(RemoteViews(formasLeyendo(app.letraDeWidget).associate { SizeF(it.ancho, it.alto) to vista(app, l, dibujo, it) }), v.hasta)
        }

        private fun vista(app: Aplicacion, l: Leyendo, dibujo: Bitmap?, f: FormaLeyendo) =
            RemoteViews(app.packageName, if (f.portada == SitioPortada.ARRIBA) R.layout.widget_leyendo_alto else R.layout.widget_leyendo).apply {
                val tinta = if (l.libro != null) R.color.libros else R.color.leer
                val conPortada = f.portada != SitioPortada.NO
                setViewVisibility(R.id.portada, if (conPortada && l.libro != null) View.VISIBLE else View.GONE)
                if (conPortada && dibujo != null) setImageViewBitmap(R.id.portada, dibujo) else setImageViewResource(R.id.portada, R.drawable.widget_libro)
                setViewVisibility(R.id.minutos, if (conPortada && l.minutos != null) View.VISIBLE else View.GONE)
                setTextViewText(R.id.cuantos, "${l.minutos ?: ""}")
                if (f.portada != SitioPortada.ARRIBA) {
                    setViewVisibility(R.id.rotulo, if (f.rotulo) View.VISIBLE else View.GONE)
                    setColor(R.id.rotulo, "setTextColor", tinta)
                }
                setTextViewText(R.id.texto, l.titulo)
                setInt(R.id.texto, "setMaxLines", f.renglones)
                setTextViewText(R.id.lado, l.como)
                setProgressBar(R.id.avance, 100, (l.parte * 100).roundToInt(), false)
                setColorStateList(R.id.avance, "setProgressTintList", tinta)
                setContentDescription(android.R.id.background, "Seguir leyendo ${l.titulo}. ${l.como}")
                setOnClickPendingIntent(android.R.id.background, app.abreDesdeWidget(VER_APP, l.app, l.id))
            }

        /** Entera, a dos por tres y con las esquinas de un libro: el lomo, a la izquierda. */
        private fun dibuja(datos: ByteArray): Bitmap? {
            val o = BitmapFactory.Options().apply { inJustDecodeBounds = true }
            BitmapFactory.decodeByteArray(datos, 0, datos.size, o)
            o.inJustDecodeBounds = false
            o.inSampleSize = 1
            while (o.outWidth / (o.inSampleSize * 2) >= ANCHO) o.inSampleSize *= 2
            val b = BitmapFactory.decodeByteArray(datos, 0, datos.size, o) ?: return null
            val escala = maxOf(ANCHO.toFloat() / b.width, ALTO.toFloat() / b.height)
            val pincel = Paint(Paint.ANTI_ALIAS_FLAG or Paint.FILTER_BITMAP_FLAG).apply {
                shader = BitmapShader(b, Shader.TileMode.CLAMP, Shader.TileMode.CLAMP).apply {
                    setLocalMatrix(Matrix().apply {
                        setScale(escala, escala)
                        postTranslate((ANCHO - b.width * escala) / 2, (ALTO - b.height * escala) / 2)
                    })
                }
            }
            val forma = Path().apply { addRoundRect(RectF(0f, 0f, ANCHO.toFloat(), ALTO.toFloat()), floatArrayOf(8f, 8f, 22f, 22f, 6f, 6f, 6f, 6f), Path.Direction.CW) }
            return createBitmap(ANCHO, ALTO).also { Canvas(it).drawPath(forma, pincel) }
        }
    }
}
