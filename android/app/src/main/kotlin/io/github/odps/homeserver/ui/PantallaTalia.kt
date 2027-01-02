package io.github.odps.homeserver.ui

import android.net.ConnectivityManager
import android.net.Network
import androidx.activity.compose.LocalActivity
import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.slideInVertically
import androidx.compose.animation.slideOutVertically
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.statusBarsPadding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyListState
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.input.setTextAndPlaceCursorAtEnd
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.Icon
import androidx.compose.material3.ModalBottomSheet
import androidx.compose.material3.SnackbarHostState
import androidx.compose.material3.Text
import androidx.compose.material3.rememberModalBottomSheetState
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.SideEffect
import androidx.compose.runtime.derivedStateOf
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateMapOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.runtime.snapshotFlow
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.shadow
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.semantics.LiveRegionMode
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.liveRegion
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.unit.dp
import androidx.core.content.getSystemService
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.compose.LocalLifecycleOwner
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import androidx.lifecycle.repeatOnLifecycle
import io.github.odps.homeserver.Tareas
import io.github.odps.homeserver.aplicacion
import io.github.odps.homeserver.nucleo.Adjunto
import io.github.odps.homeserver.nucleo.AvisoChat
import io.github.odps.homeserver.nucleo.EstadoChat
import io.github.odps.homeserver.nucleo.EstadoPendiente
import io.github.odps.homeserver.nucleo.Homeserver
import io.github.odps.homeserver.nucleo.fallo
import java.time.Instant
import java.time.ZonedDateTime
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch

/** La conversación con Talia: la misma que en la web y en Telegram. [aqui]: como en [PantallaAvisos]. */
@Composable
fun PantallaTalia(nucleo: Homeserver, aqui: (String) -> Boolean) {
    val app = LocalContext.current.aplicacion
    val chat = nucleo.chat
    val e by chat.estado.collectAsStateWithLifecycle()
    val pantalla = LocalActivity.current
    val quien = LocalLifecycleOwner.current
    LaunchedEffect(chat, quien) {
        quien.repeatOnLifecycle(Lifecycle.State.STARTED) {
            app.aMano.aLaVista = true
            Tareas.yaEnElChat(app)
            app.notificaciones.quitaChat()
            val redes = app.getSystemService<ConnectivityManager>()
            val vuelve = object : ConnectivityManager.NetworkCallback() {
                override fun onAvailable(network: Network) = chat.hayRed()
            }
            redes?.registerDefaultNetworkCallback(vuelve)
            try {
                app.aMano.caduca()
                chat.sigue()
            } finally {
                redes?.unregisterNetworkCallback(vuelve)
                if (pantalla?.isChangingConfigurations != true) {
                    app.aMano.aLaVista = false
                    app.aMano.grabadora.para()
                    if (chat.estado.value.enMarcha) Tareas.contesta(app) else Tareas.yaEnElChat(app)
                }
            }
        }
    }

    val barra = remember { SnackbarHostState() }
    val ambito = rememberCoroutineScope()
    val voz = remember { Voz(barra, ambito) }
    CompositionLocalProvider(LocalVoz provides voz) {
        val web = web(nucleo)
        // En el ámbito de la app: lo que se ha pulsado se hace aunque se cierre la pantalla.
        suspend fun encola(que: suspend () -> Result<Unit>): Boolean {
            val r = que()
            r.fallo()?.let { voz.di(it.texto) }
            if (r.isSuccess) Tareas.contesta(app, app.aMano.aLaVista)
            return r.isSuccess
        }
        fun haz(que: suspend () -> Result<Unit>) {
            app.ambito.launch { encola(que) }
        }
        Conversacion(
            e,
            Manos(
                lote = { chat.lote(it).isSuccess },
                escribe = { t -> encola { chat.escribe(t) } },
                manda = { a -> encola { chat.manda(a) } },
                ubicacion = { la, lo -> encola { chat.ubicacion(la, lo) } },
                elige = { m, n -> haz { chat.elige(m, n) } },
                para = { haz { chat.para(it) } },
                reintenta = { haz { chat.reintenta(it) } },
                contesta = { id, si -> chat.contesta(id, si).fallo()?.let { voz.di(it.texto) } },
                pulsa = { dato -> chat.pulsa(dato).also { r -> r.fallo()?.let { voz.di(it.texto) } }.getOrNull() },
                reenvia = { haz { chat.reenvia(it) } },
                descarta = { app.ambito.launch { chat.descarta(it) } },
                empieza = { borra ->
                    app.ambito.launch {
                        val no = chat.empieza(borra).fallo()
                        if (no != null) voz.di(no.texto)
                        else if (borra) {
                            app.notificaciones.quitaChat()
                            voz.di("Conversación borrada.")
                        }
                    }
                },
                prueba = chat::hayRed,
                abre = { u -> if (!u.startsWith("/")) web.fuera(u) else if (!aqui(u)) web.abre(ruta = u) },
            ),
            barra,
        )
    }
}

/** Lo que se puede hacer en la conversación. */
class Manos(
    val lote: suspend (Long) -> Boolean,
    val escribe: suspend (String) -> Boolean,
    val manda: suspend (Adjunto) -> Boolean,
    val ubicacion: suspend (Double, Double) -> Boolean,
    val elige: (Long, Int) -> Unit,
    val para: (Long) -> Unit,
    val reintenta: (Long) -> Unit,
    val contesta: suspend (String, Boolean) -> Unit,
    val pulsa: suspend (String) -> AvisoChat?,
    val reenvia: (String) -> Unit,
    val descarta: (String) -> Unit,
    val empieza: (borra: Boolean) -> Unit,
    val prueba: () -> Unit,
    val abre: (String) -> Unit,
)

@Composable
fun Conversacion(e: EstadoChat, manos: Manos, barra: SnackbarHostState) {
    val aMano = LocalContext.current.aplicacion.aMano
    val pantalla = LocalActivity.current
    val ahora = ahora()
    val ambito = rememberCoroutineScope()
    val filas = remember(e.elementos, e.pendientes, e.haciendo) { filas(e) }
    val texto = aMano.texto
    val foco = remember { FocusRequester() }
    val app = LocalContext.current.aplicacion

    // Lo compartido desde otra app va detrás de lo que se estuviera escribiendo, y no sale hasta que se envía.
    var ojo by rememberSaveable { mutableStateOf<String?>(null) }
    LaunchedEffect(Unit) {
        aMano.recupera()
        snapshotFlow { texto.text.isBlank() }.collect { if (it) ojo = null }
    }
    val compartido = aMano.compartido
    LaunchedEffect(compartido) {
        if (compartido == null) return@LaunchedEffect
        aMano.recupera()
        val habia = texto.text.trimEnd()
        texto.setTextAndPlaceCursorAtEnd(if (habia.isEmpty()) compartido.texto else "$habia\n${compartido.texto}")
        ojo = compartido.ojo
        aMano.compartido = null
    }

    // Al revés: el pie es lo último, y lo que se añade arriba no mueve lo que se lee.
    val lista = rememberLazyListState()
    LaunchedEffect(Unit) {
        if (aMano.haSalido) lista.scrollToItem(0)
        aMano.haSalido = false
    }
    DisposableEffect(Unit) {
        onDispose {
            aMano.haSalido = pantalla?.isChangingConfigurations != true
            if (aMano.haSalido) aMano.vaciar = false
        }
    }
    val ultima = filas.lastOrNull()?.clave
    var habia by remember { mutableStateOf(ultima) }
    var alPie by remember { mutableStateOf(false) } // acaba de mandar algo
    SideEffect {
        if (ultima == habia) return@SideEffect
        habia = ultima
        if (alPie || !lista.canScrollBackward) lista.requestScrollToItem(0)
        alPie = false
    }
    var preguntando by remember { mutableStateOf(false) }
    fun baja() {
        ambito.launch { if (lista.firstVisibleItemIndex > 12) lista.scrollToItem(0) else lista.animateScrollToItem(0) }
    }

    val voz = LocalVoz.current
    // Lo guardado puede ser de esta mañana, y haberse hablado después por otro sitio.
    val desde = remember { Instant.now() }
    val nada = e.de?.isAfter(desde) == true && !e.cargando && e.fallo == null && e.elementos.isEmpty()
    LaunchedEffect(aMano.vaciar, nada) {
        if (!aMano.vaciar || !nada) return@LaunchedEffect
        aMano.vaciar = false
        voz.di("Aquí no hay nada que borrar.")
    }
    if (aMano.vaciar && e.elementos.isNotEmpty()) ChatNuevo({ aMano.vaciar = false }, manos.empieza)

    Column(Modifier.fillMaxSize().imePadding()) {
        Cabecera(e, ahora) { aMano.vaciar = true }
        Box(Modifier.weight(1f)) {
            when {
                filas.isNotEmpty() -> Hilo(filas, e, ahora, lista, manos)
                e.de == null && e.fallo != null && !e.cargando -> Desplazable {
                    Vacio("No se ha podido abrir", texto = e.fallo!!.texto, boton = "Probar otra vez", onClick = manos.prueba)
                }
                e.de == null -> Desplazable { Esperando() }
                else -> Desplazable {
                    Bienvenido { ejemplo ->
                        if (preguntando) return@Bienvenido
                        preguntando = true
                        app.ambito.launch {
                            try {
                                if (manos.escribe(ejemplo)) baja()
                            } finally {
                                preguntando = false
                            }
                        }
                    }
                }
            }
            if (e.de != null) Anuncio(filas)
            LoUltimo(lista, Modifier.align(Alignment.BottomCenter), ::baja)
            LoQueDice(barra, Modifier.align(Alignment.BottomCenter))
        }
        ojo?.let { Nota(it, Modifier.padding(horizontal = Medida.s3, vertical = Medida.s1)) }
        Redactor(
            texto, foco, aMano,
            escribe = {
                if (pideBorrar(it)) {
                    aMano.vaciar = true
                    true
                } else {
                    alPie = true
                    manos.escribe(it).also { si -> if (si) baja() }
                }
            },
            manda = {
                alPie = true
                manos.manda(it).also { si -> if (si) baja() }
            },
            ubicacion = { la, lo ->
                alPie = true
                if (manos.ubicacion(la, lo)) baja()
            },
        )
    }
}

@Composable
private fun Desplazable(dentro: @Composable () -> Unit) =
    Column(Modifier.fillMaxSize().verticalScroll(rememberScrollState()).padding(horizontal = Medida.s3)) { dentro() }

/** Quién es y, si lo que se ve no es de ahora, por qué. */
@Composable
private fun Cabecera(e: EstadoChat, ahora: ZonedDateTime, chatNuevo: () -> Unit) {
    val bajo = bajo
    if (bajo && e.fallo == null && e.falta == null) return // tumbado y con el teclado, el sitio es para leer
    Column {
        if (!bajo || e.fallo != null) Row(
            // Con sitio para la línea de debajo: que vaya y venga la red no mueve la conversación.
            Modifier.fillMaxWidth().heightIn(min = if (bajo) 0.dp else 64.dp).padding(horizontal = Medida.s3, vertical = if (bajo) 4.dp else 8.dp),
            Arrangement.spacedBy(12.dp), Alignment.CenterVertically,
        ) {
            if (!bajo) IconoApp("asistente", "Talia", 36.dp)
            Column(Modifier.weight(1f)) {
                if (!bajo) Text("Talia", Modifier.semantics { heading() }, style = Estilo.seccion, color = color.ink)
                val fallo = e.fallo
                if (fallo != null && e.de != null) {
                    Text(
                        "${fallo.texto.substringBefore(". ").trimEnd('.')}. ${deCuando(e.de!!, ahora)}.",
                        Modifier.semantics { liveRegion = LiveRegionMode.Polite }, style = Estilo.menor, color = color.warn,
                    )
                }
            }
            if (e.vaciando) Text("Un momento…", style = Estilo.menor, color = color.muted)
            else if (!bajo && e.elementos.isNotEmpty()) BotonIcono(Iconos.chatNuevo, "Chat nuevo", onClick = chatNuevo)
        }
        Linea()
        e.falta?.let { Nota(it, Modifier.padding(horizontal = Medida.s3, vertical = Medida.s2)) }
    }
}

/** Qué se hace con lo hablado. Todo se desplaza junto: con la letra grande o el móvil tumbado no cabe de una vez. */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
private fun ChatNuevo(cierra: () -> Unit, empieza: (borra: Boolean) -> Unit) {
    val hoja = rememberModalBottomSheetState(skipPartiallyExpanded = true)
    val ambito = rememberCoroutineScope()
    var ya by remember { mutableStateOf(false) }
    // Al acabar de irse: si se vaciara antes, la hoja desaparecería de golpe.
    fun sal(que: () -> Unit) {
        if (ya) return
        ya = true
        ambito.launch { hoja.hide() }.invokeOnCompletion {
            cierra()
            que()
        }
    }
    ModalBottomSheet(cierra, Modifier.statusBarsPadding(), hoja, containerColor = color.card, contentColor = color.ink) {
        Column(Modifier.imePadding().verticalScroll(rememberScrollState()).padding(horizontal = Medida.s3).padding(bottom = Medida.s3), Arrangement.spacedBy(Medida.s2)) {
            Text("¿Empezar un chat nuevo?", Modifier.semantics { heading() }, style = Estilo.seccion, color = color.ink)
            Text(
                "Borrar la conversación la quita de aquí y de la web, y no se puede deshacer. Lo que Talia recuerda de ti y tus notas se quedan. " +
                    "Si usas Telegram, allí siguen los mensajes.",
                style = Estilo.cuerpo, color = color.ink2,
            )
            Text("Sin borrar, lo de antes se sigue viendo, pero Talia ya no lo tiene en cuenta.", Modifier.padding(bottom = Medida.s1), style = Estilo.cuerpo, color = color.ink2)
            Boton("Borrar y empezar", Modifier.fillMaxWidth(), Clase.PELIGRO) { sal { empieza(true) } }
            Boton("Empezar sin borrar", Modifier.fillMaxWidth()) { sal { empieza(false) } }
            Boton("Cancelar", Modifier.fillMaxWidth()) { sal {} }
        }
    }
}

@Composable
private fun Hilo(filas: List<Fila>, e: EstadoChat, ahora: ZonedDateTime, lista: LazyListState, manos: Manos) {
    // Lo que han contestado los botones de un aviso, en su sitio. Solo mientras se mira.
    val cambiados = remember { mutableStateMapOf<String, AvisoChat>() }
    val espera = e.pendientes.any { it.estado != EstadoPendiente.RECHAZADO }
    LazyColumn(
        Modifier.fillMaxSize(), lista, reverseLayout = true,
        contentPadding = PaddingValues(horizontal = Medida.s3, vertical = Medida.s3),
        verticalArrangement = Arrangement.spacedBy(12.dp, Alignment.Bottom),
    ) {
        items(filas.asReversed(), { it.clave }, { it.tipo }) { f ->
            Box(Modifier.animateItem(fadeInSpec = corto(), placementSpec = corto(220), fadeOutSpec = corto(120))) {
                UnaFila(f, ahora, e.fallo, !espera, cambiados, manos)
            }
        }
        e.antes?.let { antes ->
            item("antes") { LoAnterior(antes, manos) }
        }
    }
}

/** Pide lo de antes en cuanto se llega arriba. */
@Composable
private fun LoAnterior(antes: Long, manos: Manos) {
    var intento by remember(antes) { mutableStateOf(1) }
    var mal by remember(antes) { mutableStateOf(false) }
    LaunchedEffect(antes, intento) {
        mal = false
        mal = !manos.lote(antes)
    }
    Box(Modifier.fillMaxWidth().padding(vertical = Medida.s2), Alignment.Center) {
        if (mal) Boton("Ver lo anterior") { intento++ } else Text("Un momento…", style = Estilo.menor, color = color.muted)
    }
}

@Composable
private fun LoUltimo(lista: LazyListState, modifier: Modifier, baja: () -> Unit) {
    val lejos by remember { derivedStateOf { lista.firstVisibleItemIndex > 0 || lista.firstVisibleItemScrollOffset > 240 } }
    AnimatedVisibility(
        lejos, modifier.padding(bottom = Medida.s2),
        enter = fadeIn(corto()) + slideInVertically(corto()) { it / 2 }, exit = fadeOut(corto(120)) + slideOutVertically(corto(120)) { it / 2 },
    ) {
        Row(
            Modifier.padding(4.dp).shadow(4.dp, CircleShape).clip(CircleShape).background(color.card).border(1.dp, color.rule, CircleShape)
                .clickable(role = Role.Button, onClick = baja).padding(horizontal = 18.dp, vertical = 13.dp),
            Arrangement.spacedBy(6.dp), Alignment.CenterVertically,
        ) {
            Text("Lo último", style = Estilo.boton, color = color.ink)
            Icon(Iconos.baja, null, Modifier.size(17.dp * crece), color.ink)
        }
    }
}

/** Lo que llega mientras se mira, para TalkBack: una vez, y sin repetir la página. */
@Composable
private fun Anuncio(filas: List<Fila>) {
    val ultimo = filas.lastOrNull { it.dicho != null }
    var visto by remember { mutableStateOf(ultimo?.clave) }
    var texto by remember { mutableStateOf("") }
    LaunchedEffect(ultimo?.clave) {
        if (ultimo == null || ultimo.clave == visto) return@LaunchedEffect
        visto = ultimo.clave
        texto = ultimo.dicho.orEmpty()
        delay(2_000) // leído: si se queda, al recorrer la pantalla saldría dos veces
        texto = ""
    }
    Box(Modifier.size(1.dp).semantics {
        liveRegion = LiveRegionMode.Polite
        contentDescription = texto
    })
}

// Solo preguntas: se mandan al tocarlas. Los de la web (chat.html).
private val ejemplos = listOf("¿Qué tengo mañana por la tarde?", "¿Cómo va el mes de gastos?", "¿Qué me queda por hacer esta semana?")

@Composable
private fun Bienvenido(usa: (String) -> Unit) {
    Column(Modifier.padding(top = aire, bottom = Medida.s3), Arrangement.spacedBy(Medida.s2)) {
        Text("¿En qué te ayudo?", Modifier.semantics { heading() }, style = Estilo.portada, color = color.ink)
        Text(
            "Escríbeme como a cualquiera, o toca una para empezar:", Modifier.padding(bottom = Medida.s2),
            style = Estilo.texto, color = color.ink2,
        )
        ejemplos.forEach { x ->
            val forma = RoundedCornerShape(Medida.r)
            Text(
                x,
                Modifier.fillMaxWidth().clip(forma).background(color.card).border(1.dp, color.rule, forma)
                    .clickable(onClickLabel = "Preguntarlo", role = Role.Button) { usa(x) }.padding(horizontal = Medida.s3, vertical = 14.dp),
                style = Estilo.texto, color = color.ink,
            )
        }
    }
}
