package io.github.odps.homeserver

import android.content.Context
import android.location.Location
import android.location.LocationManager
import android.os.Build
import android.os.CancellationSignal
import androidx.core.location.LocationManagerCompat
import androidx.core.util.Consumer
import kotlin.coroutines.resume
import kotlinx.coroutines.flow.channelFlow
import kotlinx.coroutines.flow.firstOrNull
import kotlinx.coroutines.launch
import kotlinx.coroutines.suspendCancellableCoroutine
import kotlinx.coroutines.withTimeoutOrNull

private const val COMO_MUCHO = 30_000L

fun Context.ubicacionEncendida() = LocationManagerCompat.isLocationEnabled(getSystemService(LocationManager::class.java))

/** Dónde está el móvil ahora, una vez. null: no se ha podido saber. */
suspend fun Context.dondeEstoy(): Location? {
    val gestor = getSystemService(LocationManager::class.java)
    // A todas a la vez, y vale la primera: la que las junta puede no usar el GPS si el permiso es el de la aproximada.
    val fuentes = listOfNotNull(
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.S) LocationManager.FUSED_PROVIDER else null,
        LocationManager.NETWORK_PROVIDER, LocationManager.GPS_PROVIDER,
    ).filter { gestor.isProviderEnabled(it) }
    return withTimeoutOrNull(COMO_MUCHO) {
        channelFlow { fuentes.forEach { f -> launch { una(gestor, f)?.let { send(it) } } } }.firstOrNull()
    }
}

private suspend fun Context.una(gestor: LocationManager, fuente: String): Location? = suspendCancellableCoroutine { sigue ->
    val corta = CancellationSignal()
    sigue.invokeOnCancellation { corta.cancel() }
    try {
        LocationManagerCompat.getCurrentLocation(gestor, fuente, corta, mainExecutor, Consumer { if (sigue.isActive) sigue.resume(it) })
    } catch (_: SecurityException) { // antes de Android 12, el GPS no vale con la aproximada
        if (sigue.isActive) sigue.resume(null)
    }
}
