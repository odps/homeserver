package io.github.odps.homeserver.ui

import android.app.ActivityManager
import android.app.UiModeManager
import android.app.usage.StorageStatsManager
import android.content.ClipData
import android.content.Context
import android.os.Build
import android.os.Process
import android.os.storage.StorageManager
import android.text.format.Formatter
import androidx.annotation.RequiresApi
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.selection.selectableGroup
import androidx.compose.foundation.selection.toggleable
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.Icon
import androidx.compose.material3.Switch
import androidx.compose.material3.SwitchDefaults
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.produceState
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.ClipEntry
import androidx.compose.ui.platform.LocalClipboard
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import androidx.core.content.edit
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import io.github.odps.homeserver.BuildConfig
import io.github.odps.homeserver.Union
import io.github.odps.homeserver.aplicacion
import io.github.odps.homeserver.cuandoFue
import io.github.odps.homeserver.hayInternet
import io.github.odps.homeserver.notificaciones
import io.github.odps.homeserver.nucleo.Homeserver
import io.github.odps.homeserver.nucleo.Novedad
import java.time.Instant
import java.time.ZoneId
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext

@Composable
fun PantallaYo(nucleo: Homeserver, union: Union) {
    // Al desvincular se queda un momento lo de antes, mientras se va la pantalla.
    val vinculo by nucleo.vinculo.collectAsStateWithLifecycle()
    val pendientes by nucleo.pendientes.collectAsStateWithLifecycle()
    val novedad by produceState<Result<Novedad?>?>(null) { value = nucleo.novedad() }
    val contexto = LocalContext.current
    val espacio by produceState<String?>(null) { value = withContext(Dispatchers.IO) { contexto.loQueOcupa() } }
    val web = web(nucleo)
    val ambito = contexto.aplicacion.ambito
    var pregunta by rememberSaveable { mutableStateOf(false) }
    var quitando by rememberSaveable { mutableStateOf(false) }

    Column(Modifier.fillMaxSize().verticalScroll(rememberScrollState()).padding(horizontal = Medida.s3)) {
        Titulo(vinculo?.nombre?.ifBlank { null } ?: "Tu cuenta", Modifier.padding(top = aire, bottom = Medida.s2), "Tu cuenta")
        novedad?.getOrNull()?.let { Nueva(it) { web.abre(ruta = "/descargas/") } }
        Fila("Servidor", vinculo?.servidor?.removePrefix("https://").orEmpty())
        Fila("Usuario", vinculo?.usuario.orEmpty())
        Fila("Mi cuenta", "Contraseña, código, sesiones y móviles", { web.abre(ruta = "/_cuenta") })
        if (pendientes > 0) {
            Fila("Por mandar", if (pendientes == 1) "1 cambio, en cuanto haya conexión" else "$pendientes cambios, en cuanto haya conexión")
        }
        AvisosAqui(web)
        OcultaAvisos()
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.S) Aspecto()
        Cabecera("La app")
        Fila(
            "Versión",
            BuildConfig.VERSION_NAME + when {
                novedad == null -> ""
                novedad!!.isFailure -> " · No se ha podido mirar si hay otra"
                novedad!!.getOrNull() == null -> " · Es la última"
                else -> " · Hay una nueva"
            },
        )
        espacio?.let { Fila("Espacio ocupado", it) }
        Diagnostico(nucleo, pendientes)
        Spacer(Modifier.height(Medida.s4))
        Boton(if (quitando) "Desvinculando…" else "Desvincular este móvil", clase = Clase.PELIGRO, ocupado = quitando) { pregunta = true }
        Spacer(Modifier.height(Medida.s4))
    }

    if (pregunta) Confirma(
        "¿Desvincular este móvil?",
        "Se borra de aquí todo lo tuyo; en tu servidor no se toca nada. Para volver, tendrás que unirlo otra vez." +
            if (pendientes > 0) " Lo que está por mandar se pierde." else "",
        "Desvincular", { pregunta = false },
    ) {
        quitando = true
        ambito.launch { union.desvincula() }
    }
}

/** Lo guardado, con la caché: lo mismo que dice Android en los ajustes de la app. */
private fun Context.loQueOcupa(): String? = runCatching {
    val s = getSystemService(StorageStatsManager::class.java).queryStatsForUid(StorageManager.UUID_DEFAULT, Process.myUid())
    "${Formatter.formatShortFileSize(this, s.dataBytes)} de lo tuyo guardado aquí, y ${Formatter.formatShortFileSize(this, s.appBytes)} la app"
}.getOrNull()

/** Vale para Talia y para los avisos, y está aunque los avisos no lleguen a este móvil: lo que contesta Talia sale igual. */
@Composable
private fun OcultaAvisos() {
    val app = LocalContext.current.aplicacion
    var si by remember { mutableStateOf(app.notificaciones.oculto) }
    Row(
        Modifier.fillMaxWidth().toggleable(si, role = Role.Switch) {
            si = it
            app.ambito.launch { app.notificaciones.oculta(it) }
        }.heightIn(min = 56.dp).padding(vertical = 9.dp),
        Arrangement.spacedBy(12.dp), Alignment.CenterVertically,
    ) {
        Column(Modifier.weight(1f), Arrangement.spacedBy(1.dp)) {
            Text("Ocultar el contenido de las notificaciones", style = Estilo.fila.copy(fontWeight = FontWeight.Bold), color = color.ink)
            Text("Solo dicen de quién son, como «Tienes un aviso de Gastos». Se leen al abrirlas.", style = Estilo.cuerpo, color = color.muted)
        }
        Switch(si, null, colors = SwitchDefaults.colors(
            checkedTrackColor = aspecto.accent, checkedThumbColor = aspecto.accentInk, checkedBorderColor = aspecto.accent,
            uncheckedTrackColor = color.card, uncheckedThumbColor = color.field, uncheckedBorderColor = color.field,
        ))
    }
    Linea()
}

private const val TEMA = "tema"

/** Lo guarda Android, y vale para toda la app desde que arranca. Antes de Android 12 no sabe, y se sigue al sistema. */
@RequiresApi(Build.VERSION_CODES.S)
@Composable
private fun Aspecto() {
    val contexto = LocalContext.current
    // Android no dice cuál hay puesto.
    val ajustes = remember { contexto.getSharedPreferences("aspecto", Context.MODE_PRIVATE) }
    var puesto by remember { mutableIntStateOf(ajustes.getInt(TEMA, UiModeManager.MODE_NIGHT_AUTO)) }
    Cabecera("Colores")
    Botones(Modifier.padding(vertical = Medida.s2).selectableGroup()) {
        listOf("Los del sistema" to UiModeManager.MODE_NIGHT_AUTO, "Claros" to UiModeManager.MODE_NIGHT_NO, "Oscuros" to UiModeManager.MODE_NIGHT_YES).forEach { (nombre, modo) ->
            Pildora(nombre, puesto == modo, papel = Role.RadioButton) {
                puesto = modo
                ajustes.edit { putInt(TEMA, modo) }
                contexto.getSystemService(UiModeManager::class.java).setApplicationNightMode(modo)
            }
        }
    }
}

/** Qué mirar cuando algo no llega. Se puede copiar para contarlo: no lleva ni el servidor ni quién es. */
@Composable
private fun Diagnostico(nucleo: Homeserver, pendientes: Int) {
    var abierto by rememberSaveable { mutableStateOf(false) }
    Fila("Diagnóstico", "Si algo no llega o no se guarda", { abierto = !abierto }, if (abierto) "Cerrar" else "Ver")
    if (!abierto) return
    val contexto = LocalContext.current
    val push by contexto.aplicacion.push.estado.collectAsStateWithLifecycle(null)
    val inicio by nucleo.inicio.estado.collectAsStateWithLifecycle() // al contestar algo, se vuelve a mirar
    val ahora = ahora()
    val hay = remember(ahora, push, inicio, pendientes) {
        fun cuando(t: Instant?) = t?.let { cuandoFue(it, ahora).mayuscula() } ?: "Aún no"
        listOf(
            "Última respuesta del servidor" to cuando(nucleo.contesto),
            "Internet" to if (contexto.hayInternet()) "Sí" else "No",
            "Avisos en este móvil" to when {
                push?.activo == true -> "Activados"
                push?.enMarcha == true -> "Activándose"
                else -> "Desactivados"
            },
            "Permiso para avisar" to if (contexto.notificaciones.permitidas) "Sí" else "No",
            "Última puesta al día sin abrir la app" to cuando(nucleo.fondo),
            "Uso en segundo plano" to if (contexto.getSystemService(ActivityManager::class.java).isBackgroundRestricted) "Restringido en Ajustes: no se pone al día sola" else "Permitido",
            "Por mandar" to "$pendientes",
            "Versión" to BuildConfig.VERSION_NAME,
            "Android" to "${Build.VERSION.RELEASE}, ${Build.MANUFACTURER} ${Build.MODEL}",
        )
    }
    Column(Modifier.padding(vertical = Medida.s2), Arrangement.spacedBy(Medida.s2)) {
        hay.forEach { (que, como) ->
            Column(Modifier.semantics(mergeDescendants = true) {}) {
                Text(que, style = Estilo.menor, color = color.muted)
                Text(como, style = Estilo.cuerpo, color = color.ink)
            }
        }
        val sitio = LocalClipboard.current
        val ambito = rememberCoroutineScope()
        val voz = LocalVoz.current
        Botones {
            Boton("Copiar") {
                ambito.launch {
                    sitio.setClipEntry(ClipEntry(ClipData.newPlainText("Diagnóstico", hay.joinToString("\n") { (que, como) -> "$que: $como" })))
                    if (Build.VERSION.SDK_INT < Build.VERSION_CODES.TIRAMISU) voz.di("Copiado.") // después lo dice Android
                }
            }
            Boton("Ajustes de Homeserver") { contexto.ajustesDeLaApp() }
        }
    }
    Linea()
}

@Composable
private fun Nueva(n: Novedad, onClick: () -> Unit) {
    val forma = RoundedCornerShape(Medida.rL)
    Column(
        Modifier.padding(top = Medida.s2, bottom = Medida.s3).fillMaxWidth().background(aspecto.accentSoft, forma).padding(18.dp),
        Arrangement.spacedBy(Medida.s2),
    ) {
        Text("Hay una versión nueva", style = Estilo.seccion.copy(fontSize = Letra.value), color = color.ink)
        // Sin novedades: lo que se publica son los mensajes de los commits, que a quien usa la app no le dicen nada.
        Text(listOfNotNull(n.version, n.publicada?.let { "del ${diaLargo(it.atZone(ZoneId.systemDefault()).toLocalDate()).lowercase()}" }).joinToString(", "), style = Estilo.cuerpo, color = color.ink2)
        Boton("Descargar", Modifier.padding(top = Medida.s1), Clase.PRINCIPAL, onClick = onClick)
    }
}

@Composable
private fun Fila(titulo: String, detalle: String, onClick: (() -> Unit)? = null, si: String = "Abrir en el navegador") {
    Row(
        Modifier.fillMaxWidth().then(if (onClick != null) Modifier.clickable(role = Role.Button, onClickLabel = si, onClick = onClick) else Modifier.semantics(mergeDescendants = true) {})
            .heightIn(min = 56.dp).padding(vertical = 9.dp),
        Arrangement.spacedBy(12.dp), Alignment.CenterVertically,
    ) {
        Column(Modifier.weight(1f), Arrangement.spacedBy(1.dp)) {
            Text(titulo, style = Estilo.fila.copy(fontWeight = FontWeight.Bold), color = color.ink)
            Text(detalle, style = Estilo.cuerpo, color = color.muted)
        }
        if (onClick != null) Icon(Iconos.sigue, null, Modifier.size(18.dp), aspecto.accent)
    }
    Linea()
}
