package io.github.odps.homeserver

import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.net.Uri
import android.os.Bundle
import android.service.notification.StatusBarNotification
import androidx.annotation.StringRes
import androidx.compose.ui.graphics.toArgb
import androidx.core.app.NotificationCompat
import androidx.core.content.edit
import io.github.odps.homeserver.nucleo.Aviso
import io.github.odps.homeserver.nucleo.Avisos
import io.github.odps.homeserver.nucleo.Repaso
import io.github.odps.homeserver.nucleo.Respuesta
import io.github.odps.homeserver.ui.Acento
import io.github.odps.homeserver.ui.AcentoInicio
import io.github.odps.homeserver.ui.AcentoTalia
import io.github.odps.homeserver.ui.deCuando
import io.github.odps.homeserver.ui.loQueHaya
import io.github.odps.homeserver.ui.nombreDe
import java.time.Duration
import java.time.Instant
import java.time.LocalTime
import java.time.ZonedDateTime
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlinx.coroutines.withTimeoutOrNull

/** Los tipos que la persona puede cambiar en Ajustes. El id no se cambia: perdería lo elegido. */
private enum class Canal(val id: String, @param:StringRes val nombre: Int, @param:StringRes val que: Int, val importancia: Int) {
    RECORDATORIOS("recordatorios", R.string.canal_recordatorios, R.string.canal_recordatorios_que, NotificationManager.IMPORTANCE_HIGH),
    APPS("apps", R.string.canal_apps, R.string.canal_apps_que, NotificationManager.IMPORTANCE_DEFAULT),
    SERVIDOR("servidor", R.string.canal_servidor, R.string.canal_servidor_que, NotificationManager.IMPORTANCE_DEFAULT),
    TALIA("talia", R.string.canal_talia, R.string.canal_talia_que, NotificationManager.IMPORTANCE_HIGH),
    SILENCIO("silencio", R.string.canal_silencio, R.string.canal_silencio_que, NotificationManager.IMPORTANCE_LOW),
}

private const val AVISO = 1 // la etiqueta es el id del aviso
private const val GRUPO = 2
private const val SIN_TEXTO = 3
private const val CHAT = 4
private const val CAIDO = 5
private const val SONO = "sono" // cuándo ha sonado la que no dice nada; 0, no ha sonado
private const val JUNTOS = "avisos"
private const val PREGUNTA = "pregunta"
private const val OCULTO = "oculto"
private const val SE_QUITAN = 500L
private const val MAX_TEXTO = 2000 // Android corta mucho antes de lo que cabe en la bandeja

private const val VER = "io.github.odps.homeserver.VER_AVISO"
internal const val VER_CHAT = "io.github.odps.homeserver.VER_CHAT"
private const val HECHO = "io.github.odps.homeserver.HECHO"
private const val POSPONER = "io.github.odps.homeserver.POSPONER"
private const val ESQUEMA = "aviso"

/** Si uno ya ha sonado con la que no dice nada. Los de después, no. El margen es por los relojes. */
internal fun yaHaSonado(hora: Instant, sono: Long) = hora.toEpochMilli() <= sono + 10_000

/** «esta mañana a las 6:02», para detrás de otra cosa. */
internal fun cuandoFue(t: Instant, ahora: ZonedDateTime) = deCuando(t, ahora).replace(Regex("^Del "), "el ").removePrefix("De ")

internal fun deNoche(t: LocalTime) = t.hour >= 23 || t.hour < 8

/** Lo que se lee en una notificación. */
internal data class Dicho(val titulo: String, val texto: String?)

/** Con [oculto], solo de quién es: lo demás, al abrirla. */
internal fun Aviso.dicho(oculto: Boolean) = when {
    !oculto -> Dicho(titulo, cuerpo?.trim()?.take(MAX_TEXTO))
    else -> Dicho("Tienes un aviso de ${app?.let(::nombreDe) ?: "tu servidor"}", null)
}

/** null: no hay nada que decir. */
internal fun Respuesta.dicho(oculto: Boolean): Dicho? {
    val dice = texto?.trim()?.take(MAX_TEXTO) ?: return null
    if (oculto) return dichoOculto(pregunta)
    return Dicho(if (pregunta) "Talia necesita tu respuesta" else "Talia", dice)
}

private fun dichoOculto(pregunta: Boolean) = Dicho(if (pregunta) "Talia necesita tu respuesta" else "Talia te ha contestado", null)

/** Las notificaciones de los avisos. Cuáles, lo decide el núcleo ([Repaso]). */
class Notificaciones(private val app: Context) {
    private val gestor = app.getSystemService(NotificationManager::class.java)
    val permitidas get() = gestor.areNotificationsEnabled()
    private val puestas get(): List<StatusBarNotification> = gestor.activeNotifications.filter { it.id == AVISO }

    init {
        gestor.createNotificationChannels(
            Canal.entries.map { c -> NotificationChannel(c.id, app.getString(c.nombre), c.importancia).apply { description = app.getString(c.que) } },
        )
    }

    private val ajustes = app.getSharedPreferences("notificaciones", Context.MODE_PRIVATE)

    /** No enseñan qué dicen, solo de quién son. Lo elige la persona, y es de este móvil. */
    val oculto get() = ajustes.getBoolean(OCULTO, false)

    // Las quitadas que aún no han vuelto. Con dos toques seguidos, las del primero las devuelve el segundo.
    private val fuera = HashSet<String>()
    private var chatFuera: Notification? = null

    /**
     * También para las que ya están a la vista: se quitan y vuelven, calladas. No se cambian en su sitio, porque a
     * partir de unas pocas seguidas Android no hace caso, y se seguiría leyendo lo de antes.
     */
    suspend fun oculta(si: Boolean) {
        synchronized(this) {
            ajustes.edit { putBoolean(OCULTO, si) }
            puestas.mapNotNull { it.tag }.forEach {
                fuera += it
                gestor.cancel(it, AVISO)
            }
            if (si) gestor.activeNotifications.find { it.id == CHAT }?.let {
                chatFuera = it.notification
                gestor.cancel(CHAT)
            }
        }
        delay(SE_QUITAN)
        // Ahora, y no al tocar: mientras tanto se puede haber leído alguno.
        val avisos = app.nucleo.avisos.loQueHaya(app.aplicacion.ambito)?.avisos.orEmpty()
        synchronized(this) {
            if (oculto != si) return // ha cambiado otra vez, y las devuelve quien lo ha cambiado
            val ya = puestas.mapTo(HashSet()) { it.tag }
            val (estas, chat) = fuera.toSet() to chatFuera
            fuera.clear()
            chatFuera = null
            if (app.nucleo.vinculo.value == null) return
            avisos.filter { it.id in estas && it.id !in ya && !it.leido && it.vuelve == null }.forEach { gestor.notify(it.id, AVISO, de(it, callada = true)) }
            // El texto ya no se tiene: vuelve sin él, también si se ha dejado de ocultar.
            if (chat != null && gestor.activeNotifications.none { it.id == CHAT }) chat.extras.getBoolean(PREGUNTA).let { notificaChat(dichoOculto(it), it, callada = true) }
            agrupa(emptySet())
        }
    }

    @Synchronized fun pinta(r: Repaso) {
        r.quitar.forEach { gestor.cancel(it, AVISO) }
        val sono = gestor.activeNotifications.find { it.id == SIN_TEXTO }?.notification?.extras?.getLong(SONO) ?: 0
        r.nuevos.forEach { gestor.notify(it.id, AVISO, de(it, callada = yaHaSonado(it.hora, sono))) }
        gestor.cancel(SIN_TEXTO)
        agrupa(r.quitar.toSet(), r.nuevos)
    }

    /** Las que ya no tocan, por lo que se ha hecho dentro de la app. */
    fun ajusta(a: Avisos) {
        val sinLeer = a.avisos.filter { !it.leido && it.vuelve == null }.mapTo(HashSet()) { it.id }
        val sobran = puestas.mapNotNull { it.tag }.filter { it !in sinLeer }
        sobran.forEach { gestor.cancel(it, AVISO) }
        if (sobran.isNotEmpty()) agrupa(sobran.toSet())
    }

    fun quita(id: String) {
        gestor.cancel(id, AVISO)
        agrupa(setOf(id))
    }

    /** Ha llegado algo y no se ha podido bajar. De noche no suena: puede ser de los que no suenan. */
    fun sinTexto() {
        val calla = deNoche(LocalTime.now())
        val suena = !calla && gestor.getNotificationChannel(Canal.APPS.id).importance >= NotificationManager.IMPORTANCE_DEFAULT
        gestor.notify(
            SIN_TEXTO,
            base(Canal.APPS).setContentTitle("Tienes un aviso nuevo").setContentText("Toca para verlo.").setContentIntent(abre(null))
                // Al salir del modo avión, Android calla dos minutos lo que no sea un recordatorio, y puede serlo.
                .setCategory(NotificationCompat.CATEGORY_REMINDER)
                // Una callada y sin grupo la agrupa Android por su cuenta, y eso calla un segundo a la siguiente.
                .setGroup(JUNTOS).setGroupAlertBehavior(NotificationCompat.GROUP_ALERT_CHILDREN)
                .setSilent(calla).addExtras(Bundle().apply { putLong(SONO, if (suena) System.currentTimeMillis() else 0) }).build(),
        )
    }

    /** Lo que ha dicho Talia sin nadie delante. Solo la última: el resto está en el chat. */
    @Synchronized fun contesta(r: Respuesta) {
        notificaChat(r.dicho(oculto) ?: return, r.pregunta)
    }

    private fun notificaChat(d: Dicho, pregunta: Boolean, callada: Boolean = false) = gestor.notify(
        CHAT,
        base(Canal.TALIA, if (pregunta) "Talia te pregunta algo" else "Talia te ha contestado", AcentoTalia).con(d)
            .setCategory(NotificationCompat.CATEGORY_MESSAGE).setSilent(callada).addExtras(Bundle().apply { putBoolean(PREGUNTA, pregunta) })
            .setContentIntent(abre(Intent(VER_CHAT, null, app, MainActivity::class.java))).build(),
    )

    fun quitaChat() = gestor.cancel(CHAT)

    /**
     * El servidor lleva medio día sin contestar. La pone el móvil: no está en la bandeja, que es del servidor. false:
     * no se puede enseñar. Android no la enseña si la persona ha apagado su tipo, y eso es que no la quiere.
     */
    fun noContesta(desde: Instant): Boolean {
        if (!permitidas) return false
        val texto = "No se sabe nada de él desde ${cuandoFue(desde, ZonedDateTime.now())}. Mira si está encendido y con conexión."
        gestor.notify(
            CAIDO,
            base(Canal.SERVIDOR, "Tu servidor no contesta").setContentTitle("Tu servidor no contesta").setContentText(texto)
                .setStyle(NotificationCompat.BigTextStyle().bigText(texto)).setCategory(NotificationCompat.CATEGORY_STATUS)
                .setOnlyAlertOnce(true).setSilent(deNoche(LocalTime.now())).setContentIntent(abre(Intent(app, MainActivity::class.java))).build(),
        )
        return true
    }

    fun contestaOtraVez() = gestor.cancel(CAIDO)

    fun quitaTodas() = gestor.cancelAll()

    private fun de(a: Aviso, callada: Boolean): Notification {
        val canal = when {
            a.silencioso -> Canal.SILENCIO
            a.app in setOf("agenda", "habitos") -> Canal.RECORDATORIOS
            a.app == null -> Canal.SERVIDOR
            else -> Canal.APPS
        }
        val tapado = oculto
        return base(canal).con(a.dicho(tapado))
            .setWhen(a.hora.toEpochMilli()).setShowWhen(true)
            .setGroup(JUNTOS).setGroupAlertBehavior(NotificationCompat.GROUP_ALERT_CHILDREN)
            .setContentIntent(abre(a.id))
            .apply {
                if (canal == Canal.RECORDATORIOS) setCategory(NotificationCompat.CATEGORY_REMINDER)
                if (callada) setSilent(true)
                if (tapado) return@apply // sin saber qué es, no hay qué dar por hecho
                if (a.admiteHecho) addAction(0, app.getString(R.string.hecho), boton(HECHO, a.id))
                if (a.admitePosponer) addAction(0, app.getString(R.string.posponer), boton(POSPONER, a.id))
            }.build()
    }

    private fun NotificationCompat.Builder.con(d: Dicho) =
        setContentTitle(d.titulo).setContentText(d.texto).setStyle(d.texto?.let { NotificationCompat.BigTextStyle().bigText(it) })

    /** En la pantalla bloqueada, si la persona tiene oculto lo privado, solo que hay algo. */
    private fun base(canal: Canal, tapada: String = "Tienes un aviso", acento: Acento = AcentoInicio): NotificationCompat.Builder {
        fun nueva() = NotificationCompat.Builder(app, canal.id).setSmallIcon(R.drawable.aviso).setColor(acento.claro.toArgb())
        return nueva().setAutoCancel(true).setVisibility(NotificationCompat.VISIBILITY_PRIVATE)
            .setPublicVersion(nueva().setContentTitle(tapada).build())
    }

    /**
     * La que las junta, desde la segunda. Quitarla quita las de dentro: se va con la última.
     * Android tarda en apuntar lo que se acaba de poner y quitar, y por eso se le dice.
     */
    private fun agrupa(quitadas: Set<String>, nuevos: List<Aviso> = emptyList()) {
        val quedan = puestas.filter { it.tag !in quitadas }
        val cuantas = (quedan.mapNotNull { it.tag } + nuevos.map { it.id }).distinct().size
        val esta = gestor.activeNotifications.any { it.id == GRUPO }
        if (cuantas == 0) return gestor.cancel(GRUPO)
        if (cuantas < 2 && !esta) return
        if (esta && nuevos.isEmpty()) return
        gestor.notify(
            GRUPO,
            base(Canal.APPS).setContentTitle("Avisos").setGroup(JUNTOS).setGroupSummary(true)
                .setGroupAlertBehavior(NotificationCompat.GROUP_ALERT_CHILDREN).setContentIntent(abre(null)).build(),
        )
    }

    /** Cierra la página del navegador que hubiera encima de la app. */
    private fun abre(que: Intent): PendingIntent = PendingIntent.getActivity(
        app, 0,
        que.setFlags(Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_ACTIVITY_CLEAR_TOP or Intent.FLAG_ACTIVITY_SINGLE_TOP),
        PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT,
    )

    private fun abre(id: String?) = abre(Intent(VER, uri(id.orEmpty()), app, MainActivity::class.java))

    private fun boton(que: String, id: String): PendingIntent = PendingIntent.getBroadcast(
        app, 0, Intent(que, uri(id), app, Botones::class.java).addFlags(Intent.FLAG_RECEIVER_FOREGROUND),
        PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT,
    )

    companion object {
        // En los datos y no en un extra: es lo que distingue un PendingIntent de otro.
        private fun uri(id: String) = Uri.fromParts(ESQUEMA, id, null)

        fun esDelChat(i: Intent) = i.action == VER_CHAT

        /** El aviso con el que se abre la app: vacío si es la bandeja, null si no es de aquí. */
        fun avisoDe(i: Intent): String? = i.takeIf { it.action == VER }?.data?.takeIf { it.scheme == ESQUEMA }?.schemeSpecificPart
    }
}

/** Los botones de una notificación. La quitan ya; lo demás va por la cola, y con red sale en el momento. */
class Botones : BroadcastReceiver() {
    override fun onReceive(contexto: Context, intent: Intent) {
        val id = intent.data?.schemeSpecificPart ?: return
        val app = contexto.aplicacion
        app.notificaciones.quita(id)
        val pendiente = goAsync()
        app.ambito.launch {
            val trabajo = launch {
                val r = when (intent.action) {
                    HECHO -> app.nucleo.hechoAviso(id)
                    POSPONER -> app.nucleo.pospon(id, Instant.now() + Duration.ofHours(1))
                    else -> return@launch
                }
                // El servidor ha dicho que no: la notificación vuelve.
                if (r.isFailure) app.push.repasa()
            }
            withTimeoutOrNull(8_000) { trabajo.join() } // Android da 10 s
            if (trabajo.isActive || app.nucleo.pendientes.value > 0) Tareas.alVolverLaRed(app, yaMismo = true)
            pendiente.finish()
        }
    }
}

val Context.notificaciones get() = aplicacion.notificaciones
