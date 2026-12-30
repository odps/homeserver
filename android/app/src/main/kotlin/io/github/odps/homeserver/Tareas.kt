package io.github.odps.homeserver

import android.content.Context
import android.net.ConnectivityManager
import android.net.NetworkCapabilities
import android.os.Build
import androidx.work.BackoffPolicy
import androidx.work.Constraints
import androidx.work.CoroutineWorker
import androidx.work.ExistingPeriodicWorkPolicy
import androidx.work.ExistingWorkPolicy
import androidx.work.NetworkType
import androidx.work.OneTimeWorkRequest
import androidx.work.OneTimeWorkRequestBuilder
import androidx.work.OutOfQuotaPolicy
import androidx.work.PeriodicWorkRequestBuilder
import androidx.work.WorkManager
import androidx.work.WorkerParameters
import java.time.LocalTime
import java.time.ZonedDateTime
import java.util.concurrent.TimeUnit

/**
 * Lo que se hace sin que nadie abra la app. HyperOS puede no ejecutarlo, así que abrirla
 * hace lo mismo.
 */
object Tareas {
    private const val DIARIA = "diaria"
    private const val COLA = "cola"
    private const val REPASO = "repaso"
    private const val CADA_SEIS_HORAS = "repaso-6h"
    private const val AL_DIA = "al-dia"
    private const val ACTIVA = "activa-push"
    private const val CHAT = "chat"
    private const val LEER = "leer"
    private val conRed = Constraints.Builder().setRequiredNetworkType(NetworkType.CONNECTED).build()

    /**
     * Baja el digest por la mañana, cuando el servidor ya lo tiene. WorkManager cuenta las 24 h
     * desde la última vez: un día que saliera tarde retrasaría los siguientes. Por eso al
     * acabar se le vuelve a decir la hora ([otraVez]).
     */
    fun cadaDia(contexto: Context, otraVez: Boolean = false) {
        val tarea = PeriodicWorkRequestBuilder<Diaria>(1, TimeUnit.DAYS)
            .setNextScheduleTimeOverride(proxima(ZonedDateTime.now()).toInstant().toEpochMilli())
            .setConstraints(conRed)
            .build()
        val politica = if (otraVez) ExistingPeriodicWorkPolicy.UPDATE else ExistingPeriodicWorkPolicy.KEEP
        WorkManager.getInstance(contexto).enqueueUniquePeriodicWork(DIARIA, politica, tarea)
        if (!otraVez) ronda(contexto)
    }

    /** Lo de las apps, y si el servidor contesta: con los avisos o sin ellos. */
    private fun ronda(contexto: Context) {
        val tarea = PeriodicWorkRequestBuilder<Ronda>(6, TimeUnit.HOURS).setConstraints(conRed)
            .setBackoffCriteria(BackoffPolicy.LINEAR, 1, TimeUnit.HOURS).build()
        WorkManager.getInstance(contexto).enqueueUniquePeriodicWork(AL_DIA, ExistingPeriodicWorkPolicy.KEEP, tarea)
    }

    /** Manda lo pendiente en cuanto haya red. [yaMismo]: sin esperar a la que ya hubiera apuntada. */
    fun alVolverLaRed(contexto: Context, yaMismo: Boolean = false) {
        val tarea = OneTimeWorkRequestBuilder<Pendientes>().setConstraints(conRed).expres().build()
        val politica = if (yaMismo) ExistingWorkPolicy.REPLACE else ExistingWorkPolicy.KEEP
        WorkManager.getInstance(contexto).enqueueUniqueWork(COLA, politica, tarea)
    }

    /** Ha llegado un push: poner las notificaciones como la bandeja, en cuanto haya red. */
    fun repasa(contexto: Context) {
        val tarea = OneTimeWorkRequestBuilder<Repasa>().setConstraints(conRed).expres().build()
        WorkManager.getInstance(contexto).enqueueUniqueWork(REPASO, ExistingWorkPolicy.REPLACE, tarea)
    }

    /**
     * Se ha dejado el chat con algo por mandar o por contestar. [aLaVista]: aún se está en él, y
     * lo manda la pantalla; esto es por si la app muere antes de salir.
     */
    fun contesta(contexto: Context, aLaVista: Boolean = false) {
        val tarea = OneTimeWorkRequestBuilder<Contesta>().setConstraints(conRed)
            .apply { if (aLaVista) setInitialDelay(1, TimeUnit.MINUTES) else expres() }.build()
        WorkManager.getInstance(contexto).enqueueUniqueWork(CHAT, ExistingWorkPolicy.REPLACE, tarea)
    }

    /** Otra vez en el chat, que ya lo hace, o se ha salido sin dejar nada. */
    fun yaEnElChat(contexto: Context) {
        WorkManager.getInstance(contexto).cancelUniqueWork(CHAT)
    }

    /** Se ha guardado un enlace: que su texto esté aquí aunque no se abra Leer. */
    fun bajaLeer(contexto: Context) {
        val tarea = OneTimeWorkRequestBuilder<BajaLeer>().setConstraints(conRed).setBackoffCriteria(BackoffPolicy.EXPONENTIAL, 20, TimeUnit.SECONDS).expres().build()
        WorkManager.getInstance(contexto).enqueueUniqueWork(LEER, ExistingWorkPolicy.REPLACE, tarea)
    }

    /** Por si el fabricante se come algún push. */
    fun cadaSeisHoras(contexto: Context) {
        val tarea = PeriodicWorkRequestBuilder<Repasa>(6, TimeUnit.HOURS).setConstraints(conRed).build()
        WorkManager.getInstance(contexto).enqueueUniquePeriodicWork(CADA_SEIS_HORAS, ExistingPeriodicWorkPolicy.KEEP, tarea)
    }

    /** Acaba de activar los avisos, o le da al servidor la dirección nueva. */
    fun activaPush(contexto: Context, politica: ExistingWorkPolicy = ExistingWorkPolicy.KEEP, dentroDe: Long = 0) {
        val tarea = OneTimeWorkRequestBuilder<ActivaPush>().setConstraints(conRed).setInitialDelay(dentroDe, TimeUnit.MILLISECONDS).build()
        WorkManager.getInstance(contexto).enqueueUniqueWork(ACTIVA, politica, tarea)
    }

    fun yaActivado(contexto: Context) {
        WorkManager.getInstance(contexto).cancelUniqueWork(ACTIVA)
    }

    fun quitaPush(contexto: Context) {
        WorkManager.getInstance(contexto).apply {
            cancelUniqueWork(REPASO)
            cancelUniqueWork(CADA_SEIS_HORAS)
            cancelUniqueWork(ACTIVA)
        }
    }

    // Antes de Android 12 pediría una notificación fija; allí las normales ya salen enseguida.
    private fun OneTimeWorkRequest.Builder.expres() = apply {
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.S) setExpedited(OutOfQuotaPolicy.RUN_AS_NON_EXPEDITED_WORK_REQUEST)
    }

    fun quita(contexto: Context) {
        WorkManager.getInstance(contexto).apply {
            cancelUniqueWork(DIARIA)
            cancelUniqueWork(AL_DIA)
            cancelUniqueWork(COLA)
            cancelUniqueWork(CHAT)
            cancelUniqueWork(LEER)
        }
    }
}

/** Las próximas 6:30. */
internal fun proxima(ahora: ZonedDateTime): ZonedDateTime {
    val hoy = ahora.with(LocalTime.of(6, 30))
    return if (hoy.isAfter(ahora)) hoy else hoy.plusDays(1)
}

class Diaria(contexto: Context, datos: WorkerParameters) : CoroutineWorker(contexto, datos) {
    override suspend fun doWork(): Result {
        val nucleo = applicationContext.nucleo
        applicationContext.aplicacion.aMano.caduca()
        if (!nucleo.preparaDia() && runAttemptCount < 4) return Result.retry()
        if (nucleo.vinculo.value != null) Tareas.cadaDia(applicationContext, otraVez = true)
        if (nucleo.tocaRepasar) applicationContext.aplicacion.push.repasa()
        return Result.success()
    }
}

/** Si no contesta, se vuelve en una, dos, tres horas: así a las doce ya se sabe si es que se ha caído. */
class Ronda(contexto: Context, datos: WorkerParameters) : CoroutineWorker(contexto, datos) {
    override suspend fun doWork(): Result {
        val app = applicationContext.aplicacion
        val bien = app.nucleo.ronda(app::hayInternet, app.notificaciones::noContesta)
        // Se ha desvinculado a mitad: la que se haya puesto después de quitarlas todas.
        if (app.nucleo.vinculo.value == null) app.notificaciones.contestaOtraVez()
        if (bien && app.nucleo.tocaRepasar) app.push.repasa()
        return if (bien || runAttemptCount >= 3) Result.success() else Result.retry()
    }
}

/** De verdad: estar en un wifi que no sale a ninguna parte no es tener Internet. */
internal fun Context.hayInternet(): Boolean {
    val redes = getSystemService(ConnectivityManager::class.java)
    return redes.getNetworkCapabilities(redes.activeNetwork)?.hasCapability(NetworkCapabilities.NET_CAPABILITY_VALIDATED) == true
}

/** Hasta que no quede nada: cada vez espera más, hasta 5 horas. */
class Pendientes(contexto: Context, datos: WorkerParameters) : CoroutineWorker(contexto, datos) {
    override suspend fun doWork(): Result {
        val nada = applicationContext.nucleo.vaciaCola()
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.S) WidgetCompra.alDia(applicationContext.aplicacion)
        if (applicationContext.nucleo.tocaRepasar) applicationContext.aplicacion.push.repasa()
        return if (nada) Result.success() else Result.retry()
    }
}

/** El servidor tarda un poco en sacar el texto: se vuelve unas veces. Si no, al abrir Leer. */
class BajaLeer(contexto: Context, datos: WorkerParameters) : CoroutineWorker(contexto, datos) {
    override suspend fun doWork(): Result {
        val leer = applicationContext.nucleo.leer
        val bien = leer.lista.refresca()
        if (bien) leer.preparaTextos()
        val v = leer.lista.estado.value.valor
        val falta = !bien || v?.porGuardar?.isNotEmpty() == true || v?.pendientes.orEmpty().any { !it.listo && !it.fallido }
        return if (falta && runAttemptCount < 5) Result.retry() else Result.success()
    }
}

class Repasa(contexto: Context, datos: WorkerParameters) : CoroutineWorker(contexto, datos) {
    override suspend fun doWork(): Result {
        val push = applicationContext.aplicacion.push
        if (push.repasa()?.pasajero == true) return if (runAttemptCount < 5) Result.retry() else Result.success()
        // El servidor contesta: que salga ya lo pendiente, sin esperar a su reintento.
        applicationContext.nucleo.vaciaCola()
        if (applicationContext.nucleo.tocaRepasar) push.repasa()
        return Result.success()
    }
}

/** Manda lo del chat, espera a Talia y lo notifica. Sin permiso para notificar, se manda igual. */
class Contesta(contexto: Context, datos: WorkerParameters) : CoroutineWorker(contexto, datos) {
    override suspend fun doWork(): Result {
        val app = applicationContext.aplicacion
        val r = app.nucleo.chat.esperaRespuesta()
        if (!app.aMano.aLaVista && app.nucleo.vinculo.value != null) app.notificaciones.contesta(r)
        return if (r.quedan) Result.retry() else Result.success()
    }
}

/** Hasta que salga o la persona lo deje. */
class ActivaPush(contexto: Context, datos: WorkerParameters) : CoroutineWorker(contexto, datos) {
    override suspend fun doWork(): Result = if (applicationContext.aplicacion.push.completa()) Result.success() else Result.retry()
}
