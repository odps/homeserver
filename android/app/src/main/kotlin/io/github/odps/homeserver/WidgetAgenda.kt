package io.github.odps.homeserver

import android.app.Activity
import android.appwidget.AppWidgetManager
import android.content.Context
import android.content.Intent
import android.os.Build
import android.os.Bundle
import android.widget.RemoteViews
import androidx.activity.ComponentActivity
import androidx.activity.compose.setContent
import androidx.activity.enableEdgeToEdge
import androidx.annotation.RequiresApi
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.safeDrawingPadding
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.core.content.edit
import io.github.odps.homeserver.nucleo.FilaWidgetAgenda
import io.github.odps.homeserver.nucleo.FilasDeWidget
import io.github.odps.homeserver.nucleo.Homeserver
import io.github.odps.homeserver.nucleo.caben
import io.github.odps.homeserver.nucleo.cosas
import io.github.odps.homeserver.nucleo.widgetAgenda
import io.github.odps.homeserver.ui.AcentoAgenda
import io.github.odps.homeserver.ui.AcentoInicio
import io.github.odps.homeserver.ui.Boton
import io.github.odps.homeserver.ui.Estilo
import io.github.odps.homeserver.ui.Medida
import io.github.odps.homeserver.ui.Tema
import io.github.odps.homeserver.ui.Titulo
import io.github.odps.homeserver.ui.aire
import io.github.odps.homeserver.ui.color
import java.time.Instant
import kotlinx.coroutines.launch

private const val AGENDA = "agenda"

// Cómo se quiere cada widget puesto. Aquí no hay nada de la agenda.
private fun Context.puestos() = getSharedPreferences("widgets", Context.MODE_PRIVATE)
private fun horas(id: Int) = "agenda-solo-horas-$id" // también los de «Hoy toca»: el número no se repite entre widgets

/** Lo que se eligió en [PonAgendaActivity]. */
internal fun Context.soloHoras(id: Int) = puestos().getBoolean(horas(id), false)
internal fun Context.olvidaWidgets(cuales: IntArray) = puestos().edit { cuales.forEach { remove(horas(it)) } }

/** Lo que queda hoy y lo de mañana. Cada uno puede enseñar solo las horas: se elige al ponerlo. */
@RequiresApi(Build.VERSION_CODES.S)
class WidgetAgenda : WidgetGuardado(WidgetAgenda) {
    override fun onDeleted(contexto: Context, cuales: IntArray) = contexto.olvidaWidgets(cuales)

    companion object : Pintor(WidgetAgenda::class.java, R.string.agenda) {
        override fun hecho(nucleo: Homeserver) = listOf(nucleo.agenda.hoy.estado)

        override fun pinta(app: Aplicacion, id: Int): Pintado {
            val v = widgetAgenda(app.nucleo.agenda.hoy.estado.value, app.nucleo.suyas, app.soloHoras(id), Instant.now())
            val toca = app.abreDesdeWidget(VER_APP, AGENDA)
            v.frase?.let { return Pintado(app.unaFrase(R.string.agenda, v.de, it, toca), v.hasta) }
            val vista = app.conFilas(R.string.agenda, v, toca, FilasDeWidget.AGENDA.formas(app.letraDeWidget, v.filas.size)) { f ->
                val caben = v.filas.caben(f.filas)
                caben.map { x ->
                    when (x) {
                        is FilaWidgetAgenda.Dia -> RemoteViews(app.packageName, R.layout.widget_agenda_dia).apply { setTextViewText(R.id.dia, x.texto) }
                        is FilaWidgetAgenda.Cosa -> app.fila(if (f.apilada) R.layout.widget_agenda_apilada else R.layout.widget_agenda_fila, x.texto, f.renglones, x.dice, toca, x.hasta.orEmpty().takeIf { !f.apilada }).apply {
                            setTextViewText(R.id.cuando, if (f.apilada) listOfNotNull(x.cuando.ifEmpty { "todo el día" }, x.hasta).joinToString(", ") else x.cuando.padStart(5, '\u00a0')) // con huecos: así el carril va recto
                            if (x.ya) setColor(R.id.cuando, "setTextColor", R.color.agenda)
                        }
                    }
                } to v.filas.cosas() - caben.cosas()
            }
            return Pintado(vista, v.hasta)
        }
    }
}

/** Al poner el de Agenda o «Hoy toca», y cuando se vuelve a sus ajustes: qué puede ver quien mire la pantalla. */
@RequiresApi(Build.VERSION_CODES.S)
class PonAgendaActivity : ComponentActivity() {
    override fun onCreate(savedInstanceState: Bundle?) {
        enableEdgeToEdge()
        super.onCreate(savedInstanceState)
        val id = intent.getIntExtra(AppWidgetManager.EXTRA_APPWIDGET_ID, AppWidgetManager.INVALID_APPWIDGET_ID)
        val dice = Intent().putExtra(AppWidgetManager.EXTRA_APPWIDGET_ID, id)
        setResult(Activity.RESULT_CANCELED, dice)
        val deHoy = id in widgets(WidgetHoy::class.java)
        if (!deHoy && id !in widgets(WidgetAgenda::class.java)) return finish()
        val nombre = getString(if (deHoy) R.string.hoy_toca else R.string.agenda)
        title = nombre
        setContent {
            Tema(if (deHoy) AcentoInicio else AcentoAgenda) {
                Elige(nombre, if (deHoy) "«17:00 Una cita», «Una tarea vencida», «Falta un hábito»" else "«17:00 Cita, hasta las 18:00»") { soloHoras ->
                    puestos().edit { putBoolean(horas(id), soloHoras) }
                    aplicacion.run { ambito.launch { (if (deHoy) WidgetHoy else WidgetAgenda).ahora(this@run) } }
                    setResult(Activity.RESULT_OK, dice)
                    finish()
                }
            }
        }
    }
}

@Composable
private fun Elige(nombre: String, soloHoras: String, pon: (Boolean) -> Unit) = Box(Modifier.fillMaxSize().background(color.paper).safeDrawingPadding(), Alignment.TopCenter) {
    Column(Modifier.widthIn(max = Medida.ancho).fillMaxWidth().verticalScroll(rememberScrollState()).padding(horizontal = Medida.s3), Arrangement.spacedBy(Medida.s3)) {
        Titulo("¿Qué enseña el widget?", Modifier.padding(top = aire), nombre)
        Text("La pantalla de inicio la ve cualquiera que tenga el móvil delante.", style = Estilo.texto, color = color.ink2)
        Opcion("Todo", "«17:00 Dentista»", "Enseñar todo") { pon(false) }
        Opcion("Solo las horas", "$soloHoras. Ni títulos ni nombres", "Enseñar solo las horas") { pon(true) }
        Text("Para cambiarlo después, mantén pulsado el widget.", Modifier.padding(bottom = Medida.s4), style = Estilo.menor, color = color.muted)
    }
}

@Composable
private fun Opcion(titulo: String, ejemplo: String, boton: String, onClick: () -> Unit) = Column(verticalArrangement = Arrangement.spacedBy(Medida.s1)) {
    Text(titulo, style = Estilo.titular, color = color.ink)
    Text(ejemplo, style = Estilo.cuerpo, color = color.muted)
    Boton(boton, Modifier.fillMaxWidth().padding(top = Medida.s1), onClick = onClick)
}
