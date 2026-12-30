package io.github.odps.homeserver

import android.annotation.SuppressLint
import android.app.AlarmManager
import android.app.PendingIntent
import android.appwidget.AppWidgetManager
import android.appwidget.AppWidgetProvider
import android.content.ComponentName
import android.content.Context
import android.content.Intent
import android.os.Build
import android.util.SizeF
import android.view.Gravity
import android.view.View
import android.widget.RemoteViews
import androidx.annotation.RequiresApi
import androidx.annotation.StringRes
import io.github.odps.homeserver.nucleo.Estado
import io.github.odps.homeserver.nucleo.FormaWidget
import io.github.odps.homeserver.nucleo.Homeserver
import io.github.odps.homeserver.nucleo.SIN_UNIR
import io.github.odps.homeserver.nucleo.VistaWidget
import java.time.Instant
import kotlinx.coroutines.Job
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.Flow
import kotlinx.coroutines.flow.combine
import kotlinx.coroutines.flow.distinctUntilChanged
import kotlinx.coroutines.flow.drop
import kotlinx.coroutines.flow.map
import kotlinx.coroutines.launch

// Lo que comparten los widgets. Compra y Hábitos se tocan, y tienen lo suyo; los demás solo enseñan, y son de [Pintor].

private const val OTRO_RATO = "io.github.odps.homeserver.OTRO_RATO"
private const val MARGEN = 10 * 60_000L // lo mínimo sin permiso para alarmas exactas
private const val UN_MOMENTO = 900L // con varios cambios seguidos se dibuja una vez

/** Los que hay puestos. Ninguno, si este aparato no admite widgets. */
internal fun Context.widgets(clase: Class<out AppWidgetProvider>): IntArray {
    val gestor: AppWidgetManager = AppWidgetManager.getInstance(this) ?: return IntArray(0)
    return gestor.getAppWidgetIds(ComponentName(this, clase))
}

/** Abre la app desde un widget. Cerrado: ni se le puede añadir nada ni cambiar a quién va. */
internal fun Context.abreDesdeWidget(que: String?, app: String? = null, cosa: String? = null): PendingIntent = PendingIntent.getActivity(
    this, 0,
    // Android no mira lo que llevan dentro para distinguirlos, y dos filas serían la misma.
    intentDe(que, app, cosa).setIdentifier(listOfNotNull(app, cosa).joinToString(" ").ifEmpty { null }),
    PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT,
)

/** Lo de ayer no puede salir como de hoy. Sin despertar el móvil: a oscuras no lo mira nadie. */
@RequiresApi(Build.VERSION_CODES.S)
@SuppressLint("MissingPermission") // como en DescansoEntreno
internal fun Context.despiertaWidget(cuando: Instant, que: PendingIntent) {
    val alarmas = getSystemService(AlarmManager::class.java)
    val hora = cuando.toEpochMilli() + 1_000
    try {
        if (alarmas.canScheduleExactAlarms()) alarmas.setExact(AlarmManager.RTC, hora, que)
        else alarmas.setWindow(AlarmManager.RTC, hora, MARGEN, que)
    } catch (_: SecurityException) {
        // El permiso se ha quitado entre medias: lo cambia la siguiente media hora.
    }
}

/** Los que se componen con lo guardado. */
@get:RequiresApi(Build.VERSION_CODES.S)
val PINTORES: List<Pintor> get() = listOf(WidgetAgenda, WidgetNoticias, WidgetHoy, WidgetLeyendo)

@RequiresApi(Build.VERSION_CODES.S)
class Pintado(val vista: RemoteViews, val hasta: Instant)

/** Un widget que solo enseña: con lo que hay en el móvil, y sin pedir nada a la red. Se rehace cuando la app trae algo. */
@RequiresApi(Build.VERSION_CODES.S)
abstract class Pintor(private val clase: Class<out AppWidgetProvider>, @StringRes private val nombre: Int) {
    private var dibujo: Job? = null

    /** De qué está hecho: cuando cambia, se vuelve a pintar. */
    protected abstract fun hecho(nucleo: Homeserver): List<Flow<Any?>>

    /** Lo que tarda y va antes de [pinta]. */
    protected open suspend fun prepara(app: Aplicacion) {}

    /** Con cuenta y con todo leído ya del disco. Sin esperar a nada. */
    protected abstract fun pinta(app: Aplicacion, id: Int): Pintado

    /** Lo que quede en memoria, al desvincular. */
    protected open fun olvida() {}

    fun mira(app: Aplicacion) = app.ambito.launch {
        // Del inicio, solo las apps: lo demás cambia con cada aviso.
        val todo = hecho(app.nucleo) + app.nucleo.inicio.estado.map { it.valor?.apps } + app.nucleo.vinculo
        combine(todo.map { f -> f.map { if (it is Estado<*>) it.valor to it.de else it } }) { it.toList() }.distinctUntilChanged()
            .drop(1) // al arrancar aún no se ha leído nada, y el widget sigue como estaba
            .collect { enUnMomento(app) }
    }

    fun enUnMomento(app: Aplicacion) {
        dibujo?.cancel()
        dibujo = app.ambito.launch {
            delay(UN_MOMENTO)
            ahora(app)
        }
    }

    suspend fun ahora(app: Aplicacion) {
        if (app.widgets(clase).isEmpty()) return
        if (app.nucleo.vinculo.value != null) {
            app.nucleo.cargaGuardado()
            prepara(app)
        }
        pon(app)
    }

    /** Al desvincular, sin esperar a nada: la app puede morir justo después. */
    fun borra(app: Aplicacion) {
        dibujo?.cancel()
        quitaAlarma(app)
        olvida()
        pon(app)
    }

    fun quitaAlarma(app: Context) = app.getSystemService(AlarmManager::class.java).cancel(otroRato(app))

    /** Desde aquí no se espera a nada: lo que se enseña es de quien está unido ahora. */
    private fun pon(app: Aplicacion) {
        val cuales = app.widgets(clase)
        if (cuales.isEmpty()) return
        val gestor = AppWidgetManager.getInstance(app)
        if (app.nucleo.vinculo.value == null) return gestor.updateAppWidget(cuales, app.unaFrase(nombre, null, SIN_UNIR, app.abreDesdeWidget(null)))
        val hechos = cuales.map { it to pinta(app, it) }
        hechos.forEach { (id, p) -> gestor.updateAppWidget(id, p.vista) }
        app.despiertaWidget(hechos.minOf { it.second.hasta }, otroRato(app))
    }

    private fun otroRato(app: Context): PendingIntent =
        PendingIntent.getBroadcast(app, 0, Intent(OTRO_RATO, null, app, clase), PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT)
}

@RequiresApi(Build.VERSION_CODES.S)
abstract class WidgetGuardado(private val pintor: Pintor) : AppWidgetProvider() {
    override fun onReceive(contexto: Context, intent: Intent) = if (intent.action == OTRO_RATO) alDia(contexto) else super.onReceive(contexto, intent)

    /** Al ponerlo, al encender el móvil y cada media hora, que es lo mínimo. */
    override fun onUpdate(contexto: Context, gestor: AppWidgetManager, cuales: IntArray) = alDia(contexto)

    override fun onDisabled(contexto: Context) = pintor.quitaAlarma(contexto)

    private fun alDia(contexto: Context) {
        val espera = goAsync()
        contexto.aplicacion.run {
            ambito.launch {
                try {
                    pintor.ahora(this@run)
                } finally {
                    espera.finish()
                }
            }
        }
    }
}

// ---- Un nombre y unas filas ----

/** Las apps de la cuenta. null: aún no se sabe. */
internal val Homeserver.suyas: Set<String>? get() = inicio.estado.value.valor?.apps?.mapTo(HashSet()) { it.id }

internal val Context.letraDeWidget get() = resources.configuration.fontScale

/** Sin filas: una frase, y con poco alto, sin el nombre. */
@RequiresApi(Build.VERSION_CODES.S)
internal fun Context.unaFrase(@StringRes nombre: Int, de: String?, frase: String, toca: PendingIntent): RemoteViews = RemoteViews(
    listOf(false, true).associate { conNombre ->
        SizeF(110f, if (conNombre) 60 + 70 * letraDeWidget else 40f) to marco(nombre, de, conNombre, toca).apply { setTextViewText(R.id.nada, frase) }
    },
)

/** Android elige, de todas las [formas], la mayor que cabe donde está puesto. [filas]: con su forma, las que lleva. */
@RequiresApi(Build.VERSION_CODES.S)
internal fun Context.conFilas(
    @StringRes nombre: Int, v: VistaWidget<*>, toca: PendingIntent, formas: List<FormaWidget>, alto: RemoteViews.() -> Unit = {}, filas: (FormaWidget) -> Pair<List<RemoteViews>, Int>,
): RemoteViews = RemoteViews(
    formas.associate { f ->
        val (suyas, fuera) = filas(f)
        SizeF(f.ancho, f.alto) to marco(nombre, listOfNotNull(if (f.estrecha || fuera > 0) v.corto else v.de, "y $fuera más".takeIf { fuera > 0 }).joinToString(" · "), f.cabecera, toca).apply {
            if (f.cabecera) alto()
            setViewVisibility(R.id.nada, View.GONE)
            setViewVisibility(R.id.filas, View.VISIBLE)
            suyas.forEach { addView(R.id.filas, it) }
        }
    },
)

@RequiresApi(Build.VERSION_CODES.S)
private fun Context.marco(@StringRes nombre: Int, de: String?, conNombre: Boolean, toca: PendingIntent) = RemoteViews(packageName, R.layout.widget_filas).apply {
    // Al cambiar de tamaño, Android lo aplica encima de lo que ya se ve: si no se vacía antes, las filas se suman.
    removeAllViews(R.id.filas)
    setViewVisibility(R.id.filas, View.GONE)
    setViewVisibility(R.id.doble, View.GONE)
    setViewVisibility(R.id.nada, View.VISIBLE)
    setTextViewText(R.id.nombre, getString(nombre))
    setTextViewText(R.id.cuenta, de)
    setViewVisibility(R.id.cuenta, if (de.isNullOrEmpty()) View.GONE else View.VISIBLE)
    setViewVisibility(R.id.titulo, if (conNombre) View.VISIBLE else View.GONE)
    setInt(android.R.id.background, "setGravity", if (conNombre) Gravity.TOP else Gravity.CENTER_VERTICAL)
    setOnClickPendingIntent(R.id.titulo, toca)
    setOnClickPendingIntent(R.id.nada, toca)
}

/** Una fila: [dice] es lo que lee TalkBack, de una vez. */
@RequiresApi(Build.VERSION_CODES.S)
internal fun Context.fila(que: Int, texto: String, renglones: Int, dice: String, toca: PendingIntent, lado: String? = null) = RemoteViews(packageName, que).apply {
    setTextViewText(R.id.texto, texto)
    setInt(R.id.texto, "setMaxLines", renglones)
    if (lado != null) setTextViewText(R.id.lado, lado)
    setContentDescription(R.id.fila, dice)
    setOnClickPendingIntent(R.id.fila, toca)
}
