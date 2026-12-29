package io.github.odps.homeserver

import android.content.Context
import android.media.AudioAttributes
import android.media.AudioFocusRequest
import android.media.AudioManager
import android.media.MediaRecorder
import android.os.Build
import android.os.SystemClock
import android.system.ErrnoException
import android.system.Os
import android.system.OsConstants
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import java.io.File
import java.io.FileDescriptor
import java.io.FileInputStream
import java.io.IOException
import java.io.RandomAccessFile

private const val DIEZ_MINUTOS = 10 * 60 * 1000

/** Una nota de voz: grabándose, o parada y con lo que se oyó en [datos]. */
class Grabacion(val desde: Long, val datos: ByteArray? = null, val dura: Long = 0)

/**
 * Si se graba en memoria, o en un fichero porque este móvil no deja otra cosa. null: de ninguna
 * manera, así que lo que pasa es que el micrófono está ocupado.
 */
internal fun dondeGraba(memoria: Boolean, graba: (memoria: Boolean) -> Boolean): Boolean? =
    listOf(memoria, false).distinct().firstOrNull(graba)

/**
 * Graba una nota de voz en memoria, nunca en un fichero con nombre. Parar no la manda: eso lo
 * decide la persona. Se llama desde el hilo principal.
 */
class Grabadora(private val app: Context) {
    var estado by mutableStateOf<Grabacion?>(null)
        private set

    private var aparato: MediaRecorder? = null
    private var sitio: FileDescriptor? = null
    private var enMemoria = Build.VERSION.SDK_INT >= Build.VERSION_CODES.R

    private val sonido = app.getSystemService(AudioManager::class.java)

    // Una llamada quita el foco: lo grabado hasta entonces se queda.
    private val foco = AudioFocusRequest.Builder(AudioManager.AUDIOFOCUS_GAIN_TRANSIENT_EXCLUSIVE)
        .setAudioAttributes(AudioAttributes.Builder().setUsage(AudioAttributes.USAGE_ASSISTANT).setContentType(AudioAttributes.CONTENT_TYPE_SPEECH).build())
        .setOnAudioFocusChangeListener { if (it == AudioManager.AUDIOFOCUS_LOSS || it == AudioManager.AUDIOFOCUS_LOSS_TRANSIENT) para() }
        .build()

    /** false: el micrófono no está libre. */
    fun empieza(): Boolean {
        descarta()
        if (sonido.requestAudioFocus(foco) != AudioManager.AUDIOFOCUS_REQUEST_GRANTED) return false
        enMemoria = dondeGraba(enMemoria, ::graba) ?: return false.also { suelta() }
        estado = Grabacion(SystemClock.elapsedRealtime())
        return true
    }

    private fun graba(memoria: Boolean): Boolean {
        val a = nuevo()
        aparato = a
        try {
            sitio = hueco(memoria)
            a.setAudioSource(MediaRecorder.AudioSource.MIC)
            a.setOutputFormat(MediaRecorder.OutputFormat.OGG)
            a.setAudioEncoder(MediaRecorder.AudioEncoder.OPUS)
            a.setAudioChannels(1)
            a.setAudioSamplingRate(16_000)
            a.setAudioEncodingBitRate(24_000)
            a.setMaxDuration(DIEZ_MINUTOS)
            a.setOutputFile(sitio)
            a.setOnInfoListener { _, que, _ -> if (que == MediaRecorder.MEDIA_RECORDER_INFO_MAX_DURATION_REACHED) para() }
            a.setOnErrorListener { _, _, _ -> para() }
            a.prepare()
            a.start()
            return true
        } catch (_: IOException) {
        } catch (_: ErrnoException) {
        } catch (_: RuntimeException) { // MediaRecorder: lo está usando otra app
        }
        cierra()
        return false
    }

    fun para() {
        val e = estado ?: return
        val a = aparato ?: return
        val dura = SystemClock.elapsedRealtime() - e.desde
        val datos = try {
            a.stop()
            sitio?.let(::lee)
        } catch (_: RuntimeException) { // no ha llegado a grabar nada
            null
        } catch (_: IOException) {
            null
        } catch (_: ErrnoException) {
            null
        }
        suelta()
        if ((datos == null || datos.isEmpty()) && dura > 2_000) enMemoria = false // este móvil no deja: la próxima, en un fichero
        estado = Grabacion(e.desde, datos ?: ByteArray(0), dura)
    }

    fun descarta() {
        suelta()
        estado = null
    }

    private fun suelta() {
        cierra()
        sonido.abandonAudioFocusRequest(foco)
    }

    private fun cierra() {
        aparato?.release()
        aparato = null
        try {
            sitio?.let { Os.close(it) }
        } catch (_: ErrnoException) { // ya no estaba
        }
        sitio = null
    }

    /** Un trozo de memoria. Si no puede ser, un fichero que se queda sin nombre antes de escribir en él. */
    private fun hueco(memoria: Boolean): FileDescriptor {
        if (memoria && Build.VERSION.SDK_INT >= Build.VERSION_CODES.R) return Os.memfd_create("voz", 0)
        val f = File.createTempFile("voz", null, app.cacheDir)
        try {
            return RandomAccessFile(f, "rw").use { Os.dup(it.fd) }
        } finally {
            f.delete()
        }
    }

    private fun lee(d: FileDescriptor): ByteArray {
        Os.lseek(d, 0, OsConstants.SEEK_SET)
        return FileInputStream(d).readBytes() // sin cerrar: lo hace suelta()
    }

    @Suppress("DEPRECATION")
    private fun nuevo() = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.S) MediaRecorder(app) else MediaRecorder()
}
