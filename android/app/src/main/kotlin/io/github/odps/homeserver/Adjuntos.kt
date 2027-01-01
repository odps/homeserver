package io.github.odps.homeserver

import android.content.Context
import android.graphics.Bitmap
import android.graphics.Canvas
import android.graphics.Color
import android.graphics.ImageDecoder
import android.net.Uri
import android.provider.OpenableColumns
import androidx.compose.foundation.text.input.TextFieldState
import androidx.compose.foundation.text.input.clearText
import androidx.compose.foundation.text.input.insert
import androidx.compose.foundation.text.input.placeCursorAtEnd
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.runtime.snapshotFlow
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.graphics.asImageBitmap
import androidx.core.content.FileProvider
import androidx.core.graphics.createBitmap
import androidx.core.graphics.scale
import io.github.odps.homeserver.nucleo.TipoAdjunto
import java.io.ByteArrayOutputStream
import java.io.File
import java.io.IOException
import java.io.InputStream
import kotlin.math.max
import kotlin.math.roundToInt
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext

private const val LADO = 2048
private const val MINI = 320
private const val ENTRE_GUARDAR = 500L
private const val MAX_PDF = 5 * 1024 * 1024

/** Una foto o un PDF ya leído, que se ve antes de mandarlo. */
class Listo(val tipo: TipoAdjunto, val datos: ByteArray, val nombre: String? = null, val mini: ImageBitmap? = null)

/**
 * Lo que se tiene entre manos en el chat y aún no se ha mandado. Aquí, y no en la pantalla,
 * para que sobreviva a girar el móvil; y en memoria, para que no llegue al disco. Menos [texto],
 * que además se guarda cifrado: si no, se perdería al actualizar la app.
 */
class AMano(private val app: Context) {
    val grabadora = Grabadora(app)
    var listo by mutableStateOf<Listo?>(null)

    /** Lo escrito en la caja. Antes de usarla, [recupera]. */
    val texto = TextFieldState()
    private val recuperado = CompletableDeferred<Unit>()
    private var guardando = false

    /** Pone en la caja lo que se dejó a medias y, desde entonces, guarda cada cambio: también el de vaciarla al enviar con la pantalla ya cerrada. */
    suspend fun recupera() {
        if (!guardando) {
            guardando = true
            app.aplicacion.ambito.launch {
                val chat = app.nucleo.chat
                var guardado = chat.borrador().orEmpty()
                if (guardado.isNotEmpty()) texto.edit {
                    insert(0, if (length == 0) guardado else "$guardado\n")
                    placeCursorAtEnd()
                }
                recuperado.complete(Unit)
                snapshotFlow { texto.text.toString() }.collect {
                    if (it == guardado) return@collect
                    chat.guardaBorrador(it)
                    guardado = it
                    delay(ENTRE_GUARDAR) // y luego lo último, sin pasar por cada letra
                }
            }
        }
        recuperado.await()
    }

    /** Lo que lleva una semana sin tocarse, fuera también de la caja. */
    suspend fun caduca() {
        if (app.nucleo.chat.caducaBorrador()) withContext(Dispatchers.Main) { texto.clearText() }
    }

    /** Lo que ha traído «Compartir», hasta que el chat lo pone en su caja. */
    var compartido by mutableStateOf<Compartido?>(null)

    /** Se ha pedido un chat nuevo, y falta confirmarlo. */
    var vaciar by mutableStateOf(false)

    /** El chat se está viendo: lo que conteste Talia no hace falta notificarlo. */
    @Volatile var aLaVista = false

    /** Se ha salido de la pestaña: al volver, abajo del todo. */
    var haSalido = false

    private val carpeta = File(app.cacheDir, "camara")

    private val dePapeles = File(carpeta, "papeles")
    private fun deCamara(papel: String?) = if (papel == null) File(carpeta, "foto.jpg") else File(dePapeles, "de-$papel.jpg")

    /** Dónde tiene que dejar la foto la cámara. [papel]: para qué documento, y la recoge [recogidas]. */
    fun paraLaCamara(papel: String? = null): Uri {
        val f = deCamara(papel)
        f.parentFile?.mkdirs()
        return FileProvider.getUriForFile(app, "${app.packageName}.camara", f)
    }

    suspend fun deLaCamara(lado: Int = LADO, papel: String? = null): Listo? = withContext(Dispatchers.IO) {
        try {
            foto(ImageDecoder.createSource(deCamara(papel)), lado)
        } finally {
            borraCamara(papel)
        }
    }

    fun borraCamara(papel: String?) {
        deCamara(papel).delete()
    }

    /** De qué documentos hay una foto de la cámara sin recoger. */
    fun recogidas(): List<String> {
        val hay = dePapeles.listFiles().orEmpty()
        hay.filter { it.length() == 0L }.forEach { it.delete() } // se volvió sin hacerla
        return hay.filter { it.length() > 0 }.map { it.name.removePrefix("de-").removeSuffix(".jpg") }
    }

    suspend fun deLaGaleria(uri: Uri, lado: Int = LADO): Listo? = withContext(Dispatchers.IO) { foto(ImageDecoder.createSource(app.contentResolver, uri), lado) }

    fun borraCamara() {
        carpeta.deleteRecursively()
    }

    fun olvida() {
        grabadora.descarta()
        listo = null
        texto.clearText()
        compartido = null
        vaciar = false
        borraCamara()
    }

    /** Más pequeña y en JPEG. Al volver a hacerla se quedan fuera el sitio y la hora que llevaba dentro. */
    private fun foto(de: ImageDecoder.Source, lado: Int): Listo? = try {
        val grande = ImageDecoder.decodeBitmap(de) { d, info, _ ->
            d.allocator = ImageDecoder.ALLOCATOR_SOFTWARE
            val (w, h) = cabe(info.size.width, info.size.height, lado)
            d.setTargetSize(w, h)
        }
        val salida = ByteArrayOutputStream()
        sobreBlanco(grande).compress(Bitmap.CompressFormat.JPEG, 85, salida)
        val (w, h) = cabe(grande.width, grande.height, MINI)
        Listo(TipoAdjunto.FOTO, salida.toByteArray(), "foto.jpg", grande.scale(w, h).asImageBitmap())
    } catch (_: IOException) {
        null
    } catch (_: SecurityException) { // la galería ya no la deja leer
        null
    }

    /** Lo transparente, en un JPEG, saldría negro. */
    private fun sobreBlanco(b: Bitmap): Bitmap {
        if (!b.hasAlpha()) return b
        return createBitmap(b.width, b.height).also {
            Canvas(it).apply {
                drawColor(Color.WHITE)
                drawBitmap(b, 0f, 0f, null)
            }
        }
    }

    /** El PDF, o por qué no puede ser. */
    suspend fun pdf(uri: Uri, tope: Int = MAX_PDF, quien: String = "Talia"): Result<Listo> = withContext(Dispatchers.IO) {
        try {
            val datos = app.contentResolver.openInputStream(uri)?.use { leeHasta(it, tope + 1) }
            when {
                datos == null || datos.isEmpty() -> Result.failure(NoVale("Ese PDF no se puede leer."))
                datos.size > tope -> Result.failure(NoVale("Ese PDF pasa de ${tope shr 20} MB, que es lo que admite $quien."))
                else -> Result.success(Listo(TipoAdjunto.PDF, datos, nombreDe(uri)))
            }
        } catch (_: IOException) {
            Result.failure(NoVale("Ese PDF no se puede leer."))
        } catch (_: SecurityException) {
            Result.failure(NoVale("Ese PDF no se puede leer."))
        }
    }

    private fun nombreDe(uri: Uri): String =
        app.contentResolver.query(uri, arrayOf(OpenableColumns.DISPLAY_NAME), null, null, null)
            ?.use { if (it.moveToFirst()) it.getString(0) else null }?.trim()?.ifEmpty { null } ?: "documento.pdf"
}

/** Un texto de otra app. [ojo]: lo que hay que saber antes de mandarlo. */
class Compartido(val texto: String, val ojo: String?)

/**
 * Si un fichero que trae otra app es suyo. Con un «file:», o con uno de esta, nos haría leer lo nuestro y enseñarlo.
 * Delante de la autoridad puede ir el número de otro perfil: «10@…».
 */
internal fun esDeFuera(esquema: String?, autoridad: String?, paquete: String) =
    esquema == "content" && autoridad?.substringAfterLast('@')?.startsWith(paquete) == false

/** Uno enorme no se lee entero para decir que no cabe. */
private fun leeHasta(de: InputStream, tope: Int): ByteArray {
    val salida = ByteArrayOutputStream()
    val trozo = ByteArray(64 * 1024)
    while (salida.size() < tope) {
        val n = de.read(trozo)
        if (n < 0) break
        salida.write(trozo, 0, n)
    }
    return salida.toByteArray()
}

class NoVale(val texto: String) : Exception()

/** Las medidas de algo para que su lado largo no pase de [lado]. Nunca lo agranda. */
internal fun cabe(ancho: Int, alto: Int, lado: Int): Pair<Int, Int> {
    val k = lado.toFloat() / max(ancho, alto)
    if (k >= 1) return ancho to alto
    return (ancho * k).roundToInt().coerceAtLeast(1) to (alto * k).roundToInt().coerceAtLeast(1)
}
