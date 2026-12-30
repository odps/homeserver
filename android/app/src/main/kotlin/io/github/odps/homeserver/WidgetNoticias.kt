package io.github.odps.homeserver

import android.os.Build
import android.view.View
import android.widget.RemoteViews
import androidx.annotation.RequiresApi
import io.github.odps.homeserver.nucleo.FilasDeWidget
import io.github.odps.homeserver.nucleo.Homeserver
import io.github.odps.homeserver.nucleo.widgetNoticias
import io.github.odps.homeserver.ui.Rutas
import java.time.Instant

/** Unos titulares sin leer. Al tocar uno, la app lo busca en lo que tiene guardado y abre ese: no vale otra dirección. */
@RequiresApi(Build.VERSION_CODES.S)
class WidgetNoticias : WidgetGuardado(WidgetNoticias) {
    companion object : Pintor(WidgetNoticias::class.java, R.string.noticias) {
        override fun hecho(nucleo: Homeserver) = listOf(nucleo.digest(null).estado)

        override fun pinta(app: Aplicacion, id: Int): Pintado {
            val v = widgetNoticias(app.nucleo.digest(null).estado.value, app.nucleo.suyas, Instant.now())
            val toca = app.abreDesdeWidget(VER_APP, Rutas.NOTICIAS)
            v.frase?.let { return Pintado(app.unaFrase(R.string.noticias, v.de, it, toca), v.hasta) }
            val doble: RemoteViews.() -> Unit = { setViewVisibility(R.id.doble, View.VISIBLE) }
            val vista = app.conFilas(R.string.noticias, v, toca, FilasDeWidget.NOTICIAS.formas(app.letraDeWidget, v.filas.size), doble) { f ->
                v.filas.take(f.filas).mapIndexed { i, n ->
                    app.fila(R.layout.widget_noticia, n.titulo, f.renglones, listOf(n.titulo, n.medio).filter { it.isNotEmpty() }.joinToString(". "), app.abreDesdeWidget(VER_APP, Rutas.NOTICIAS, n.enlace), n.medio)
                        .apply { if (i == 0) setViewVisibility(R.id.filete, View.GONE) }
                } to 0 // las que quedan son muchas más que estas: contarlas engañaría
            }
            return Pintado(vista, v.hasta)
        }
    }
}
