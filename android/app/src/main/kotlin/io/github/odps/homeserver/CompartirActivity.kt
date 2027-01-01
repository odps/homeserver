package io.github.odps.homeserver

import android.content.Intent
import android.net.Uri
import android.os.Bundle
import androidx.activity.ComponentActivity
import androidx.activity.compose.setContent
import androidx.activity.enableEdgeToEdge
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ColumnScope
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.safeDrawingPadding
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.input.TextFieldLineLimits
import androidx.compose.foundation.text.input.rememberTextFieldState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.key
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.shadow
import androidx.compose.ui.semantics.LiveRegionMode
import androidx.compose.ui.semantics.liveRegion
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.core.content.IntentCompat
import io.github.odps.homeserver.nucleo.Guardado
import io.github.odps.homeserver.nucleo.TipoAdjunto
import io.github.odps.homeserver.nucleo.fallo
import io.github.odps.homeserver.ui.AcentoCompra
import io.github.odps.homeserver.ui.Boton
import io.github.odps.homeserver.ui.Botones
import io.github.odps.homeserver.ui.Campo
import io.github.odps.homeserver.ui.Clase
import io.github.odps.homeserver.ui.Estilo
import io.github.odps.homeserver.ui.IconoApp
import io.github.odps.homeserver.ui.MAX_FICHEROS_PAPELES
import io.github.odps.homeserver.ui.Medida
import io.github.odps.homeserver.ui.MesaPapeles
import io.github.odps.homeserver.ui.Tema
import io.github.odps.homeserver.ui.color
import io.github.odps.homeserver.ui.loQueHaya
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.async
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext

private const val SE_LEE = 4_000L // y da tiempo a tocar «Ver»
private const val MAX_CHAT = 8000 // lo que cabe en un mensaje a Talia
private const val MAX_PIE = 2000 // y con una foto o un PDF
private const val MAX_COMPRA = 2000
private const val SIN_UNIR = "Este móvil no está unido a tu servidor. Abre la app Homeserver y únelo."

/** Con quién se ha compartido: cada uno es un `activity-alias` del manifiesto, con su nombre en el menú de Android. */
private enum class Para(val app: String, val nombre: String) {
    LEER("leer", "Guardados"), TALIA("asistente", "Talia"), PAPELES("papeles", "Papeles"), COMPRA("compra", "Compra");

    companion object {
        fun de(i: Intent) = when (i.component?.className?.substringAfterLast('.')) {
            "CompartirTalia" -> TALIA
            "CompartirPapeles" -> PAPELES
            "CompartirCompra" -> COMPRA
            else -> LEER
        }
    }
}

/**
 * «Compartir» desde cualquier app. Un enlace se guarda en Guardados, que es lo que se ha elegido. A Talia y a Papeles
 * solo se lleva: allí se ve y se da a enviar o a guardar. Y a Compra se añade desde aquí, con un botón.
 */
class CompartirActivity : ComponentActivity() {
    override fun onCreate(savedInstanceState: Bundle?) {
        enableEdgeToEdge()
        super.onCreate(savedInstanceState)
        recibe(intent)
    }

    // Con la tarjeta de antes aún a la vista, Android no abre otra. Sin esto, y sin el «singleTop» del manifiesto, lo nuevo se perdía.
    override fun onNewIntent(intent: Intent) {
        super.onNewIntent(intent)
        setIntent(intent)
        recibe(intent)
    }

    /** Todo sale de [intent], y nada de la actividad: lo de antes puede seguir guardándose cuando llega otro. */
    private fun recibe(intent: Intent) {
        val para = Para.de(intent)
        val texto = intent.takeIf { it.action == Intent.ACTION_SEND }?.getCharSequenceExtra(Intent.EXTRA_TEXT)?.toString().orEmpty().trim()
        val titulo = intent.getCharSequenceExtra(Intent.EXTRA_SUBJECT)?.toString()?.trim()?.ifEmpty { null }
        if (nucleo.vinculo.value == null) return pinta(intent) { Tema { Acaba(para, null, Fin(SIN_UNIR, bien = false)) } }
        if (para == Para.COMPRA) return pinta(intent) { Tema(AcentoCompra) { ParaLaCompra(texto) } }

        val enlace = enlaceEn(texto)
        val ficheros = ficheros(intent)
        // En el ámbito de la app: si se quita la tarjeta antes de tiempo, se guarda igual.
        fun empieza() = aplicacion.ambito.async {
            noEsta(para) ?: when (para) {
                Para.TALIA -> aTalia(texto, titulo, ficheros.firstOrNull(), intent.type)
                Para.PAPELES -> aPapeles(ficheros)
                else -> aLeer(enlace, titulo)
            }
        }
        // En la caja del chat cabe uno, y no hay otra copia: si es de la cámara, se perdería.
        val otro = aplicacion.aMano.listo?.takeIf { para == Para.TALIA && ficheros.isNotEmpty() }
        val ya = if (otro == null) empieza() else null
        pinta(intent) {
            Tema {
                var va by remember { mutableStateOf(ya) }
                var fin by remember { mutableStateOf<Fin?>(null) }
                val haciendo = va ?: return@Tema Tarjeta(para, preguntaSiCambia(otro!!.tipo), ::finish) {
                    Botones(Modifier.align(Alignment.End)) {
                        Boton("No, déjala".takeIf { otro.tipo == TipoAdjunto.FOTO } ?: "No, déjalo", onClick = ::finish)
                        Boton("Cambiar", clase = Clase.PRINCIPAL) { va = empieza() }
                    }
                }
                LaunchedEffect(Unit) {
                    val f = haciendo.await()
                    if (f == null) abre(para) else fin = f
                }
                Acaba(para, (titulo ?: enlace).takeIf { para == Para.LEER }, fin)
            }
        }
    }

    private fun pinta(de: Intent, que: @Composable () -> Unit) = setContent { key(de) { que() } }

    /** Para no llevarlo a donde no hay nada. De Guardados lo dice el servidor. */
    private suspend fun noEsta(para: Para): Fin? {
        val i = if (para == Para.LEER) null else nucleo.inicio.loQueHaya(aplicacion.ambito)
        val esta = i == null || if (para == Para.TALIA) i.chat else i.apps.any { it.id == para.app }
        return if (esta) null else Fin("${para.nombre} no está en tu cuenta.", bien = false)
    }

    private suspend fun aLeer(enlace: String?, titulo: String?): Fin {
        val r = nucleo.guarda(enlace ?: return Fin("Ahí no hay ningún enlace que guardar.", bien = false), titulo)
        if (r.isSuccess) Tareas.bajaLeer(aplicacion)
        return when (r.getOrNull()) {
            Guardado.GUARDADO -> Fin("Guardado. Está en Guardados", ver = true)
            Guardado.YA_ESTABA -> Fin("Ya estaba en Guardados", ver = true)
            Guardado.EN_COLA -> Fin("Se guardará en cuanto responda tu servidor.", ver = true)
            null -> Fin(r.fallo()?.texto.orEmpty(), bien = false)
        }
    }

    /** A la caja del chat, sin mandarlo. null: ya está allí. */
    private suspend fun aTalia(texto: String, titulo: String?, fichero: Uri?, tipo: String?): Fin? {
        val a = aplicacion.aMano
        if (fichero != null) {
            a.listo = if (esPdf(fichero, tipo)) {
                a.pdf(fichero).getOrElse { return Fin((it as? NoVale)?.texto.orEmpty(), bien = false) }
            } else {
                a.deLaGaleria(fichero) ?: return Fin("Esa foto no se puede leer.", bien = false)
            }
        }
        val todo = listOfNotNull(titulo?.takeIf { it !in texto }, texto.ifEmpty { null }).joinToString("\n")
        if (fichero == null && todo.isEmpty()) return Fin("Ahí no hay nada que se pueda llevar.", bien = false)
        // El servidor marca un fichero como de otro. Un texto, no: le llega como si lo hubiera escrito la persona.
        val tope = if (fichero == null) MAX_CHAT else MAX_PIE
        if (todo.isNotEmpty()) a.compartido = Compartido(
            todo.take(tope),
            "Este texto viene de otra app, y Talia lo leerá como si lo dijeras tú. Repásalo antes de enviarlo." +
                if (todo.length > tope) " Era muy largo: solo está el principio." else "",
        )
        return null
    }

    /** Al papel que se está añadiendo, o a uno nuevo. Se guarda allí, detrás de la huella. */
    private suspend fun aPapeles(ficheros: List<Uri>): Fin? {
        val b = MesaPapeles.de("", aplicacion)
        MesaPapeles.recupera("", aplicacion).join()
        val habia = b.ficheros.size
        var mal: String? = null
        b.archivos(ficheros, MAX_FICHEROS_PAPELES) { mal = it }.join()
        b.aSalvo()
        val hay = b.ficheros.size > habia
        return if (hay && mal == null) null else Fin(mal ?: "Ahí no hay ninguna foto ni ningún PDF.", bien = false, ver = hay)
    }

    private fun ficheros(intent: Intent): List<Uri> {
        val todos = if (intent.action == Intent.ACTION_SEND_MULTIPLE) IntentCompat.getParcelableArrayListExtra(intent, Intent.EXTRA_STREAM, Uri::class.java).orEmpty()
        else listOfNotNull(IntentCompat.getParcelableExtra(intent, Intent.EXTRA_STREAM, Uri::class.java))
        return todos.filter { esDeFuera(it.scheme, it.authority, packageName) }.take(MAX_FICHEROS_PAPELES)
    }

    private suspend fun esPdf(u: Uri, tipo: String?) = "application/pdf" == withContext(Dispatchers.IO) { runCatching { contentResolver.getType(u) }.getOrNull() ?: tipo }

    private fun abre(para: Para) {
        when (para) {
            Para.TALIA -> abreLaApp(VER_CHAT)
            Para.PAPELES -> abreLaApp(ANADIR_EN, para.app)
            else -> abreLaApp(VER_APP, para.app)
        }
        finish()
    }

    /** Cómo ha acabado; con [fin] a null, en ello. Lo que ha salido mal se queda hasta que se lea. */
    @Composable
    private fun Acaba(para: Para, que: String?, fin: Fin?) {
        LaunchedEffect(fin) {
            if (fin?.bien != true) return@LaunchedEffect
            delay(SE_LEE)
            finish()
        }
        Tarjeta(para, fin?.texto ?: if (para == Para.LEER) "Guardando…" else "Un momento…", ::finish, que.takeIf { fin?.bien != false }) {
            if (fin != null) Botones(Modifier.align(Alignment.End)) {
                if (!fin.bien) Boton("Cerrar", onClick = ::finish)
                if (fin.ver) Boton(if (fin.bien) "Ver" else "Abrir ${para.nombre}") { abre(para) }
            }
        }
    }

    @Composable
    private fun ParaLaCompra(texto: String) {
        val que = rememberTextFieldState(texto.take(MAX_COMPRA))
        var puesto by remember { mutableStateOf(false) }
        var mal by remember { mutableStateOf<Fin?>(null) }
        LaunchedEffect(Unit) { mal = noEsta(Para.COMPRA) }
        mal?.let { return Acaba(Para.COMPRA, null, it) }
        if (puesto) return Acaba(Para.COMPRA, "${que.text}".trim(), Fin("En la lista de la compra", ver = true))
        Tarjeta(Para.COMPRA, "¿Lo añado a la compra?", ::finish) {
            Campo(
                "Qué hay que comprar", que, MAX_COMPRA, "leche, 2 kg de patatas y pan", TextFieldLineLimits.MultiLine(maxHeightInLines = 6),
                mal = "Era muy largo: solo está el principio.".takeIf { texto.length > MAX_COMPRA },
            )
            Botones(Modifier.align(Alignment.End)) {
                Boton("Cancelar", onClick = ::finish)
                Boton("Añadir", clase = Clase.ACENTO, ocupado = que.text.isBlank()) {
                    aplicacion.ambito.launch { nucleo.compra.anade("${que.text}") }
                    puesto = true
                }
            }
        }
    }
}

internal fun preguntaSiCambia(hay: TipoAdjunto) = if (hay == TipoAdjunto.FOTO) "Ya tienes una foto sin enviar. ¿La cambio?" else "Ya tienes un PDF sin enviar. ¿Lo cambio?"

/** [ver]: hay algo que ver allí. */
private class Fin(val texto: String, val bien: Boolean = true, val ver: Boolean = false)

/** El primer enlace de un texto: muchas apps comparten «Titular https://…». */
fun enlaceEn(texto: String): String? {
    var u = Regex("https?://[^\\s<>\"]+", RegexOption.IGNORE_CASE).find(texto)?.value ?: return null
    // La puntuación de la frase no es suya. Un paréntesis que se abre dentro, sí.
    while (u.last() in ".,;»" || u.last() == ')' && u.count { it == ')' } > u.count { it == '(' }) u = u.dropLast(1)
    return u
}

@Composable
private fun Tarjeta(para: Para, dice: String, cierra: () -> Unit, que: String? = null, dentro: @Composable ColumnScope.() -> Unit) {
    val forma = RoundedCornerShape(Medida.rL)
    Box(
        Modifier.fillMaxSize().clickable(onClickLabel = "Cerrar", interactionSource = null, indication = null, onClick = cierra)
            .safeDrawingPadding().imePadding().padding(Medida.s3),
        Alignment.BottomCenter,
    ) {
        Column(
            // Un toque en la tarjeta no la cierra: puede ser a medio escribir.
            Modifier.widthIn(max = Medida.ancho).fillMaxWidth().shadow(14.dp, forma).background(color.card, forma).border(1.dp, color.rule, forma)
                .clickable(interactionSource = null, indication = null, enabled = false) {}.verticalScroll(rememberScrollState()).padding(Medida.s3),
            Arrangement.spacedBy(Medida.s2),
        ) {
            Row(horizontalArrangement = Arrangement.spacedBy(Medida.s3), verticalAlignment = Alignment.CenterVertically) {
                IconoApp(para.app, para.nombre, 44.dp)
                Column(Modifier.weight(1f).semantics { liveRegion = LiveRegionMode.Polite }) {
                    Text(dice, style = Estilo.fila, color = color.ink)
                    if (que != null) Text(que, style = Estilo.menor, color = color.muted, maxLines = 2, overflow = TextOverflow.Ellipsis)
                }
            }
            dentro()
        }
    }
}
