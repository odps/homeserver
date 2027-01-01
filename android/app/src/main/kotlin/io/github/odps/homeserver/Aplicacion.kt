package io.github.odps.homeserver

import android.app.Application
import android.content.Context
import android.os.Build
import android.provider.Settings
import io.github.odps.homeserver.nucleo.Homeserver
import java.io.File
import java.time.Clock
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.combine
import kotlinx.coroutines.flow.distinctUntilChanged
import kotlinx.coroutines.flow.drop
import kotlinx.coroutines.flow.map
import kotlinx.coroutines.flow.mapNotNull
import kotlinx.coroutines.launch
import okhttp3.OkHttpClient

/** Las dependencias, hechas a mano: una de cada en todo el proceso. */
class Aplicacion : Application() {
    /** Lo que no debe pararse porque se cierre una pantalla. */
    val ambito = CoroutineScope(SupervisorJob() + Dispatchers.Main.immediate)

    private val almacen by lazy { AlmacenCifrado(this) }

    val nucleo by lazy {
        Homeserver(
            almacen = almacen,
            clave = ClaveKeystore(),
            http = OkHttpClient(),
            reloj = Clock.systemUTC(),
            version = BuildConfig.VERSION_NAME,
            modelo = modelo(),
            so = "Android ${Build.VERSION.RELEASE}",
            versionCodigo = BuildConfig.VERSION_CODE.toLong(),
            depuracion = BuildConfig.LOCAL,
            carpeta = File(noBackupFilesDir, "ficheros"),
        )
    }

    val union by lazy { Union(nucleo, ambito) }
    val push by lazy { Push(this, nucleo, ambito) }
    val notificaciones by lazy { Notificaciones(this) }

    val aMano by lazy { AMano(this) }

    /** Se ha tocado la notificación de Talia: abrir el chat. */
    val chatTocado = MutableStateFlow(false)

    /** Se ha tocado el widget de Compra. */
    val compraTocada = MutableStateFlow<CompraTocada?>(null)

    /** La app que hay que abrir: se ha tocado su widget, un acceso del icono o lo que se ha compartido con ella. */
    val appTocada = MutableStateFlow<String?>(null)

    /** La que se acaba de abrir, si va dentro de otra o lleva a otra: qué sección enseñar. Lo quita la pantalla que las lleva. */
    val seccionTocada = MutableStateFlow<String?>(null)

    /** Y, dentro de ella, qué: la app y el id de un libro, de un artículo o el enlace de una noticia. Lo quita quien lo abre. */
    val cosaTocada = MutableStateFlow<Pair<String, String>?>(null)

    /** Y, dentro de ella, lo de añadir: «gastos» o «papeles». Lo quita su pantalla. */
    val anadirEn = MutableStateFlow<String?>(null)

    /** Abrir el libro que se dejó a medias. */
    val seguirLeyendo = MutableStateFlow(false)

    /** El aviso que se ha tocado en una notificación, hasta que su pantalla lo enseña. */
    val avisoTocado = MutableStateFlow<String?>(null)

    override fun onCreate() {
        super.onCreate()
        ambito.launch {
            // Al arrancar sin cuenta pero con ficheros, el llavero puede no responder: no se borra nada.
            var deVerdad = almacen.vacio
            nucleo.vinculo.map { it != null }.distinctUntilChanged().collect { unido ->
                if (unido) {
                    Tareas.cadaDia(this@Aplicacion)
                } else if (deVerdad) {
                    Tareas.quita(this@Aplicacion)
                    push.olvida()
                    DescansoEntreno.quita(this@Aplicacion) // su alarma lleva el ejercicio, y sonaría en la cuenta siguiente
                    aMano.olvida()
                    avisoTocado.value = null
                    chatTocado.value = false
                    compraTocada.value = null
                    appTocada.value = null
                    seccionTocada.value = null
                    anadirEn.value = null
                    cosaTocada.value = null
                    seguirLeyendo.value = false
                    if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.S) {
                        WidgetCompra.borra(this@Aplicacion)
                        WidgetHabitos.borra(this@Aplicacion)
                        PINTORES.forEach { it.borra(this@Aplicacion) }
                    }
                }
                deVerdad = true
            }
        }
        ambito.launch {
            nucleo.pendientes.map { it > 0 }.distinctUntilChanged().collect { hay ->
                if (hay) Tareas.alVolverLaRed(this@Aplicacion)
            }
        }
        ambito.launch {
            nucleo.pushActivo.collect { if (it) Tareas.cadaSeisHoras(this@Aplicacion) }
        }
        ambito.launch {
            nucleo.avisos.estado.mapNotNull { it.valor }.distinctUntilChanged().collect { notificaciones.ajusta(it) }
        }
        ambito.launch {
            nucleo.sinContestar.drop(1).collect { if (it == null) notificaciones.contestaOtraVez() }
        }
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.S) {
            ambito.launch {
                combine(nucleo.vinculo, nucleo.compra.estado) { v, e -> (v != null) to e.valor }.distinctUntilChanged()
                    .drop(1) // al arrancar aún no se ha leído nada, y el widget sigue como estaba
                    .collect { WidgetCompra.enUnMomento(this@Aplicacion) }
            }
            ambito.launch {
                combine(nucleo.vinculo, nucleo.habitos.pantalla.estado) { v, e -> (v != null) to e.valor }.distinctUntilChanged()
                    .drop(1).collect { WidgetHabitos.enUnMomento(this@Aplicacion) }
            }
            PINTORES.forEach { it.mira(this) }
        }
    }

    /**
     * Cómo se llama el móvil en Ajustes. Build.MODEL es a veces una referencia que nadie
     * reconoce, y con esto se decide cuál se une y cuál se quita.
     */
    private fun modelo(): String {
        Settings.Global.getString(contentResolver, Settings.Global.DEVICE_NAME)?.trim()?.ifEmpty { null }?.let { return it }
        val marca = Build.MANUFACTURER.replaceFirstChar { it.titlecase() }
        return if (Build.MODEL.startsWith(marca, ignoreCase = true)) Build.MODEL else "$marca ${Build.MODEL}"
    }
}

val Context.nucleo get() = aplicacion.nucleo
val Context.aplicacion get() = applicationContext as Aplicacion
