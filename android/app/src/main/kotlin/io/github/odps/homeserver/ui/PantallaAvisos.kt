package io.github.odps.homeserver.ui

import androidx.compose.animation.animateContentSize
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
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
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.stateDescription
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.compose.LifecycleEventEffect
import io.github.odps.homeserver.aplicacion
import io.github.odps.homeserver.nucleo.Aviso
import io.github.odps.homeserver.nucleo.Homeserver
import java.time.ZoneId
import kotlinx.coroutines.Job
import kotlinx.coroutines.launch

@Composable
fun PantallaAvisos(nucleo: Homeserver) {
    val e = mira(nucleo.avisos)
    val ahora = ahora()
    val ambito = LocalContext.current.aplicacion.ambito
    val aqui = rememberCoroutineScope()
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
        dicho = voz.di("Aviso quitado", "Deshacer", { if (quitando == a.id) quitando = null })
            .apply { invokeOnCompletion { if (quitando == a.id) quitaYa() } }
    }

    Tirable({ nucleo.avisos.refresca() }) {
        LazyColumn(Modifier.fillMaxSize(), contentPadding = PaddingValues(horizontal = Medida.s3)) {
            val v = e.valor
            item("alto") {
                Titulo("Avisos", Modifier.padding(top = Medida.s4, bottom = Medida.s1))
                Text("Las notificaciones te siguen llegando por el navegador. Aquí está la bandeja.", style = Estilo.cuerpo, color = color.muted)
                NotaVieja(e, ahora, Modifier.padding(top = Medida.s3))
                val sinLeer = v?.sinLeer ?: 0
                if (sinLeer > 0) {
                    Row(Modifier.fillMaxWidth().padding(top = Medida.s3), Arrangement.SpaceBetween, Alignment.CenterVertically) {
                        Text("$sinLeer sin leer", Modifier.weight(1f), style = Estilo.cuerpo.copy(fontWeight = FontWeight.SemiBold), color = color.ink2)
                        Boton("Marcar todos") { ambito.launch { nucleo.leeTodos() } }
                    }
                }
            }
            val avisos = v?.avisos?.filter { it.id != quitando }
            when {
                avisos == null && e.fallo != null && !e.cargando ->
                    item { Vacio("No han llegado", e.fallo!!.texto, boton = "Probar otra vez") { aqui.launch { nucleo.avisos.refresca() } } }
                avisos == null -> item { Esperando() }
                avisos.isEmpty() -> item { Vacio("No tienes avisos", "Aquí se guardan los de tus apps y los del servidor.") }
                else -> {
                    val zona: ZoneId = ahora.zone
                    avisos.groupBy { it.hora.atZone(zona).toLocalDate() }.forEach { (dia, suyos) ->
                        item("dia $dia") {
                            Etiqueta(diaCercano(dia, ahora.toLocalDate()), Modifier.animateItem().padding(top = Medida.s4, bottom = Medida.s1).semantics { heading() })
                            Linea(tinta = color.rule)
                        }
                        items(suyos, { it.id }) { a ->
                            UnAviso(
                                a, horaDe(a.hora, zona), abierto == a.id, Modifier.animateItem(),
                                toca = {
                                    abierto = a.id.takeIf { abierto != a.id }
                                    if (!a.leido) ambito.launch { nucleo.leeAviso(a.id) }
                                },
                                abre = a.enlace?.let { ruta -> { web.abre(ruta = ruta) } }, quita = { quita(a) },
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

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun UnAviso(a: Aviso, hora: String, abierto: Boolean, modifier: Modifier, toca: () -> Unit, abre: (() -> Unit)?, quita: () -> Unit) {
    Column(modifier) {
        Row(
            Modifier.fillMaxWidth()
                .clickable(onClickLabel = if (abierto) "Plegar" else "Ver entero", role = Role.Button, onClick = toca)
                .semantics {
                    stateDescription = if (a.leido) "Leído" else "Sin leer"
                    customActions = listOf(CustomAccessibilityAction("Quitar") { quita(); true })
                }
                .padding(vertical = 14.dp).animateContentSize(corto()),
            Arrangement.spacedBy(14.dp),
        ) {
            if (!letraGrande) IconoApp(a.app ?: SERVIDOR, a.app.orEmpty(), 38.dp, Modifier.padding(top = 2.dp))
            Column(Modifier.weight(1f), Arrangement.spacedBy(3.dp)) {
                Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                    if (!a.leido) Punto(aspecto.accent, 8.dp, Estilo.fila)
                    Text(
                        a.titulo, Modifier.weight(1f), style = if (a.leido) Estilo.fila.copy(fontWeight = FontWeight.Medium) else Estilo.fila.copy(fontWeight = FontWeight.Bold),
                        color = if (a.leido) color.ink2 else color.ink,
                    )
                    Text(hora, style = Estilo.menor, color = color.muted)
                }
                a.cuerpo?.takeIf { it.isNotBlank() }?.let {
                    Text(it, style = Estilo.cuerpo, color = color.ink2, maxLines = if (abierto) Int.MAX_VALUE else if (letraGrande) 4 else 2, overflow = TextOverflow.Ellipsis)
                }
                if (abierto) {
                    FlowRow(Modifier.padding(top = Medida.s2), Arrangement.spacedBy(10.dp), Arrangement.spacedBy(8.dp)) {
                        if (abre != null) Boton("Abrir", clase = Clase.PRINCIPAL, onClick = abre)
                        Boton("Quitar", onClick = quita)
                    }
                }
            }
        }
        Linea()
    }
}
