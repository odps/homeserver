package io.github.odps.homeserver.ui

import androidx.compose.animation.animateContentSize
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.Icon
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.semantics.CustomAccessibilityAction
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.customActions
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.stateDescription
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.compose.LifecycleEventEffect
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import io.github.odps.homeserver.aplicacion
import io.github.odps.homeserver.nucleo.Aviso
import io.github.odps.homeserver.nucleo.Homeserver
import io.github.odps.homeserver.nucleo.fallo
import java.time.Instant
import java.time.LocalTime
import java.time.ZoneId
import java.time.ZonedDateTime
import kotlinx.coroutines.Job
import kotlinx.coroutines.launch

/**
 * [aqui] abre un enlace en su pantalla de la app, o dice que no es de aquí. [aVer]: el de la notificación que se ha
 * tocado; vacío, la bandeja sin uno concreto.
 */
@Composable
fun PantallaAvisos(nucleo: Homeserver, aqui: (String) -> Boolean, aVer: String?, visto: () -> Unit) {
    val e = mira(nucleo.avisos)
    val ahora = ahora()
    val app = LocalContext.current.aplicacion
    val ambito = app.ambito
    val alMirar = rememberCoroutineScope()
    val voz = LocalVoz.current
    val web = web(nucleo)
    var abierto by rememberSaveable { mutableStateOf<String?>(null) }

    // El servidor no devuelve un aviso quitado: se le dice cuando ya no se puede deshacer.
    var quitando by remember { mutableStateOf<String?>(null) }
    var dicho by remember { mutableStateOf<Job?>(null) }
    fun quitaYa() {
        quitando?.let { id -> ambito.launch { nucleo.quitaAviso(id) } }
        quitando = null
        dicho?.cancel() // se va el «Deshacer», que ya no podría
    }
    LifecycleEventEffect(Lifecycle.Event.ON_STOP) { quitaYa() }
    DisposableEffect(Unit) { onDispose { quitaYa() } }
    fun quita(a: Aviso) {
        quitaYa()
        quitando = a.id
        app.notificaciones.quita(a.id) // al servidor aún no se le ha dicho
        dicho = voz.di("Aviso borrado", "Deshacer", { if (quitando == a.id) quitando = null })
            .apply { invokeOnCompletion { if (quitando == a.id) quitaYa() } }
    }

    // Sin activar, un botón basta: la bandeja es para leer. Entera, cuando hay algo que decir o que contestar.
    val push by app.push.estado.collectAsStateWithLifecycle(null)
    var pidePush by rememberSaveable { mutableStateOf(false) }

    val v = e.valor
    val zona: ZoneId = ahora.zone
    val avisos = v?.avisos?.filter { it.id != quitando }
    val porDias = avisos.orEmpty().groupBy { it.hora.atZone(zona).toLocalDate() }

    val lista = rememberLazyListState()
    LaunchedEffect(aVer, avisos != null, e.cargando) {
        val id = aVer ?: return@LaunchedEffect
        val fila = porDias.values.flatMap { suyos -> listOf(null) + suyos.map { it.id } }.indexOf(id)
        if (fila >= 0) {
            abierto = id
            ambito.launch { nucleo.leeAviso(id) }
            // El de encima, para que no quede pegado al borde. Con los primeros, desde el título.
            lista.scrollToItem(if (fila < 2) 0 else fila)
        } else if (id.isNotEmpty()) {
            if (e.cargando) return@LaunchedEffect
            voz.di(if (avisos == null) "No se ha podido abrir el aviso." else "Ese aviso ya no está.")
        }
        visto()
    }

    fun haz(dicho: String, que: suspend () -> Result<Unit>) {
        abierto = null
        ambito.launch {
            val r = que()
            if (r.isFailure) voz.di(r.fallo()!!.texto)
        }
        voz.di(dicho)
    }

    Tirable({ nucleo.avisos.refresca() }) {
        LazyColumn(Modifier.fillMaxSize(), lista, contentPadding = PaddingValues(horizontal = Medida.s3)) {
            item("alto") {
                val sinLeer = v?.sinLeer ?: 0
                FlowRow(Modifier.fillMaxWidth().padding(top = aire), Arrangement.SpaceBetween, Arrangement.spacedBy(Medida.s1), itemVerticalAlignment = Alignment.CenterVertically) {
                    Titulo("Avisos")
                    if (sinLeer > 0) Boton("Marcar todos") { ambito.launch { nucleo.leeTodos() } }
                }
                if (sinLeer > 0) Text("$sinLeer sin leer", style = Estilo.cuerpo, color = color.muted)
                NotaVieja(e, ahora, Modifier.padding(top = Medida.s3))
                push?.let { p ->
                    if (pidePush || p.activo || p.enMarcha || p.dice != null || avisos.isNullOrEmpty()) TarjetaPush(web, Modifier.padding(top = Medida.s3))
                    else Boton("Recibirlos en este móvil", Modifier.padding(top = Medida.s3)) { pidePush = true }
                }
            }
            when {
                avisos == null && e.fallo != null && !e.cargando ->
                    item { Vacio("No han llegado", texto = e.fallo!!.texto, boton = "Probar otra vez") { alMirar.launch { nucleo.avisos.refresca() } } }
                avisos == null -> item { Esperando() }
                avisos.isEmpty() -> item { Vacio("No tienes avisos.") }
                else -> {
                    porDias.forEach { (dia, suyos) ->
                        item("dia $dia") {
                            Cabecera(diaCercano(dia, ahora.toLocalDate()), Modifier.animateItem())
                        }
                        items(suyos, { it.id }) { a ->
                            UnAviso(
                                a, ahora, abierto == a.id, Modifier.animateItem(),
                                toca = {
                                    abierto = a.id.takeIf { abierto != a.id }
                                    if (!a.leido) ambito.launch { nucleo.leeAviso(a.id) }
                                },
                                abre = enlaceDe(a)?.let { enlace -> { if (!aqui(enlace)) web.abre(ruta = enlace) } }, quita = { quita(a) },
                                hecho = { haz("Hecho.") { nucleo.hechoAviso(a.id) } }.takeIf { a.admiteHecho },
                                pospon = { hasta: Instant -> haz(vuelveA(hasta, ahora) + ".") { nucleo.pospon(a.id, hasta) } }.takeIf { a.admitePosponer },
                            )
                        }
                    }
                    item("pie") { Text("Cada aviso se borra solo a los 30 días.", Modifier.padding(top = Medida.s3), style = Estilo.menor, color = color.muted) }
                }
            }
            item { Spacer(Modifier.height(Medida.s5)) }
        }
    }
}

@Composable
private fun UnAviso(
    a: Aviso, ahora: ZonedDateTime, abierto: Boolean, modifier: Modifier, toca: () -> Unit,
    abre: (() -> Unit)?, quita: () -> Unit, hecho: (() -> Unit)?, pospon: ((Instant) -> Unit)?,
) {
    var cuando by remember(abierto) { mutableStateOf(false) } // se está eligiendo hasta cuándo
    Column(modifier) {
        Row(
            Modifier.fillMaxWidth()
                .clickable(onClickLabel = if (abierto) "Plegar" else "Ver entero", role = Role.Button, onClick = toca)
                .semantics {
                    stateDescription = if (a.leido) "Leído" else "Sin leer"
                    customActions = listOfNotNull(
                        hecho?.let { CustomAccessibilityAction("Hecho") { it(); true } },
                        CustomAccessibilityAction("Borrar") { quita(); true },
                    )
                }
                .padding(vertical = 14.dp).animateContentSize(corto()),
            Arrangement.spacedBy(14.dp),
        ) {
            if (!letraGrande) {
                val app = a.app
                if (app != null) IconoApp(app, app, 38.dp, Modifier.padding(top = 2.dp))
                else Box(Modifier.padding(top = 2.dp).size(38.dp).background(aspecto.accentSoft, RoundedCornerShape(percent = 22)), Alignment.Center) {
                    Icon(Iconos.avisos, null, Modifier.size(22.dp), aspecto.accent) // del servidor: no es de ninguna app
                }
            }
            Column(Modifier.weight(1f), Arrangement.spacedBy(3.dp)) {
                Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                    if (!a.leido) Punto(aspecto.accent, 8.dp, Estilo.fila)
                    Text(
                        a.titulo, Modifier.weight(1f), style = if (a.leido) Estilo.fila.copy(fontWeight = FontWeight.Medium) else Estilo.fila.copy(fontWeight = FontWeight.Bold),
                        color = if (a.leido) color.ink2 else color.ink,
                    )
                    Text(horaDe(a.hora, ahora.zone), style = Estilo.menor, color = color.muted)
                }
                a.cuerpo?.takeIf { it.isNotBlank() }?.let {
                    Text(it, style = Estilo.cuerpo, color = color.ink2, maxLines = if (abierto) Int.MAX_VALUE else if (letraGrande) 4 else 2, overflow = TextOverflow.Ellipsis)
                }
                a.vuelve?.let { Text(vuelveA(it, ahora), style = Estilo.menor.copy(fontWeight = FontWeight.SemiBold), color = aspecto.accent) }
                if (abierto && cuando && pospon != null) {
                    Text("¿Cuándo te lo recuerdo?", Modifier.padding(top = Medida.s2), style = Estilo.menor, color = color.muted)
                    Botones {
                        Boton("En 15 minutos") { pospon(Instant.now().plusSeconds(15 * 60)) }
                        Boton("En 1 hora") { pospon(Instant.now().plusSeconds(3600)) }
                        Boton("Mañana a las 9:00") { pospon(ahora.plusDays(1).with(LocalTime.of(9, 0)).toInstant()) }
                        Boton("Cancelar") { cuando = false }
                    }
                } else if (abierto) {
                    Botones {
                        if (hecho != null) Boton("Hecho", clase = Clase.PRINCIPAL, onClick = hecho)
                        if (pospon != null) Boton("Posponer") { cuando = true }
                        if (abre != null) Boton("Abrir", clase = if (hecho == null) Clase.PRINCIPAL else Clase.NORMAL, onClick = abre)
                        Boton("Borrar", onClick = quita)
                    }
                }
            }
        }
        Linea()
    }
}
