package io.github.odps.homeserver

import android.content.Context
import androidx.work.Constraints
import androidx.work.CoroutineWorker
import androidx.work.ExistingPeriodicWorkPolicy
import androidx.work.ExistingWorkPolicy
import androidx.work.NetworkType
import androidx.work.OneTimeWorkRequestBuilder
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
    }

    /** Manda lo pendiente en cuanto vuelva la red. */
    fun alVolverLaRed(contexto: Context) {
        val tarea = OneTimeWorkRequestBuilder<Pendientes>().setConstraints(conRed).build()
        WorkManager.getInstance(contexto).enqueueUniqueWork(COLA, ExistingWorkPolicy.KEEP, tarea)
    }

    fun quita(contexto: Context) {
        WorkManager.getInstance(contexto).apply {
            cancelUniqueWork(DIARIA)
            cancelUniqueWork(COLA)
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
        if (!nucleo.preparaDia() && runAttemptCount < 4) return Result.retry()
        if (nucleo.vinculo.value != null) Tareas.cadaDia(applicationContext, otraVez = true)
        return Result.success()
    }
}

class Pendientes(contexto: Context, datos: WorkerParameters) : CoroutineWorker(contexto, datos) {
    override suspend fun doWork(): Result = when {
        applicationContext.nucleo.vaciaCola() -> Result.success()
        runAttemptCount < 5 -> Result.retry()
        else -> Result.success() // saldrá al abrir la app
    }
}
