package io.github.odps.homeserver.ui

import android.content.ClipData
import android.os.Build
import androidx.compose.animation.core.RepeatMode
import androidx.compose.animation.core.animateFloat
import androidx.compose.animation.core.infiniteRepeatable
import androidx.compose.animation.core.rememberInfiniteTransition
import androidx.compose.animation.core.tween
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.gestures.detectTapGestures
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.hapticfeedback.HapticFeedbackType
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.platform.ClipEntry
import androidx.compose.ui.platform.LocalClipboard
import androidx.compose.ui.platform.LocalHapticFeedback
import androidx.compose.ui.semantics.clearAndSetSemantics
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.onLongClick
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.LinkAnnotation
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.text.TextLinkStyles
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextDecoration
import androidx.compose.ui.text.withLink
import androidx.compose.ui.text.withStyle
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.em
import io.github.odps.homeserver.nucleo.AvisoChat
import io.github.odps.homeserver.nucleo.Bloque
import io.github.odps.homeserver.nucleo.Boton as BotonChat
import io.github.odps.homeserver.nucleo.Elemento
import io.github.odps.homeserver.nucleo.ErrorTurno
import io.github.odps.homeserver.nucleo.EstadoChat
import io.github.odps.homeserver.nucleo.EstadoPendiente
import io.github.odps.homeserver.nucleo.Fallo
import io.github.odps.homeserver.nucleo.Mensaje
import io.github.odps.homeserver.nucleo.Orden
import io.github.odps.homeserver.nucleo.Pendiente
import io.github.odps.homeserver.nucleo.Pregunta
import io.github.odps.homeserver.nucleo.TipoPendiente
import java.time.ZonedDateTime
import kotlinx.coroutines.launch

/** Un renglón de la conversación. [dicho]: lo que hay que leer en voz alta cuando llega; lo mío, no. */
class Fila(val clave: String, val tipo: String, val e: Elemento? = null, val p: Pendiente? = null, val espera: String? = null, val dicho: String? = null)

/**
 * La página y lo que aún no ha salido, de lo más viejo a lo más nuevo. Lo mío lleva la misma
 * clave antes y después de llegar al servidor: así no parpadea al pasar de un sitio a otro.
 */
fun filas(e: EstadoChat): List<Fila> {
    val r = ArrayList<Fila>()
    // Un día puede salir dos veces: se llama como lo que lleva debajo.
    var debajo = "pie"
    for (p in e.pendientes.asReversed()) r += Fila("c${p.id}".also { debajo = it }, "pendiente", p = p)
    for (x in e.elementos.asReversed()) {
        val haciendo = e.haciendo
        r += when {
            x.mensaje != null -> x.mensaje!!.let { m ->
                Fila(m.cliente?.let { "c$it" } ?: "m${m.id}", if (m.mio) "mio" else "suyo", x, dicho = if (m.mio) null else "Talia: ${seguido(m.texto)}")
            }
            x.pregunta != null -> x.pregunta!!.let { Fila("p${it.id}", "pregunta", x, dicho = "Talia pregunta: ${it.titulo}. ${it.texto}") }
            x.orden != null -> x.orden!!.let { Fila("o${it.seq}", "orden", x, dicho = seguido(it.texto)) }
            x.error != null -> x.error!!.let { Fila("e${it.turno}", "error", x, dicho = listOfNotNull(quePaso(it), queQuedo(it)).joinToString(" ")) }
            x.espera != null -> Fila(
                "t${x.espera}", "espera", x,
                espera = if (haciendo == null || haciendo.turno == x.espera) haciendo?.texto ?: "Pensando…" else "En cola…",
            )
            x.dia != null -> Fila("d$debajo", "raya", x)
            x.raya != null -> Fila("r$debajo", "raya", x)
            else -> continue // de un servidor más nuevo
        }
        if (x.dia == null && x.raya == null) debajo = r.last().clave
    }
    return r.distinctBy { it.clave }.asReversed()
}

fun seguido(texto: List<Bloque>) = texto.joinToString("\n") { b -> (if (b.b == "li") "• " else "") + b.t.joinToString("") { it.v } }

/** Qué ha pasado con un turno que no ha acabado. Pararlo no es que haya salido mal. Como en la web (chat.html). */
fun quePaso(x: ErrorTurno) = if (x.codigo == "cancelado" || x.mensaje.startsWith("No he podido")) x.mensaje else "No he podido terminar. ${x.mensaje}".trim()

/** Lo que no hay que volver a pedir. */
fun queQuedo(x: ErrorTurno) = if (x.hecho.isEmpty()) null else "Esto sí quedó hecho: ${x.hecho.joinToString("; ")}."

/** Un renglón de una pregunta: «Empieza: martes 12, 17:00». [nombre] null: no lleva. */
data class Renglon(val nombre: String?, val valor: String)

private val nombreDeDato = Regex("""([^«»:]{1,40}): (.+)""", RegexOption.DOT_MATCHES_ALL)

/**
 * El texto de una pregunta (freno.go, frases.go) en sus renglones: una lista por cosa que se va a hacer. Lo que ha
 * escrito alguien va siempre entre «», y ahí dentro no se corta: si no, un título podría hacerse pasar por otro dato.
 * Si no cuadra, tal cual: que se lea todo.
 */
fun renglones(texto: String): List<List<Renglon>> {
    val cosas = arrayListOf(arrayListOf<String>())
    val numeradas = texto.startsWith("1) ")
    var i = if (numeradas) 3 else 0
    var desde = i
    var dentro = false
    fun corta(sigue: Int) {
        cosas.last() += texto.substring(desde, i)
        i = sigue
        desde = i
    }
    while (i < texto.length) {
        val otra = " ${cosas.size + 1}) "
        when {
            texto[i] == '«' -> if (dentro) return tal(texto) else dentro = true
            texto[i] == '»' -> if (dentro) dentro = false else return tal(texto)
            dentro -> {}
            texto.startsWith(" · ", i) -> {
                corta(i + 3)
                continue
            }
            numeradas && texto.startsWith(otra, i) -> {
                corta(i + otra.length)
                cosas += arrayListOf<String>()
                continue
            }
        }
        i++
    }
    if (dentro) return tal(texto)
    corta(i)
    return cosas.map { suyos -> suyos.map { d -> nombreDeDato.matchEntire(d)?.destructured?.let { (n, v) -> Renglon(n, v) } ?: Renglon(null, d) } }
}

private fun tal(texto: String) = listOf(listOf(Renglon(null, texto)))

/** La orden de borrar la conversación: aquí no se manda, se confirma. Se lee como en el servidor (parteOrden, hilo.go). */
fun pideBorrar(texto: String) = texto.trim().substringBefore(' ').lowercase() == "/borrar"

/** Cuándo sale lo que está en cola: si es el servidor el que no contesta, que nadie mire su wifi. */
fun cuandoSale(fallo: Fallo?) = when (fallo) {
    Fallo.SinRed -> "Saldrá en cuanto haya conexión"
    Fallo.ServidorCaido -> "Saldrá en cuanto tu servidor responda"
    else -> "En cola"
}

@Composable
fun UnaFila(f: Fila, ahora: ZonedDateTime, fallo: Fallo?, opciones: Boolean, cambiados: MutableMap<String, AvisoChat>, manos: Manos) {
    val x = f.e
    when {
        f.p != null -> UnPendiente(f.p, fallo, manos)
        x == null -> {}
        x.mensaje != null -> UnMensaje(x.mensaje!!, f.clave, ahora, opciones, cambiados, manos)
        x.pregunta != null -> UnaPregunta(x.pregunta!!, ahora, manos)
        x.orden != null -> UnaOrden(x.orden!!, f.clave, cambiados, manos)
        x.error != null -> UnError(x.error!!, manos)
        x.espera != null -> Pensando(f.espera.orEmpty()) { manos.para(x.espera!!) }
        x.dia != null -> Raya(x.dia!!.mayuscula(), color.muted)
        x.raya != null -> Raya(x.raya!!, aspecto.accent)
    }
}

@Composable
private fun Raya(texto: String, tinta: Color) {
    Row(Modifier.fillMaxWidth().padding(vertical = Medida.s2), Arrangement.spacedBy(Medida.s2), Alignment.CenterVertically) {
        Linea(Modifier.weight(1f), color.rule)
        Text(texto, Modifier.semantics { heading() }, style = Estilo.menor, color = tinta, textAlign = TextAlign.Center)
        Linea(Modifier.weight(1f), color.rule)
    }
}

/** Lo que ocupa como mucho lo que no es un mensaje de Talia: lo mío deja sitio al otro lado. */
@Composable
private fun Lado(mio: Boolean, dentro: @Composable () -> Unit) {
    BoxWithConstraints(Modifier.fillMaxWidth(), if (mio) Alignment.TopEnd else Alignment.TopStart) {
        Column(
            Modifier.widthIn(max = (maxWidth * if (mio) .86f else .94f).coerceAtMost(540.dp)),
            Arrangement.spacedBy(4.dp), if (mio) Alignment.End else Alignment.Start,
        ) { dentro() }
    }
}

/** Mantener pulsado copia. */
@Composable
private fun Modifier.copiable(texto: String): Modifier {
    val sitio = LocalClipboard.current
    val voz = LocalVoz.current
    val ambito = rememberCoroutineScope()
    val vibra = LocalHapticFeedback.current
    fun copia() {
        vibra.performHapticFeedback(HapticFeedbackType.LongPress)
        ambito.launch {
            sitio.setClipEntry(ClipEntry(ClipData.newPlainText("Talia", texto)))
            if (Build.VERSION.SDK_INT < Build.VERSION_CODES.TIRAMISU) voz.di("Copiado.") // desde ahí lo dice Android
        }
    }
    return pointerInput(texto) { detectTapGestures(onLongPress = { copia() }) }.semantics {
        onLongClick("Copiar") {
            copia()
            true
        }
    }
}

@Composable
private fun Burbuja(copia: String, modifier: Modifier = Modifier, mal: Boolean = false, dentro: @Composable () -> Unit) {
    val r = Medida.rL
    val forma = RoundedCornerShape(r, r, 5.dp, r)
    val c = color
    Column(
        modifier.clip(forma).background(if (mal) c.dangerSoft else aspecto.accentSoft)
            .border(1.dp, if (mal) c.danger.copy(alpha = .5f) else Color.Transparent, forma)
            .copiable(copia).padding(horizontal = 15.dp, vertical = 10.dp),
        Arrangement.spacedBy(2.dp),
    ) { dentro() }
}

// La voz de Talia: de leer, y no de tocar.
private val VozTalia = Estilo.lectura.copy(lineHeight = 1.55.em)

@Composable
private fun UnMensaje(m: Mensaje, clave: String, ahora: ZonedDateTime, opciones: Boolean, cambiados: MutableMap<String, AvisoChat>, manos: Manos) {
    val copia = listOfNotNull(m.etiqueta, seguido(m.texto).ifEmpty { null }).joinToString("\n")
    val dice = @Composable { estilo: TextStyle ->
        m.etiqueta?.let { Text(it, style = Estilo.cuerpo.copy(fontWeight = FontWeight.SemiBold), color = color.ink2) }
        Bloques(m.texto, manos.abre, estilo)
    }
    val debajo = @Composable {
        Text(
            horaDe(m.cuando, ahora.zone) + if (m.mio && m.deTelegram) " · Telegram" else "",
            Modifier.padding(horizontal = if (m.mio) 5.dp else 0.dp), style = Estilo.menor.copy(fontSize = Letra.label), color = color.muted,
        )
        m.avisos.forEachIndexed { i, a -> UnAvisoChat(a, "$clave/$i", cambiados, manos) }
        if (opciones && m.opciones.isNotEmpty()) {
            Botones { m.opciones.forEach { o -> Boton(o.texto) { manos.elige(m.id, o.n) } } }
        }
    }
    if (m.mio) return Lado(mio = true) {
        Burbuja(copia, Modifier.semantics(mergeDescendants = true) {}) { dice(Estilo.texto) }
        debajo()
    }
    // Lo suyo, sin globo y a todo el ancho: el icono al margen dice de quién es. Con la letra grande, encima.
    val margen = 24.dp + 12.dp
    val icono = @Composable { IconoApp("asistente", "Talia", 24.dp, Modifier.semantics { contentDescription = "Talia" }) }
    Column(Modifier.fillMaxWidth(), Arrangement.spacedBy(6.dp)) {
        val suyo = Modifier.fillMaxWidth().copiable(copia).semantics(mergeDescendants = true) {}
        if (letraGrande) Column(suyo, Arrangement.spacedBy(6.dp)) {
            icono()
            dice(VozTalia)
        } else Row(suyo, Arrangement.spacedBy(12.dp)) {
            icono()
            Column(Modifier.weight(1f)) { dice(VozTalia) }
        }
        Column(Modifier.padding(start = if (letraGrande) 0.dp else margen), Arrangement.spacedBy(6.dp)) { debajo() }
    }
}

/** Lo que dice el programa, que no es Talia: sin burbuja y con sus botones. */
@Composable
private fun UnAvisoChat(aviso: AvisoChat, sitio: String, cambiados: MutableMap<String, AvisoChat>, manos: Manos) {
    val a = cambiados[sitio] ?: aviso
    Column(
        Modifier.background(color.ruleSoft, RoundedCornerShape(Medida.r)).copiable(seguido(a.texto)).padding(horizontal = 15.dp, vertical = 11.dp),
        Arrangement.spacedBy(Medida.s1),
    ) {
        Bloques(a.texto, manos.abre, Estilo.cuerpo, color.ink2)
        if (a.botones.isNotEmpty()) Pulsables(a.botones) { b -> manos.pulsa(b.dato)?.let { cambiados[sitio] = it } }
    }
}

@Composable
private fun Pulsables(botones: List<BotonChat>, pulsa: suspend (BotonChat) -> Unit) {
    val ambito = rememberCoroutineScope()
    var ocupado by remember { mutableStateOf(false) }
    Botones {
        botones.forEach { b ->
            Boton(b.texto, ocupado = ocupado) {
                ocupado = true
                ambito.launch {
                    try {
                        pulsa(b)
                    } finally {
                        ocupado = false
                    }
                }
            }
        }
    }
}

@Composable
private fun UnaOrden(o: Orden, clave: String, cambiados: MutableMap<String, AvisoChat>, manos: Manos) {
    Column(verticalArrangement = Arrangement.spacedBy(Medida.s2)) {
        o.pide?.let { Lado(mio = true) { Burbuja(it) { Text(it, style = Estilo.texto, color = color.ink) } } }
        Lado(mio = false) { UnAvisoChat(AvisoChat(o.texto, o.botones), clave, cambiados, manos) }
    }
}

@Composable
private fun UnaPregunta(p: Pregunta, ahora: ZonedDateTime, manos: Manos) {
    val forma = RoundedCornerShape(Medida.r)
    val pendiente = p.sinContestar(ahora.toInstant())
    val ambito = rememberCoroutineScope()
    var ocupado by remember(p.estado) { mutableStateOf(false) }
    fun di(si: Boolean) {
        ocupado = true
        ambito.launch {
            try {
                manos.contesta(p.id, si)
            } finally {
                ocupado = false
            }
        }
    }
    Lado(mio = false) {
        Column(
            Modifier.fillMaxWidth().background(color.card, forma)
                .border(if (pendiente) 1.5.dp else 1.dp, if (!pendiente) color.rule else if (p.borra) color.danger.copy(alpha = .6f) else aspecto.accent, forma)
                .padding(horizontal = 15.dp, vertical = 13.dp),
            Arrangement.spacedBy(4.dp),
        ) {
            Text(p.titulo, style = Estilo.fila.copy(fontWeight = FontWeight.Bold), color = if (pendiente) color.ink else color.ink2)
            if (pendiente) {
                Renglones(p.texto)
                p.porque?.let { Text(it, style = Estilo.menor, color = color.muted) }
                // «No» delante, y cada uno su mitad: se contestan con el pulgar y sin mirar mucho.
                val no = @Composable { m: Modifier -> Boton("No", m, ocupado = ocupado) { di(false) } }
                val si = @Composable { m: Modifier ->
                    Boton(if (p.borra) "Borrar" else "Confirmar", m, if (p.borra) Clase.PELIGRO else Clase.PRINCIPAL, ocupado) { di(true) }
                }
                if (letraGrande) Column(Modifier.padding(top = Medida.s2), Arrangement.spacedBy(12.dp)) {
                    no(Modifier.fillMaxWidth())
                    si(Modifier.fillMaxWidth())
                } else Row(Modifier.padding(top = Medida.s2), Arrangement.spacedBy(12.dp)) {
                    no(Modifier.weight(1f))
                    si(Modifier.weight(1f))
                }
            } else {
                Text(p.fin ?: if (p.estado in setOf("pendiente", "caducada")) "Ha caducado sin contestar." else "Ya está contestado.", style = Estilo.cuerpo, color = color.ink2)
            }
        }
    }
}

/** Lo que se va a hacer, un dato por renglón. */
@Composable
private fun Renglones(texto: String) {
    val cosas = remember(texto) { renglones(texto) }
    val tenue = color.ink2
    Column(Modifier.padding(vertical = 4.dp), Arrangement.spacedBy(if (cosas.size > 1 && cosas.any { it.size > 1 }) 12.dp else 6.dp)) {
        cosas.forEachIndexed { i, datos ->
            Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                if (cosas.size > 1) Text("${i + 1}.", style = Estilo.texto, color = color.muted)
                Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
                    datos.forEach { d ->
                        Text(
                            buildAnnotatedString {
                                if (d.nombre != null) withStyle(SpanStyle(tenue)) { append("${d.nombre}: ") }
                                append(d.valor)
                            },
                            style = Estilo.texto, color = color.ink,
                        )
                    }
                }
            }
        }
    }
}

@Composable
private fun UnError(x: ErrorTurno, manos: Manos) {
    Lado(mio = false) {
        Column(
            // Pararlo no es que haya salido mal.
            Modifier.background(if (x.codigo == "cancelado") color.ruleSoft else color.dangerSoft, RoundedCornerShape(Medida.r)).padding(horizontal = 15.dp, vertical = 11.dp),
            Arrangement.spacedBy(Medida.s1),
        ) {
            Text(quePaso(x), style = Estilo.cuerpo, color = color.ink)
            val hecho = queQuedo(x)
            hecho?.let { Text(it, style = Estilo.cuerpo.copy(fontWeight = FontWeight.SemiBold), color = color.ink) }
            if (x.reintentable) Botones { Boton(if (hecho != null) "Seguir desde ahí" else "Repetir todo") { manos.reintenta(x.turno) } }
        }
    }
}

@Composable
private fun Pensando(texto: String, para: () -> Unit) {
    // Con la letra muy grande, «Parar» no puede quitarle el sitio a lo que está haciendo.
    val frase = @Composable { m: Modifier ->
        Row(m, Arrangement.spacedBy(10.dp), Alignment.CenterVertically) {
            Puntos()
            Text(texto, style = Estilo.cuerpo, color = color.ink2)
        }
    }
    if (letraGrande) {
        Column(verticalArrangement = Arrangement.spacedBy(Medida.s2)) {
            frase(Modifier)
            Boton("Parar", onClick = para)
        }
    } else {
        Row(Modifier.fillMaxWidth().padding(start = 5.dp), Arrangement.spacedBy(Medida.s3), Alignment.CenterVertically) {
            frase(Modifier.weight(1f, fill = false))
            Boton("Parar", onClick = para)
        }
    }
}

/** Tres puntos que laten. Con «quitar animaciones», quietos. */
@Composable
private fun Puntos() {
    val pasa = rememberInfiniteTransition(label = "puntos")
    Row(Modifier.clearAndSetSemantics {}, Arrangement.spacedBy(4.dp)) {
        repeat(3) { i ->
            val luz by pasa.animateFloat(
                .3f, 1f, infiniteRepeatable(tween(520, delayMillis = i * 140, easing = Suave), RepeatMode.Reverse), label = "punto",
            )
            Box(Modifier.size(6.dp).graphicsLayer { alpha = luz }.background(aspecto.accent, CircleShape))
        }
    }
}

@Composable
private fun UnPendiente(p: Pendiente, fallo: Fallo?, manos: Manos) {
    val mal = p.estado == EstadoPendiente.RECHAZADO
    val que = when (p.tipo) {
        TipoPendiente.TEXTO -> null
        TipoPendiente.FOTO -> "Foto"
        TipoPendiente.PDF -> listOfNotNull("PDF", p.nombre).joinToString(": ")
        TipoPendiente.VOZ -> "Nota de voz"
        TipoPendiente.UBICACION -> "Mi ubicación"
    }
    Lado(mio = true) {
        Burbuja(listOfNotNull(que, p.texto.ifEmpty { null }).joinToString("\n"), Modifier.graphicsLayer { alpha = if (mal) 1f else .65f }, mal) {
            que?.let { Text(it, style = Estilo.cuerpo.copy(fontWeight = FontWeight.SemiBold), color = color.ink2) }
            if (p.texto.isNotEmpty()) Text(p.texto, style = Estilo.texto, color = color.ink)
        }
        Text(
            when {
                mal -> p.motivo ?: "No se ha podido mandar."
                p.estado == EstadoPendiente.SUBIENDO -> "Enviando…"
                else -> cuandoSale(fallo)
            },
            Modifier.padding(horizontal = 5.dp), style = Estilo.menor.copy(fontSize = if (mal) Letra.small else Letra.label), color = if (mal) color.danger else color.muted,
            textAlign = TextAlign.End,
        )
        if (mal) {
            Botones {
                Boton("Descartar") { manos.descarta(p.id) }
                Boton("Mandar otra vez") { manos.reenvia(p.id) }
            }
        }
    }
}

/** Párrafos y listas, con sus negritas y sus enlaces. */
@Composable
private fun Bloques(texto: List<Bloque>, abre: (String) -> Unit, estilo: TextStyle = Estilo.texto, tinta: Color = color.ink) {
    val enlace = TextLinkStyles(SpanStyle(aspecto.accent, fontWeight = FontWeight.SemiBold, textDecoration = TextDecoration.Underline))
    Column {
        texto.forEachIndexed { i, b ->
            val lista = b.b == "li"
            val aire = if (i == 0) 0.dp else if (lista && texto[i - 1].b == "li") 3.dp else 9.dp
            val linea = trozos(b, enlace, abre)
            if (lista) {
                Row(Modifier.padding(top = aire), Arrangement.spacedBy(9.dp)) {
                    Punto(aspecto.accent, 5.dp, estilo)
                    Text(linea, style = estilo, color = tinta)
                }
            } else {
                Text(linea, Modifier.padding(top = aire), style = estilo, color = tinta)
            }
        }
    }
}

private fun trozos(b: Bloque, enlace: TextLinkStyles, abre: (String) -> Unit): AnnotatedString = buildAnnotatedString {
    b.t.forEach { t ->
        val peso = if (t.n) SpanStyle(fontWeight = FontWeight.Bold) else SpanStyle()
        val u = t.u
        if (u == null) withStyle(peso) { append(t.v) }
        else withLink(LinkAnnotation.Clickable(u, enlace) { abre(u) }) { withStyle(peso) { append(t.v) } }
    }
}
