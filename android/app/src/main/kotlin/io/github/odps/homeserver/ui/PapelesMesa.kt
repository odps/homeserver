package io.github.odps.homeserver.ui

import android.net.Uri
import androidx.compose.foundation.text.input.TextFieldState
import androidx.compose.foundation.text.input.setTextAndPlaceCursorAtEnd
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateListOf
import androidx.compose.runtime.mutableStateMapOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.ui.graphics.asImageBitmap
import io.github.odps.homeserver.AMano
import io.github.odps.homeserver.Aplicacion
import io.github.odps.homeserver.Listo
import io.github.odps.homeserver.NoVale
import io.github.odps.homeserver.nucleo.Papeles
import io.github.odps.homeserver.nucleo.PapelesBorrador
import io.github.odps.homeserver.nucleo.PapelesNuevo
import io.github.odps.homeserver.nucleo.Rechazada
import io.github.odps.homeserver.nucleo.Subida
import io.github.odps.homeserver.nucleo.TipoAdjunto
import kotlinx.coroutines.CoroutineStart
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext

/** Los que admite el servidor en un documento. */
const val MAX_FICHEROS_PAPELES = 10
private const val LADO_PAPELES = 3000 // lo que guarda el servidor: más no sirve
private const val MAX_PDF_PAPELES = 15 shl 20
private const val MAX_A_LA_VEZ = 40 shl 20 // está todo en memoria

/**
 * Un papel a medio añadir. Aquí, y no en la pantalla, para que sobreviva a girar el móvil y a ir a la
 * cámara; y en memoria, para que ni el número ni las fotos lleguen al disco antes de cifrarse.
 */
class BorradorPapeles(private val app: Aplicacion) {
    var tipo by mutableStateOf<String?>(null)
    val titulo = TextFieldState()
    val titular = TextFieldState()
    val numero = TextFieldState()
    val caduca = TextFieldState()
    val meses = TextFieldState()
    val ficheros = mutableStateListOf<Listo>()

    /** El rechazado que se está corrigiendo. */
    var corrige by mutableStateOf<String?>(null)
        private set
    var leyendo by mutableStateOf(false)
        private set
    var guardando by mutableStateOf(false)

    /** Ya está apuntado: su pantalla se cierra. */
    var guardado by mutableStateOf(false)

    /** Lo había, y no se guarda a medias: hay que escribirlo otra vez. */
    var faltaNumero by mutableStateOf(false)
        private set
    private var enDisco = emptyList<Listo>()

    /** Se ha pulsado «Guardar» con la fecha a medias: ahora sí se dice. */
    var guardarSinFecha by mutableStateOf(false)

    private val campos get() = listOf(titulo, titular, numero, caduca, meses)
    val vacio get() = tipo == null && ficheros.isEmpty() && campos.all { it.text.isEmpty() }

    /** Algo de lo que va plegado. */
    val conDetalles get() = corrige != null || listOf(titulo, titular, numero, meses).any { it.text.isNotEmpty() }

    fun olvida() {
        if (MesaPapeles.enDisco === this) {
            MesaPapeles.enDisco = null
            app.ambito.launch { app.nucleo.papeles.olvidaBorrador() }
        }
        enDisco = emptyList()
        faltaNumero = false
        tipo = null
        corrige = null
        guardarSinFecha = false
        campos.forEach { it.setTextAndPlaceCursorAtEnd("") }
        ficheros.clear()
    }

    /** Con [mala], uno rechazado que se corrige: como estaba. Lo que ya se le haya cambiado se queda. */
    fun corrigeSiHace(p: Papeles, mala: Rechazada?) {
        if (mala != null && corrige == null && !guardando && !guardado) p.nuevoDe(mala)?.let { comoEstaba(mala.clave, it) }
    }

    /** Al salir de la app. Sin el número, que hasta que se da a guardar no va al disco ni cifrado. */
    fun aSalvo(para: String) {
        if (corrige != null || guardando) return
        if (vacio) return olvida()
        val todos = ficheros.toList()
        val ya = if (MesaPapeles.enDisco === this) enDisco.zip(todos).takeWhile { (a, b) -> a === b }.size else 0
        val hayNumero = if (numero.text.isNotEmpty() || faltaNumero) "si" else ""
        val b = PapelesBorrador(para, listOf(tipo.orEmpty(), hayNumero) + campos.map { if (it === numero) "" else "${it.text}" }, subidas(0))
        MesaPapeles.enDisco = this
        enDisco = todos
        app.ambito.launch { app.nucleo.papeles.guardaBorrador(b, ya) }
    }

    /** Lo que se guardó con [aSalvo]. Va delante de lo que se haya puesto mientras se leía. */
    suspend fun recupera(g: PapelesBorrador) {
        val suyos = withContext(Dispatchers.Default) {
            g.ficheros.map { f ->
                if (f.tipo == "application/pdf") Listo(TipoAdjunto.PDF, f.datos, f.nombre)
                else Listo(TipoAdjunto.FOTO, f.datos, f.nombre, runCatching { imagen(f.datos, 320).asImageBitmap() }.getOrNull())
            }
        }
        if (tipo == null) tipo = g.datos[0].ifEmpty { null }
        faltaNumero = g.datos[1].isNotEmpty()
        campos.zip(g.datos.drop(2)).forEach { (c, v) -> if (c.text.isEmpty()) c.setTextAndPlaceCursorAtEnd(v) }
        ficheros.addAll(0, suyos)
        enDisco = suyos
        MesaPapeles.enDisco = this
    }

    private fun comoEstaba(clave: String, n: PapelesNuevo) {
        olvida()
        corrige = clave
        tipo = n.tipo
        listOf(n.titulo, n.titular, n.numero, n.caduca?.let(::fechaEscritaPapeles), n.meses?.toString()).forEachIndexed { i, v -> campos[i].setTextAndPlaceCursorAtEnd(v.orEmpty()) }
    }

    /** Los ficheros que admite este documento: lo dice su pantalla. */
    var caben = MAX_FICHEROS_PAPELES

    /** Algo que decir en cuanto se vea la pantalla. */
    var dice by mutableStateOf<String?>(null)

    /** La de la cámara, también sin haber puesto la huella: a memoria y, cifrada, al borrador. */
    suspend fun camara(papel: String, doc: String) {
        lee(caben, listOf(suspend { app.aMano.deLaCamara(LADO_PAPELES, papel) }), "Esa foto no se puede leer.") { dice = it }.join()
        app.aMano.borraCamara(papel) // si no cabía, ni se ha leído
        aSalvo(doc)
    }

    fun galeria(uris: List<Uri>, caben: Int, di: (String) -> Unit) =
        lee(caben, uris.map { u -> suspend { app.aMano.deLaGaleria(u, LADO_PAPELES) } }, "Alguna foto no se puede leer.", di)

    fun pdf(uri: Uri, caben: Int, di: (String) -> Unit) = lee(caben, listOf(suspend { app.aMano.leePdf(uri, di) }), null, di)

    private suspend fun AMano.leePdf(uri: Uri, di: (String) -> Unit): Listo? {
        val l = pdf(uri, MAX_PDF_PAPELES, "Papeles").onFailure { di((it as NoVale).texto) }.getOrNull() ?: return null
        // Sin red, el «no» del servidor llegaría horas después.
        if (l.datos.size > 5 && l.datos.decodeToString(0, 5) == "%PDF-") return l
        di("Eso no es un PDF.")
        return null
    }

    private fun lee(caben: Int, cuales: List<suspend () -> Listo?>, siNo: String?, di: (String) -> Unit): Job {
        leyendo = true
        return app.ambito.launch {
            try {
                MesaPapeles.recupera(app).join()
                for (cual in cuales) {
                    if (ficheros.size >= caben) return@launch di("Son $MAX_FICHEROS_PAPELES archivos por documento, como mucho.")
                    val l = cual()
                    if (l == null) siNo?.let(di)
                    else if (ficheros.sumOf { it.datos.size } + l.datos.size > MAX_A_LA_VEZ) return@launch di("Son demasiados de una vez. Guarda estos y añade luego los demás.")
                    else ficheros += l
                }
            } finally {
                leyendo = false
            }
        }
    }

    /** [desde]: cuántos tiene ya el documento, para no repetir el nombre de las fotos. */
    fun subidas(desde: Int): List<Subida> = ficheros.mapIndexed { i, l ->
        if (l.tipo == TipoAdjunto.PDF) Subida(l.nombre ?: "documento.pdf", "application/pdf", l.datos) else Subida("Foto ${desde + i + 1}.jpg", "image/jpeg", l.datos)
    }
}

/** Los que hay a medias: uno nuevo («») y los de cada documento al que se le añaden ficheros. */
object MesaPapeles {
    private val hay = mutableStateMapOf<String, BorradorPapeles>()
    private var recuperado: Job? = null

    /** El que está guardado, que es uno. */
    var enDisco: BorradorPapeles? = null

    /** Una vez por arranque: lo que se quedó a medias al cerrar Android la app. */
    fun recupera(app: Aplicacion): Job = recuperado ?: app.ambito.launch(start = CoroutineStart.LAZY) {
        app.nucleo.papeles.borrador()?.let { de(it.para, app).recupera(it) }
    }.also {
        recuperado = it
        it.start()
    }

    /** [abierto]: el de la pantalla que se ve. Si no es ninguno, el nuevo. */
    fun guarda(abierto: String, app: Aplicacion) {
        if (recupera(app).isCompleted) hay[abierto]?.aSalvo(abierto)
    }

    fun de(doc: String, app: Aplicacion): BorradorPapeles = hay.getOrPut(doc) {
        if (hay.isEmpty()) app.ambito.launch {
            app.nucleo.vinculo.first { it == null }
            hay.values.forEach { it.olvida() }
            hay.clear()
        }
        BorradorPapeles(app)
    }

    private val recogiendo = HashSet<String>()

    /**
     * Al volver de la cámara. Lo de Papeles está detrás de la huella, y hasta ponerla la foto se quedaría en
     * claro en la caché: se recoge antes, sin enseñar nada.
     */
    fun recoge(app: Aplicacion) {
        if (app.nucleo.vinculo.value == null) return
        app.aMano.recogidas().filter(recogiendo::add).forEach { doc ->
            app.ambito.launch {
                // Mientras se hacía la foto, el documento puede haber recibido el id del servidor.
                val suyo = app.nucleo.papeles.idDeAhora(doc)
                if (suyo != doc) muda(doc, suyo) // si lo hace después la pantalla, pisaría este
                de(suyo, app).camara(doc, suyo)
                recogiendo -= doc
            }
        }
    }

    /** El documento ya tiene el id del servidor. */
    fun muda(de: String, a: String) {
        hay.remove(de)?.let { hay[a] = it }
    }

    /** Hay uno nuevo empezado. */
    val aMedias get() = hay[""]?.vacio == false
}
