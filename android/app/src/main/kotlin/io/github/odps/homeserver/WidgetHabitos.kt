package io.github.odps.homeserver

import android.annotation.SuppressLint
import android.app.AlarmManager
import android.app.PendingIntent
import android.appwidget.AppWidgetManager
import android.appwidget.AppWidgetProvider
import android.content.Context
import android.content.Intent
import android.graphics.Typeface
import android.os.Build
import android.text.SpannableStringBuilder
import android.text.Spanned
import android.text.style.StyleSpan
import android.view.View
import android.widget.RemoteViews
import androidx.annotation.RequiresApi
import io.github.odps.homeserver.nucleo.HabitosPantalla
import io.github.odps.homeserver.nucleo.SIN_UNIR
import io.github.odps.homeserver.ui.FilaHabito
import io.github.odps.homeserver.ui.diaLargo
import io.github.odps.homeserver.ui.filasHabitos
import java.time.LocalDate
import kotlinx.coroutines.Job
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlinx.coroutines.withTimeoutOrNull

/** Se ha tocado fuera de las filas: abrir Hábitos. */
const val VER_HABITOS = "io.github.odps.homeserver.VER_HABITOS"

private const val TOCAR = "io.github.odps.homeserver.TOCAR_HABITO"
private const val MEDIANOCHE = "io.github.odps.homeserver.OTRO_DIA_HABITOS"
private const val ID = "id"
private const val UN_MOMENTO = 900L // con varios toques seguidos se dibuja una vez: si se dibuja con el dedo puesto, ese toque se pierde
private const val TIEMPO = 5_000L // mientras se refresca, los toques esperan: poco
private const val TOPE = 50 // todas las filas viajan juntas, y Android pone un tope

/**
 * Los hábitos de hoy, en la pantalla de inicio del móvil: una casilla los de sí o no, y los de cantidad, una fila que
 * suma. Desde Android 12, como [WidgetCompra]. Del diario no enseña nada.
 */
@RequiresApi(Build.VERSION_CODES.S)
class WidgetHabitos : AppWidgetProvider() {
    override fun onReceive(contexto: Context, intent: Intent) {
        if (intent.action == MEDIANOCHE) return onUpdate(contexto, AppWidgetManager.getInstance(contexto), IntArray(0))
        if (intent.action != TOCAR) return super.onReceive(contexto, intent)
        val id = intent.getStringExtra(ID) ?: return
        val app = contexto.aplicacion
        val habitos = app.nucleo.habitos
        // El siguiente toque no llega hasta que este acaba: en cuanto está en el disco, y la red va por su cuenta.
        val espera = goAsync()
        var acabado = false
        val apuntada = {
            acabado = true
            enUnMomento(app) // la cuenta, ya: Android puede parar la app antes de que conteste el servidor
            espera.finish()
        }
        app.ambito.launch {
            try {
                // La casilla dice cómo ha quedado; las filas de cantidad no lo llevan.
                if (!intent.hasExtra(RemoteViews.EXTRA_CHECKED)) habitos.toca(id, habitos.hoy, apuntada)
                else habitos.pon(id, habitos.hoy, if (intent.getBooleanExtra(RemoteViews.EXTRA_CHECKED, true)) 1.0 else 0.0, apuntada)
            } finally {
                if (!acabado) espera.finish()
                enUnMomento(app) // también si no se ha apuntado: la casilla ya se ha movido sola
            }
            // Android puede no dejar salir a la red a una app sin nada delante: a la tarea, sí.
            if (app.nucleo.pendientes.value > 0) Tareas.alVolverLaRed(app, yaMismo = true)
        }
    }

    override fun onDisabled(contexto: Context) = contexto.getSystemService(AlarmManager::class.java).cancel(otroDia(contexto))

    /** Al ponerlo, al encender el móvil, al cambiar de día y cada media hora, que es lo mínimo. */
    override fun onUpdate(contexto: Context, gestor: AppWidgetManager, cuales: IntArray) {
        val app = contexto.aplicacion
        val espera = goAsync()
        app.ambito.launch {
            try {
                pinta(app)
                if (app.nucleo.vinculo.value != null && withTimeoutOrNull(TIEMPO) { app.nucleo.habitos.pantalla.refresca() } == true) pinta(app)
            } finally {
                espera.finish()
            }
        }
    }

    companion object {
        private var dibujo: Job? = null

        fun enUnMomento(app: Aplicacion) {
            dibujo?.cancel()
            dibujo = app.ambito.launch {
                delay(UN_MOMENTO)
                pinta(app)
            }
        }

        /** Al desvincular, sin esperar a nada: la app puede morir justo después. */
        fun borra(app: Aplicacion) {
            dibujo?.cancel()
            app.getSystemService(AlarmManager::class.java).cancel(otroDia(app))
            pon(app, null)
        }

        private suspend fun pinta(app: Aplicacion) = pon(app, app.nucleo.habitos.pantalla.loGuardado())

        /** Desde aquí no se espera a nada: lo que se enseña es de quien está unido ahora. */
        private fun pon(app: Aplicacion, v: HabitosPantalla?) {
            val cuales = app.widgets(WidgetHabitos::class.java)
            if (cuales.isEmpty()) return
            val unido = app.nucleo.vinculo.value != null
            if (unido) app.despiertaWidget(app.nucleo.habitos.cambiaDeDia, otroDia(app))
            AppWidgetManager.getInstance(app).updateAppWidget(cuales, vista(app, unido, v.takeIf { unido }, app.nucleo.habitos.hoy))
        }

        private fun otroDia(app: Context): PendingIntent =
            PendingIntent.getBroadcast(app, 0, Intent(MEDIANOCHE, null, app, WidgetHabitos::class.java), PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT)

        private fun vista(app: Context, unido: Boolean, v: HabitosPantalla?, hoy: LocalDate) = RemoteViews(app.packageName, R.layout.widget_habitos).apply {
            val filas = v?.let { filasHabitos(it, hoy) }.orEmpty()
            // La cuenta, delante: con la letra grande no cabe todo.
            setTextViewText(R.id.cuenta, listOfNotNull(v?.cuenta(hoy)?.takeIf { it.second > 0 }?.let { "${it.first} de ${it.second}" }, diaLargo(hoy)).joinToString(" · "))
            setViewVisibility(R.id.cuenta, if (v == null) View.GONE else View.VISIBLE)
            setViewVisibility(R.id.lista, if (filas.isEmpty()) View.GONE else View.VISIBLE)
            setViewVisibility(R.id.nada, if (filas.isEmpty()) View.VISIBLE else View.GONE)
            setTextViewText(
                R.id.nada,
                when {
                    !unido -> SIN_UNIR
                    v == null -> "Abre Hábitos una vez, y los tendrás aquí."
                    v.habitos.isEmpty() -> "Aún no tienes hábitos. Toca para crear uno."
                    else -> "Hoy no toca nada."
                },
            )
            setOnClickPendingIntent(R.id.titulo, app.abreDesdeWidget(VER_HABITOS))
            setOnClickPendingIntent(R.id.nada, app.abreDesdeWidget(VER_HABITOS))
            // Puede cambiar para que cada fila ponga su id; a quién va, no.
            setPendingIntentTemplate(
                R.id.lista,
                PendingIntent.getBroadcast(
                    app, 0, Intent(TOCAR, null, app, WidgetHabitos::class.java).addFlags(Intent.FLAG_RECEIVER_FOREGROUND),
                    PendingIntent.FLAG_MUTABLE or PendingIntent.FLAG_UPDATE_CURRENT,
                ),
            )
            setRemoteAdapter(R.id.lista, coleccion(app, filas))
        }

        @SuppressLint("RemoteViewLayout") // CheckBox vale desde Android 12, y lint mira el mínimo de la app
        private fun coleccion(app: Context, filas: List<FilaHabito>) = RemoteViews.RemoteCollectionItems.Builder().run {
            setHasStableIds(true)
            setViewTypeCount(3)
            filas.take(TOPE).forEach { f ->
                val toca = Intent().putExtra(ID, f.id)
                addItem(f.id.hashCode().toLong(), if (f.cuanto == null) RemoteViews(app.packageName, R.layout.widget_habito).apply {
                    setTextViewText(R.id.habito, f.nombre)
                    setCompoundButtonChecked(R.id.habito, f.hecho)
                    setOnCheckedChangeResponse(R.id.habito, RemoteViews.RemoteResponse.fromFillInIntent(toca))
                } else RemoteViews(app.packageName, R.layout.widget_habito_suma).apply {
                    setTextViewText(R.id.habito_suma, SpannableStringBuilder(f.nombre).append("  ").append(f.cuanto, StyleSpan(Typeface.BOLD), Spanned.SPAN_EXCLUSIVE_EXCLUSIVE))
                    setTextViewCompoundDrawablesRelative(R.id.habito_suma, if (f.hecho) R.drawable.habitos_hecho else R.drawable.habitos_mas, 0, 0, 0)
                    setOnClickFillInIntent(R.id.habito_suma, toca)
                })
            }
            if (filas.size > TOPE) addItem(-1, RemoteViews(app.packageName, R.layout.widget_mas).apply { setTextViewText(R.id.quedan, "Y ${filas.size - TOPE} más, en la app") })
            build()
        }
    }
}
