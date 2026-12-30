package io.github.odps.homeserver

import android.annotation.SuppressLint
import android.app.PendingIntent
import android.appwidget.AppWidgetManager
import android.appwidget.AppWidgetProvider
import android.content.ComponentName
import android.content.Context
import android.content.Intent
import android.graphics.Typeface
import android.os.Build
import android.text.SpannableStringBuilder
import android.text.Spanned
import android.text.style.RelativeSizeSpan
import android.text.style.StyleSpan
import android.view.View
import android.widget.RemoteViews
import androidx.annotation.RequiresApi
import io.github.odps.homeserver.nucleo.Lista
import io.github.odps.homeserver.ui.FilaWidget
import io.github.odps.homeserver.ui.filasWidget
import io.github.odps.homeserver.ui.porComprar
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext

private const val VER = "io.github.odps.homeserver.VER_COMPRA"
private const val ANADIR = "io.github.odps.homeserver.ANADIR_COMPRA"
private const val TACHAR = "io.github.odps.homeserver.TACHAR_COMPRA"
private const val ID = "id"
private const val SE_VE = 1_200L // lo recién tachado, antes de irse: da tiempo a arrepentirse

/** Lo que se ha tocado en el widget para abrir la app. */
enum class CompraTocada {
    LISTA, ANADIR;

    companion object {
        fun de(i: Intent) = when (i.action) {
            VER -> LISTA
            io.github.odps.homeserver.ANADIR -> ANADIR
            else -> null
        }
    }
}

/**
 * Lo que falta por comprar, en la pantalla de inicio del móvil. Se tacha desde él: la casilla
 * cambia en el momento, y la fila se va poco después. Desde Android 12: antes está apagado en
 * el manifiesto.
 */
@RequiresApi(Build.VERSION_CODES.S)
class WidgetCompra : AppWidgetProvider() {
    override fun onReceive(contexto: Context, intent: Intent) {
        if (intent.action != TACHAR) return super.onReceive(contexto, intent)
        val id = intent.getStringExtra(ID) ?: return
        val hecha = intent.getBooleanExtra(RemoteViews.EXTRA_CHECKED, true)
        val app = contexto.aplicacion
        // El siguiente toque no llega hasta que este acaba: en cuanto está en el disco, y la red va por su cuenta.
        val espera = goAsync()
        var acabado = false
        val apuntada = {
            acabado = true
            enUnMomento(app)
            espera.finish()
        }
        app.ambito.launch {
            try {
                app.nucleo.compra.marca(id, hecha, apuntada)
            } finally {
                if (!acabado) espera.finish()
                enUnMomento(app) // también si no se ha apuntado: la casilla ya se ha movido sola
            }
            // Android puede no dejar salir a la red a una app sin nada delante: a la tarea, sí.
            if (app.nucleo.pendientes.value > 0) Tareas.alVolverLaRed(app, yaMismo = true)
        }
    }

    /** Al ponerlo, al encender el móvil y cada media hora, que es lo mínimo. */
    override fun onUpdate(contexto: Context, gestor: AppWidgetManager, cuales: IntArray) {
        val app = contexto.aplicacion
        val espera = goAsync()
        app.ambito.launch {
            try {
                if (dibujo?.isActive != true) pinta(app) // si no, ya va: adelantarlo quitaría la fila bajo el dedo
            } finally {
                espera.finish()
            }
            // Con la tarea va [alDia]: aquí haría esperar a los toques. Solo unido: entonces hay tareas de cada día, y
            // sin ninguna otra WorkManager, al acabar la última, hace que Android llame otra vez aquí, sin fin.
            if (app.nucleo.vinculo.value != null) Tareas.alVolverLaRed(app, yaMismo = true)
        }
    }

    companion object {
        private var dibujo: Job? = null

        /** Con varios cambios seguidos, una vez: que no se muevan las filas mientras se tachan. */
        fun enUnMomento(app: Aplicacion) {
            dibujo?.cancel()
            dibujo = app.ambito.launch {
                delay(SE_VE)
                pinta(app)
            }
        }

        /** Al desvincular, sin esperar a nada: la app puede morir justo después. */
        fun borra(app: Aplicacion) {
            dibujo?.cancel()
            pon(app, null)
        }

        /** Desde la tarea: la lista de ahora, si hay dónde enseñarla. */
        suspend fun alDia(app: Aplicacion) {
            if (puestos(app).isEmpty() || app.nucleo.vinculo.value == null) return
            app.nucleo.compra.refresca()
            withContext(Dispatchers.Main.immediate) {
                // Lo recién tachado aún se puede destachar: sin su fila, el segundo toque daría en la de debajo.
                while (dibujo?.isActive == true) dibujo?.join()
                pinta(app)
            }
        }

        private suspend fun pinta(app: Aplicacion) = pon(app, app.nucleo.compra.loGuardado())

        private fun puestos(app: Aplicacion): IntArray =
            AppWidgetManager.getInstance(app)?.getAppWidgetIds(ComponentName(app, WidgetCompra::class.java)) ?: IntArray(0) // null: sin widgets en este aparato

        /** Desde aquí no se espera a nada: lo que se enseña es de quien está unido ahora. */
        private fun pon(app: Aplicacion, v: Lista?) {
            val cuales = puestos(app)
            if (cuales.isEmpty()) return
            val unido = app.nucleo.vinculo.value != null
            AppWidgetManager.getInstance(app).updateAppWidget(cuales, vista(app, unido, v.takeIf { unido }))
        }

        private fun vista(app: Context, unido: Boolean, v: Lista?) = RemoteViews(app.packageName, R.layout.widget_compra).apply {
            val filas = v?.let { filasWidget(it) }.orEmpty()
            val rechazado = v?.porMandar?.count { it.motivo != null } ?: 0
            val cuenta = listOfNotNull(v?.let { porComprar(it.faltan, it.enElCarro) }, "$rechazado sin añadir".takeIf { rechazado > 0 })
            setTextViewText(R.id.cuenta, cuenta.joinToString(" · "))
            setViewVisibility(R.id.cuenta, if (cuenta.isEmpty()) View.GONE else View.VISIBLE)
            setViewVisibility(R.id.mas, if (unido) View.VISIBLE else View.GONE)
            setViewVisibility(R.id.lista, if (filas.isEmpty()) View.GONE else View.VISIBLE)
            setViewVisibility(R.id.nada, if (filas.isEmpty()) View.VISIBLE else View.GONE)
            setTextViewText(
                R.id.nada,
                when {
                    !unido -> "Abre Homeserver y une este móvil a tu servidor."
                    v == null -> "Abre la lista una vez, y la tendrás aquí."
                    v.enElCarro > 0 -> "Ya está todo. Toca para terminar la compra."
                    else -> "No falta nada. Toca + para añadir algo."
                },
            )
            setOnClickPendingIntent(R.id.titulo, abre(app, VER))
            setOnClickPendingIntent(R.id.nada, abre(app, VER))
            setOnClickPendingIntent(R.id.mas, abre(app, ANADIR))
            // Puede cambiar para que cada fila ponga su id; a quién va, no.
            setPendingIntentTemplate(
                R.id.lista,
                PendingIntent.getBroadcast(
                    app, 0, Intent(TACHAR, null, app, WidgetCompra::class.java).addFlags(Intent.FLAG_RECEIVER_FOREGROUND),
                    PendingIntent.FLAG_MUTABLE or PendingIntent.FLAG_UPDATE_CURRENT,
                ),
            )
            setRemoteAdapter(R.id.lista, coleccion(app, filas))
        }

        @SuppressLint("RemoteViewLayout") // CheckBox vale desde Android 12, y lint mira el mínimo de la app
        private fun coleccion(app: Context, filas: List<FilaWidget>) = RemoteViews.RemoteCollectionItems.Builder().run {
            setHasStableIds(true)
            setViewTypeCount(3)
            filas.forEach { f ->
                val (clave, fila) = when (f) {
                    is FilaWidget.Titulo -> "s ${f.texto}" to RemoteViews(app.packageName, R.layout.widget_seccion).apply { setTextViewText(R.id.seccion, f.texto) }
                    is FilaWidget.Mas -> "mas" to RemoteViews(app.packageName, R.layout.widget_mas).apply { setTextViewText(R.id.quedan, "Y ${f.cuantas} más, en la app") }
                    is FilaWidget.Falta -> f.id to RemoteViews(app.packageName, R.layout.widget_cosa).apply {
                        setTextViewText(R.id.cosa, texto(f))
                        setCompoundButtonChecked(R.id.cosa, false)
                        setOnCheckedChangeResponse(R.id.cosa, RemoteViews.RemoteResponse.fromFillInIntent(Intent().putExtra(ID, f.id)))
                    }
                }
                addItem(clave.hashCode().toLong(), fila)
            }
            build()
        }

        /** Sin colores: los pone la fila, que sabe si es de noche. */
        private fun texto(f: FilaWidget.Falta) = SpannableStringBuilder(f.nombre).apply {
            f.cantidad?.let { append("  ").append(it, StyleSpan(Typeface.BOLD), Spanned.SPAN_EXCLUSIVE_EXCLUSIVE) }
            f.nota?.let { append("\n").append(it, RelativeSizeSpan(.85f), Spanned.SPAN_EXCLUSIVE_EXCLUSIVE) }
        }

        private fun abre(app: Context, que: String): PendingIntent = PendingIntent.getActivity(
            app, 0,
            Intent(que, null, app, MainActivity::class.java)
                .setFlags(Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_ACTIVITY_CLEAR_TOP or Intent.FLAG_ACTIVITY_SINGLE_TOP),
            PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT,
        )
    }
}
