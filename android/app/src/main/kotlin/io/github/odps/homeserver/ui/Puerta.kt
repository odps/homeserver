package io.github.odps.homeserver.ui

import android.app.KeyguardManager
import android.content.Context
import android.hardware.biometrics.BiometricManager.Authenticators
import android.hardware.biometrics.BiometricPrompt
import android.os.Build
import android.os.CancellationSignal
import android.os.SystemClock
import android.view.Window
import android.view.WindowManager.LayoutParams.FLAG_SECURE
import androidx.activity.compose.LocalActivity
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.padding
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.saveable.rememberSaveableStateHolder
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.core.content.getSystemService
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.compose.LifecycleEventEffect
import androidx.lifecycle.compose.LocalLifecycleOwner
import androidx.lifecycle.withResumed
import io.github.odps.homeserver.nucleo.Homeserver
import kotlin.coroutines.resume
import kotlinx.coroutines.suspendCancellableCoroutine

private const val FUERA = 60_000L // lo que se puede salir sin que vuelva a pedirla

/** Cuándo se dejó de ver cada una, estando abierta. Solo en memoria: si la app muere, se pide. */
private val vistas = HashMap<String, Long>()

/** Las que hay puestas, con su ventana: al ir de una a otra están las dos un momento, y la que se va no puede destapar a la que llega. */
private val puestas = ArrayList<Window>()

private fun vale(id: String) = vistas[id]?.let { SystemClock.elapsedRealtime() - it < FUERA } == true

/**
 * Lo de dentro solo existe tras la huella o el bloqueo del móvil, y no sale en capturas ni en
 * «recientes»: tampoco sus hojas y diálogos, que heredan la protección de la ventana.
 */
@Composable
fun Puerta(app: AppNativa, nucleo: Homeserver, vuelve: () -> Unit, dentro: @Composable () -> Unit) {
    val contexto = LocalContext.current
    val ventana = LocalActivity.current?.window
    val quien = LocalLifecycleOwner.current
    val web = web(nucleo)
    val guarda = rememberSaveableStateHolder()
    var abierta by remember { mutableStateOf(vale(app.id)) }
    var veces by remember { mutableStateOf(0) } // las que se ha pulsado «Abrir»
    fun sale() {
        if (abierta) vistas[app.id] = SystemClock.elapsedRealtime()
    }

    DisposableEffect(ventana) {
        ventana?.let(puestas::add)
        ventana?.addFlags(FLAG_SECURE)
        onDispose {
            sale()
            puestas.remove(ventana)
            if (ventana !in puestas) ventana?.clearFlags(FLAG_SECURE)
        }
    }
    // Se cierra al salir y no al volver: así no llega a verse ni un momento.
    LifecycleEventEffect(Lifecycle.Event.ON_STOP) {
        sale()
        abierta = false
    }
    LifecycleEventEffect(Lifecycle.Event.ON_START) { abierta = vale(app.id) }

    val hayBloqueo = contexto.getSystemService<KeyguardManager>()?.isDeviceSecure == true
    LaunchedEffect(abierta, veces) {
        if (abierta || !hayBloqueo) return@LaunchedEffect
        quien.withResumed { }
        if (!abierta && pideHuella(contexto, app.titulo)) {
            vistas[app.id] = SystemClock.elapsedRealtime() // con el PIN, la app puede no haber vuelto aún
            abierta = true
        }
    }
    if (abierta) {
        guarda.SaveableStateProvider("dentro") { dentro() }
        return
    }
    Column(Modifier.fillMaxSize()) {
        AltoApp(app.titulo, "", vuelve)
        val hueco = Modifier.padding(horizontal = Medida.s3)
        if (hayBloqueo) Vacio("Con tu huella", texto = "O con el bloqueo del móvil: lo de aquí es solo tuyo.", modifier = hueco, boton = "Abrir") { veces++ }
        else Vacio("Falta el bloqueo del móvil", texto = "Pon un PIN o una huella en los ajustes del móvil para verlo aquí. Mientras, está en la web.", modifier = hueco, boton = "Abrir en la web") {
            web.abre(app = app.id)
        }
    }
}

private suspend fun pideHuella(contexto: Context, titulo: String): Boolean = suspendCancellableCoroutine { c ->
    val deja = CancellationSignal()
    c.invokeOnCancellation { deja.cancel() }
    val pide = BiometricPrompt.Builder(contexto).setTitle(titulo).setSubtitle("Con tu huella o el bloqueo del móvil").apply {
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.R) setAllowedAuthenticators(Authenticators.BIOMETRIC_WEAK or Authenticators.DEVICE_CREDENTIAL)
        else @Suppress("DEPRECATION") setDeviceCredentialAllowed(true)
    }.build()
    pide.authenticate(deja, contexto.mainExecutor, object : BiometricPrompt.AuthenticationCallback() {
        override fun onAuthenticationSucceeded(result: BiometricPrompt.AuthenticationResult?) {
            if (c.isActive) c.resume(true)
        }

        override fun onAuthenticationError(errorCode: Int, errString: CharSequence?) {
            if (c.isActive) c.resume(false)
        }
    })
}
