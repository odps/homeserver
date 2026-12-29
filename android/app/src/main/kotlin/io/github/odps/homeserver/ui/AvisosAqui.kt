package io.github.odps.homeserver.ui

import android.Manifest
import android.content.Context
import android.content.Intent
import android.os.Build
import android.provider.Settings
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ColumnScope
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.semantics.LiveRegionMode
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.liveRegion
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import androidx.core.app.NotificationManagerCompat
import androidx.core.net.toUri
import androidx.lifecycle.compose.LifecycleResumeEffect
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import io.github.odps.homeserver.BuildConfig
import io.github.odps.homeserver.aplicacion
import io.github.odps.homeserver.nucleo.Fallo
import kotlinx.coroutines.launch

private const val DOBLE = "Si también los activaste en el navegador de este móvil, te llegarán dos veces. Quítalos allí."

/** Recibir los avisos en este móvil: activarlos, y qué falta si no se puede. Activados, no hay nada que enseñar. */
@Composable
fun TarjetaPush(web: Web, modifier: Modifier = Modifier) {
    val contexto = LocalContext.current
    val push = contexto.aplicacion.push
    val estado by push.estado.collectAsStateWithLifecycle(null)
    val e = estado ?: return
    val permitido = puedeAvisar()
    var pedido by rememberSaveable { mutableStateOf(false) } // desde aquí
    var negado by rememberSaveable { mutableStateOf(false) }
    val permiso = rememberLauncherForActivityResult(ActivityResultContracts.RequestPermission()) { si ->
        if (si) push.activa() else negado = true
    }
    // Lo ha encendido en Ajustes: era lo que faltaba.
    LaunchedEffect(permitido) {
        if (permitido && negado) {
            negado = false
            push.activa()
        }
    }
    when {
        !permitido && (negado || e.activo) -> Tarjeta("Android no deja avisar a la app", modifier) {
            Text("Para encenderlo, abre Ajustes y activa las notificaciones de Homeserver.", style = Estilo.cuerpo, color = color.ink2)
            Botones {
                Boton("Abrir Ajustes", clase = Clase.PRINCIPAL) { contexto.ajustesDeAvisos() }
                if (e.activo) Boton("Desactivar") { contexto.aplicacion.ambito.launch { push.apaga() } }
            }
        }
        e.activo -> if (pedido) {
            Tarjeta("Listo: los avisos llegan a este móvil", modifier) {
                Text(DOBLE, style = Estilo.cuerpo, color = color.ink2)
                Botones {
                    Boton("Vale", clase = Clase.PRINCIPAL) { pedido = false }
                    Boton("Ver los del navegador") { web.abre(ruta = "/avisos/") }
                }
            }
        }
        e.enMarcha -> Tarjeta("Activando los avisos…", modifier) {
            e.dice?.let {
                // Qué pasa, sin el «prueba otra vez»: lo hace la app.
                Text("${it.substringBefore(". ").trimEnd('.')}. Se activarán solos en cuanto se pueda.", style = Estilo.cuerpo, color = color.ink2)
            }
            Botones { Boton("Dejarlo") { contexto.aplicacion.ambito.launch { push.apaga() } } }
        }
        else -> Tarjeta("Recibe los avisos en este móvil", modifier) {
            Text("Llegan aunque la app esté cerrada. Google solo ve que ha llegado algo y a qué hora, no lo que dice.", style = Estilo.cuerpo, color = color.ink2)
            e.dice?.let { Nota(it, mal = it != Fallo.AvisosQuitados.texto) }
            Botones {
                Boton("Activar", clase = Clase.PRINCIPAL) {
                    pedido = true
                    when {
                        permitido -> push.activa()
                        Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU -> permiso.launch(Manifest.permission.POST_NOTIFICATIONS)
                        else -> negado = true
                    }
                }
            }
        }
    }
}

/** Con los avisos activados: probarlos, cambiarlos y qué mirar si no llegan. Si no, la tarjeta. */
@Composable
fun AvisosAqui(web: Web) {
    val contexto = LocalContext.current
    val push = contexto.aplicacion.push
    val voz = LocalVoz.current
    val ambito = rememberCoroutineScope()
    val estado by push.estado.collectAsStateWithLifecycle(null)
    var ocupado by remember { mutableStateOf(false) }
    if (estado?.activo != true || !puedeAvisar()) return TarjetaPush(web, Modifier.padding(top = Medida.s4))

    fun haz(hecho: String, que: suspend () -> String?) {
        ocupado = true
        ambito.launch {
            try {
                voz.di(que() ?: hecho)
            } finally {
                ocupado = false
            }
        }
    }
    Column(Modifier.padding(vertical = 14.dp), Arrangement.spacedBy(Medida.s2)) {
        Text("Avisos en este móvil", style = Estilo.fila.copy(fontWeight = FontWeight.Bold), color = color.ink)
        Text("Activados. $DOBLE", style = Estilo.cuerpo, color = color.muted)
        estado?.dice?.let { Nota(it, mal = true) }
        Botones {
            Boton("Probar", ocupado = ocupado) { haz("Enviado. Tarda unos segundos en llegar.", push::prueba) }
            Boton("Sonido y tipos") { contexto.ajustesDeAvisos() }
            Boton("Ver los del navegador") { web.abre(ruta = "/avisos/") }
            Boton("Desactivar", ocupado = ocupado) { haz("Los avisos ya no llegan a este móvil.", push::apaga) }
        }
        if (contexto.esXiaomi) {
            Text("¿No llegan?", Modifier.padding(top = Medida.s2), style = Estilo.fila.copy(fontWeight = FontWeight.Bold), color = color.ink)
            Text(
                "Los móviles de esta marca cierran las apps que no se usan. En los ajustes de Homeserver, enciende «Inicio automático» y, en la batería, elige «Sin restricciones».",
                style = Estilo.cuerpo, color = color.muted,
            )
            Botones { Boton("Ajustes de Homeserver") { contexto.ajustesDeLaApp() } }
        }
    }
    Linea()
}

@Composable
private fun Tarjeta(titulo: String, modifier: Modifier, dentro: @Composable ColumnScope.() -> Unit) {
    Column(
        modifier.fillMaxWidth().background(aspecto.accentSoft, RoundedCornerShape(Medida.rL)).padding(18.dp)
            .semantics { liveRegion = LiveRegionMode.Polite },
        Arrangement.spacedBy(Medida.s2),
    ) {
        Text(titulo, Modifier.semantics { heading() }, style = Estilo.seccion.copy(fontSize = Letra.value), color = color.ink)
        dentro()
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
fun Botones(modifier: Modifier = Modifier, dentro: @Composable () -> Unit) =
    FlowRow(modifier.padding(top = Medida.s1), Arrangement.spacedBy(10.dp), Arrangement.spacedBy(8.dp)) { dentro() }

/** Si Android deja a la app poner notificaciones. Se puede cambiar en Ajustes: se mira al volver. */
@Composable
private fun puedeAvisar(): Boolean {
    val gestor = NotificationManagerCompat.from(LocalContext.current)
    var si by remember { mutableStateOf(gestor.areNotificationsEnabled()) }
    LifecycleResumeEffect(Unit) {
        si = gestor.areNotificationsEnabled()
        onPauseOrDispose {}
    }
    return si
}

// En una de prueba se puede ver sin tener uno: adb shell settings put global homeserver_xiaomi 1
private val Context.esXiaomi
    get() = listOf(Build.MANUFACTURER, Build.BRAND).any { it.lowercase() in setOf("xiaomi", "redmi", "poco") } ||
        BuildConfig.LOCAL && Settings.Global.getInt(contentResolver, "homeserver_xiaomi", 0) == 1

private fun Context.ajustesDeAvisos() =
    startActivity(Intent(Settings.ACTION_APP_NOTIFICATION_SETTINGS).putExtra(Settings.EXTRA_APP_PACKAGE, packageName))

private fun Context.ajustesDeLaApp() =
    startActivity(Intent(Settings.ACTION_APPLICATION_DETAILS_SETTINGS, "package:$packageName".toUri()))
