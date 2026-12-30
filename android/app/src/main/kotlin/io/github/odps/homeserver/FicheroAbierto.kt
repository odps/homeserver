package io.github.odps.homeserver

import android.content.Context
import android.os.Handler
import android.os.HandlerThread
import android.os.ParcelFileDescriptor
import android.os.ProxyFileDescriptorCallback
import android.os.storage.StorageManager
import android.system.ErrnoException
import android.system.OsConstants
import androidx.core.content.getSystemService
import io.github.odps.homeserver.nucleo.Fichero
import java.io.IOException

/**
 * Para lo de Android que pide un fichero, como PdfRenderer: se descifra según lo lee, sin que haya
 * una copia en claro. Al cerrarlo se cierra también este [Fichero].
 */
fun Fichero.descriptor(contexto: Context): ParcelFileDescriptor {
    val hilo = HandlerThread("fichero").apply { start() }
    return try {
        contexto.getSystemService<StorageManager>()!!.openProxyFileDescriptor(ParcelFileDescriptor.MODE_READ_ONLY, object : ProxyFileDescriptorCallback() {
            override fun onGetSize() = tamano

            override fun onRead(offset: Long, size: Int, data: ByteArray): Int = try {
                lee(offset, data, 0, size)
            } catch (_: IOException) {
                throw ErrnoException("read", OsConstants.EIO)
            }

            override fun onRelease() {
                close()
                hilo.quitSafely()
            }
        }, Handler(hilo.looper))
    } catch (e: IOException) {
        close()
        hilo.quitSafely()
        throw e
    }
}
