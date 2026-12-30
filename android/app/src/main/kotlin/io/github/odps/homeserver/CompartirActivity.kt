package io.github.odps.homeserver

import android.content.Intent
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
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.safeDrawingPadding
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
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
import io.github.odps.homeserver.nucleo.Guardado
import io.github.odps.homeserver.nucleo.fallo
import io.github.odps.homeserver.ui.Boton
import io.github.odps.homeserver.ui.Estilo
import io.github.odps.homeserver.ui.IconoApp
import io.github.odps.homeserver.ui.Medida
import io.github.odps.homeserver.ui.Tema
import io.github.odps.homeserver.ui.color
import kotlinx.coroutines.async
import kotlinx.coroutines.delay

private const val SE_LEE = 4_000L // y da tiempo a tocar «Ver»

/** Lo que se acaba de guardar: abrir Leer. */
const val VER_LEER = "io.github.odps.homeserver.VER_LEER"

/** «Compartir» desde cualquier app: guarda el enlace en Leer después y se quita. */
class CompartirActivity : ComponentActivity() {
    override fun onCreate(savedInstanceState: Bundle?) {
        enableEdgeToEdge()
        super.onCreate(savedInstanceState)
        val texto = intent.takeIf { it.action == Intent.ACTION_SEND }?.getStringExtra(Intent.EXTRA_TEXT).orEmpty()
        val enlace = enlaceEn(texto)
        val titulo = intent.getStringExtra(Intent.EXTRA_SUBJECT)?.trim()?.ifEmpty { null }
        // En el ámbito de la app: si se quita la tarjeta antes de tiempo, se guarda igual.
        val guardando = aplicacion.ambito.async {
            when {
                nucleo.vinculo.value == null -> Fin("Este móvil no está unido a tu servidor. Abre la app Homeserver y únelo.", bien = false)
                enlace == null -> Fin("Ahí no hay ningún enlace que guardar.", bien = false)
                else -> nucleo.guarda(enlace, titulo).let { r ->
                    if (r.isSuccess) Tareas.bajaLeer(aplicacion)
                    when (r.getOrNull()) {
                        Guardado.GUARDADO -> Fin("Guardado en Leer después")
                        Guardado.YA_ESTABA -> Fin("Ya estaba en Leer después")
                        Guardado.EN_COLA -> Fin("Se guardará en cuanto responda tu servidor.")
                        null -> Fin(r.fallo()?.texto.orEmpty(), bien = false)
                    }
                }
            }
        }
        setContent {
            Tema {
                var fin by remember { mutableStateOf<Fin?>(null) }
                LaunchedEffect(Unit) {
                    val f = guardando.await()
                    fin = f
                    if (f.bien) { // lo que ha salido mal se queda hasta que se lea
                        delay(SE_LEE)
                        finish()
                    }
                }
                Tarjeta(fin, titulo ?: enlace, ::finish) {
                    startActivity(
                        Intent(VER_LEER, null, this, MainActivity::class.java)
                            .setFlags(Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_ACTIVITY_CLEAR_TOP or Intent.FLAG_ACTIVITY_SINGLE_TOP),
                    )
                    finish()
                }
            }
        }
    }
}

private class Fin(val texto: String, val bien: Boolean = true)

/** El primer enlace de un texto: muchas apps comparten «Titular https://…». */
fun enlaceEn(texto: String): String? {
    var u = Regex("https?://[^\\s<>\"]+", RegexOption.IGNORE_CASE).find(texto)?.value ?: return null
    // La puntuación de la frase no es suya. Un paréntesis que se abre dentro, sí.
    while (u.last() in ".,;»" || u.last() == ')' && u.count { it == ')' } > u.count { it == '(' }) u = u.dropLast(1)
    return u
}

@Composable
private fun Tarjeta(fin: Fin?, que: String?, cierra: () -> Unit, ve: () -> Unit) {
    val forma = RoundedCornerShape(Medida.rL)
    Box(
        Modifier.fillMaxSize().clickable(onClickLabel = "Cerrar", interactionSource = null, indication = null, onClick = cierra)
            .safeDrawingPadding().padding(Medida.s3),
        Alignment.BottomCenter,
    ) {
        Column(
            Modifier.fillMaxWidth().shadow(14.dp, forma).background(color.card, forma).border(1.dp, color.rule, forma)
                .padding(Medida.s3),
            Arrangement.spacedBy(Medida.s2),
        ) {
            Row(horizontalArrangement = Arrangement.spacedBy(Medida.s3), verticalAlignment = Alignment.CenterVertically) {
                IconoApp("leer", "Leer después", 44.dp)
                Column(Modifier.weight(1f).semantics { liveRegion = LiveRegionMode.Polite }) {
                    Text(fin?.texto ?: "Guardando…", style = Estilo.fila, color = color.ink)
                    if (que != null && fin?.bien != false) {
                        Text(que, style = Estilo.menor, color = color.muted, maxLines = 2, overflow = TextOverflow.Ellipsis)
                    }
                }
            }
            if (fin?.bien == false) Boton("Cerrar", Modifier.align(Alignment.End), onClick = cierra)
            else if (fin != null) Boton("Ver", Modifier.align(Alignment.End), onClick = ve)
        }
    }
}
