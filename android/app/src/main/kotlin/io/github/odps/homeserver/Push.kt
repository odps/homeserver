package io.github.odps.homeserver

import android.content.Context
import androidx.core.content.edit
import androidx.work.ExistingWorkPolicy
import io.github.odps.homeserver.nucleo.DestinoPush
import io.github.odps.homeserver.nucleo.Fallo
import io.github.odps.homeserver.nucleo.Homeserver
import io.github.odps.homeserver.nucleo.fallo
import io.github.odps.homeserver.nucleo.traeAviso
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.async
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.combine
import kotlinx.coroutines.launch
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import kotlinx.coroutines.withContext
import kotlinx.coroutines.withTimeoutOrNull
import org.unifiedpush.android.connector.FailedReason
import org.unifiedpush.android.connector.PushService
import org.unifiedpush.android.connector.UnifiedPush
import org.unifiedpush.android.connector.data.PushEndpoint
import org.unifiedpush.android.connector.data.PushMessage

private const val QUIERE = "quiere"
private const val PULSADO = "pulsado" // «Activar», y el servidor aún no lo sabe
private const val QUITADOS = "quitados-en-la-web"
private const val SIN_TEXTO = 4_000L // el conector suelta el servicio a los 5 s, y Android puede parar la app
private const val GOOGLE_TARDA = 20_000L
private const val POR_SI_ACASO = 60_000L

/** Cómo van las notificaciones de este móvil. [dice]: por qué no están, si se sabe. */
data class EstadoPush(val activo: Boolean, val enMarcha: Boolean, val dice: String?)

/**
 * Los avisos como notificaciones. El push llega por los servicios de Google del móvil
 * (UnifiedPush con el distribuidor de FCM dentro de la app) y solo despierta: lo que dice el
 * aviso se baja del servidor.
 */
class Push(private val app: Context, private val nucleo: Homeserver, private val ambito: CoroutineScope) {
    private val ajustes = app.getSharedPreferences("push", Context.MODE_PRIVATE)

    /** La persona lo ha pedido, aunque aún falte algo para que llegue. */
    private val quiere = MutableStateFlow(ajustes.getBoolean(QUIERE, false))
    private val dice = MutableStateFlow(Fallo.AvisosQuitados.texto.takeIf { ajustes.getBoolean(QUITADOS, false) })
    val estado = combine(nucleo.pushActivo, quiere, dice) { activo, quiere, dice -> EstadoPush(activo, quiere && !activo, dice) }

    private val turno = Mutex()
    private var abierta = false

    @Volatile private var esperando: CompletableDeferred<PushEndpoint?>? = null

    /** La persona ha pulsado «Activar». */
    fun activa() {
        dice.value = null
        pon(true)
        ajustes.edit { putBoolean(PULSADO, true) }
        intentalo()
    }

    /**
     * Al abrir la app: Google puede haber cambiado la dirección, y el servidor, la clave.
     * [nueva]: no es la misma pantalla, que Android ha vuelto a crear. Esa cuenta si la app se
     * había cerrado del todo.
     */
    fun alAbrir(nueva: Boolean) {
        if (abierta && !nueva) return
        abierta = true
        if (quiere.value) intentalo()
    }

    private fun intentalo() {
        // Antes de empezar: Android puede cerrar la app a mitad.
        Tareas.activaPush(app, ExistingWorkPolicy.REPLACE, POR_SI_ACASO)
        ambito.launch { if (completa()) Tareas.yaActivado(app) else Tareas.activaPush(app, ExistingWorkPolicy.REPLACE) }
    }

    /**
     * Pide la dirección a Google y se la da al servidor. false: no ha salido, y vale la pena
     * repetirlo. Deshace el «Quitar» de la web solo si la persona ha pulsado «Activar».
     */
    suspend fun completa(): Boolean = turno.withLock {
        if (!quiere.value) return true
        // Solo el de dentro: otro que haya instalado mandaría los avisos por otro sitio.
        if (!withContext(Dispatchers.IO) { app.packageName in UnifiedPush.getDistributors(app) }) {
            return noPuede("Este móvil no tiene los servicios de Google, y sin ellos los avisos no llegan a la app.")
        }
        val clave = nucleo.clavePush().getOrElse { return falla(Result.failure<Unit>(it).fallo()!!) }
        val d = try {
            direccion(clave)
        } catch (_: UnifiedPush.VapidNotValidException) {
            return noPuede("Tu servidor no puede activarlos ahora. Prueba más tarde.")
        }
        if (d == null) {
            dice.value = "Google no contesta."
            return false
        }
        val llaves = d.pubKeySet ?: return noPuede("Este móvil no puede recibir los avisos cifrados.")
        // Se ha podido desactivar mientras contestaba.
        if (!quiere.value) return true
        val destino = DestinoPush(d.url, llaves.pubKey, llaves.auth)
        val r = if (ajustes.getBoolean(PULSADO, false)) nucleo.activaPush(destino) else nucleo.renuevaPush(destino)
        if (r.isFailure) return falla(r.fallo()!!)
        ajustes.edit { remove(PULSADO) }
        if (!quiere.value) nucleo.apagaPush() // o mientras se lo decía al servidor
        dice.value = null
        true
    }

    private suspend fun direccion(clave: String): PushEndpoint? {
        val llega = CompletableDeferred<PushEndpoint?>()
        esperando = llega
        return try {
            withContext(Dispatchers.IO) {
                UnifiedPush.saveDistributor(app, app.packageName)
                UnifiedPush.register(app, vapid = clave.trimEnd('='))
            }
            withTimeoutOrNull(GOOGLE_TARDA) { llega.await() }
        } finally {
            esperando = null
        }
    }

    private fun falla(f: Fallo): Boolean = when {
        f.pasajero -> {
            dice.value = f.texto.takeUnless { nucleo.pushActivo.value } // si ya llegan, no hay nada que decir
            false
        }
        f == Fallo.Desvinculado -> true
        f == Fallo.AvisosQuitados -> {
            olvida()
            dice.value = f.texto
            ajustes.edit { putBoolean(QUITADOS, true) } // puede pasar sin nadie mirando
            true
        }
        else -> noPuede(f.texto)
    }

    /** No va a salir por repetirlo. Si ya estaban activados, siguen como estaban. */
    private fun noPuede(porque: String): Boolean {
        if (!nucleo.pushActivo.value) pon(false)
        dice.value = porque
        return true
    }

    /** Lo que contesta Google. Sin nadie esperando, es que ha cambiado la dirección por su cuenta. */
    fun contesta(d: PushEndpoint?) {
        esperando?.complete(d) ?: run { if (d != null && quiere.value) Tareas.activaPush(app) }
    }

    /** null si ha salido bien; si no, por qué. */
    suspend fun apaga(): String? {
        val activo = nucleo.pushActivo.value
        val r = nucleo.apagaPush()
        if (activo && r.isFailure) return r.fallo()!!.texto
        olvida()
        return null
    }

    /** Aquí no queda nada: ni notificaciones, ni la dirección, ni las claves con las que se cifra. */
    fun olvida() {
        dice.value = null
        Tareas.quitaPush(app)
        app.notificaciones.quitaTodas()
        val estaba = quiere.value
        pon(false)
        if (!estaba) return
        ambito.launch(Dispatchers.IO) {
            UnifiedPush.removeDistributor(app)
            delay(GOOGLE_TARDA) // de ahí lee con qué darse de baja en Google
            if (!quiere.value) app.deleteSharedPreferences("UP-embedded_fcm")
        }
    }

    suspend fun prueba(): String? {
        val r = nucleo.pruebaPush()
        if (r.isSuccess) return null
        if (!nucleo.pushActivo.value) olvida() // el servidor ya no tiene este móvil
        return r.fallo()!!.texto
    }

    /** Pone las notificaciones como la bandeja. null: ha salido bien. */
    suspend fun repasa(): Fallo? {
        // Sin permiso no se verían, y contarían como enseñadas. Al volver a la app con él, salen.
        if (!app.notificaciones.permitidas) return null
        val f = nucleo.repasa { app.notificaciones.pinta(it) }.fallo()
        // Se ha desvinculado a mitad: las que se hayan puesto después de quitarlas todas.
        if (f == Fallo.Desvinculado && !quiere.value) app.notificaciones.quitaTodas()
        return f
    }

    /**
     * Ha llegado un push. Se mira ya, y también en una tarea, que sigue aunque Android pare la
     * app. Google baja la prioridad de los que no enseñan nada, y un aviso sin texto es mejor
     * que ninguno. Sin [hayUno], solo es que se ha leído algo en otro sitio: no hay nada que decir.
     */
    fun llega(hayUno: Boolean) {
        if (!nucleo.pushActivo.value) return
        Tareas.repasa(app)
        ambito.launch {
            val mirando = async { repasa() }
            if (!hayUno) return@launch
            // Una vez por push: ponerla otra vez volvería a sonar.
            val r = withTimeoutOrNull(SIN_TEXTO) { mirando.await() to true }
            if (r == null || r.first !in setOf(null, Fallo.Desvinculado)) app.notificaciones.sinTexto()
        }
    }

    private fun pon(si: Boolean) {
        quiere.value = si
        ajustes.edit {
            putBoolean(QUIERE, si)
            remove(PULSADO)
            remove(QUITADOS)
        }
    }
}

/** Repetirlo en un rato puede salir bien. */
val Fallo.pasajero get() = this in setOf(Fallo.SinRed, Fallo.ServidorCaido, Fallo.Limite)

/** Lo que entrega el conector. Solo lo llama esta app. */
class ServicioPush : PushService() {
    override fun onNewEndpoint(endpoint: PushEndpoint, instance: String) = aplicacion.push.contesta(endpoint)

    override fun onMessage(message: PushMessage, instance: String) {
        // Uno que no se descifra no es de nuestro servidor.
        if (message.decrypted) aplicacion.push.llega(traeAviso(message.content))
    }

    override fun onRegistrationFailed(reason: FailedReason, instance: String) = aplicacion.push.contesta(null)

    override fun onUnregistered(instance: String) {
        aplicacion.ambito.launch { aplicacion.push.apaga() }
    }
}
