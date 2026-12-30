package io.github.odps.homeserver

import android.annotation.SuppressLint
import android.app.AlarmManager
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.app.Service
import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.content.pm.ServiceInfo
import android.media.AudioAttributes
import android.os.Build
import android.os.Bundle
import android.os.Handler
import android.os.IBinder
import android.os.Looper
import android.os.PowerManager
import android.os.VibrationAttributes
import android.os.VibrationEffect
import android.os.Vibrator
import android.os.VibratorManager
import androidx.annotation.StringRes
import androidx.compose.ui.graphics.toArgb
import androidx.core.app.NotificationCompat
import androidx.core.app.ServiceCompat
import androidx.core.content.ContextCompat
import io.github.odps.homeserver.nucleo.EntrenoDescanso
import io.github.odps.homeserver.ui.AcentoEntreno
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow

private const val CUENTA = "entreno-descanso"
private const val FIN = "entreno-fin"
private const val ID_CUENTA = 21
private const val ID_FIN = 22
private const val MAS_MS = 30_000L
private const val SE_QUEDA = 5 * 60_000L // la de «A por la siguiente», si nadie la mira

private const val ACABA = "io.github.odps.homeserver.DESCANSO_ACABA"
private const val MAS = "io.github.odps.homeserver.DESCANSO_MAS"
private const val SALTAR = "io.github.odps.homeserver.DESCANSO_SALTAR"

/**
 * El descanso de Entreno: una alarma que suena con la pantalla apagada, y una notificación con la
 * cuenta atrás, que la lleva Android. Hay móviles (HyperOS) que con la pantalla apagada congelan la app y
 * guardan sus alarmas hasta que se enciende: por eso la cuenta es de un servicio, [ServicioDescanso], que
 * también mira el reloj. Vale lo primero que llegue de los dos. Si la app muere, Android vuelve a arrancar el
 * servicio, y la cuenta sale de lo guardado. Al actualizarla no: por eso la despierta MY_PACKAGE_REPLACED.
 */
class DescansoEntreno : BroadcastReceiver() {
    override fun onReceive(contexto: Context, intent: Intent) {
        val app = contexto.aplicacion
        if (app.nucleo.vinculo.value == null) return quita(app) // se ha desvinculado mientras tanto
        when (intent.action) {
            ACABA -> de(intent.extras)?.let { acaba(app, it) }
            MAS -> alarga(app)
            SALTAR -> quita(app)
            Intent.ACTION_MY_PACKAGE_REPLACED -> estado(app)
        }
    }

    companion object {
        private val ahora = MutableStateFlow<EntrenoDescanso?>(null)
        private var mirado = false
        private var dado = 0L // el fin del último que se ha dado por acabado: la alarma y el servicio llegan los dos

        /** Cuántas pantallas enseñan ahora mismo la cuenta. */
        var aLaVista = 0

        /** Acabado se queda, con su fin ya pasado, hasta que se quita. */
        fun estado(app: Context): StateFlow<EntrenoDescanso?> {
            if (!mirado) {
                mirado = true
                ahora.value = gestor(app).activeNotifications.find { it.id == ID_CUENTA }?.let { de(it.notification.extras) }
                if (ahora.value == null) app.nucleo.entreno.run { descansoGuardado()?.let { pon(app, it) } ?: guardaDescanso(null) }
            }
            return ahora.asStateFlow()
        }

        fun empieza(app: Context, segundos: Int, sigue: String) =
            if (segundos <= 0) quita(app) else pon(app, EntrenoDescanso(System.currentTimeMillis() + segundos * 1000L, segundos, sigue))

        fun alarga(app: Context) {
            val d = estado(app).value ?: return
            val desde = maxOf(d.fin, System.currentTimeMillis())
            pon(app, d.copy(fin = desde + MAS_MS, segundos = if (desde == d.fin) d.segundos + 30 else 30))
        }

        fun quita(app: Context) {
            mirado = true
            ahora.value = null
            app.nucleo.entreno.guardaDescanso(null)
            app.getSystemService(AlarmManager::class.java).cancel(alarma(app, null))
            ServicioDescanso.para()
            gestor(app).run {
                cancel(ID_CUENTA)
                cancel(ID_FIN)
            }
        }

        @SuppressLint("MissingPermission") // USE_EXACT_ALARM está en el manifiesto, y lint solo conoce la de Android 12
        private fun pon(app: Context, d: EntrenoDescanso) {
            mirado = true
            ahora.value = d
            app.nucleo.entreno.guardaDescanso(d)
            val alarmas = app.getSystemService(AlarmManager::class.java)
            val cuando = alarma(app, d)
            // La de los despertadores, que es la que menos se retrasa. En Android 12 pide otro permiso: allí, sin él, puede
            // llegar unos segundos tarde.
            if (Build.VERSION.SDK_INT < Build.VERSION_CODES.S || alarmas.canScheduleExactAlarms()) {
                alarmas.setAlarmClock(AlarmManager.AlarmClockInfo(d.fin, abre(app)), cuando)
            } else {
                alarmas.setAndAllowWhileIdle(AlarmManager.RTC_WAKEUP, d.fin, cuando)
            }
            val gestor = conCanales(app)
            gestor.cancel(ID_FIN)
            gestor.notify(ID_CUENTA, cuenta(app, d))
            ServicioDescanso.pon(app, d)
        }

        internal fun acaba(app: Context, d: EntrenoDescanso) {
            // Se ha alargado justo cuando saltaba: vale la otra alarma.
            if (d.fin == dado || (estado(app).value?.fin ?: d.fin) > d.fin) return
            dado = d.fin
            ahora.value = d
            app.nucleo.entreno.guardaDescanso(null)
            app.getSystemService(AlarmManager::class.java).cancel(alarma(app, null))
            val gestor = conCanales(app)
            // La vibración no pasa por la notificación: con este aviso apagado en Ajustes, o todos, también a medio
            // descanso, no la hay. Sin ninguno permitido, solo si se está mirando la cuenta.
            val apagado = gestor.getNotificationChannel(FIN).importance == NotificationManager.IMPORTANCE_NONE
            if (!apagado && (gestor.areNotificationsEnabled() || aLaVista > 0)) vibra(app)
            gestor.notify(
                ID_FIN,
                base(app, FIN, R.string.entreno_a_por_ella, d.sigue).setTimeoutAfter(SE_QUEDA).setCategory(NotificationCompat.CATEGORY_ALARM).build(),
            )
            // Al final: en cuanto para el servicio, la app se puede congelar.
            ServicioDescanso.para()
            gestor.cancel(ID_CUENTA)
        }

        internal fun cuenta(app: Context, d: EntrenoDescanso) = base(app, CUENTA, R.string.entreno_descanso, d.sigue) {
            setUsesChronometer(true).setChronometerCountDown(true).setWhen(d.fin).setShowWhen(true)
        }.setForegroundServiceBehavior(NotificationCompat.FOREGROUND_SERVICE_IMMEDIATE).setOngoing(true).setOnlyAlertOnce(true).setCategory(NotificationCompat.CATEGORY_STOPWATCH).addExtras(d.aBundle())
            .addAction(0, app.getString(R.string.entreno_mas), aqui(app, MAS)).addAction(0, app.getString(R.string.entreno_saltar), aqui(app, SALTAR))
            .build()

        /** Con la pantalla bloqueada y lo privado oculto, sale la cuenta sin el ejercicio. */
        private fun base(app: Context, canal: String, @StringRes titulo: Int, sigue: String, como: NotificationCompat.Builder.() -> Unit = {}): NotificationCompat.Builder {
            fun nueva() = NotificationCompat.Builder(app, canal).setSmallIcon(R.drawable.aviso).setColor(AcentoEntreno.claro.toArgb())
                .setContentTitle(app.getString(titulo)).apply(como)
            return nueva().setContentText(sigue).setVisibility(NotificationCompat.VISIBILITY_PRIVATE).setPublicVersion(nueva().build())
                // Sin grupo, Android junta las calladas por su cuenta y calla un segundo a la siguiente.
                .setGroup(CUENTA).setGroupAlertBehavior(NotificationCompat.GROUP_ALERT_CHILDREN).setAutoCancel(true)
                .setContentIntent(abre(app))
        }

        /** Como desde el icono: vuelve a la pantalla en la que se estaba. */
        private fun abre(app: Context): PendingIntent = PendingIntent.getActivity(app, 0, Intent(Intent.ACTION_MAIN, null, app, MainActivity::class.java)
            .addCategory(Intent.CATEGORY_LAUNCHER).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK), PendingIntent.FLAG_IMMUTABLE)

        private fun gestor(app: Context) = app.getSystemService(NotificationManager::class.java)

        private fun conCanales(app: Context) = gestor(app).apply {
            createNotificationChannels(
                listOf(
                    // Callada, pero no de las silenciosas: esas salen abajo y encogidas, sin sus botones.
                    NotificationChannel(CUENTA, app.getString(R.string.entreno_canal_cuenta), NotificationManager.IMPORTANCE_DEFAULT).apply {
                        setSound(null, null)
                        enableVibration(false)
                        description = app.getString(R.string.entreno_canal_cuenta_que)
                        setShowBadge(false)
                    },
                    // Vibrar, lo hace [vibra]: así llega aunque el móvil esté en silencio.
                    NotificationChannel(FIN, app.getString(R.string.entreno_canal_fin), NotificationManager.IMPORTANCE_HIGH).apply {
                        description = app.getString(R.string.entreno_canal_fin_que)
                        enableVibration(false)
                        setShowBadge(false)
                    },
                ),
            )
        }

        private fun vibra(app: Context) {
            val motor = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.S) app.getSystemService(VibratorManager::class.java).defaultVibrator
            else app.getSystemService(Vibrator::class.java)
            val como = VibrationEffect.createWaveform(longArrayOf(0, 250, 120, 250, 120, 500), -1)
            // Como una alarma: con otro uso, Android no deja vibrar desde el fondo.
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
                motor.vibrate(como, VibrationAttributes.createForUsage(VibrationAttributes.USAGE_ALARM))
            } else {
                @Suppress("DEPRECATION")
                motor.vibrate(como, AudioAttributes.Builder().setUsage(AudioAttributes.USAGE_ALARM).build())
            }
        }

        private fun aqui(app: Context, que: String, d: EntrenoDescanso? = null): PendingIntent = PendingIntent.getBroadcast(
            app, 0, Intent(que, null, app, DescansoEntreno::class.java).addFlags(Intent.FLAG_RECEIVER_FOREGROUND).apply { d?.let { putExtras(it.aBundle()) } },
            PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT,
        )

        private fun alarma(app: Context, d: EntrenoDescanso?) = aqui(app, ACABA, d)

        private fun EntrenoDescanso.aBundle() = Bundle().also {
            it.putLong("fin", fin)
            it.putInt("segundos", segundos)
            it.putString("sigue", sigue)
        }

        private fun de(b: Bundle?): EntrenoDescanso? = b?.getLong("fin")?.takeIf { it > 0 }?.let { EntrenoDescanso(it, b.getInt("segundos"), b.getString("sigue").orEmpty()) }
    }
}

/**
 * Lleva la cuenta atrás en primer plano mientras dura, para que el móvil no congele la app, y la acaba
 * a su hora aunque la alarma no llegue. Todo pasa en el hilo principal.
 */
class ServicioDescanso : Service() {
    private val reloj = Handler(Looper.getMainLooper())
    private val despierto by lazy {
        getSystemService(PowerManager::class.java).newWakeLock(PowerManager.PARTIAL_WAKE_LOCK, "homeserver:descanso").apply { setReferenceCounted(false) }
    }

    override fun onBind(intent: Intent?): IBinder? = null

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        pedido = false
        enMarcha = this
        // Quien lo pide es [pon], que lo deja puesto. Si se ha quitado mientras arrancaba, hay que enseñar algo y pararse:
        // un servicio pedido en primer plano que no llega a estarlo tira la app.
        val d = DescansoEntreno.estado(aplicacion).value
        val vivo = d?.takeIf { it.fin > System.currentTimeMillis() }
        lleva(vivo ?: d ?: EntrenoDescanso(System.currentTimeMillis(), 0, ""))
        if (vivo == null) {
            d?.let { DescansoEntreno.acaba(aplicacion, it) } // ha tardado tanto en arrancar que ya tocaba
            para()
        }
        return if (vivo == null) START_NOT_STICKY else START_STICKY // si muere de golpe, vuelve con lo guardado
    }

    private fun lleva(d: EntrenoDescanso) {
        val tipo = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.UPSIDE_DOWN_CAKE) ServiceInfo.FOREGROUND_SERVICE_TYPE_SPECIAL_USE else 0
        // Al volver tras morir, Android puede no dejarle: sigue la alarma, y mejor eso que tirar la app.
        try {
            ServiceCompat.startForeground(this, ID_CUENTA, DescansoEntreno.cuenta(aplicacion, d), tipo)
        } catch (_: RuntimeException) {
        }
        val queda = (d.fin - System.currentTimeMillis()).coerceAtLeast(0)
        reloj.removeCallbacksAndMessages(null)
        despierto.acquire(queda + 10_000)
        reloj.postDelayed({ DescansoEntreno.acaba(aplicacion, d) }, queda)
    }

    private fun suelta() {
        reloj.removeCallbacksAndMessages(null)
        if (despierto.isHeld) despierto.release()
        if (enMarcha === this) enMarcha = null
    }

    override fun onDestroy() = suelta()

    companion object {
        @SuppressLint("StaticFieldLeak") // se quita en onDestroy
        private var enMarcha: ServicioDescanso? = null
        private var pedido = false

        fun pon(app: Context, d: EntrenoDescanso) {
            enMarcha?.let { return it.lleva(d) }
            if (pedido) return // al arrancar mira lo último
            // Android puede no dejar empezarlo desde el fondo: queda la alarma.
            pedido = runCatching { ContextCompat.startForegroundService(app, Intent(app, ServicioDescanso::class.java)) }.isSuccess
        }

        /** Si aún está arrancando, se para él al ver que ya no hay descanso. */
        fun para() {
            enMarcha?.run {
                suelta()
                ServiceCompat.stopForeground(this, ServiceCompat.STOP_FOREGROUND_REMOVE)
                stopSelf()
            }
        }
    }
}
