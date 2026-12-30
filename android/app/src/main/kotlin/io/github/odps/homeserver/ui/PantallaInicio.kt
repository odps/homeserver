package io.github.odps.homeserver.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.IntrinsicSize
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.Icon
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import io.github.odps.homeserver.nucleo.AppInicio
import io.github.odps.homeserver.nucleo.Digest
import io.github.odps.homeserver.nucleo.Estado
import io.github.odps.homeserver.nucleo.Homeserver
import java.time.ZonedDateTime
import kotlinx.coroutines.coroutineScope
import kotlinx.coroutines.launch

@Composable
fun PantallaInicio(nucleo: Homeserver, aNoticias: () -> Unit, aAvisos: () -> Unit, aTalia: () -> Unit, aApp: (String) -> Unit) {
    val e = mira(nucleo.inicio)
    val digest = mira(nucleo.digest(null))
    val vinculo by nucleo.vinculo.collectAsStateWithLifecycle()
    val web = web(nucleo)
    val ahora = ahora()
    val ambito = rememberCoroutineScope()
    suspend fun refresca() = coroutineScope {
        launch { nucleo.digest(null).refresca() }
        nucleo.inicio.refresca()
    }

    Tirable({ refresca() }) {
        Column(Modifier.fillMaxSize().verticalScroll(rememberScrollState()).padding(horizontal = Medida.s3)) {
            val nombre = (e.valor?.nombre ?: vinculo?.nombre).orEmpty()
            Titulo(
                listOf(saludo(ahora), nombre).filter { it.isNotBlank() }.joinToString(", "),
                Modifier.padding(top = Medida.s4, bottom = Medida.s3), diaLargo(ahora.toLocalDate()),
            )
            NotaVieja(e, ahora, Modifier.padding(bottom = Medida.s3))
            val v = e.valor
            when {
                v == null && e.fallo != null && !e.cargando ->
                    Vacio("No se ha podido abrir", e.fallo!!.texto, boton = "Probar otra vez") { ambito.launch { refresca() } }
                v == null -> Esperando()
                else -> {
                    if (v.apps.any { it.id == "noticias" }) Tema(AcentoNoticias) { TarjetaNoticias(digest, ahora, aNoticias) }
                    if (v.sinLeer > 0) FilaAvisos(v.sinLeer, aAvisos)
                    if (v.apps.isEmpty()) {
                        Vacio("Todavía no tienes ninguna app", "Quien lleva el servidor puede dártelas en Administración.")
                    } else {
                        val aqui = buildMap {
                            put("noticias", aNoticias)
                            AppsNativas.keys.forEach { id -> put(id) { aApp(id) } }
                            if (v.chat) put("asistente", aTalia)
                        }
                        Rejilla(v.apps, web.abriendo, aqui.keys) { app -> aqui[app.id]?.invoke() ?: web.abre(app = app.id, seVe = true) }
                    }
                }
            }
            Spacer(Modifier.height(Medida.s4))
        }
    }
}

@Composable
private fun TarjetaNoticias(e: Estado<Digest>, ahora: ZonedDateTime, onClick: () -> Unit) {
    val forma = RoundedCornerShape(Medida.rL)
    val d = e.valor
    val primera = d?.secciones?.firstNotNullOfOrNull { s -> s.noticias.firstOrNull { !it.leida } }
    val quedan = d?.let { it.total - it.leidas } ?: 0
    Column(
        Modifier.fillMaxWidth().clip(forma).background(color.card).border(1.dp, color.ruleSoft, forma)
            .clickable(onClickLabel = "Leer las noticias", role = Role.Button, onClick = onClick).padding(18.dp),
    ) {
        Row(Modifier.fillMaxWidth(), Arrangement.SpaceBetween, Alignment.CenterVertically) {
            Etiqueta("Noticias", tinta = aspecto.accent)
            if (quedan > 0) Text("$quedan por leer", style = Estilo.menor.copy(fontWeight = FontWeight.SemiBold), color = color.ink2)
        }
        Spacer(Modifier.height(Medida.s2))
        Text(
            when {
                primera != null -> primera.titulo
                d == null && e.cargando -> "Un momento…"
                d == null -> "Las noticias no han llegado"
                d.total > 0 || d.todoLeido -> "Has leído todo lo de hoy"
                else -> "Aún no hay noticias"
            },
            style = Estilo.portada, color = color.ink, maxLines = 5, overflow = TextOverflow.Ellipsis,
        )
        val pie = primera?.let { n -> listOfNotNull(n.medio.ifEmpty { null }, n.publicada?.let { hace(it, ahora.toInstant()) }) }.orEmpty()
        if (pie.isNotEmpty()) Text(pie.joinToString(" · "), Modifier.padding(top = Medida.s2), style = Estilo.menor, color = color.muted)
        if (d != null && d.total > 0 && d.leidas > 0) {
            Box(Modifier.padding(top = Medida.s3).fillMaxWidth().height(4.dp).clip(CircleShape).background(color.ruleSoft)) {
                Box(Modifier.fillMaxWidth(d.leidas.toFloat() / d.total).fillMaxHeight().background(aspecto.accent, CircleShape))
            }
        }
    }
}

@Composable
private fun FilaAvisos(cuantos: Int, onClick: () -> Unit) {
    Row(
        Modifier.padding(top = Medida.s2).fillMaxWidth().clip(RoundedCornerShape(Medida.r)).clickable(role = Role.Button, onClick = onClick)
            .heightIn(min = 56.dp).padding(horizontal = 18.dp, vertical = 8.dp),
        Arrangement.spacedBy(12.dp), Alignment.CenterVertically,
    ) {
        Icon(Iconos.avisos, null, Modifier.size(24.dp * crece), aspecto.accent)
        Text(if (cuantos == 1) "1 aviso sin leer" else "$cuantos avisos sin leer", Modifier.weight(1f), style = Estilo.fila, color = color.ink)
        Icon(Iconos.sigue, null, Modifier.size(18.dp), aspecto.accent)
    }
}

@Composable
private fun Rejilla(apps: List<AppInicio>, abriendo: String?, aqui: Set<String>, onClick: (AppInicio) -> Unit) {
    Etiqueta("Tus apps", Modifier.padding(top = Medida.s3, bottom = Medida.s1).semantics { heading() })
    BoxWithConstraints {
        // Cuatro en un móvil normal, y dos con la letra al doble.
        val celda: Dp = 84.dp * LocalDensity.current.fontScale.coerceIn(1f, 2f)
        val columnas = (maxWidth / celda).toInt().coerceAtLeast(2)
        Column {
            apps.chunked(columnas).forEach { fila ->
                Row(Modifier.fillMaxWidth().height(IntrinsicSize.Min)) {
                    fila.forEach { app -> App(app, abriendo == app.id, app.id in aqui, Modifier.weight(1f).fillMaxHeight()) { onClick(app) } }
                    repeat(columnas - fila.size) { Spacer(Modifier.weight(1f)) }
                }
            }
        }
    }
}

@Composable
private fun App(app: AppInicio, abriendo: Boolean, aqui: Boolean, modifier: Modifier, onClick: () -> Unit) {
    Column(
        modifier.clip(RoundedCornerShape(Medida.r))
            .clickable(onClickLabel = if (aqui) "Abrir" else "Abrir en el navegador", role = Role.Button, onClick = onClick)
            .padding(horizontal = 3.dp, vertical = 11.dp),
        Arrangement.spacedBy(1.dp), Alignment.CenterHorizontally,
    ) {
        if (abriendo) {
            Box(Modifier.size(58.dp).clip(RoundedCornerShape(percent = 22)).background(color.ruleSoft), Alignment.Center) {
                CircularProgressIndicator(Modifier.size(24.dp).semantics { contentDescription = "Abriendo" }, color.ink2, 2.5.dp)
            }
        } else {
            IconoApp(app.id, app.titulo, 58.dp)
        }
        Text(
            app.titulo, Modifier.padding(top = 6.dp), textAlign = TextAlign.Center, color = color.ink,
            style = Estilo.menor.copy(fontWeight = FontWeight.SemiBold),
        )
        app.nota?.let { Text(it, style = Estilo.menor.copy(fontSize = Letra.label), color = color.muted, textAlign = TextAlign.Center) }
    }
}
