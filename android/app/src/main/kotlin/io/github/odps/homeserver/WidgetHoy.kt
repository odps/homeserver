package io.github.odps.homeserver

import android.content.Context
import android.os.Build
import android.view.View
import androidx.annotation.RequiresApi
import io.github.odps.homeserver.nucleo.FilasDeWidget
import io.github.odps.homeserver.nucleo.Homeserver
import io.github.odps.homeserver.nucleo.dice
import io.github.odps.homeserver.nucleo.widgetHoy
import io.github.odps.homeserver.ui.AppsNativas
import io.github.odps.homeserver.ui.Rutas
import java.time.Instant

/** La franja «Hoy» del inicio, fuera de la app. Cada línea abre la suya. Como el de Agenda, puede ir sin títulos. */
@RequiresApi(Build.VERSION_CODES.S)
class WidgetHoy : WidgetGuardado(WidgetHoy) {
    override fun onDeleted(contexto: Context, cuales: IntArray) = contexto.olvidaWidgets(cuales)

    companion object : Pintor(WidgetHoy::class.java, R.string.hoy_toca) {
        override fun hecho(nucleo: Homeserver) = nucleo.run { listOf(agenda.hoy.estado, entreno.hoy.estado, habitos.pantalla.estado, libros.inicio.estado) }

        override fun pinta(app: Aplicacion, id: Int): Pintado {
            val v = app.nucleo.run { widgetHoy(agenda.hoy.estado.value, entreno.hoy.estado.value, habitos.pantalla.estado.value, libros.inicio.estado.value, suyas, Instant.now(), app.soloHoras(id)) }
            val toca = app.abreDesdeWidget(VER_APP, Rutas.INICIO)
            v.frase?.let { return Pintado(app.unaFrase(R.string.hoy_toca, v.de, it, toca), v.hasta) }
            val vista = app.conFilas(R.string.hoy_toca, v, toca, FilasDeWidget.HOY.formas(app.letraDeWidget, v.filas.size)) { f ->
                v.filas.take(f.filas).map { l ->
                    val suya = AppsNativas[l.app]?.titulo.orEmpty()
                    app.fila(
                        if (f.apilada) R.layout.widget_hoy_apilada else R.layout.widget_hoy_fila, l.texto, f.renglones,
                        l.dice(suya), app.abreDesdeWidget(VER_APP, l.app), suya.takeIf { !f.apilada },
                    ).apply {
                        setTextViewText(R.id.cuando, if (f.apilada) listOf(l.cuando, suya).filter { it.isNotEmpty() }.joinToString(" · ") else l.cuando.ifEmpty { "●" })
                        if (l.mal) setColor(R.id.cuando, "setTextColor", R.color.danger)
                        if (!f.cabecera) setViewVisibility(R.id.filete, View.GONE)
                    }
                } to v.filas.size - minOf(f.filas, v.filas.size)
            }
            return Pintado(vista, v.hasta)
        }
    }
}
